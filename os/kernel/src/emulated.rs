//! No emulator plays the card slot of a Raspberry Pi as it is: QEMU's Pi 4 has it without a card and without its way to
//! memory. The same controller can be had on the PCI bus of QEMU's "virt" machine, so the driver is tried there. This
//! finds it; it is in no kernel that serves a home.
use crate::memory;
use crate::tree::{Card, Machine};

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
        if read(8) >> 16 != 0x0805 {
            continue;
        }
        write(0x10, ROOM as u32);
        write(4, 0b110); // it answers there, and reads and writes memory by itself
        m.card = Some(Card { at: ROOM, more: None, line: 35 + slot % 4, clock: None, reach: 0..1 << 32, shift: 0 });
    }
}
