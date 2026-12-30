//! The sum that packets carry (RFC 1071).
use crate::Ipv4Address;

/// Over an even number of bytes, or the last ones.
pub fn data(b: &[u8]) -> u16 {
    let (fours, rest) = b.as_chunks::<4>();
    // More than fits into a packet is never added, so nothing runs over.
    let mut sum: u64 = fours.iter().map(|w| u32::from_ne_bytes(*w) as u64).sum();
    let mut last = [0; 4];
    last[..rest.len()].copy_from_slice(rest);
    sum += u32::from_ne_bytes(last) as u64;
    while sum >> 16 != 0 {
        sum = (sum & 0xffff) + (sum >> 16);
    }
    u16::from_be(sum as u16)
}

pub fn combine(sums: &[u16]) -> u16 {
    let mut sum: u32 = sums.iter().map(|s| *s as u32).sum();
    while sum >> 16 != 0 {
        sum = (sum & 0xffff) + (sum >> 16);
    }
    sum as u16
}

/// Over what a packet carries, and between whom.
pub fn over(from: Ipv4Address, to: Ipv4Address, sort: u8, b: &[u8]) -> u16 {
    combine(&[data(&from.octets()), data(&to.octets()), sort as u16, b.len() as u16, data(b)])
}
