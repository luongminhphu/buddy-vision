//! Plays the PCI Express slot of a Raspberry Pi 5 and of a Compute Module 4 for its driver, on any computer. It is as
//! strict as the machine is known to be, or stricter: whoever asks what is held in reset, or a card before its time,
//! would make the real one stand still, and fails here.
#[path = "../kernel/src/slot.rs"]
#[allow(dead_code)]
pub mod slot;
#[path = "../kernel/src/tree.rs"]
#[allow(dead_code)]
pub mod tree;
use slot::{Driver, RING, Registers, SETTINGS};
use std::cell::RefCell;
use std::collections::BTreeMap;
use std::rc::Rc;
use std::sync::atomic::{AtomicU8, Ordering::Relaxed};
use tree::{Bridge, Five};

pub const CHIP: u32 = slot::HAILO_8.who;
pub const MS: u64 = 1_000_000;
const NVME: u32 = 0x5008_1e4b;
pub const AT: usize = 0x10_0011_0000;
const RESETS: usize = 0x10_0150_4330;
const SETTLE: usize = 0x10_0011_9500;
pub const ROOM: std::ops::Range<usize> = 0x80_0000..0x100_0000;

/// A card, or one end of a switch. Its settings are those that a driver may change.
#[derive(Default)]
pub struct Part {
    pub who: u32,
    port: u32, // 5 the upper end of a switch, 6 a lower one, 0 a card
    wakes: u64, // so long after the reset it can say what it is
    pub windows: [u32; 6], // size, and what kind
    pub list: bool, // it has a list of whom it calls, in its first window
    pub set: BTreeMap<usize, u32>,
    behind: Vec<(u32, Part)>, // by its place
}

impl Part {
    pub fn card(who: u32, wakes: u64) -> Part {
        Part { who, wakes, windows: if who == CHIP { [0x4000 | 12, 0, 0x1000 | 12, 0, 0x4000 | 12, 0] } else { [0x4000 | 4, 0, 0, 0, 0, 0] }, ..Default::default() }
    }

    /// The chip with the network, see rp1.rs.
    pub fn south(who: u32) -> Part {
        Part { who, list: true, windows: [0x4000, 0x40_0000, 0x1_0000, 0, 0, 0], ..Default::default() }
    }

    /// With two places, as the boards for a chip and a disk have it.
    fn switch(cards: Vec<(u32, Part)>) -> Part {
        let end = |(place, card)| (place, Part { who: 0x2806_1b21, port: 6, wakes: 20 * MS, behind: vec![(0, card)], ..Default::default() });
        Part { who: 0x2806_1b21, port: 5, wakes: 20 * MS, behind: cards.into_iter().map(end).collect(), ..Default::default() }
    }

    fn forget(&mut self) {
        self.set.clear();
        self.behind.iter_mut().for_each(|b| b.1.forget());
    }

    pub fn get(&self, at: usize) -> u32 {
        let set = self.set.get(&at).copied().unwrap_or(0);
        let bridge = self.port != 0;
        match at {
            0 => self.who,
            0xc => (bridge as u32) << 16,
            0x34 => 0x40,
            0x40 => 0x5005, // may call; the next one is at 0x50
            0x50 => self.port << 20 | 0x10 | (self.list as u32) * 0xb000,
            0xb0 if self.list => set & 3 << 30 | 60 << 16 | 0x11,
            0xb4 if self.list => 0x2000,
            0x10..0x28 if !bridge => match self.windows[(at - 0x10) / 4] {
                0 if at > 0x10 && self.windows[(at - 0x14) / 4] & 4 != 0 => set, // the upper half
                0 => 0,
                w => set & !(w & !15).wrapping_sub(1) & !15 | w & 15,
            },
            _ => set,
        }
    }

    /// Whom a question for this bus and place reaches. More than one must never feel addressed.
    fn find(&mut self, bus: u32, place: u32, here: u32) -> Option<&mut Part> {
        if bus == here {
            // A question from the line ends here; those behind a switch's upper end are found by its caller.
            return (place == 0).then_some(self);
        }
        self.under(bus, place)
    }

    fn under(&mut self, bus: u32, place: u32) -> Option<&mut Part> {
        let n = self.get(0x18);
        let (next, last) = (n >> 8 & 0xff, n >> 16 & 0xff);
        if self.port == 0 || next == 0 || bus < next || bus > last {
            return None;
        }
        if bus == next {
            return self.behind.iter_mut().find(|b| b.0 == place).map(|b| &mut b.1);
        }
        let mut found: Vec<&mut Part> = self.behind.iter_mut().filter_map(|b| b.1.under(bus, place)).collect();
        assert!(found.len() < 2, "two parts answer for bus {bus}");
        found.pop()
    }

