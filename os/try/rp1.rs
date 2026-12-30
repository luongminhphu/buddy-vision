//! Plays the chip RP1 of a Raspberry Pi 5 with its network card, and the chip at the cable, for their driver, on any
//! computer. The slot that leads there is the one of slot.rs. It is as strict as the machine is known to be, or stricter:
//! whoever takes the clock away that a part lives on, or asks a part that is switched off, fails here. Of memory the card
//! has a copy of its own, so a forgotten word about the caches shows as wrong bytes.
#[path = "../kernel/src/gem.rs"]
mod gem;
#[path = "../kernel/src/phy.rs"]
mod phy;
#[path = "../kernel/src/rp1.rs"]
mod rp1;
#[path = "slot.rs"]
#[allow(dead_code)]
mod way;
use gem::{Gem, RINGS, SIZE, World};
use rp1::{Chip, RP1};
use slot::{Driver, RING, Registers};
use std::cell::RefCell;
use std::collections::BTreeMap;
use std::ops::Range;
use std::rc::Rc;
use std::sync::atomic::AtomicU8;
use way::{AT, MS, Part, Played, slot, tree};

const HEAT: usize = 0x10_7d54_2200;
const US: u64 = 1000;
const ROOM: Range<usize> = 0x4_0010_0000..0x4_0020_0000;
const ME: [u8; 6] = [0x2c, 0xcf, 0x67, 1, 2, 3];
const CARD: usize = 0x10_0000;
const IN_FRONT: usize = 2;

/// Two bits that a real one might have either way.
#[derive(Clone, Copy)]
struct Kind {
    reading_is_seen: bool,
    queues: u32,
    left: bool, // the chip runs, on a clock of another speed, when the driver finds it
    calls: bool, // and its card still calls for a frame that came before: a reset of the way is not one of the card
    ahead: bool, // it looks at the next descriptor when it begins a frame, and hears no word to go on while one goes
}

struct South {
    now: u64,
    set: BTreeMap<usize, u32>, // of the first window
    list: BTreeMap<usize, u32>, // whom it calls
    locks: Option<u64>, // when the PLL runs
    never_locks: bool,
    // The chip at the cable.
    held: bool, // in reset
    held_since: u64,
    awake: u64,
    maker: u16,
    phy: BTreeMap<u32, u16>,
    behind: BTreeMap<u16, u16>, // its registers behind 0x1c
    more: u16, // and the one behind 0x18
    asked: (u64, u16), // when the answer is there
    other: Option<(u16, u16)>, // what the other side can do: 10, and 5
    since: u64, // when the two agree
    was_out: bool,
    // The card.
    kind: Kind,
    news: u32,
    calls_for: u32,
    in_at: usize,
    out_at: usize,
    sends: bool,
    stops: Option<u64>, // it has seen that there is nothing more, but not said so
    dry: bool, // it has seen so ahead, and said so
    free: u64, // when the wire is free for the next one
    waits: bool, // for the word that its call was heard
    heat: u32, // what the sensor of the processor says
    calling: bool, // the bridge has heard a call that nobody took,
    hushed: bool, // and keeps it to itself
    // What it does wrong.
    deaf: bool,
    // What it reaches.
    rings: *mut [u32; 4],
    memory: Vec<u8>,
    // What went over the cable.
    went: Vec<Vec<u8>>,
    lost: usize,
    asks: usize, // questions over PCI Express
    tells: usize, // and words that need no answer
    calls: usize,
    begins: usize,
}

#[derive(Clone)]
struct Both(Played, Rc<RefCell<South>>);

impl South {
    fn get(&self, at: usize) -> u32 {
        self.set.get(&at).copied().unwrap_or(0)
    }

    fn card(&self, at: usize) -> u32 {
        self.get(CARD + at)
    }

    /// Whether the chip's own clock runs: from the crystal, or from a PLL that does.
    fn lives(&self) {
        if self.get(0x18014) & 3 == 2 {
            assert!(self.locks.is_some_and(|t| self.now >= t), "the chip took its own clock away");
        }
    }

