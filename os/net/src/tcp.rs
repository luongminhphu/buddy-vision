//! One connection (TCP: RFC 9293, with 7323 for large windows and times, 2018 and 2883 for what arrived out of order, 5961
//! against those who guess, 8985 to find what was lost). It knows both ends of its row of bytes and nothing of cards or
//! programs: it hears what came, and is asked again and again for the next packet that should go out.
//!
//! What is on its way is remembered packet by packet. A packet counts as lost when one that went out later has arrived and
//! some time has gone by since. So what is missing goes out again after one time there and back, however much it is, and
//! nothing that arrived goes twice.
use core::cell::UnsafeCell;
use crate::{Address, BLOCK, SECOND, checksum, pace::{Pace, Sample}, ranges::Ranges, udp, wire::PACKET};

const MS: u64 = SECOND / 1000;
/// So much waits in each direction. At 100 ms there and back that lets 20 Mbit/s through, and half as much when packets
/// are lost all the time.
pub const HALF: usize = 256 << 10;
const SCALE: u8 = 3; // the window counts by eights, or HALF would not fit into it
/// Packets on their way at once.
/// shortcut: very many small ones wait for each other; larger when a program sends such
const FLYING: usize = 256;
const _: () = assert!(2 * HALF + FLYING * size_of::<Sent>() <= BLOCK);
const GAPS: usize = 32;

const HEAD: usize = 20;
const TIMES: usize = 12;
const LARGEST: u32 = (PACKET - 20 - HEAD) as u32;
const SMALLEST: u32 = 536; // whoever says nothing takes that much
const LEAST: u32 = 64; // and nobody means less

const FIRST_WAIT: u64 = SECOND;
const LEAST_WAIT: u64 = 200 * MS;
const MOST_WAIT: u64 = 30 * SECOND; // a few times shorter than what counts as gone, or one lost question would end it
/// An answer may wait so long for something to go with it.
const ANSWER: u64 = 40 * MS;
/// How long one that has ended waits for stray packets. Others wait a minute; its room is worth more here, and the numbers
/// that connections begin with keep old packets out of new ones.
const STRAYS: u64 = 10 * SECOND;
const AGE: u64 = 24 * 86400 * SECOND; // times older than that say nothing any more

#[derive(Clone, Copy, PartialEq, Debug)]
pub enum State {
    Closed,
    SynSent,
    SynReceived,
    Established,
    FinWait1,
    FinWait2,
    CloseWait,
    Closing,
    LastAck,
    TimeWait,
}
use State::*;

const FIN: u8 = 1;
const SYN: u8 = 2;
const RST: u8 = 4;
const PSH: u8 = 8;
const ACK: u8 = 16;

fn before(a: u32, b: u32) -> bool {
    (a.wrapping_sub(b) as i32) < 0
}

fn last(a: u32, b: u32) -> u32 {
    if before(a, b) { b } else { a }
}

/// Whether one went after another: when, and where it ends.
fn later(a: (u64, u32), b: (u64, u32)) -> bool {
    a.0 > b.0 || a.0 == b.0 && before(b.1, a.1)
}

/// A packet that came.
pub struct Said<'a> {
    pub from: Address,
    pub to: Address,
    pub seq: u32,
    ack: u32,
    flags: u8,
    window: u16,
    largest: Option<u16>,
    scale: Option<u8>,
    gaps: bool, // it can say what arrived out of order
    there: ([(u32, u32); 4], usize),
    times: Option<(u32, u32)>, // of the other, and the one of ours that it answers
    data: &'a [u8],
}

fn two(b: &[u8]) -> u16 {
    u16::from_be_bytes([b[0], b[1]])
}

fn four(b: &[u8]) -> u32 {
    u32::from_be_bytes([b[0], b[1], b[2], b[3]])
}

impl<'a> Said<'a> {
    pub fn new(from: crate::Ipv4Address, to: crate::Ipv4Address, b: &'a [u8]) -> Option<Self> {
        let head = b.get(12).map_or(0, |n| (n >> 4) as usize * 4);
        if head < HEAD || b.len() < head || checksum::over(from, to, 6, b) != 0xffff || two(b) == 0 || two(&b[2..]) == 0 {
            return None;
        }
        let mut s = Said {
            from: (from, two(b)), to: (to, two(&b[2..])), seq: four(&b[4..]), ack: four(&b[8..]), flags: b[13], window: two(&b[14..]),
            largest: None, scale: None, gaps: false, there: ([(0, 0); 4], 0), times: None, data: &b[head..],
        };
        let mut o = &b[HEAD..head];
        while let [kind, rest @ ..] = o {
            match kind {
                0 => break,
                1 => o = rest,
                _ => {
                    let size = rest.first().map_or(0, |n| *n as usize);
                    let Some(body) = o.get(2..size) else { break }; // what makes no sense, and all after it, says nothing
                    match (kind, body.len()) {
                        (2, 2) => s.largest = Some(two(body)),
                        (3, 1) => s.scale = Some(body[0].min(14)),
                        (4, 0) => s.gaps = true,
                        (5, 8 | 16 | 24 | 32) => {
                            for (to, from) in s.there.0.iter_mut().zip(body.chunks_exact(8)) {
                                *to = (four(from), four(&from[4..]));
                                s.there.1 += 1;
                            }
                        }
                        (8, 8) => s.times = Some((four(body), four(&body[4..]))),
                        _ => {}
                    }
                    o = &o[size..];
                }
            }
        }
        Some(s)
    }

    fn has(&self, flag: u8) -> bool {
        self.flags & flag != 0
    }

    /// Somebody wants to begin.
    pub fn knocks(&self) -> bool {
        self.flags & (SYN | ACK | RST | FIN) == SYN
    }

    /// How far it goes in the row of bytes.
    fn size(&self) -> u32 {
        self.data.len() as u32 + self.has(SYN) as u32 + self.has(FIN) as u32
    }

