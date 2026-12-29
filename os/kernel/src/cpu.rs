//! The processors: starting them, waking one another, the timer, and the lock that lets one at a time into the kernel.
//! shortcut: one lock for the whole kernel. Programs themselves run side by side; split it when a measurement says so.
use crate::{KOFF, read_reg};
use core::arch::asm;
use core::sync::atomic::{AtomicU32, Ordering::*};

pub const MOST: usize = 4;

static NEXT: AtomicU32 = AtomicU32::new(0);
static NOW: AtomicU32 = AtomicU32::new(0);

pub fn lock() {
    let mine = NEXT.fetch_add(1, Relaxed);
    while NOW.load(Acquire) != mine {
        unsafe { asm!("wfe") };
    }
}

pub fn unlock() {
    NOW.store(NOW.load(Relaxed).wrapping_add(1), Release);
    unsafe { asm!("dsb ishst", "sev") };
}

pub fn number() -> usize {
    read_reg!("tpidr_el1")
}

// The interrupt controller (GIC version 2). shortcut: where QEMU has it, read the device tree before a Raspberry Pi
const SHARED: usize = KOFF + 0x800_0000;
const OWN: usize = KOFF + 0x801_0000;
const TIMER: u32 = 27;

fn write(at: usize, x: u32) {
    unsafe { (at as *mut u32).write_volatile(x) }
}

/// Each processor calls this for itself.
pub fn hear() {
    write(SHARED, 1);
    write(SHARED + 0x100, 1 << TIMER | 0xffff); // the timer and calls from the others
    write(OWN + 4, 0xff);
    write(OWN, 1);
}

/// Takes note of every interrupt that waits. What it means is found out by looking at the clock and the queue.
pub fn heard() {
    loop {
        let which = unsafe { ((OWN + 0xc) as *const u32).read_volatile() };
        if which & 0x3ff >= 1020 {
            return;
        }
        if which & 0x3ff == TIMER {
            timer(u64::MAX);
        }
        write(OWN + 0x10, which);
    }
}

/// Makes another processor enter the kernel.
pub fn nudge(cpu: usize) {
    unsafe { asm!("dsb ishst") };
    write(SHARED + 0xf00, 1 << (16 + cpu));
}

/// An interrupt at this time, in nanoseconds since the start.
pub fn timer(at: u64) {
    let on = at != u64::MAX;
    // From now on, not from the start: so a rounding error cannot grow with the time the machine has run.
    let count = read_reg!("cntvct_el0") as u64 + crate::ticks(at.saturating_sub(crate::since_start()));
    unsafe {
        if on {
            asm!("msr cntv_cval_el0, {}", in(reg) count);
        }
        asm!("msr cntv_ctl_el0, {}", "isb", in(reg) on as u64);
    }
}

unsafe extern "C" {
    static _second: u8;
}

/// Starts the others, and says how many there are in all. They wait for the lock.
pub fn start_others() -> usize {
    let entry = &raw const _second as usize - KOFF;
    for n in 1..MOST {
        let mut answer = 0xc400_0003usize; // PSCI: switch a processor on
        unsafe { asm!("hvc #0", inout("x0") answer, in("x1") n, in("x2") entry, in("x3") n) };
        if answer != 0 {
            return n;
        }
    }
    MOST
}