    fn write(&mut self, at: usize, x: u32) {
        self.lives();
        match at {
            0x20000..0x20014 => {
                assert!(self.get(0x18014) & 3 == 0, "the clock changes while the chip lives on it");
                self.set.insert(at, x);
                self.locks = (at == 0x20004 && x == 4 && !self.never_locks).then_some(self.now + 300 * US);
            }
            0xe4000 | 0xe4004 | 0xd4024 | 0xf4014 => {
                self.set.insert(at, x);
                let out = self.get(0xe4004) & 16 != 0 && self.get(0xd4024) & 0xf01f == 5 && self.get(0xf4014) & 0x80 == 0;
                let held = !out || self.get(0xe4000) & 16 == 0; // left alone it is held
                if self.held && !held {
                    assert!(self.now >= self.held_since + 5 * MS, "the chip at the cable was held too shortly");
                    self.awake = self.now + 8 * MS;
                    self.phy = [(0, 0x1140), (1, 0x7949), (4, 0x01e1), (9, 0x0200)].into();
                    (self.behind, self.more) = ([(3, 0x100)].into(), 0x7000);
                    self.since = self.awake + 2500 * MS;
                } else if held && !self.held {
                    self.held_since = self.now;
                }
                self.held = held;
            }
            0x108000..0x10a000 => {
                assert_eq!((at, x >> 4), (0x108820, 0), "another call than the card's");
                let old = self.get(0x108020);
                self.set.insert(0x108020, old | x & 9);
                self.waits &= x & 4 == 0;
                self.call();
            }
            CARD..0x104000 => self.tell(at - CARD, x),
            0x9c000.. if [0x9c000, 0x9c044, 0x9c048, 0x9c050, 0xd805c, 0xf8030].contains(&at) => _ = self.set.insert(at, x),
            0x18014.. if at < 0x20018 => _ = self.set.insert(at, x),
            _ => panic!("{at:x} is nobody's"),
        }
        self.lives();
    }

    /// How much of the time the fan is on, of 100. Its pin lets it run when nobody drives it.
    fn fan(&self) -> u32 {
        if self.get(0xd805c) & 0xf01f != 0 || self.get(0xf8030) & 0x80 != 0 {
            return 100;
        }
        assert_eq!((self.get(0x18084) & 0xbe0, self.get(0x18088), self.get(0x1808c)), (0x840, 1, 0), "the clock of the fan");
        assert_eq!((self.get(0x9c044), self.get(0x9c000)), (0x109, 0x8000_0008));
        assert_eq!((self.get(0x9c048), self.get(0xf8030) & 0xc), (2078, 4));
        self.get(0x9c050) * 100 / 2078
    }

    fn tell(&mut self, at: usize, x: u32) {
        let q = |from: usize| at >= from && at < from + 28;
        match at {
            0x00 => {
                assert_eq!(x & !(0x1c | 0x200), 0);
                if self.card(0) & 0xc == 0 && x & 0xc != 0 {
                    self.begin();
                }
                self.set.insert(CARD, x & !0x200);
                if x & 8 == 0 {
                    (self.sends, self.stops, self.dry, self.out_at) = (false, None, false, self.card(0x1c) as usize);
                } else if x & 0x200 != 0 && self.stops.is_none() && !(self.kind.ahead && self.free > self.now) {
                    // While it stops it hears nothing.
                    self.free = self.free.max(self.now);
                    self.sends = true;
                }
                return;
            }
            0x24 if !self.kind.reading_is_seen => self.news &= !x,
            0x24 => {}
            0x28 => self.calls_for |= x,
            0x2c => self.calls_for &= !x,
            0x34 => self.ask(x),
            0x18 | 0x1c | 0x4c8 | 0x4d4 => {
                assert_eq!(self.card(0) & 0xc, 0, "its rings change while it runs");
                (self.in_at, self.out_at) = (if at == 0x18 { x as usize } else { self.in_at }, if at == 0x1c { x as usize } else { self.out_at });
            }
            _ => assert!([4, 0xc, 0x10, 0x14, 0x20, 0x54, 0x80, 0x84, 0x88, 0x8c].contains(&at) || q(0x440) || q(0x480) || q(0x620), "{at:x} is not for us"),
        }
        self.set.insert(CARD + at, x);
        self.call();
    }