    /// The answer to something that belongs to nobody here: that there is nothing.
    pub fn refusal(&self) -> Option<[u8; 40]> {
        if self.has(RST) {
            return None;
        }
        let mut b = [0; 40];
        let (seq, ack, flags) = if self.has(ACK) { (self.ack, 0, RST) } else { (0, self.seq.wrapping_add(self.size()), RST | ACK) };
        write_head(&mut b, self.to, self.from, seq, ack, flags, 0, 0);
        Some(b)
    }
}

/// Writes both heads into a packet whose options and data are there already.
#[allow(clippy::too_many_arguments)]
fn write_head(b: &mut [u8], from: Address, to: Address, seq: u32, ack: u32, flags: u8, window: u16, options: usize) {
    let size = b.len();
    b[..20].copy_from_slice(&udp::ip_head(from.0, to.0, 6, size, 0, 0x4000, 64));
    let t = &mut b[20..];
    t[..2].copy_from_slice(&from.1.to_be_bytes());
    t[2..4].copy_from_slice(&to.1.to_be_bytes());
    t[4..8].copy_from_slice(&seq.to_be_bytes());
    t[8..12].copy_from_slice(&ack.to_be_bytes());
    (t[12], t[13]) = (((HEAD + options) as u8 / 4) << 4, flags);
    t[14..16].copy_from_slice(&window.to_be_bytes());
    t[16..20].fill(0);
    let sum = !checksum::over(from.0, to.0, 6, t);
    t[16..18].copy_from_slice(&sum.to_be_bytes());
}

/// A packet on its way. It begins where the one before it ends.
#[derive(Clone, Copy)]
struct Sent {
    end: u32,
    how: How,
    again: bool, // it went more than once
    idle: bool,  // when it went there was not enough to send
    at: u64,
    // What had arrived when it went, when the newest of that did, and when that one had gone.
    arrived: u64,
    arrived_at: u64,
    first_at: u64,
}

#[derive(Clone, Copy, PartialEq)]
enum How {
    Flies,
    Lost,
    There,
}

enum Part {
    Old(usize), // a packet that was lost
    New(u32),   // up to there
    Look,       // whether the other is still there
    Answer,
    Goodbye,
}

pub struct Tcp {
    pub state: State,
    block: *mut u8, // what came, what goes, and what is on its way; null for one that only knocks, or only waits for strays
    alone: UnsafeCell<Sent>, // then this is what is on its way
    // What goes: `heard` is where the other has everything before, `next` is new, `end` is where the data ends.
    origin: u32,
    heard: u32,
    next: u32,
    end: u32,
    ends: bool, // a last word follows the data
    window: u32,
    window_max: u32,
    window_from: (u32, u32), // the packet that said so
    largest: u32,
    scale: u8,
    first: usize, // the oldest on its way, in the ring
    count: usize,
    flying: u32,
    lost: usize, // so many of them are lost
    mends: Option<u32>, // until all before that has arrived
    newest: (u64, u32), // of all that arrived: when it went, and where it ended
    took: u64,          // and how long that one was on its way
    mixed: u8, // how often one was only overtaken that was taken for lost
    small: u32, // where the last one ended that was not full
    arrived: u64,
    arrived_at: u64,
    first_at: u64,
    idle_until: u64, // what goes before that much has arrived is no measure
    pub pace: Pace,
    smooth: u64, // there and back
    varies: u64,
    silent: u8, // so often nothing was heard in time
    same: u8,   // so often the other said the same again
    tail: bool, // one more goes, to hear whether the last arrived
    tailed: bool,
    look: bool,
    // What comes: `read` is where the program is, `came` is where a gap may begin.
    first_came: u32,
    read: u32,
    came: u32,
    gaps: Ranges<GAPS>, // what is there after that, counted from `came`
    last_gap: u32,
    twice: Option<(u32, u32)>, // came again
    finished: Option<u32>, // the other has nothing more to say after that
    told: u32,  // up to there it may send
    said: u32,  // up to there it was told what came
    can_tell_gaps: bool,
    times: bool,
    their_time: (u32, u64), // and when that was
    my_time: u32,
    owes: bool, // an answer, now
    // Clocks; u64::MAX when they do not run.
    resend_at: u64,
    lost_at: u64,
    answer_at: u64,
    ends_at: u64,
    quiet_since: u64,
    pub lately: u64, // the other said something
    challenged: u64,
    pub alive: Option<u64>, // looks whether the other is there after so long
    pub nodelay: bool,
    pub short: bool, // the program has more to say than there was room for
    goodbye: bool, // it breaks off, and the other does not know yet
}

impl Tcp {
    fn new(block: *mut u8, state: State, seq: u32, now: u64, luck: u32) -> Self {
        debug_assert!(block as usize % align_of::<Sent>() == 0);
        Tcp {
            state, block, alone: UnsafeCell::new(Sent { end: seq, how: How::There, again: false, idle: true, at: 0, arrived: 0, arrived_at: 0, first_at: 0 }), origin: seq.wrapping_add(1), heard: seq, next: seq, end: seq.wrapping_add(1), ends: false, window: 1, window_max: 0, window_from: (0, 0),
            largest: SMALLEST, scale: 0, first: 0, count: 0, flying: 0, lost: 0, mends: None, newest: (0, seq), took: 0, small: seq, mixed: 1, arrived: 0,
            arrived_at: now, first_at: now, idle_until: 0, pace: Pace::new(), smooth: 0, varies: 0, silent: 0, same: 0, tail: false, tailed: false, look: false,
            first_came: 0, read: 0, came: 0, gaps: Ranges::new(), last_gap: 0, twice: None, finished: None, told: 0, said: 0, can_tell_gaps: true, times: true,
            their_time: (0, now), my_time: luck, owes: false, resend_at: u64::MAX, lost_at: u64::MAX, answer_at: u64::MAX, ends_at: u64::MAX,
            quiet_since: now, lately: 0, challenged: 0, alive: None, nodelay: false, short: false, goodbye: false,
        }
    }

