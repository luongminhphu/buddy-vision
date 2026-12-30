//! What programs keep: files on the memory card, with the pages they use most in memory.
//!
//! A program reads and writes pages in memory, and the card gets them later, many at once. Who wants to be sure that
//! something is kept waits for the end of a round: all the changed pages of the files that somebody waits for go out
//! together, then what is known about them (see os/store). Whoever comes during a round shares the next one. Every few
//! seconds a round takes everything along.
//!
//! The card does one thing at a time and calls when it is done, so nobody waits inside the kernel. A call that needs the
//! card asks for it, waits for the bit CHANGED and is made again.
//! shortcut: that one bit wakes everyone who waits for the card; give each request its own when many wait at once
use crate::card::{Card, End, MOST};
use crate::memory::{self, PAGE};
use crate::program::{AGAIN, BAD_ADDRESS, Cell, WRONG};
use crate::things::{self, DISK as CHANGED};
use crate::tree::Machine;
use crate::{KOFF, date, random, say, since_start};
use store::{Error, Io, NONE, Node, Piece, Shape, Store};

/// After this time a change goes to the card even if nobody asks.
const LATEST: u64 = 5_000_000_000;
const NEVER: u64 = u64::MAX;
/// Files in one round. Others wait for the next.
const FILES: usize = 256;
/// Pages that are read ahead of a program that goes through a file.
const AHEAD: u32 = 32;
/// The most pages that wait to be written, so that a look through them stays short.
const MOST_CHANGED: usize = 4096;
const FAILED: isize = -5;
const TOO_LARGE: isize = -27;
const NO_ROOM: isize = -28;
/// The most pages that a file loses in one visit.
const CUT: u64 = 1024;
const TIDY: u32 = 256; // pieces of files that are gone, given back in one visit
const PIECES: u32 = 256; // new ones of a file, that the store hears of at once
/// After so many nanoseconds the rest of a round's work waits for the next visit.
const ENOUGH: u64 = 30_000;
/// At how many pages a look for a free one stops: a call takes up to 64, and the looks add up.
const LOOKS: usize = 32;
/// So many requests of a round go before readers get the card again: who waits for a small round (a database, for
/// 8 KB) is then done after its own few requests, not after as many large ones of the readers.
const RUN: u32 = 4;

#[derive(Clone, Copy, PartialEq, Debug)]
enum State {
    Free,
    Clean,
    Changed,
    Leaving { again: bool }, // on its way to the card; changed once more meanwhile
    Wanted,
    Coming,
    Bad, // the card could not read it
}

/// A page in memory of a file on the card.
#[derive(Clone, Copy)]
struct Page {
    file: u64, // its number, and above that how often the number was used: see Own::times
    block: u32,
    place: u32, // on the card, if it has one yet
    same: u32,  // the next one in the same place of the table
    before: u32, // in the list of those that changed, or are wanted
    next: u32,
    order: u64, // when it changed, or before that; the list of the changed ones is sorted by it
    #[cfg(feature = "try")]
    oldest: u64, // the number of changes before the first one that the card does not have
    state: State,
    used: bool, // since the last look for one that can go
}

/// What the kernel knows about each file besides the store.
#[derive(Clone, Copy)]
struct Own {
    times: u32, // goes up when all its pages are void: they are found and freed when their place is needed
    changed: u32,
    placeless: u32, // changed pages that have no place on the card yet
    asked: bool,
    going: bool, // in the round that runs
}

#[derive(Clone, Copy)]
struct List {
    first: u32,
    last: u32,
}

/// Files of a round, each with the size it had when the round began.
struct Files {
    list: [(u32, u64); FILES],
    count: usize,
}

#[derive(Clone, Copy, PartialEq)]
enum Then {
    Send,
    Tell(usize),
    End(u64),
}

/// How far a round is.
#[derive(Clone, Copy, PartialEq)]
enum Step {
    Idle,
    Pages,
    Tell(usize), // the store hears of one file after the other
    Store(Then), // the store writes
}

#[derive(Clone, Copy, PartialEq)]
enum Flying {
    Nothing,
    Pages(usize),
    Store,
}

pub struct Disk {
    card: Card,
    start: u32, // of our part of the card, in pages
    store: Store<'static>,
    pages: &'static mut [Page],
    table: &'static mut [u32],
    own: &'static mut [Own],
    memory: usize, // of the pages, physical, in one piece
    hand: usize,   // where the look for a free page goes on
    changed: List,
    wanted: List,
    changed_count: usize, // with those on their way
    placeless: usize,
    order: u64,

    asked: Files,
    going: Files,
    more: bool, // a round is wanted, whatever for
    all: bool,  // and one that takes everything
    latest: u64, // when one begins in any case
    step: Step,
    cursor: u32,
    until_order: u64,
    moment: u64,
    begun: u64,
    ended: u64,
    kept: u64, // what changed up to here is on the card

    flying: Flying,
    list: [u32; MOST],
    run: u32, // requests of a round since the last one for readers
    rests: bool, // there was enough work for one visit, and there is more
    careful: u32, // the card has bad places: so many pages are read one at a time
    broken: bool,
}

static DISK: Cell<Option<Disk>> = Cell::new(None);

pub fn get() -> Option<&'static mut Disk> {
    DISK.get().as_mut()
}

fn code(e: Error) -> isize {
    match e {
        Error::NotThere => -2,
        Error::Exists => -17,
        Error::NotEmpty => -39,
        Error::NotFolder => -20,
        Error::IsFolder => -21,
        Error::TooLong => -36,
        Error::Wrong => WRONG,
        Error::TooMany | Error::NoRoom => NO_ROOM,
        Error::Busy => AGAIN,
        Error::Damaged | Error::Broken | Error::Empty | Error::Newer => FAILED,
    }
}

/// The card's interrupt came.
pub fn heard() {
    if let Some(d) = get() {
        d.look();
    }
}

