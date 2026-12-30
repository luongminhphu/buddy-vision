//! What a program holds by number: files, the console, pipes between programs, connections, counters, and lists of things
//! to watch.
use crate::{Console, disk, lent, sockets};
use crate::memory::{self, PAGE};
use crate::program::{AGAIN, BAD_NUMBER, Cell, FULL, NOT_ALLOWED, NO_MEMORY, NO_READER, WRONG};
use crate::turns::PROGRAMS;

const THINGS: usize = 4096;
const PIPES: usize = 1024; // a connection inside the machine takes two
const LISTS: usize = 64;
const WATCHED: usize = 4096; // in all lists together

/// How much one program may make, so that one that goes wrong leaves enough for the others.
const MOST: [usize; 4] = [THINGS / 2, PIPES / 2, LISTS / 4, net::SOCKETS / 4 * 3];

pub const IN: u32 = 1;
pub const OUT: u32 = 4;
pub const FAILED: u32 = 8;
pub const ENDED: u32 = 16;
/// The other will send no more.
pub const OTHER_ENDED: u32 = 1 << 13;
const ONLY_CHANGES: u32 = 1 << 31;
const ONCE: u32 = 1 << 30;

#[derive(Clone, Copy)]
pub enum Kind {
    Free,
    File { data: &'static [u8], at: usize },
    /// Words that the kernel made when it was opened, on a page of their own.
    Made { page: usize, size: usize, at: usize },
    Console,
    Nothing,
    FromPipe(usize),
    ToPipe(usize),
    Socket(usize),
    Count(u64),
    Watch(usize),
    /// A file or a folder of the memory card. In a folder, `at` says what was listed last.
    Kept { file: u32, at: u64, how: u8 },
    /// A card that the program drives itself, or what that card may reach.
    Lent(lent::Part),
}

// What may be done with a Kept.
pub const MAY_READ: u8 = 1;
pub const MAY_WRITE: u8 = 2;
pub const AT_END: u8 = 4;
pub const FOLDER: u8 = 8;
/// In a folder: 0 and 1 are itself and the one above, and what is in it comes from here on, by its number.
pub const LISTED: u64 = 1 << 62;

pub struct Thing {
    pub kind: Kind,
    pub users: usize,
    pub patient: bool, // whether a program waits when there is nothing to do
    maker: Maker,
    watched: usize, // the first of its places in lists
}

/// A program by its place among the others, and by its number: the place goes to another one later.
type Maker = (usize, usize);

struct Pipe {
    pages: [usize; 16],
    read: usize, // bytes since the start; what is between read and written waits in the pages, as in a ring
    written: usize,
    open: [bool; 2],   // to read, to write
    ends: [usize; 2],  // the things that are its ends, or NONE as long as nobody holds one yet
    maker: Maker,
}

const RING: usize = 16 * PAGE;
pub const NONE: usize = usize::MAX;

/// A thing on a list.
#[derive(Clone, Copy)]
struct Watched {
    list: usize,
    number: usize, // the program's
    thing: usize,
    what: u32,
    word: u64,
    next: usize, // the next place of the same thing
    before: usize, // and the one before it, so that one leaves without a walk through all
    ready: bool, // it stands in the second row too
    beside: [[usize; 2]; 2], // before and after it, in each row
}

/// Two rows: all that is on it, and what may be ready. So nobody has to go through all to find the few.
#[derive(Clone, Copy)]
struct List {
    thing: usize,
    rows: [[usize; 2]; 2], // the first and the last of each
    ready: usize,
}

const ALL_OF_IT: usize = 0;
const READY: usize = 1;

/// The numbers of the places in a list that are free.
struct Free {
    list: &'static mut [u16],
    count: usize,
}

impl Free {
    fn new(size: usize) -> Free {
        Free { list: memory::list(size, |i| (size - 1 - i) as u16), count: size }
    }

    fn take(&mut self) -> Option<usize> {
        self.count = self.count.checked_sub(1)?;
        Some(self.list[self.count] as usize)
    }

