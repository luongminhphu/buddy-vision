//! The way to the wire: which machine in the house has which address (ARP), and frames around the packets that go there.
use crate::{Going, Ipv4Address, SECOND};

pub const HEAD: usize = 14; // of a frame
pub const MOST: usize = 1514; // a frame
pub const PACKET: usize = MOST - HEAD;
const ALL: [u8; 6] = [0xff; 6];

const SORTS: [u8; 6] = [0, 1, 8, 0, 6, 4]; // Ethernet, IPv4, and how long their addresses are
const ASKS: u8 = 1;
const TELLS: u8 = 2;

const NEIGHBOURS: usize = 1024; // a power of 2
const NEAR: usize = 8; // so many places where one may stand
const HELD: usize = 64;
const TRIES: u8 = 3;
/// How long an answer counts. Then it is asked for again, and still used meanwhile.
const FRESH: u64 = 60 * SECOND;

/// Where this machine is. All zero means nowhere yet.
#[derive(Clone, Copy, PartialEq, Debug)]
pub struct Place {
    pub address: Ipv4Address,
    pub mask: Ipv4Address,
    pub router: Option<Ipv4Address>,
}

pub const NOWHERE: Ipv4Address = Ipv4Address::UNSPECIFIED;

impl Place {
    pub const NONE: Place = Place { address: NOWHERE, mask: NOWHERE, router: None };

    fn near(&self, to: Ipv4Address) -> bool {
        to.to_bits() & self.mask.to_bits() == self.address.to_bits() & self.mask.to_bits()
    }

    pub fn everyone(&self) -> Ipv4Address {
        Ipv4Address::from_bits(self.address.to_bits() | !self.mask.to_bits())
    }

    pub fn is_everyone(&self, to: Ipv4Address) -> bool {
        to.is_broadcast() || self.address != NOWHERE && to == self.everyone()
    }

    /// Who takes a packet for that address: the machine itself, or the router.
    pub fn next(&self, to: Ipv4Address) -> Option<Ipv4Address> {
        if self.near(to) { Some(to) } else { self.router }
    }
}

#[derive(Clone, Copy)]
struct Neighbour {
    address: Ipv4Address, // NOWHERE is a free place
    card: Option<[u8; 6]>,
    tries: u8,  // how often it was asked for since the last answer
    again: u64, // when to ask again, or to forget it
    held: usize, // a packet that waits for the answer, plus 1
}

struct Held {
    taken: bool,
    size: usize,
    bytes: [u8; MOST],
}

pub struct Wire<O: Going> {
    pub out: O,
    pub me: [u8; 6],
    pub place: Place,
    pub now: u64,
    neighbours: &'static mut [Neighbour],
    held: &'static mut [Held],
    next: u64, // no neighbour needs anything before
    /// The card had no room for something.
    pub full: bool,
}

impl<O: Going> Wire<O> {
    pub fn new(out: O, me: [u8; 6], home: &mut impl crate::Home) -> Self {
        let free = Neighbour { address: NOWHERE, card: None, tries: 0, again: 0, held: 0 };
        Wire {
            out,
            me,
            place: Place::NONE,
            now: 0,
            neighbours: home.list(NEIGHBOURS, |_| free),
            held: home.list(HELD, |_| Held { taken: false, size: 0, bytes: [0; MOST] }),
            next: u64::MAX,
            full: false,
        }
    }

    /// Sends a frame, if the card has room for it now.
    fn frame(&mut self, to: [u8; 6], sort: u16, size: usize, fill: impl FnOnce(&mut [u8])) -> bool {
        let Some(room) = self.out.room() else {
            self.full = true;
            return false;
        };
        room[..6].copy_from_slice(&to);
        room[6..12].copy_from_slice(&self.me);
        room[12..14].copy_from_slice(&sort.to_be_bytes());
        fill(&mut room[HEAD..HEAD + size]);
        self.out.send(HEAD + size);
        true
    }

    fn ask(&mut self, address: Ipv4Address, card: Option<[u8; 6]>) {
        self.arp(ASKS, card.unwrap_or(ALL), [0; 6], address);
    }

    fn arp(&mut self, operation: u8, to: [u8; 6], card: [u8; 6], address: Ipv4Address) -> bool {
        let (me, here) = (self.me, self.place.address);
        self.frame(to, 0x0806, 28, |b| {
            b[..8].copy_from_slice(&[SORTS[0], SORTS[1], SORTS[2], SORTS[3], SORTS[4], SORTS[5], 0, operation]);
            b[8..14].copy_from_slice(&me);
            b[14..18].copy_from_slice(&here.octets());
            b[18..24].copy_from_slice(&card);
            b[24..28].copy_from_slice(&address.octets());
        })
    }

    /// Tells everyone in the house that this address is here now.
    pub fn announce(&mut self) {
        self.arp(ASKS, ALL, [0; 6], self.place.address);
    }

    fn find(&self, address: Ipv4Address) -> Option<usize> {
        (0..NEAR).map(|i| (address.to_bits() as usize + i) % NEIGHBOURS).find(|i| self.neighbours[*i].address == address)
    }

    fn forget(&mut self, i: usize) {
        let n = &mut self.neighbours[i];
        n.address = NOWHERE;
        if let Some(h) = core::mem::take(&mut n.held).checked_sub(1) {
            self.held[h].taken = false;
        }
    }

