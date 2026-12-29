//! Memory: which pieces are free, and what a program sees at which address.
use crate::{KOFF, cpu, program::Cell, random, tree::Machine};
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
const OF_ONE: usize = 1 << 11; // this program's only, so the processor keeps it apart by the program's number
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
    static STACKS: u8;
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
    // Nothing is below a processor's stack: one that grows too long stops there, and not in the next one's.
    let stacks = unsafe { place(&STACKS) };
    for n in 0..cpu::MOST {
        third.0[(stacks >> 12 & 511) + n * 16] = 0;
    }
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
pub fn take() -> Option<usize> {
    #[cfg(feature = "try")]
    if crate::trying::refuses() {
        return None;
    }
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

pub fn give(page: usize) {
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

const PIECES: usize = 4096;
/// How many pages go back in one visit to the kernel. Nobody else gets in meanwhile.
pub const AT_ONCE: usize = 2048;

/// What one program sees, or two while one starts the other.
pub struct Space {
    top: usize,
    below: usize, // where the search for room begins, in every program elsewhere: who breaks in finds nothing by heart
    number: usize,
    pieces: &'static mut [Piece], // in order, never touching
    count: usize,
    pub users: usize,
    on: u32,    // the processors that see it now, one bit each
    known: u32, // those whose translations of it are right
    pub heap: usize,
    pub heap_end: usize,
    pub used: usize, // pages of its own, and those of its tables
    pub most: usize,
}

pub struct Full;

/// Memory for the kernel's own lists, which is never given back.
pub fn list<T>(count: usize, new: impl Fn(usize) -> T) -> &'static mut [T] {
    let f = FREE.get();
    let pages = up(count * size_of::<T>()) / PAGE;
    let at = (f.fresh.start + KOFF) as *mut T;
    f.fresh.start += pages * PAGE;
    f.left -= pages;
    for i in 0..count {
        unsafe { at.add(i).write(new(i)) };
    }
    unsafe { core::slice::from_raw_parts_mut(at, count) }
}

static NOTHING: Cell<Table> = Cell::new(Table([0; 512]));

/// This processor sees no program's memory any more.
pub fn leave() {
    see(NOTHING.get() as *const _ as usize - KOFF);
}

fn see(table: usize) {
    unsafe { asm!("msr ttbr0_el1, {}", "isb", in(reg) table) };
}

/// The other processors take over the kernel's table.
pub fn join() {
    leave();
    let table = &KERNEL.get()[0] as *const _ as usize - KOFF;
    unsafe { asm!("msr ttbr1_el1, {}", "isb", "tlbi vmalle1", "dsb nsh", "isb", in(reg) table) };
}

impl Space {
    pub fn new(i: usize) -> Space {
        let pieces = list(PIECES, |_| Piece { start: 0, end: 0, may: 0 });
        Space { top: 0, below: 0, number: i + 1, pieces, count: 0, users: 0, on: 0, known: 0, heap: 0, heap_end: 0, used: 0, most: 0 }
    }

    pub fn open(&mut self) -> Option<()> {
        self.top = take()?;
        self.below = TOP - (1 << 30) - random::pages(1 << 23);
        (self.count, self.users, self.used, self.most) = (0, 1, 1, 1);
        Some(())
    }

    /// This processor sees this space from now on.
    pub fn enter(&mut self) {
        let me = 1 << cpu::number();
        unsafe {
            asm!("dsb ishst");
            if self.known & me == 0 {
                asm!("tlbi aside1, {}", "dsb nsh", in(reg) self.number << 48);
            }
        }
        (self.on, self.known) = (self.on | me, self.known | me);
        see(self.number << 48 | self.top);
    }

    /// And no more.
    pub fn leave(&mut self) {
        self.on &= !(1 << cpu::number());
        leave();
    }

    /// The end of this space. No processor may see it any more. What it held goes back with empty().
    pub fn close(&mut self) {
        assert_eq!(self.on, 0, "a space in use");
        self.known = 0;
        unsafe { asm!("dsb ishst", "tlbi aside1is, {}", "dsb ish", "isb", in(reg) self.number << 48) };
    }

    /// Whether it can be opened: nobody uses it and it is empty.
    pub fn is_empty(&self) -> bool {
        self.users == 0 && self.top == 0
    }

    /// Gives a closed space's pages back, not many more than AT_ONCE. False while there are more.
    pub fn empty(&mut self) -> bool {
        let table = |at: usize| unsafe { &mut *(((at & PLACE) + KOFF) as *mut [usize; 512]) };
        let mut given = 0;
        for second in table(self.top).iter_mut().filter(|e| **e != 0) {
            for third in table(*second).iter_mut().filter(|e| **e != 0) {
                if given >= AT_ONCE {
                    return false;
                }
                for e in table(*third).iter().filter(|e| **e & OWN != 0) {
                    give(e & PLACE);
                    given += 1;
                }
                give(*third & PLACE);
                (*third, given) = (0, given + 64); // looking through a table that held little takes as long as so many pages
            }
            give(*second & PLACE);
            *second = 0;
        }
        give(self.top);
        (self.top, self.count, self.used) = (0, 0, 0);
        true
    }

    /// How far one call gets that empties this much, before others have their turn in the kernel. Every place it
    /// looks at counts, not only pages that are there: a program can leave many empty tables behind.
    pub fn part(&mut self, r: Range<usize>) -> Range<usize> {
        let mut at = r.start;
        for _ in 0..AT_ONCE {
            if at >= r.end {
                break;
            }
            at = if self.entry(at, false).is_some() { at + PAGE } else { self.past_gap(at) };
        }
        r.start..at.min(r.end)
    }

    /// The next address that may have a page, when this one has no table: nothing is in these 2 MB, or in this 1 GB.
    fn past_gap(&self, at: usize) -> usize {
        let empty = unsafe { *((self.top + KOFF + (at >> 30 & 511) * 8) as *const usize) } == 0;
        (at | ((1 << if empty { 30 } else { 21 }) - 1)) + 1
    }

    /// The program's memory from an address to the end of that page, as the kernel sees it. None when the program may
    /// not use it this way itself. The kernel never follows a program's pointer in any other way.
    pub fn page(&mut self, at: usize, may: u32) -> Option<&'static mut [u8]> {
        if at >= TOP || !self.piece(at).is_some_and(|p| p.may & may == may) {
            return None;
        }
        let there = self.entry(at, false).map_or(0, |e| *e);
        let e = if there & 0b11 != 0 { there } else { self.touch(at, may).then(|| *self.entry(at, false).unwrap())? };
        let within = at % PAGE;
        Some(unsafe { core::slice::from_raw_parts_mut(((e & PLACE) + within + KOFF) as *mut u8, PAGE - within) })
    }

    pub fn get(&mut self, at: usize, to: &mut [u8]) -> Option<()> {
        let mut done = 0;
        while done < to.len() {
            let from = self.page(at.checked_add(done)?, READ)?;
            let n = from.len().min(to.len() - done);
            to[done..done + n].copy_from_slice(&from[..n]);
            done += n;
        }
        Some(())
    }

    pub fn put(&mut self, at: usize, from: &[u8]) -> Option<()> {
        let mut done = 0;
        while done < from.len() {
            let to = self.page(at.checked_add(done)?, WRITE)?;
            let n = to.len().min(from.len() - done);
            to[..n].copy_from_slice(&from[done..done + n]);
            done += n;
        }
        Some(())
    }

    /// Whether nothing is between two addresses.
    pub fn is_free(&self, r: &Range<usize>) -> bool {
        self.pieces().get(self.after(r.start)).is_none_or(|p| p.start >= r.end)
    }

    /// Empties pages without unmapping them: they read as zero afterwards.
    pub fn forget(&mut self, r: Range<usize>) {
        // First out of sight, then flushed, then free. The page waits in the entry with its valid bits off.
        let mut any = false;
        self.each(r.clone(), |_, _, e| (*e, any) = (*e & !0b11, true));
        if !any {
            return;
        }
        self.flush(r.clone());
        self.each(r, |s, _, e| {
            if *e & OWN != 0 {
                give(*e & PLACE);
                s.used -= 1;
            }
            *e = 0;
        });
    }

    /// Whether any page in there is not the program's own. Such a page belongs to a file, or to the kernel, and every
    /// other program sees the same one, so it must never become writable.
    pub fn borrows(&mut self, r: Range<usize>) -> bool {
        let mut any = false;
        self.each(r, |_, _, e| any |= *e & OWN == 0);
        any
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
        let mut end = self.below;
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
    fn entry(&mut self, at: usize, make: bool) -> Option<&'static mut usize> {
        let mut table = self.top;
        for shift in [30, 21] {
            let e = unsafe { &mut *((table + KOFF + (at >> shift & 511) * 8) as *mut usize) };
            if *e == 0 {
                if !make {
                    return None;
                }
                *e = take()? | 0b11; // stays until the program ends
                self.used += 1;
            }
            table = *e & PLACE;
        }
        Some(unsafe { &mut *((table + KOFF + (at >> 12 & 511) * 8) as *mut usize) })
    }

    fn bits(may: u32) -> usize {
        if may == 0 {
            return 1 << 10; // there, but not to be seen
        }
        // Never both: what a program can write it cannot run.
        USED | PROGRAM | OF_ONE | NOT_BY_KERNEL | if may & WRITE == 0 { FIXED } else { 0 } | if may & (RUN | WRITE) == RUN { 0 } else { NOT_BY_PROGRAM }
    }

    /// Shows a page of a file at an address.
    pub fn show(&mut self, at: usize, page: usize, may: u32) -> Option<()> {
        let e = self.entry(at, true)?;
        if *e == 0 {
            *e = page | Self::bits(may); // else another thread was there before the call that maps it was over
        }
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
        self.each_until(r, |s, at, e| {
            f(s, at, e);
            true
        });
    }

    fn each_until(&mut self, r: Range<usize>, mut f: impl FnMut(&mut Self, usize, &'static mut usize) -> bool) {
        let mut at = r.start;
        while at < r.end {
            match self.entry(at, false) {
                None => at = self.past_gap(at),
                Some(e) => {
                    if *e != 0 && !f(self, at, e) {
                        return;
                    }
                    at += PAGE;
                }
            }
        }
    }

    /// Forgets old translations before their pages can go to someone else. Processors that do not see this space now
    /// are not disturbed: they forget all of it when they come back.
    fn flush(&mut self, r: Range<usize>) {
        let me = 1 << cpu::number();
        let alone = self.on & !me == 0;
        self.known &= self.on | me;
        let number = self.number << 48;
        unsafe {
            asm!("dsb ishst");
            match (r.len() > 64 * PAGE, alone) {
                (true, true) => asm!("tlbi aside1, {}", in(reg) number),
                (true, false) => asm!("tlbi aside1is, {}", in(reg) number),
                (false, true) => r.step_by(PAGE).for_each(|at| asm!("tlbi vae1, {}", in(reg) number | at >> 12)),
                (false, false) => r.step_by(PAGE).for_each(|at| asm!("tlbi vae1is, {}", in(reg) number | at >> 12)),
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
        self.forget(r);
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
            *e = kept | Self::bits(may);
        });
        self.flush(r);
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
        self.flush(from);
        whole
    }
}
