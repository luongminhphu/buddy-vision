//! Ways to break the kernel on purpose, to see that it notices and starts again, or goes on. Only in the kernel that
//! os/try builds for itself (the feature "try"), never in one that serves a home.
use crate::{Console, program::Cell};
use core::fmt::Write;

/// One page in so many is refused, as if memory had run out; 0 is none. And how many were asked for.
static HUNGER: Cell<(usize, usize)> = Cell::new((0, 0));

pub fn refuses() -> bool {
    let (one_in, asked) = HUNGER.get();
    *asked = asked.wrapping_mul(0x5851_f42d_4c95_7f2d).wrapping_add(0x1405_7b7e_f767_814f);
    *one_in > 0 && (*asked >> 33) % *one_in == 0
}

/// So many times the card did not do what it did.
static CARD: Cell<usize> = Cell::new(0);

pub fn card_fails() -> bool {
    let left = core::mem::replace(CARD.get(), CARD.get().saturating_sub(1));
    left > 0
}

/// A memory error waits for this processor from now on. Only on a machine that has a level above the kernel.
fn error() {
    unsafe { core::arch::asm!("hvc #0", out("x9") _) };
}

/// How many of them came to a processor that slept.
pub static TAKEN: Cell<isize> = Cell::new(0);

static LATER: Cell<bool> = Cell::new(false);

/// This processor goes to sleep.
pub fn sleeps() {
    if core::mem::take(LATER.get()) {
        error();
    }
}

/// True on every 16th visit: a list that went wrong stays wrong.
pub fn now_and_then() -> bool {
    static VISITS: Cell<usize> = Cell::new(0);
    *VISITS.get() += 1;
    VISITS.get().is_multiple_of(16)
}

pub fn call(number: usize, x: usize) -> isize {
    match number {
        9000 => HUNGER.get().0 = x,
        9001 => loop {
            core::hint::spin_loop(); // never leaves the kernel
        },
        9002 => return deeper(x) as isize,
        9003 => panic!("on purpose"),
        9004 => unsafe { (&raw const VECTORS as *mut u32).write_volatile(0) }, // its own code
        9005 => return unsafe { (x as *const u32).read_volatile() } as isize,    // a program's memory, the wrong way
        9006 => {
            let _ = Console.write_str("");
            panic!("{}", Again) // a mistake while it tells of a mistake
        }
        9010 => return crate::turns::all().end_with_device() as isize, // as if a card had not answered
        9012 => error(),
        9015 => crate::emulated::forget(),
        9014 => return *TAKEN.get(),
        9013 => *LATER.get() = true,
        9011 => crate::emulated::pull(x != 0), // the card, out of its slot
        9007 => *CARD.get() = x,
        9008 => *crate::emulated::SLOW.get() = ((x >> 32) as u64 * 1000, (x & 0xffff_ffff) as u64 * 1000), // microseconds: a request << 32 | a page
        _ => {}
    }
    0
}

unsafe extern "C" {
    static VECTORS: u8;
}

struct Again;

impl core::fmt::Display for Again {
    fn fmt(&self, _: &mut core::fmt::Formatter) -> core::fmt::Result {
        panic!("again")
    }
}

#[allow(unconditional_recursion)]
fn deeper(x: usize) -> usize {
    let room = core::hint::black_box([x; 32]);
    deeper(room[x % 32] + 1) + room[1]
}

/// Whether an ended program is through with enough of what it held for one visit: now and then after one of its first,
/// so that others see it half closed.
pub fn enough(closed: usize) -> bool {
    closed < 16 && crate::since_start().is_multiple_of(3)
}