/// The scheduler looks at the clock.
pub fn tick(now: u64) {
    // It looks more than once in a visit, but who rests does so until the next.
    if let Some(d) = get() && now >= d.until() && !(d.rests && crate::cpu::visited() > ENOUGH) {
        let since = since_start();
        d.look();
        d.rests = since_start() - since > ENOUGH;
        if !d.rests {
            d.work();
        }
    }
}

pub fn until() -> u64 {
    get().map_or(NEVER, |d| d.until())
}

/// Before the machine is switched off: everything goes to the card.
pub fn finish() {
    let Some(d) = get() else { return };
    let since = since_start();
    while !d.broken && !(d.step == Step::Idle && d.changed_count == 0 && d.store.is_clean()) && since_start() - since < 20_000_000_000 {
        (d.more, d.all) = (true, true);
        d.work();
        d.look();
    }
}

/// Finds the card and the part of it that is ours. Without one the machine works, and keeps nothing.
pub fn start(m: &Machine, total: usize) {
    let Some(card) = &m.card else { return };
    let since = since_start();
    match Card::start(card).map_err(|e| (e, "")).and_then(|c| open(c, &card.reach, total)) {
        Ok(d) => {
            let (free, all) = d.store.room();
            let speed = d.card.about();
            say!("the memory card keeps files: {} of {} MB are free, {} MB of memory for them; {speed}, ready after {} ms", free >> 8, all >> 8, d.pages.len() >> 8, (since_start() - since) / 1_000_000);
            *DISK.get() = Some(d);
            crate::cpu::listen(card.line);
        }
        Err((what, more)) => say!("no files are kept: {what}{more}"),
    }
}