    /// It is switched on: everything has to be right by now.
    fn begin(&mut self) {
        self.begins += 1;
        for clock in [0x18064, 0x18134] {
            assert_eq!((self.get(clock) & 0xbe0, self.get(clock + 4)), (0x800, 1), "the clock of the card");
        }
        assert_eq!((self.get(0x18014) & 3, self.get(0x18018), self.get(0x20014) & 0x1_1f00), (2, 1, 0x800));
        assert_eq!((self.get(0x20008), self.get(0x2000c), self.get(0x20004), self.get(0x20010) >> 12 & 0x77), (20, 0, 4, 0x51));
        assert_eq!(self.get(0x20000) & 0x3f, 1, "the crystal is divided before the PLL: everything runs at half its speed");
        let how = self.card(4);
        let (speed, whole) = self.agreed().expect("no cable");
        assert_eq!((how >> 10 & 1, how & 1, how >> 1 & 1), ((speed == 2) as u32, (speed == 1) as u32, whole as u32));
        assert_eq!(how & !0x403, 1 << 6 | 1 << 8 | 2 << 14 | 1 << 17 | 5 << 18 | 2 << 21);
        assert_eq!(self.card(0x10), 1 << 24 | 16 | 7 << 8 | 32 << 16 | 1 << 30);
        assert_eq!((self.card(0x88).to_le_bytes(), self.card(0x8c)), (ME[..4].try_into().unwrap(), 0x302));
        assert_eq!((self.card(0x80), self.card(0x84), self.card(0xc), self.card(0x54)), (!0, !0, 1, 0x1_0808));
        assert_eq!((self.behind[&3] >> 9 & 1, self.more >> 8 & 1), (1, 1), "both clocks at the cable are moved");
        for q in 1..8 {
            let at = CARD + (q - 1) * 4;
            assert_eq!(self.set.contains_key(&(at + 0x440)), self.kind.queues >> q & 1 != 0);
            if self.kind.queues >> q & 1 != 0 {
                let d = self.descriptor(self.get(at + 0x440) as usize);
                assert_eq!((d[1] >> 31, d[0] & 1, self.get(at + 0x440), self.get(at + 0x620)), (1, 1, self.get(at + 0x480), !0));
            }
        }
        self.free = self.now;
    }

    fn agreed(&self) -> Option<(u32, bool)> {
        let (gigabit, slow) = self.other.filter(|_| !self.held && self.now >= self.since)?;
        let (g, s) = (gigabit >> 2 & self.phy[&9], slow & self.phy[&4]);
        Some(match () {
            _ if g & 0x200 != 0 => (2, true),
            _ if s & 0x100 != 0 => (1, true),
            _ if s & 0x80 != 0 => (1, false),
            _ if s & 0x40 != 0 => (0, true),
            _ => (0, false),
        })
    }

    /// A question to the chip at the cable, or a word.
    fn ask(&mut self, x: u32) {
        assert!(self.now >= self.asked.0, "asked before it has answered");
        assert_eq!(self.card(4) >> 18 & 7, 5, "too fast for the chip at the cable");
        assert_eq!((x >> 30, x >> 16 & 3, self.card(0) >> 4 & 1), (1, 2, 1));
        let (sets, who, what, value) = (x >> 28 & 3 == 1, x >> 23 & 31, x >> 18 & 31, x as u16);
        self.asked = (self.now + 32 * US, !0);
        if who != 1 || self.held || self.now < self.awake {
            return;
        }
        let up = self.agreed().is_some();
        if sets {
            match what {
                0x18 if value & 0x8007 == 0x8007 => self.more = value & 0x7ff8,
                0x18 => assert_eq!(value, 0x7007),
                0x1c if value >> 15 != 0 => _ = self.behind.insert(value >> 10 & 31, value & 0x3ff),
                0 if value & 0x200 != 0 => self.since = self.now + 2000 * MS,
                _ => {}
            }
            self.phy.insert(what, value);
            self.asked.1 = value;
            return;
        }
        self.asked.1 = match what {
            1 => 0x7949 | if up && !std::mem::take(&mut self.was_out) { 4 } else { 0 },
            2 => self.maker,
            0x18 => self.more | 7,
            0x1c => self.phy[&0x1c] & 0x7c00 | self.behind[&(self.phy[&0x1c] >> 10 & 31)],
            10 => self.other.map_or(0, |o| o.0),
            5 => self.other.map_or(0, |o| o.1),
            _ => self.phy.get(&what).copied().unwrap_or(0),
        };
    }

    fn read(&mut self, at: usize) -> u32 {
        self.lives();
        match at {
            0x20000 => (self.locks.is_some_and(|t| self.now >= t) as u32) << 31 | self.get(at) & 0x3f,
            0x18020 => 1 << (self.get(0x18014) & 3),
            0x100008 => ((self.now >= self.asked.0) as u32) << 2,
            0x100034 => self.asked.1 as u32,
            0x100024 => {
                let news = self.news;
                if self.kind.reading_is_seen {
                    self.news = 0;
                }
                news
            }
            0x10001c => self.out_at as u32,
            0x100010 => self.get(at) | 1 << 24 | if self.set.contains_key(&at) { 0 } else { 0x0002_0784 },
            0x100280 => 4 << 25 | (self.kind.reading_is_seen as u32) << 23 | 1 << 9,
            0x100294 => self.kind.queues,
            _ => self.get(at),
        }
    }

