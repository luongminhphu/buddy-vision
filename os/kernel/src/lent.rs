//! A card in the PCI Express slot that the kernel has no driver for: it is lent to one program, which drives it by itself,
//! in Linux's words for that (VFIO and iommufd). So a driver that fails takes only its own program with it.
//!
//! The card reaches memory by itself, so what it may reach is one piece that is set aside for it at the start, and the
//! program finds its own memory there. The piece and the card are free again when the program holds neither any more.
//! On a machine whose card does not see the caches, the program goes past them too, and the kernel does not: a call that
//! gets an address in there fails with "bad address". The driver only computes there, so it never meets that.
//! shortcut: one card, to one program at a time; a list of them when a machine has two
//! shortcut: nothing but the driver's manners keeps the emulated card to its piece; a machine's own slot has a window, see
//! slot.rs, which also starts the card afresh after each program that had it
use crate::memory::{self, PAGE, READ, Space, WRITE};
use crate::program::{BAD_ADDRESS, Cell, NO_FILE, NO_MEMORY, NOT_ALLOWED, WRONG};
use crate::things::{self, Kind, NONE};
use crate::slot::{self, Driver, HAILO_8, Registers};
use crate::tree::{Bridge, Machine, Slot};
use crate::{KOFF, cpu, say, since_start};
use core::sync::atomic::AtomicU8;

#[derive(Clone, Copy, PartialEq)]
pub enum Part {
    Card,
    Reach, // what it may reach
}

/// A machine's own registers. Where they are mapped, the kernel sees each at KOFF.
#[derive(Clone, Copy)]
pub struct Real;

impl Registers for Real {
    fn read(&self, at: usize) -> u32 {
        #[cfg(feature = "emulated")]
        if at >= crate::emulated::PLAYED {
            return crate::emulated::played(at);
        }
        unsafe { ((at + KOFF) as *const u32).read_volatile() }
    }

    fn write(&self, at: usize, x: u32) {
        #[cfg(feature = "emulated")]
        if at >= crate::emulated::PLAYED {
            return crate::emulated::play(at, x);
        }
        unsafe { ((at + KOFF) as *mut u32).write_volatile(x) }
    }

    fn settled(&self) -> &AtomicU8 {
        static SETTLED: AtomicU8 = AtomicU8::new(0);
        &SETTLED
    }
}

/// Maps what a controller for PCI Express needs.
pub fn show_bridge(b: &Bridge) {
    memory::device(b.at, 0xa000);
    if let Some(five) = &b.five {
        memory::device(five.reset.0, 8);
        memory::device(five.settle, 12);
    }
}

struct Lent {
    slot: Slot,
    bridge: Driver<Real>,
    tried: u64, // when the slot last came to an end with its start
    worn: bool, // a program had the card since
    room: usize,
    message: usize, // where its settings say how it calls
    held: [bool; 2],
    shown: usize, // how many of its pages programs see
    used: [u64; ROOM / PAGE / 64], // which of the room's
    bound: bool,
    attached: bool,
    ring: usize, // the counter that hears its calls
}

/// What it may reach. A power of two, and at a multiple of itself, so that a window of any machine fits it.
const ROOM: usize = 8 << 20;
/// How many pages change hands in one visit.
const AT_ONCE: usize = 64;
/// And when each of their lines has to go past the caches.
const PAST: usize = 16;
const BUSY: isize = -16;
const THERE: isize = -17;
const REGION: usize = 40; // a place in the card's file: which part of it, and above these bits
const SETTINGS: usize = 7;
const COMMAND: usize = 4;
const ANSWERS: u16 = 1 << 1;
const REACHES: u16 = 1 << 2;

/// When the kernel last asked the card itself, in ns.
static ASKED: Cell<u64> = Cell::new(0);
static LENT: Cell<Option<Lent>> = Cell::new(None);

fn get() -> Option<&'static mut Lent> {
    LENT.get().as_mut()
}

impl Lent {
    /// A card that is not there reads as all ones, and hears nothing.
    fn read<T>(&self, at: usize) -> T {
        const { assert!(size_of::<T>() <= 4) };
        let none = (&u32::MAX as *const u32).cast();
        unsafe { if self.is_there() { ((self.slot.settings + at) as *const T).read_volatile() } else { core::ptr::read(none) } }
    }

