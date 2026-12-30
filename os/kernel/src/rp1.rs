//! RP1, the second chip of a Raspberry Pi 5: its network card is in there, with the USB ports and the pins. It is behind
//! a PCI Express controller of its own, the same as that of the card slot. The machine's software leaves both switched
//! off, so this starts them: the way there, the clocks that the card needs, the chip at the cable, and the card. The
//! machine's fan hangs on this chip, too: it turns as fast as the processor is hot.
//!
//! Nobody waits for any of it: `up` is asked now and then and does what is due, so the rest of the machine starts in the
//! meantime. When the chip goes away it all begins again. No emulator has this chip: it is tried with one that is played
//! (os/try/rp1.rs). Its registers are known from Raspberry Pi's description and from Linux's drivers.
use crate::gem::{Gem, PUSH, World};
use crate::phy::{Change, Phy};
use crate::slot::{self, Driver, SETTINGS, Wanted};

pub const RP1: Wanted = Wanted { who: 0x0001_1de4, shown: 5 << 20, missing: "the chip with the network does not answer" };

// Inside the chip.
const CLOCKS: usize = 0x1_8000;
const PIN: usize = 0xd_4024; // what number 32 does: it holds the chip at the cable in reset, when low
const PIN_LEVELS: usize = 0xe_4000;
const PIN_PAD: usize = 0xf_4014;
const PIN_BIT: u32 = 1 << 4;
const FAN_PIN: usize = 0xd_805c; // what number 45 does
const FAN_PAD: usize = 0xf_8030;
const FAN: usize = 0x9_c000; // four that switch something on and off all the time; the fan is on the last
const FAN_HOW: usize = FAN + 0x44;
const FAN_ROUND: usize = FAN + 0x48;
const FAN_ON: usize = FAN + 0x50;
const CARD: usize = 0x10_0000;
const CALLS: usize = 0x10_8000 + 8 + CARD_CALLS * 4;
const CARD_CALLS: usize = 6; // the number of the card's interrupt
const SET: usize = 0x800; // so much further, only the bits that are ones change

// Among the clocks. PLL is the one that all of these come from.
const PLL: usize = 0x8000;
const PLL_POWER: usize = PLL + 0x04;
const PLL_TIMES: usize = PLL + 0x08;
const PLL_AND: usize = PLL + 0x0c;
const PLL_FIRST: usize = PLL + 0x10;
const PLL_SECOND: usize = PLL + 0x14;
const MAIN: usize = 0x14;
const NET: usize = 0x64;
const STAMPS: usize = 0x134;
const FAN_CLOCK: usize = 0x84;
const DIVIDED: usize = 4;
const LIVES_ON: usize = 12; // one bit for each that it can come from
const ON: u32 = 1 << 11;

/// From these thousandths of a degree on the fan turns faster, and slower again when it is 5 degrees cooler; and how
/// fast, of 255: all as the maker has it.
const HOT: [i32; 4] = [50_000, 60_000, 67_500, 75_000];
const COOLER: i32 = 5_000;
const FAST: [u32; 5] = [0, 75, 125, 175, 250];
const ROUND: u32 = 2078; // 24 thousand times a second, in ticks of the crystal

const MS: u64 = 1_000_000;
const SECOND: u64 = 1000 * MS;

#[derive(Clone, Copy, PartialEq, Debug)]
enum Step {
    Way,
    Pll { told: bool },
    Reset,
    Runs,
}

pub struct Chip<R> {
    way: Driver<R>,
    pub gem: Gem<R>,
    phy: Phy,
    me: [u8; 6],
    step: Step,
    until: u64,
    look: u64, // when to see whether the chip is still there
    cable: u64, // when the chip at the cable is asked again
    missed: u32, // frames that came without a call, one after the other
    heat: Option<usize>, // where the heat of the processor is measured, on a board with a fan
    fan: Option<usize>, // how fast it turns, once it was told
    pub trouble: Option<&'static str>,
}

impl<R: World + Clone> Chip<R> {
    pub fn new(way: Driver<R>, gem: Gem<R>, me: [u8; 6], heat: Option<usize>) -> Self {
        Chip { way, gem, phy: Phy::new(true), me, step: Step::Way, until: 0, look: 0, cable: 0, missed: 0, heat, fan: None, trouble: None }
    }

    fn read(&self, at: usize) -> u32 {
        self.gem.r.read(self.way.windows[1].start + at)
    }

    fn write(&self, at: usize, x: u32) {
        self.gem.r.write(self.way.windows[1].start + at, x);
    }

    /// All ones is what comes when the chip does not answer, and nothing to write back: the driver finds out by itself.
    fn change(&self, at: usize, mask: u32, x: u32) {
        match self.read(at) {
            u32::MAX => {}
            was => self.write(at, was & !mask | x),
        }
    }