    /// The one descriptor at this place, by the lower half of its address.
    fn descriptor(&self, at: usize) -> &'static mut [u32; 4] {
        let at = at - ROOM.start as u32 as usize;
        assert!(at % 16 == 0 && at < RINGS);
        unsafe { &mut *self.rings.add(at / 16) }
    }

    /// Where a buffer is, which it says in two halves.
    fn buffer(&self, d: &[u32; 4]) -> usize {
        let at = (d[0] as usize & !3 | (d[2] as usize) << 32) - ROOM.start - 0x10_0000_0000;
        assert!(at >= RINGS && at + 2048 <= SIZE && at % 2048 == 0);
        at
    }

    fn call(&mut self) {
        let list = [96, 100, 104, 108].map(|i| self.list.get(&i).copied().unwrap_or(1));
        if self.news & self.calls_for != 0 && self.get(0x108020) & 9 == 9 && !self.waits {
            assert_eq!(list, [RING.0 as u32, 0, RING.1 as u32, 0]);
            (self.waits, self.calling, self.calls) = (true, true, self.calls + 1);
        }
    }

    /// Lets the card do what it does until now.
    fn run(&mut self) {
        while self.sends && self.free <= self.now && self.card(0) & 8 != 0 {
            if let Some(at) = self.stops {
                if at > self.now {
                    break;
                }
                (self.sends, self.stops) = (false, None);
                self.news |= 8;
                self.call();
                break;
            }
            if std::mem::take(&mut self.dry) {
                self.sends = false;
                break;
            }
            let at = self.out_at;
            let d = self.descriptor(at);
            if d[1] >> 31 != 0 {
                self.stops = Some(self.free.max(self.now) + 700);
                continue;
            }
            let size = d[1] as usize & 0x3fff;
            assert!(d[1] & 0x3fff_8000 == 0x8000 && (60..=1514).contains(&size));
            let from = self.buffer(d);
            self.went.push(self.memory[from..from + size].to_vec());
            d[1] |= 1 << 31;
            self.out_at = if d[1] >> 30 & 1 != 0 { self.card(0x1c) as usize } else { at + 16 };
            self.free += (size as u64 + 24) * 8 * [100, 10, 1][self.agreed().map_or(2, |a| a.0) as usize];
            if self.kind.ahead && self.descriptor(self.out_at)[1] >> 31 != 0 {
                self.dry = true;
                self.news |= 8;
                self.call();
            }
        }
    }

    /// The cable brings a frame.
    fn comes(&mut self, frame: &[u8]) -> bool {
        if self.card(0) & 4 == 0 || self.agreed().is_none() {
            return false;
        }
        let at = self.in_at;
        let d = self.descriptor(at);
        if d[0] & 1 != 0 {
            self.lost += 1;
            return false;
        }
        let to = self.buffer(d) + IN_FRONT;
        self.memory[to..to + frame.len()].copy_from_slice(frame);
        d[1] = frame.len() as u32 | 3 << 14 | 1 << 27;
        d[0] |= 1;
        self.in_at = if d[0] & 2 != 0 { self.card(0x18) as usize } else { at + 16 };
        self.news |= 2;
        self.call();
        true
    }
}

impl Registers for Both {
    fn read(&self, at: usize) -> u32 {
        if at == HEAT {
            return self.1.borrow().heat;
        }
        let Some((window, inside)) = self.inside(at) else { return if at < 0x1b_0000_0000 { self.0.read(at) } else { !0 } };
        let mut s = self.1.borrow_mut();
        s.asks += 1;
        assert_eq!(window, 1);
        s.read(inside)
    }