    fn write<T>(&self, at: usize, x: T) {
        if self.is_there() {
            unsafe { ((self.slot.settings + at) as *mut T).write_volatile(x) }
        }
    }

    fn is_there(&self) -> bool {
        *ASKED.get() = since_start();
        self.bridge.is_there()
    }

    /// Nobody has the card any more, so the next one shall find it as it is after power on.
    fn rest(&mut self) {
        if self.worn && self.held == [false; 2] && self.shown == 0 {
            self.worn = false;
            self.bridge.restart(since_start());
            cpu::quiet(self.slot.line);
        }
    }

    /// Whether the card may call, and whom.
    fn calls(&mut self, ring: usize) {
        let old = core::mem::replace(&mut self.ring, ring);
        self.write(self.message + 2, self.read::<u16>(self.message + 2) & !0x71 | (ring != NONE) as u16);
        if old != NONE {
            things::all().close(old);
        }
        cpu::listen_again(self.slot.line); // it may have been quiet for the old one
    }
}

pub fn start(m: &mut Machine) {
    let Some(b) = m.bridge.take() else { return };
    let slot = match m.slot.take() {
        Some(slot) => slot, // of the emulator
        None => {
            show_bridge(&b);
            let at = b.at + KOFF;
            Slot { settings: at + slot::SETTINGS, line: b.line, bell: slot::RING, reach: b.reach.clone(), shift: Driver::<Real>::shift(&b), together: false, rung: Some(at + slot::RUNG) }
        }
    };
    let Some(room) = memory::reachable_at(ROOM, ROOM, &slot.reach) else { return say!("no memory for the AI chip") };
    let bridge = Driver::new(Real, b, HAILO_8, room..room + ROOM);
    *LENT.get() = Some(Lent { slot, bridge, tried: 0, worn: false, room, message: 0, held: [false; 2], shown: 0, used: [0; ROOM / PAGE / 64], bound: false, attached: false, ring: NONE });
}

impl Lent {
    /// Tells a card that has just begun whom it calls.
    fn greet(&mut self) {
        self.message = 0;
        let mut at = (self.read::<u32>(0x34) & 0xfc) as usize;
        for _ in 0..48 {
            if at < 0x40 {
                break;
            }
            let head: u32 = self.read(at);
            if head & 0xff == 5 {
                self.message = at;
            }
            if head & 0xff == 0x10 {
                // The Hailo-8 loses its way when its line dozes for a moment (L0s): its maker switches that off as well.
                // The other end of the line does not either, see slot.rs.
                self.write(at + 16, self.read::<u16>(at + 16) & !3);
            }
            at = (head >> 8 & 0xfc) as usize;
        }
        if self.message == 0 {
            return say!("the AI chip has no way to call"); // nor has any real one
        }
        let (to, what) = self.slot.bell;
        let wide = self.read::<u16>(self.message + 2) & 1 << 7 != 0;
        self.write(self.message + 4, to as u32);
        if wide {
            self.write(self.message + 8, (to >> 32) as u32);
        }
        self.write(self.message + if wide { 12 } else { 8 }, what as u16);
        if self.slot.rung.is_some() { cpu::listen(self.slot.line) } else { cpu::listen_once(self.slot.line) }
        say!("there is an AI chip, for one program");
    }
}

/// The scheduler looks at the clock. The slot of a Raspberry Pi takes its time to start.
pub fn tick(now: u64) {
    let Some(l) = get() else { return };
    let b = &mut l.bridge;
    if !b.tick(now) {
        return;
    }
    l.tried = now;
    *ASKED.get() = now;
    if let Some(why) = b.nobody() {
        say!("{why}");
    } else {
        l.greet();
    }
    things::all().changed |= things::SLOT;
}

pub fn until() -> u64 {
    get().map_or(u64::MAX, |l| l.bridge.until())
}

const AGAIN: u64 = 1_000_000_000;