    /// Begins to connect. `block` has BLOCK bytes that nobody else uses.
    pub fn connect(block: *mut u8, seq: u32, now: u64, luck: u32) -> Self {
        Self::new(block, SynSent, seq, now, luck)
    }

    /// Somebody knocked. It gets a block when it comes in: whoever never does costs no more than his place.
    pub fn open(said: &Said, seq: u32, now: u64, luck: u32) -> Self {
        let mut t = Self::new(core::ptr::null_mut(), SynReceived, seq, now, luck);
        t.begins(said, now);
        t
    }

    /// With this one it comes in, and needs a block.
    pub fn comes_in(&self, said: &Said) -> bool {
        self.block.is_null() && self.state == SynReceived && said.has(ACK) && !said.has(RST) && said.ack == self.next && self.count > 0
    }

    pub fn takes_block(&mut self, block: *mut u8) {
        let first = *self.alone.get_mut();
        (self.block, self.first) = (block, 0);
        *self.sent(0) = first;
    }

    /// It did not come in after all: the numbers were wrong. True when it has no use for its block.
    pub fn stays_out(&mut self) -> bool {
        if self.state != SynReceived || self.block.is_null() {
            return false;
        }
        if self.count > 0 {
            *self.alone.get_mut() = *self.sent(0);
        }
        (self.block, self.first) = (core::ptr::null_mut(), 0);
        true
    }

    /// It needs its block no more: all is said, and all was heard.
    pub fn leaves_block(&mut self) -> bool {
        if self.state != TimeWait || self.count > 0 || self.block.is_null() {
            return false;
        }
        self.block = core::ptr::null_mut();
        true
    }

    fn begins(&mut self, said: &Said, now: u64) {
        let first = said.seq.wrapping_add(1);
        (self.first_came, self.read, self.came, self.told, self.said) = (first, first, first, first, first);
        self.largest = (said.largest.map_or(SMALLEST, u32::from)).clamp(LEAST, LARGEST);
        self.can_tell_gaps = said.gaps;
        self.times = said.times.is_some();
        self.their_time = (said.times.map_or(0, |t| t.0), now);
        self.scale = said.scale.unwrap_or(NO_SCALE);
        (self.window, self.window_max) = (said.window as u32, said.window as u32);
        self.window_from = (said.seq, self.heard);
    }

    /* ---------- what waits ---------- */

    fn ring(&self, half: usize) -> *mut u8 {
        unsafe { self.block.add(half * HALF) }
    }

    /// The bytes from a place in a row on, as far as they lie side by side.
    #[allow(clippy::mut_from_ref)]
    fn piece(&self, half: usize, from: u32, origin: u32, size: usize) -> &mut [u8] {
        if self.block.is_null() {
            return &mut [];
        }
        let at = from.wrapping_sub(origin) as usize % HALF;
        unsafe { core::slice::from_raw_parts_mut(self.ring(half).add(at), size.min(HALF - at)) }
    }