    fn write(&self, at: usize, x: u32) {
        match self.inside(at) {
            None if at < 0x1b_0000_0000 => {
                self.0.write(at, x);
                let mut s = self.1.borrow_mut();
                match at.wrapping_sub(AT) {
                    0x4508 => s.calling &= x & 1 == 0,
                    0x4510 => s.hushed |= x & 1 != 0,
                    0x4514 => s.hushed &= x & 1 == 0,
                    _ => {}
                }
                drop(s);
                // Whoever holds the chip in reset takes everything from it.
                if self.0.0.borrow().slot.as_ref().is_some_and(|p| p.set.is_empty()) {
                    self.1.borrow_mut().forget();
                }
            }
            None => {}
            Some((0, at)) => _ = self.1.borrow_mut().list.insert(at - 0x2000, x),
            Some((_, at)) => {
                let mut s = self.1.borrow_mut();
                s.tells += 1;
                s.write(at, x)
            }
        }
    }

    fn settled(&self) -> &AtomicU8 {
        self.0.settled()
    }
}

impl World for Both {
    fn share(&self, at: *const u8, size: usize, forget: bool) {
        let mut s = self.1.borrow_mut();
        let place = at as usize - s.rings as usize - RINGS;
        assert!(place + size <= SIZE - RINGS);
        let place = place + RINGS;
        let ours = unsafe { std::slice::from_raw_parts_mut(at as *mut u8, size) };
        if forget { ours.copy_from_slice(&s.memory[place..place + size]) } else { s.memory[place..place + size].copy_from_slice(ours) }
    }

    fn order(&self) {}
}

impl South {
    fn forget(&mut self) {
        (self.set, self.list, self.locks) = (BTreeMap::new(), BTreeMap::new(), None);
        if self.kind.left {
            (self.set, self.locks) = ([(0x18014, 2), (0x18018, 1), (0x20004, 4), (0x20008, 24), (0x20010, 0x3_1000)].into(), Some(0));
        }
        (self.held, self.held_since) = (true, self.now);
        (self.news, self.calls_for, self.sends, self.stops, self.waits) = (0, 0, false, None, false);
        if self.kind.calls {
            (self.news, self.calls_for) = (2, 2);
        }
    }
}

impl Both {
    /// Which window of the chip this is, and where in there.
    fn inside(&self, at: usize) -> Option<(usize, usize)> {
        if at < 0x1b_0000_0000 || !self.0.0.borrow().has_line() {
            return None;
        }
        let hears = self.0.0.borrow().shown(at);
        assert_eq!(hears.len(), 1, "{at:x} is heard by one");
        Some((hears[0].1, hears[0].2 as usize))
    }

    fn at(&self, now: u64) {
        self.0.0.borrow_mut().now = now;
        let mut s = self.1.borrow_mut();
        s.now = now;
        s.run();
    }

    fn frame(&self, frame: &[u8]) -> bool {
        self.1.borrow_mut().comes(frame)
    }

    /// Pulls the cable, or puts one in with something at its other end.
    fn cable(&self, other: Option<(u16, u16)>) {
        let mut s = self.1.borrow_mut();
        (s.other, s.was_out, s.since) = (other, true, s.now + 1500 * MS);
    }
}

const GIGABIT: Option<(u16, u16)> = Some((0x800, 0x41e1));

/// The driver as the kernel uses it, and all around it.
struct House {
    b: Both,
    chip: Chip<Both>,
    now: u64,
    up: bool,
    ask: u64,
    called: bool, // there may be something to look at
    heard: usize, // how many of the calls
    ups: usize, // how often the clock alone brought the kernel
    got: Vec<Vec<u8>>,
    _memory: Vec<[u128; 1]>,
}

impl House {
    fn new(kind: Kind) -> House {
        let mut memory = vec![[0xee_u128]; SIZE / 16];
        let rings = memory.as_mut_ptr() as *mut u8;
        let (played, _) = way::board(true, Some(Part::south(RP1.who)));
        let south = South {
            now: 0, set: BTreeMap::new(), list: BTreeMap::new(), locks: None, never_locks: false, held: true, held_since: 0, awake: 0, maker: 0x600d,
            phy: BTreeMap::new(), behind: BTreeMap::new(), more: 0, asked: (0, 0), other: GIGABIT, since: 0, was_out: false, kind, news: 0, calls_for: 0,
            in_at: 0, out_at: 0, sends: false, stops: None, dry: false, free: 0, waits: false, heat: 0, calling: false, hushed: true, deaf: false, rings: rings.cast(), memory: vec![0xdd; SIZE],
            went: vec![], lost: 0, asks: 0, tells: 0, calls: 0, begins: 0,
        };
        let b = Both(played, Rc::new(RefCell::new(south)));
        let five = tree::Five { reset: (0x10_0150_4330, 1 << 11), settle: AT + 0x9500 };
        let bridge = tree::Bridge { at: AT, line: 266, window: 0x1f_0000_0000..0x1f_ffff_fffc, there: 0, reach: 0..64 << 30, speed: 2, lanes: 4, five: Some(five) };
        let gem = Gem::new(b.clone(), ROOM.start + Driver::<Both>::shift(&bridge), rings, unsafe { rings.add(RINGS) });
        let chip = Chip::new(Driver::new(b.clone(), bridge, RP1, ROOM), gem, ME, Some(tree::Heat { at: HEAT, step: -550, zero: 450_000 }));
        House { b, chip, now: 5 * MS, up: false, ask: 0, called: false, heard: 0, ups: 0, got: vec![], _memory: memory }
    }

