//! Asks others what time it is (SNTP): a Raspberry Pi has no clock that goes on without power.
use crate::{SECOND, dhcp::SERVERS, wire::NOWHERE};
use smoltcp::wire::Ipv4Address;

pub const PORT: u16 = 123;
const SIZE: usize = 48;
/// When the router names none: two of Cloudflare's and two of Google's, which keep these addresses for good.
const PUBLIC: [Ipv4Address; 4] = [Ipv4Address::new(162, 159, 200, 1), Ipv4Address::new(216, 239, 35, 0), Ipv4Address::new(162, 159, 200, 123), Ipv4Address::new(216, 239, 35, 4)];
const EVERY: u64 = 1024 * SECOND; // a machine's clock goes wrong by some 50 ms meanwhile
const FROM_1900: u64 = 2_208_988_800;

pub struct Time {
    pub next: u64,
    tries: usize,
    sent: u64, // 0: nothing is on its way
    word: u64, // what an answer has to bring back
    asked: Ipv4Address,
    pub port: u16,
}

impl Time {
    pub fn new() -> Self {
        Time { next: u64::MAX, tries: 0, sent: 0, word: 0, asked: NOWHERE, port: 0 }
    }

    pub fn begin(&mut self, now: u64) {
        (self.next, self.tries, self.sent) = (now, 0, 0);
    }

    /// A question, if it is time for one, and for whom.
    pub fn tick(&mut self, now: u64, luck: u64, port: u16, servers: &[Ipv4Address; SERVERS]) -> Option<([u8; SIZE], Ipv4Address)> {
        if now < self.next {
            return None;
        }
        let near = servers.iter().filter(|s| **s != NOWHERE);
        let all = near.clone().count() + PUBLIC.len();
        self.asked = *near.chain(&PUBLIC).nth(self.tries % all)?;
        self.next = now + (SECOND << (self.tries / all + 1).min(6));
        self.tries += 1;
        (self.sent, self.word, self.port) = (now, luck, port);
        let mut b = [0; SIZE];
        b[0] = 0x23;
        b[40..].copy_from_slice(&luck.to_be_bytes());
        Some((b, self.asked))
    }

    /// The nanoseconds since 1970 now, if this is the answer that is waited for.
    pub fn heard(&mut self, from: Ipv4Address, b: &[u8], now: u64) -> Option<u64> {
        if self.sent == 0 || from != self.asked || b.len() < SIZE || b[24..32] != self.word.to_be_bytes() {
            return None;
        }
        let number = |at: usize| u32::from_be_bytes(b[at..at + 4].try_into().unwrap()) as u64;
        // From 2036 on they count from 0 again.
        let ns = |at: usize| (number(at) + if number(at) < 1 << 31 { 1 << 32 } else { 0 }).checked_sub(FROM_1900).map(|s| s * SECOND + (number(at + 4) * SECOND >> 32));
        let (way, there) = (now - self.sent, ns(40)?.checked_sub(ns(32)?)?);
        let knows = b[0] & 7 == 4 && b[0] >> 6 != 3 && (1..16).contains(&b[1]) && number(40) != 0;
        if !knows || way > SECOND || there > way {
            return None;
        }
        (self.sent, self.tries, self.next) = (0, 0, now + EVERY);
        Some(ns(40)? + (way - there) / 2)
    }
}