    fn give(&mut self, i: usize) {
        self.list[self.count] = i as u16;
        self.count += 1;
    }
}

pub struct All {
    things: &'static mut [Thing],
    free: Free,
    pipes: &'static mut [Pipe],
    free_pipes: Free,
    lists: &'static mut [List],
    free_lists: Free,
    watched: &'static mut [Watched],
    free_watched: Free,
    pub changed: u128, // what changed since the scheduler last looked, each thing by its bit
    maker: Maker,  // the program that asks now
    made: [(usize, [usize; 4]); PROGRAMS], // how much each has of what it made, by the program's number
    pages: usize, // of words that the kernel made
}

/// The bit of the console, and the one for programs that end.
pub const CONSOLE: u128 = 1 << 126;
pub const PROGRAM: u128 = 1 << 127;
/// And the one for the memory card.
pub const DISK: u128 = 1 << 125;
/// And the one for the slot of a Raspberry Pi, when it has started.
pub const SLOT: u128 = 1 << 124;

/// Everything else shares the other bits, so a thread is now and then woken for nothing, but never missed.
fn bit(i: usize) -> u128 {
    1 << (i % 124)
}

static ALL: Cell<Option<All>> = Cell::new(None);

pub fn all() -> &'static mut All {
    ALL.get().as_mut().unwrap()
}

pub fn start() {
    *ALL.get() = Some(All {
        things: memory::list(THINGS, |_| Thing { kind: Kind::Free, users: 0, patient: true, maker: (0, 0), watched: NONE }),
        free: Free::new(THINGS),
        pipes: memory::list(PIPES, |_| Pipe { pages: [0; 16], read: 0, written: 0, open: [false; 2], ends: [NONE; 2], maker: (0, 0) }),
        free_pipes: Free::new(PIPES),
        lists: memory::list(LISTS, |_| List { thing: NONE, rows: [[NONE; 2]; 2], ready: 0 }),
        free_lists: Free::new(LISTS),
        watched: memory::list(WATCHED, |_| Watched { list: 0, number: 0, thing: NONE, what: 0, word: 0, next: NONE, before: NONE, ready: false, beside: [[NONE; 2]; 2] }),
        free_watched: Free::new(WATCHED),
        changed: 0,
        maker: (0, 0),
        made: [(0, [0; 4]); PROGRAMS],
        pages: 0,
    });
}

const PLAIN: usize = 0;
const PIPE: usize = 1;

fn sort(kind: &Kind) -> usize {
    match kind {
        Kind::Watch(_) => 2,
        Kind::Socket(_) => 3,
        _ => PLAIN,
    }
}

impl All {
    /// How often things are held. Only for trying.
    #[cfg(feature = "try")]
    pub fn uses(&self) -> usize {
        self.things.iter().map(|t| t.users).sum()
    }

    /// How many things, and how many pages in them, are in use.
    pub fn in_use(&self) -> (usize, usize) {
        (THINGS - self.free.count, (PIPES - self.free_pipes.count) * 16 + self.pages)
    }

    /// The program that asks from now on, by its place and its number.
    pub fn asks(&mut self, place: usize, number: usize) {
        self.maker = (place, number);
        if self.made[place].0 != number {
            self.made[place] = (number, [0; 4]);
        }
    }

    fn counts(&mut self, sort: usize) -> Result<Maker, isize> {
        let made = &mut self.made[self.maker.0].1[sort];
        if *made >= MOST[sort] {
            return Err(FULL);
        }
        *made += 1;
        Ok(self.maker)
    }

    fn counts_no_more(&mut self, maker: Maker, sort: usize) {
        if self.made[maker.0].0 == maker.1 {
            self.made[maker.0].1[sort] -= 1;
        }
    }