    /// Something that somebody said about who is where.
    pub fn heard(&mut self, bytes: &[u8]) {
        let Some(b) = bytes.first_chunk::<28>().filter(|b| b[..6] == SORTS && b[6] == 0 && matches!(b[7], ASKS | TELLS)) else { return };
        let address = |at: usize| Ipv4Address::new(b[at], b[at + 1], b[at + 2], b[at + 3]);
        let (from, to, card) = (address(14), address(24), [b[8], b[9], b[10], b[11], b[12], b[13]]);
        if self.place.address == NOWHERE || from == self.place.address || card[0] & 1 != 0 || !self.place.near(from) || from == NOWHERE || self.place.is_everyone(from) {
            return;
        }
        // Known ones may move to another card. New ones are of interest only when they speak to us.
        let to_us = to == self.place.address;
        let there = self.find(from);
        if to_us || there.is_some() {
            let i = there.unwrap_or_else(|| self.place_for(from));
            let n = &mut self.neighbours[i];
            (n.card, n.tries, n.again) = (Some(card), 0, self.now + FRESH);
            self.next = self.next.min(self.now + FRESH);
            if let Some(h) = core::mem::take(&mut n.held).checked_sub(1) {
                self.let_go(h, card);
            }
        }
        if to_us && b[7] == ASKS {
            self.arp(TELLS, card, card, from);
        }
    }

    /// Sends what waited for an answer.
    fn let_go(&mut self, h: usize, card: [u8; 6]) {
        self.held[h].taken = false;
        let size = self.held[h].size;
        if let Some(room) = self.out.room() {
            room[..size].copy_from_slice(&self.held[h].bytes[..size]);
            room[..6].copy_from_slice(&card);
            self.out.send(size);
        }
    }

    /// Takes a place for a new neighbour, if need be that of the one not heard of for the longest time.
    fn place_for(&mut self, address: Ipv4Address) -> usize {
        let places = (0..NEAR).map(|i| (address.to_bits() as usize + i) % NEIGHBOURS);
        let i = places.min_by_key(|i| if self.neighbours[*i].address == NOWHERE { 0 } else { self.neighbours[*i].again }).unwrap();
        self.forget(i);
        self.neighbours[i] = Neighbour { address, card: None, tries: 0, again: 0, held: 0 };
        i
    }

    /// Sends a packet to whoever has to take it, or nothing when the card has no room. One whose way is not known waits
    /// for the answer, and only the newest one does. When it cannot be filled in, nothing is sent either.
    pub fn packet<R>(&mut self, size: usize, fill: impl FnOnce(&mut [u8]) -> Option<R>) -> Option<Option<R>> {
        let Some(room) = self.out.room() else {
            self.full = true;
            return None;
        };
        let Some(r) = fill(&mut room[HEAD..HEAD + size]) else { return Some(None) };
        let o: [u8; 4] = room[HEAD + 16..HEAD + 20].try_into().unwrap();
        room[6..12].copy_from_slice(&self.me);
        room[12..14].copy_from_slice(&[8, 0]);
        let to = Ipv4Address::from_octets(o);
        let next = self.place.next(to);
        let card = if to.is_multicast() {
            Some([1, 0, 0x5e, o[1] & 0x7f, o[2], o[3]])
        } else if self.place.is_everyone(to) {
            Some(ALL)
        } else {
            next.and_then(|n| self.neighbours[self.find(n)?].card)
        };
        if let Some(card) = card {
            self.out.room().unwrap()[..6].copy_from_slice(&card);
            self.out.send(HEAD + size);
            return Some(Some(r));
        }
        let Some(next) = next else { return Some(Some(r)) }; // lost, as on a wire
        let i = self.find(next).unwrap_or_else(|| self.place_for(next));
        if let Some(h) = self.neighbours[i].held.checked_sub(1).or_else(|| self.held.iter().position(|h| !h.taken)) {
            let held = &mut self.held[h];
            (held.taken, held.size) = (true, HEAD + size);
            held.bytes[..HEAD + size].copy_from_slice(&self.out.room().unwrap()[..HEAD + size]);
            self.neighbours[i].held = h + 1;
        }
        let n = &mut self.neighbours[i];
        if n.tries == 0 {
            (n.tries, n.again) = (1, self.now + SECOND);
            self.next = self.next.min(n.again);
            self.ask(next, None);
        }
        Some(Some(r))
    }

    /// A packet for everyone on the wire, also while there is no address.
    pub fn to_all(&mut self, packet: &[u8]) {
        self.frame(ALL, 0x0800, packet.len(), |b| b.copy_from_slice(packet));
    }

    /// Asks again for those that did not answer or were not asked for long, and tells of those that never do.
    pub fn tick(&mut self, mut lost: impl FnMut(Ipv4Address)) {
        if self.now < self.next {
            return;
        }
        self.next = u64::MAX;
        let mut work = 16; // in one visit: to ask is one, and to tell of one that is lost 8
        for i in 0..NEIGHBOURS {
            let n = self.neighbours[i];
            if n.address == NOWHERE {
                continue;
            }
            if n.again <= self.now && work > 0 {
                if n.tries >= TRIES || self.place.address == NOWHERE {
                    work = work.max(8) - 8;
                    self.forget(i);
                    lost(n.address);
                    continue;
                }
                work -= 1;
                self.neighbours[i].tries += 1;
                self.neighbours[i].again = self.now + SECOND;
                self.ask(n.address, n.card);
            }
            self.next = self.next.min(self.neighbours[i].again);
        }
    }

    pub fn until(&self) -> u64 {
        self.next
    }

    /// Everything known about others is wrong in another place.
    pub fn moved(&mut self, place: Place) {
        for i in 0..NEIGHBOURS {
            self.forget(i);
        }
        self.place = place;
    }

    /// Who is known: address and card.
    pub fn known(&self) -> impl Iterator<Item = (Ipv4Address, [u8; 6])> {
        self.neighbours.iter().filter(|n| n.address != NOWHERE).filter_map(|n| Some((n.address, n.card?)))
    }
}
