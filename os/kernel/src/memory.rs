//! Memory: which pieces are free, and what a program sees at which address.
use crate::{KOFF, cpu, lent, program::Cell, random, tree::{Few, Machine}};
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
const LENT: usize = 1 << 56; // it belongs to a card that is lent to the program, see lent.rs
const OWN: usize = 1 << 55; // the page goes back when it is unmapped; one of a file does not
const PLACE: usize = 0xffff_ffff_f000;

pub const READ: u32 = 1;
pub const WRITE: u32 = 2;
pub const RUN: u32 = 4;

pub fn up(n: usize) -> usize {
    (n + PAGE - 1) & !(PAGE - 1)
}

/// Free pages. Given back ones form a chain through their first bytes; the rest was never used and is still in pieces.
struct Free {
    chain: usize,
    fresh: Range<usize>,
    more: Few<Range<usize>, 32>,
    left: usize,
}

static FREE: Cell<Free> = Cell::new(Free { chain: 0, fresh: 0..0, more: Few::new(), left: 0 });

#[repr(align(4096))]
#[derive(Clone, Copy)]
struct Table([usize; 512]);

/// The kernel's own tables. The first is the top; how many others it takes depends on where memory and
/// devices are. The number is of those others.
static TABLES: Cell<([Table; 40], usize)> = Cell::new(([Table([0; 512]); 40], 0));

unsafe extern "C" {
    static __image: u8;
    static __rodata: u8;
    static __data: u8;
    static __end: u8;
    static STACKS: u8;
}

/// Where the machine put the kernel.
static LOADED: Cell<usize> = Cell::new(0);

/// The physical address of something that belongs to the kernel itself, not to the memory it gives out.
pub fn place<T>(p: *const T) -> usize {
    p as usize - &raw const __image as usize + *LOADED.get()
}

const DEVICE: usize = 1 << 2;
const PAST_CACHES: usize = 2 << 2;
const SORT: usize = 7 << 2;

/// Shows memory to the kernel, in the largest pieces that fit.
fn map(at: usize, from: Range<usize>, more: usize) {
    let (tables, count) = TABLES.get();
    let (mut at, mut from) = (at & !(PAGE - 1), from.start & !(PAGE - 1)..up(from.end));
    while !from.is_empty() {
        let mut table = 0;
        let mut shift = 30;
        loop {
            let new = tables.get(*count + 1).map(|t| place(t));
            let start = place(&tables[0]);
            let e = &mut tables[table].0[at >> shift & 511];
            let size = 1 << shift;
            if shift == 12 || *e == 0 && (at | from.start) % size == 0 && from.len() >= size {
                *e = from.start | 1 << 10 | 3 << 8 | NOT_BY_PROGRAM | more | if shift == 12 { 0b11 } else { 0b01 };
                (at, from.start) = (at.wrapping_add(size), from.start + size);
                break;
            }
            if *e == 0 {
                *e = new.expect("memory is in too many pieces") | 0b11;
                *count += 1;
            }
            assert!(*e & 0b11 == 0b11, "two things at {:#x}", from.start);
            table = ((*e & PLACE) - start) / PAGE;
            shift -= 9;
        }
    }
    // Or the processor may look in the tables before the new entries have arrived there, and find nothing.
    unsafe { asm!("dsb ishst", "isb") };
}

/// A device's registers, as the kernel sees them.
pub fn device(at: usize, size: usize) -> usize {
    map(at + KOFF, at..at + size, DEVICE | NOT_BY_KERNEL);
    at + KOFF
}

/// The same memory once more, for the kernel, on a way that goes past the caches: for what a card writes at any time.
/// Nobody may use the usual way to it any more.
pub fn past_caches(at: usize, size: usize) -> usize {
    const AGAIN: usize = 0x60_0000_0000; // no machine has anything there
    share((at + KOFF) as *const u8, size, true);
    map(at + KOFF + AGAIN, at..at + size, PAST_CACHES | NOT_BY_KERNEL);
    at + KOFF + AGAIN
}

/// The whole pages of memory that are left without some of its pieces.
fn without(memory: &Few<Range<usize>, 16>, taken: &mut [Range<usize>], mut f: impl FnMut(Range<usize>)) {
    taken.sort_unstable_by_key(|r| r.start);
    for piece in memory.iter() {
        let mut start = up(piece.start);
        for t in taken.iter().filter(|t| !t.is_empty() && t.end > piece.start && t.start < piece.end) {
            if start < t.start & !(PAGE - 1) {
                f(start..t.start & !(PAGE - 1));
            }
            start = start.max(up(t.end));
        }
        if start < piece.end & !(PAGE - 1) {
            f(start..piece.end & !(PAGE - 1));
        }
    }
}