    pub fn new(&mut self, kind: Kind, patient: bool) -> Result<usize, isize> {
        let maker = self.counts(sort(&kind))?;
        let Some(i) = self.free.take() else {
            self.counts_no_more(maker, sort(&kind));
            return Err(FULL);
        };
        self.things[i] = Thing { kind, users: 1, patient, maker, watched: NONE };
        Ok(i)
    }

    pub fn thing(&mut self, i: usize) -> &mut Thing {
        &mut self.things[i]
    }

    /// What a thread waits for when it waits for this thing: the changes that can make it ready.
    pub fn waits_for(&self, i: usize) -> u128 {
        match self.things[i].kind {
            Kind::Console => CONSOLE,
            Kind::Kept { .. } => DISK,
            _ => bit(i),
        }
    }

    /// Something can be done with it now that could not before.
    pub fn touch(&mut self, i: usize) {
        if i != NONE {
            self.changed |= bit(i);
            self.tell_lists(i);
        }
    }

    fn tell_lists(&mut self, i: usize) {
        let mut at = if i == NONE { NONE } else { self.things[i].watched };
        while at != NONE {
            self.may_be_ready(at);
            at = self.watched[at].next;
        }
    }

    /* ---------- pipes ---------- */

    /// Whether a short write would have to be cut in two. Linux promises that up to a page arrives in one piece.
    pub fn would_cut(&self, i: usize, size: usize) -> bool {
        match self.things[i].kind {
            Kind::ToPipe(p) => self.pipes[p].open[0] && size <= PAGE && RING - (self.pipes[p].written - self.pipes[p].read) < size,
            _ => false,
        }
    }

    /// One with both ends open, which belong to nothing yet.
    pub fn new_pipe(&mut self) -> Result<usize, isize> {
        let maker = self.counts(PIPE)?;
        let i = match self.free_pipes.take() {
            Some(i) => i,
            None => {
                self.counts_no_more(maker, PIPE);
                return Err(FULL);
            }
        };
        let mut pages = [0; 16];
        for k in 0..16 {
            match memory::take() {
                Some(page) => pages[k] = page,
                None => {
                    pages[..k].iter().for_each(|p| memory::give(*p));
                    self.free_pipes.give(i);
                    self.counts_no_more(maker, PIPE);
                    return Err(NO_MEMORY);
                }
            }
        }
        self.pipes[i] = Pipe { pages, read: 0, written: 0, open: [true; 2], ends: [NONE; 2], maker };
        Ok(i)
    }

    /// From now on this thing hears what happens at an end: 0 is the one to read from, 1 the one to write to.
    pub fn is_end(&mut self, p: usize, end: usize, thing: usize) {
        self.pipes[p].ends[end] = thing;
    }

    pub fn close_end(&mut self, p: usize, end: usize) {
        let pipe = &mut self.pipes[p];
        (pipe.open[end], pipe.ends[end]) = (false, NONE);
        let other = pipe.ends[1 - end];
        if pipe.open == [false; 2] {
            pipe.pages.iter().for_each(|p| memory::give(*p));
            let maker = pipe.maker;
            self.free_pipes.give(p);
            self.counts_no_more(maker, PIPE);
        }
        self.touch(other);
    }

    /// Its two ends: to read from, to write to.
    pub fn pipe(&mut self, patient: bool) -> Result<[usize; 2], isize> {
        let p = self.new_pipe()?;
        let ends = self.new(Kind::FromPipe(p), patient).and_then(|from| match self.new(Kind::ToPipe(p), patient) {
            Ok(to) => Ok([from, to]),
            Err(e) => {
                self.close(from);
                Err(e)
            }
        });
        match ends {
            Ok(ends) => self.pipes[p].ends = ends,
            Err(_) => {
                if self.pipes[p].open[0] {
                    self.close_end(p, 0);
                }
                self.close_end(p, 1);
            }
        }
        ends
    }

