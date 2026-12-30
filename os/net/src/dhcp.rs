//! Asks the router for an address (DHCP), keeps it, and asks for the same one again when the cable was out.
use crate::{SECOND, udp, wire::{NOWHERE, Place}};
use smoltcp::wire::{DhcpMessageType as Say, DhcpPacket, DhcpRepr, EthernetAddress, Ipv4Address};

pub const OURS: u16 = 68;
pub const THEIRS: u16 = 67;
pub const SERVERS: usize = 3;

#[derive(Clone, Copy, PartialEq, Debug)]
pub enum Step {
    Off,
    Look,          // for a router that gives addresses
    Take,          // the address that one offered
    Again,         // the one from before, after the cable was out
    Have,
    Keep,          // half of the time is over: ask for more
}

pub struct Dhcp {
    pub step: Step,
    pub next: u64,
    tries: u32,
    pub number: u32, // of this talk
    offered: Ipv4Address,
    from: Ipv4Address,
    /// What we have: until when, and what the router said about names and time.
    pub place: Place,
    pub ends: u64,
    pub names: [Ipv4Address; SERVERS],
    pub times: [Ipv4Address; SERVERS],
    since: u64,
}

const WANTED: &[u8] = &[1, 3, 6, 15, 42, 51, 54]; // mask, router, names, domain, time, how long, who

impl Dhcp {
    pub fn new() -> Self {
        let none = [NOWHERE; SERVERS];
        Dhcp { step: Step::Off, next: u64::MAX, tries: 0, number: 0, offered: NOWHERE, from: NOWHERE, place: Place::NONE, ends: 0, names: none, times: none, since: 0 }
    }

    /// The cable is in, or out.
    pub fn link(&mut self, up: bool, now: u64, luck: u64) {
        let step = match up {
            false => Step::Off,
            true if self.place.address != NOWHERE => Step::Again,
            true => Step::Look,
        };
        self.go(step, now, luck);
    }

    fn go(&mut self, step: Step, now: u64, luck: u64) {
        (self.step, self.tries, self.since) = (step, 0, now);
        self.next = if step == Step::Off { self.ends_at() } else { now };
        if matches!(step, Step::Look | Step::Again | Step::Keep) {
            self.number = luck as u32;
        }
    }

    fn ends_at(&self) -> u64 {
        if self.place.address == NOWHERE { u64::MAX } else { self.ends }
    }

    /// What to say now, if anything: writes the message and gives its size. The address may be gone afterwards.
    pub fn tick(&mut self, now: u64, luck: u64, me: [u8; 6], to: &mut [u8]) -> Option<usize> {
        if now < self.next {
            return None;
        }
        if self.place.address != NOWHERE && now >= self.ends {
            (self.place, self.names, self.times) = (Place::NONE, [NOWHERE; SERVERS], [NOWHERE; SERVERS]);
            self.go(if self.step == Step::Off { Step::Off } else { Step::Look }, now, luck);
        }
        match self.step {
            Step::Off => {
                self.next = self.ends_at();
                return None;
            }
            Step::Have => self.go(Step::Keep, now, luck),
            Step::Take | Step::Again if self.tries >= 3 => self.go(Step::Look, now, luck),
            _ => {}
        }
        self.tries += 1;
        // 1, 2, 4, 8 and then every 16 seconds, not quite, so that all machines of a house do not ask at once after a cut.
        let wait = if self.step == Step::Keep { (self.ends - now) / 2 } else { SECOND << (self.tries - 1).min(4) };
        self.next = now + wait.max(SECOND) - luck % (SECOND / 4);
        self.next = self.next.min(self.ends_at());
        let have = self.place.address;
        let (what, address, from) = match self.step {
            Step::Look => (Say::Discover, (have != NOWHERE).then_some(have), None),
            Step::Take => (Say::Request, Some(self.offered), Some(self.from)),
            Step::Again => (Say::Request, Some(have), None),
            _ => (Say::Request, None, None),
        };
        let say = DhcpRepr {
            message_type: what,
            transaction_id: self.number,
            secs: ((now - self.since) / SECOND).min(0xffff) as u16,
            client_hardware_address: EthernetAddress(me),
            client_ip: if self.step == Step::Keep { have } else { NOWHERE },
            your_ip: NOWHERE,
            server_ip: NOWHERE,
            router: None,
            subnet_mask: None,
            relay_agent_ip: NOWHERE,
            broadcast: false,
            requested_ip: address,
            client_identifier: Some(EthernetAddress(me)),
            server_identifier: from,
            parameter_request_list: Some(WANTED),
            dns_servers: None,
            max_size: Some(1472),
            lease_duration: None,
            renew_duration: None,
            rebind_duration: None,
            additional_options: &[smoltcp::wire::DhcpOption { kind: 12, data: b"buddy" }],
        };
        let size = say.buffer_len().max(300); // some routers take no shorter ones
        to[..size].fill(0);
        say.emit(&mut DhcpPacket::new_unchecked(&mut to[..size])).ok()?;
        Some(size)
    }