/// The kernel sees itself where it is linked, and all memory at KOFF. Nothing can be both written and run, and what the
/// machine keeps for itself is not there at all.
pub fn start(m: &Machine, loaded: usize) {
    *LOADED.get() = loaded;
    let at = |p: &u8| p as *const u8 as usize;
    let (image, rodata, data, end, stacks) = unsafe { (at(&__image), at(&__rodata), at(&__data), at(&__end), at(&STACKS)) };
    let own = |r: Range<usize>, more| map(r.start, r.start - image + loaded..r.end - image + loaded, more);
    own(image..rodata, FIXED);
    own(rodata..data, FIXED | NOT_BY_KERNEL);
    own(data..stacks, NOT_BY_KERNEL);
    // Nothing is below a processor's stack: one that grows too long stops there, and not in the next one's.
    for n in 0..cpu::MOST {
        own(stacks + n * 16 * PAGE + PAGE..stacks + (n + 1) * 16 * PAGE, NOT_BY_KERNEL);
    }
    own(stacks + cpu::MOST * 16 * PAGE..end, NOT_BY_KERNEL);

    let itself = loaded..loaded + (end - image);
    // Programs see two pages of the kernel, so it may read itself on that way too. It cannot write there.
    map(KOFF + loaded, itself.clone(), FIXED | NOT_BY_KERNEL);
    let mut taken = [const { 0..0 }; 80];
    let hidden = m.hidden.iter().cloned().chain([itself]);
    let mut count = 0;
    hidden.for_each(|r| (taken[count], count) = (r, count + 1));
    without(&m.memory, &mut taken[..count], |r| map(KOFF + r.start, r, NOT_BY_KERNEL));
    unsafe {
        asm!("dsb ishst", "msr ttbr1_el1, {0}", "isb", "tlbi vmalle1", "dsb ish", "isb", in(reg) place(TABLES.get()));
    }

    let f = FREE.get();
    m.reserved.iter().cloned().chain([m.files.clone(), m.tree.clone()]).for_each(|r| (taken[count], count) = (r, count + 1));
    without(&m.memory, &mut taken[..count], |r| {
        f.left += r.len() / PAGE;
        // The largest comes first: the kernel's lists need one piece.
        if r.len() > f.fresh.len() {
            if !f.fresh.is_empty() {
                f.more.push(f.fresh.clone());
            }
            f.fresh = r;
        } else {
            f.more.push(r);
        }
    });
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
    } else if let Some(next) = if f.fresh.is_empty() { f.more.pop() } else { Some(f.fresh.clone()) } {
        f.fresh = next;
        f.fresh.start += PAGE;
        f.fresh.start - PAGE
    } else {
        return None;
    };
    f.left -= 1;
    clear(page);
    Some(page)
}

fn clear(page: usize) {
    for line in (0..PAGE).step_by(64) {
        // "dc zva" clears a cache line of 64 bytes without reading it first.
        unsafe { asm!("dc zva, {}", in(reg) page + KOFF + line) };
    }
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
    pub device: bool, // it sees, or saw, a card's registers
}

pub struct Full;

/// Memory for the kernel's own lists, which is never given back.
pub fn list<T>(count: usize, mut new: impl FnMut(usize) -> T) -> &'static mut [T] {
    let f = FREE.get();
    let pages = up(count * size_of::<T>()) / PAGE;
    // Or the list would run on into whatever lies behind the piece: the machine's own memory, or the files.
    assert!(pages * PAGE <= f.fresh.len(), "no piece of memory is large enough for the kernel's lists");
    let at = (f.fresh.start + KOFF) as *mut T;
    f.fresh.start += pages * PAGE;
    f.left -= pages;
    for i in 0..count {
        unsafe { at.add(i).write(new(i)) };
    }
    unsafe { core::slice::from_raw_parts_mut(at, count) }
}

/// Memory for good that a device can reach by itself, in one piece: its physical address. Called before any page is
/// taken, so what is free is still in pieces.
pub fn reachable(size: usize, within: &Range<usize>) -> Option<usize> {
    reachable_at(size, PAGE, within)
}

