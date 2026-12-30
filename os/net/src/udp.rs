//! Datagrams: those that wait for a program, and those that come in pieces.
use crate::{Address, SECOND, wire::PACKET};
use smoltcp::storage::Assembler;
use smoltcp::wire::{Ipv4Address, checksum};

pub const HEAD: usize = 8;
pub const LARGEST: usize = 65507;
const NOTE: usize = 16; // before each that waits: from whom, to where, and how much

/// Datagrams that came for one socket, one after the other in a ring.
pub struct Queue {
    ring: &'static mut [u8],
    from: usize,
    size: usize,
    pub lost: usize,
}

impl Queue {
    pub fn new(ring: &'static mut [u8]) -> Self {
        Queue { ring, from: 0, size: 0, lost: 0 }
    }

    pub fn is_empty(&self) -> bool {
        self.size == 0
    }

    fn copy_in(&mut self, bytes: &[u8]) {
        let at = (self.from + self.size) % self.ring.len();
        let n = bytes.len().min(self.ring.len() - at);
        self.ring[at..at + n].copy_from_slice(&bytes[..n]);
        self.ring[..bytes.len() - n].copy_from_slice(&bytes[n..]);
        self.size += bytes.len();
    }

    /// One more, or it is lost when there is no room.
    pub fn put(&mut self, from: Address, to: Ipv4Address, bytes: &[u8]) -> bool {
        if NOTE + bytes.len() > self.ring.len() - self.size {
            self.lost += 1;
            return false;
        }
        let mut note = [0; NOTE];
        note[..4].copy_from_slice(&from.0.octets());
        note[4..6].copy_from_slice(&from.1.to_le_bytes());
        note[6..8].copy_from_slice(&(bytes.len() as u16).to_le_bytes());
        note[8..12].copy_from_slice(&to.octets());
        self.copy_in(&note);
        self.copy_in(bytes);
        true
    }

    fn part(&self, from: usize, size: usize) -> [&[u8]; 2] {
        let at = (self.from + from) % self.ring.len();
        let n = size.min(self.ring.len() - at);
        [&self.ring[at..at + n], &self.ring[..size - n]]
    }

    /// Hands over the oldest: from whom, to where, and what, in up to two parts.
    pub fn first(&self) -> Option<(Address, Ipv4Address, [&[u8]; 2])> {
        if self.size == 0 {
            return None;
        }
        let mut n = [0; NOTE];
        let [a, b] = self.part(0, NOTE);
        n[..a.len()].copy_from_slice(a);
        n[a.len()..].copy_from_slice(b);
        let from = (Ipv4Address::new(n[0], n[1], n[2], n[3]), u16::from_le_bytes([n[4], n[5]]));
        let size = u16::from_le_bytes([n[6], n[7]]) as usize;
        Some((from, Ipv4Address::new(n[8], n[9], n[10], n[11]), self.part(NOTE, size)))
    }

    pub fn drop_first(&mut self) {
        if let Some((_, _, [a, b])) = self.first() {
            let size = NOTE + a.len() + b.len();
            self.from = (self.from + size) % self.ring.len();
            self.size -= size;
        }
    }
}

/// Adds bytes, an even number of them but for the last time, to a sum.
pub fn add_sum(sum: u16, bytes: &[u8]) -> u16 {
    checksum::combine(&[sum, checksum::data(bytes)])
}

/// The sum over the addresses and what of the datagram is there.
pub fn sum(from: Ipv4Address, to: Ipv4Address, size: usize, bytes: &[u8]) -> u16 {
    checksum::combine(&[checksum::data(&from.octets()), checksum::data(&to.octets()), 17, size as u16, checksum::data(bytes)])
}

/// What is in a datagram, if it came whole.
pub fn right(from: Ipv4Address, to: Ipv4Address, b: &[u8]) -> Option<&[u8]> {
    let size = u16::from_be_bytes([*b.get(4)?, *b.get(5)?]) as usize;
    let whole = b.get(..size).filter(|_| size >= HEAD)?;
    (b[6..8] == [0, 0] || sum(from, to, size, whole) == 0xffff).then(|| &whole[HEAD..])
}

