//! The kernel of Buddy OS. It starts the machine, gives programs their memory, files,
//! clock and turns on the processors, and speaks the part of
//! Linux's language for ARM that Buddy Vision's programs use, so that they run unchanged.
#![no_std]
#![no_main]

use core::arch::{asm, global_asm};
use core::fmt::{self, Write};
use core::panic::PanicInfo;

mod calls;
mod cpu;
mod files;
mod memory;
mod program;
mod random;
mod things;
mod tree;
mod turns;

global_asm!(include_str!("boot.s"));

/// Physical memory appears at this distance.
pub const KOFF: usize = 0xffff_ff80_0000_0000;

const UART: usize = KOFF + 0x900_0000; // shortcut: where QEMU has them, read the device tree before a Raspberry Pi
const CLOCK: usize = KOFF + 0x901_0000;

pub struct Console;

impl Console {
    pub fn put(&self, bytes: &[u8]) {
        for &b in bytes {
            // The serial port takes a byte when bit 5 of its flags is clear.
            unsafe {
                while ((UART + 0x18) as *const u32).read_volatile() & 1 << 5 != 0 {}
                (UART as *mut u32).write_volatile(b as u32);
            }
        }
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
    // One multiplication: this is asked several times on every way through the kernel, and a division of 128 bits is
    // a loop in software. The factor is a hair too small, by less than a second in a thousand years.
    (read_reg!("cntvct_el0") as u128 * *PER_TICK.get() as u128 >> 32) as u64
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
    unsafe { asm!("hvc #0", in("x0") 0x8400_0008u64, options(noreturn)) }
}

#[panic_handler]
fn panic(info: &PanicInfo) -> ! {
    say!("the kernel stops: {info}");
    power_off()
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
    random::seed(machine.seed);
    files::start(machine.files.clone());
    random::check();
    things::start();
    turns::start(machine.command);
    let count = cpu::start_others();
    turns::all().cpu_count = count;
    memory::leave();
    say!("{count} processors are ready");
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
