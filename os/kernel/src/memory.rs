//! Memory: which pieces are free, and what a program sees at which address.
use crate::{KOFF, program::Cell, tree::Machine};
use core::arch::asm;
use core::ops::Range;

pub const PAGE: usize = 4096;
/// Programs live below this address.
pub const TOP: usize = 1 << 39;

// A page table entry.
const USED: usize = 0b11 | 1 << 10 | 3 << 8; // valid, seen, shared between processors
const PROGRAM: usize = 1 << 6;
const FIXED: usize = 1 << 7; // cannot be written
const NOT_BY_KERNEL: usize = 1 << 53; // cannot be run by the kernel
const NOT_BY_PROGRAM: usize = 1 << 54;
const OWN: usize = 1 << 55; // the page goes back when it is unmapped; one of a file does not
const PLACE: usize = 0xffff_ffff_f000;

pub const READ: u32 = 1;
pub const WRITE: u32 = 2;
pub const RUN: u32 = 4;

pub fn up(n: usize) -> usize {
    (n + PAGE - 1) & !(PAGE - 1)
}

/// Free pages. Given back ones form a chain through their first bytes; the rest was never used and is still in one piece.
struct Free {
    chain: usize,
    fresh: Range<usize>,
    left: usize,
}

static FREE: Cell<Free> = Cell::new(Free { chain: 0, fresh: 0..0, left: 0 });

#[repr(align(4096))]
struct Table([usize; 512]);

static KERNEL: Cell<[Table; 3]> = Cell::new([const { Table([0; 512]) }; 3]);

unsafe extern "C" {
    static __image: u8;
    static __rodata: u8;
    static __data: u8;
    static __end: u8;
}

pub fn start(m: &Machine) {
    let place = |p: *const u8| p as usize - KOFF;
    let (image, rodata, data, end) = unsafe { (place(&__image), place(&__rodata), place(&__data), place(&__end)) };
    // The kernel's own code cannot be changed, and nothing else in memory can be run by it.
    let block = 0b01 | 1 << 10 | 3 << 8 | NOT_BY_KERNEL | NOT_BY_PROGRAM;
    let [first, second, third] = KERNEL.get();
    first.0[0] = 0x405 | NOT_BY_KERNEL | NOT_BY_PROGRAM;
    for i in 1..4 {
        first.0[i] = i << 30 | block;
    }
    let base = image & !((1 << 30) - 1);
    for i in 0..512 {
        second.0[i] = base + (i << 21) | block;
        let page = (image & !((1 << 21) - 1)) + i * PAGE;
        third.0[i] = page | USED | NOT_BY_PROGRAM | if page < rodata && page >= image { FIXED } else if page < data && page >= rodata { FIXED | NOT_BY_KERNEL } else { NOT_BY_KERNEL };
    }
    assert!(end >> 21 == image >> 21, "the kernel outgrew 2 MB");
    second.0[(image - base) >> 21] = place(third as *const _ as _) | 0b11;
    first.0[base >> 30] = place(second as *const _ as _) | 0b11;
    unsafe {
        asm!("dsb ishst", "msr ttbr1_el1, {0}", "isb", "tlbi vmalle1", "dsb ish", "isb", in(reg) place(first as *const _ as _));
    }

    let f = FREE.get();
    // The largest hole between what is taken.
    let mut taken = [m.memory.start..end, m.files.clone(), m.tree.clone(), m.memory.end..m.memory.end];
    taken.sort_unstable_by_key(|r| r.start);
    let hole = taken.windows(2).map(|w| up(w[0].end)..w[1].start & !(PAGE - 1)).max_by_key(|r| r.end.saturating_sub(r.start)).unwrap();
    (f.left, f.fresh) = (hole.len() / PAGE, hole);
}

pub fn left() -> usize {
    FREE.get().left * PAGE
}

/// A page of zeros, by its physical address.
fn take() -> Option<usize> {
    let f = FREE.get();
    let page = if f.chain != 0 {
        let page = f.chain;
        f.chain = unsafe { *((page + KOFF) as *const usize) };
        page
    } else if !f.fresh.is_empty() {
        f.fresh.start += PAGE;
        f.fresh.start - PAGE
    } else {
        return None;
    };
    f.left -= 1;
    for line in (0..PAGE).step_by(64) {
        // "dc zva" clears a cache line of 64 bytes without reading it first.
        unsafe { asm!("dc zva, {}", in(reg) page + KOFF + line) };
    }
    Some(page)
}