/// The head of a packet of ours.
pub fn ip_head(from: Ipv4Address, to: Ipv4Address, sort: u8, size: usize, number: u16, piece: u16, hops: u8) -> [u8; 20] {
    let mut h = [0; 20];
    h[0] = 0x45;
    h[2..4].copy_from_slice(&(size as u16).to_be_bytes());
    h[4..6].copy_from_slice(&number.to_be_bytes());
    h[6..8].copy_from_slice(&piece.to_be_bytes());
    (h[8], h[9]) = (hops, sort);
    h[12..16].copy_from_slice(&from.octets());
    h[16..20].copy_from_slice(&to.octets());
    let sum = !checksum::data(&h);
    h[10..12].copy_from_slice(&sum.to_be_bytes());
    h
}

/// So much of a datagram fits into each packet but the last: whole eights.
pub const PIECE: usize = (PACKET - 20) & !7;

const WHOLE: usize = 16 << 10; // shortcut: larger ones that come in pieces are lost; cameras send at most some 10 KB
const AT_ONCE: usize = 8;

/// A datagram whose pieces are still coming.
pub struct Pieces {
    key: (Ipv4Address, Ipv4Address, u16), // from, to, its number
    until: u64,                           // 0: free
    size: usize,                          // of the whole, once the last piece told
    there: Assembler,
    bytes: [u8; WHOLE],
}

pub fn pieces(home: &mut impl crate::Home) -> &'static mut [Pieces] {
    home.list(AT_ONCE, |_| Pieces { key: (Ipv4Address::UNSPECIFIED, Ipv4Address::UNSPECIFIED, 0), until: 0, size: 0, there: Assembler::new(), bytes: [0; WHOLE] })
}

/// Adds a piece. When it was the last that was missing, says which of them is whole now.
pub fn add_piece(all: &mut [Pieces], now: u64, key: (Ipv4Address, Ipv4Address, u16), at: usize, more: bool, bytes: &[u8]) -> Option<usize> {
    let i = match all.iter().position(|p| p.until > now && p.key == key) {
        Some(i) => i,
        None => {
            // A new one, in the place of the one that waits the longest.
            let i = (0..all.len()).min_by_key(|i| all[*i].until)?;
            let p = &mut all[i];
            (p.key, p.until, p.size) = (key, now + 5 * SECOND, 0);
            p.there.clear();
            i
        }
    };
    let p = &mut all[i];
    let end = at + bytes.len();
    let fits = end <= WHOLE && !bytes.is_empty() && (!more || bytes.len().is_multiple_of(8)) && (p.size == 0 || end <= p.size);
    if !fits || p.there.add(at, bytes.len()).is_err() {
        p.until = 0;
        return None;
    }
    p.bytes[at..end].copy_from_slice(bytes);
    if !more {
        p.size = end;
    }
    let whole = p.size > 0 && p.there.peek_front() >= p.size;
    if whole {
        p.until = 0;
    }
    whole.then_some(i)
}

impl Pieces {
    pub fn whole(&self) -> &[u8] {
        &self.bytes[..self.size]
    }
}

/// Writes the heads before what is there from byte 28 on.
pub fn wrap(packet: &mut [u8], from: Address, to: Address, hops: u8) {
    let size = packet.len();
    packet[..20].copy_from_slice(&ip_head(from.0, to.0, 17, size, 0, 0x4000, hops));
    head(&mut packet[20..], from, to, size - 20);
    let s = !sum(from.0, to.0, size - 20, &packet[20..]);
    packet[26..28].copy_from_slice(&if s == 0 { 0xffff } else { s }.to_be_bytes());
}

pub fn head(b: &mut [u8], from: Address, to: Address, size: usize) {
    b[..2].copy_from_slice(&from.1.to_be_bytes());
    b[2..4].copy_from_slice(&to.1.to_be_bytes());
    b[4..6].copy_from_slice(&(size as u16).to_be_bytes());
    b[6..8].fill(0);
}
