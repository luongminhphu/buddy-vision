//! The processors: starting them, waking one another, the timer, and the lock that lets one at a time into the kernel.
//! shortcut: one lock for the whole kernel. Programs themselves run side by side; split it when a measurement says so.
use crate::{Ask, KOFF, ask, cable, disk, lent, memory, ns, program::Cell, read_reg, since_start, tree::Machine};
use core::fmt;
use core::arch::asm;
use core::sync::atomic::{AtomicU32, AtomicUsize, Ordering::*};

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

/// How long this visit takes so far, in ns.
pub fn visited() -> u64 {
    ns(read_reg!("cntvct_el0") - VISIT.get().since)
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

/// The interrupt controller (GIC version 2): its shared part and each processor's own.
static CONTROLLER: Cell<(usize, usize)> = Cell::new((0, 0));
const TIMER: u32 = 27; // on every board with this controller

/// What the controller calls each processor, as one bit. It need not count them as we do.
static CALLED: Cell<[u32; MOST]> = Cell::new([1, 2, 4, 8]);

pub fn start(m: &Machine) {
    assert!(m.interrupts[0] != 0, "no interrupt controller that this kernel knows");
    let shared = memory::device(m.interrupts[0], 0x1000);
    *CONTROLLER.get() = (shared, memory::device(m.interrupts[1], 0x2000));
    for each in 1..32 {
        write(shared + 0x180 + each * 4, !0); // no device has a driver yet: one left on would call without end
    }
}

fn write(at: usize, x: u32) {
    unsafe { (at as *mut u32).write_volatile(x) }
}

/// Each processor calls this for itself.
pub fn hear() {
    let (shared, own) = *CONTROLLER.get();
    let called = unsafe { ((shared + 0x800) as *const u32).read_volatile() } & 0xff;
    if called != 0 {
        CALLED.get()[number()] = called; // a machine with one processor says nothing
    }
    write(shared, 1);
    // The timer and calls from the others: all as urgent as one another, and switched on.
    for four in [0, 4, 8, 12, TIMER as usize & !3] {
        write(shared + 0x400 + four, 0xa0a0_a0a0);
    }
    write(shared + 0x180, !0xffff); // this processor's own lines, which start() does not reach: none but the timer has a driver
    write(shared + 0x100, 1 << TIMER | 0xffff);
    write(own + 4, 0xff);
    write(own, 1);
}

/// Takes note of every interrupt that waits. What it means is found out by looking at the clock and the queue.
pub fn heard() {
    let own = CONTROLLER.get().1;
    loop {
        let which = unsafe { ((own + 0xc) as *const u32).read_volatile() };
        if which & 0x3ff >= 1020 {
            return;
        }
        if which & 0x3ff == TIMER {
            timer(u64::MAX, u64::MAX);
        } else if which & 0x3ff >= 32 {
            disk::heard();
            cable::heard(which as usize & 0x3ff);
            lent::heard(which as usize & 0x3ff);
        }
        write(own + 0x10, which);
    }
}

/// A device may call from now on, by its line, which it holds until somebody looks. One processor hears it, the first.
pub fn listen(line: usize) {
    listen_as(line, 0);
}

/// The same for a line that is not held: each call counts by itself.
pub fn listen_once(line: usize) {
    listen_as(line, 2);
}

fn listen_as(line: usize, how: u32) {
    let shared = CONTROLLER.get().0;
    let (byte, bits) = (line & 3, |at: usize| unsafe { ((shared + at) as *const u32).read_volatile() });
    let at = 0xc00 + line / 16 * 4;
    write(shared + at, bits(at) & !(2 << (line % 16 * 2)) | how << (line % 16 * 2));
    for (at, x) in [(0x400, 0xa0), (0x800, CALLED.get()[0] & 0xff)] {
        let at = at + (line & !3);
        write(shared + at, bits(at) & !(0xff << (byte * 8)) | x << (byte * 8));
    }
    listen_again(line);
}

/// After quiet().
pub fn listen_again(line: usize) {
    write(CONTROLLER.get().0 + 0x100 + line / 32 * 4, 1 << (line % 32));
}

pub fn quiet(line: usize) {
    write(CONTROLLER.get().0 + 0x180 + line / 32 * 4, 1 << (line % 32));
}

/// Makes another processor enter the kernel.
pub fn nudge(cpu: usize) {
    unsafe { asm!("dsb ishst") };
    write(CONTROLLER.get().0 + 0xf00, CALLED.get()[cpu] << 16);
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
    static _others: [[u32; 2]; MOST - 1];
}

/// The processor that is expected now. It answers with 0.
static EXPECTED: AtomicUsize = AtomicUsize::new(0);

/// Starts the others, and says how many there are in all. The caller holds the lock,
/// which they wait for. One that does not come within a while stays out for good, and no more are started: should it
/// come after all, it stands on the stack of its number.
pub fn start_others(m: &Machine) -> usize {
    let me = {
        let x = read_reg!("mpidr_el1");
        x & 0xff_ffff | x >> 32 << 32 // without the bits that are no part of the number
    };
    let mut count = 1;
    for other in m.cpus.iter().filter(|c| c.number != me) {
        if count == MOST {
            break;
        }
        let entry = memory::place(unsafe { &_others[count - 1] });
        EXPECTED.store(count, Release);
        if let Some(at) = other.waits_at {
            // It looks at that place with its cache off, and sleeps in between.
            let at = at + KOFF;
            unsafe {
                (at as *mut usize).write_volatile(entry);
                asm!("dc cvac, {}", "dsb sy", "sev", in(reg) at);
            }
        } else if m.ask == Ask::Nobody || ask([0xc400_0003, other.number, entry, 0]) != 0 {
            continue;
        }
        let since = since_start();
        while EXPECTED.load(Acquire) != 0 && since_start() - since < 100_000_000 {}
        if EXPECTED.compare_exchange(count, 0, AcqRel, Acquire).is_ok() {
            break;
        }
        count += 1;
    }
    VISIT.get().since = read_reg!("cntvct_el0"); // the wait was no visit of anyone
    count
}

/// Another processor has come. When nobody expects it any more, it goes no further.
pub fn here(n: usize) {
    while EXPECTED.compare_exchange(n, 0, AcqRel, Acquire).is_err() {
        unsafe { asm!("msr daifset, #0xf", "wfe") };
    }
}
