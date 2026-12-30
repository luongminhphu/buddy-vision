//! The PCI Express slot of a Raspberry Pi 5 and of a Compute Module 4, from no power to a card that a program can drive:
//! the controller, the line to the card, a switch between them if there is one, and the card's windows. On a Pi 5 the
//! same controller also leads to the chip with the network, see rp1.rs.
//!
//! It never waits: the scheduler calls `tick`, and each step says when the next is due. So the kernel serves everybody
//! else in the 0.1 s that the standard gives a card to wake. It touches nothing but `Registers`, so it is tried on any
//! computer with a slot that is played (os/try/slot.rs): no emulator has one.
//!
//! The names of the registers and what they do are known from the drivers of Linux and U-Boot; the maker gives out no
//! description.
use crate::tree::Bridge;
use core::ops::Range;
use core::sync::atomic::{AtomicU8, Ordering::Relaxed};

/// What shall be behind a controller, and how much of the processor's addresses leads to it.
#[derive(Clone, Copy)]
pub struct Wanted {
    pub who: u32,
    pub shown: usize,
    pub missing: &'static str,
}

/// The one kind of card that a program of ours can drive. Its three windows need 36 KB.
pub const HAILO_8: Wanted = Wanted { who: 0x2864_1e60, shown: 1 << 20, missing: "no AI chip is in the slot" };

/// By physical address, 32 bits at a time.
pub trait Registers {
    fn read(&self, at: usize) -> u32;
    fn write(&self, at: usize, x: u32);
    /// How far the lines of a Pi 5 are measured, which all its controllers share: see SETTLED.
    fn settled(&self) -> &AtomicU8;
}

const BY_ANOTHER: u8 = 1; // it goes on now
const SETTLED: u8 = 2;

// Of the controller. Up to 0x1000 it is a bridge as the standard describes it.
const ABILITY: usize = 0xac; // what the standard says about its line
const ENDS: usize = 0x188;
const KIND: usize = 0x43c;
const LINE: usize = 0x4dc; // what it says it can do
const PLL_WHICH: usize = 0x1100;
const PLL_WHAT: usize = 0x1104;
const PHY: usize = 0x1804;
const PHY_CLOCK: usize = 0x184c;
const CONTROL: usize = 0x4008;
const OUT: usize = 0x400c; // the window through which the processor sees the card
const IN: usize = 0x402c; // the windows through which the card sees memory
const BELL: usize = 0x4044; // a write of the card to there is an interrupt
const BELL_WHAT: usize = 0x404c;
const RETRY: usize = 0x405c;
const RESET: usize = 0x4064;
const STATUS: usize = 0x4068;
const OUT_MB: usize = 0x4070;
const OUT_HIGH: usize = 0x4080;
const BUS: usize = 0x40a4;
const PATIENCE: usize = 0x40a8;
const IN_WHERE: usize = 0x40ac;
const IN_MORE: usize = 0x40d4;
const IN_MORE_WHERE: usize = 0x410c;
const SILENCE: usize = 0x4170;
pub const RUNG: usize = 0x4508; // a 1 says that the call was heard
pub const DEAF: usize = 0x4510;
const HEARS: usize = 0x4514;
pub const SETTINGS: usize = 0x8000; // of the card that WHOSE names
const WHOSE: usize = 0x9000;
const SWITCHES: usize = 0x9210; // of a CM4 only: 1 holds the card in reset, 2 the controller

/// Where the card writes to call, and what. Below 4 GB, as some cards know no more.
pub const RING: (usize, usize) = (0xffff_fffc, 0x6540);

const US: u64 = 1_000;
const MS: u64 = 1_000_000;

