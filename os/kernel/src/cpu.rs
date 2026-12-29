//! The processors: starting them, waking one another, the timer, and the lock that lets one at a time into the kernel.
//! shortcut: one lock for the whole kernel. Programs themselves run side by side; split it when a measurement says so.
use crate::{KOFF, ns, program::Cell, read_reg, since_start};
use core::fmt;
use core::arch::asm;
use core::sync::atomic::{AtomicU32, Ordering::*};

pub const MOST: usize = 4;

static NEXT: AtomicU32 = AtomicU32::new(0);
static NOW: AtomicU32 = AtomicU32::new(0);

/// The longest visit to the kernel so far, in ticks, and what it was for: the number of a call, or 0. Everyone else waits
/// that long at worst, so this number says when one lock is no longer enough.
pub struct Visit {
    since: usize,
    call: usize,
    pub longest: (usize, usize),
}

pub static VISIT: Cell<Visit> = Cell::new(Visit { since: 0, call: 0, longest: (0, 0) });

/// The visit is for this call.
pub fn visit_for(call: usize) {
    VISIT.get().call = call;
}

impl fmt::Display for Visit {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        write!(f, "call {} for {} us", self.call, ns(read_reg!("cntvct_el0").saturating_sub(self.since)) / 1000)
    }
}

/// A processor that waits this long for the kernel, in ns, takes it that the one inside will never leave.
const STUCK: u64 = 5_000_000_000;

pub fn lock() {
    let mine = NEXT.fetch_add(1, Relaxed);
    let mut since = None;
    loop {
        // This way of reading makes the processor watch the place: a change of it is the event that ends the wait. So
        // the one that leaves needs not tell the others, which would cost it more than all else it does to leave.
        let now: u32;
        unsafe { asm!("ldaxr {:w}, [{}]", out(reg) now, in(reg) NOW.as_ptr()) };
        if now == mine {
            break;
        }
        unsafe { asm!("wfe") };
        let now = since_start();
        if now - *since.get_or_insert(now) > STUCK {
            panic!("the kernel is stuck");
        }
    }
    let v = VISIT.get();
    (v.since, v.call) = (read_reg!("cntvct_el0"), 0);
}

pub fn unlock() {
    let v = VISIT.get();
    let ticks = read_reg!("cntvct_el0") - v.since;
    if ticks > v.longest.0 {
        v.longest = (ticks, v.call);
    }
    NOW.store(NOW.load(Relaxed).wrapping_add(1), Release);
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
            timer(u64::MAX, u64::MAX);
        }
        write(OWN + 0x10, which);
    }
}

/// Makes another processor enter the kernel.
pub fn nudge(cpu: usize) {
    unsafe { asm!("dsb ishst") };
    write(SHARED + 0xf00, 1 << (16 + cpu));
}

/// For when each processor has asked for an interrupt.
static ASKED: Cell<[u64; MOST]> = Cell::new([u64::MAX - 1; MOST]);

/// An interrupt for this processor's own purpose, and one for what everybody waits for, in nanoseconds since the start.
/// The second only when no other processor comes in by then, or each time that passes would interrupt all of them.
pub fn timer(own: u64, all: u64) {
    let (asked, me) = (ASKED.get(), number());
    let another = (0..MOST).any(|c| c != me && asked[c] <= all);
    let at = if another { own } else { own.min(all) };
    // Most ways out of the kernel ask for the same as the last one.
    if core::mem::replace(&mut asked[me], at) == at {
        return;
    }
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