    /// Who hears an address, and which of its windows. A bridge must let it through first.
    fn hears(&self, at: u32) -> Vec<(u32, usize, u32)> {
        if self.get(4) & 2 == 0 {
            return vec![];
        }
        if self.port != 0 {
            let w = self.get(0x20);
            assert!(w >> 20 == w >> 4 & 0xfff, "a window for more than the card");
            assert!(self.get(0x24) & 0xfff0 > self.get(0x24) >> 16 && self.get(0x1c) & 0xf0 > self.get(0x1c) >> 8 & 0xf0, "windows that nobody wants");
            let inside = at >= w << 16 & 0xfff0_0000 && at <= w & 0xfff0_0000 | 0xf_ffff;
            return if inside { self.behind.iter().flat_map(|b| b.1.hears(at)).collect() } else { vec![] };
        }
        (0..6).filter(|i| self.windows[*i] != 0).filter_map(|i| {
            let (from, size) = (self.get(0x10 + i * 4) & !15, self.windows[i] & !15);
            (at >= from && at - from < size).then(|| (self.who, i, at - from))
        }).collect()
    }

    /// Whether the AI chip may write to memory: every bridge on the way must pass that on.
    fn speaks(&self) -> bool {
        self.who == CHIP && self.windows[0] != 0 || self.get(4) & 4 != 0 && self.behind.iter().any(|b| b.1.speaks())
    }

    /// No part that is not on the way to the chip may hear or say anything.
    fn others_sleep(&self) -> bool {
        let on_way = self.who == CHIP || self.speaks_somewhere();
        (on_way || self.get(4) == 0) && self.behind.iter().all(|b| b.1.others_sleep())
    }

    fn speaks_somewhere(&self) -> bool {
        self.who == CHIP || self.behind.iter().any(|b| b.1.speaks_somewhere())
    }
}

pub struct Board {
    pub now: u64,
    five: bool,
    bridge_on: bool,
    changed: u64, // when the bridge was last switched
    settled: Option<u64>,
    measured: usize, // how often somebody wrote to what measures the lines
    card_on: Option<u64>, // since when it is out of reset
    held: u64,
    pll: Vec<u32>,
    pll_free: u64,
    set: BTreeMap<usize, u32>,
    line_after: u64,
    pub out: bool, // somebody pulled the card
    pub slot: Option<Part>,
    pub resets: usize,
}

#[derive(Clone)]
pub struct Played(pub Rc<RefCell<Board>>, pub Rc<AtomicU8>);

impl Board {
    pub fn has_line(&self) -> bool {
        self.slot.is_some() && !self.out && self.bridge_on && self.card_on.is_some_and(|t| self.now >= t + self.line_after)
    }

    fn awake(&self) {
        assert!(self.bridge_on && self.now >= self.changed + 100_000, "asked while it is off");
        assert!(!self.five || self.settled.is_some_and(|t| self.now >= t), "used before its lines were measured");
    }

    fn card(&mut self) -> Option<(&mut Part, bool)> {
        assert!(self.has_line(), "a card is asked without a line");
        let since = self.now - self.card_on.unwrap();
        assert!(since >= 100 * MS, "a card is asked before its time");
        let (whose, own) = (self.set.get(&0x9000).copied().unwrap_or(0), self.set.get(&0x18).copied().unwrap_or(0));
        let (bus, place) = (whose >> 20, whose >> 15 & 31);
        assert!(whose & 0x7fff == 0 && own & 0xff00 == 0x100 && own >> 16 & 0xff >= bus && bus > 0, "a question to nobody");
        let patient = self.set.get(&0xc8).copied().unwrap_or(0) & 0x10 != 0;
        let part = self.slot.as_mut().unwrap().find(bus, place, 1)?;
        let up = since >= part.wakes;
        assert!(up || patient, "the processor stands still until the card is ready");
        Some((part, up))
    }

    fn switch_card(&mut self, on: bool) {
        if on && self.card_on.is_none() {
            assert!(self.now >= self.held + 100_000, "held in reset too shortly");
            assert!(self.set.get(&0x43c).is_some_and(|k| k & 0xff_ffff == 0x06_0400), "the slot is not ready for a card");
            assert!(!self.five || self.pll.len() == 8, "no clock");
            self.card_on = Some(self.now);
        } else if !on && self.card_on.is_some() || !on && self.held == 0 {
            (self.card_on, self.held) = (None, self.now);
            self.resets += 1;
            if let Some(p) = &mut self.slot {
                p.forget();
            }
        }
    }