    /// An answer. True when the place or its servers may be others now.
    pub fn heard(&mut self, bytes: &[u8], now: u64, luck: u64, me: [u8; 6]) -> bool {
        let Ok(packet) = DhcpPacket::new_checked(bytes) else { return false };
        let Ok(said) = DhcpRepr::parse(&packet) else { return false };
        let asks = !matches!(self.step, Step::Off | Step::Have);
        if !asks || said.transaction_id != self.number || said.client_hardware_address.0 != me {
            return false;
        }
        let from = said.server_identifier.unwrap_or(NOWHERE);
        // Whom we asked for its address is the one who gives it or not; another router may say what it likes.
        if self.step == Step::Take && from != self.from {
            return false;
        }
        match (said.message_type, self.step) {
            (Say::Offer, Step::Look) if good(said.your_ip) && from != NOWHERE => {
                (self.offered, self.from) = (said.your_ip, from);
                let number = self.number;
                self.go(Step::Take, now, luck);
                self.number = number;
                false
            }
            (Say::Ack, Step::Take | Step::Again | Step::Keep) if good(said.your_ip) => {
                let Some(mask) = said.subnet_mask.filter(|m| m.to_bits().count_zeros() == m.to_bits().trailing_zeros()) else { return false };
                let lasts = said.lease_duration.unwrap_or(3600).max(60) as u64 * SECOND;
                self.place = Place { address: said.your_ip, mask, router: said.router.filter(|r| good(*r)) };
                self.ends = now + lasts;
                self.step = Step::Have;
                self.next = now + lasts / 2;
                (self.names, self.times) = ([NOWHERE; SERVERS], [NOWHERE; SERVERS]);
                for option in packet.options() {
                    let list = match option.kind {
                        6 => &mut self.names,
                        42 => &mut self.times,
                        _ => continue,
                    };
                    for (to, from) in list.iter_mut().zip(option.data.chunks_exact(4)) {
                        *to = Ipv4Address::new(from[0], from[1], from[2], from[3]);
                    }
                }
                true
            }
            (Say::Nak, Step::Take | Step::Again | Step::Keep) => {
                (self.place, self.names, self.times) = (Place::NONE, [NOWHERE; SERVERS], [NOWHERE; SERVERS]);
                self.go(Step::Look, now, luck);
                true
            }
            _ => false,
        }
    }

    /// Puts a message into a packet to everyone: whoever has no address cannot be answered otherwise.
    pub fn wrap(&self, packet: &mut [u8], size: usize) {
        let from = if self.step == Step::Keep { self.place.address } else { NOWHERE };
        let all = Ipv4Address::BROADCAST;
        udp::wrap(&mut packet[..28 + size], (from, OURS), (all, THEIRS), 64);
    }
}

fn good(a: Ipv4Address) -> bool {
    !(a.is_unspecified() || a.is_loopback() || a.is_multicast() || a.is_broadcast())
}
