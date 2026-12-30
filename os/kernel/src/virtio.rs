//! The network card of QEMU's "virt" machine (virtio over mapped registers, version 2), so that the network is tried there
//! under everything that Linux can do to it. It is in no kernel that serves a home.
use crate::{KOFF, memory};
use core::arch::asm;
use core::sync::atomic::{Ordering::*, fence};
use net::{Coming, FRAME, Going};

const FIRST: usize = 0x0a00_0000;
const EACH: usize = 0x200;
const LINE: usize = 48;
const SIZE: usize = 256; // of a ring
const ROOM: usize = 2048; // of a buffer
const HEAD: usize = 12;

#[derive(Clone, Copy)]
struct Ring {
    at: usize, // the registers
    which: usize,
    memory: usize, // descriptors, then what we offer, then what it has done, a page each; then the buffers
    seen: u16,
}

impl Ring {
    fn write<T>(&self, at: usize, x: T) {
        unsafe { ((self.memory + KOFF + at) as *mut T).write_volatile(x) };
    }

    fn read<T>(&self, at: usize) -> T {
        unsafe { ((self.memory + KOFF + at) as *const T).read_volatile() }
    }

    fn start(at: usize, which: usize) -> Option<Ring> {
        let memory = memory::reachable(3 * 4096 + SIZE * ROOM, &(0..1 << 40))?;
        let ring = Ring { at, which, memory, seen: 0 };
        let set = |to: usize, x: usize| unsafe { ((at + to) as *mut u32).write_volatile(x as u32) };
        ring.bytes(0, 3 * 4096).fill(0);
        set(0x30, which);
        set(0x38, SIZE);
        for (to, page) in [(0x80, 0), (0x90, 1), (0xa0, 2)] {
            set(to, memory + page * 4096);
            set(to + 4, (memory + page * 4096) >> 32);
        }
        for i in 0..SIZE {
            ring.write(i * 16, ring.buffer(i) as u64);
            ring.write(i * 16 + 8, ROOM as u32);
            ring.write(i * 16 + 12, if which == 0 { 2u16 } else { 0 }); // it writes there, or reads
        }
        set(0x44, 1);
        Some(ring)
    }

    fn buffer(&self, i: usize) -> usize {
        self.memory + 3 * 4096 + i * ROOM
    }

    fn bytes(&self, at: usize, size: usize) -> &'static mut [u8] {
        unsafe { core::slice::from_raw_parts_mut((self.memory + KOFF + at) as *mut u8, size) }
    }

    /// Hands a buffer to the card.
    fn offer(&self, i: usize) {
        let n: u16 = self.read(4096 + 2);
        self.write(4096 + 4 + n as usize % SIZE * 2, i as u16);
        fence(Release);
        self.write(4096 + 2, n.wrapping_add(1));
        unsafe { asm!("dsb ish") };
        if self.read::<u16>(2 * 4096) & 1 == 0 {
            unsafe { ((self.at + 0x50) as *mut u32).write_volatile(self.which as u32) };
        }
    }

    /// The next one that it is done with, and how much is in it.
    fn done(&self) -> Option<(usize, usize)> {
        if self.read::<u16>(2 * 4096 + 2) == self.seen {
            return None;
        }
        fence(Acquire);
        let at = 2 * 4096 + 4 + self.seen as usize % SIZE * 8;
        Some((self.read::<u32>(at) as usize, self.read::<u32>(at + 4) as usize))
    }
}

pub struct In(Ring);

pub struct Out {
    ring: Ring,
    free: [u8; SIZE],
    count: usize,
    empty: bool,
}

pub fn start() -> Option<(In, Out, [u8; 6], usize)> {
    let all = memory::device(FIRST, 32 * EACH);
    let slot = (0..32).find(|i| {
        let read = |x: usize| unsafe { ((all + i * EACH + x) as *const u32).read_volatile() };
        (read(0), read(4), read(8)) == (0x7472_6976, 2, 1)
    })?;
    let at = all + slot * EACH;
    let set = |to: usize, x: u32| unsafe { ((at + to) as *mut u32).write_volatile(x) };
    set(0x70, 0);
    set(0x70, 3); // seen, and there is a driver
    for (half, wanted) in [(0, 1 << 5 | 1 << 16), (1, 1)] { // its address, whether the cable is in, version 1
        set(0x24, half);
        set(0x20, wanted);
    }
    set(0x70, 11);
    let (coming, going) = (Ring::start(at, 0)?, Ring::start(at, 1)?);
    going.write(4096, 1u16); // no interrupt for what has gone out
    set(0x70, 15);
    (0..SIZE).for_each(|i| coming.offer(i));
    let me = core::array::from_fn(|i| unsafe { ((at + 0x100 + i) as *const u8).read_volatile() });
    Some((In(coming), Out { ring: going, free: core::array::from_fn(|i| i as u8), count: SIZE, empty: false }, me, LINE + slot))
}

impl In {
    pub fn heard(&self) {
        unsafe { ((self.0.at + 0x64) as *mut u32).write_volatile(((self.0.at + 0x60) as *const u32).read_volatile()) };
    }

    pub fn up(&self) -> bool {
        unsafe { ((self.0.at + 0x106) as *const u16).read_volatile() & 1 != 0 }
    }
}

impl Coming for In {
    fn frame(&mut self) -> Option<&[u8]> {
        let (i, size) = self.0.done()?;
        Some(&self.0.bytes(self.0.buffer(i) - self.0.memory, size.clamp(HEAD, ROOM))[HEAD..])
    }

    fn seen(&mut self) {
        let (i, _) = self.0.done().unwrap();
        self.0.seen = self.0.seen.wrapping_add(1);
        self.0.offer(i);
    }
}

impl Going for Out {
    fn room(&mut self) -> Option<&mut [u8]> {
        // Only when none is left: the one that was shown last has to stay the next.
        while self.empty && let Some((i, _)) = self.ring.done() {
            self.ring.seen = self.ring.seen.wrapping_add(1);
            self.free[self.count] = i as u8;
            self.count += 1;
        }
        self.empty = self.count == 0;
        let i = self.free[self.count.checked_sub(1)?] as usize;
        Some(&mut self.ring.bytes(self.ring.buffer(i) - self.ring.memory, HEAD + FRAME)[HEAD..])
    }

    fn send(&mut self, size: usize) {
        self.count -= 1;
        self.empty = self.count == 0;
        let i = self.free[self.count] as usize;
        self.ring.bytes(self.ring.buffer(i) - self.ring.memory, HEAD).fill(0);
        self.ring.write(i * 16 + 8, (HEAD + size) as u32);
        self.ring.offer(i);
    }
}