    fn switch_bridge(&mut self, on: bool) {
        if on != self.bridge_on {
            assert!(self.card_on.is_none(), "the card runs while its bridge is switched");
            (self.bridge_on, self.changed) = (on, self.now);
            self.set.clear();
            self.pll.clear();
        }
    }

    /// Where a card finds what it asks for at this address: in memory, or it rings.
    pub fn reaches(&self, at: usize) -> Option<usize> {
        let get = |at| self.set.get(&at).copied().unwrap_or(0) as usize;
        let count = if self.five { 10 } else { 3 };
        let hits: Vec<usize> = (0..count).filter_map(|i| {
            let (w, to) = if i < 3 { (0x402c + i * 8, 0x40ac + i * 8) } else { (0x40d4 + (i - 3) * 8, 0x410c + (i - 3) * 8) };
            let size = match get(w) & 31 { 0 => return None, n => 1usize << (n + 15) };
            let from = get(w) & !31 | get(w + 4) << 32;
            assert!(from % size == 0, "a window that is not at a multiple of its size");
            let on = !self.five || get(to) & 1 != 0;
            let to = if self.five { get(to) & !0xfff | get(to + 4) << 32 } else { 0 };
            assert!(self.five || i == 1, "only the second window of a CM4 shows memory");
            (on && at >= from && at - from < size).then(|| to + at - from)
        }).collect();
        assert!(hits.len() < 2);
        hits.first().copied()
    }

    /// Who hears the processor at this address.
    pub fn shown(&self, at: usize) -> Vec<(u32, usize, u32)> {
        let get = |at| self.set.get(&at).copied().unwrap_or(0) as usize;
        let (mb, high) = (get(0x4070), (get(0x4080) & 0xff, get(0x4084) & 0xff));
        let (first, last) = (high.0 << 12 | mb >> 4 & 0xfff, high.1 << 12 | mb >> 20);
        if at >> 20 < first || at >> 20 > last {
            return vec![];
        }
        let there = (get(0x400c) | get(0x4010) << 32) + at - (first << 20);
        assert!(get(4) & 6 == 6, "the bridge lets nothing through");
        let own = get(0x20) as u32;
        assert!(there as u32 >= own << 16 & 0xfff0_0000 && there as u32 <= own | 0xf_ffff);
        self.slot.as_ref().unwrap().hears(there as u32)
    }
}

impl Registers for Played {
    fn settled(&self) -> &AtomicU8 {
        &self.1
    }

    fn read(&self, at: usize) -> u32 {
        let mut b = self.0.borrow_mut();
        if (SETTLE..SETTLE + 12).contains(&at) {
            return if at == SETTLE + 8 { b.settled.is_some_and(|t| b.now >= t) as u32 } else { b.settled.is_some() as u32 };
        }
        let at = at - AT;
        if at == 0x9210 && !b.five {
            return b.card_on.is_none() as u32 | (!b.bridge_on as u32) << 1;
        }
        b.awake();
        match at {
            0x1104 => ((b.now < b.pll_free) as u32) << 31,
            0x4064 => (b.card_on.is_some() as u32) << 2,
            0x4068 => 0x80 | if b.has_line() { 0x30 } else { 0 },
            SETTINGS..0x9000 => match b.card() {
                None => !0,
                Some((_, false)) => 0xffff_0001,
                Some((p, _)) => p.get(at - SETTINGS),
            },
            _ => b.set.get(&at).copied().unwrap_or(0),
        }
    }

    fn write(&self, at: usize, x: u32) {
        let mut b = self.0.borrow_mut();
        let now = b.now;
        match at {
            SETTLE => {
                b.measured += 1;
                b.settled = b.settled.or(Some(now + 300_000));
                return;
            }
            RESETS if x == 1 << 11 => return b.switch_bridge(false),
            _ if at == RESETS + 4 && x == 1 << 11 => return b.switch_bridge(true),
            _ => {}
        }
        let at = at - AT;
        if at == 0x9210 && !b.five {
            b.switch_card(x & 1 == 0);
            return b.switch_bridge(x & 2 == 0);
        }
        b.awake();
        match at {
            0x1104 => {
                assert!(now >= b.pll_free && x >> 31 != 0);
                (b.pll_free, _) = (now + 50_000, b.pll.push(x));
            }
            0x4064 => b.switch_card(x & 4 != 0),
            SETTINGS..0x9000 => {
                if let Some((p, up)) = b.card() {
                    assert!(up, "a card that sleeps is told something");
                    let at = at - SETTINGS;
                    assert!(at >= 4 && at % 4 == 0);
                    p.set.insert(at, x);
                }
            }
            _ => _ = b.set.insert(at, x),
        }
    }
}