    /// Whether the cable is in, and when to ask again.
    pub fn up(&mut self, now: u64) -> (bool, u64) {
        if self.gem.wrong {
            // Either the chip is gone, which the next look finds out, or the card begins again, but not all the time.
            self.gem.quiet();
            self.phy.again();
            (self.look, self.cable) = (now, now);
            self.trouble = Some("the network card made a mistake, and begins again");
            return (false, now + SECOND / 10);
        }
        let next = self.go(now);
        (self.phy.up, next)
    }

    /// Does what is due, and says when the next is.
    fn go(&mut self, now: u64) -> u64 {
        match self.step {
            Step::Way => {
                if !self.way.tick(now) {
                    return self.way.until();
                }
                if let Some(why) = self.way.nobody().or_else(|| self.open().err()) {
                    return self.fail(why, now);
                }
                // The card may still be at what it did before this kernel started: a reset of the way is not one of
                // the card. From here on it is known where it is, and it neither calls nor writes.
                self.gem.at = self.way.windows[1].start + CARD;
                self.gem.quiet();
                self.until = now + 100 * MS;
                self.step = Step::Pll { told: false };
                now
            }
            Step::Pll { told } => {
                if !self.pll_runs() {
                    if now >= self.until {
                        return self.fail("the clock of the chip with the network does not run", now);
                    }
                    if !told {
                        self.step = Step::Pll { told: self.set_pll() };
                    }
                    return now + MS / 10;
                }
                self.clocks();
                self.reset(true);
                self.step = Step::Reset;
                now + 5 * MS
            }
            Step::Reset => {
                self.reset(false);
                self.gem.at = self.way.windows[1].start + CARD;
                self.gem.quiet();
                self.phy = Phy::new(true);
                (self.step, self.look, self.cable, self.missed) = (Step::Runs, now, now, 0);
                now + 10 * MS
            }
            Step::Runs => {
                if now >= self.look {
                    self.look = now + SECOND;
                    if !self.way.is_open() {
                        return self.fail("the chip with the network went away", now);
                    }
                    // Frames wait here although nobody called: then somebody comes by all the time.
                    if self.gem.waits() && !self.gem.called {
                        self.missed += 1;
                    }
                    self.gem.called = true; // now and then it is asked anyway
                    self.cool();
                }
                // Only when it is due: who comes for something else costs no question.
                if now >= self.cable {
                    let change;
                    (change, self.cable) = self.phy.tick(&self.gem, now);
                    match change {
                        Change::In { speed, whole } => self.gem.begin(self.me, speed, whole),
                        Change::Out => self.gem.quiet(),
                        Change::Nothing => {}
                    }
                    self.trouble = (self.phy.known == Some(false)).then_some("the chip at the cable is not known");
                }
                let next = if self.gem.push() { self.cable.min(now + PUSH) } else { self.cable };
                if self.is_deaf() {
                    self.gem.called = true;
                    return next.min(now + MS);
                }
                next.min(self.look)
            }
        }
    }

    pub fn is_deaf(&self) -> bool {
        self.missed > 2
    }

    /// Its interrupt came.
    pub fn heard(&mut self) {
        if self.way.is_ready() {
            self.way.write(slot::RUNG, 1);
            (self.gem.called, self.missed) = (true, 0);
        }
    }

    /// The card may call again.
    pub fn frame(&mut self) -> Option<&[u8]> {
        let at = self.way.windows[1].start + CALLS + SET;
        self.gem.frame(|r| r.write(at, 4))
    }

    fn fail(&mut self, why: &'static str, now: u64) -> u64 {
        self.trouble = Some(why);
        self.gem.stop();
        self.fan = None;
        self.phy = Phy::new(true);
        // Nobody answers a call until the way is open again, and one that nobody answers would never end.
        self.way.write(slot::DEAF, !0);
        self.way.write(slot::RUNG, !0);
        self.way.restart(now + SECOND);
        self.step = Step::Way;
        now + SECOND
    }