#[derive(Clone, Copy, PartialEq, Debug)]
enum Step {
    Begin,
    Settle,
    Settling,
    Hold,
    Release,
    Power,
    Open,
    Pll(usize),
    Go,
    Line,
    Look,
    Ready,
    Nobody(&'static str),
}

#[derive(PartialEq, Debug)]
enum Seen {
    Card,
    Others,
    Perhaps, // something may still wake up
}

pub struct Driver<R> {
    r: R,
    pub b: Bridge,
    wanted: Wanted,
    room: Range<usize>, // all the memory that the card shall reach. A power of two, at a multiple of itself
    step: Step,
    next: u64, // when the next step is due, in ns
    until: u64, // when a step gives up
    card: u32, // its number behind the slot, for WHOSE
    pub windows: [Range<usize>; 6], // of the card, as the processor sees them
}

impl<R: Registers> Driver<R> {
    pub fn new(r: R, b: Bridge, wanted: Wanted, room: Range<usize>) -> Self {
        assert!(room.len().is_power_of_two() && room.start.is_multiple_of(room.len()));
        Driver { r, b, wanted, room, step: Step::Begin, next: 0, until: 0, card: 0, windows: [const { 0..0 }; 6] }
    }

    pub fn read(&self, at: usize) -> u32 {
        self.r.read(self.b.at + at)
    }

    pub fn write(&self, at: usize, x: u32) {
        self.r.write(self.b.at + at, x);
    }

    pub fn change(&self, at: usize, mask: u32, x: u32) {
        self.write(at, self.read(at) & !mask | x);
    }

    /// How much further along the card finds memory. Above 4 GB, so that no address of it is also one of a window or
    /// of the bell.
    pub fn shift(b: &Bridge) -> usize {
        if b.five.is_some() { 0x10_0000_0000 } else { 0x4_0000_0000 }
    }

    /// From the start: whatever the card was at, it forgets.
    pub fn restart(&mut self, now: u64) {
        if self.step == Step::Settling {
            self.r.settled().store(0, Relaxed);
        }
        (self.step, self.next) = (Step::Begin, now);
    }

    pub fn is_ready(&self) -> bool {
        self.step == Step::Ready
    }

    /// Why there is no card.
    pub fn nobody(&self) -> Option<&'static str> {
        if let Step::Nobody(why) = self.step { Some(why) } else { None }
    }

    /// Whether a question to the card gets an answer at all. Without a line, a CM4 takes one as a fault of memory.
    pub fn is_there(&self) -> bool {
        self.is_ready() && self.line()
    }

    /// Whether the card is still as it was started. One that was out for a moment has forgotten it all.
    pub fn is_open(&self) -> bool {
        let there = |w: &Range<usize>| (w.start - self.b.window.start + self.b.there) as u32;
        let first = &self.windows[0];
        self.is_there() && (first.is_empty() || self.read(SETTINGS + 0x10) & !15 == there(first))
    }

    fn line(&self) -> bool {
        self.read(STATUS) & 0x30 == 0x30
    }

    pub fn until(&self) -> u64 {
        if matches!(self.step, Step::Ready | Step::Nobody(_)) { u64::MAX } else { self.next }
    }

    fn hold_card(&self, on: bool) {
        match self.b.five {
            None => self.change(SWITCHES, 1, on as u32),
            Some(_) => self.change(RESET, 4, (!on as u32) << 2),
        }
    }

    fn hold_bridge(&self, on: bool) {
        match &self.b.five {
            None => self.change(SWITCHES, 2, (on as u32) << 1),
            Some(five) => self.r.write(five.reset.0 + if on { 0 } else { 4 }, five.reset.1),
        }
    }

    /// Does what is due. True when it came to an end: there is a card, or there is none.
    pub fn tick(&mut self, now: u64) -> bool {
        if now < self.until() {
            return false;
        }
        let (step, wait) = self.go(now);
        if let Step::Nobody(_) = step {
            // shortcut: the controller itself stays on, some tens of milliwatts; switch it off when it is known how the
            // one of a Pi 5 does that without a hang (Linux leaves it on, too)
            self.hold_card(true);
        }
        (self.step, self.next) = (step, now + wait);
        self.until() == u64::MAX
    }