    /// One visit to the kernel, as cable.rs does it. `most` frames are looked at in it.
    fn visit(&mut self, most: usize) {
        self.b.at(self.now);
        let calls = self.b.1.borrow().calls;
        if calls > self.heard {
            self.heard = calls;
            if !self.b.1.borrow().deaf {
                self.chip.heard();
                self.called = true;
                let s = self.b.1.borrow();
                assert!(!s.calling || s.hushed, "a call that never ends");
            }
        }
        if self.now >= self.ask {
            self.ups += 1;
            (self.up, self.ask) = self.chip.up(self.now);
            self.called |= self.chip.gem.called;
            assert!(self.ask > self.now || self.ask == self.now && !self.up);
        }
        for _ in 0..if self.called { most } else { 0 } {
            let Some(frame) = self.chip.frame() else {
                self.called = false;
                break;
            };
            assert!(frame.as_ptr() as usize % 4 == 2, "its addresses are not where they are read at once");
            self.got.push(frame.to_vec());
            self.chip.gem.seen();
        }
        if self.chip.gem.wrong {
            self.ask = 0;
        }
        if self.chip.gem.going {
            self.ask = self.ask.min(self.now + gem::PUSH);
        }
    }

    fn send(&mut self, frame: &[u8]) -> bool {
        let Some(room) = self.chip.gem.room() else { return false };
        room[..frame.len()].copy_from_slice(frame);
        self.chip.gem.send(frame.len());
        true
    }

    /// Lets time go on by itself, with a visit whenever one is due.
    fn wait(&mut self, ns: u64) {
        let until = self.now + ns;
        while self.now < until {
            self.now = until.min(self.ask.max(self.now + US)).min(self.now + if self.b.1.borrow().sends { 5 * US } else { MS });
            self.visit(1000);
        }
    }

    fn until_up(&mut self, most: u64) {
        let since = self.now;
        while !self.up {
            self.wait(10 * MS);
            assert!(self.now - since < most, "no network: {:?}", self.chip.trouble);
        }
    }

    /// Both ways, a few frames.
    fn works(&mut self) {
        let went = self.b.1.borrow().went.len();
        self.got.clear();
        for i in 0..600 {
            let frame: Vec<u8> = (0..60 + i * 2).map(|k| (k * 7 + i) as u8).collect();
            assert!(self.b.frame(&frame));
            assert!(self.send(&frame));
            self.wait(130 * US);
            assert_eq!((self.got.len(), self.b.1.borrow().went.len()), (i + 1, went + i + 1));
            assert!(self.got[i] == frame && self.b.1.borrow().went[went + i] == frame);
        }
        assert_eq!(self.chip.trouble, None);
    }
}

/// What the app's traffic costs: a small packet comes and an answer goes, a thousand times; then video goes.
fn cost(kind: Kind) {
    let mut h = House::new(kind);
    h.until_up(3500 * MS);
    let count = |h: &House| (h.b.1.borrow().asks, h.b.1.borrow().tells, h.b.1.borrow().calls, h.ups);
    let mut before = count(&h);
    let mut said = |h: &House, what: &str, n: usize| {
        let (now, n) = (count(h), n as f32);
        println!("rp1: {what}: {:.2} questions, {:.2} words, {:.2} calls and {:.2} visits by the clock for each", (now.0 - before.0) as f32 / n, (now.1 - before.1) as f32 / n, (now.2 - before.2) as f32 / n, (now.3 - before.3) as f32 / n);
        before = now;
    };
    for i in 0..1000 {
        assert!(h.b.frame(&[i as u8; 66]));
        h.wait(40 * US);
        assert!(h.send(&[i as u8; 66]));
        h.wait(960 * US);
    }
    assert_eq!((h.got.len(), h.b.1.borrow().went.len()), (1000, 1000));
    said(&h, "a packet in and an answer out", 1000);
    let mut sent = 0;
    while sent < 5000 {
        while sent < 5000 && h.send(&[sent as u8; 1514]) {
            sent += 1;
        }
        h.wait(100 * US);
    }
    h.wait(5 * MS);
    assert_eq!(h.b.1.borrow().went.len(), 6000);
    said(&h, "video out, 5000 frames", 5000);
}