    pub fn read_pipe(&mut self, which: usize, to: &mut [u8]) -> Result<usize, isize> {
        let p = &mut self.pipes[which];
        let (n, room) = (to.len().min(p.written - p.read), RING - (p.written - p.read));
        if n == 0 && p.open[1] && !to.is_empty() {
            return Err(AGAIN);
        }
        ring(&p.pages, p.read, n, |at, page| to[at..at + page.len()].copy_from_slice(page));
        p.read += n;
        // Who waits to write goes on once a page is free, not for every few bytes: whoever waits began when there
        // was less. (Linux does the same.)
        if room < PAGE && room + n >= PAGE {
            let other = p.ends[1];
            self.touch(other);
        }
        Ok(n)
    }

    pub fn write_pipe(&mut self, which: usize, from: &[u8]) -> Result<usize, isize> {
        let p = &mut self.pipes[which];
        if !p.open[0] {
            return Err(NO_READER);
        }
        let (n, empty, other) = (from.len().min(RING - (p.written - p.read)), p.written == p.read, p.ends[0]);
        if n == 0 && !from.is_empty() {
            return Err(AGAIN);
        }
        ring(&p.pages, p.written, n, |at, page| page.copy_from_slice(&from[at..at + page.len()]));
        p.written += n;
        // Who waits to read began when nothing was there. Only a list may want to hear of each piece.
        if n > 0 && empty {
            self.touch(other);
        } else if n > 0 {
            self.tell_lists(other);
        }
        Ok(n)
    }

    /// How much waits in it, and whether more may come.
    pub fn in_pipe(&self, p: usize) -> (usize, bool) {
        (self.pipes[p].written - self.pipes[p].read, self.pipes[p].open[1])
    }

    /// Whether there is room for more, and whether anyone would read it.
    pub fn room_in_pipe(&self, p: usize) -> (bool, bool) {
        (RING - (self.pipes[p].written - self.pipes[p].read) >= PAGE, self.pipes[p].open[0])
    }

    /* ---------- the end of a thing ---------- */

    pub fn close(&mut self, i: usize) {
        self.things[i].users -= 1;
        if self.things[i].users > 0 {
            return;
        }
        while self.things[i].watched != NONE {
            self.watch_no_more(self.things[i].watched);
        }
        let (kind, maker) = (self.things[i].kind, self.things[i].maker);
        self.things[i].kind = Kind::Free;
        self.free.give(i);
        self.counts_no_more(maker, sort(&kind));
        match kind {
            Kind::FromPipe(p) => self.close_end(p, 0),
            Kind::ToPipe(p) => self.close_end(p, 1),
            Kind::Socket(s) => sockets::close(s, self),
            Kind::Made { page, .. } => {
                memory::give(page);
                self.pages -= 1;
            }
            Kind::Watch(w) => {
                while self.lists[w].rows[ALL_OF_IT][0] != NONE {
                    self.watch_no_more(self.lists[w].rows[ALL_OF_IT][0]);
                }
                self.free_lists.give(w);
            }
            Kind::Kept { file, .. } => {
                if let Some(d) = disk::get() {
                    d.let_go(file);
                }
            }
            Kind::Lent(part) => lent::close(part),
            _ => {}
        }
    }

    /// A file that is nowhere: what it says is written when it is opened.
    pub fn made(&mut self, patient: bool, write: impl FnOnce(&mut Words) -> Result<(), isize>) -> Result<usize, isize> {
        let page = memory::take().ok_or(NO_MEMORY)?;
        let mut words = Words { to: unsafe { core::slice::from_raw_parts_mut((page + crate::KOFF) as *mut u8, PAGE) }, size: 0 };
        write(&mut words).inspect_err(|_| memory::give(page))?;
        let size = words.size;
        self.new(Kind::Made { page, size, at: 0 }, patient).inspect(|_| self.pages += 1).inspect_err(|_| memory::give(page))
    }

    /// Something leaves its folder. Who lists that folder and has come to it goes on from what is before it.
    pub fn left_folder(&mut self, file: u32, before: Option<u32>) {
        for t in self.things.iter_mut().filter(|t| t.users > 0) {
            if let Kind::Kept { at, .. } = &mut t.kind && *at == LISTED + file as u64 {
                *at = before.map_or(LISTED - 1, |b| LISTED + b as u64);
            }
        }
    }