    /// The way to the chip is there. It may answer, reach the card's memory, and call for the card.
    fn open(&mut self) -> Result<(), &'static str> {
        if self.way.windows[1].len() < 0x40_0000 {
            return Err("the chip with the network has not started");
        }
        self.way.change(SETTINGS + 4, 0xffff, 0b110);
        self.cool(); // the fan needs nothing of what follows: it is looked after even when that never gets right
        let w = &self.way;
        let mut at = w.read(SETTINGS + 0x34) as usize & 0xfc;
        for _ in 0..48 {
            if at < 0x40 {
                break;
            }
            let head = w.read(SETTINGS + at);
            if head & 0xff == 0x11 {
                let list = w.read(SETTINGS + at + 4) as usize;
                let list = w.windows.get(list & 7).filter(|w| !w.is_empty()).ok_or("the chip with the network has no way to call")?.start + (list & !7);
                for (i, x) in [slot::RING.0 as u32, 0, slot::RING.1 as u32, 0].into_iter().enumerate() {
                    self.gem.r.write(list + CARD_CALLS * 16 + i * 4, x);
                }
                w.change(SETTINGS + at, 3 << 30, 1 << 31);
                // One call for all that it has to say, until somebody says that it was heard.
                self.write(CALLS + SET, 8 | 1);
                self.write(CALLS + SET, 4);
                return Ok(());
            }
            at = head as usize >> 8 & 0xfc;
        }
        Err("the chip with the network has no way to call")
    }

    /// The one clock that the others come from: 20 times that of its crystal, 50 MHz, and a fifth of that at its first way
    /// out. When it runs like that it is left alone.
    fn pll_runs(&self) -> bool {
        let c = |at| self.read(CLOCKS + at);
        c(PLL) & 0x8000_003f == 0x8000_0001 && c(PLL_TIMES) == 20 && c(PLL_AND) & 0xff_ffff == 0 && c(PLL_POWER) & 0x29 == 0 && c(PLL_FIRST) >> 12 & 0x77 == 0x51
    }

    /// Before it is set, the chip itself has to live on the crystal. False when it does not yet.
    fn set_pll(&self) -> bool {
        self.change(CLOCKS + MAIN, 3, 0);
        if self.read(CLOCKS + MAIN + LIVES_ON) & 1 == 0 {
            return false;
        }
        for (at, x) in [(PLL_POWER, 0x3f), (PLL_TIMES, 20), (PLL_AND, 0), (PLL, 1), (PLL_FIRST, 0x5_1000), (PLL_POWER, 4)] {
            self.write(CLOCKS + at, x);
        }
        true
    }

    /// The chip runs at 200 MHz, and the card sends with 125.
    fn clocks(&self) {
        let (read, change) = (|at| self.read(CLOCKS + at), |at, mask, x| self.change(CLOCKS + at, mask, x));
        if read(MAIN) & 3 != 2 || read(MAIN + DIVIDED) != 1 {
            self.write(CLOCKS + MAIN + DIVIDED, 1);
            change(MAIN, 3, 2);
        }
        if read(PLL_SECOND) & 0x1_1f00 != 0x800 {
            change(PLL_SECOND, 0x1_1f00, 0x1_0800); // it holds still while it is changed
            read(PLL_SECOND);
            change(PLL_SECOND, 0x1_0000, 0);
        }
        // From the second way out of the PLL, and from the crystal.
        self.clock(NET, 0);
        self.clock(STAMPS, 0);
    }

    /// One of the clocks runs, as fast as what it comes from.
    fn clock(&self, clock: usize, from: u32) {
        let clock = CLOCKS + clock;
        if self.read(clock) & (ON | 0x3e0) != ON | from || self.read(clock + DIVIDED) != 1 {
            self.change(clock, ON, 0);
            self.write(clock + DIVIDED, 1);
            self.change(clock, 0x3e0, from);
            self.change(clock, ON, ON);
        }
    }

    /// The fan, by the heat of the processor. Whatever goes wrong here leaves it fast: so it is, too, as long as nobody
    /// drives its pin.
    /// shortcut: nobody hears of a fan that stands still, or how hot it is; the chip counts the turns, once the app asks
    fn cool(&mut self) {
        let Some(at) = self.heat else { return };
        let fast = speed(self.gem.r.read(at + 0x200), self.fan.unwrap_or(0));
        if self.fan == Some(fast) {
            return;
        }
        if self.fan.is_none() {
            self.clock(FAN_CLOCK, 2 << 5); // the crystal, 50 MHz
            self.write(CLOCKS + FAN_CLOCK + 8, 0); // no part of a tick
            self.write(FAN_ROUND, ROUND);
            self.write(FAN_HOW, 1 << 8 | 1 << 3 | 1); // on is low
        }
        self.write(FAN_ON, FAST[fast] * ROUND / 255);
        self.change(FAN, 0, 1 << 31 | 1 << 3); // the last one is on, and takes what was just written
        if self.fan.is_none() {
            self.change(FAN_PAD, 0x8c, 4); // it drives, and pulls down
            self.change(FAN_PIN, 0xf01f, 0);
        }
        self.fan = Some(fast);
    }

    /// Holds the chip at the cable in reset, or lets it go.
    fn reset(&self, on: bool) {
        self.change(PIN_LEVELS, PIN_BIT, if on { 0 } else { PIN_BIT });
        self.change(PIN_LEVELS + 4, PIN_BIT, PIN_BIT); // a way out
        self.change(PIN_PAD, 0x80, 0);
        self.change(PIN, 0xf01f, 5); // as the two above say
    }
}

/// How fast the fan shall turn, by what the sensor says and how fast it turned.
fn speed(said: u32, was: usize) -> usize {
    let heat = 450_000 - 550 * (said & 0x3ff) as i32;
    if said & (1 << 16 | 1 << 10) == 0 || !(-40_000..130_000).contains(&heat) {
        return HOT.len(); // it does not know
    }
    (0..HOT.len()).filter(|&i| heat >= HOT[i] - if was > i { COOLER } else { 0 }).count()
}
