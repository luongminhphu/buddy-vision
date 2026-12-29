//! What a program holds by number: files, the console, pipes between programs, counters, and lists of things to watch.
use crate::{Console, disk};
use crate::memory::{self, PAGE};
use crate::program::{AGAIN, BAD_NUMBER, Cell, FULL, NOT_ALLOWED, NO_MEMORY, NO_READER, WRONG};

const THINGS: usize = 1024;
const PIPES: usize = 256;
const WATCHES: usize = 64; // as many as there are bits in Thing::watched
const WATCHED: usize = 64; // shortcut: per list; a server with many connections needs more, and a faster way than looking at all

/// How much one program may make, so that one that goes wrong leaves enough for the others.
const MOST: [usize; 3] = [THINGS / 2, PIPES / 2, WATCHES / 4];

pub const IN: u32 = 1;
pub const OUT: u32 = 4;
const FAILED: u32 = 8;
const ENDED: u32 = 16;
const ONLY_CHANGES: u32 = 1 << 31;
const ONCE: u32 = 1 << 30;

#[derive(Clone, Copy)]
pub enum Kind {
    Free,
    File { data: &'static [u8], at: usize },
    Console,
    Nothing,
    FromPipe(usize),
    ToPipe(usize),
    Count(u64),
    Watch(usize),
    /// A file or a folder of the memory card. In a folder, `at` says what was listed last.
    Kept { file: u32, at: u64, how: u8 },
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
    maker: usize,
    watched: u64, // the lists that had it once, one bit each
}

struct Pipe {
    pages: [usize; 16],
    read: usize, // bytes since the start; what is between read and written waits in the pages, as in a ring
    written: usize,
    readers: bool,
    writers: bool,
    watched: bool, // some list had one of its ends once
    changes: u32,
}

const RING: usize = 16 * PAGE;

#[derive(Clone, Copy)]
struct Watched {
    number: usize, // the program's
    thing: usize,
    what: u32,
    word: u64,
    seen: u32,
}

pub struct All {
    things: &'static mut [Thing],
    pipes: &'static mut [Pipe],
    watches: &'static mut [[Option<Watched>; WATCHED]],
    counts: u32,
    pub changed: u128, // what changed since the scheduler last looked, each thing by its bit
    pub maker: usize,  // the program that asks now
}

/// The bit of the console, and the one for programs that end.
pub const CONSOLE: u128 = 1 << 126;
pub const PROGRAM: u128 = 1 << 127;
/// And the one for the memory card.
pub const DISK: u128 = 1 << 125;

/// Everything else shares the other bits, so a thread is now and then woken for nothing, but never missed.
fn bit(i: usize) -> u128 {
    1 << (i % 125)
}

static ALL: Cell<Option<All>> = Cell::new(None);

pub fn all() -> &'static mut All {
    ALL.get().as_mut().unwrap()
}

pub fn start() {
    *ALL.get() = Some(All {
        things: memory::list(THINGS, |_| Thing { kind: Kind::Free, users: 0, patient: true, maker: 0, watched: 0 }),
        pipes: memory::list(PIPES, |_| Pipe { pages: [0; 16], read: 0, written: 0, readers: false, writers: false, watched: false, changes: 0 }),
        watches: memory::list(WATCHES, |_| [None; WATCHED]),
        counts: 0,
        changed: 0,
        maker: 0,
    });
}

impl All {
    /// How many things, and how many pages in pipes, are in use.
    pub fn in_use(&self) -> (usize, usize) {
        let open = self.pipes.iter().filter(|p| p.readers || p.writers).count();
        (self.things.iter().filter(|t| t.users > 0).count(), open * 16)
    }

    pub fn new(&mut self, kind: Kind, patient: bool) -> Result<usize, isize> {
        let sort = |k: &Kind| match k {
            Kind::FromPipe(_) => 1,
            Kind::Watch(_) => 2,
            _ => 0,
        };
        let mine = self.things.iter().filter(|t| t.users > 0 && t.maker == self.maker && sort(&t.kind) == sort(&kind)).count();
        let i = self.things.iter().position(|t| t.users == 0).filter(|_| mine < MOST[sort(&kind)]).ok_or(FULL)?;
        self.things[i] = Thing { kind, users: 1, patient, maker: self.maker, watched: 0 };
        Ok(i)
    }

