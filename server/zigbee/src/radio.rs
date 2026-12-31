//! What the rest asks of a radio, whatever chip is in the stick. Silicon Labs (ember.rs) is the first; a driver
//! for Texas Instruments' ZNP is another one of these.

use std::os::fd::RawFd;

#[derive(Debug)]
pub enum Fail {
    /// The stick is not there, or does not answer.
    Gone(String),
    /// It started anew by itself: start() again.
    Restarted,
    /// It speaks something we don't.
    Unsupported(String),
    /// The stick does not take over a frame counter; it carries what is to be remembered of it.
    Counter(String),
    /// The radio refused something we need.
    Refused(String),
}

/// What it takes to be the coordinator of one network. The key and the link key are secrets: never print them.
#[derive(Clone)]
pub struct Network {
    pub pan: u16,
    pub extended_pan: [u8; 8], // as the radio holds it
    pub channel: u8,
    pub update_id: u8,
    pub key: [u8; 16],
    pub key_sequence: u8,
    /// No frame may ever be sent twice with the same number: devices drop it.
    pub counter: u32,
    pub link_key: [u8; 16],
}

pub struct Started {
    pub network: Network,
    pub ieee: u64,
    pub formed: bool,
    /// The stick did not take over the frame counter it was given.
    pub behind: bool,
}

/// A message to or from a device.
pub struct Message {
    pub nwk: u16,
    pub profile: u16,
    pub cluster: u16,
    pub source: u8,
    pub destination: u8,
    pub data: Vec<u8>,
    /// To everybody of a kind: only ever said with this, never guessed from an address.
    pub broadcast: bool,
}

/// An address of one device, not the coordinator's own and not one of the broadcast ones.
pub fn unicast(nwk: u16) -> bool {
    nwk != 0 && nwk < 0xFFF8
}

pub enum Event {
    Message(Message),
    /// Whether a message with this tag arrived.
    Sent { tag: u8, ok: bool },
    Joined { nwk: u16, ieee: u64, new: bool },
    Left { ieee: u64 },
    /// The stack changed something of the network by itself, or may have.
    Changed,
    /// The network went down under us.
    Down,
}

pub trait Radio {
    fn fd(&self) -> RawFd;
    /// Takes up `want`, or the network the stick has when there is none wanted, or, if it may, forms one.
    /// `ignored` names the stick and firmware that once did not take the counter: not formed with again.
    fn start(&mut self, want: Option<&Network>, may_form: bool, ignored: Option<&str>) -> Result<Started, Fail>;
    /// Lets new devices in for some seconds; 0 closes. With a device and its own key only that one gets in.
    fn permit(&mut self, seconds: u8, only: Option<(u64, [u8; 16])>) -> Result<(), Fail>;
    /// false: the radio would not take it.
    fn send(&mut self, message: &Message, tag: u8) -> Result<bool, Fail>;
    fn poll(&mut self) -> Result<Vec<Event>, Fail>;
    /// Whether poll() has something without the port having anything.
    fn waiting(&self) -> bool;
    /// PAN id, channel, update id and frame counter as they are now.
    fn look(&mut self) -> Result<(u16, u8, u8, u32), Fail>;
    /// Of the stick's protocol, for the backup.
    fn version(&self) -> u8;
}

/// Reads little-endian fields; None where the bytes run out, whatever a device claims.
pub struct Reader<'a>(pub &'a [u8]);

impl<'a> Reader<'a> {
    pub fn bytes(&mut self, n: usize) -> Option<&'a [u8]> {
        let (head, tail) = self.0.split_at_checked(n)?;
        self.0 = tail;
        Some(head)
    }
    pub fn array<const N: usize>(&mut self) -> Option<[u8; N]> {
        self.bytes(N)?.try_into().ok()
    }
    pub fn u8(&mut self) -> Option<u8> {
        self.array::<1>().map(|b| b[0])
    }
    pub fn u16(&mut self) -> Option<u16> {
        self.array().map(u16::from_le_bytes)
    }
    pub fn u32(&mut self) -> Option<u32> {
        self.array().map(u32::from_le_bytes)
    }
    pub fn u64(&mut self) -> Option<u64> {
        self.array().map(u64::from_le_bytes)
    }
    /// A number of 1 to 8 bytes.
    pub fn uint(&mut self, n: usize) -> Option<u64> {
        let b = self.bytes(n)?;
        (n <= 8).then(|| b.iter().rev().fold(0, |v, &x| v << 8 | u64::from(x)))
    }
}

pub fn random<const N: usize>() -> [u8; N] {
    let mut out = [0; N];
    // the kernel's generator; a short answer is not possible for so few bytes
    let got = unsafe { libc::getrandom(out.as_mut_ptr().cast(), N, 0) };
    assert_eq!(got, N as isize, "no random numbers");
    out
}
