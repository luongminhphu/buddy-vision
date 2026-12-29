//! The memory card, behind a controller that follows the SD Host Controller standard: the same driver for a Raspberry
//! Pi 4 and 5. It does one thing at a time, by itself, and calls when it is done. The controllers of the Raspberry Pi take
//! only whole words of 32 bits.
//! shortcut: SD cards only, at 25 MB/s: the faster ways need the card's voltage changed by the board's other chips, and
//! memory that is soldered on a board (some CM4 and CM5) speaks another language
use crate::memory::{self, PAGE};
use crate::tree;
use crate::{KOFF, say, since_start};

const SIZE: usize = 0x04; // of a block, and how many
const ARGUMENT: usize = 0x08;
const COMMAND: usize = 0x0c;
const ANSWER: usize = 0x10;
const STATE: usize = 0x24;
const HOST: usize = 0x28; // width, speed, how it reads memory, power
const CLOCK: usize = 0x2c; // and how long it is patient, and what it forgets
const NEWS: usize = 0x30;
const NEWS_KEPT: usize = 0x34;
const NEWS_CALLS: usize = 0x38;
const CAN: usize = 0x40;
const LIST: usize = 0x58;
const VERSION: usize = 0xfc;

const ANSWERED: u32 = 1;
const DONE: u32 = 2;
const BAD: u32 = 0xffff_8000;

const SPEEDS: [usize; 3] = [50_000_000, 25_000_000, 12_500_000];
/// Longer than any card takes for the most that is asked at once.
const PATIENCE: u64 = 3_000_000_000;
const TRIES: u32 = 4;

/// The most pages that go at once.
/// shortcut: the caches are cleaned for all of them in one visit to the kernel; measure on a board what that takes
pub const MOST: usize = 64;

pub struct Card {
    at: usize,
    list: usize, // of the pieces of memory that it is to read or write; a page, physical
    shift: usize,
    base: usize, // Hz
    speed: usize, // which of SPEEDS
    name: u32, // the card's, for commands
    ready: bool,
    by_block: bool, // counts in blocks of 512 bytes, not in bytes
    pub pages: u32,
    // What it does now.
    asked: Option<(bool, u32, usize)>, // write, from which page, how many
    tries: u32,
    until: u64,
    resting: u64, // after a mistake, until the card is ready again: when to look at it next; or 0
}

/// How a request ended.
#[derive(PartialEq, Clone, Copy)]
pub enum End {
    NotYet,
    Done,
    Failed,
}

impl Card {
    fn read(&self, what: usize) -> u32 {
        unsafe { ((self.at + what) as *const u32).read_volatile() }
    }

    fn write(&self, what: usize, x: u32) {
        unsafe { ((self.at + what) as *mut u32).write_volatile(x) };
        // Two words for the same place must not follow one another within some beats of a slow clock (Pi 4).
        if self.speed == usize::MAX {
            wait(20_000);
        }
    }

