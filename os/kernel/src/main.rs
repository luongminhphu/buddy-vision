//! The kernel of Buddy OS. It starts the machine, gives programs their memory, files,
//! clock and turns on the processors, and speaks the part of
//! Linux's language for ARM that Buddy Vision's programs use, so that they run unchanged.
#![no_std]
#![no_main]

use core::arch::{asm, global_asm};
use core::fmt::{self, Write};

mod calls;
mod cpu;
mod fall;
mod files;
mod memory;
mod program;
mod random;
mod things;
mod tree;
#[cfg(feature = "try")]
mod trying;
mod turns;

global_asm!(include_str!("boot.s"));

/// Physical memory appears at this distance.
pub const KOFF: usize = 0xffff_ff80_0000_0000;

const UART: usize = KOFF + 0x900_0000; // shortcut: where QEMU has them, read the device tree before a Raspberry Pi
const CLOCK: usize = KOFF + 0x901_0000;

pub struct Console;

/// What waits for the serial port, as a ring. The port takes some 11 bytes in a millisecond, and nobody may wait for it
/// inside the kernel: every other program would stand still for as long.
struct Waiting {
    bytes: [u8; WAITING_SIZE],
    from: usize,
    size: usize,
    refused: bool, // a program found not enough room and waits for some
}

const WAITING_SIZE: usize = 1 << 14;
static WAITING: program::Cell<Waiting> = program::Cell::new(Waiting { bytes: [0; WAITING_SIZE], from: 0, size: 0, refused: false });

impl Console {
    fn full(&self) -> bool {
        // The serial port takes a byte when bit 5 of its flags is clear.
        unsafe { ((UART + 0x18) as *const u32).read_volatile() & 1 << 5 != 0 }
    }

    fn out(&self, b: u8) {
        unsafe { (UART as *mut u32).write_volatile(b as u32) }
    }

    /// Hands the port what it takes now. True when something still waits: then the scheduler comes back soon.
    /// shortcut: fed by the clock, not by the port's own interrupt, which every board has elsewhere
    pub fn flow(&self) -> bool {
        let w = WAITING.get();
        // At most as many at a time as a real port holds: an emulated one is never full.
        for _ in 0..16 {
            if w.size == 0 || self.full() {
                break;
            }
            self.out(w.bytes[w.from % WAITING_SIZE]);
            (w.from, w.size) = (w.from.wrapping_add(1), w.size - 1);
        }
        w.size > 0
    }

    /// Takes in what there is room for and says how much. It goes out on the way out of the kernel and
    /// later, never here: a program that writes much would find new room again and again, and stay.
    pub fn later(&self, bytes: &[u8]) -> usize {
        let w = WAITING.get();
        let n = bytes.len().min(WAITING_SIZE - w.size);
        for &b in &bytes[..n] {
            w.bytes[w.from.wrapping_add(w.size) % WAITING_SIZE] = b;
            w.size += 1;
        }
        w.refused |= n < bytes.len();
        n
    }

    /// True once, when a program was refused and half of the ring is free again.
    pub fn room_again(&self) -> bool {
        let w = WAITING.get();
        w.refused && w.size <= WAITING_SIZE / 2 && core::mem::take(&mut w.refused)
    }

    /// The kernel's own words. They are never lost: when there is no room, the port is waited for.
    pub fn put(&self, bytes: &[u8]) {
        let n = self.later(bytes);
        if n < bytes.len() {
            self.all_out();
            self.later(&bytes[n..]);
        }
    }

    /// Waits until everything has gone out, but not for ever: a port that takes nothing must not keep the machine from
    /// starting again.
    pub fn all_out(&self) {
        let since = since_start();
        while self.flow() && since_start() - since < 3_000_000_000 {}
    }
}

impl Write for Console {
    fn write_str(&mut self, s: &str) -> fmt::Result {
        self.put(s.as_bytes());
        Ok(())
    }
}

#[macro_export]
macro_rules! say {
    ($($x:tt)*) => {{
        use core::fmt::Write;
        let us = $crate::since_start() / 1000;
        let _ = writeln!($crate::Console, "[buddy] {}.{:03} ms {}", us / 1000, us % 1000, format_args!($($x)*));
    }};
}

#[macro_export]
macro_rules! read_reg {
    ($name:literal) => {{
        let x: usize;
        unsafe { core::arch::asm!(concat!("mrs {}, ", $name), out(reg) x) };
        x
    }};
}

/// Nanoseconds since the machine was switched on.
pub fn since_start() -> u64 {
    ns(read_reg!("cntvct_el0"))
}

pub fn ns(ticks: usize) -> u64 {
    // One multiplication: this is asked several times on every way through the kernel, and a division of 128 bits is
    // a loop in software. The factor is a hair too small, by less than a second in a thousand years.
    (ticks as u128 * *PER_TICK.get() as u128 >> 32) as u64
}

/// Nanoseconds for each tick of the machine's counter, and ticks for each nanosecond, both times 2^32. Set before the
/// first question.
static PER_TICK: program::Cell<u64> = program::Cell::new(0);
static PER_NS: program::Cell<u64> = program::Cell::new(0);

/// The ticks that pass in so many nanoseconds. A hair too few for a long time; whoever wakes early looks at the clock
/// and asks again.
pub fn ticks(ns: u64) -> u64 {
    (ns as u128 * *PER_NS.get() as u128 >> 32).min(1 << 62) as u64 + 1
}

/// Nanoseconds since 1970: the machine's own clock counts only seconds, so it is read once, at the start.
pub fn date() -> u64 {
    *STARTED.get() + since_start()
}

static STARTED: program::Cell<u64> = program::Cell::new(0);

pub fn power_off() -> ! {
    Console.all_out();
    finish(0x8400_0008)
}

/// Asks the machine's own software to switch off, or to start again.
fn finish(how: u64) -> ! {
    unsafe { asm!("hvc #0", in("x0") how, options(noreturn)) }
}

#[unsafe(no_mangle)]
extern "C" fn main(device_tree: usize) -> ! {
    let rate = read_reg!("cntfrq_el0") as u128;
    (*PER_TICK.get(), *PER_NS.get()) = (((1_000_000_000 << 32) / rate) as u64, ((rate << 32) / 1_000_000_000) as u64);
    let machine = tree::read(device_tree + KOFF);
    let seconds = unsafe { (CLOCK as *const u32).read_volatile() as u64 };
    *STARTED.get() = seconds * 1_000_000_000 - since_start();
    unsafe { (SHARED_STARTED, SHARED_PER_TICK) = (*STARTED.get(), *PER_TICK.get()) };
    say!("Buddy OS, {} MB of memory", machine.memory.len() >> 20);
    memory::start(&machine);
    fall::tell();
    random::seed(machine.seed);
    files::start(machine.files.clone());
    random::check();
    things::start();
    turns::start(machine.command);
    let count = cpu::start_others();
    cpu::lock(); // the others are in the kernel from here on
    turns::all().cpu_count = count;
    memory::leave();
    say!("{count} processors are ready");
    cpu::unlock();
    unsafe { begin() }
}

#[unsafe(no_mangle)]
extern "C" fn second() -> ! {
    memory::join();
    unsafe { begin() }
}

unsafe extern "C" {
    fn begin() -> !;
    static mut SHARED_STARTED: u64; // the page in boot.s where programs read the clock themselves
    static mut SHARED_PER_TICK: u64;
}
