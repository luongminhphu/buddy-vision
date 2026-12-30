//! The kernel of Buddy OS. It starts the machine, gives programs their memory, files,
//! clock and turns on the processors, and speaks the part of
//! Linux's language for ARM that Buddy Vision's programs use, so that they run unchanged.
#![no_std]
#![no_main]

use core::arch::{asm, global_asm};
use core::fmt::{self, Write};
use tree::{Ask, Port};

mod cable;
mod calls;
mod card;
mod cpu;
mod disk;
#[cfg(feature = "emulated")]
mod emulated;
mod fall;
mod files;
mod gem;
mod genet;
mod health;
mod lent;
mod memory;
mod phy;
mod program;
mod random;
mod rp1;
mod slot;
mod sockets;
mod things;
mod tree;
#[cfg(feature = "try")]
mod trying;
mod turns;
#[cfg(feature = "emulated")]
mod virtio;

#[cfg(not(feature = "try"))]
global_asm!(concat!(".equ TRYING, 0\n", include_str!("boot.s")));
#[cfg(feature = "try")]
global_asm!(concat!(".equ TRYING, 1\n", include_str!("boot.s")));

/// Physical memory appears at this distance.
pub const KOFF: usize = 0xffff_ff80_0000_0000;

/// The serial port, where the kernel sees it. Its speed is set by whoever started the kernel.
static PORT: program::Cell<Option<Port>> = program::Cell::new(None);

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
    /// Whether the port took a byte. Without a port everything is taken, and lost.
    fn out(&self, b: u8) -> bool {
        let (at, flags, full) = match *PORT.get() {
            Some(Port::Pl011(at)) => (at, at + 0x18, 1 << 5),
            Some(Port::Mini(at)) => (at, at + 0x14, 0), // there the bit says that it is not full
            None => return true,
        };
        unsafe {
            if (flags as *const u32).read_volatile() & 1 << 5 == full {
                return false;
            }
            (at as *mut u32).write_volatile(b as u32);
        }
        true
    }

    /// Hands the port what it takes now. True when something still waits: then the scheduler comes back soon.
    /// shortcut: fed by the clock, not by the port's own interrupt, which every board has elsewhere
    pub fn flow(&self) -> bool {
        let w = WAITING.get();
        // At most as many at a time as a real port holds: an emulated one is never full.
        for _ in 0..16 {
            if w.size == 0 || !self.out(w.bytes[w.from % WAITING_SIZE]) {
                break;
            }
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

    /// Waits until everything has gone out, but not for ever: a port that takes nothing is not asked again.
    pub fn all_out(&self) {
        let since = since_start();
        while self.flow() {
            if since_start() - since > 3_000_000_000 {
                *PORT.get() = None;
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
/// The network says it better, see set_date.
pub fn date() -> u64 {
    *STARTED.get() + since_start()
}

static STARTED: program::Cell<u64> = program::Cell::new(0);

/// Others in the network say what time it was at a moment of ours. A difference that is no longer than the way to them is
/// left alone, or the clock would go back and forth.
pub fn set_date(date: u64, at: u64) {
    let started = date.saturating_sub(at);
    let old = core::mem::replace(STARTED.get(), started);
    if old.abs_diff(started) < 5_000_000 {
        *STARTED.get() = old;
        return;
    }
    unsafe { SHARED_STARTED = started };
    say!("the clock is set: it was {} ms off", old.abs_diff(started) / 1_000_000);
}

pub fn power_off() -> ! {
    disk::finish();
    Console.all_out();
    finish(true)
}

static ASK: program::Cell<Ask> = program::Cell::new(Ask::Nobody);
static WATCHDOG: program::Cell<Option<usize>> = program::Cell::new(None);

/// Asks the machine's own software (PSCI) for something. Its answer is 0 when it did it.
pub fn ask(what: [usize; 4]) -> usize {
    let [mut x0, x1, x2, x3] = what;
    unsafe {
        match *ASK.get() {
            Ask::Hvc => asm!("hvc #0", inout("x0") x0, in("x1") x1, in("x2") x2, in("x3") x3, clobber_abi("C")),
            Ask::Smc => asm!("smc #0", inout("x0") x0, in("x1") x1, in("x2") x2, in("x3") x3, clobber_abi("C")),
            Ask::Nobody => return !0,
        }
    }
    x0
}

/// Switches the machine off, or lets it start again.
fn finish(off: bool) -> ! {
    ask([if off { 0x8400_0008 } else { 0x8400_0009 }, 0, 0, 0]);
    if let Some(at) = *WATCHDOG.get() {
        // A Raspberry Pi 4 has no such software, but a watchdog that bites after 10 of its ticks, of 15 us each.
        let (whole, state, time) = ((at + 0x1c) as *mut u32, (at + 0x20) as *mut u32, (at + 0x24) as *mut u32);
        const KEY: u32 = 0x5a00_0000; // or it takes no notice
        unsafe {
            if off {
                state.write_volatile(state.read_volatile() | KEY | 0x555); // what starts next is told to stay off
            }
            time.write_volatile(KEY | 10);
            whole.write_volatile(whole.read_volatile() & 0xff_ffcf | KEY | 0x20);
        }
    }
    loop {
        unsafe { asm!("wfe") };
    }
}

#[unsafe(no_mangle)]
extern "C" fn main(tree: usize, loaded: usize) -> ! {
    let rate = read_reg!("cntfrq_el0") as u128;
    (*PER_TICK.get(), *PER_NS.get()) = (((1_000_000_000 << 32) / rate) as u64, ((rate << 32) / 1_000_000_000) as u64);
    // boot.s shows at most 4 MB from there on.
    let head = unsafe { core::slice::from_raw_parts((tree + KOFF) as *const u8, 8) };
    let size = u32::from_be_bytes(head[4..].try_into().unwrap()) as usize;
    assert!(head[..4] == [0xd0, 0x0d, 0xfe, 0xed] && size <= 1 << 21, "no device tree");
    let mut machine = tree::read(unsafe { core::slice::from_raw_parts(head.as_ptr(), size) }, tree);
    *ASK.get() = machine.ask;
    memory::start(&machine, loaded);
    *PORT.get() = machine.port.map(|p| match p {
        Port::Pl011(at) => Port::Pl011(memory::device(at, 0x1000)),
        Port::Mini(at) => Port::Mini(memory::device(at, 0x40)),
    });
    *WATCHDOG.get() = machine.watchdog.map(|at| memory::device(at, 0x1000));
    if let Some(at) = machine.clock {
        let seconds = unsafe { (memory::device(at, 0x1000) as *const u32).read_volatile() as u64 };
        *STARTED.get() = seconds * 1_000_000_000 - since_start();
    } // shortcut: without that clock it is 1970, as on a Raspberry Pi until the network says better
    unsafe { (SHARED_STARTED, SHARED_PER_TICK) = (*STARTED.get(), *PER_TICK.get()) };
    let size: usize = machine.memory.iter().map(|r| r.len()).sum();
    say!("Buddy OS, {} MB of memory, {} MB free", size >> 20, memory::left() >> 20);
    fall::tell();
    random::seed(machine.seed, machine.random.map(|at| memory::device(at, 0x28)));
    files::start(machine.files.clone());
    random::check();
    things::start();
    cpu::start(&machine);
    #[cfg(feature = "emulated")]
    emulated::find(&mut machine);
    health::start(&machine, size);
    disk::start(&machine, size);
    cable::start(&machine, size);
    lent::start(&mut machine);
    turns::start(machine.command);
    cpu::lock(); // the others are in the kernel from here on
    let count = cpu::start_others(&machine);
    turns::all().cpu_count = count;
    memory::leave();
    say!("{count} processors are ready");
    cpu::unlock();
    unsafe { begin() }
}

#[unsafe(no_mangle)]
extern "C" fn second(n: usize) -> ! {
    memory::join();
    cpu::here(n);
    unsafe { begin() }
}

unsafe extern "C" {
    fn begin() -> !;
    static mut SHARED_STARTED: u64; // the page in boot.s where programs read the clock themselves
    static mut SHARED_PER_TICK: u64;
}