    /// Reads into one piece of memory. 0 is the end; AGAIN means that there is nothing yet.
    pub fn read(&mut self, i: usize, to: &mut [u8]) -> Result<usize, isize> {
        match &mut self.things[i].kind {
            Kind::File { data, at } => {
                let rest = &data[(*at).min(data.len())..];
                let n = to.len().min(rest.len());
                to[..n].copy_from_slice(&rest[..n]);
                *at += n;
                Ok(n)
            }
            Kind::Made { page, size, at } => {
                let all = unsafe { core::slice::from_raw_parts((*page + crate::KOFF) as *const u8, *size) };
                let rest = &all[(*at).min(*size)..];
                let n = to.len().min(rest.len());
                to[..n].copy_from_slice(&rest[..n]);
                *at += n;
                Ok(n)
            }
            Kind::FromPipe(which) => {
                let which = *which;
                self.read_pipe(which, to)
            }
            Kind::Count(n) => {
                if to.len() < 8 {
                    return Err(WRONG);
                }
                if *n == 0 {
                    return Err(AGAIN);
                }
                to[..8].copy_from_slice(&n.to_le_bytes());
                *n = 0;
                self.touch(i);
                lent::looked(i);
                Ok(8)
            }
            Kind::Nothing => Ok(0),
            _ => Err(BAD_NUMBER),
        }
    }

    pub fn write(&mut self, i: usize, from: &[u8]) -> Result<usize, isize> {
        match &mut self.things[i].kind {
            Kind::Console => match Console.later(from) {
                0 if !from.is_empty() => Err(AGAIN), // until the port has taken some: the scheduler says so
                n => Ok(n),
            },
            Kind::Nothing => Ok(from.len()),
            Kind::ToPipe(which) => {
                let which = *which;
                self.write_pipe(which, from)
            }
            Kind::Count(n) => {
                let more = u64::from_le_bytes(from.get(..8).ok_or(WRONG)?.try_into().unwrap());
                *n = n.checked_add(more).filter(|n| *n < u64::MAX).ok_or(AGAIN)?;
                self.touch(i);
                Ok(8)
            }
            _ => Err(BAD_NUMBER),
        }
    }

    /// One more, from the kernel itself. Like Linux, it stops before the highest number.
    pub fn count(&mut self, i: usize) {
        if let Kind::Count(n) = &mut self.things[i].kind {
            *n = n.saturating_add(1).min(u64::MAX - 1);
            self.touch(i);
        }
    }

    /// What can be done with it now.
    pub fn ready(&self, i: usize) -> u32 {
        match &self.things[i].kind {
            Kind::FromPipe(p) => {
                let (there, open) = self.in_pipe(*p);
                (if there > 0 { IN } else { 0 }) | if open { 0 } else { ENDED }
            }
            Kind::ToPipe(p) => {
                let (room, open) = self.room_in_pipe(*p);
                (if room { OUT } else { 0 }) | if open { 0 } else { FAILED }
            }
            Kind::Socket(s) => sockets::ready(*s, self),
            Kind::Count(n) => if *n > 0 { IN | OUT } else { OUT },
            Kind::Watch(w) => if self.lists[*w].ready > 0 { IN } else { 0 },
            _ => IN | OUT,
        }
    }

    /* ---------- lists of things to watch ---------- */

    pub fn watch(&mut self) -> Result<usize, isize> {
        let w = self.free_lists.take().ok_or(FULL)?;
        let i = self.new(Kind::Watch(w), true).inspect_err(|_| self.free_lists.give(w))?;
        self.lists[w] = List { thing: i, rows: [[NONE; 2]; 2], ready: 0 };
        Ok(i)
    }

