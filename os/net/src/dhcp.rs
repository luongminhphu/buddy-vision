//! Asks the router for an address (DHCP), keeps it, and asks for the same one again when the cable was out.
use crate::{Ipv4Address, SECOND, udp, wire::{NOWHERE, Place}};

pub const OURS: u16 = 68;
pub const THEIRS: u16 = 67;
pub const SERVERS: usize = 3;

/// What a message is.
#[derive(Clone, Copy, PartialEq, Debug)]
pub enum Say {
    Discover = 1,
    Offer = 2,
    Request = 3,
    Ack = 5,
    Nak = 6,
}

const MAGIC: usize = 236; // where the options begin, after four bytes that say that they do
const BODY: usize = MAGIC + 4;
const COOKIE: [u8; 4] = [99, 130, 83, 99];
const SORT: u8 = 53;
const SERVER: u8 = 54;

struct Message<'a> {
    to: &'a mut [u8],
    size: usize,
}

impl Message<'_> {
    fn put(&mut self, kind: u8, bytes: &[u8]) {
        let b = &mut self.to[self.size..self.size + 2 + bytes.len()];
        (b[0], b[1]) = (kind, bytes.len() as u8);
        b[2..].copy_from_slice(bytes);
        self.size += b.len();
    }
}

/// What a router said.
struct Said {
    sort: Say,
    number: u32,
    whom: [u8; 6],
    gives: Ipv4Address,
    server: Ipv4Address,
    mask: Option<Ipv4Address>,
    router: Option<Ipv4Address>,
    lasts: u32,
    names: [Ipv4Address; SERVERS],
    times: [Ipv4Address; SERVERS],
}

impl Said {
    fn new(b: &[u8]) -> Option<Self> {
        if b.len() < BODY || b[..3] != [2, 1, 6] || b[MAGIC..BODY] != COOKIE {
            return None;
        }
        let address = |b: &[u8]| b.first_chunk::<4>().map(|a| Ipv4Address::from_octets(*a));
        let (mut sort, none) = (None, [NOWHERE; SERVERS]);
        let mut said = Said {
            sort: Say::Nak, number: u32::from_be_bytes([b[4], b[5], b[6], b[7]]), whom: [b[28], b[29], b[30], b[31], b[32], b[33]], gives: address(&b[16..])?,
            server: NOWHERE, mask: None, router: None, lasts: 3600, names: none, times: none,
        };
        let mut o = &b[BODY..];
        while let [kind, rest @ ..] = o {
            match kind {
                0 => o = rest,
                255 => break,
                _ => {
                    let size = *rest.first()? as usize;
                    let body = rest.get(1..1 + size)?;
                    o = &rest[1 + size..];
                    let list = |to: &mut [Ipv4Address]| to.iter_mut().zip(body.chunks_exact(4)).for_each(|(to, from)| *to = address(from).unwrap());
                    match (*kind, size) {
                        (1, 4) => said.mask = address(body),
                        (3, 4..) => said.router = address(body),
                        (6, _) => list(&mut said.names),
                        (42, _) => list(&mut said.times),
                        (51, 4) => said.lasts = u32::from_be_bytes([body[0], body[1], body[2], body[3]]),
                        (SERVER, 4) => said.server = address(body)?,
                        (SORT, 1) => sort = [Say::Offer, Say::Ack, Say::Nak].into_iter().find(|s| *s as u8 == body[0]),
                        _ => {}
                    }
                }
            }
        }
        said.sort = sort?;
        Some(said)
    }
}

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
        let mut m = Message { to, size: BODY };
        m.to[..300].fill(0); // some routers take no shorter ones
        m.to[..3].copy_from_slice(&[1, 1, 6]); // asks, over Ethernet, whose addresses have six bytes
        m.to[4..8].copy_from_slice(&self.number.to_be_bytes());
        m.to[8..10].copy_from_slice(&(((now - self.since) / SECOND).min(0xffff) as u16).to_be_bytes());
        m.to[12..16].copy_from_slice(&if self.step == Step::Keep { have } else { NOWHERE }.octets());
        m.to[28..34].copy_from_slice(&me);
        m.to[MAGIC..BODY].copy_from_slice(&COOKIE);
        m.put(SORT, &[what as u8]);
        m.put(61, &[1, me[0], me[1], me[2], me[3], me[4], me[5]]);
        if let Some(a) = address {
            m.put(50, &a.octets());
        }
        if let Some(a) = from {
            m.put(SERVER, &a.octets());
        }
        m.put(55, WANTED);
        m.put(57, &1472u16.to_be_bytes()); // the largest answer that has room
        m.put(12, b"buddy");
        m.to[m.size] = 255;
        let size = (m.size + 1).max(300);
        Some(size)
    }

    /// An answer. True when the place or its servers may be others now.
    pub fn heard(&mut self, bytes: &[u8], now: u64, luck: u64, me: [u8; 6]) -> bool {
        let Some(said) = Said::new(bytes) else { return false };
        let asks = !matches!(self.step, Step::Off | Step::Have);
        if !asks || said.number != self.number || said.whom != me {
            return false;
        }
        let from = said.server;
        // Whom we asked for its address is the one who gives it or not; another router may say what it likes.
        if self.step == Step::Take && from != self.from {
            return false;
        }
        match (said.sort, self.step) {
            (Say::Offer, Step::Look) if good(said.gives) && from != NOWHERE => {
                (self.offered, self.from) = (said.gives, from);
                let number = self.number;
                self.go(Step::Take, now, luck);
                self.number = number;
                false
            }
            (Say::Ack, Step::Take | Step::Again | Step::Keep) if good(said.gives) => {
                let Some(mask) = said.mask.filter(|m| m.to_bits().count_zeros() == m.to_bits().trailing_zeros()) else { return false };
                let lasts = said.lasts.max(60) as u64 * SECOND;
                self.place = Place { address: said.gives, mask, router: said.router.filter(|r| good(*r)) };
                self.ends = now + lasts;
                self.step = Step::Have;
                self.next = now + lasts / 2;
                (self.names, self.times) = (said.names, said.times);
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
