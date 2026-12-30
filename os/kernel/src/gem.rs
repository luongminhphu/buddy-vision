//! The network card inside the chip RP1 of a Raspberry Pi 5: a Cadence GEM. It keeps two rings of descriptors in memory,
//! and marks each when it is done with it. So a frame costs no question over PCI Express, which would take longer than
//! the frame itself: only one for all frames that came together, and a word to go on for each that goes.
//!
//! It touches nothing but `World` and the memory it is given, so it is tried on any computer (os/try/rp1.rs). The names
//! of the registers and what they do are known from Linux's driver and from the makers of other chips with this card.
use crate::phy::Wires;
use crate::slot::Registers;

/// What it takes to share memory with a card that does not see the caches.
pub trait World: Registers {
    /// What is in the caches of it goes to memory, and is forgotten if so wished.
    fn share(&self, at: *const u8, size: usize, forget: bool);
    /// What was written before is there for the card before what is written after, and read before what is read after.
    fn order(&self);
}

const CONTROL: usize = 0x00;
const HOW: usize = 0x04;
const PHY_STATE: usize = 0x08;
const PINS: usize = 0x0c;
const MEMORY: usize = 0x10;
const WENT: usize = 0x14;
const IN_AT: usize = 0x18;
const OUT_AT: usize = 0x1c;
const CAME: usize = 0x20;
const NEWS: usize = 0x24;
const CALL_FOR: usize = 0x28;
const NEVER_FOR: usize = 0x2c;
const PHY: usize = 0x34;
const UNDER_WAY: usize = 0x54;
const GROUPS: usize = 0x80;
const ME: usize = 0x88;
const MADE_AS: usize = 0x280;
const MADE_AS_6: usize = 0x294;
const OUT_AT_MORE: usize = 0x440; // of the second queue on, as the three below
const IN_AT_MORE: usize = 0x480;
const NEVER_FOR_MORE: usize = 0x620;
const OUT_HIGH: usize = 0x4c8;
const IN_HIGH: usize = 0x4d4;

const RUNS: u32 = 1 << 4 | 1 << 3 | 1 << 2; // the wires to the PHY, out and in
const GO: u32 = 1 << 9;
const A_FRAME: u32 = 1 << 1;
const WRONG: u32 = 1 << 4 | 1 << 5 | 1 << 6 | 1 << 11; // memory too slow, given up, a frame cut short, a fault on its bus

// In the first word of a descriptor for what comes, and the second for what goes.
const FILLED: u32 = 1;
const LAST_IN: u32 = 2;
const DONE: u32 = 1 << 31;
const LAST_OUT: u32 = 1 << 30;
const WHOLE: u32 = 1 << 15;

const IN: usize = 256; // how many descriptors, and buffers
const OUT: usize = 252;
const NOBODYS: usize = IN + OUT; // a descriptor for queues that nobody uses: never one to fill or to send
/// The descriptors, on pages that go past the caches: the card writes one while the processor writes its neighbour.
pub const RINGS: usize = 2 * 4096;
const ROOM: usize = 2048; // of a buffer
/// All its memory: the rings, and then the buffers.
pub const SIZE: usize = RINGS + (IN + OUT) * ROOM;
const _: () = assert!(SIZE == 1 << 20 && (NOBODYS + 1) * 16 <= RINGS);
/// The most that comes in one frame, after the empty bytes in front.
const FRAME: usize = 1536;
/// So long after a frame was given to it, somebody looks whether it went: see `push`. In ns.
pub const PUSH: u64 = 200_000;

pub struct Gem<R> {
    pub r: R,
    pub at: usize, // where it is
    there: usize,  // where it finds its memory
    rings: *mut [u32; 4],
    buffers: *mut u8,
    next_in: usize,
    next_out: usize,
    size: usize, // of the frame that is shown, with what is in front of it; or 0
    front: usize, // so many empty bytes in front of a frame, so that addresses in it are at multiples of four
    reading_is_seen: bool, // some are made to forget what they said when it is read, others when it is written back
    on: bool,
    pub going: bool, // frames were given to it, and nobody has seen that they all went
    pub called: bool, // it may have news
    pub wrong: bool,  // it made a mistake and has to begin again
}

impl<R: World> Gem<R> {
    /// The rings are seen past the caches, the buffers are not; the card finds both, in one piece, at `there`.
    pub fn new(r: R, there: usize, rings: *mut u8, buffers: *mut u8) -> Self {
        Gem { r, at: 0, there, rings: rings.cast(), buffers, next_in: 0, next_out: 0, size: 0, front: 0, reading_is_seen: false, on: false, going: false, called: false, wrong: false }
    }