struct Luck(u64);

impl Luck {
    fn upto(&mut self, n: u64) -> u64 {
        self.0 = self.0.wrapping_mul(0x5851_f42d_4c95_7f2d).wrapping_add(0x1405_7b7e_f767_814f);
        (self.0 >> 33) % n
    }
}

fn main() {
    let kinds = [(true, 1, false, false), (false, 1, true, false), (true, 0xf, false, false), (true, 1, true, true)].map(|(reading_is_seen, queues, left, real)| Kind { reading_is_seen, queues, left, calls: real, ahead: real });
    for kind in kinds {
        let mut h = House::new(kind);
        h.until_up(3500 * MS);
        h.works();
        println!("rp1: the network is there after {} ms", h.now / MS);
        // The cable is pulled, and leads elsewhere.
        for (other, speed) in [(Some((0, 0x41e1)), 1), (Some((0, 0x4081)), 1), (Some((0, 0x0061)), 0), (GIGABIT, 2)] {
            h.b.cable(None);
            h.wait(1100 * MS);
            assert!(!h.up && h.chip.gem.room().is_none());
            h.b.cable(other);
            h.until_up(2000 * MS);
            assert_eq!(h.b.1.borrow().agreed().unwrap().0, speed);
            if speed == 2 {
                h.works();
            }
        }
        // Everything stands still while nothing happens, but for a look now and then.
        let (asks, calls) = (h.b.1.borrow().asks, h.b.1.borrow().calls);
        h.wait(10_000 * MS);
        let s = h.b.1.borrow();
        assert!(s.asks - asks < 100 && s.calls - calls < 2, "{} questions, {} calls in 10 s of silence", s.asks - asks, s.calls - calls);
    }

    // At random: bursts, visits that come late or leave before they are done, a full ring on either side. Nothing gets lost
    // but what the card itself had no room for, nothing comes twice, and nothing stays behind.
    for seed in 0..std::env::args().nth(1).map_or(100, |n| n.parse().unwrap()) {
        let mut luck = Luck(seed);
        let mut h = House::new(kinds[seed as usize % 4]);
        h.b.1.borrow_mut().deaf = seed % 10 == 9;
        h.until_up(3500 * MS);
        if seed % 10 == 9 {
            // Nobody hears it call. It takes a few seconds to find that out.
            for _ in 0..4 {
                assert!(h.b.frame(&[7; 60]));
                h.wait(1000 * MS);
            }
            assert!(h.chip.is_deaf(), "{} {} {}", h.got.len(), h.now, h.b.1.borrow().calls);
            h.got.clear();
        }
        let (mut sent, mut came, mut n) = (vec![], vec![], 0u32);
        let mut frame = |luck: &mut Luck| {
            n += 1;
            let size = if luck.upto(2) == 0 { 60 } else { 60 + luck.upto(1455) as usize };
            n.to_le_bytes().into_iter().cycle().take(size).collect::<Vec<u8>>()
        };
        for _ in 0..luck.upto(3000) {
            for _ in 0..if luck.upto(20) == 0 { luck.upto(400) } else { luck.upto(4) } {
                let f = frame(&mut luck);
                if h.b.frame(&f) {
                    came.push(f);
                }
            }
            for _ in 0..if luck.upto(20) == 0 { luck.upto(400) } else { luck.upto(4) } {
                let f = frame(&mut luck);
                if h.send(&f) {
                    sent.push(f);
                }
                if luck.upto(3) == 0 {
                    h.now += luck.upto(2000);
                    h.b.at(h.now);
                }
            }
            let most = if luck.upto(10) == 0 { 300_000 } else { 9000 };
            h.now += luck.upto(most);
            let most = if luck.upto(3) == 0 { luck.upto(8) } else { 1000 };
            h.visit(most as usize);
        }
        h.wait(20 * MS);
        assert!(h.got == came, "seed {seed}: {} of {} came", h.got.len(), came.len());
        assert!(h.b.1.borrow().went == sent, "seed {seed}: {} of {} went", h.b.1.borrow().went.len(), sent.len());
        assert_eq!(h.b.1.borrow().begins, 1);
    }

    // It makes a mistake, and begins again.
    for mistake in [4, 5, 6, 11] {
        let mut h = House::new(kinds[0]);
        h.until_up(3500 * MS);
        h.b.1.borrow_mut().news |= 1 << mistake;
        h.b.1.borrow_mut().call();
        h.wait(150 * US);
        h.wait(150 * US);
        assert!(!h.up && h.chip.trouble.is_some());
        h.until_up(200 * MS);
        h.works();
        assert_eq!(h.b.1.borrow().begins, 2);
    }

    // The chip goes away at any moment, and comes back.
    for at in (0..3200).step_by(7) {
        let mut h = House::new(kinds[0]);
        h.wait(at * MS);
        h.b.0.0.borrow_mut().out = true;
        h.wait(1700 * MS);
        assert!(!h.up && h.chip.trouble.is_some() && h.chip.gem.room().is_none(), "{at} {} {:?}", h.up, h.chip.trouble);
        h.b.0.0.borrow_mut().out = false;
        h.until_up(5000 * MS);
        h.works();
    }

    // What never gets right is told, and does no harm to the rest.
    let fails = |wrong: fn(&mut House), why| {
        let mut h = House::new(kinds[0]);
        wrong(&mut h);
        h.wait(10_000 * MS);
        assert_eq!((h.up, h.chip.trouble), (false, Some(why)));
    };
    fails(|h| h.b.1.borrow_mut().never_locks = true, "the clock of the chip with the network does not run");
    fails(|h| h.b.1.borrow_mut().maker = 0x1234, "the chip at the cable is not known");
    fails(|h| h.b.0.0.borrow_mut().slot = None, "no card is in the slot");
    fails(|h| h.b.0.0.borrow_mut().slot.as_mut().unwrap().who = 0x1234_5678, RP1.missing);
    fails(|h| h.b.0.0.borrow_mut().slot.as_mut().unwrap().windows[1] = 0x4000, "the chip with the network has not started");
    fails(|h| h.b.0.0.borrow_mut().slot.as_mut().unwrap().list = false, "the chip with the network has no way to call");
    // The fan: faster as it gets hotter, slower only when it is clearly cooler, and as fast as it can when nobody knows.
    let mut h = House::new(kinds[0]);
    let hot = |t: i32| 1 << 10 | ((450_000 - t * 1000) / 550) as u32;
    h.b.1.borrow_mut().heat = hot(40);
    h.b.1.borrow_mut().set.insert(0xd805c, 0x1f);
    h.until_up(3500 * MS);
    for (heat, fan) in [(hot(40), 0), (hot(49), 0), (hot(52), 29), (hot(47), 29), (hot(43), 0), (hot(77), 98), (hot(71), 98), (hot(69), 68), (hot(61), 48), (0, 98), (hot(30), 0), (1 << 16 | 1, 98), (hot(56), 48), (hot(54), 29)] {
        h.b.1.borrow_mut().heat = heat;
        h.wait(1100 * MS);
        assert_eq!(h.b.1.borrow().fan(), fan, "at {heat:x}");
    }
    // A chip that was away for a moment is told again.
    let mut part = h.b.0.0.borrow_mut().slot.take();
    h.wait(1500 * MS);
    part.as_mut().unwrap().set.clear();
    h.b.0.0.borrow_mut().slot = part;
    h.until_up(9000 * MS);
    assert_eq!(h.b.1.borrow().fan(), 29);
    // The network part never gets right: the fan is looked after all the same.
    let mut h = House::new(kinds[0]);
    (h.b.1.borrow_mut().never_locks, h.b.1.borrow_mut().heat) = (true, hot(80));
    while h.b.1.borrow().get(0x9c050) == 0 {
        h.wait(MS);
        assert!(h.now < 3000 * MS, "nobody looks after the fan while the clock of the chip does not run");
    }
    assert_eq!(h.b.1.borrow().fan(), 98);
    // It goes away for good, with a last call on its way while nobody can take it.
    let mut h = House::new(kinds[0]);
    h.until_up(3500 * MS);
    h.b.0.0.borrow_mut().slot = None;
    while h.up {
        h.wait(MS);
    }
    let mut s = h.b.1.borrow_mut();
    (s.calling, s.calls) = (true, s.calls + 1);
    drop(s);
    h.wait(5000 * MS);
    cost(kinds[0]);
    cost(kinds[3]);
    println!("rp1: fine");
}