/// Whether a program that wants the card has to wait until the slot has started. If it was in vain a while ago, or the
/// card was out in between, it starts again: somebody may have put a card in, or it was too slow.
/// Not at once, or a card that never gets right would keep its program here for ever.
pub fn is_starting() -> bool {
    let Some(l) = get() else { return false };
    let b = &mut l.bridge;
    if b.until() == u64::MAX && l.held == [false; 2] && l.shown == 0 && since_start() - l.tried > AGAIN && !b.is_open() {
        b.restart(since_start());
        cpu::quiet(l.slot.line);
    }
    b.until() != u64::MAX
}

/// A memory error came that no program explains. On a CM4 a question to a card that does not answer is one, and it may
/// come when its program has ended, and the slot is starting again already or has done so.
pub fn is_gone() -> bool {
    get().is_some_and(|l| l.bridge.until() != u64::MAX || since_start() - *ASKED.get() < AGAIN)
}

/// Its interrupt came.
pub fn heard(line: usize) {
    if let Some(l) = get().filter(|l| l.slot.line == line) {
        if let Some(at) = l.slot.rung.filter(|_| l.bridge.is_ready()) {
            unsafe { (at as *mut u32).write_volatile(1) };
        }
        cpu::quiet(line); // until its program has looked: one that rings without end must not keep everybody busy
        if l.ring != NONE {
            things::all().count(l.ring);
        }
    }
}

/// A program has read this counter.
pub fn looked(ring: usize) {
    if let Some(l) = get().filter(|l| l.ring == ring) {
        cpu::listen_again(l.slot.line);
    }
}

pub fn part(name: &[u8]) -> Option<Part> {
    match name {
        b"dev/vfio/devices/vfio0" => Some(Part::Card),
        b"dev/iommu" => Some(Part::Reach),
        _ => None,
    }
}

pub fn open(part: Part) -> Result<Kind, isize> {
    let l = get().filter(|l| l.message != 0 && l.is_there()).ok_or(NO_FILE)?;
    // Nobody gets in who would share its memory with someone else. While somebody holds what it may reach, whatever is
    // shown is theirs, and the card is of no use to others.
    if l.held[part as usize] || l.shown > 0 && !l.held[Part::Reach as usize] {
        return Err(BUSY);
    }
    l.held[part as usize] = true;
    Ok(Kind::Lent(part))
}

pub fn close(part: Part) {
    let l = get().unwrap();
    l.held[part as usize] = false;
    // From here on it reaches no memory: what was on its way has arrived when the answer to the reading is here.
    l.write(COMMAND, l.read::<u16>(COMMAND) & !REACHES);
    l.read::<u16>(COMMAND);
    if part == Part::Card {
        l.calls(NONE);
    }
    (l.bound, l.attached) = (false, false);
    l.rest();
}

/// A program sees this page of it no more.
pub fn unseen(page: usize) {
    let l = get().unwrap();
    l.shown -= 1;
    if let Some(i) = page.checked_sub(l.room).map(|n| n / PAGE).filter(|i| *i < ROOM / PAGE) {
        l.used[i / 64] &= !(1 << (i % 64));
    }
    l.rest();
}

/// The program reads the card's settings.
pub fn read(part: Part, from: usize, to: &mut [u8]) -> Result<usize, isize> {
    let l = get().unwrap();
    let at = from & ((1 << REGION) - 1);
    if part != Part::Card || !l.bound || from >> REGION != SETTINGS || at >= PAGE {
        return Err(WRONG);
    }
    let n = to.len().min(PAGE - at);
    // One question for each word: a card that is silent makes each of them long, so after the first it is asked who it is.
    let mut word = !0;
    let mut silent = false;
    for (i, b) in to[..n].iter_mut().enumerate() {
        if !silent && (i == 0 || (at + i) % 4 == 0) {
            word = l.read::<u32>((at + i) & !3);
            silent = word == !0 && l.read::<u32>(0) == !0;
        }
        *b = word.to_le_bytes()[(at + i) % 4];
    }
    Ok(n)
}