    fn list(&self, i: usize) -> Result<usize, isize> {
        match self.things[i].kind {
            Kind::Watch(w) => Ok(w),
            _ => Err(WRONG),
        }
    }

    fn put_last(&mut self, row: usize, at: usize) {
        let list = &mut self.lists[self.watched[at].list];
        let last = core::mem::replace(&mut list.rows[row][1], at);
        self.watched[at].beside[row] = [last, NONE];
        match last {
            NONE => list.rows[row][0] = at,
            _ => self.watched[last].beside[row][1] = at,
        }
        if row == READY {
            (self.watched[at].ready, list.ready) = (true, list.ready + 1);
        }
    }

    fn take_out(&mut self, row: usize, at: usize) {
        let list = &mut self.lists[self.watched[at].list];
        let [before, after] = self.watched[at].beside[row];
        match before {
            NONE => list.rows[row][0] = after,
            _ => self.watched[before].beside[row][1] = after,
        }
        match after {
            NONE => list.rows[row][1] = before,
            _ => self.watched[after].beside[row][0] = before,
        }
        if row == READY {
            (self.watched[at].ready, list.ready) = (false, list.ready - 1);
        }
    }

    fn may_be_ready(&mut self, at: usize) {
        if !self.watched[at].ready {
            self.put_last(READY, at);
        }
        self.changed |= bit(self.lists[self.watched[at].list].thing);
    }

    fn watch_no_more(&mut self, at: usize) {
        let Watched { thing, next, before, ready, .. } = self.watched[at];
        if ready {
            self.take_out(READY, at);
        }
        self.take_out(ALL_OF_IT, at);
        match before {
            NONE => self.things[thing].watched = next,
            _ => self.watched[before].next = next,
        }
        if next != NONE {
            self.watched[next].before = before;
        }
        self.free_watched.give(at);
    }

    /// Adds (1), removes (2) or changes (3) what a list watches.
    pub fn set_watch(&mut self, list: usize, how: usize, number: usize, thing: usize, what: u32, word: u64) -> Result<(), isize> {
        let list = self.list(list)?;
        // shortcut: no lists of lists
        if !matches!(self.things[thing].kind, Kind::FromPipe(_) | Kind::ToPipe(_) | Kind::Count(_) | Kind::Socket(_)) {
            return Err(NOT_ALLOWED);
        }
        let (mut at, mut places) = (self.things[thing].watched, 0);
        while at != NONE && (self.watched[at].list, self.watched[at].number) != (list, number) {
            (at, places) = (self.watched[at].next, places + 1);
        }
        match (how, at) {
            // One thing in so many places at most: whatever happens to it is told to each of them in one visit.
            (1, NONE) if places >= PLACES => return Err(-28),
            (1, NONE) => {
                at = self.free_watched.take().ok_or(-28isize)?;
                let next = core::mem::replace(&mut self.things[thing].watched, at);
                if next != NONE {
                    self.watched[next].before = at;
                }
                self.watched[at] = Watched { list, number, thing, what: 0, word, next, before: NONE, ready: false, beside: [[NONE; 2]; 2] };
                self.put_last(ALL_OF_IT, at);
            }
            (1, _) => return Err(-17),
            (2 | 3, NONE) => return Err(-2),
            (2, _) => {
                self.watch_no_more(at);
                return Ok(());
            }
            (3, _) => {}
            _ => return Err(WRONG),
        }
        (self.watched[at].what, self.watched[at].word) = (what | FAILED | ENDED, word);
        if self.ready(thing) & self.watched[at].what != 0 {
            self.may_be_ready(at); // whatever is there now counts as new
        }
        Ok(())
    }