fn give(page: usize) {
    let f = FREE.get();
    unsafe { *((page + KOFF) as *mut usize) = f.chain };
    (f.chain, f.left) = (page, f.left + 1);
}

/// A piece of a program's memory. Its pages come when they are first touched.
#[derive(Clone, Copy, PartialEq)]
pub struct Piece {
    pub start: usize,
    pub end: usize,
    pub may: u32,
}

const PIECES: usize = 8192;

/// What one program sees.
pub struct Space {
    top: usize,
    pieces: [Piece; PIECES], // in order, never touching
    count: usize,
    pub used: usize, // pages of its own
    pub most: usize,
}

pub struct Full;

impl Space {
    pub const fn new() -> Space {
        Space { top: 0, pieces: [Piece { start: 0, end: 0, may: 0 }; PIECES], count: 0, used: 0, most: 0 }
    }

    pub fn open(&mut self) {
        self.top = take().expect("memory for a program");
        unsafe { asm!("dsb ishst", "msr ttbr0_el1, {}", "isb", "tlbi vmalle1", "dsb ish", "isb", in(reg) self.top) };
    }

    fn pieces(&self) -> &[Piece] {
        &self.pieces[..self.count]
    }

    /// The first piece that ends after an address.
    fn after(&self, at: usize) -> usize {
        self.pieces().partition_point(|p| p.end <= at)
    }

    pub fn piece(&self, at: usize) -> Option<Piece> {
        self.pieces().get(self.after(at)).copied().filter(|p| p.start <= at)
    }

    /// Whether the program may use all of these addresses this way. An answer to the kernel's own question before it
    /// follows a pointer from a program.
    pub fn allows(&self, at: usize, size: usize, may: u32) -> bool {
        let Some(end) = at.checked_add(size) else { return false };
        let mut next = at;
        while next < end {
            match self.piece(next) {
                Some(p) if p.may & may == may => next = p.end,
                _ => return false,
            }
        }
        end <= TOP
    }

    fn insert(&mut self, i: usize, p: Piece) -> Result<(), Full> {
        if self.count == PIECES {
            return Err(Full);
        }
        self.pieces.copy_within(i..self.count, i + 1);
        self.pieces[i] = p;
        self.count += 1;
        Ok(())
    }

    fn remove(&mut self, i: usize) {
        self.pieces.copy_within(i + 1..self.count, i);
        self.count -= 1;
    }

    /// Makes an address the border between two pieces, if it lies inside one.
    fn split(&mut self, at: usize) -> Result<(), Full> {
        let i = self.after(at);
        if let Some(&p) = self.pieces().get(i).filter(|p| p.start < at) {
            self.insert(i + 1, Piece { start: at, ..p })?;
            self.pieces[i].end = at;
        }
        Ok(())
    }

    /// Adds a piece where nothing is, joined with neighbours that may do the same.
    pub fn add(&mut self, p: Piece) -> Result<(), Full> {
        let i = self.after(p.start);
        let left = i > 0 && self.pieces[i - 1].end == p.start && self.pieces[i - 1].may == p.may;
        let right = i < self.count && self.pieces[i].start == p.end && self.pieces[i].may == p.may;
        match (left, right) {
            (true, true) => {
                self.pieces[i - 1].end = self.pieces[i].end;
                self.remove(i);
            }
            (true, false) => self.pieces[i - 1].end = p.end,
            (false, true) => self.pieces[i].start = p.start,
            _ => self.insert(i, p)?,
        }
        Ok(())
    }

    /// The highest free place of a size.
    pub fn room(&self, size: usize) -> Option<usize> {
        let mut end = TOP - (1 << 30);
        for p in self.pieces().iter().rev() {
            if p.start >= end {
                continue;
            }
            if p.end <= end && end - p.end >= size {
                return Some(end - size);
            }
            end = p.start;
        }
        end.checked_sub(size).filter(|at| *at >= 1 << 32)
    }