    fn go(&mut self, now: u64) -> (Step, u64) {
        match self.step {
            Step::Begin => {
                if self.b.five.is_none() || self.r.settled().load(Relaxed) == SETTLED {
                    self.hold_card(true);
                    (Step::Hold, 200 * US)
                } else {
                    self.hold_bridge(false); // it may be off since the machine was switched on, and then nothing answers
                    (Step::Settle, 200 * US)
                }
            }
            // The Pi 5 measures its lines once. All its slots share that, so what is done already stays done, and what
            // another one began is left to it.
            Step::Settle if self.r.settled().load(Relaxed) == BY_ANOTHER => (Step::Settle, 100 * US),
            Step::Settle if self.r.settled().load(Relaxed) == SETTLED => (Step::Begin, 0),
            Step::Settle => {
                self.r.settled().store(BY_ANOTHER, Relaxed);
                let at = self.b.five.as_ref().unwrap().settle;
                if self.r.read(at + 8) & 1 == 0 {
                    self.r.write(at, self.r.read(at) | 1);
                }
                self.until = now + 5 * MS;
                (Step::Settling, 100 * US)
            }
            Step::Settling => {
                let at = self.b.five.as_ref().unwrap().settle;
                if self.r.read(at + 8) & 1 == 0 {
                    if now < self.until {
                        return (Step::Settling, 100 * US);
                    }
                    self.r.settled().store(0, Relaxed);
                    return (Step::Nobody("the slot does not settle"), 0);
                }
                self.r.write(at, self.r.read(at) & !1);
                self.r.settled().store(SETTLED, Relaxed);
                self.hold_card(true); // its software may have looked for a disk there, and left it running
                (Step::Hold, 200 * US)
            }
            Step::Hold => {
                self.hold_bridge(true);
                (Step::Release, 200 * US)
            }
            Step::Release => {
                self.hold_bridge(false);
                (Step::Power, 200 * US)
            }
            Step::Power => {
                self.hold_card(true);
                // Its clock runs all the time: a line that dozes is what a Hailo-8 gets lost over.
                self.change(if self.b.five.is_some() { 0x4304 } else { 0x4204 }, 0x0820_0002, 0);
                (Step::Open, 200 * US)
            }
            Step::Open => {
                if self.read(STATUS) & 0x80 == 0 {
                    return (Step::Nobody("the slot is not one for cards"), 0);
                }
                self.open();
                self.until = now + 5 * MS;
                (if self.b.five.is_some() { Step::Pll(0) } else { Step::Go }, 0)
            }
            // The Pi 5 has a clock of 54 MHz there, which the controller does not expect.
            Step::Pll(i) => {
                const TELL: [(u32, u32); 8] = [(0x1f, 0x1600), (0x16, 0x50b9), (0x17, 0xbda1), (0x18, 0x0094), (0x19, 0x97b4), (0x1b, 0x5030), (0x1c, 0x5030), (0x1e, 0x0007)];
                if i > 0 && self.read(PLL_WHAT) >> 31 != 0 {
                    return if now < self.until { (self.step, 20 * US) } else { (Step::Nobody("the clock of the slot does not answer"), 0) };
                }
                let Some((which, what)) = TELL.get(i) else {
                    self.change(PHY_CLOCK, 0xff, 18); // one tick of it, in ns
                    return (Step::Go, 200 * US);
                };
                self.write(PLL_WHICH, *which);
                self.read(PLL_WHICH);
                self.write(PLL_WHAT, 1 << 31 | what);
                (Step::Pll(i + 1), 20 * US)
            }
            Step::Go => {
                self.hold_card(false);
                self.until = now + 200 * MS;
                (Step::Line, 100 * MS) // the standard gives it so long before anybody may ask it
            }
            Step::Line => {
                if !self.line() {
                    return if now < self.until { (Step::Line, 5 * MS) } else { (Step::Nobody("no card is in the slot"), 0) };
                }
                // A card that is not ready yet says so, instead of the processor standing still until it is.
                self.change(ABILITY + 0x1c, 0xffff_0010, 0x10);
                self.until = now + 1000 * MS;
                (Step::Look, 0)
            }
            Step::Look => {
                if !self.line() {
                    return (Step::Nobody("the card in the slot went away"), 0);
                }
                self.write(0x18, 0xff_0100); // whatever is not the controller itself is behind it
                match self.look(1, 1) {
                    Seen::Card if self.windows.iter().all(|w| w.end <= self.b.window.start + self.wanted.shown) => {
                        self.pass(0);
                        self.write(WHOSE, self.card); // and that stays so
                        (Step::Ready, 0)
                    }
                    Seen::Card => (Step::Nobody("the card in the slot wants too much room"), 0),
                    Seen::Perhaps if now < self.until => (Step::Look, 10 * MS),
                    _ => (Step::Nobody(self.wanted.missing), 0),
                }
            }
            Step::Ready | Step::Nobody(_) => (self.step, 0),
        }
    }