    /// Tells which of the watched things are ready, up to a number of them.
    pub fn watched(&mut self, list: usize, most: usize, mut tell: impl FnMut(usize, u32, u64) -> Option<()>) -> Result<Option<usize>, isize> {
        let (thing, list) = (list, self.list(list)?);
        let mut n = 0;
        // Each at most once: those that stay ready go to the end, behind the ones that have waited for longer.
        let there = self.lists[list].ready;
        for looked in 0..there {
            if n == most {
                break;
            }
            if looked == LOOKS {
                self.changed |= bit(thing); // the rest in another visit
                break;
            }
            let at = self.lists[list].rows[READY][0];
            self.take_out(READY, at);
            let Watched { thing, what, word, .. } = self.watched[at];
            let now = self.ready(thing) & what;
            if now == 0 {
                continue; // when that changes, it comes back
            }
            if tell(n, now, word).is_none() {
                self.put_last(READY, at);
                return Ok(None);
            }
            n += 1;
            if what & ONCE != 0 {
                self.watched[at].what = 0; // until the program asks for it again
            } else if what & ONLY_CHANGES == 0 {
                self.put_last(READY, at);
            }
        }
        Ok(Some(n))
    }

    /// Whether the lists agree with one another. Only for trying.
    #[cfg(feature = "try")]
    pub fn audit(&self) {
        let mut on = 0;
        for (w, list) in self.lists.iter().enumerate() {
            let there = list.thing != NONE && matches!(self.things[list.thing].kind, Kind::Watch(x) if x == w);
            for row in 0..if there { 2 } else { 0 } {
                let (mut at, mut before, mut count) = (list.rows[row][0], NONE, 0);
                while at != NONE {
                    let e = &self.watched[at];
                    assert!(e.list == w && e.beside[row][0] == before && (row == ALL_OF_IT || e.ready), "a row of a list");
                    assert!(self.things[e.thing].users > 0, "a watched thing that is gone");
                    (before, at, count) = (at, e.beside[row][1], count + 1);
                }
                assert!(list.rows[row][1] == before && (row == ALL_OF_IT || count == list.ready), "the end of a row");
                on += if row == ALL_OF_IT { count } else { 0 };
            }
        }
        let of_things: usize = self.things.iter().filter(|t| t.users > 0).map(|t| core::iter::successors(Some(t.watched).filter(|a| *a != NONE), |a| Some(self.watched[*a].next).filter(|a| *a != NONE)).count()).sum();
        assert!(on == WATCHED - self.free_watched.count && on == of_things, "places in lists");
        assert_eq!(self.things.iter().filter(|t| t.users > 0).count(), THINGS - self.free.count, "free things");
        let of_card = |t: &&Thing| t.users > 0 && matches!(t.kind, Kind::Lent(_));
        lent::audit(self.things.iter().filter(of_card).count());
        for (place, (number, made)) in self.made.iter().enumerate() {
            let own = |s: usize| self.things.iter().filter(|t| t.users > 0 && t.maker == (place, *number) && sort(&t.kind) == s).count();
            assert!([0, 2, 3].iter().all(|s| made[*s] == own(*s)), "what a program made");
        }
    }
}

/// How many of a list that may be ready are looked at in one visit.
const LOOKS: usize = 512;
/// In how many places of lists one thing may be.
const PLACES: usize = 64;

/// Writes into a page, and what does not fit is lost.
pub struct Words {
    to: &'static mut [u8],
    size: usize,
}

impl core::fmt::Write for Words {
    fn write_str(&mut self, s: &str) -> core::fmt::Result {
        let n = s.len().min(self.to.len() - self.size);
        self.to[self.size..self.size + n].copy_from_slice(&s.as_bytes()[..n]);
        self.size += n;
        Ok(())
    }
}

/// Hands over the pages of a ring from a place on, piece by piece, each with its place in the whole.
fn ring(pages: &[usize; 16], from: usize, size: usize, mut f: impl FnMut(usize, &mut [u8])) {
    let mut done = 0;
    while done < size {
        let at = (from + done) % RING;
        let n = (PAGE - at % PAGE).min(size - done);
        f(done, unsafe { core::slice::from_raw_parts_mut((pages[at / PAGE] + at % PAGE + crate::KOFF) as *mut u8, n) });
        done += n;
    }
}
