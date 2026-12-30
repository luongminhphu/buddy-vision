//! The chip between a network card and the cable (the PHY): on every Raspberry Pi 4 and 5 a BCM54213PE. The card asks it
//! for one register at a time, which takes some 30 us, so nobody waits for an answer: `tick` says when to come again.
use net::SECOND;

/// How a card asks. An answer is None as long as it has not come, and an error when nobody gave one.
pub trait Wires {
    fn ask(&self, phy: u32, what: u32, set: Option<u16>);
    fn answer(&self) -> Option<Result<u16, ()>>;
}

// Every network chip has these registers.
const CONTROL: u32 = 0;
const STATE: u32 = 1;
const MAKER: u32 = 2;
const WE_CAN: u32 = 4;
const THEY_CAN: u32 = 5;
const WE_CAN_GIGABIT: u32 = 9;
const THEY_CAN_GIGABIT: u32 = 10;
// And two of this maker, with more registers behind them.
const MORE: u32 = 0x18;
const SHADOW: u32 = 0x1c;

const BROADCOM: u16 = 0x600d;
const SLOW: u16 = 0x01e1; // all that is below a gigabit

#[derive(Clone, Copy, PartialEq, Debug)]
enum Step {
    Maker,
    More,
    MoreIs,
    MoreSet,
    Clock,
    ClockIs,
    ClockSet,
    Slow,
    Gigabit,
    Control,
    SlowSet,
    GigabitSet,
    Anew,
    State,
    TheirGigabit,
    TheirSlow,
}

#[derive(PartialEq, Debug)]
pub enum Change {
    Nothing,
    Out,
    In { speed: u32, whole: bool }, // 2 is a gigabit, 1 a tenth of it, 0 a hundredth; whole: both ways at once
}

pub struct Phy {
    number: u32,
    delays: bool, // it also moves the clock of what goes by a quarter of its beat; else the card does
    step: Step,
    asked: bool,
    waited: u8, // how often the answer was not there yet
    kept: u16,    // between one step and a later one
    gigabit: u16, // what this side can do
    slow: u16,    // what it was told before
    pub up: bool,
    pub known: Option<bool>, // whether it is the chip that this driver is for
}

impl Phy {
    /// It is number 1 on a Raspberry Pi 4, 400 and 5, and number 0 on a Compute Module 4: both are tried.
    pub fn new(delays: bool) -> Self {
        Phy { number: 1, delays, step: Step::Maker, asked: false, waited: 0, kept: 0, gigabit: 0, slow: 0, up: false, known: None }
    }

    /// Looks at the cable again as if it had been out: the card needs to be told anew what goes over it.
    pub fn again(&mut self) {
        if self.up {
            (self.up, self.asked, self.step) = (false, false, Step::State);
        }
    }

    /// What there is to ask in this step, or to set.
    fn question(&self) -> (u32, Option<u16>) {
        match self.step {
            Step::Maker => (MAKER, None),
            Step::More => (MORE, Some(0x7007)),
            Step::MoreIs => (MORE, None),
            Step::MoreSet => (MORE, Some(0x8007 | self.kept & 0x7ff8 | 0x100)), // it moves the clock of what comes
            Step::Clock => (SHADOW, Some(3 << 10)),
            Step::ClockIs => (SHADOW, None),
            Step::ClockSet => (SHADOW, Some(0x8000 | 3 << 10 | self.kept & 0x1ff | (self.delays as u16) << 9)),
            Step::Slow => (WE_CAN, None),
            Step::Gigabit => (WE_CAN_GIGABIT, None),
            Step::Control => (CONTROL, None),
            Step::SlowSet => (WE_CAN, Some(SLOW)),
            Step::GigabitSet => (WE_CAN_GIGABIT, Some(self.gigabit)),
            Step::Anew => (CONTROL, Some(0x1200)),
            Step::State => (STATE, None),
            Step::TheirGigabit => (THEY_CAN_GIGABIT, None),
            Step::TheirSlow => (THEY_CAN, None),
        }
    }

    /// Whether the cable was put in or pulled out, and when to come again.
    pub fn tick(&mut self, wires: &impl Wires, now: u64) -> (Change, u64) {
        let mut change = Change::Nothing;
        if self.asked {
            // Wires that never come to an end are as good as nobody there: not a look every 30 us for ever.
            let answer = match wires.answer() {
                None if self.waited < 8 => {
                    self.waited += 1;
                    return (change, now + 30_000);
                }
                answer => answer.unwrap_or(Err(())),
            };
            (self.asked, self.waited) = (false, 0);
            // Where nobody is, all bits are ones.
            let x = answer.unwrap_or(!0);
            if x == !0 && self.step != Step::Maker {
                return (change, now + SECOND / 10); // that says nothing about the cable
            }
            let rest;
            (change, rest) = self.go(x);
            if rest {
                return (change, now + if self.up { SECOND } else { SECOND / 10 });
            }
        }
        let (what, set) = self.question();
        wires.ask(self.number, what, set);
        self.asked = true;
        (change, now + 40_000)
    }

    /// The answer came. True when the next question has time.
    fn go(&mut self, x: u16) -> (Change, bool) {
        self.step = match self.step {
            Step::Maker if x != BROADCOM => {
                // It may still wake up. When neither number answers, somebody is told.
                if self.number == 0 {
                    self.known = Some(false);
                }
                self.number ^= 1;
                return (Change::Nothing, self.number == 1);
            }
            Step::Maker => {
                self.known = Some(true);
                Step::More
            }
            Step::More => Step::MoreIs,
            Step::MoreIs => {
                self.kept = x;
                Step::MoreSet
            }
            Step::MoreSet => Step::Clock,
            Step::Clock => Step::ClockIs,
            Step::ClockIs => {
                self.kept = x;
                Step::ClockSet
            }
            Step::ClockSet => Step::Slow,
            Step::Slow => {
                self.slow = x;
                Step::Gigabit
            }
            Step::Gigabit => {
                (self.kept, self.gigabit) = (x, x & !0x300 | 0x200);
                Step::Control
            }
            // It has looked for the other end by itself since the power came. Only if it was told otherwise it starts
            // anew, as that takes seconds.
            // shortcut: no frames that ask the other to wait: what does not fit is lost and sent again
            Step::Control if x & 0x5c00 == 0x1000 && self.slow & 0xfff == SLOW && self.kept == self.gigabit => Step::State,
            Step::Control => Step::SlowSet,
            Step::SlowSet => Step::GigabitSet,
            Step::GigabitSet => Step::Anew,
            Step::Anew => Step::State,
            // Once it was out this says so, also when it is in again: what is on the other side may be another.
            Step::State if x & 4 == 0 => {
                let was = core::mem::take(&mut self.up);
                return (if was { Change::Out } else { Change::Nothing }, true);
            }
            Step::State if self.up => return (Change::Nothing, true),
            Step::State => Step::TheirGigabit,
            Step::TheirGigabit => {
                self.kept = x >> 2 & self.gigabit & 0x300; // what both can do
                Step::TheirSlow
            }
            Step::TheirSlow => {
                (self.up, self.step) = (true, Step::State);
                // The best that both sides can do.
                let (speed, whole) = match (self.kept, x & SLOW) {
                    (1.., _) => (2, self.kept & 0x200 != 0),
                    (_, x) if x & 0x180 != 0 => (1, x & 0x100 != 0),
                    (_, x) => (0, x & 0x40 != 0),
                };
                return (Change::In { speed, whole }, true);
            }
        };
        (Change::Nothing, false)
    }
}
