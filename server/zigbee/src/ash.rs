//! ASH, the framing between a host and a Silicon Labs stick on a serial line (Silicon Labs UG101).
//! The host here keeps one frame of its own under way at a time, because EZSP asks one thing at a time.

use std::collections::VecDeque;
use std::time::{Duration, Instant};

const FLAG: u8 = 0x7E;
const ESCAPE: u8 = 0x7D;
const XON: u8 = 0x11;
const XOFF: u8 = 0x13;
const SUBSTITUTE: u8 = 0x18;
const CANCEL: u8 = 0x1A;
const RST: u8 = 0xC0;
const RSTACK: u8 = 0xC1;
const ERROR: u8 = 0xC2;

/// Longer than any EZSP frame; what is longer is noise.
const LONGEST: usize = 256;
const RESET_WAIT: Duration = Duration::from_millis(3200);
const RESETS: u8 = 5;
const SENDS: u8 = 6;
const ACK_MIN: Duration = Duration::from_millis(400);
const ACK_MAX: Duration = Duration::from_millis(3200);

pub fn crc(data: &[u8]) -> u16 {
    data.iter().fold(0xFFFF, |crc, &byte| {
        (0..8).fold(crc ^ (u16::from(byte) << 8), |c, _| if c & 0x8000 != 0 { (c << 1) ^ 0x1021 } else { c << 1 })
    })
}

/// The data field is XORed with a fixed sequence, so that it rarely holds reserved bytes.
pub fn randomise(data: &mut [u8]) {
    let mut r = 0x42u8;
    for byte in data {
        *byte ^= r;
        r = if r & 1 == 0 { r >> 1 } else { (r >> 1) ^ 0xB8 };
    }
}

/// A whole frame as it goes over the line: control and data, CRC, stuffed, flag.
pub fn frame(control: u8, data: &[u8], out: &mut Vec<u8>) {
    let mut whole = vec![control];
    whole.extend_from_slice(data);
    let sum = crc(&whole);
    whole.extend_from_slice(&sum.to_be_bytes());
    for byte in whole {
        if matches!(byte, FLAG | ESCAPE | XON | XOFF | SUBSTITUTE | CANCEL) {
            out.extend_from_slice(&[ESCAPE, byte ^ 0x20]);
        } else {
            out.push(byte);
        }
    }
    out.push(FLAG);
}

#[derive(Debug, PartialEq)]
pub enum Trouble {
    /// Nothing answers, not even to a reset.
    Silent,
    /// The stick started anew by itself, and has forgotten all we told it.
    Restarted,
    /// The stick gave up, with its own code.
    Gave(u8),
}

struct Unacked {
    number: u8,
    data: Vec<u8>, // randomised
    since: Instant,
    sends: u8,
}

pub struct Ash {
    /// Bytes to write to the port.
    pub out: Vec<u8>,
    /// EZSP frames from the stick, in order.
    pub got: VecDeque<Vec<u8>>,
    connected: bool,
    reset_at: Instant,
    resets: u8,
    next: u8,   // number of our next frame
    expect: u8, // number of its next frame
    refused: bool,
    unacked: Option<Unacked>,
    queue: VecDeque<Vec<u8>>,
    timeout: Duration,
    inbox: Vec<u8>,
    escaped: bool,
    spoilt: bool,
}

impl Ash {
    /// Starts by asking the stick to reset.
    pub fn new(now: Instant) -> Ash {
        let mut ash = Ash {
            out: Vec::new(), got: VecDeque::new(), connected: false, reset_at: now, resets: 0, next: 0, expect: 0,
            refused: false, unacked: None, queue: VecDeque::new(), timeout: Duration::from_millis(1600),
            inbox: Vec::new(), escaped: false, spoilt: false,
        };
        ash.reset(now);
        ash
    }

    fn reset(&mut self, now: Instant) {
        self.reset_at = now;
        self.resets += 1;
        self.out.push(CANCEL);
        frame(RST, &[], &mut self.out);
    }

    pub fn connected(&self) -> bool {
        self.connected
    }

    pub fn send(&mut self, data: &[u8], now: Instant) {
        let mut data = data.to_vec();
        randomise(&mut data);
        self.queue.push_back(data);
        self.flush(now);
    }

    fn flush(&mut self, now: Instant) {
        if self.unacked.is_none() && let Some(data) = self.queue.pop_front() {
            frame((self.next << 4) | self.expect, &data, &mut self.out);
            self.unacked = Some(Unacked { number: self.next, data, since: now, sends: 1 });
            self.next = (self.next + 1) & 7;
        }
    }

    fn again(&mut self, now: Instant) -> Result<(), Trouble> {
        if let Some(u) = &mut self.unacked {
            u.sends += 1;
            if u.sends > SENDS {
                return Err(Trouble::Silent);
            }
            u.since = now;
            frame((u.number << 4) | 0x08 | self.expect, &u.data, &mut self.out);
        }
        Ok(())
    }