    fn sent(&self, i: usize) -> &'static mut Sent {
        debug_assert!(i < self.count && (i == 0 || !self.block.is_null()));
        if self.block.is_null() {
            return unsafe { &mut *self.alone.get() };
        }
        unsafe { &mut *(self.ring(2) as *mut Sent).add((self.first + i) % FLYING) }
    }

    pub fn unread(&self) -> usize {
        self.came.wrapping_sub(self.read) as usize
    }

    /// What is written and has not arrived.
    pub fn unsent(&self) -> usize {
        let from = last(self.heard, self.origin);
        if before(self.end, from) { 0 } else { self.end.wrapping_sub(from) as usize } // the last word was heard too
    }

    pub fn room(&self) -> usize {
        HALF - self.unsent()
    }

    /// The other may still say something, or something is missing before its last word.
    pub fn listens(&self) -> bool {
        matches!(self.state, SynSent | SynReceived | Established | FinWait1 | FinWait2)
    }

    /// There is something that the other has to answer.
    pub fn waits(&self) -> bool {
        self.count > 0 || self.unsent() > 0
    }

    /// Nothing is left to be said, not even goodbye.
    pub fn is_gone(&self) -> bool {
        self.state == Closed && !self.goodbye
    }

    /// What there is to read, from there on, as far as it lies side by side.
    pub fn look_at(&self, from: usize) -> &[u8] {
        let left = self.unread() - from;
        self.piece(0, self.read.wrapping_add(from as u32), self.first_came, left)
    }

    pub fn drop_first(&mut self, size: usize) {
        debug_assert!(size <= self.unread());
        self.read = self.read.wrapping_add(size as u32);
        // The other hears of it when that is worth a packet.
        if self.free_until().wrapping_sub(self.told) as usize >= HALF / 4 && self.listens() && self.state != SynSent {
            self.owes = true;
        }
    }

    /// Room for what is written next, as far as it lies side by side.
    pub fn space(&mut self) -> &mut [u8] {
        if self.ends || !matches!(self.state, Established | CloseWait) { &mut [] } else { self.piece(1, self.end, self.origin, self.room()) }
    }

    pub fn written(&mut self, size: usize) {
        self.end = self.end.wrapping_add(size as u32);
        debug_assert!(self.unsent() <= HALF);
    }

    pub fn may_write(&self) -> bool {
        !self.ends && matches!(self.state, Established | CloseWait)
    }

    /// Nothing more will be written.
    pub fn close(&mut self) {
        match self.state {
            SynSent => self.state = Closed,
            SynReceived | Established => self.state = FinWait1,
            CloseWait => self.state = LastAck,
            _ => return,
        }
        self.ends = true;
    }

    /// Breaks off.
    pub fn abort(&mut self) {
        self.goodbye = !matches!(self.state, Closed | SynSent | TimeWait);
        self.state = Closed;
    }

    /// Its address is no longer ours, so there is nobody to say goodbye to.
    pub fn lost_place(&mut self) {
        (self.state, self.goodbye) = (Closed, false);
    }

    /// Somebody on the way says that the first packet cannot get there; `seq` was in it.
    pub fn fails(&self, seq: u32) -> bool {
        self.state == SynSent && self.count > 0 && seq == self.heard
    }

    /// A router on the way takes no larger packets than that, and `seq` was in one that was larger.
    pub fn narrow(&mut self, packet: usize, seq: u32) {
        if !before(seq, self.heard) && before(seq, self.next) {
            self.largest = self.largest.min((packet.saturating_sub(40) as u32).max(SMALLEST));
        }
    }

    /* ---------- what comes ---------- */

    /// The next number that the other will use: after its last word that is one more.
    fn expects(&self) -> u32 {
        self.came.wrapping_add((self.finished == Some(self.came) && !matches!(self.state, Established | FinWait1 | FinWait2)) as u32)
    }

    fn free_until(&self) -> u32 {
        self.read.wrapping_add(HALF as u32)
    }

    /// Answers one that is not as it should be, but not too often.
    fn challenge(&mut self, now: u64) {
        if now >= self.challenged {
            self.challenged = now + 10 * MS;
            self.owes = true;
        }
    }

    /// Something came. False when it deserves a refusal.
    pub fn came(&mut self, now: u64, s: &Said) -> bool {
        match self.state {
            Closed => return false,
            SynSent => return self.first_answer(now, s),
            _ => {}
        }
        // Where it lies: whole or in part in what may come. One without anything may also lie at the edges.
        let end = s.seq.wrapping_add(s.size());
        let (until, expects) = (self.free_until(), self.expects());
        let old = before(s.seq, expects) && !before(expects, end);
        if s.has(RST) {
            if s.seq == expects {
                self.state = Closed;
            } else if !before(s.seq, expects) && before(s.seq, until) {
                self.challenge(now); // it may be a guess; who means it says it again with the right number
            }
            return true;
        }
        let both = self.state == SynReceived && s.has(ACK) && s.ack == self.next && s.seq.wrapping_add(1) == self.came; // both began at once
        if s.has(SYN) && !both {
            if self.state == SynReceived && s.seq.wrapping_add(1) == self.came {
                self.lose_all(); // our answer did not arrive
            } else {
                self.challenge(now);
            }
            return true;
        }
        if self.times && let Some((time, _)) = s.times {
            // One from long before, when the numbers were the same (RFC 7323). One that was only overtaken is welcome.
            if before(time.wrapping_add(1000), self.their_time.0) && now - self.their_time.1 < AGE {
                self.challenge(now);
                return true;
            }
        }
        if before(until, s.seq) || before(end, expects.wrapping_sub(HALF as u32)) {
            self.challenge(now);
            return true;
        }
        if !s.has(ACK) {
            return true;
        }
        if self.state == SynReceived {
            if s.ack != self.next || self.count == 0 {
                return false;
            }
            self.state = Established;
            self.window_from = (s.seq.wrapping_sub(1), s.ack);
        }
        // It may answer what is on its way, or have been overtaken by one that did; no other can be right.
        if before(self.next, s.ack) || before(s.ack, self.heard.wrapping_sub(self.window_max.max(HALF as u32))) {
            self.challenge(now);
            return true;
        }
        // Only now is it surely from the other, or from somebody who sees what is said.
        (self.quiet_since, self.lately) = (now, now);
        if self.times && let Some((time, _)) = s.times && !before(self.said, s.seq) && !before(time, self.their_time.0) {
            self.their_time = (time, now);
        }
        self.answered(now, s);
        if s.has(SYN) {
            self.owes = true; // what else is in it comes again
            return true;
        }
        if old {
            // All of it was here before. The other is told, or it would send it for ever.
            if s.size() > 0 && s.data.len() as u32 == s.size() {
                self.twice = Some((s.seq, end));
            }
            if s.size() > 0 || s.seq.wrapping_add(1) == expects {
                self.owes = true;
            }
            if self.state == TimeWait {
                self.ends_at = now + STRAYS;
            }
            return true;
        }
        self.takes(now, s);
        true
    }

    /// The answer to the first packet of ours.
    fn first_answer(&mut self, now: u64, s: &Said) -> bool {
        let right = s.has(ACK) && s.ack == self.next && self.count > 0;
        if s.has(ACK) && !right {
            return false;
        }
        if s.has(RST) {
            if right {
                self.state = Closed;
            }
            return true;
        }
        if !s.has(SYN) {
            return true;
        }
        self.begins(s, now);
        (self.quiet_since, self.lately) = (now, now);
        self.owes = true;
        if right {
            self.state = Established;
            self.answered(now, s);
            self.window = s.window as u32;
        } else {
            self.state = SynReceived; // both began at the same moment
            self.lose_all();
        }
        true
    }

    /// Takes in what is new of the data.
    fn takes(&mut self, now: u64, s: &Said) {
        if !matches!(self.state, Established | FinWait1 | FinWait2) {
            return;
        }
        let skip = if before(s.seq, self.came) { self.came.wrapping_sub(s.seq) } else { 0 };
        let from = s.seq.wrapping_add(skip);
        let room = self.free_until().wrapping_sub(from) as usize;
        let data = &s.data[(skip as usize).min(s.data.len())..];
        let data = &data[..data.len().min(room)];
        let at = from.wrapping_sub(self.came);
        let size = data.len() as u32;
        if size == 0 && !s.data.is_empty() {
            self.owes = true; // there is no room, and the other wants to know whether that is still so
        }
        if s.has(FIN) && s.data.len() - skip as usize == data.len() {
            let end = from.wrapping_add(size);
            if self.finished.is_none_or(|f| f == end) && self.gaps.list().last().is_none_or(|g| g.1 <= at + size) {
                self.finished = Some(end);
            }
        }
        if size > 0 {
            // Nothing after the end.
            if self.finished.is_some_and(|f| before(f, from.wrapping_add(size))) {
                return self.challenge(now);
            }
            if at > 0 && self.gaps.list().iter().any(|g| g.0 <= at && g.1 >= at + size) {
                self.twice = Some((from, from.wrapping_add(size)));
                self.owes = true;
                return;
            }
            // What comes next is always taken: whoever begins again after a long silence says nothing else.
            if !(at == 0 && self.gaps.list().is_empty()) && !self.gaps.add(at, at + size) && at > 0 {
                self.owes = true;
                return;
            }
            let first = self.piece(0, from, self.first_came, data.len());
            let n = first.len();
            first.copy_from_slice(&data[..n]);
            self.piece(0, from.wrapping_add(n as u32), self.first_came, data.len() - n).copy_from_slice(&data[n..]);
            let mut new = size;
            if at > 0 {
                (self.last_gap, self.owes, new) = (from, true, 0);
            } else if let Some(g) = self.gaps.list().first() {
                (new, self.owes) = (if g.0 == 0 { g.1 } else { size }, true); // a gap is filled: the other wants to know
                self.gaps.forward(new);
            }
            self.came = self.came.wrapping_add(new);
        }
        if self.finished == Some(self.came) {
            self.owes = true;
            match self.state {
                Established => self.state = CloseWait,
                FinWait1 => self.state = Closing, // what it answers was heard before this
                _ => self.wait_for_strays(now),
            }
            return;
        }
        if s.data.is_empty() {
            return;
        }
        // Every second large packet is answered at once, others when something goes back anyway, or a little later.
        if self.came.wrapping_sub(self.said) >= (s.data.len() as u32 + 1).max(2 * SMALLEST) {
            self.owes = true;
        }
        self.answer_at = self.answer_at.min(now + ANSWER);
    }

    fn wait_for_strays(&mut self, now: u64) {
        (self.state, self.ends_at) = (TimeWait, now + STRAYS);
        (self.resend_at, self.lost_at) = (u64::MAX, u64::MAX);
    }

    /// What an answer says about what we sent.
    fn answered(&mut self, now: u64, s: &Said) {
        let was_flying = self.flying;
        let new_window = (s.window as u32) << if self.scale == NO_SCALE || s.has(SYN) { 0 } else { self.scale };
        let (seq, ack) = self.window_from;
        let grows = new_window != self.window;
        if before(ack, s.ack) || ack == s.ack && !before(s.seq, seq) {
            (self.window, self.window_max, self.window_from) = (new_window, self.window_max.max(new_window), (s.seq, s.ack));
        }
        if self.count == 0 {
            if new_window > 0 {
                self.silent = 0;
            }
            self.heard = last(self.heard, s.ack);
            return;
        }
        let (mut newest, mut back, mut bytes) = (None::<Sent>, None, 0);
        let mut arrives = |t: &mut Self, x: Sent, size: u32| {
            t.flying -= if x.how == How::Flies { size } else { 0 };
            t.lost -= (x.how == How::Lost) as usize;
            bytes += size;
            if !x.again {
                back = Some(now - x.at).min(back).or(Some(now - x.at));
            }
            // One that went again may be answered for its first time: then it says nothing about others.
            let early = x.again && now - x.at < t.pace.shortest.min(t.smooth);
            if early {
                return;
            }
            if later((x.at, x.end), t.newest) {
                (t.newest, t.took) = ((x.at, x.end), now - x.at);
            }
            if x.end != t.origin && newest.is_none_or(|n| (x.arrived, x.at) >= (n.arrived, n.at)) { // the first says nothing about speed
                newest = Some(x);
            }
        };
        let advanced = before(self.heard, s.ack);
        while self.count > 0 {
            let x = *self.sent(0);
            if before(s.ack, x.end) {
                break;
            }
            if x.how != How::There {
                arrives(self, x, x.end.wrapping_sub(self.heard));
            }
            self.heard = x.end;
            (self.first, self.count) = ((self.first + 1) % FLYING, self.count - 1);
        }
        if before(self.heard, s.ack) {
            // Only the beginning of one arrived.
            let x = self.sent(0);
            let size = s.ack.wrapping_sub(self.heard);
            if x.how == How::Flies {
                self.flying -= size;
            }
            self.heard = s.ack;
        }
        for (from, to) in s.there.0[..s.there.1].iter().copied() {
            if before(from, self.heard) || before(self.next, to) || !before(from, to) {
                if !before(self.heard, to) && self.lost == 0 && self.mends.is_some() {
                    self.mixed = (self.mixed + 1).min(16); // it had arrived: we were too quick
                }
                continue;
            }
            let mut start = self.heard;
            for i in 0..self.count {
                let x = self.sent(i);
                if !before(start, from) && !before(to, x.end) && x.how != How::There {
                    let was = *x;
                    x.how = How::There;
                    arrives(self, was, was.end.wrapping_sub(start));
                }
                start = x.end;
                if !before(start, to) {
                    break;
                }
            }
        }
        if let Some(back) = back.filter(|_| advanced || bytes > 0) {
            self.measure(back);
        }
        self.arrived += bytes as u64;
        let mut speed = 0;
        if let Some(x) = newest {
            // The slower of how fast it went and how fast it arrived, or packets that come together look like speed.
            let took = (x.at - x.first_at).max(now - x.arrived_at);
            if took >= self.pace.shortest.min(self.smooth) && took > 0 {
                speed = ((self.arrived - x.arrived) as u128 * SECOND as u128 / took as u128) as u64;
            }
            (self.arrived_at, self.first_at) = (now, x.at);
        }
        if advanced || bytes > 0 {
            self.silent = 0;
        }
        if advanced {
            self.same = 0;
        } else if bytes == 0 && s.size() == 0 && !grows && s.ack == self.heard {
            self.same = self.same.saturating_add(1);
        }
        if advanced || bytes > 0 {
            self.tailed = false;
        }
        // Without word of what arrived out of order, the third time the same is said tells it.
        let missing = !self.can_tell_gaps && self.same == 3 && self.count > 0 && self.sent(0).how == How::Flies;
        if missing {
            self.lose(0);
        }
        let lost = self.find_lost(now) | missing;
        if self.mends.is_some_and(|m| !before(self.heard, m)) {
            self.mends = None;
        }
        if lost && self.mends.is_none() {
            self.mends = Some(self.next);
            self.pace.lost(self.flying, self.largest);
        }
        let idle = newest.is_some_and(|x| x.idle);
        let sample = Sample { arrived: bytes, speed, idle, before: newest.map_or(0, |x| x.arrived), total: self.arrived, back, lost, flying: self.flying, was_flying };
        self.pace.heard(now, &sample, self.largest);
        if advanced || bytes > 0 {
            self.wind(now);
        }
        if self.heard == self.end.wrapping_add(1) && self.ends {
            match self.state {
                FinWait1 => self.state = FinWait2,
                Closing => self.wait_for_strays(now),
                LastAck => (self.state, self.resend_at) = (Closed, u64::MAX),
                _ => {}
            }
        }
    }

    fn measure(&mut self, back: u64) {
        if self.smooth == 0 {
            (self.smooth, self.varies) = (back.max(1), back / 2);
        } else {
            self.varies = (3 * self.varies + self.smooth.abs_diff(back)) / 4;
            self.smooth = ((7 * self.smooth + back) / 8).max(1);
        }
    }

    fn patience(&self) -> u64 {
        let once = if self.smooth == 0 { FIRST_WAIT } else { (self.smooth + (4 * self.varies).max(MS)).max(LEAST_WAIT) };
        (once << self.silent.min(12)).min(MOST_WAIT)
    }

    /// The clock for an answer to what is on its way.
    fn wind(&mut self, now: u64) {
        self.resend_at = if self.count == 0 { u64::MAX } else { now + self.patience() };
        if self.count > 0 && self.lost == 0 && !self.tailed && self.silent == 0 && self.smooth > 0 && self.can_tell_gaps {
            // Sooner, one packet to hear whether the last ones arrived: nothing that came later can tell it.
            let more = if self.flying <= self.largest { ANSWER + 10 * MS } else { 2 * MS };
            self.lost_at = self.lost_at.min((now + 2 * self.smooth + more).min(self.resend_at));
            self.tail = false;
        }
    }

    fn lose(&mut self, i: usize) {
        let start = if i == 0 { self.heard } else { self.sent(i - 1).end };
        let x = self.sent(i);
        debug_assert!(x.how == How::Flies);
        x.how = How::Lost;
        self.lost += 1;
        self.flying -= x.end.wrapping_sub(start);
    }

    fn lose_all(&mut self) {
        (0..self.count).for_each(|i| if self.sent(i).how == How::Flies { self.lose(i) });
    }

    /// Everything that went out some time before the newest that arrived is lost.
    fn find_lost(&mut self, now: u64) -> bool {
        self.lost_at = u64::MAX;
        if self.newest.0 == 0 || self.count == 0 {
            return false;
        }
        // A part of the time there and back for those that overtake others. When nothing overtakes, none at the end.
        let slack = (self.pace.shortest.min(self.smooth) / 4 * self.mixed as u64).min(self.smooth).max(MS / 4);
        let (mut any, mut start) = (false, self.heard);
        for i in 0..self.count {
            let x = self.sent(i);
            let size = x.end.wrapping_sub(start);
            start = x.end;
            if x.how != How::Flies || !later(self.newest, (x.at, x.end)) {
                continue;
            }
            let due = x.at + self.smooth.max(self.took) + slack;
            if due <= now {
                x.how = How::Lost;
                self.lost += 1;
                self.flying -= size;
                any = true;
            } else {
                self.lost_at = self.lost_at.min(due);
            }
        }
        any
    }

    /* ---------- what goes ---------- */

    /// When it wants to be asked again.
    pub fn until(&self) -> u64 {
        if self.state == Closed {
            return if self.goodbye { 0 } else { u64::MAX };
        }
        if self.owes || self.look || self.tail {
            return 0;
        }
        let mut at = self.resend_at.min(self.lost_at).min(self.answer_at).min(self.ends_at);
        if let Some(alive) = self.alive
            && self.resend_at == u64::MAX && matches!(self.state, Established | CloseWait | FinWait2)
        {
            at = at.min(self.quiet_since.saturating_add(alive));
        }
        if self.wants_to() {
            at = at.min(self.pace.at(self.largest));
        }
        at
    }

    /// Something could go, but for the clock that keeps it from going too fast.
    fn wants_to(&self) -> bool {
        !self.pace.may(0, self.largest) && self.flying < self.pace.most && (self.lost > 0 || self.fresh(self.full()) > 0)
    }

    /// The clocks.
    fn tick(&mut self, now: u64) {
        if now >= self.ends_at {
            (self.state, self.ends_at) = (Closed, u64::MAX);
            return;
        }
        if now >= self.answer_at {
            self.owes = true;
        }
        if self.count > 0 {
            if now >= self.lost_at {
                if self.find_lost(now) {
                    if self.mends.is_none() {
                        self.mends = Some(self.next);
                        self.pace.lost(self.flying, self.largest);
                    }
                } else if self.lost_at == u64::MAX && !self.tailed && self.lost == 0 {
                    (self.tail, self.tailed) = (true, true);
                }
            }
            if now >= self.resend_at {
                self.silent = self.silent.saturating_add(1);
                self.lose_all();
                // The other said it had some, and never took them in: then it may have thrown them away (RFC 2018).
                for i in 0..if self.sent(0).how == How::There { self.count } else { 0 } {
                    if self.sent(i).how == How::There {
                        (self.sent(i).how, self.lost) = (How::Lost, self.lost + 1);
                    }
                }
                self.lost_at = u64::MAX;
                self.mends = Some(self.next);
                self.pace.silent(self.largest);
                self.resend_at = now + self.patience();
                (self.tail, self.tailed) = (false, true);
            }
            return;
        }
        // The other has no room, or had none when we heard of it last.
        if self.window == 0 && before(self.next, self.last_seq()) && self.state != Closed {
            if self.resend_at == u64::MAX {
                self.resend_at = now + self.patience();
            } else if now >= self.resend_at {
                self.silent = self.silent.saturating_add(1);
                (self.look, self.resend_at) = (true, now + self.patience());
            }
            return;
        }
        self.resend_at = u64::MAX;
        if let Some(alive) = self.alive
            && matches!(self.state, Established | CloseWait | FinWait2) && now >= self.quiet_since.saturating_add(alive)
        {
            (self.look, self.quiet_since) = (true, now);
        }
    }

    /// Where all we have to say ends.
    fn last_seq(&self) -> u32 {
        self.end.wrapping_add(self.ends as u32)
    }

    /// The most data that goes into one packet.
    fn full(&self) -> u32 {
        self.largest - if self.times { TIMES as u32 } else { 0 }
    }

    /// How much new data may go in one packet now, but for the pace.
    fn fresh(&self, full: u32) -> u32 {
        if matches!(self.state, SynSent | SynReceived | Closed | TimeWait) {
            return (self.next == self.heard && matches!(self.state, SynSent | SynReceived)) as u32;
        }
        let there = self.last_seq().wrapping_sub(self.next);
        let on_its_way = self.next.wrapping_sub(self.heard);
        let room = self.window.saturating_sub(on_its_way);
        let size = there.min(room).min(full);
        if size == 0 || size == full || self.count == 0 {
            return if self.count < FLYING { size } else { 0 };
        }
        // Little: it waits as long as another such one is on its way, unless the program does not want that.
        let waits = !self.nodelay && !self.ends && before(self.heard, self.small);
        if self.count < FLYING && size == there && !waits { size } else { 0 }
    }

    fn choose(&mut self, now: u64) -> Option<Part> {
        if self.goodbye {
            return Some(Part::Goodbye);
        }
        self.tick(now);
        if self.state == Closed {
            return None;
        }
        let may = self.tail || self.flying < self.pace.most && self.pace.may(now, self.largest);
        if may && self.lost > 0 {
            return (0..self.count).find(|i| self.sent(*i).how == How::Lost).map(Part::Old);
        }
        let fresh = self.fresh(self.full());
        if may && fresh > 0 {
            return Some(Part::New(self.next.wrapping_add(fresh)));
        }
        if core::mem::take(&mut self.tail) && self.count > 0 {
            let i = (0..self.count).rev().find(|i| self.sent(*i).how == How::Flies)?;
            self.lose(i);
            return Some(Part::Old(i));
        }
        if fresh == 0 && self.lost == 0 && self.flying < self.pace.most && !self.short {
            self.idle_until = self.arrived + self.flying as u64 + 1; // there is not enough to say
        }
        if core::mem::take(&mut self.look) {
            return Some(Part::Look);
        }
        self.owes.then_some(Part::Answer)
    }

    /// Writes the next packet, if there is one to send now. `room` says where to, once the size is known, and may have none.
    pub fn next(&mut self, now: u64, me: Address, other: Address, send: impl FnOnce(usize, &dyn Fn(&mut [u8])) -> bool) -> bool {
        let Some(mut part) = self.choose(now) else { return false };
        // Its place in the row, and what goes with it.
        let (mut seq, mut end) = (self.next, self.next);
        let mut flags = ACK;
        match part {
            Part::Old(ref mut i) => {
                if self.count == FLYING && *i > 1 && before(self.sent(*i - 1).end.wrapping_add(self.full()), self.sent(*i).end) {
                    self.join();
                    *i -= 1;
                }
                let i = *i;
                seq = if i == 0 { self.heard } else { self.sent(i - 1).end };
                end = self.sent(i).end;
                let most = seq.wrapping_add(self.full());
                if before(most, end) {
                    self.cut(i, most);
                    end = most;
                }
            }
            Part::New(to) => end = to,
            Part::Look => seq = self.heard.wrapping_sub(1),
            Part::Answer => {}
            Part::Goodbye => flags = RST | ACK,
        }
        if matches!(part, Part::Look) {
            end = seq;
        }
        let first = before(seq, self.origin) && end != seq;
        if first {
            flags = if self.state == SynSent { SYN } else { SYN | ACK };
        }
        let data_end = if before(self.end, end) { self.end } else { end };
        let data = if first || end == seq { 0 } else { data_end.wrapping_sub(seq) as usize };
        if end != seq && !first {
            if end != data_end {
                flags |= FIN;
            }
            if data > 0 && end == self.last_seq() {
                flags |= PSH;
            }
        }
        // The window, as it is after this one.
        let free = self.free_until();
        let shown = if self.state == SynSent { HALF as u32 } else { free.wrapping_sub(self.came) };
        let window = if first { shown.min(65535) } else if self.scale == NO_SCALE { shown.min(65535) } else { shown >> SCALE } as u16;
        let mut o = [0u8; 40];
        let size = self.options(&mut o, now, first, data as u32);
        let whole = 20 + HEAD + size + data;
        let ack = if flags & ACK == 0 { 0 } else { self.expects() };
        let this = &*self;
        let fill = |b: &mut [u8]| {
            b[40..40 + size].copy_from_slice(&o[..size]);
            let to = &mut b[40 + size..];
            let a = this.piece(1, seq, this.origin, data);
            let n = a.len();
            to[..n].copy_from_slice(a);
            if n < data {
                to[n..].copy_from_slice(this.piece(1, seq.wrapping_add(n as u32), this.origin, data - n));
            }
            write_head(b, me, other, seq, ack, flags, window, size);
        };
        if !send(whole, &fill) {
            self.look |= matches!(part, Part::Look);
            return false;
        }
        // It is on its way.
        if matches!(part, Part::Goodbye) {
            self.goodbye = false;
            return true;
        }
        if flags & ACK != 0 {
            self.told = last(self.told, self.came.wrapping_add((window as u32) << if first || self.scale == NO_SCALE { 0 } else { SCALE }));
            (self.said, self.owes, self.answer_at, self.twice) = (self.came, false, u64::MAX, None);
        }
        let i = match part {
            Part::Old(i) => i,
            Part::New(_) => {
                (self.next, self.count) = (end, self.count + 1);
                if !first && end.wrapping_sub(seq) < self.full() {
                    self.small = end;
                }
                self.count - 1
            }
            _ => return true,
        };
        self.tail = false;
        if self.flying == 0 {
            (self.arrived_at, self.first_at) = (now, now);
            if self.count == 1 {
                self.pace.wakes(now);
            }
        }
        let again = matches!(part, Part::Old(_));
        *self.sent(i) = Sent { end, how: How::Flies, again, idle: self.arrived < self.idle_until, at: now, arrived: self.arrived, arrived_at: self.arrived_at, first_at: self.first_at };
        self.lost -= again as usize;
        self.flying += end.wrapping_sub(seq);
        self.pace.sent(now, whole as u32);
        if self.resend_at == u64::MAX || self.count == 1 && !again {
            self.wind(now);
        } else if !again && self.lost == 0 && self.lost_at != u64::MAX && !self.tailed {
            self.wind_tail(now);
        }
        true
    }

    fn wind_tail(&mut self, now: u64) {
        let at = self.resend_at;
        self.lost_at = u64::MAX;
        self.wind(now);
        self.resend_at = at;
    }

    /// Makes two of a packet that was lost.
    fn cut(&mut self, i: usize, at: u32) {
        if self.count == FLYING && i + 1 < self.count {
            // No place for one more: the rest goes with the next one.
            let size = self.sent(i + 1).end.wrapping_sub(self.sent(i).end);
            if self.sent(i + 1).how == How::Flies {
                self.flying -= size;
            }
            self.lost += (self.sent(i + 1).how != How::Lost) as usize;
            self.sent(i + 1).how = How::Lost;
        } else {
            self.count += 1;
            for k in (i + 1..self.count).rev() {
                *self.sent(k) = *self.sent(k - 1);
            }
            self.lost += 1; // both are lost
        }
        self.sent(i).end = at;
    }

    /// Makes one of the oldest two, when there are too many. It goes again.
    fn join(&mut self) {
        for i in 0..2 {
            if self.sent(i).how == How::Flies {
                self.lose(i);
            }
        }
        let lost = (0..2).filter(|i| self.sent(*i).how == How::Lost).count();
        self.sent(1).how = How::Lost;
        self.lost = self.lost + 1 - lost;
        (self.first, self.count) = ((self.first + 1) % FLYING, self.count - 1);
    }

    /// What else the other should know.
    fn options(&self, o: &mut [u8; 40], now: u64, first: bool, data: u32) -> usize {
        let mut n = 0;
        let mut put = |b: &[u8]| {
            o[n..n + b.len()].copy_from_slice(b);
            n += b.len();
        };
        if first {
            put(&[2, 4]);
            put(&(LARGEST as u16).to_be_bytes());
            let asks = self.state == SynSent;
            if asks || self.can_tell_gaps {
                put(&[1, 1, 4, 2]);
            }
            if asks || self.scale != NO_SCALE {
                put(&[1, 3, 3, SCALE]);
            }
        }
        if self.times {
            put(&[1, 1, 8, 10]);
            put(&self.my_time.wrapping_add((now / MS) as u32).to_be_bytes());
            put(&self.their_time.0.to_be_bytes());
        }
        // The one that came twice, then the gap's other side that was heard of last, then the others.
        let list = self.gaps.list();
        if self.can_tell_gaps && !first && self.state != SynSent && (self.twice.is_some() || !list.is_empty()) {
            let newest = list.iter().position(|g| (g.0..g.1).contains(&self.last_gap.wrapping_sub(self.came))).unwrap_or(0);
            let rest = (0..list.len()).map(|i| list[(newest + i) % list.len()]).map(|g| (self.came.wrapping_add(g.0), self.came.wrapping_add(g.1)));
            let room = if self.times { 3 } else { 4 };
            let fits = ((self.largest - if self.times { TIMES as u32 } else { 0 }).saturating_sub(data + 4) / 8) as usize;
            let count = (self.twice.is_some() as usize + list.len()).min(room).min(fits);
            if count > 0 {
                put(&[1, 1, 5, 2 + 8 * count as u8]);
                for (from, to) in self.twice.into_iter().chain(rest).take(count) {
                    put(&from.to_be_bytes());
                    put(&to.to_be_bytes());
                }
            }
        }
        n
    }

    /// Looks through its lists. Only for trying.
    pub fn audit(&self) {
        let (mut flying, mut lost, mut start) = (0, 0, self.heard);
        for i in 0..self.count {
            let x = self.sent(i);
            assert!(before(start, x.end), "packets out of order");
            flying += if x.how == How::Flies { x.end.wrapping_sub(start) } else { 0 };
            lost += (x.how == How::Lost) as usize;
            start = x.end;
        }
        assert_eq!((flying, lost), (self.flying, self.lost), "what is on its way");
        assert!(self.count == 0 || start == self.next, "where it ends");
        assert!(self.unsent() <= HALF && self.unread() <= HALF);
        assert!(self.count == 0 || self.resend_at != u64::MAX || self.state == Closed, "no clock for what is on its way");
    }
}

const NO_SCALE: u8 = 0xff;

#[cfg(test)]
impl std::fmt::Debug for Tcp {
    fn fmt(&self, f: &mut std::fmt::Formatter) -> std::fmt::Result {
        write!(f, "{:?} flying {} of {} in {} lost {} mends {} window {} unsent {} idle {} back {} us {:?}", self.state, self.flying, self.pace.most, self.count, self.lost, self.mends.is_some(), self.window, self.unsent(), self.arrived < self.idle_until, self.smooth / 1000, self.pace)
    }
}
