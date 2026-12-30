//! No emulator plays the card slot of a Raspberry Pi as it is: QEMU's Pi 4 has it without a card and without its way to
//! memory. The same controller can be had on the PCI bus of QEMU's "virt" machine, so the driver is tried there. This
//! finds it; it is in no kernel that serves a home.
use crate::memory;
use crate::slot::{HAILO_8, SETTINGS};
use crate::program::Cell;
use crate::tree::{Bridge, Card, Machine, Slot};

const BUS: usize = 0x3f00_0000; // with highmem-ecam=off
const ROOM: usize = 0x1000_0000;

pub fn find(m: &mut Machine) {
    if m.watchdog.is_some() {
        return; // a Raspberry Pi
    }
    let bus = memory::device(BUS, 1 << 20);
    for slot in 0..32 {
        let at = bus + (slot << 15);
        let read = |x: usize| unsafe { ((at + x) as *const u32).read_volatile() };
        let write = |x: usize, value: u32| unsafe { ((at + x) as *mut u32).write_volatile(value) };
        if read(0) == HAILO_8.who {
            m.slot = Some(open(at));
            m.bridge = Some(Bridge { at: PLAYED, line: 0, window: CARDS..CARDS + (1 << 20), there: CARDS, reach: 0..0, speed: 0, lanes: 0, five: None });
            PLAY.get().1 = at;
            continue;
        }
        if read(8) >> 16 != 0x0805 {
            continue;
        }
        write(0x10, ROOM as u32);
        write(4, 0b110); // it answers there, and reads and writes memory by itself
        m.card = Some(Card { at: ROOM, more: None, line: 35 + slot % 4, clock: None, reach: 0..1 << 32, shift: 0 });
    }
}

/// The stand-in for the AI chip. Its calls go through the frame that makes a write to it an interrupt (GICv2m).
fn open(settings: usize) -> Slot {
    const FRAME: usize = 0x0802_0000;
    let line = unsafe { ((memory::device(FRAME, 0x1000) + 8) as *const u32).read_volatile() } as usize >> 16 & 0x3ff;
    // The kernel that is there to be broken also takes the longer way, as if the card did not see the caches.
    Slot { settings, line, bell: (FRAME + 0x40, line), reach: 0..1 << 32, shift: 0, together: !cfg!(feature = "try"), rung: None }
}

/// The slot of a CM4 as far as its driver needs one to start and stop, with the stand-in in it: so the programs that are
/// tried here meet a card that takes 0.1 s to start, does so again after each of them, and can be pulled out.
pub const PLAYED: usize = 0x7f_0000_0000; // no machine has anything there
const CARDS: usize = ROOM + (1 << 20);
/// Its registers, where the stand-in's settings are, and whether it is pulled out.
static PLAY: Cell<([u32; 0x9400 / 4], usize, bool)> = Cell::new(([0; 0x9400 / 4], 0, false));

#[cfg(feature = "try")]
pub fn pull(out: bool) {
    PLAY.get().2 = out;
}

/// The card was without power for a moment.
#[cfg(feature = "try")]
pub fn forget() {
    for at in [0x10, 0x18, 0x20] {
        unsafe { ((PLAY.get().1 + at) as *mut u32).write_volatile(0) };
    }
}

pub fn played(at: usize) -> u32 {
    let (registers, card, out) = PLAY.get();
    let has_line = !*out && registers[0x9210 / 4] & 3 == 0;
    match at - PLAYED {
        0x4068 => 0x80 | if has_line { 0x30 } else { 0 },
        at @ SETTINGS..0x9000 => {
            assert!(has_line, "a card is asked without a line");
            if registers[0x9000 / 4] == 1 << 20 { unsafe { ((*card + at - SETTINGS) as *const u32).read_volatile() } } else { !0 }
        }
        at => registers[at / 4],
    }
}

pub fn play(at: usize, x: u32) {
    let (registers, card, out) = PLAY.get();
    match at - PLAYED {
        at @ SETTINGS..0x9000 => {
            assert!(!*out && registers[0x9210 / 4] & 3 == 0 && registers[0x9000 / 4] == 1 << 20, "a card is told something without a line");
            unsafe { ((*card + at - SETTINGS) as *mut u32).write_volatile(x) }
        }
        at => registers[at / 4] = x,
    }
}

/// A card that takes its time, as real ones do and the emulator's does not: so many nanoseconds for a request, and so many
/// more for each page of it. Without that a whole round would happen in one visit to the kernel.
pub static SLOW: Cell<(u64, u64)> = Cell::new((20_000, 0));

pub fn card_takes(pages: usize) -> u64 {
    let (each, page) = *SLOW.get();
    each + page * pages as u64
}