    fn read(&self, what: usize) -> u32 {
        self.r.read(self.at + what)
    }

    fn write(&self, what: usize, x: u32) {
        self.r.write(self.at + what, x);
    }

    fn get(&self, i: usize, word: usize) -> u32 {
        unsafe { (&raw const (*self.rings.add(i))[word]).read_volatile() }
    }

    fn set(&self, i: usize, word: usize, x: u32) {
        unsafe { (&raw mut (*self.rings.add(i))[word]).write_volatile(x) }
    }

    fn buffer(&self, i: usize) -> *mut u8 {
        unsafe { self.buffers.add(i * ROOM) }
    }

    /// Where the card finds a buffer.
    fn place(&self, i: usize) -> usize {
        self.there + RINGS + i * ROOM
    }

    /// Nothing comes and nothing goes any more. It is not told, as it may be gone.
    pub fn stop(&mut self) {
        (self.on, self.going, self.called, self.wrong, self.size) = (false, false, false, false, 0);
    }

    /// The card has just been switched on, or shall forget what it was at. Only the wires to the PHY work, at 1/96 of its
    /// own 200 MHz.
    pub fn quiet(&mut self) {
        self.stop();
        self.write(CONTROL, 1 << 4);
        self.write(NEVER_FOR, !0);
        for more in self.more() {
            self.write(NEVER_FOR_MORE + more, !0);
        }
        self.write(HOW, 5 << 18);
    }

    /// The cable is in: it works at this speed. Whatever was in the rings is lost, and sent again by those who care.
    pub fn begin(&mut self, me: [u8; 6], speed: u32, whole: bool) {
        self.quiet();
        (self.next_in, self.next_out) = (0, 0);
        for i in 0..IN + OUT {
            let (at, last) = (self.place(i), i == IN - 1 || i == IN + OUT - 1);
            self.set(i, 2, (at >> 32) as u32);
            self.set(i, 1, if i < IN { 0 } else { DONE | if last { LAST_OUT } else { 0 } });
            self.set(i, 0, at as u32 | if i < IN && last { LAST_IN } else { 0 });
        }
        self.set(NOBODYS, 0, FILLED | LAST_IN);
        self.set(NOBODYS, 1, DONE | LAST_OUT);
        self.r.order();
        let made_as = self.read(MADE_AS);
        self.reading_is_seen = made_as >> 23 & 1 != 0;
        for what in [WENT, CAME] {
            self.write(what, !0);
        }
        self.news();
        let ring = |i: usize| (self.there + i * 16) as u32;
        self.write(IN_HIGH, (self.there >> 32) as u32);
        self.write(OUT_HIGH, (self.there >> 32) as u32);
        self.write(IN_AT, ring(0));
        self.write(OUT_AT, ring(IN));
        for more in self.more() {
            self.write(IN_AT_MORE + more, ring(NOBODYS));
            self.write(OUT_AT_MORE + more, ring(NOBODYS));
        }
        if made_as >> 9 & 1 != 0 {
            self.write(PINS, 1); // to the PHY it is RGMII
        }
        self.front = if self.read(MADE_AS_6) >> 26 & 1 != 0 { 0 } else { 2 }; // a kind that joins frames puts nothing in front
        let wide = match made_as >> 25 & 7 { 4 => 2, 2 => 1, _ => 0 }; // its way to memory: 128, 64 or 32 bits
        // It takes frames up to 1536 bytes, for us, for all and for groups, leaves their sums out, and nobody makes it wait.
        // shortcut: the sums of IP, TCP and UDP are the card's own to do when they show up among what costs time
        let how = (speed == 1) as u32 | (whole as u32) << 1 | 1 << 6 | 1 << 8 | ((speed == 2) as u32) << 10;
        self.write(HOW, how | (self.front as u32) << 14 | 1 << 17 | 5 << 18 | wide << 21);
        // 16 pieces at a time, all of its own room, buffers of so many times 64 bytes, and addresses of 64 bits.
        let kept = self.read(MEMORY) & !(0xff << 16 | 0xfff | 7 << 28);
        self.write(MEMORY, kept | 16 | 3 << 8 | 1 << 10 | (ROOM as u32 / 64) << 16 | 1 << 30);
        // Eight questions to memory under way each way, counted until the answer: what the maker's own tree sets for
        // this chip on all three boards. As it was made it may be one, and each goes over PCI Express and back.
        // shortcut: what that gains is not measured; do so on the first board
        self.write(UNDER_WAY, self.read(UNDER_WAY) & !0x1_ffff | 8 | 8 << 8 | 1 << 16);
        self.write(GROUPS, !0);
        self.write(GROUPS + 4, !0);
        self.write(ME, u32::from_le_bytes([me[0], me[1], me[2], me[3]]));
        self.write(ME + 4, u16::from_le_bytes([me[4], me[5]]) as u32); // only with this it counts
        self.write(CALL_FOR, A_FRAME | WRONG);
        self.write(CONTROL, RUNS);
        self.on = true;
    }