/// The same, at a multiple of `grain`.
pub fn reachable_at(size: usize, grain: usize, within: &Range<usize>) -> Option<usize> {
    let f = FREE.get();
    let fits = |r: &&mut Range<usize>| r.start >= within.start && r.start.next_multiple_of(grain) + size <= r.end.min(within.end);
    let r = core::iter::once(&mut f.fresh).chain(f.more.iter_mut()).find(fits)?;
    let before = r.start..r.start.next_multiple_of(grain);
    r.start = before.end + up(size);
    f.left -= up(size) / PAGE;
    let at = before.end;
    if !before.is_empty() {
        f.more.push(before);
    }
    Some(at)
}

/// What a device reads or writes by itself does not go through the caches on a Raspberry Pi: what is in them goes to
/// memory first, and is forgotten before anyone looks at what the device has written.
pub fn share(at: *const u8, size: usize, forget: bool) {
    let start = at as usize & !63;
    for line in (start..at as usize + size).step_by(64) {
        unsafe {
            if forget {
                asm!("dc civac, {}", in(reg) line);
            } else {
                asm!("dc cvac, {}", in(reg) line);
            }
        }
    }
    unsafe { asm!("dsb sy") };
}

static NOTHING: Cell<Table> = Cell::new(Table([0; 512]));

/// This processor sees no program's memory any more.
pub fn leave() {
    see(place(NOTHING.get()));
}

fn see(table: usize) {
    unsafe { asm!("msr ttbr0_el1, {}", "isb", in(reg) table) };
}

/// The other processors take over the kernel's table.
pub fn join() {
    leave();
    let table = place(TABLES.get());
    unsafe { asm!("msr ttbr1_el1, {}", "isb", "tlbi vmalle1", "dsb nsh", "isb", in(reg) table) };
}

impl Space {
    pub fn new(i: usize) -> Space {
        let pieces = list(PIECES, |_| Piece { start: 0, end: 0, may: 0 });
        Space { top: 0, below: 0, number: i + 1, pieces, count: 0, users: 0, on: 0, known: 0, heap: 0, heap_end: 0, used: 0, most: 0, device: false }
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
                for e in table(*third).iter().filter(|e| **e & (OWN | LENT) != 0) {
                    if e & LENT != 0 { lent::unseen(e & PLACE) } else { give(e & PLACE) }
                    given += 1;
                }
                give(*third & PLACE);
                (*third, given) = (0, given + 64); // looking through a table that held little takes as long as so many pages
            }
            give(*second & PLACE);
            *second = 0;
        }
        give(self.top);
        (self.top, self.count, self.used, self.device) = (0, 0, 0, false);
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
        if e & SORT != 0 {
            return None; // a card's: the kernel sees no such memory, or not in this way
        }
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
            } else if *e & LENT != 0 {
                lent::unseen(*e & PLACE);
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

    /// Whether any page in there belongs to a card.
    pub fn is_lent(&mut self, r: Range<usize>) -> bool {
        let mut any = false;
        self.each(r, |_, _, e| any |= *e & LENT != 0);
        any
    }

    /// Puts pages that a card reaches in the place of the program's own, with what was in them. `together`: the card
    /// sees what is in the caches; else the program goes past them.
    pub fn lend(&mut self, r: Range<usize>, to: usize, together: bool) -> Option<()> {
        for at in r.clone().step_by(PAGE) {
            self.entry(at, true)?;
        }
        self.each(r.clone(), |_, _, e| *e &= !0b11);
        self.flush(r.clone());
        for at in r.clone().step_by(PAGE) {
            let (e, page) = (self.entry(at, false)?, to + at - r.start);
            let new = unsafe { core::slice::from_raw_parts_mut((page + KOFF) as *mut u8, PAGE) };
            if *e == 0 {
                clear(page);
            } else {
                new.copy_from_slice(unsafe { core::slice::from_raw_parts(((*e & PLACE) + KOFF) as *const u8, PAGE) });
            }
            if *e & OWN != 0 {
                give(*e & PLACE);
                self.used -= 1;
            }
            if !together {
                share(new.as_ptr(), PAGE, true);
            }
            *e = page | LENT | Self::bits(READ | WRITE) | if together { 0 } else { PAST_CACHES };
        }
        unsafe { asm!("dsb ishst", "isb") };
        Some(())
    }

    /// Shows a page of a card's registers at an address where nothing is.
    pub fn show_device(&mut self, at: usize, page: usize, may: u32) -> Option<()> {
        self.device = true;
        *self.entry(at, true)? = page | LENT | Self::bits(may) | NOT_BY_PROGRAM | DEVICE;
        unsafe { asm!("dsb ishst", "isb") };
        Some(())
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