pub fn board(five: bool, slot: Option<Part>) -> (Played, Driver<Played>) {
    board_left(five, slot, !five)
}

/// `on`: its software has been there before, and left the card running.
fn board_left(five: bool, slot: Option<Part>, on: bool) -> (Played, Driver<Played>) {
    let b = Board { now: 5 * MS, five, bridge_on: on, changed: 0, settled: (five && on).then_some(0), measured: 0, card_on: on.then_some(0), held: 0, pll: vec![], pll_free: 0, set: BTreeMap::new(), line_after: 30 * MS, out: false, slot, resets: 0 };
    let played = Played(Rc::new(RefCell::new(b)), Rc::default());
    let b = if five {
        Bridge { at: AT, line: 256, window: 0x1b_8000_0000..0x1c_0000_0000, there: 0x8000_0000, reach: 0..64 << 30, speed: 2, lanes: 1, five: Some(Five { reset: (RESETS, 1 << 11), settle: SETTLE }) }
    } else {
        Bridge { at: AT, line: 180, window: 0x6_0000_0000..0x6_4000_0000, there: 0xc000_0000, reach: 0..3 << 30, speed: 0, lanes: 0, five: None }
    };
    (played.clone(), Driver::new(played, b, slot::HAILO_8, ROOM))
}

/// Lets time go on until the driver is done. Says how long that took, in ms.
fn wait(b: &Played, d: &mut Driver<Played>) -> u64 {
    let since = b.0.borrow().now;
    for _ in 0..10_000 {
        let now = b.0.borrow().now;
        if d.tick(now) {
            assert!(!d.tick(now + 1) && d.until() == u64::MAX, "it does not rest");
            return (now - since) / MS;
        }
        assert!(d.until() < now + 101 * MS);
        b.0.borrow_mut().now = now.max(d.until());
    }
    panic!("it never comes to an end");
}

/// The chip is there, and all that a program and the chip may do works; all that they may not does not.
fn works(b: &Played, d: &Driver<Played>, five: bool) {
    assert!(d.is_ready() && d.is_there() && d.nobody().is_none());
    assert_eq!(b.read(AT + SETTINGS), CHIP);
    let (sizes, b) = ([0x4000, 0, 0x1000, 0, 0x4000, 0], b.0.borrow());
    let from = if five { 0x1b_8000_0000 } else { 0x6_0000_0000 };
    b.slot.as_ref().unwrap().hears(0); // looks at all windows on the way
    for (i, w) in d.windows.iter().enumerate() {
        assert_eq!(w.len(), sizes[i]);
        assert!(w.is_empty() || w.start % 4096 == 0 && w.start >= from && w.end <= from + (1 << 20));
    }
    assert!(b.slot.as_ref().unwrap().speaks() && b.slot.as_ref().unwrap().others_sleep());
    let shift = if five { 0x10_0000_0000 } else { 0x4_0000_0000 }; // clear of every other address of the card's
    assert_eq!((b.reaches(ROOM.start + shift), b.reaches(ROOM.end - 1 + shift)), (Some(ROOM.start), Some(ROOM.end - 1)));
    assert_eq!(b.reaches(ROOM.end + shift), None);
    assert_eq!(b.reaches(ROOM.start - 1 + shift).is_none(), five);
    let get = |at| b.set.get(&at).copied().unwrap_or(0);
    assert_eq!((get(0x4044), get(0x4048), get(0x404c)), (RING.0 as u32 | 1, 0, 0xffe0_0000 | RING.1 as u32));
    assert_eq!((get(0x4510) & 1, get(0x4514) & 1), (0, 1));
    assert_eq!((b.reaches(RING.0), get(0x4008) & 0x3480), (None, 0x3480));
}

/// The registers of the card are heard by the card, once it answers. That is the kernel's to switch on.
fn answers(b: &Played, d: &Driver<Played>) {
    b.write(AT + SETTINGS + 4, 6);
    let b = b.0.borrow();
    for (i, w) in d.windows.iter().enumerate().filter(|w| !w.1.is_empty()) {
        assert_eq!(b.shown(w.start), [(CHIP, i, 0)]);
        assert_eq!(b.shown(w.end - 1), [(CHIP, i, w.len() as u32 - 1)]);
    }
}