/// The one thing that it may change there is whether the card reaches memory by itself. It always answers while somebody
/// has it: a question without an answer is a fault of memory on a Raspberry Pi, see `trap`.
pub fn write(part: Part, to: usize, from: &[u8]) -> Result<usize, isize> {
    let l = get().unwrap();
    let Ok(two) = <[u8; 2]>::try_from(from) else { return Err(WRONG) };
    if part != Part::Card || !l.bound || to != SETTINGS << REGION | COMMAND {
        return Err(WRONG);
    }
    let may = if l.attached { REACHES } else { 0 };
    l.write(COMMAND, l.read::<u16>(COMMAND) & !REACHES | u16::from_le_bytes(two) & may);
    Ok(2)
}

/// Shows a program the card's registers, where there is room for them in its memory.
pub fn show(part: Part, space: &mut Space, size: usize, may: u32, from: usize) -> Result<isize, isize> {
    let l = get().unwrap();
    let (which, at) = (from >> REGION, from & ((1 << REGION) - 1));
    let window = l.bridge.windows.get(which).filter(|w| part == Part::Card && l.bound && !w.is_empty()).ok_or(WRONG)?;
    if at % PAGE != 0 || at.checked_add(size).is_none_or(|end| end > memory::up(window.len())) || size > AT_ONCE * PAGE || may & !(READ | WRITE) != 0 || may == 0 {
        return Err(WRONG);
    }
    let to = space.room(size).ok_or(NO_MEMORY)?;
    space.add(memory::Piece { start: to, end: to + size, may }).map_err(|_| NO_MEMORY)?;
    for i in (0..size).step_by(PAGE) {
        space.show_device(to + i, window.start + at + i, may).ok_or(NO_MEMORY)?;
        l.shown += 1;
    }
    Ok(to as isize)
}