    /// Waits for something that takes a moment. Only while the machine starts, and after mistakes: then all others wait
    /// too, so each is a millisecond at most. What takes longer is awaited in `look`.
    fn wait_for(&self, ns: u64, f: impl Fn(&Card) -> bool) -> Result<(), &'static str> {
        let until = since_start() + if self.ready { ns.min(1_000_000) } else { ns };
        while !f(self) {
            if since_start() > until {
                return Err("the controller does not answer");
            }
        }
        Ok(())
    }

    fn set_clock(&self, hz: usize) -> Result<(), &'static str> {
        let half = self.base.div_ceil(2 * hz).min(1023) as u32;
        let patient = 0xe << 16;
        // The same place three times, and the clock stands in between: each word gets its time (Pi 4), whatever the
        // speed was.
        self.write(CLOCK, patient);
        wait(20_000);
        self.write(CLOCK, patient | (half & 0xff) << 8 | (half >> 8) << 6 | 1);
        wait(20_000);
        let steady = self.wait_for(100_000_000, |c| c.read(CLOCK) & 2 != 0);
        self.write(CLOCK, patient | (half & 0xff) << 8 | (half >> 8) << 6 | 5); // in any case: nobody else would
        wait(20_000);
        steady
    }

    fn command(&self, which: u32, argument: u32, how: u32) -> Result<u128, &'static str> {
        // Answers: none, 136 bits, 48 bits, 48 bits and then the card is busy.
        let (answer, checked) = match which {
            0 => (0, 0),
            2 | 9 => (1, 1 << 3),
            41 => (2, 0),
            7 => (3, 3 << 3),
            12 => (2, 3 << 3), // it is busy afterwards too, but `look` waits for that
            _ => (2, 3 << 3),
        };
        self.wait_for(500_000_000, |c| c.read(STATE) & if which == 12 { 1 } else { 3 } == 0)?;
        self.write(NEWS, !0);
        self.write(ARGUMENT, argument);
        let stops = ((which == 12) as u32 * 3) << 6;
        self.write(COMMAND, which << 24 | (stops | answer | checked | (how & 1) << 5) << 16 | how >> 1);
        self.wait_for(500_000_000, |c| c.read(NEWS) & (ANSWERED | BAD) != 0)?;
        if self.read(NEWS) & BAD != 0 {
            self.forget();
            return Err("the card does not answer");
        }
        if answer == 3 {
            self.wait_for(500_000_000, |c| c.read(STATE) & 1 << 20 != 0)?;
        }
        Ok((0..4).fold(0, |all, i| all | (self.read(ANSWER + i * 4) as u128) << (i * 32)))
    }

    /// The controller forgets a command and what came with it.
    fn forget(&self) {
        self.write(CLOCK, self.read(CLOCK) | 6 << 24);
        let _ = self.wait_for(10_000_000, |c| c.read(CLOCK) & 6 << 24 == 0);
        self.write(NEWS, !0);
    }

    /// Finds the card and makes it ready.
    /// shortcut: the machine waits for that; a card may take some tenths of a second after it got power
    pub fn start(m: &tree::Card) -> Result<Card, &'static str> {
        let list = memory::reachable(PAGE, &m.reach).ok_or("no memory that it can reach")?;
        let at = memory::device(m.at, 0x100);
        let mut c = Card { at, list, shift: m.shift, base: 0, speed: usize::MAX, name: 0, ready: false, by_block: false, pages: 0, asked: None, tries: 0, until: 0, resting: 0 };
        if let Some(more) = m.more {
            // Pi 5: which of its two ways to take the time suits a card.
            let pins = (memory::device(more, 0x200) + 0x44) as *mut u32;
            unsafe { pins.write_volatile(pins.read_volatile() & !3 | 2) };
        }
        c.write(CLOCK, 1 << 24);
        c.wait_for(100_000_000, |c| c.read(CLOCK) & 1 << 24 == 0)?;
        if c.read(VERSION) >> 16 & 0xff < 2 {
            return Err("its controller is too old");
        }
        c.base = m.clock.unwrap_or((c.read(CAN) >> 8 & 0xff) as usize * 1_000_000);
        if c.base == 0 {
            return Err("nobody says how fast its controller is");
        }
        c.write(NEWS_KEPT, !0);
        c.write(NEWS_CALLS, 0);
        c.write(HOST, 0xf << 8 | 2 << 3); // 3.3 V; it reads lists of memory by itself
        wait(1_000_000);
        c.set_clock(400_000)?;
        wait(1_000_000); // the card wants 74 beats
        c.command(0, 0, 0)?;
        // A card of the first standard (most up to 2 GB) does not answer this one, and must not be asked for large blocks.
        let newer = c.command(8, 0x1aa, 0).is_ok();
        let since = since_start();
        c.by_block = loop {
            c.command(55, 0, 0)?;
            let answer = c.command(41, 0x00ff_8000 | (newer as u32) << 30, 0)? as u32;
            if answer & 1 << 31 != 0 {
                break answer & 1 << 30 != 0;
            }
            if since_start() - since > 1_500_000_000 {
                return Err("it does not get ready");
            }
            wait(1_000_000);
        };
        c.command(2, 0, 0)?;
        c.name = c.command(3, 0, 0)? as u32 & 0xffff_0000;
        // The controller leaves out the last 8 bits of what the standard shows.
        let about = c.command(9, c.name, 0)? << 8;
        let bits = |from: u32, count: u32| (about >> from) as usize & ((1 << count) - 1);
        let blocks = match bits(126, 2) {
            0 => (bits(62, 12) + 1) << (bits(47, 3) + 2) << bits(80, 4) >> 9,
            1 => (bits(48, 22) + 1) << 10,
            _ => return Err("this sort of card is not known yet"),
        };
        c.pages = (blocks / 8).min(u32::MAX as usize) as u32;
        c.command(7, c.name, 0)?;
        c.command(16, 512, 0)?;
        c.command(55, c.name, 0)?;
        c.command(6, 2, 0)?; // four wires
        c.write(HOST, c.read(HOST) | 2);
        // Twice as fast, if it can. Until the clock is fast, words are still written slowly.
        let fast = c.switch().is_ok_and(|fast| fast);
        if fast {
            c.write(HOST, c.read(HOST) | 4);
        }
        c.set_clock(SPEEDS[!fast as usize])?;
        c.speed = !fast as usize;
        c.write(NEWS, !0);
        c.write(NEWS_CALLS, DONE | BAD);
        c.ready = true;
        Ok(c)
    }

    fn switch(&self) -> Result<bool, &'static str> {
        let to = (self.list + PAGE / 2 + KOFF) as *const u8;
        memory::share(to, 64, true);
        self.show(0, self.list + PAGE / 2, 64, true);
        self.write(SIZE, 1 << 16 | 64);
        self.write(LIST, (self.list + self.shift) as u32);
        self.command(6, 0x80ff_fff1, (1 | 1 << 4) << 1 | 1)?; // it reads memory by itself; from the card
        self.wait_for(500_000_000, |c| c.read(NEWS) & (DONE | BAD) != 0)?;
        if self.read(NEWS) & BAD != 0 {
            self.forget();
            return Err("the card does not answer");
        }
        memory::share(to, 64, true);
        Ok(unsafe { to.add(16).read_volatile() } & 0xf == 1)
    }

    /// An entry of the list.
    fn show(&self, i: usize, at: usize, size: usize, last: bool) {
        let entry = (self.list + KOFF + i * 8) as *mut u64;
        // 64 KB, the most, is written as 0.
        unsafe { entry.write_volatile((0x21 | (last as u64) << 1) | ((size & 0xffff) as u64) << 16 | ((at + self.shift) as u64) << 32) };
        if last {
            memory::share((self.list + KOFF) as *const u8, (i + 1) * 8, false);
        }
    }

    /// Stands where a card was.
    pub const fn nothing() -> Card {
        Card { at: 0, list: 0, shift: 0, base: 0, speed: 0, name: 0, ready: false, by_block: false, pages: 0, asked: None, tries: 0, until: 0, resting: 0 }
    }

    pub fn about(&self) -> &'static str {
        ["50 MHz", "25 MHz", "12 MHz"][self.speed]
    }

    /// Reads or writes pages that follow one another on the card. Where each is in memory says a function. The memory is
    /// the card's until the end of the request.
    pub fn ask(&mut self, write: bool, from: u32, count: usize, page: impl Fn(usize) -> usize) {
        assert!(self.asked.is_none() && (1..=MOST).contains(&count) && from as usize + count <= self.pages as usize);
        let (mut entries, mut i) = (0, 0);
        while i < count {
            let mut n = 1;
            while i + n < count && n < 16 && page(i + n) == page(i) + n * PAGE {
                n += 1;
            }
            memory::share((page(i) + KOFF) as *const u8, n * PAGE, !write);
            i += n;
            self.show(entries, page(i - n), n * PAGE, i == count);
            entries += 1;
        }
        (self.asked, self.tries) = (Some((write, from, count)), 0);
        self.go();
    }

    fn go(&mut self) {
        let Some((write, from, count)) = self.asked else { return };
        (self.until, self.resting) = (since_start() + PATIENCE, 0);
        self.write(NEWS, !0);
        self.write(SIZE, (count as u32 * 8) << 16 | 512);
        self.write(LIST, (self.list + self.shift) as u32);
        self.write(ARGUMENT, if self.by_block { from * 8 } else { from * PAGE as u32 });
        // Many blocks, whose number it counts, and says at the end that it was all; by itself from and to memory.
        let how = 1 | 1 << 1 | 1 << 2 | (!write as u32) << 4 | 1 << 5;
        self.write(COMMAND, (if write { 25 } else { 18 }) << 24 | (2 | 3 << 3 | 1 << 5) << 16 | how);
    }

    /// When the kernel has to look at it again without a call from it.
    pub fn until(&self) -> u64 {
        #[cfg(feature = "emulated")]
        if let Some((_, _, count)) = self.asked && self.resting == 0 {
            return self.until - PATIENCE + crate::emulated::card_takes(count);
        }
        if self.asked.is_none() { u64::MAX } else if self.resting > 0 { self.resting } else { self.until }
    }

    /// Looks how far it is. After the end nothing is asked any more.
    pub fn look(&mut self) -> End {
        #[allow(unused_mut)]
        let mut news = self.read(NEWS);
        // What it says when nothing is asked, or while it rests after a mistake, means nothing: but it would call again and
        // again until it is taken note of (an error of the stop command that it sends by itself can come late).
        if (self.asked.is_none() || self.resting > 0) && news != 0 {
            self.write(NEWS, news);
        }
        let Some((write, from, _)) = self.asked else { return End::NotYet };
        #[cfg(feature = "try")]
        if self.resting == 0 && news & (DONE | BAD) == DONE && crate::trying::card_fails() {
            news |= 1 << 21;
        }
        let now = since_start();
        #[cfg(feature = "emulated")]
        if let Some((_, _, count)) = self.asked && self.resting == 0 {
            // The emulator's card is done at once. One that takes time says nothing until then.
            let ready = self.until - PATIENCE + crate::emulated::card_takes(count);
            self.write(NEWS_CALLS, if now < ready { 0 } else { DONE | BAD });
            if now < ready {
                return End::NotYet;
            }
        }
        if self.resting > 0 {
            // It may still be busy with the part that it got.
            if self.read(STATE) & 1 << 20 == 0 && now < self.until {
                self.resting = now + 1_000_000;
                return End::NotYet;
            }
            self.go();
            return End::NotYet;
        }
        if news & (DONE | BAD) == DONE {
            self.write(NEWS, news);
            self.asked = None;
            return End::Done;
        }
        if news & BAD == 0 && now < self.until {
            self.write(NEWS, news & !(DONE | BAD));
            return End::NotYet;
        }
        // Once more, and slower from the second time on.
        self.tries += 1;
        say!("the memory card: {} at page {from} failed ({news:#x}), time {}", if write { "writing" } else { "reading" }, self.tries);
        self.forget();
        if self.tries == TRIES {
            self.asked = None;
            return End::Failed;
        }
        let _ = self.command(12, 0, 0);
        self.forget();
        if self.tries > 1 && self.speed + 1 < SPEEDS.len() {
            self.speed += 1;
            let _ = self.set_clock(SPEEDS[self.speed]);
        }
        (self.resting, self.until) = (now + 1_000_000, now + 1_000_000_000);
        End::NotYet
    }
}

fn wait(ns: u64) {
    let since = since_start();
    while since_start() - since < ns {}
}