#[allow(dead_code)]
fn main() {
    let chip = || Part::card(CHIP, 0);
    for five in [true, false] {
        // Alone, behind a switch with a disk, behind two switches, and both ways round.
        let behind = |a, b| Part::switch(vec![(1, a), (2, b)]);
        let boards = [chip(), behind(Part::card(NVME, 0), chip()), behind(chip(), Part::card(NVME, 0)), behind(Part::card(NVME, 0), behind(Part::card(NVME, 0), chip()))];
        for slot in boards {
            let (b, mut d) = board(five, Some(slot));
            let took = wait(&b, &mut d);
            assert!(took < 105, "{took} ms");
            for again in 0..3 {
                works(&b, &d, five);
                answers(&b, &d);
                assert!(b.0.borrow().resets >= again);
                let resets = b.0.borrow().resets;
                let now = b.0.borrow().now;
                d.restart(now);
                assert!(!d.is_ready() && !d.is_there());
                wait(&b, &mut d);
                assert_eq!(b.0.borrow().resets, resets + 1, "the chip forgets what it was at");
            }
        }
        for on in [false, true] {
            let (b, mut d) = board_left(five, Some(chip()), on);
            wait(&b, &mut d);
            works(&b, &d, five);
            assert!(d.is_open());
            b.0.borrow_mut().slot.as_mut().unwrap().forget();
            assert!(d.is_there() && !d.is_open());
        }
        // One that takes its time.
        for slot in [Part::card(CHIP, 700 * MS), behind(Part::card(NVME, 900 * MS), Part::card(CHIP, 600 * MS))] {
            let (b, mut d) = board(five, Some(slot));
            wait(&b, &mut d);
            works(&b, &d, five);
        }
        // Nothing, nothing of ours, only a switch, one that never wakes, and a line that comes late or not at all.
        for (slot, line, why, most) in [
            (None, 0, "no card is in the slot", 310),
            (Some(Part::card(NVME, 0)), 0, "no AI chip is in the slot", 110),
            (Some(Part::switch(vec![(1, Part::card(NVME, 0))])), 0, "no AI chip is in the slot", 110),
            (Some(Part::card(CHIP, 5000 * MS)), 0, "no AI chip is in the slot", 1120),
            (Some(chip()), 400 * MS, "no card is in the slot", 310),
        ] {
            let (b, mut d) = board(five, slot);
            b.0.borrow_mut().line_after = line;
            let took = wait(&b, &mut d);
            assert_eq!((d.nobody(), d.is_there()), (Some(why), false));
            assert!(took <= most && b.0.borrow().card_on.is_none(), "{took} ms");
            if line > 0 {
                b.0.borrow_mut().line_after = 0;
                let now = b.0.borrow().now;
                d.restart(now);
                wait(&b, &mut d);
                works(&b, &d, five);
                // Somebody pulls it out, and puts it back.
                b.0.borrow_mut().out = true;
                assert!(d.is_ready() && !d.is_there());
                let now = b.0.borrow().now;
                d.restart(now);
                wait(&b, &mut d);
                assert_eq!(d.nobody(), Some("no card is in the slot"));
                b.0.borrow_mut().out = false;
                let now = b.0.borrow().now;
                d.restart(now);
                wait(&b, &mut d);
                works(&b, &d, five);
            }
        }
        // It goes away at any moment of the start: the driver comes to an end and asks nobody who is not there.
        for at in 0..400 {
            let (b, mut d) = board(five, Some(behind(Part::card(NVME, 0), Part::card(CHIP, 150 * MS))));
            let until = b.0.borrow().now + at * MS / 2;
            while d.until() != u64::MAX && d.until() < until {
                let now = b.0.borrow().now.max(d.until());
                b.0.borrow_mut().now = now;
                d.tick(now);
            }
            b.0.borrow_mut().out = true;
            if d.until() != u64::MAX {
                wait(&b, &mut d);
                assert!(d.nobody().is_some());
            }
        }
    }
    // Another controller measures the lines right now: this one waits for it, and then does not do it again.
    let (b, mut d) = board(true, Some(chip()));
    b.1.store(1, Relaxed);
    for _ in 0..100 {
        let now = b.0.borrow().now.max(d.until());
        b.0.borrow_mut().now = now;
        assert!(!d.tick(now) && b.0.borrow().settled.is_none());
    }
    (b.0.borrow_mut().settled, _) = (Some(0), b.1.store(2, Relaxed));
    wait(&b, &mut d);
    works(&b, &d, true);
    assert_eq!((b.0.borrow().settled, b.0.borrow().measured), (Some(0), 0));
    println!("slot: fine");
}