fn open(mut card: Card, reach: &core::ops::Range<usize>, total: usize) -> Result<Disk, (&'static str, &'static str)> {
    let say = |e: Error| match e {
        Error::Empty => ("there is no place for them on the memory card", ""),
        Error::Damaged => ("what is on the memory card is damaged", ""),
        Error::Newer => ("a newer Buddy OS made what is on the memory card", ""),
        _ => ("the memory card does not work", ""),
    };
    // What is read at the start comes in larger parts; what is written goes the same way.
    let window = memory::reachable(AHEAD as usize * PAGE, reach).ok_or(("no memory that the card can reach", ""))?;
    let bytes = |at: usize, n: usize| unsafe { core::slice::from_raw_parts_mut((window + at + KOFF) as *mut u8, n) };
    let card = core::cell::RefCell::new(&mut card);
    let there = core::cell::Cell::new((0, 0)); // which pages are in the window
    let transfer = |write: bool, from: u32, count: usize| {
        let mut card = card.borrow_mut();
        card.ask(write, from, count, |i| window + i * PAGE);
        loop {
            match card.look() {
                End::NotYet => {}
                End::Done => break,
                End::Failed => return false,
            }
        }
        if !write {
            memory::share(bytes(0, 0).as_ptr(), count * PAGE, true);
        }
        true
    };
    let pages = card.borrow().pages;
    let read = |at: u32, to: &mut [u8]| {
        let (from, count) = there.get();
        if !(from..from + count).contains(&at) {
            let count = (pages - at).min(AHEAD);
            there.set((0, 0));
            if !transfer(false, at, count as usize) {
                return false;
            }
            there.set((at, count));
        }
        let at = (at - there.get().0) as usize * PAGE;
        to.copy_from_slice(&bytes(at, to.len()));
        true
    };
    let write = |at: u32, from: &[u8]| {
        there.set((0, 0));
        from.chunks(AHEAD as usize * PAGE).enumerate().all(|(i, part)| {
            bytes(0, part.len()).copy_from_slice(part);
            transfer(true, at + i as u32 * AHEAD, part.len() / PAGE)
        })
    };

    // Ours is the part that says so, be it the whole card or one of its four partitions.
    // shortcut: no longer lists of partitions (GPT)
    let ours = |b: &[u8]| b.starts_with(store::OLD) || b.starts_with(store::NEW);
    let mut block = [0; PAGE];
    let mut part = 0..pages;
    if pages == 0 || !read(0, &mut block) {
        return Err(say(Error::Broken));
    }
    if !ours(&block) && block[510..512] == [0x55, 0xaa] {
        let first = block;
        let number = |at: usize| u32::from_le_bytes(first[at..at + 4].try_into().unwrap());
        for i in 0..4 {
            let (start, size) = (number(454 + i * 16), number(458 + i * 16));
            let r = start / 8..((start as u64 + size as u64) / 8).min(pages as u64) as u32;
            if start % 8 == 0 && r.start > 0 && r.len() > 0 && read(r.start, &mut block) && ours(&block) {
                part = r;
                break;
            }
        }
    }
    let (start, size) = (part.start, part.len() as u32);
    // "New" stands there only when whoever wrote the card wants it to be empty. Nothing else is ever written over.
    let new = block.starts_with(store::NEW);
    let shape = if new { Shape::new(size).ok_or(("the place for them on the memory card is too small", ""))? } else { Store::shape(&block, size).map_err(say)? };

    let lists = shape.files as usize * (size_of::<Node>() + size_of::<Own>() + 16) + shape.pieces() as usize * size_of::<Piece>() + shape.blocks as usize / 7;
    if lists > total / 4 {
        return Err(("too little memory for so large a card", ""));
    }
    let buffers = memory::reachable(2 * shape.buffer(), reach).ok_or(("no memory that the card can reach", ""))?;
    let buffer = |i: usize| unsafe { core::slice::from_raw_parts_mut((buffers + i * shape.buffer() + KOFF) as *mut u8, shape.buffer()) };
    let files = shape.files as usize;
    let lists = store::Memory {
        nodes: memory::list(files, |_| Node::FREE),
        pieces: memory::list(shape.pieces() as usize, |_| Piece::FREE),
        names: memory::list((files * 2).next_power_of_two(), |_| NONE),
        map: memory::list((shape.blocks as usize).div_ceil(64), |_| 0),
        full: [memory::list((shape.blocks as usize).div_ceil(64 * 64), |_| 0), memory::list((shape.blocks as usize).div_ceil(64 * 64 * 64), |_| 0)],
        buffers: [buffer(0), buffer(1)],
    };
    let store = if new {
        let mut chance = [0; 8];
        random::fill(&mut chance);
        Store::make(lists, shape, u64::from_le_bytes(chance), |at, b| write(start + at, b), || true)
    } else {
        Store::open(lists, shape, |at, b| read(start + at, b))
    };
    let store = store.map_err(say)?;
    let count = (total / 32 / PAGE).clamp(256, 65536);
    let memory = memory::reachable(count * PAGE, reach).ok_or(("no memory that the card can reach", ""))?;
    let empty = List { first: NONE, last: NONE };
    let page = Page { file: 0, block: 0, place: NONE, same: NONE, before: NONE, next: NONE, order: 0, #[cfg(feature = "try")] oldest: 0, state: State::Free, used: false };
    let card = card.into_inner();
    let card = core::mem::replace(card, Card::nothing());
    let mut d = Disk {
        card, start, store, memory,
        pages: memory::list(count, |_| page),
        table: memory::list((count * 2).next_power_of_two(), |_| NONE),
        own: memory::list(files, |_| Own { times: 0, changed: 0, placeless: 0, asked: false, going: false }),
        hand: 0, changed: empty, wanted: empty, changed_count: 0, placeless: 0, order: 0,
        asked: Files { list: [(0, 0); FILES], count: 0 },
        going: Files { list: [(0, 0); FILES], count: 0 },
        more: false, all: false, latest: NEVER, step: Step::Idle, cursor: NONE, until_order: 0, moment: 0, begun: 0, ended: 0, kept: 0,
        flying: Flying::Nothing, list: [0; MOST], run: 0, rests: false, careful: 0, broken: false,
    };
    // A cut can leave blocks behind the end of a file.
    while let Some(id) = d.store.too_long() {
        let n = *d.store.node(id).map_err(say)?;
        match d.store.cut(id, n.size, n.time) {
            Ok(()) => {}
            Err(Error::Busy) => finish_store(&mut d)?,
            Err(e) => return Err(say(e)),
        }
    }
    Ok(d)
}

fn finish_store(d: &mut Disk) -> Result<(), (&'static str, &'static str)> {
    d.store.commit();
    while !d.store.is_clean() {
        (d.more, d.all) = (true, true);
        d.work();
        d.look();
        if d.broken {
            return Err(("the memory card does not work", ""));
        }
    }
    Ok(())
}

impl Disk {
    /* ---------- pages in memory ---------- */

    fn key(&self, file: u32) -> u64 {
        (self.own[file as usize].times as u64) << 32 | file as u64
    }

    /// Whether a page still belongs to a file. Else its number went to another one, or it was emptied.
    fn is_void(&self, i: u32) -> bool {
        let file = self.pages[i as usize].file;
        self.key(file as u32) != file
    }

    fn bytes(&self, i: u32) -> &'static mut [u8] {
        unsafe { core::slice::from_raw_parts_mut((self.memory + i as usize * PAGE + KOFF) as *mut u8, PAGE) }
    }

    fn place(&self, file: u64, block: u32) -> usize {
        let x = (file ^ (block as u64) << 20).wrapping_mul(0x9e37_79b9_7f4a_7c15);
        (x >> 40) as usize & (self.table.len() - 1)
    }

    fn find(&self, file: u32, block: u32) -> Option<u32> {
        let key = self.key(file);
        let mut i = self.table[self.place(key, block)];
        while i != NONE {
            let p = &self.pages[i as usize];
            if p.file == key && p.block == block {
                return Some(i);
            }
            i = p.same;
        }
        None
    }

    fn push(&mut self, changed: bool, i: u32) {
        let list = if changed { &mut self.changed } else { &mut self.wanted };
        let last = core::mem::replace(&mut list.last, i);
        if last == NONE {
            list.first = i;
        } else {
            self.pages[last as usize].next = i;
        }
        (self.pages[i as usize].before, self.pages[i as usize].next) = (last, NONE);
    }

    fn pull(&mut self, changed: bool, i: u32) {
        let Page { before, next, .. } = self.pages[i as usize];
        if changed && self.cursor == i {
            self.cursor = next;
        }
        let list = if changed { &mut self.changed } else { &mut self.wanted };
        if before == NONE {
            list.first = next;
        } else {
            self.pages[before as usize].next = next;
        }
        if next == NONE {
            list.last = before;
        } else {
            self.pages[next as usize].before = before;
        }
    }

    /// The page holds nothing any more. What it counted for is counted out by whoever made it void.
    fn free(&mut self, i: u32) {
        let p = self.pages[i as usize];
        match p.state {
            State::Changed => self.pull(true, i),
            State::Wanted => self.pull(false, i),
            _ => {}
        }
        let place = self.place(p.file, p.block);
        if self.table[place] == i {
            self.table[place] = p.same;
        } else {
            let mut at = self.table[place];
            while self.pages[at as usize].same != i {
                at = self.pages[at as usize].same;
            }
            self.pages[at as usize].same = p.same;
        }
        self.pages[i as usize].state = State::Free;
    }

    /// A page for a block. None while all are needed: some come back when the card has done something.
    fn new_page(&mut self, file: u32, block: u32, place: u32, state: State) -> Option<u32> {
        let mut found = None;
        // One that was not used since the last time round goes first. The look is short: any will do in the end.
        for _ in 0..LOOKS {
            let i = self.hand as u32;
            self.hand = (self.hand + 1) % self.pages.len();
            let used = core::mem::take(&mut self.pages[i as usize].used);
            match self.pages[i as usize].state {
                State::Free => {}
                State::Leaving { .. } | State::Coming => continue,
                _ if self.is_void(i) => self.free(i),
                State::Clean | State::Bad if used => {
                    found = found.or(Some(i));
                    continue;
                }
                State::Clean | State::Bad => self.free(i),
                // A card that takes nothing more never gets them, and readers must not wait behind them for ever. As
                // Linux does: what could not be written is forgotten, and fsync has said so.
                State::Changed if self.broken => self.lose(i),
                _ => continue,
            }
            found = Some(i);
            break;
        }
        let i = found?;
        if self.pages[i as usize].state != State::Free {
            self.free(i);
        }
        let key = self.key(file);
        let at = self.place(key, block);
        self.pages[i as usize] = Page { file: key, block, place, same: self.table[at], before: NONE, next: NONE, order: 0, #[cfg(feature = "try")] oldest: 0, state, used: true };
        self.table[at] = i;
        if state == State::Wanted {
            self.push(false, i);
        }
        Some(i)
    }

    /// The program changed a page.
    fn mark(&mut self, i: u32) {
        let Page { file, place, state, .. } = self.pages[i as usize];
        self.pages[i as usize].used = true;
        match state {
            State::Changed => return,
            State::Leaving { again: true } => return,
            State::Leaving { .. } => {
                let page = &mut self.pages[i as usize];
                (page.state, page.order) = (State::Leaving { again: true }, self.order);
                #[cfg(feature = "try")]
                (page.oldest = self.order);
                return;
            }
            _ => {}
        }
        let own = &mut self.own[file as u32 as usize];
        own.changed += 1;
        self.changed_count += 1;
        if place == NONE {
            own.placeless += 1;
            self.placeless += 1;
        }
        #[cfg(feature = "try")]
        (self.pages[i as usize].oldest = self.order);
        self.order += 1;
        (self.pages[i as usize].state, self.pages[i as usize].order) = (State::Changed, self.order);
        self.push(true, i);
        self.soon();
    }

    /// A page that was changed on its way to the card has to go there again. It does not count as changed only now, for a
    /// `sync` may have come in between: it goes before all others, as old as it is or older.
    fn goes_again(&mut self, i: u32) {
        let first = core::mem::replace(&mut self.changed.first, i);
        if first == NONE {
            self.changed.last = i;
        } else {
            self.pages[first as usize].before = i;
            self.pages[i as usize].order = self.pages[i as usize].order.min(self.pages[first as usize].order);
        }
        (self.pages[i as usize].before, self.pages[i as usize].next) = (NONE, first);
        self.soon();
    }

    /// There is something to keep: at the latest in a while.
    fn soon(&mut self) {
        self.latest = self.latest.min(since_start() + LATEST);
    }

    /// Asks for blocks of a file, unless they are there. True when all of them are.
    fn want(&mut self, file: u32, from: u32, count: u32) -> Result<bool, isize> {
        let (mut all, mut missed) = (true, None);
        let mut run = (None, 0); // where the store has the block, and how many go on like that
        for block in from..from + count {
            run = if run.1 > 1 { (run.0.map(|p: u32| p + 1), run.1 - 1) } else { (None, 0) };
            if let Some(i) = self.find(file, block) {
                self.pages[i as usize].used = true;
                match self.pages[i as usize].state {
                    State::Wanted | State::Coming => all = false,
                    State::Bad => {
                        self.free(i); // the next one who wants it makes the card try again
                        return Err(FAILED);
                    }
                    _ => {}
                }
                continue;
            }
            if run.1 == 0 {
                run = self.store.at(file, block);
            }
            if let Some(place) = run.0 {
                all = false;
                if self.new_page(file, block, place, State::Wanted).is_none() {
                    self.more_pages();
                    return Ok(false);
                }
                missed = Some(block);
            }
        }
        // Who begins at the start of a file, or goes on where the last read ended, will want what follows.
        let goes_on = from == 0 || self.find(file, from - 1).is_some();
        if let Some(last) = missed && goes_on && self.careful == 0 {
            for block in last + 1..(last + 1).saturating_add(AHEAD) {
                let (Some(place), None) = (self.store.at(file, block).0, self.find(file, block)) else { break };
                if self.new_page(file, block, place, State::Wanted).is_none() {
                    break;
                }
            }
        }
        if !all {
            self.work();
        }
        Ok(all)
    }

    /// Too many changed pages: they go to the card, and those who want some wait for that.
    fn more_pages(&mut self) {
        (self.more, self.all) = (true, true);
        self.work();
    }

    /* ---------- what programs do with a file ---------- */

    /// Pages that are free, but for those that changed pages will need; and all there are.
    pub fn room(&self) -> (u32, u32) {
        let (free, all) = self.store.room();
        (free - self.placeless as u32, all)
    }

    pub fn store(&mut self) -> &mut Store<'static> {
        &mut self.store
    }

    /// Reads a part of a file, piece by piece. AGAIN until all of it is in memory, so a program gets all it asked for.
    pub fn read(&mut self, file: u32, at: u64, size: usize, mut to: impl FnMut(usize, Option<&[u8]>, usize) -> Option<()>) -> Result<usize, isize> {
        let whole = self.store.node(file).map_err(code)?;
        if whole.is_folder() {
            return Err(-21);
        }
        let size = size.min(whole.size.saturating_sub(at).min(1 << 30) as usize);
        if size == 0 {
            return Ok(0);
        }
        let first = (at / PAGE as u64) as u32;
        let count = ((at + size as u64).div_ceil(PAGE as u64)) as u32 - first;
        if !self.want(file, first, count)? {
            return Err(AGAIN);
        }
        let mut done = 0;
        while done < size {
            let (block, within) = (((at + done as u64) / PAGE as u64) as u32, ((at + done as u64) % PAGE as u64) as usize);
            let n = (PAGE - within).min(size - done);
            let page = self.find(file, block).map(|i| &self.bytes(i)[within..within + n]); // None: nothing was ever written there
            if to(done, page, n).is_none() {
                return if done > 0 { Ok(done) } else { Err(BAD_ADDRESS) };
            }
            done += n;
        }
        Ok(done)
    }

    /// Writes a part of a file, piece by piece.
    pub fn write(&mut self, file: u32, at: u64, size: usize, mut from: impl FnMut(usize, &mut [u8]) -> Option<()>) -> Result<usize, isize> {
        let old = self.store.node(file).map_err(code)?;
        let (old_size, folder) = (old.size, old.is_folder());
        if folder {
            return Err(-21);
        }
        if size == 0 {
            return Ok(0);
        }
        let end = at.checked_add(size as u64).filter(|e| *e <= (NONE as u64 - 1) * PAGE as u64).ok_or(TOO_LARGE)?;
        self.works()?;
        if end > old_size && !self.open_end(file, old_size)? {
            return Err(AGAIN);
        }
        let (first, last) = ((at / PAGE as u64) as u32, ((end - 1) / PAGE as u64) as u32);
        // What stays of the first and the last page must be there before.
        for (block, part) in [(first, at % PAGE as u64 != 0 || end < (first as u64 + 1) * PAGE as u64), (last, end % PAGE as u64 != 0)] {
            if part && !self.want(file, block, 1)? {
                return Err(AGAIN);
            }
        }
        let count = (last - first + 1) as usize;
        if self.changed_count + count > MOST_CHANGED.min(self.pages.len() / 2) {
            self.more_pages();
            return Err(AGAIN);
        }
        // Behind its end a file has no place on the card: who adds to a long file does not ask the store, which walks
        // through all the file's pieces for the answer.
        let beyond = old_size.div_ceil(PAGE as u64) as u32;
        let placeless = |b: &u32| match self.find(file, *b).map(|i| &self.pages[i as usize]) {
            Some(p) => p.place == NONE && p.state != State::Changed,
            None => *b >= beyond || self.store.at(file, *b).0.is_none(),
        };
        let new = (first..=last).filter(placeless).count();
        if new > 0 && self.placeless + new + 64 > self.store.sure() as usize {
            // Perhaps some comes free: what programs gave back is free after the next commit, and pieces become one
            // when they are kept. Nothing else is worth waiting for.
            let (free, _) = self.store.room();
            let pieces = self.placeless > 0 && self.store.sure() < free;
            if !self.store.more_to_come() && !pieces {
                return Err(NO_ROOM);
            }
            self.more_pages();
            return Err(AGAIN);
        }
        let mut done = 0;
        while done < size {
            let now = at + done as u64;
            let (block, within) = ((now / PAGE as u64) as u32, (now % PAGE as u64) as usize);
            let n = (PAGE - within).min(size - done);
            let there = self.find(file, block);
            // Whether nothing of what the card has for this page is in memory yet.
            let fresh = there.is_none_or(|i| self.pages[i as usize].state == State::Wanted);
            let i = match there {
                Some(i) if matches!(self.pages[i as usize].state, State::Wanted) && n == PAGE => {
                    // It will be written as a whole: nobody needs what the card has.
                    self.pull(false, i);
                    self.pages[i as usize].state = State::Clean;
                    i
                }
                Some(i) if matches!(self.pages[i as usize].state, State::Wanted | State::Coming) => return if done > 0 { Ok(done) } else { Err(AGAIN) },
                Some(i) => i,
                None => {
                    debug_assert!(block < beyond || self.store.at(file, block).0.is_none(), "a place behind the end");
                    let place = if block >= beyond { NONE } else { self.store.at(file, block).0.unwrap_or(NONE) };
                    if place != NONE && n < PAGE {
                        // What stays of this page went from memory again, to make room for the others: it comes back first.
                        if done == 0 {
                            self.want(file, block, 1)?;
                        }
                        return if done > 0 { Ok(done) } else { Err(AGAIN) };
                    }
                    let Some(i) = self.new_page(file, block, place, State::Clean) else {
                        self.more_pages();
                        return if done > 0 { Ok(done) } else { Err(AGAIN) };
                    };
                    i
                }
            };
            let bytes = self.bytes(i);
            if there.is_none() && n < PAGE {
                bytes.fill(0); // a part of a page that was never written
            }
            if from(done, &mut bytes[within..within + n]).is_none() {
                if fresh {
                    self.free(i); // it holds what was in this memory before, perhaps of another file
                }
                return if done > 0 { Ok(done) } else { Err(BAD_ADDRESS) };
            }
            self.mark(i);
            done += n;
            self.store.grow(file, now + n as u64, date());
        }
        Ok(done)
    }

    /// Before a file grows: behind its end there may be anything on the card, in the last page that it uses. In memory
    /// there are zeros, and they must get there. False while that page is on its way.
    fn open_end(&mut self, file: u32, size: u64) -> Result<bool, isize> {
        if size % PAGE as u64 == 0 {
            return Ok(true);
        }
        let block = (size / PAGE as u64) as u32;
        if !self.want(file, block, 1)? {
            return Ok(false);
        }
        if let Some(i) = self.find(file, block) {
            self.mark(i);
        }
        Ok(true)
    }

    /// False when a part is done: the rest takes more visits, so that nobody waits long for the kernel.
    pub fn resize(&mut self, file: u32, size: u64) -> Result<bool, isize> {
        self.works()?;
        let old = self.store.node(file).map_err(code)?.size;
        if size > (NONE as u64 - 1) * PAGE as u64 {
            return Err(TOO_LARGE);
        }
        if size >= old {
            if size > old {
                if !self.open_end(file, old)? {
                    return Err(AGAIN);
                }
                if self.asked.count == FILES && !self.own[file as usize].asked {
                    self.ask(file)?; // which must not fail after the file has grown: the next try would find nothing to do
                }
                self.store.grow(file, size, date());
                self.ask(file)?;
            }
            return Ok(true);
        }
        let whole = size;
        let size = if size > 0 { size.max((old.saturating_sub(CUT * PAGE as u64)).next_multiple_of(PAGE as u64)) } else { 0 };
        let result = self.store.cut(file, size, date());
        self.heed(result)?;
        for f in self.going.list[..self.going.count].iter_mut().filter(|f| f.0 == file) {
            f.1 = f.1.min(size);
        }
        if size == 0 {
            self.void(file);
            return Ok(true);
        }
        let (keep, last) = (size.div_ceil(PAGE as u64) as u32, old.div_ceil(PAGE as u64) as u32);
        for block in keep..last {
            if let Some(i) = self.find(file, block) {
                self.lose(i);
            }
        }
        if size % PAGE as u64 != 0 && let Some(i) = self.find(file, keep - 1) && !matches!(self.pages[i as usize].state, State::Wanted | State::Coming) {
            self.bytes(i)[(size % PAGE as u64) as usize..].fill(0);
        }
        Ok(size == whole)
    }

    /// One page of a file goes.
    fn lose(&mut self, i: u32) {
        let p = self.pages[i as usize];
        if matches!(p.state, State::Changed | State::Leaving { .. }) {
            let own = &mut self.own[p.file as u32 as usize];
            (own.changed, self.changed_count) = (own.changed - 1, self.changed_count - 1);
            if p.place == NONE {
                (own.placeless, self.placeless) = (own.placeless - 1, self.placeless - 1);
            }
        }
        if matches!(p.state, State::Leaving { .. } | State::Coming) {
            // The card still uses the memory. No file has this key, so it is void.
            let place = self.place(p.file, p.block);
            let mut at = self.table[place];
            if at == i {
                self.table[place] = p.same;
            } else {
                while self.pages[at as usize].same != i {
                    at = self.pages[at as usize].same;
                }
                self.pages[at as usize].same = p.same;
            }
            let void = u64::MAX << 32 | p.file as u32 as u64;
            let place = self.place(void, p.block);
            (self.pages[i as usize].file, self.pages[i as usize].same) = (void, self.table[place]);
            self.table[place] = i;
        } else {
            self.free(i);
        }
    }

    /// All pages of a file go at once: nobody finds them any more.
    fn void(&mut self, file: u32) {
        let own = &mut self.own[file as usize];
        self.changed_count -= own.changed as usize;
        self.placeless -= own.placeless as usize;
        (own.times, own.changed, own.placeless) = (own.times.wrapping_add(1) & 0x7fff_ffff, 0, 0);
    }

    /// A file is no more, and its number may go to another one.
    fn gone(&mut self, file: u32) {
        self.void(file);
        for files in [&mut self.asked, &mut self.going] {
            files.list[..files.count].iter_mut().filter(|f| f.0 == file).for_each(|f| f.0 = NONE);
        }
        (self.own[file as usize].asked, self.own[file as usize].going) = (false, false);
    }

    pub fn let_go(&mut self, file: u32) {
        let last = self.store.node(file).is_ok_and(|n| n.users == 1 && !n.is_named());
        self.store.let_go(file);
        if last {
            self.gone(file);
        }
    }

    /// Once the card did not take something, nothing changes any more.
    fn works(&self) -> Result<(), isize> {
        if self.broken { Err(FAILED) } else { Ok(()) }
    }

    /// What the store said to a change. When it has no room for more, the card gets what there is.
    fn heed<T>(&mut self, result: Result<T, Error>) -> Result<T, isize> {
        match result {
            Ok(x) => {
                self.soon();
                Ok(x)
            }
            Err(Error::Busy) => {
                self.more = true;
                self.work();
                Err(AGAIN)
            }
            Err(e) => Err(code(e)),
        }
    }

    pub fn create(&mut self, folder: u32, name: &[u8], mode: u16) -> Result<u32, isize> {
        self.works()?;
        let result = self.store.create(folder, name, mode, date());
        self.heed(result)
    }

    pub fn set_mode(&mut self, file: u32, mode: u16) -> Result<(), isize> {
        self.works()?;
        let result = self.store.set_mode(file, mode);
        self.heed(result)
    }

    pub fn remove(&mut self, file: u32) -> Result<(), isize> {
        self.works()?;
        let used = self.store.node(file).map_err(code)?.users > 0;
        let before = self.store.before(file);
        let result = self.store.remove(file);
        self.heed(result)?;
        things::all().left_folder(file, before);
        if !used {
            self.gone(file);
        }
        Ok(())
    }

    pub fn rename(&mut self, file: u32, folder: u32, name: &[u8]) -> Result<(), isize> {
        self.works()?;
        let there = self.store.find(folder, name).filter(|there| *there != file);
        // What takes another file's place is on the card before: then there is the old one or the new one, never none.
        if there.is_some() && !self.is_kept(file) {
            self.ask(file)?;
            return Err(AGAIN);
        }
        let used = there.is_some_and(|t| self.store.node(t).is_ok_and(|n| n.users > 0));
        let before = [Some(file), there].map(|f| f.map(|f| (f, self.store.before(f))));
        let result = self.store.rename(file, folder, name);
        self.heed(result)?;
        for (f, before) in before.into_iter().flatten() {
            things::all().left_folder(f, before);
        }
        if let Some(there) = there && !used {
            self.gone(there);
        }
        Ok(())
    }

    /* ---------- keeping ---------- */

    /// Whether all of a file's content is on the card, and the store knows.
    fn is_kept(&self, file: u32) -> bool {
        let own = &self.own[file as usize];
        own.changed == 0 && !own.asked && !own.going && self.store.has_size(file)
    }

    /// The next round takes a file along.
    fn ask(&mut self, file: u32) -> Result<(), isize> {
        self.more = true;
        if !self.own[file as usize].asked {
            if self.asked.count == FILES {
                self.work();
                return Err(AGAIN);
            }
            self.asked.list[self.asked.count] = (file, 0);
            self.asked.count += 1;
            self.own[file as usize].asked = true;
        }
        self.work();
        Ok(())
    }

    /// Everything until now is to be kept: of a file, or only the names. The answer is the round to wait for, or 0 when
    /// nothing is left to do.
    pub fn keep(&mut self, file: Option<u32>) -> Result<u64, isize> {
        self.works()?;
        if self.step == Step::Idle && self.store.is_clean() && file.is_none_or(|f| self.is_kept(f)) {
            return Ok(0);
        }
        // Before it is asked for: with nothing under way it begins at once.
        let round = self.begun + 1;
        match file {
            Some(f) => self.ask(f)?,
            None => {
                self.more = true;
                self.work();
            }
        }
        Ok(round)
    }

    /// The same for everything there is. The answer is for `all_kept`.
    pub fn keep_all(&mut self) -> Result<u64, isize> {
        self.works()?;
        if self.step == Step::Idle && self.store.is_clean() && self.changed_count == 0 && self.asked.count == 0 {
            return Ok(0);
        }
        self.order += 1; // what a round must come to, also when no page is changed
        self.more_pages();
        Ok(self.order)
    }

    pub fn is_over(&self, round: u64) -> Result<bool, isize> {
        if self.ended >= round { Ok(true) } else if self.broken { Err(FAILED) } else { Ok(false) }
    }

    /// Whether all that was changed before `keep_all` gave this number is kept.
    pub fn all_kept(&self, order: u64) -> Result<bool, isize> {
        #[cfg(feature = "try")]
        for (i, p) in self.pages.iter().enumerate().filter(|_| self.kept >= order) {
            let waits = matches!(p.state, State::Changed | State::Leaving { .. }) && !self.is_void(i as u32);
            assert!(!waits || p.oldest >= order, "sync is done, and a page that changed before it is not on the card");
        }
        if self.kept >= order { Ok(true) } else if self.broken { Err(FAILED) } else { Ok(false) }
    }

    fn until(&self) -> u64 {
        if self.flying == Flying::Nothing && (self.rests || self.store.is_untidy()) {
            return 0; // at once, after others had their turn
        }
        if self.step == Step::Idle && !self.broken { self.card.until().min(self.latest) } else { self.card.until() }
    }

    /// Gives the card its next work, if it has none.
    fn work(&mut self) {
        let since = since_start();
        self.rests = false;
        self.store.tidy(TIDY);
        while self.flying == Flying::Nothing {
            if since_start() - since > ENOUGH {
                self.rests = true; // tick() goes on
                return;
            }
            // A round that is due begins beside any number of readers: else those who wait for it wait as long as two
            // readers keep the card busy in turn.
            if self.step == Step::Idle && !self.broken && (self.more || since_start() >= self.latest) {
                self.begin(since_start());
            }
            // Readers and a round take turns, so that both come to their end.
            if self.wanted.first != NONE && (self.step == Step::Idle || self.run >= RUN || self.broken) {
                self.run = 0;
                self.fetch();
                continue;
            }
            if self.broken {
                return; // what is there can still be read
            }
            match self.step {
                Step::Idle => return,
                Step::Pages => {
                    if !self.send() {
                        // shortcut: an SD card has what it says it has. A disk with a memory of its own is told here, and in
                        // Store below, to empty that.
                        (self.moment, self.step) = (self.store.moment(), Step::Tell(0));
                    }
                }
                Step::Tell(i) if i == self.going.count => {
                    self.step = Step::Store(Then::End(self.store.commit()));
                }
                Step::Tell(i) => {
                    let (file, size) = self.going.list[i];
                    let told = if file == NONE { Ok(true) } else { self.store.written_some(file, self.moment, size, date(), PIECES) };
                    match told {
                        Err(Error::Busy) => {
                            self.store.commit();
                            self.step = Step::Store(Then::Tell(i));
                        }
                        Err(Error::Broken) => self.breaks(),
                        Ok(false) => {} // there is more of it
                        _ => self.step = Step::Tell(i + 1),
                    }
                }
                Step::Store(_) if self.store.is_untidy() => return, // tick() goes on
                Step::Store(then) => match self.store.next() {
                    Io::Flush => self.store.done(true),
                    Io::Write { at, bytes } => {
                        let from = bytes.as_ptr() as usize - KOFF;
                        self.card.ask(true, self.start + at, bytes.len() / PAGE, |i| from + i * PAGE);
                        (self.flying, self.run) = (Flying::Store, self.run + 1);
                    }
                    Io::Nothing => match then {
                        Then::Send => self.step = Step::Pages,
                        Then::Tell(i) => self.step = Step::Tell(i),
                        Then::End(commit) => match self.store.is_kept(commit) {
                            Ok(true) => self.ends(),
                            _ => self.breaks(),
                        },
                    },
                },
            }
        }
    }

    fn begin(&mut self, now: u64) {
        core::mem::swap(&mut self.asked, &mut self.going);
        self.asked.count = 0;
        let all = core::mem::take(&mut self.all) || now >= self.latest;
        self.more = false;
        for i in 0..self.going.count {
            let file = self.going.list[i].0;
            if file != NONE {
                (self.own[file as usize].asked, self.own[file as usize].going) = (false, true);
            }
        }
        let mut left = false;
        if all {
            let mut i = self.changed.first;
            while i != NONE {
                let next = self.pages[i as usize].next;
                let file = self.pages[i as usize].file as u32;
                if self.is_void(i) {
                    self.free(i);
                } else if !self.own[file as usize].going {
                    if self.going.count == FILES {
                        left = true;
                        break;
                    }
                    self.going.list[self.going.count] = (file, 0);
                    self.going.count += 1;
                    self.own[file as usize].going = true;
                }
                i = next;
            }
        }
        for f in self.going.list[..self.going.count].iter_mut().filter(|f| f.0 != NONE) {
            f.1 = self.store.node(f.0).map_or(0, |n| n.size);
        }
        // What this round leaves has its own time.
        self.latest = if left { now } else if all { NEVER } else { self.latest };
        (self.cursor, self.until_order) = (self.changed.first, self.order);
        self.begun += 1;
        self.step = Step::Pages;
    }

    fn ends(&mut self) {
        for i in 0..self.going.count {
            if self.going.list[i].0 != NONE {
                self.own[self.going.list[i].0 as usize].going = false;
            }
        }
        self.going.count = 0;
        (self.ended, self.step) = (self.begun, Step::Idle);
        // The first of the list changed before all others. A round leaves files when there are more than it takes.
        let first = self.changed.first;
        self.kept = if first == NONE { self.until_order } else { self.until_order.min(self.pages[first as usize].order - 1) };
        if self.changed_count > 0 || !self.store.is_clean() {
            self.soon();
        }
        things::all().changed |= CHANGED;
    }

    fn breaks(&mut self) {
        say!("the memory card can no longer be written: from now on nothing is kept");
        self.broken = true;
        things::all().changed |= CHANGED;
    }

    /// Sends the next changed pages of this round that lie together. False when there are none.
    fn send(&mut self) -> bool {
        loop {
            let i = self.cursor;
            if i == NONE || self.pages[i as usize].order > self.until_order {
                return false;
            }
            if self.is_void(i) {
                self.free(i);
                continue;
            }
            let Page { file, block, place, next, .. } = self.pages[i as usize];
            let file = file as u32;
            if !self.own[file as usize].going {
                self.cursor = next;
                continue;
            }
            let ready = |d: &Disk, block: u32| {
                d.find(file, block).filter(|i| d.pages[*i as usize].state == State::Changed && d.pages[*i as usize].order <= d.until_order)
            };
            let place = if place != NONE {
                place
            } else {
                // Places for all that follow in the file and have none.
                let mut n = 1;
                while n < MOST as u32 && ready(self, block + n).is_some_and(|i| self.pages[i as usize].place == NONE) {
                    n += 1;
                }
                let Ok((start, n)) = self.store.allocate(file, block, n) else {
                    // write() makes sure that there is room, but files that are cut need some of it for a while.
                    if self.store.more_to_come() {
                        self.store.commit();
                        self.step = Step::Store(Then::Send);
                    } else {
                        self.breaks();
                    }
                    return true;
                };
                for k in 0..n {
                    let i = self.find(file, block + k).unwrap();
                    self.pages[i as usize].place = start + k;
                }
                self.own[file as usize].placeless -= n;
                self.placeless -= n as usize;
                start
            };
            let mut count = 0;
            while count < MOST && let Some(i) = ready(self, block + count as u32) && self.pages[i as usize].place == place + count as u32 {
                self.pull(true, i);
                self.pages[i as usize].state = State::Leaving { again: false };
                self.list[count] = i;
                count += 1;
            }
            self.fly(true, place, count);
            return true;
        }
    }

    /// Lets the card read the first pages that are wanted.
    fn fetch(&mut self) {
        let first = self.wanted.first;
        if self.is_void(first) {
            return self.free(first);
        }
        let place = self.pages[first as usize].place;
        let mut count = 0;
        while count < if self.careful > 0 { 1 } else { MOST } {
            let i = self.wanted.first;
            if i == NONE || self.pages[i as usize].place != place + count as u32 || self.is_void(i) {
                break;
            }
            self.pull(false, i);
            self.pages[i as usize].state = State::Coming;
            self.list[count] = i;
            count += 1;
        }
        self.fly(false, place, count);
    }

    fn fly(&mut self, write: bool, place: u32, count: usize) {
        let (memory, list) = (self.memory, &self.list);
        self.card.ask(write, self.start + place, count, |i| memory + list[i] as usize * PAGE);
        self.flying = Flying::Pages(count);
        if write {
            self.run += 1;
        }
    }

    /// Looks whether the card is done.
    fn look(&mut self) {
        let end = self.card.look();
        if end == End::NotYet {
            return;
        }
        let ok = end == End::Done;
        match core::mem::replace(&mut self.flying, Flying::Nothing) {
            Flying::Nothing => {}
            Flying::Store => {
                self.store.done(ok);
                if !ok {
                    self.breaks();
                }
            }
            Flying::Pages(count) => {
                let writes = matches!(self.pages[self.list[0] as usize].state, State::Leaving { .. });
                // One bad place spoils the whole request: then each page is asked for alone.
                let once_more = !ok && !writes && count > 1;
                self.careful = if ok || writes { self.careful.saturating_sub(!writes as u32) } else { 1024 };
                for k in 0..count {
                    let i = self.list[k];
                    if once_more && !self.is_void(i) {
                        self.pages[i as usize].state = State::Wanted;
                        self.push(false, i);
                    } else {
                        self.arrives(i, ok);
                    }
                }
                if !ok && writes {
                    self.breaks();
                }
                things::all().changed |= CHANGED;
            }
        }
        self.work();
    }

    fn arrives(&mut self, i: u32, ok: bool) {
        let Page { file, block, state, .. } = self.pages[i as usize];
        if self.is_void(i) {
            return self.free(i);
        }
        let file = file as u32 as usize;
        self.pages[i as usize].state = match state {
            State::Leaving { again: true } => State::Changed,
            State::Leaving { .. } => {
                self.own[file].changed -= 1;
                self.changed_count -= 1;
                State::Clean
            }
            _ if !ok => State::Bad,
            _ => {
                let bytes = self.bytes(i);
                memory::share(bytes.as_ptr(), PAGE, true);
                // Behind its end the card may have anything.
                let end = self.store.node(file as u32).map_or(0, |n| n.size).saturating_sub(block as u64 * PAGE as u64);
                bytes[end.min(PAGE as u64) as usize..].fill(0);
                State::Clean
            }
        };
        if state == (State::Leaving { again: true }) {
            self.goes_again(i);
        }
    }

    /// Whether the counts are right. For the kernel that os/try breaks.
    #[cfg(feature = "try")]
    pub fn audit(&self) {
        let (mut changed, mut placeless, mut flying) = (0, 0, 0);
        for (i, p) in self.pages.iter().enumerate().filter(|(_, p)| p.state != State::Free) {
            flying += matches!(p.state, State::Leaving { .. } | State::Coming) as usize;
            if self.is_void(i as u32) {
                continue;
            }
            assert_eq!(self.find(p.file as u32, p.block), Some(i as u32), "a page that nobody finds");
            if matches!(p.state, State::Changed | State::Leaving { .. }) {
                changed += 1;
                placeless += (p.place == NONE) as usize;
            }
            assert!(p.place == NONE || self.store.at(p.file as u32, p.block).0 == Some(p.place), "a page with another's place");
        }
        assert_eq!((changed, placeless), (self.changed_count, self.placeless), "changed pages");
        assert_eq!(flying, if let Flying::Pages(n) = self.flying { n } else { 0 }, "pages on their way");
    }
}
