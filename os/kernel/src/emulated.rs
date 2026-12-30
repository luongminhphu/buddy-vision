//! No emulator plays the card slot of a Raspberry Pi as it is: QEMU's Pi 4 has it without a card and without its way to
//! memory. The same controller can be had on the PCI bus of QEMU's "virt" machine, so the driver is tried there. This
//! finds it; it is in no kernel that serves a home.
use crate::memory;
use crate::program::Cell;
use crate::tree::{Card, Machine, Slot};

const BUS: usize = 0x3f00_0000; // with highmem-ecam=off
const ROOM: usize = 0x1000_0000;
/// The one kind of card that a program of ours can drive.
const HAILO_8: u32 = 0x2864_1e60;

pub fn find(m: &mut Machine) {
    if m.watchdog.is_some() {
        return; // a Raspberry Pi
    }
    let bus = memory::device(BUS, 1 << 20);
    for slot in 0..32 {
        let at = bus + (slot << 15);
        let read = |x: usize| unsafe { ((at + x) as *const u32).read_volatile() };
        let write = |x: usize, value: u32| unsafe { ((at + x) as *mut u32).write_volatile(value) };
        if read(0) == HAILO_8 {
            m.slot = Some(open(at));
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

/// The stand-in for the AI chip. Its windows are opened behind that of the card, and its calls go through the frame that
/// makes a write to it an interrupt (GICv2m).
fn open(settings: usize) -> Slot {
    let read = |x: usize| unsafe { ((settings + x) as *const u32).read_volatile() };
    let write = |x: usize, value: u32| unsafe { ((settings + x) as *mut u32).write_volatile(value) };
    let mut windows = [const { 0..0 }; 6];
    let (mut free, mut i) = (ROOM + (1 << 20), 0);
    while i < 6 {
        let at = 0x10 + i * 4;
        write(at, !0);
        let said = read(at);
        let size = (!(said & !15)).wrapping_add(1) as usize;
        if size > 0 {
            free = free.next_multiple_of(size.max(memory::PAGE));
            windows[i] = free..free + size;
            write(at, free as u32);
            free += size;
        }
        if said & 6 == 4 {
            i += 1;
            write(0x10 + i * 4, 0); // the upper half
        }
        i += 1;
    }
    const FRAME: usize = 0x0802_0000;
    let line = unsafe { ((memory::device(FRAME, 0x1000) + 8) as *const u32).read_volatile() } as usize >> 16 & 0x3ff;
    // The kernel that is there to be broken also takes the longer way, as if the card did not see the caches.
    Slot { settings, windows, line, bell: (FRAME + 0x40, line), reach: 0..1 << 32, shift: 0, together: !cfg!(feature = "try") }
}

/// A card that takes its time, as real ones do and the emulator's does not: so many nanoseconds for a request, and so many
/// more for each page of it. Without that a whole round would happen in one visit to the kernel.
pub static SLOW: Cell<(u64, u64)> = Cell::new((20_000, 0));

pub fn card_takes(pages: usize) -> u64 {
    let (each, page) = *SLOW.get();
    each + page * pages as u64
}