/// What the program asks of the card, or of what it may reach. `held` finds a thing by the program's number for it.
/// Says how much is done, when there is more to do.
pub fn ask(part: Part, space: &mut Space, what: usize, at: usize, done: usize, mut held: impl FnMut(usize) -> Result<usize, isize>) -> Result<Option<usize>, isize> {
    let l = get().unwrap();
    let mut w = [0u32; 10];
    // Each begins with its own size. More than we know of would be a newer language than ours.
    let take = |space: &mut Space, w: &mut [u32]| {
        let mut b = [0; 40];
        let b = &mut b[..w.len() * 4];
        space.get(at, b).ok_or(BAD_ADDRESS)?;
        w.iter_mut().zip(b.chunks_exact(4)).for_each(|(w, b)| *w = u32::from_le_bytes(b.try_into().unwrap()));
        if (w[0] as usize) < b.len() { Err(WRONG) } else { Ok(()) }
    };
    let put = |space: &mut Space, i: usize, x: &[u32]| x.iter().enumerate().try_for_each(|(k, x)| space.put(at + (i + k) * 4, &x.to_le_bytes())).ok_or(BAD_ADDRESS);
    let long = |w: &[u32], i: usize| w[i] as usize | (w[i + 1] as usize) << 32;
    const SPACE: u32 = 1;
    match (part, what) {
        // The card belongs to this way of reaching memory from now on.
        (Part::Card, 0x3b76) => {
            take(space, &mut w[..4])?;
            if !matches!(things::all().thing(held(w[2] as usize)?).kind, Kind::Lent(Part::Reach)) || l.bound {
                return Err(WRONG);
            }
            (l.bound, l.worn) = (true, true);
            l.write(COMMAND, l.read::<u16>(COMMAND) | ANSWERS);
            put(space, 3, &[2])?;
        }
        (Part::Card, _) if !l.bound => return Err(WRONG),
        (Part::Card, 0x3b77) => {
            take(space, &mut w[..3])?;
            if w[2] != SPACE || !l.held[Part::Reach as usize] {
                return Err(NO_FILE);
            }
            l.attached = true;
        }
        (Part::Card, 0x3b6c) => {
            take(space, &mut w[..8])?;
            let size = match w[2] as usize {
                SETTINGS => PAGE,
                i if i < 6 => l.bridge.windows[i].len(),
                _ => return Err(WRONG),
            };
            put(space, 1, &[if size == 0 { 0 } else if w[2] as usize == SETTINGS { 3 } else { 7 }])?;
            put(space, 3, &[0, size as u32, (size >> 32) as u32, 0, w[2] << (REGION - 32)])?;
        }
        // Whom it calls: a counter of the program, or nobody.
        (Part::Card, 0x3b6e) => {
            take(space, &mut w[..5])?;
            if w[2] != 1 || w[3] != 0 {
                return Err(WRONG);
            }
            match (w[1], w[4]) {
                (0x21, 0) => l.calls(NONE), // to nobody
                (0x24, 1) => {
                    let mut b = [0; 4];
                    space.get(at + 20, &mut b).ok_or(BAD_ADDRESS)?;
                    let ring = held(u32::from_le_bytes(b) as usize)?;
                    let Kind::Count(_) = things::all().thing(ring).kind else { return Err(WRONG) };
                    things::all().thing(ring).users += 1;
                    l.calls(ring);
                }
                _ => return Err(WRONG),
            }
        }
        (Part::Reach, 0x3b81) => {
            take(space, &mut w[..3])?;
            put(space, 2, &[SPACE])?;
        }
        (Part::Reach, 0x3b84) => {
            take(space, &mut w[..8])?;
            if w[1] != SPACE {
                return Err(NO_FILE);
            }
            put(space, 2, &[1])?;
            put(space, 6, &[PAGE as u32, 0])?;
            if w[2] == 0 {
                return Err(-90); // not enough room in the list
            }
            let from = l.room.wrapping_add(l.slot.shift);
            let list = long(&w, 4);
            [from, from + ROOM - 1].iter().enumerate().try_for_each(|(i, x)| space.put(list.checked_add(i * 8)?, &x.to_le_bytes())).ok_or(BAD_ADDRESS)?;
        }
        // The program finds this part of its memory where the card reaches it, with all that was in it.
        (Part::Reach, 0x3b85) => {
            take(space, &mut w)?;
            let (ours, size, theirs) = (long(&w, 4), long(&w, 6), long(&w, 8));
            let place = theirs.wrapping_sub(l.room.wrapping_add(l.slot.shift));
            if w[1] != 7 || (ours | size | theirs) % PAGE != 0 || size == 0 || size > ROOM || place > ROOM - size {
                return Err(WRONG);
            }
            if w[2] != SPACE {
                return Err(NO_FILE);
            }
            if !space.allows(ours, size, READ | WRITE) {
                return Err(BAD_ADDRESS);
            }
            let part = ours + done..ours + size.min(done + if l.slot.together { AT_ONCE } else { PAST } * PAGE);
            if space.is_lent(part.clone()) {
                return Err(NOT_ALLOWED);
            }
            let end = part.end - ours;
            let pages = (place + done) / PAGE..(place + end) / PAGE;
            let look = if done == 0 { place / PAGE..(place + size) / PAGE } else { pages.clone() }; // all or nothing
            if look.into_iter().any(|i| l.used[i / 64] >> (i % 64) & 1 != 0) {
                return Err(THERE);
            }
            space.lend(part, l.room + place + done, l.slot.together).ok_or(NO_MEMORY)?;
            l.shown += pages.len();
            pages.for_each(|i| l.used[i / 64] |= 1 << (i % 64));
            return Ok(Some(end).filter(|end| *end < size));
        }
        _ => return Err(-25), // no such word
    }
    Ok(None)
}

/// How many things the card holds: the counter that it calls, or none.
#[cfg(feature = "try")]
pub fn holds() -> usize {
    get().is_some_and(|l| l.ring != NONE) as usize
}

/// Whether what is lent agrees with what programs hold. Only for trying.
#[cfg(feature = "try")]
pub fn audit(held: usize) {
    if let Some(l) = get() {
        assert_eq!(l.held.iter().filter(|h| **h).count(), held, "what is lent");
        assert!(l.used.iter().map(|u| u.count_ones() as usize).sum::<usize>() <= l.shown, "pages of the room");
        assert!(l.held[0] || l.ring == NONE, "a card that nobody holds calls somebody");
        let silent = l.read::<u32>(0) == !0; // it is out, or starts again
        assert!(silent || l.held == [true; 2] || l.read::<u16>(COMMAND) & REACHES == 0, "a card that nobody holds reaches memory");
    }
}