    /// Where the registers of its other queues are, which nobody uses, from the first of them on.
    fn more(&self) -> impl Iterator<Item = usize> + use<R> {
        let made = self.read(MADE_AS_6);
        (1..8).filter(move |q| made >> q & 1 != 0).map(|q| (q - 1) * 4)
    }

    /// What it has to say, once.
    fn news(&self) -> u32 {
        let news = self.read(NEWS);
        if !self.reading_is_seen {
            self.write(NEWS, news);
        }
        news
    }

    /// It called. `heard` lets it call again.
    fn look(&mut self, heard: impl Fn(&R)) {
        self.called = false;
        let news = self.news();
        heard(&self.r);
        // All ones: it is not there any more.
        self.wrong |= news & WRONG != 0;
    }

    /// The word to go on is lost when it comes while the card looks for a frame and finds none, and, on this chip, now
    /// and then while a frame goes (so says its maker's own driver). So whoever sent comes back `PUSH` later, until all
    /// went: memory shows that, and the word costs no answer. True as long as something waits.
    pub fn push(&mut self) -> bool {
        self.going &= self.on && self.get(IN + (self.next_out + OUT - 1) % OUT, 1) & DONE == 0;
        if self.going {
            self.write(CONTROL, RUNS | GO);
        }
        self.going
    }

    /// Whether a frame has come that nobody has seen.
    pub fn waits(&self) -> bool {
        self.on && self.get(self.next_in, 0) & FILLED != 0
    }

    pub fn frame(&mut self, heard: impl Fn(&R)) -> Option<&[u8]> {
        while self.size == 0 {
            if !self.waits() {
                if !self.called {
                    return None;
                }
                self.look(&heard);
                continue;
            }
            self.r.order();
            let note = self.get(self.next_in, 1);
            let size = note as usize & 0xfff;
            if note >> 14 & 3 == 3 && (14..=FRAME).contains(&size) {
                self.size = self.front + size;
                self.r.share(self.buffer(self.next_in), self.size, true);
            } else {
                self.seen();
            }
        }
        Some(unsafe { &core::slice::from_raw_parts(self.buffer(self.next_in), self.size)[self.front..] })
    }

    /// The buffer is the card's again. Nothing was written there, so nothing in the caches can go over what comes.
    pub fn seen(&mut self) {
        self.size = 0;
        let i = self.next_in;
        self.set(i, 1, 0);
        self.r.order();
        self.set(i, 0, self.place(i) as u32 | if i == IN - 1 { LAST_IN } else { 0 });
        self.next_in = (i + 1) % IN;
    }

    pub fn room(&mut self) -> Option<&mut [u8]> {
        if !self.on || self.get(IN + self.next_out, 1) & DONE == 0 {
            return None;
        }
        Some(unsafe { core::slice::from_raw_parts_mut(self.buffer(IN + self.next_out), net::FRAME) })
    }

    pub fn send(&mut self, size: usize) {
        let (i, all) = (self.next_out, size.max(60)); // the shortest that there may be
        let buffer = self.buffer(IN + i);
        unsafe { buffer.add(size).write_bytes(0, all - size) };
        self.r.share(buffer, all, false);
        self.set(IN + i, 1, all as u32 | WHOLE | if i == OUT - 1 { LAST_OUT } else { 0 });
        self.r.order();
        self.write(CONTROL, RUNS | GO);
        (self.next_out, self.going) = ((i + 1) % OUT, true);
    }
}

impl<R: World> Wires for Gem<R> {
    fn ask(&self, phy: u32, what: u32, set: Option<u16>) {
        let how = if set.is_some() { 1 << 28 } else { 2 << 28 };
        self.write(PHY, 1 << 30 | how | phy << 23 | what << 18 | 2 << 16 | set.unwrap_or(0) as u32);
    }

    fn answer(&self) -> Option<Result<u16, ()>> {
        (self.read(PHY_STATE) & 4 != 0).then(|| Ok(self.read(PHY) as u16)) // where nobody is, it reads all ones
    }
}