    /// Everything about the controller that stays as it is while a card is in use.
    fn open(&self) {
        let b = &self.b;
        let five = b.five.is_some();
        let high = |x: usize| (x >> 32) as u32;
        let size = |bytes: usize| bytes.trailing_zeros() - 15; // from 64 KB on
        // Its writes come 128 bytes at a time, and a question about settings that nobody answers gets all ones. It also
        // wants to know how much memory there is: the most that such a machine is sold with, or more.
        let most = size(if five { 64 << 30 } else { 8 << 30 });
        self.change(CONTROL, 0xf830_3480, most << 27 | (five as u32) << 20 | 0x3480);
        // The card sees its own room in memory. On a Pi 5 nothing else at all.
        // shortcut: the controller of a CM4 shows memory only from address 0 on, so there the card also sees what lies
        // below its room; a slot of a CM4 needs a driver in the program that it can trust
        let (from, seen) = if five { (self.room.start, self.room.len()) } else { (0, self.room.end.next_power_of_two()) };
        for i in 0..if five { 10 } else { 3 } {
            let (at, to) = if i < 3 { (IN + i * 8, IN_WHERE + i * 8) } else { (IN_MORE + (i - 3) * 8, IN_MORE_WHERE + (i - 3) * 8) };
            // The second one, as that is the only one for memory on a CM4.
            let there = from + Self::shift(b);
            let (what, where_from) = if i == 1 { (there | size(seen) as usize, from | 1) } else { (0, 0) };
            self.write(at, what as u32);
            self.write(at + 4, high(what));
            if five {
                self.write(to, where_from as u32);
                self.write(to + 4, high(where_from));
            }
        }
        if five {
            // A card that is silent costs a read 2 ms at most, and the answer is all ones, not a fault of memory.
            // Linux waits 250 ms, with everybody else out of the kernel. shortcut: whether the line of a real card is
            // ever away for longer without a fault is not measured; do that on the first board
            self.change(BUS, 0, 1 << 13 | 1 << 19);
            self.write(SILENCE, !0);
            self.write(PATIENCE, 1_500_000); // of 750 MHz
            self.write(RETRY, 750_000);
        }
        self.write(OUT, b.there as u32);
        self.write(OUT + 4, high(b.there));
        let (first, last) = (b.window.start >> 20, (b.window.start + self.wanted.shown - 1) >> 20);
        self.change(OUT_MB, 0xfff0_fff0, (last as u32 & 0xfff) << 20 | (first as u32 & 0xfff) << 4);
        self.change(OUT_HIGH, 0xff, first as u32 >> 12);
        self.change(OUT_HIGH + 4, 0xff, last as u32 >> 12);
        // One call is enough: the program asks the card what it is about.
        self.write(DEAF, !1);
        self.write(RUNG, !0);
        self.write(HEARS, 1);
        self.write(BELL, RING.0 as u32 | 1);
        self.write(BELL + 4, 0);
        self.write(BELL_WHAT, 0xffe0_0000 | RING.1 as u32);
        self.change(ENDS, 0xc, 0); // the lower byte first
        self.change(KIND, 0xff_ffff, 0x06_0400); // a bridge
        // The line never dozes, see above. A slot of a Pi 5 has pins for one lane, whatever its controller says.
        self.change(LINE, 0xc00, 0);
        if b.lanes != 0 && self.read(LINE) >> 4 & 0x3f != b.lanes {
            self.change(LINE, 0x3f0, b.lanes << 4);
            self.change(PHY, 8, 8);
        }
        if b.speed != 0 {
            self.change(LINE, 0xf, b.speed);
            self.change(ABILITY + 0x30, 0xffff_000f, b.speed);
        }
    }