    pub fn thing(&mut self, i: usize) -> &mut Thing {
        &mut self.things[i]
    }

    /// What a thread waits for when it waits for this thing: the changes that can make it ready.
    pub fn waits_for(&self, i: usize) -> u128 {
        match self.things[i].kind {
            Kind::FromPipe(p) | Kind::ToPipe(p) => bit(p),
            Kind::Console => CONSOLE,
            Kind::Kept { .. } => DISK,
            // Whatever is on the list, and the list itself, as another thread may add to it.
            Kind::Watch(w) => self.watches[w].iter().flatten().fold(bit(i), |all, w| all | self.waits_for(w.thing)),
            _ => bit(i),
        }
    }

    /// Whether a short write would have to be cut in two. Linux promises that up to a page arrives in one piece.
    pub fn would_cut(&self, i: usize, size: usize) -> bool {
        match self.things[i].kind {
            Kind::ToPipe(p) => self.pipes[p].readers && size <= PAGE && RING - (self.pipes[p].written - self.pipes[p].read) < size,
            _ => false,
        }
    }

    /// Its two ends: to read from, to write to.
    pub fn pipe(&mut self, patient: bool) -> Result<[usize; 2], isize> {
        let i = self.pipes.iter().position(|p| !p.readers && !p.writers).ok_or(FULL)?;
        let from = self.new(Kind::FromPipe(i), patient)?;
        let to = self.new(Kind::ToPipe(i), patient).inspect_err(|_| self.things[from].users = 0)?;
        let mut pages = [0; 16];
        for k in 0..16 {
            match memory::take() {
                Some(page) => pages[k] = page,
                None => {
                    pages[..k].iter().for_each(|p| memory::give(*p));
                    (self.things[from].users, self.things[to].users) = (0, 0);
                    return Err(NO_MEMORY);
                }
            }
        }
        let changes = self.pipes[i].changes + 1;
        self.pipes[i] = Pipe { pages, read: 0, written: 0, readers: true, writers: true, watched: false, changes };
        Ok([from, to])
    }

    pub fn watch(&mut self) -> Result<usize, isize> {
        let busy = |i: usize| self.things.iter().any(|t| t.users > 0 && matches!(t.kind, Kind::Watch(w) if w == i));
        let i = (0..WATCHES).find(|i| !busy(*i)).ok_or(FULL)?;
        self.watches[i] = [None; WATCHED];
        self.new(Kind::Watch(i), true)
    }