    fn acked(&mut self, ack: u8, now: Instant) {
        if let Some(u) = &self.unacked && ack == (u.number + 1) & 7 {
            if u.sends == 1 {
                self.timeout = (self.timeout * 7 / 8 + (now - u.since) / 2).clamp(ACK_MIN, ACK_MAX);
            }
            self.unacked = None;
            self.flush(now);
        }
    }

    pub fn tick(&mut self, now: Instant) -> Result<(), Trouble> {
        if !self.connected {
            if now - self.reset_at >= RESET_WAIT {
                if self.resets >= RESETS {
                    return Err(Trouble::Silent);
                }
                self.reset(now);
            }
        } else if let Some(u) = &self.unacked && now - u.since >= self.timeout {
            self.timeout = (self.timeout * 2).min(ACK_MAX);
            self.again(now)?;
        }
        Ok(())
    }

    pub fn input(&mut self, bytes: &[u8], now: Instant) -> Result<(), Trouble> {
        for &byte in bytes {
            match byte {
                FLAG => {
                    let whole = std::mem::take(&mut self.inbox);
                    let spoilt = std::mem::take(&mut self.spoilt);
                    self.escaped = false;
                    if !spoilt && !whole.is_empty() {
                        self.take(&whole, now)?;
                    } else if spoilt {
                        self.refuse();
                    }
                }
                CANCEL => {
                    self.inbox.clear();
                    (self.escaped, self.spoilt) = (false, false);
                }
                SUBSTITUTE => self.spoilt = true,
                XON | XOFF => {}
                ESCAPE => self.escaped = true,
                _ if self.inbox.len() >= LONGEST => self.spoilt = true,
                _ => {
                    self.inbox.push(if std::mem::take(&mut self.escaped) { byte ^ 0x20 } else { byte });
                }
            }
        }
        Ok(())
    }

    /// Asks once for what got lost; the stick then sends it again.
    fn refuse(&mut self) {
        if self.connected && !std::mem::replace(&mut self.refused, true) {
            frame(0xA0 | self.expect, &[], &mut self.out);
        }
    }

    fn take(&mut self, whole: &[u8], now: Instant) -> Result<(), Trouble> {
        if whole.len() < 3 || crc(&whole[..whole.len() - 2]).to_be_bytes() != whole[whole.len() - 2..] {
            self.refuse();
            return Ok(());
        }
        let (control, data) = (whole[0], &whole[1..whole.len() - 2]);
        match control {
            RSTACK if data.len() == 2 && data[0] == 2 => {
                if self.connected {
                    return Err(Trouble::Restarted);
                }
                self.connected = true;
            }
            _ if !self.connected => {}
            ERROR if data.len() == 2 => return Err(Trouble::Gave(data[1])),
            _ if control & 0x80 == 0 && data.len() >= 3 => {
                self.acked(control & 7, now);
                let number = (control >> 4) & 7;
                if number == self.expect {
                    let mut data = data.to_vec();
                    randomise(&mut data);
                    self.got.push_back(data);
                    self.expect = (self.expect + 1) & 7;
                    self.refused = false;
                    frame(0x80 | self.expect, &[], &mut self.out);
                } else if control & 0x08 != 0 {
                    frame(0x80 | self.expect, &[], &mut self.out); // one we have: our ACK got lost
                } else {
                    self.refuse();
                }
            }
            _ if control & 0xE0 == 0x80 && data.is_empty() => self.acked(control & 7, now),
            _ if control & 0xE0 == 0xA0 && data.is_empty() => {
                self.acked(control & 7, now);
                self.again(now)?;
            }
            _ => {}
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn framed(control: u8, data: &[u8]) -> Vec<u8> {
        let mut out = Vec::new();
        frame(control, data, &mut out);
        out
    }

    /// The examples of UG101.
    #[test]
    fn vectors_of_the_guide() {
        assert_eq!(framed(0xC0, &[]), [0xC0, 0x38, 0xBC, 0x7E]);
        assert_eq!(framed(0xC1, &[0x02, 0x02]), [0xC1, 0x02, 0x02, 0x9B, 0x7B, 0x7E]);
        assert_eq!(framed(0x81, &[]), [0x81, 0x60, 0x59, 0x7E]);
        assert_eq!(framed(0x8E, &[]), [0x8E, 0x91, 0xB6, 0x7E]);
        assert_eq!(framed(0xA6, &[]), [0xA6, 0x34, 0xDC, 0x7E]);
        assert_eq!(framed(0xAD, &[]), [0xAD, 0x85, 0xB7, 0x7E]);
        assert_eq!(framed(0x25, &[0, 0, 0, 2]), [0x25, 0, 0, 0, 2, ESCAPE, 0x3A, 0xAD, 0x7E]); // its CRC 1AAD, stuffed
        let mut zeros = [0u8; 5];
        randomise(&mut zeros);
        assert_eq!(zeros, [0x42, 0x21, 0xA8, 0x54, 0x2A]);
        // every reserved byte is stuffed
        assert_eq!(framed(0x7E, &[0x7D, 0x11, 0x13, 0x18, 0x1A])[..12], [0x7D, 0x5E, 0x7D, 0x5D, 0x7D, 0x31, 0x7D, 0x33, 0x7D, 0x38, 0x7D, 0x3A]);
    }
}