    /// Looks for the card, also behind a switch, which is how a board with two places does it. Only the way that is
    /// looked at has numbers for its buses, so that no two parts ever answer to the same one; and only the way to the
    /// chip is opened. `places` is how many may be on this bus: a line has one at its end, a switch has many inside.
    fn look(&mut self, bus: u32, places: u32) -> Seen {
        let mut seen = Seen::Others;
        for place in 0..places {
            let name = bus << 20 | place << 15;
            self.write(WHOSE, name);
            let who = self.read(SETTINGS);
            if who == self.wanted.who {
                self.card = name;
                let windows = windows(|at| self.read(SETTINGS + at), |at, x| self.write(SETTINGS + at, x), self.b.there);
                let here = |at: usize| at - self.b.there + self.b.window.start;
                self.windows = windows.map(|w| if w.is_empty() { 0..0 } else { here(w.start)..here(w.end) });
                return Seen::Card;
            }
            if who == !0 || who & 0xffff == 1 {
                if places == 1 || who != !0 {
                    seen = Seen::Perhaps;
                }
                continue;
            }
            if self.read(SETTINGS + 0xc) >> 16 & 0x7f != 1 || bus == 5 {
                continue;
            }
            // Another bridge. The upper end of a switch has the others behind it, each with one place of its own.
            let mut at = self.read(SETTINGS + 0x34) & 0xfc;
            let mut inside = 1;
            for _ in 0..48 {
                if at < 0x40 {
                    break;
                }
                let head = self.read(SETTINGS + at as usize);
                if head & 0xff == 0x10 && head >> 20 & 0xf == 5 {
                    inside = 32;
                }
                at = head >> 8 & 0xfc;
            }
            self.write(SETTINGS + 0x18, 0xff << 16 | (bus + 1) << 8 | bus);
            let behind = self.look(bus + 1, inside);
            self.write(WHOSE, name);
            if behind == Seen::Card {
                self.pass(SETTINGS);
                return behind;
            }
            self.write(SETTINGS + 0x18, 0);
            if behind == Seen::Perhaps {
                seen = behind;
            }
        }
        seen
    }

    /// A bridge lets through what is for the card, and what the card says.
    fn pass(&self, settings: usize) {
        let (first, last) = (self.b.there as u32, (self.b.there + self.wanted.shown - 1) as u32);
        self.write(settings + 0x1c, 0xf0); // no ports,
        self.write(settings + 0x20, last & 0xfff0_0000 | first >> 16 & 0xfff0);
        self.write(settings + 0x24, 0xfff0); // and no second window: they end before they begin
        self.write(settings + 0x28, 0);
        self.write(settings + 0x2c, 0);
        self.write(settings + 4, 0b110);
    }
}

/// Asks a card how large its windows are, and puts them one behind the other, from this address on, the largest first:
/// so none leaves a gap. Says where they are.
pub fn windows(read: impl Fn(usize) -> u32, write: impl Fn(usize, u32), mut free: usize) -> [Range<usize>; 6] {
    let mut sizes = [0; 6];
    let mut i = 0;
    while i < 6 {
        let at = 0x10 + i * 4;
        write(at, !0);
        let said = read(at);
        sizes[i] = (!(said & !15)).wrapping_add(1) as usize;
        if said & 6 == 4 && i < 5 {
            i += 1;
            write(0x10 + i * 4, 0); // the upper half
        }
        i += 1;
    }
    let mut windows = [const { 0..0 }; 6];
    while let Some(i) = (0..6).filter(|i| sizes[*i] > 0).max_by_key(|i| sizes[*i]) {
        let size = core::mem::take(&mut sizes[i]);
        free = free.next_multiple_of(size.max(4096)); // no two in one page, as pages are what programs get
        windows[i] = free..free + size;
        write(0x10 + i * 4, free as u32);
        free += size;
    }
    windows
}