    /// The entry for an address, made on the way when there is something to put in.
    fn entry(&self, at: usize, make: bool) -> Option<&'static mut usize> {
        let mut table = self.top;
        for shift in [30, 21] {
            let e = unsafe { &mut *((table + KOFF + (at >> shift & 511) * 8) as *mut usize) };
            if *e == 0 {
                if !make {
                    return None;
                }
                *e = take()? | 0b11; // shortcut: these pages stay until the program ends, give them back once programs come and go
            }
            table = *e & PLACE;
        }
        Some(unsafe { &mut *((table + KOFF + (at >> 12 & 511) * 8) as *mut usize) })
    }

    fn bits(may: u32) -> usize {
        // Never both: what a program can write it cannot run.
        USED | PROGRAM | NOT_BY_KERNEL | if may & WRITE == 0 { FIXED } else { 0 } | if may & (RUN | WRITE) == RUN { 0 } else { NOT_BY_PROGRAM }
    }

    /// Shows a page of a file at an address.
    pub fn show(&mut self, at: usize, page: usize, may: u32) -> Option<()> {
        *self.entry(at, true)? = page | Self::bits(may);
        Some(())
    }

    /// Answers a program that touched an address without a page: gives it that one and its neighbours, as programs
    /// mostly go on from there. False when it may not.
    pub fn touch(&mut self, at: usize, may: u32) -> bool {
        let Some(p) = self.piece(at).filter(|p| p.may & may == may && p.may != 0) else { return false };
        let around = at & !(16 * PAGE - 1);
        for page in (around.max(p.start)..(around + 16 * PAGE).min(p.end)).step_by(PAGE) {
            let Some(e) = self.entry(page, true) else { return false };
            if *e == 0 {
                let Some(new) = take() else { return false };
                *e = new | OWN | Self::bits(p.may);
                self.used += 1;
            }
        }
        self.most = self.most.max(self.used);
        unsafe { asm!("dsb ishst", "isb") };
        true
    }

    /// Walks over the pages that are there.
    fn each(&mut self, r: Range<usize>, mut f: impl FnMut(&mut Self, usize, &'static mut usize)) {
        let mut at = r.start;
        while at < r.end {
            match self.entry(at, false) {
                None => at = (at | ((1 << 21) - 1)) + 1, // nothing in these 2 MB
                Some(e) => {
                    if *e != 0 {
                        f(self, at, e);
                    }
                    at += PAGE;
                }
            }
        }
    }

    /// Forgets old translations before their pages can go to someone else.
    fn flush(r: Range<usize>) {
        unsafe {
            asm!("dsb ishst");
            if r.len() > 64 * PAGE {
                asm!("tlbi vmalle1is");
            } else {
                for at in r.step_by(PAGE) {
                    asm!("tlbi vaale1is, {}", in(reg) at >> 12);
                }
            }
            asm!("dsb ish", "isb");
        }
    }

    pub fn drop(&mut self, r: Range<usize>) -> Result<(), Full> {
        self.split(r.start)?;
        self.split(r.end)?;
        let (from, to) = (self.after(r.start), self.pieces().partition_point(|p| p.start < r.end));
        self.pieces.copy_within(to..self.count, from);
        self.count -= to - from;
        // First out of sight, then flushed, then free. The page waits in the entry with its valid bits off.
        self.each(r.clone(), |_, _, e| *e &= !0b11);
        Self::flush(r.clone());
        self.each(r, |s, _, e| {
            if *e & OWN != 0 {
                give(*e & PLACE);
                s.used -= 1;
            }
            *e = 0;
        });
        Ok(())
    }

    pub fn allow(&mut self, r: Range<usize>, may: u32) -> Result<(), Full> {
        self.split(r.start)?;
        self.split(r.end)?;
        for i in self.after(r.start)..self.count {
            if self.pieces[i].start < r.end {
                self.pieces[i].may = may;
            }
        }
        // Join what became the same, or a piece the program sees as one is refused later.
        let mut i = self.after(r.start).max(1);
        while i < self.count && self.pieces[i].start <= r.end {
            let (left, right) = (self.pieces[i - 1], self.pieces[i]);
            if left.end == right.start && left.may == right.may {
                self.pieces[i - 1].end = right.end;
                self.remove(i);
            } else {
                i += 1;
            }
        }
        self.each(r.clone(), |_, _, e| {
            let kept = *e & (PLACE | OWN);
            *e = if may == 0 { kept | 1 << 10 } else { kept | Self::bits(may) };
        });
        Self::flush(r);
        Ok(())
    }

    /// Moves pages to another address without copying them. The old place is empty afterwards.
    pub fn carry(&mut self, from: Range<usize>, to: usize) -> Option<()> {
        let start = from.start;
        let mut whole = Some(());
        self.each(from.clone(), |s, at, e| match s.entry(at - start + to, true) {
            Some(new) => {
                *new = *e;
                *e = 0;
            }
            None => whole = None,
        });
        Self::flush(from);
        whole
    }
}