    pub fn close(&mut self, i: usize) {
        self.things[i].users -= 1;
        if self.things[i].users > 0 {
            return;
        }
        // Only the lists that had it: looking through all takes longer than everything else here.
        let mut lists = self.things[i].watched;
        while lists != 0 {
            let list = lists.trailing_zeros() as usize;
            lists &= lists - 1;
            for w in self.watches[list].iter_mut().filter(|w| w.is_some_and(|w| w.thing == i)) {
                *w = None;
            }
        }
        let p = match self.things[i].kind {
            Kind::FromPipe(p) => {
                self.pipes[p].readers = false;
                p
            }
            Kind::ToPipe(p) => {
                self.pipes[p].writers = false;
                p
            }
            Kind::Kept { file, .. } => {
                if let Some(d) = disk::get() {
                    d.let_go(file);
                }
                return;
            }
            _ => return,
        };
        self.pipes[p].changes += 1;
        self.changed |= bit(p);
        if !self.pipes[p].readers && !self.pipes[p].writers {
            self.pipes[p].pages.iter().for_each(|p| memory::give(*p));
        }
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
            Kind::FromPipe(which) => {
                let p = &mut self.pipes[*which];
                let (n, room) = (to.len().min(p.written - p.read), RING - (p.written - p.read));
                if n == 0 && p.writers && !to.is_empty() {
                    return Err(AGAIN);
                }
                ring(&p.pages, p.read, n, |at, page| to[at..at + page.len()].copy_from_slice(page));
                p.read += n;
                // Who waits to write goes on once a page is free, not for every few bytes: whoever waits began when there
                // was less. (Linux does the same.)
                if room < PAGE && room + n >= PAGE {
                    p.changes += 1;
                    self.changed |= bit(*which);
                }
                Ok(n)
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
                self.counts += 1;
                self.changed |= bit(i);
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
                let p = &mut self.pipes[*which];
                if !p.readers {
                    return Err(NO_READER);
                }
                let (n, empty) = (from.len().min(RING - (p.written - p.read)), p.written == p.read);
                if n == 0 && !from.is_empty() {
                    return Err(AGAIN);
                }
                ring(&p.pages, p.written, n, |at, page| page.copy_from_slice(&from[at..at + page.len()]));
                p.written += n;
                p.changes += 1;
                // Who waits to read began when nothing was there. Only a list may want to hear of each piece.
                self.changed |= if n > 0 && (empty || p.watched) { bit(*which) } else { 0 };
                Ok(n)
            }
            Kind::Count(n) => {
                let more = u64::from_le_bytes(from.get(..8).ok_or(WRONG)?.try_into().unwrap());
                *n = n.checked_add(more).filter(|n| *n < u64::MAX).ok_or(AGAIN)?;
                self.counts += 1;
                self.changed |= bit(i);
                Ok(8)
            }
            _ => Err(BAD_NUMBER),
        }
    }

    /// What can be done with it now, and a number that moves whenever that may have changed.
    pub fn ready(&self, i: usize) -> (u32, u32) {
        match &self.things[i].kind {
            Kind::FromPipe(p) => {
                let p = &self.pipes[*p];
                ((if p.written > p.read { IN } else { 0 }) | if p.writers { 0 } else { ENDED }, p.changes)
            }
            Kind::ToPipe(p) => {
                let p = &self.pipes[*p];
                ((if RING - (p.written - p.read) >= PAGE { OUT } else { 0 }) | if p.readers { 0 } else { FAILED }, p.changes)
            }
            Kind::Count(n) => (if *n > 0 { IN | OUT } else { OUT }, self.counts),
            Kind::Watch(_) => (0, 0),
            _ => (IN | OUT, 0),
        }
    }

    fn list(&mut self, i: usize) -> Result<&mut [Option<Watched>; WATCHED], isize> {
        match self.things[i].kind {
            Kind::Watch(w) => Ok(&mut self.watches[w]),
            _ => Err(WRONG),
        }
    }

    /// Adds (1), removes (2) or changes (3) what a list watches.
    pub fn set_watch(&mut self, list: usize, how: usize, number: usize, thing: usize, what: u32, word: u64) -> Result<(), isize> {
        if !matches!(self.things[thing].kind, Kind::FromPipe(_) | Kind::ToPipe(_) | Kind::Count(_)) {
            return Err(NOT_ALLOWED);
        }
        let seen = self.ready(thing).1.wrapping_sub(1); // whatever is there now counts as new
        if let Kind::FromPipe(p) | Kind::ToPipe(p) = self.things[thing].kind {
            self.pipes[p].watched = true;
        }
        let which = list;
        if let Kind::Watch(w) = self.things[which].kind {
            self.things[thing].watched |= 1 << w;
        }
        let list = self.list(list)?;
        let there = list.iter().position(|w| w.is_some_and(|w| w.number == number && w.thing == thing));
        let new = Some(Watched { number, thing, what, word, seen });
        match (how, there) {
            (1, Some(_)) => return Err(-17),
            (1, None) => *list.iter_mut().find(|w| w.is_none()).ok_or(-28isize)? = new,
            (2, Some(i)) => list[i] = None,
            (3, Some(i)) => list[i] = new,
            (2 | 3, None) => return Err(-2),
            _ => return Err(WRONG),
        }
        self.changed |= bit(which);
        Ok(())
    }

    /// Tells which of the watched things are ready, up to a number of them.
    pub fn watched(&mut self, list: usize, most: usize, mut tell: impl FnMut(usize, u32, u64) -> Option<()>) -> Result<Option<usize>, isize> {
        self.list(list)?;
        let mut n = 0;
        for i in 0..WATCHED {
            let Some(mut w) = self.list(list)?[i] else { continue };
            let (now, changes) = self.ready(w.thing);
            let now = now & (w.what | FAILED | ENDED);
            if n == most || now == 0 || w.what & ONLY_CHANGES != 0 && w.seen == changes {
                continue;
            }
            if tell(n, now, w.word).is_none() {
                return Ok(None);
            }
            w.seen = changes;
            if w.what & ONCE != 0 {
                w.what = 0;
            }
            self.list(list)?[i] = Some(w);
            n += 1;
        }
        Ok(Some(n))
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
