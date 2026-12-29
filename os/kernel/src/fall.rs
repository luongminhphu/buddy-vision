//! When the kernel itself makes a mistake. The machine starts again at once, whatever state it is in, and the next start
//! says why: what went wrong is kept in a piece of memory that a new start does not clear.
use crate::{Console, KOFF, cpu, finish, program::Cell, read_reg, say, since_start};
use core::arch::asm;
use core::fmt::{self, Write};
use core::panic::PanicInfo;
use core::sync::atomic::{AtomicUsize, Ordering::*};

#[repr(C, align(64))]
struct Record {
    sum: u64, // over the rest: after power was off, this memory holds anything
    times: u64, // how many starts in a row ended so
    size: usize,
    text: [u8; 1000],
}

#[unsafe(link_section = ".kept")]
static RECORD: Cell<Record> = Cell::new(Record { sum: 0, times: 0, size: 0, text: [0; 1000] });

impl Record {
    fn sum(&self) -> u64 {
        let start = 0x6275_6464_7920_6f73 ^ self.times ^ (self.size as u64) << 32;
        self.text.iter().fold(start, |n, b| (n ^ *b as u64).wrapping_mul(0x100_0000_01b3))
    }

    /// Makes it last: from the processor's cache to memory, which is what a new start leaves alone.
    fn keep(&mut self) {
        self.sum = self.sum();
        self.out();
    }

    fn out(&self) {
        let from = self as *const _ as usize;
        for line in (from..from + size_of::<Record>()).step_by(64) {
            unsafe { asm!("dc cvac, {}", in(reg) line) };
        }
        unsafe { asm!("dsb sy") };
    }
}

impl Write for Record {
    fn write_str(&mut self, s: &str) -> fmt::Result {
        let n = s.len().min(self.text.len() - self.size);
        self.text[self.size..self.size + n].copy_from_slice(&s.as_bytes()[..n]);
        self.size += n;
        Ok(())
    }
}

/// Says why the last start ended, if it did not end well.
pub fn tell() {
    let r = RECORD.get();
    if r.size <= r.text.len() && r.sum == r.sum() {
        let text = r.text[..r.size].utf8_chunks().next().map_or("", |c| c.valid());
        say!("the last start ended in a mistake, {} in a row: {text}", r.times);
    } else {
        r.times = 0;
    }
    r.sum = !r.sum(); // told once
    r.out(); // or a start that the cache does not survive, such as after power off by the watchdog, tells it again
}

/// The processor that ends the machine, plus 1.
static FALLS: AtomicUsize = AtomicUsize::new(0);

#[panic_handler]
fn panic(info: &PanicInfo) -> ! {
    unsafe { asm!("msr daifset, #0xf") };
    let me = cpu::number() + 1;
    let r = RECORD.get();
    match FALLS.compare_exchange(0, me, AcqRel, Acquire) {
        Ok(_) => {}
        Err(first) if first == me => {
            r.keep(); // a mistake while it told of the first: what was said so far must do
            finish(false)
        }
        Err(_) => loop {
            unsafe { asm!("wfe") }; // another does it
        },
    }
    // Kept first: the console may be what is wrong.
    let before = if since_start() < 60_000_000_000 { r.times } else { 0 }; // it was well until now
    (r.times, r.size, r.text) = (before + 1, 0, [0; 1000]);
    let place = info.location().map_or(("?", 0), |l| (l.file(), l.line()));
    let _ = write!(r, "at {}:{}, processor {}, in {}: {}", place.0, place.1, me - 1, cpu::VISIT.get(), info.message());
    r.keep();
    say!("the kernel starts again after a mistake: {} at {}:{}", info.message(), place.0, place.1);
    Console.all_out();
    finish(false)
}

/// The processor met something in the kernel's own code that it cannot do.
#[unsafe(no_mangle)]
extern "C" fn fell(which: usize, sp: usize) -> ! {
    let (at, why, place) = (read_reg!("elr_el1"), read_reg!("esr_el1"), read_reg!("far_el1"));
    let what = if place.wrapping_sub(KOFF) < 1 << 39 && place.abs_diff(sp) < 4096 { "the stack is too short" } else { "trap" };
    panic!("{what} {which} at {at:#x}, address {place:#x}, reason {why:#x}, stack {sp:#x}");
}
