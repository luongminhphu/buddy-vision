//! Files on a disk, made for one thing: whatever moment the power goes, everything that was asked to be kept is there
//! afterwards, whole, and the disk never needs a repair.
//!
//! All that is known about files (names, sizes, where their pieces are) is in memory, so finding a file never waits for
//! the disk. On the disk that knowledge is there twice over:
//!
//!     block 0      what this disk is
//!     area 0       a head, the whole knowledge as a list of records, and a log of the records that came after
//!     area 1       the same; the area with the higher number is the one that counts
//!     the rest     what is in the files, written in place
//!
//! A change is a record. Records are gathered, written to the log as one commit and flushed: then they are kept. A commit
//! that the power cut short does not count, and neither does anything after it. When a log is full, everything goes to
//! the other area, whose head is written last.
//!
//! This part never touches a disk. It says what to write next (`next`) and hears when that is done (`done`), so that a
//! kernel can do it with interrupts and a test can cut the power anywhere. The user keeps two promises:
//! what is in a file is written and flushed before `written` is called, and a write is reported as done only when it is.
//!
//! shortcut: all names and places in memory, about 400 bytes a file, up to 65536 files; beyond that a tree on the disk
//! shortcut: the pieces of a file are a chain, walked from its front; with 30000 of them that takes 0.2 ms, and then it needs a tree
#![cfg_attr(not(test), no_std)]
#![deny(unsafe_code)] // but for the processor's own sums, in blocks.rs

mod blocks;
mod records;
pub use blocks::{BLOCK, Shape};
use blocks::{HEAD, Header};
use records::Record;

pub const NONE: u32 = u32::MAX;
pub const ROOT: u32 = 0;
/// The longest name, as on Linux.
pub const NAME: usize = 255;
/// What stands at the start of a disk that is to become a store, and of one that is one.
pub const NEW: &[u8] = b"BUDDYNEW";
pub const OLD: &[u8] = b"BUDDYSTO";
pub const FOLDER: u16 = 0o040000;
pub const FILE: u16 = 0o100000;
const SORT: u16 = 0o170000;
/// The longest file: every block of it has a number below NONE.
pub const LARGEST: u64 = (NONE as u64 - 1) * BLOCK as u64;

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum Error {
    NotThere,
    Exists,
    NotEmpty,
    NotFolder,
    IsFolder,
    TooLong,
    /// A folder would be inside itself, or the like.
    Wrong,
    /// No more files, or no more pieces of files, than the disk was made for.
    TooMany,
    /// The disk is full. Some may come free with the next commit.
    NoRoom,
    /// Not now: commit first, or wait until the running one is done, and try again. Nothing has changed.
    Busy,
    /// What is on the disk makes no sense, and no cut of power can have done that.
    Damaged,
    /// The disk did not do what it was asked. Nothing more is kept from then on.
    Broken,
    /// There is no store on this disk.
    Empty,
    /// A later kernel made it, in a way that this one does not know.
    Newer,
}
use Error::*;

/// A file or a folder.
#[derive(Clone, Copy)]
pub struct Node {
    name: [u8; NAME],
    name_size: u8,
    pub mode: u16, // 0: nobody
    pub parent: u32,
    same: u32,          // the next one in the same place of the table of names
    child: u32,         // of a folder: one that is in it
    next: u32,          // the others in the same folder
    before: u32,
    piece: u32,         // of a file: its first piece
    pub users: u32,     // while there are any, it stays after its name is gone
    pub size: u64,      // as programs see it
    kept: u64,          // as it is after the power goes
    pub time: u64,      // of the last change, nanoseconds since 1970
}

impl Node {
    pub const FREE: Node = Node { name: [0; NAME], name_size: 0, mode: 0, parent: NONE, same: NONE, child: NONE, next: NONE, before: NONE, piece: NONE, users: 0, size: 0, kept: 0, time: 0 };

    pub fn name(&self) -> &[u8] {
        &self.name[..self.name_size as usize]
    }

    pub fn is_folder(&self) -> bool {
        self.mode & SORT == FOLDER
    }

    /// Whether it still has a name. Without one it is gone after the power goes.
    pub fn is_named(&self) -> bool {
        self.parent != NONE
    }
}

/// Blocks of a file that are together on the disk.
#[derive(Clone, Copy)]
pub struct Piece {
    at: u32, // in the file
    start: u32, // on the disk
    count: u32,
    next: u32,
    since: u64, // when it was given out; 0 once the log has it
}

impl Piece {
    pub const FREE: Piece = Piece { at: 0, start: 0, count: 0, next: NONE, since: 0 };
}

/// What the store works with. How much of each is needed says Shape.
pub struct Memory<'a> {
    pub nodes: &'a mut [Node],
    pub pieces: &'a mut [Piece],
    pub names: &'a mut [u32],
    pub map: &'a mut [u64], // a bit for each block, 1: in use
    /// A bit for each word of the map, 1: all of it is in use; and the same for the words of that. A look for a free
    /// block on a full disk of a terabyte reads a thousand words, not four million.
    pub full: [&'a mut [u64]; 2],
    pub buffers: [&'a mut [u8]; 2],
}

/// What the disk is to do next.
#[derive(Debug, PartialEq)]
pub enum Io<'b> {
    Nothing,
    Write { at: u32, bytes: &'b [u8] },
    Flush,
}

#[derive(Clone, Copy, PartialEq, Debug)]
enum Work {
    Idle,
    // A commit: its blocks, then a flush.
    Log,
    LogFlush,
    // All to the other area: its blocks, a flush, the head, a flush.
    All,
    AllFlush,
    Head,
    HeadFlush,
}

/// Blocks full of records, being filled.
#[derive(Clone, Copy, Default)]
struct Filled {
    count: usize, // of blocks, with the last one
    used: usize,  // of the last one
}

pub struct Store<'a> {
    m: Memory<'a>,
    shape: Shape,
    free_node: u32, // chains of what nobody uses
    free_piece: u32,
    free: u32, // blocks
    free_pieces: u32,
    look: u32, // for free blocks from here on
    leaving: [u32; 2], // chains of pieces that go with the running commit, and with the one after
    gone: u32,         // and those that the disk knows are gone, but whose blocks are not free yet
    clock: u64, // counts what is given out and flushed
    // The log.
    number: u64, // of the area that counts
    end: u32, // blocks in its log
    last: u32, // the sum of the last of them
    pending: Filled, // in the first buffer; the running commit is in the second
    running: Filled,
    work: Work,
    committed: u64, // so many commits are kept
    asked: u64,     // and so many somebody waits for
    walk: Walk,
    broken: bool,
    turn_away: bool, // half of a commit is where the next one would go: it goes to the other area
}

/// How far writing everything has come.
#[derive(Clone, Copy)]
struct Walk {
    node: u32,
    piece: u32,
    told: bool, // the node itself is written
    over: bool,
    blocks: u32,
    last: u32,
}

const START: Walk = Walk { node: ROOT, piece: NONE, told: false, over: false, blocks: 0, last: 0 };

impl<'a> Store<'a> {
    fn new(m: Memory<'a>, shape: Shape) -> Result<Store<'a>, Error> {
        let fits = m.nodes.len() >= shape.files as usize
            && m.pieces.len() >= shape.pieces() as usize
            && m.names.len().is_power_of_two()
            && m.map.len() * 64 >= shape.blocks as usize
            && m.full[0].len() * 64 >= m.map.len()
            && m.full[1].len() * 64 >= m.full[0].len()
            && m.buffers.iter().all(|b| b.len() == shape.buffer());
        if !fits {
            return Err(Wrong);
        }
        let mut s = Store {
            m, shape, free_node: 0, free_piece: 0, free: 0, free_pieces: 0, look: shape.data(), leaving: [NONE; 2], gone: NONE, clock: 1, number: 0, end: 0, last: 0,
            pending: Filled::default(), running: Filled::default(), work: Work::Idle, committed: 0, asked: 0, walk: START, broken: false, turn_away: false,
        };
        s.clear();
        Ok(s)
    }

    fn clear(&mut self) {
        let (files, pieces) = (self.shape.files, self.shape.pieces());
        for (i, n) in self.m.nodes.iter_mut().enumerate() {
            *n = Node { next: if i as u32 + 1 < files { i as u32 + 1 } else { NONE }, ..Node::FREE };
        }
        for (i, p) in self.m.pieces.iter_mut().enumerate() {
            *p = Piece { next: if i as u32 + 1 < pieces { i as u32 + 1 } else { NONE }, ..Piece::FREE };
        }
        self.m.names.fill(NONE);
        self.m.map.fill(0);
        // What is behind the end of a list counts as full.
        self.m.full.iter_mut().for_each(|f| f.fill(u64::MAX));
        self.sum_up(0, self.m.map.len());
        (self.free_node, self.free_piece) = (0, 0);
        (self.free, self.free_pieces) = (self.shape.blocks - self.shape.data(), pieces);
        self.mark(0, self.shape.data(), true);
        // The folder that holds all others is always there.
        self.free_node = self.m.nodes[0].next;
        self.m.nodes[0] = Node { mode: FOLDER | 0o755, parent: ROOT, ..Node::FREE };
    }

    /// Makes an empty store. What was on the disk is lost. The number is by chance: if there was a store before, nothing
    /// of its log can be taken for a part of this one.
    pub fn make(m: Memory<'a>, shape: Shape, chance: u64, mut write: impl FnMut(u32, &[u8]) -> bool, mut flush: impl FnMut() -> bool) -> Result<Store<'a>, Error> {
        let mut s = Store::new(m, shape)?;
        s.number = chance >> 1 & !1;
        // First the disk says that it is to be made, so that after a cut in between that begins again.
        let empty = [0; BLOCK];
        let mut new = empty;
        new[..NEW.len()].copy_from_slice(NEW);
        let mut ok = write(0, &new) && flush();
        for area in 0..2 {
            ok = ok && write(shape.area(area), &empty) && write(shape.log(area), &empty);
        }
        ok = ok && flush();
        s.begin_all();
        while s.work != Work::Idle && ok {
            ok = match s.next() {
                Io::Nothing => true,
                Io::Write { at, bytes } => write(at, bytes),
                Io::Flush => flush(),
            };
            s.done(ok);
        }
        if ok && write(0, &shape.block()) && flush() { Ok(s) } else { Err(Broken) }
    }

    /// What kind of store is on a disk, from its block 0. Then memory can be made ready for `open`.
    pub fn shape(block: &[u8], disk_blocks: u32) -> Result<Shape, Error> {
        Shape::read(block, disk_blocks)
    }

    /// Reads what is known about the files. After a cut this is all there is to do.
    pub fn open(m: Memory<'a>, shape: Shape, mut read: impl FnMut(u32, &mut [u8]) -> bool) -> Result<Store<'a>, Error> {
        let mut s = Store::new(m, shape)?;
        let mut block = [0; BLOCK];
        // The newest area with a head counts. A head is written when all that belongs to it is on the disk, so what
        // is wrong behind a good head is damage, and nothing older may take its place without a word.
        let mut best = None;
        for area in 0..2 {
            if !read(shape.area(area), &mut block) {
                return Err(Broken);
            }
            if let Some(h) = Header::read(&block).filter(|h| h.place == blocks::HEAD_PLACE && h.number % 2 == area as u64) {
                if best.is_none_or(|b: Header| h.number > b.number) {
                    best = Some(h);
                }
            }
        }
        let head = best.ok_or(Damaged)?;
        let area = (head.number % 2) as u32;
        (s.number, s.last) = (head.number, head.number as u32);
        for i in 0..head.count {
            if i >= shape.all() || !read(shape.area(area) + 1 + i, &mut block) {
                return Err(if i >= shape.all() { Damaged } else { Broken });
            }
            let h = Header::read(&block).filter(|h| h.number == s.number && h.place == i && h.before == s.last).ok_or(Damaged)?;
            s.last = h.sum;
            s.apply_block(&block, &h)?;
        }
        if s.last != head.before {
            return Err(Damaged);
        }
        s.last = head.sum;
        // Then the log, one whole commit after the other.
        'log: while s.end < shape.log_blocks() {
            let first = s.end;
            let mut sum = s.last;
            let mut count = 1;
            let mut i = 0;
            while i < count {
                if first + i >= shape.log_blocks() {
                    break 'log;
                }
                if !read(shape.log(area) + first + i, &mut block) {
                    return Err(Broken);
                }
                let ours = |h: &Header| h.number == s.number && h.place == blocks::LOG_PLACE + first + i && h.first == first && h.before == sum && h.count > 0;
                let Some(h) = Header::read(&block).filter(ours) else {
                    // Half of a commit begins here. If the next one were written over it and cut short too, the parts could
                    // make the old one whole, long after its blocks went to other files.
                    // That holds for any part of it, also when its first block is not there: the next one could begin with
                    // the very same block.
                    let claimed = s.nothing_after(first, &mut read, &mut block)?;
                    s.turn_away |= claimed;
                    break 'log;
                };
                (sum, count, i) = (h.sum, h.count, i + 1);
            }
            for i in 0..count {
                if !read(shape.log(area) + first + i, &mut block) {
                    return Err(Broken);
                }
                let h = Header::read(&block).ok_or(Damaged)?;
                s.apply_block(&block, &h)?;
            }
            (s.last, s.end) = (sum, first + count);
        }
        s.free_node = NONE;
        for (i, n) in s.m.nodes[..shape.files as usize].iter_mut().enumerate().rev().filter(|(_, n)| n.mode == 0) {
            n.next = core::mem::replace(&mut s.free_node, i as u32);
        }
        Ok(s)
    }

    /// The log ends in the commit that begins at `first`. One that began later was written when this one was already
    /// flushed: then it is no cut but damage.
    /// True when a block there says that it belongs to this area: something of a commit arrived.
    fn nothing_after(&self, first: u32, read: &mut impl FnMut(u32, &mut [u8]) -> bool, block: &mut [u8; BLOCK]) -> Result<bool, Error> {
        let area = (self.number % 2) as u32;
        let mut claimed = false;
        for i in first..(first + 2 * self.shape.buffer_blocks()).min(self.shape.log_blocks()) {
            if !read(self.shape.log(area) + i, block) {
                return Err(Broken);
            }
            if Header::read(block).is_some_and(|h| h.number == self.number && h.place == blocks::LOG_PLACE + i && h.first > first) {
                return Err(Damaged);
            }
            claimed |= Header::claims(block, self.number);
        }
        Ok(claimed)
    }

    fn apply_block(&mut self, block: &[u8; BLOCK], h: &Header) -> Result<(), Error> {
        let mut rest = block.get(HEAD..HEAD + h.used as usize).ok_or(Damaged)?;
        while !rest.is_empty() {
            let (record, size) = Record::read(rest).ok_or(Damaged)?;
            self.apply(record).map_err(|_| Damaged)?;
            rest = &rest[size..];
        }
        Ok(())
    }

    fn apply(&mut self, r: Record) -> Result<(), Error> {
        match r {
            Record::Make { id, parent, mode, time, name } => {
                self.may_make(parent, name, mode)?;
                // The chain of free ones is made when all is read.
                if id >= self.shape.files || self.m.nodes[id as usize].mode != 0 {
                    return Err(Wrong);
                }
                self.link(id, parent, name);
                let n = &mut self.m.nodes[id as usize];
                (n.mode, n.time) = (mode, time);
            }
            Record::Name { id, parent, name } => {
                self.may_name(id, parent, name)?;
                self.unlink(id);
                self.link(id, parent, name);
            }
            Record::Drop { id } => {
                self.may_drop(id)?;
                self.unlink(id);
                self.release(id);
                self.come_free();
            }
            Record::Piece { id, at, start, count } => {
                self.file(id)?;
                start.checked_add(count).filter(|e| *e <= self.shape.blocks).ok_or(Wrong)?;
                at.checked_add(count).ok_or(Wrong)?;
                if count == 0 || start < self.shape.data() || self.any_used(start, count) {
                    return Err(Wrong);
                }
                self.insert(id, Piece { at, start, count, next: NONE, since: 0 })?;
                self.mark(start, count, true);
                self.join(id);
            }
            Record::Size { id, size, time } => {
                self.file(id)?;
                if size > LARGEST {
                    return Err(Wrong);
                }
                let n = &mut self.m.nodes[id as usize];
                (n.size, n.kept, n.time) = (size, size, time);
            }
            Record::Cut { id, size, time } => {
                self.file(id)?;
                self.cut_pieces(id, size)?;
                let n = &mut self.m.nodes[id as usize];
                // What programs saw above what was kept is gone with the power: the cut can only take away.
                let kept = n.kept.min(size);
                (n.size, n.kept, n.time) = (kept, kept, time);
                self.come_free();
            }
            Record::Mode { id, mode } => {
                let n = self.named(id)?;
                n.mode = n.mode & SORT | mode & !SORT;
            }
        }
        Ok(())
    }

    // Looking.

    pub fn node(&self, id: u32) -> Result<&Node, Error> {
        self.m.nodes.get(id as usize).filter(|n| n.mode != 0).ok_or(NotThere)
    }

    pub fn find(&self, folder: u32, name: &[u8]) -> Option<u32> {
        let mut i = self.m.names[self.place(folder, name)];
        while i != NONE {
            let n = &self.m.nodes[i as usize];
            if n.parent == folder && n.name() == name {
                return Some(i);
            }
            i = n.same;
        }
        None
    }

    /// The first thing in a folder, or the one after another. None at the end.
    pub fn list(&self, folder: u32, after: Option<u32>) -> Option<u32> {
        let i = match after {
            None => self.node(folder).ok()?.child,
            Some(i) => self.node(i).ok().filter(|n| n.parent == folder && i != ROOT)?.next,
        };
        (i != NONE).then_some(i)
    }

    /// What `list` gives before something in the same folder.
    pub fn before(&self, id: u32) -> Option<u32> {
        self.node(id).ok().map(|n| n.before).filter(|b| *b != NONE)
    }

    /// Blocks that are free, and all there are for files.
    pub fn room(&self) -> (u32, u32) {
        (self.free, self.shape.blocks - self.shape.data())
    }

    /// The most files that there can be.
    pub fn files(&self) -> u32 {
        self.shape.files
    }

    /// Whether blocks or pieces are on their way back to those that are free: with the running commit, or the next.
    pub fn more_to_come(&self) -> bool {
        self.gone != NONE || self.leaving != [NONE; 2]
    }

    /// So many blocks can surely get a place, wherever in files they are.
    pub fn sure(&self) -> u32 {
        self.free.min(self.free_pieces.saturating_sub(1))
    }

    /// The first file that has blocks behind its end. A cut between two commits can leave them; `cut` to its own size takes
    /// them away, so that zeros are there when the file grows.
    pub fn too_long(&self) -> Option<u32> {
        let long = |n: &Node| {
            let mut i = n.piece;
            while i != NONE {
                let p = &self.m.pieces[i as usize];
                if (p.at as u64 + p.count as u64) * BLOCK as u64 >= n.size + BLOCK as u64 {
                    return true;
                }
                i = p.next;
            }
            false
        };
        self.m.nodes.iter().position(|n| n.mode != 0 && long(n)).map(|i| i as u32)
    }

    /// Whether the disk has a file's whole size.
    pub fn has_size(&self, id: u32) -> bool {
        self.m.nodes[id as usize].size == self.m.nodes[id as usize].kept
    }

    /// Where a block of a file is on the disk, and how many follow it there. None: it is a hole, which reads as zeros,
    /// and that many blocks of it follow.
    pub fn at(&self, id: u32, block: u32) -> (Option<u32>, u32) {
        let mut i = self.m.nodes.get(id as usize).map_or(NONE, |n| n.piece);
        while i != NONE {
            let p = &self.m.pieces[i as usize];
            if block < p.at {
                return (None, p.at - block);
            }
            if block - p.at < p.count {
                return (Some(p.start + (block - p.at)), p.count - (block - p.at));
            }
            i = p.next;
        }
        (None, u32::MAX - block)
    }

    // Changing. Each of these is a record, and is kept with the next commit.

    pub fn create(&mut self, folder: u32, name: &[u8], mode: u16, time: u64) -> Result<u32, Error> {
        self.may_make(folder, name, mode)?;
        let id = self.free_node;
        if id == NONE {
            return Err(TooMany);
        }
        self.say(&[Record::Make { id, parent: folder, mode, time, name }])?;
        self.free_node = self.m.nodes[id as usize].next;
        self.link(id, folder, name);
        let n = &mut self.m.nodes[id as usize];
        (n.mode, n.time) = (mode, time);
        Ok(id)
    }

    /// Gives something another name. Whatever has that name goes, in the same moment. A file must have been written
    /// (`written`) before it takes another's place, or after a cut there is neither the old nor the new.
    pub fn rename(&mut self, id: u32, folder: u32, name: &[u8]) -> Result<(), Error> {
        self.named(id)?;
        let there = self.find(folder, name);
        if there == Some(id) {
            return Ok(());
        }
        if let Some(there) = there {
            match (self.node(id)?.is_folder(), self.node(there)?.is_folder()) {
                (true, false) => return Err(NotFolder),
                (false, true) => return Err(IsFolder),
                _ => {}
            }
            self.may_drop(there)?;
            self.may_move(id, folder, name)?;
            self.say(&[Record::Drop { id: there }, Record::Name { id, parent: folder, name }])?;
            self.lose_name(there);
        } else {
            self.may_name(id, folder, name)?;
            self.say(&[Record::Name { id, parent: folder, name }])?;
        }
        self.unlink(id);
        self.link(id, folder, name);
        Ok(())
    }

    /// Takes a name away. What it stood for goes when nobody uses it any more.
    pub fn remove(&mut self, id: u32) -> Result<(), Error> {
        self.may_drop(id)?;
        self.say(&[Record::Drop { id }])?;
        self.lose_name(id);
        Ok(())
    }

    fn lose_name(&mut self, id: u32) {
        self.unlink(id);
        if self.m.nodes[id as usize].users == 0 {
            self.release(id);
        }
    }

    pub fn hold(&mut self, id: u32) {
        self.m.nodes[id as usize].users += 1;
    }

    pub fn let_go(&mut self, id: u32) {
        let n = &mut self.m.nodes[id as usize];
        n.users = n.users.saturating_sub(1);
        if n.users == 0 && !n.is_named() && n.mode != 0 {
            self.release(id);
            self.settle();
        }
    }

    /// Makes a file shorter.
    pub fn cut(&mut self, id: u32, size: u64, time: u64) -> Result<(), Error> {
        if self.node(id)?.is_folder() {
            return Err(IsFolder);
        }
        if size > self.node(id)?.size {
            return Err(Wrong);
        }
        // Two pieces may come out of one, never more. One is always kept for that (see `allocate`): without it a full disk
        // could not be tidied. It comes back with the next commit.
        if self.free_piece == NONE {
            self.tidy(64);
        }
        if self.free_piece == NONE {
            return Err(Busy);
        }
        if self.node(id)?.is_named() {
            self.say(&[Record::Cut { id, size, time }])?;
        } else if self.frozen() {
            return Err(Busy);
        }
        self.cut_pieces(id, size)?;
        let n = &mut self.m.nodes[id as usize];
        (n.size, n.kept, n.time) = (size, n.kept.min(size), time);
        self.settle();
        Ok(())
    }

    pub fn set_mode(&mut self, id: u32, mode: u16) -> Result<(), Error> {
        self.named(id)?;
        self.say(&[Record::Mode { id, mode }])?;
        let n = &mut self.m.nodes[id as usize];
        n.mode = n.mode & SORT | mode & !SORT;
        Ok(())
    }

    /// The file is longer now, for programs. Kept with `written`.
    pub fn grow(&mut self, id: u32, size: u64, time: u64) {
        let n = &mut self.m.nodes[id as usize];
        (n.size, n.time) = (n.size.max(size), time);
    }

    /// Blocks on the disk for blocks of a file that have none: where, and how many, at most as many as wanted. It is
    /// time for this when they are about to be written, so that many come at once and lie together.
    pub fn allocate(&mut self, id: u32, at: u32, want: u32) -> Result<(u32, u32), Error> {
        self.node(id)?;
        let (there, room) = self.at(id, at);
        if there.is_some() || want == 0 {
            return Err(Wrong);
        }
        if self.free_pieces < 2 {
            return Err(NoRoom);
        }
        // Best right behind what comes before it in the file.
        let mut near = NONE;
        let mut i = self.m.nodes[id as usize].piece;
        while i != NONE && self.m.pieces[i as usize].at < at {
            near = i;
            i = self.m.pieces[i as usize].next;
        }
        let behind = (near != NONE).then(|| self.m.pieces[near as usize]).map(|p| p.start + p.count);
        // A file that grows keeps room behind a new place, four times what it has so far, up to 256 MB: files that
        // are written side by side would else cut one another into pieces of 1 MB, and there are only so many pieces.
        let (start, count) = self.free_run(behind, want.min(room), at.saturating_mul(4).clamp(256, 1 << 16)).ok_or(NoRoom)?;
        self.clock += 1;
        self.insert(id, Piece { at, start, count, next: NONE, since: self.clock })?;
        self.mark(start, count, true);
        Ok((start, count))
    }

    /// The moment to remember before a flush: what was given out until now and is written is then on the disk.
    pub fn moment(&self) -> u64 {
        self.clock
    }

    /// The first `size` bytes of a file are on the disk, in the blocks that it had at that moment: all of those blocks are
    /// written, and flushed. If one is not, a cut shows what a file that is long gone had there. After Busy, again.
    pub fn written(&mut self, id: u32, moment: u64, size: u64, time: u64) -> Result<(), Error> {
        self.written_some(id, moment, size, time, u32::MAX).map(|_| ())
    }

    /// The same, but it tells the log of so many pieces at most. False when there are more: again, with the same words.
    pub fn written_some(&mut self, id: u32, moment: u64, size: u64, time: u64, mut most: u32) -> Result<bool, Error> {
        if !self.node(id)?.is_named() {
            return Ok(true); // gone after a cut in any case
        }
        if self.frozen() {
            return Err(Busy); // the pieces are being read, so they must not be joined
        }
        self.file(id)?;
        let mut i = self.m.nodes[id as usize].piece;
        while i != NONE {
            let Piece { at, start, count, next, since } = self.m.pieces[i as usize];
            if since != 0 && since <= moment {
                if most == 0 {
                    return Ok(false);
                }
                most -= 1;
                self.say(&[Record::Piece { id, at, start, count }])?;
                self.m.pieces[i as usize].since = 0;
            }
            i = next;
        }
        self.join(id);
        let n = &self.m.nodes[id as usize];
        let size = size.min(n.size);
        // shortcut: the time alone is not kept when a file is written over in place; say it when a program needs it
        if n.kept < size {
            self.say(&[Record::Size { id, size, time }])?;
            self.m.nodes[id as usize].kept = size;
        }
        Ok(true)
    }

    // Keeping.

    /// Asks for everything until now to be kept. It is when `is_kept` says so for this number.
    pub fn commit(&mut self) -> u64 {
        // Those before the running one are kept, then the running one, then what is gathered now.
        let mine = self.committed + (self.work != Work::Idle) as u64 + (self.pending.count > 0) as u64;
        self.asked = self.asked.max(mine);
        mine
    }

    pub fn is_kept(&self, number: u64) -> Result<bool, Error> {
        if self.committed >= number { Ok(true) } else if self.broken { Err(Broken) } else { Ok(false) }
    }

    /// Whether anything waits for a commit.
    pub fn is_clean(&self) -> bool {
        self.work == Work::Idle && self.pending.count == 0
    }

    /// What the disk is to do now. The same answer until `done` is called.
    pub fn next(&mut self) -> Io<'_> {
        if self.broken {
            return Io::Nothing;
        }
        if self.work == Work::Idle && self.asked > self.committed {
            self.begin();
        }
        let area = (self.number % 2) as u32;
        match self.work {
            Work::Idle => Io::Nothing,
            Work::Log => Io::Write { at: self.shape.log(area) + self.end, bytes: &self.m.buffers[1][..self.running.count * BLOCK] },
            Work::All => Io::Write { at: self.shape.area(1 - area) + 1 + self.walk.blocks, bytes: &self.m.buffers[1][..self.running.count * BLOCK] },
            Work::Head => Io::Write { at: self.shape.area(1 - area), bytes: &self.m.buffers[1][..BLOCK] },
            Work::LogFlush | Work::AllFlush | Work::HeadFlush => Io::Flush,
        }
    }

    /// The disk has done what `next` said, or could not.
    pub fn done(&mut self, ok: bool) {
        if !ok {
            self.broken = true; // some of it may be there and some not: no later success makes up for it
            return;
        }
        self.work = match self.work {
            Work::Idle => Work::Idle,
            Work::Log => Work::LogFlush,
            Work::LogFlush => {
                self.end += self.running.count as u32;
                self.kept();
                return;
            }
            Work::All => {
                self.walk.blocks += self.running.count as u32;
                if self.walk.over { Work::AllFlush } else { self.fill_all() }
            }
            Work::AllFlush => {
                self.number += 1;
                let head = Header { number: self.number, place: blocks::HEAD_PLACE, first: 0, count: self.walk.blocks, used: 0, before: self.walk.last, sum: 0 };
                self.last = head.write(&mut self.m.buffers[1][..BLOCK]);
                self.number -= 1;
                Work::Head
            }
            Work::Head => Work::HeadFlush,
            Work::HeadFlush => {
                self.number += 1;
                (self.end, self.turn_away) = (0, false);
                self.kept();
                return;
            }
        }
    }

    fn kept(&mut self) {
        self.committed += 1;
        debug_assert!(self.gone == NONE);
        self.gone = core::mem::replace(&mut self.leaving[0], NONE); // that was empty since the commit began
        self.work = Work::Idle;
        self.settle();
    }

    /// When the disk knows everything, no commit will come that what was given back could wait for.
    fn settle(&mut self) {
        if self.gone == NONE && self.is_clean() {
            self.gone = core::mem::replace(&mut self.leaving[1], NONE);
        }
    }

    fn come_free(&mut self) {
        while self.tidy(u32::MAX / 64) {}
    }

    fn begin(&mut self) {
        self.come_free();
        // The next commit may be a whole buffer, so there must always be room for one more.
        if self.end + 2 * self.shape.buffer_blocks() > self.shape.log_blocks() || self.turn_away {
            return self.begin_all();
        }
        self.m.buffers.swap(0, 1);
        (self.running, self.pending) = (self.pending, Filled::default());
        let count = self.running.count as u32;
        self.turn();
        for i in 0..count {
            let block = &mut self.m.buffers[1][i as usize * BLOCK..][..BLOCK];
            let used = Header::used(block);
            let h = Header { number: self.number, place: blocks::LOG_PLACE + self.end + i, first: self.end, count, used, before: self.last, sum: 0 };
            self.last = h.write(block);
        }
        self.work = Work::Log;
    }

    /// Blocks given back until now come free with the commit that begins.
    fn turn(&mut self) {
        // The first list is empty: nothing runs.
        self.leaving.swap(0, 1);
    }

    fn begin_all(&mut self) {
        self.come_free();
        // What is gathered is part of it all.
        self.pending = Filled::default();
        self.turn();
        self.walk = Walk { last: (self.number + 1) as u32, ..START };
        self.work = self.fill_all();
    }

    fn frozen(&self) -> bool {
        matches!(self.work, Work::All | Work::AllFlush | Work::Head | Work::HeadFlush)
    }

    /// The next buffer full of everything: folders before what is in them.
    fn fill_all(&mut self) -> Work {
        self.running = Filled::default();
        let first = self.walk.blocks;
        let mut w = self.walk;
        // A quarter of a buffer at a time: more takes too long at once.
        let most = self.shape.buffer_blocks().div_ceil(4) as usize * BLOCK;
        while !w.over {
            let n = &self.m.nodes[w.node as usize];
            let buffer = &mut self.m.buffers[1][..most];
            if !w.told {
                let named = [Record::Make { id: w.node, parent: n.parent, mode: n.mode, time: n.time, name: n.name() }, Record::Size { id: w.node, size: n.kept, time: n.time }];
                // The first folder is there without a word, but its rights are not.
                let told: &[Record] = if w.node == ROOT { &[Record::Mode { id: ROOT, mode: n.mode }] } else if n.is_folder() { &named[..1] } else { &named };
                if !put(buffer, &mut self.running, told) {
                    break;
                }
                (w.told, w.piece) = (true, n.piece);
            }
            while w.piece != NONE {
                let p = &self.m.pieces[w.piece as usize];
                if p.since == 0 && !put(buffer, &mut self.running, &[Record::Piece { id: w.node, at: p.at, start: p.start, count: p.count }]) {
                    break;
                }
                w.piece = p.next;
            }
            if w.piece != NONE {
                break;
            }
            // Down, else on, else up until it goes on.
            w.told = false;
            if n.child != NONE {
                w.node = n.child;
                continue;
            }
            while w.node != ROOT && self.m.nodes[w.node as usize].next == NONE {
                w.node = self.m.nodes[w.node as usize].parent;
            }
            if w.node == ROOT {
                w.over = true;
            } else {
                w.node = self.m.nodes[w.node as usize].next;
            }
        }
        for i in 0..self.running.count {
            let block = &mut self.m.buffers[1][i * BLOCK..][..BLOCK];
            let h = Header { number: self.number + 1, place: first + i as u32, first: 0, count: 0, used: Header::used(block), before: w.last, sum: 0 };
            w.last = h.write(block);
        }
        self.walk = w;
        Work::All
    }

    /// Records for the next commit, all of them or none.
    fn say(&mut self, records: &[Record]) -> Result<(), Error> {
        if self.broken {
            return Err(Broken);
        }
        if self.frozen() || !put(self.m.buffers[0], &mut self.pending, records) {
            return Err(Busy);
        }
        Ok(())
    }

    // What may be done, the same for a program and for what is read from the disk.

    fn named(&mut self, id: u32) -> Result<&mut Node, Error> {
        self.m.nodes.get_mut(id as usize).filter(|n| n.mode != 0 && n.is_named()).ok_or(NotThere)
    }

    fn file(&mut self, id: u32) -> Result<(), Error> {
        if self.named(id)?.is_folder() { Err(IsFolder) } else { Ok(()) }
    }

    fn may_be_called(&self, folder: u32, name: &[u8]) -> Result<(), Error> {
        let f = self.node(folder)?;
        if !f.is_folder() {
            return Err(NotFolder);
        }
        if !f.is_named() {
            return Err(NotThere);
        }
        if name.len() > NAME {
            return Err(TooLong);
        }
        if name.is_empty() || name == b"." || name == b".." || name.iter().any(|c| matches!(c, 0 | b'/')) {
            return Err(Wrong);
        }
        Ok(())
    }

    fn may_make(&self, folder: u32, name: &[u8], mode: u16) -> Result<(), Error> {
        self.may_be_called(folder, name)?;
        if !matches!(mode & SORT, FOLDER | FILE) {
            return Err(Wrong);
        }
        if self.find(folder, name).is_some() { Err(Exists) } else { Ok(()) }
    }

    fn may_move(&self, id: u32, folder: u32, name: &[u8]) -> Result<(), Error> {
        self.may_be_called(folder, name)?;
        let mut up = folder;
        while up != ROOT {
            if up == id {
                return Err(Wrong);
            }
            up = self.m.nodes[up as usize].parent;
        }
        if id == ROOT { Err(Wrong) } else { Ok(()) }
    }

    fn may_name(&mut self, id: u32, folder: u32, name: &[u8]) -> Result<(), Error> {
        self.named(id)?;
        self.may_move(id, folder, name)?;
        if self.find(folder, name).is_some() { Err(Exists) } else { Ok(()) }
    }

    fn may_drop(&mut self, id: u32) -> Result<(), Error> {
        if id == ROOT {
            return Err(Wrong);
        }
        if self.named(id)?.child != NONE { Err(NotEmpty) } else { Ok(()) }
    }

    // The lists in memory.

    fn place(&self, folder: u32, name: &[u8]) -> usize {
        let start = (folder as u64 ^ 0xcbf2_9ce4_8422_2325).wrapping_mul(0x100_0000_01b3);
        let sum = name.iter().fold(start, |n, b| (n ^ *b as u64).wrapping_mul(0x100_0000_01b3));
        (sum ^ sum >> 32) as usize & (self.m.names.len() - 1)
    }

    fn link(&mut self, id: u32, folder: u32, name: &[u8]) {
        let place = self.place(folder, name);
        let first = core::mem::replace(&mut self.m.nodes[folder as usize].child, id);
        if first != NONE {
            self.m.nodes[first as usize].before = id;
        }
        let n = &mut self.m.nodes[id as usize];
        n.name[..name.len()].copy_from_slice(name);
        (n.name_size, n.parent, n.next, n.before) = (name.len() as u8, folder, first, NONE);
        n.same = core::mem::replace(&mut self.m.names[place], id);
    }

    fn unlink(&mut self, id: u32) {
        let n = self.m.nodes[id as usize];
        let place = self.place(n.parent, n.name());
        if self.m.names[place] == id {
            self.m.names[place] = n.same;
        } else {
            let mut i = self.m.names[place];
            while i != NONE && self.m.nodes[i as usize].same != id {
                i = self.m.nodes[i as usize].same;
            }
            if i != NONE {
                self.m.nodes[i as usize].same = n.same;
            }
        }
        if n.before != NONE {
            self.m.nodes[n.before as usize].next = n.next;
        } else {
            self.m.nodes[n.parent as usize].child = n.next;
        }
        if n.next != NONE {
            self.m.nodes[n.next as usize].before = n.before;
        }
        let n = &mut self.m.nodes[id as usize];
        (n.parent, n.next, n.before, n.same) = (NONE, NONE, NONE, NONE);
    }

    /// Nobody needs it any more, by name or otherwise.
    fn release(&mut self, id: u32) {
        let first = self.m.nodes[id as usize].piece;
        self.leave(first);
        self.m.nodes[id as usize] = Node { next: self.free_node, ..Node::FREE };
        self.free_node = id;
    }

    /// A chain of pieces goes. Its blocks are free only when the disk knows that: until then the old state may come back.
    fn leave(&mut self, first: u32) {
        if first != NONE {
            self.m.pieces[first as usize].at = self.leaving[1]; // chains that go are a chain themselves, by their first pieces
            self.leaving[1] = first;
        }
    }

    /// Whether the disk knows of pieces that they went, and `tidy` can give them back.
    pub fn is_untidy(&self) -> bool {
        self.gone != NONE || self.is_clean() && self.leaving[1] != NONE
    }

    /// Gives back what the disk knows is gone, a part at a time: a file may have had thousands of pieces, or a terabyte.
    /// It costs one for each piece, and one for 256 KB. Who never calls this pays all of it when a commit begins.
    pub fn tidy(&mut self, mut most: u32) -> bool {
        self.settle();
        while self.gone != NONE && most > 0 {
            let i = self.gone;
            let p = self.m.pieces[i as usize];
            let n = p.count.min(most * 64);
            self.mark(p.start, n, false);
            most -= n.div_ceil(64);
            if n < p.count {
                (self.m.pieces[i as usize].start, self.m.pieces[i as usize].count) = (p.start + n, p.count - n);
                break;
            }
            self.give_piece(i);
            self.gone = p.next;
            if p.next == NONE {
                self.gone = p.at;
                self.settle();
            } else {
                self.m.pieces[p.next as usize].at = p.at;
            }
        }
        self.gone != NONE
    }

    fn take_piece(&mut self) -> Result<u32, Error> {
        let i = self.free_piece;
        if i == NONE {
            return Err(TooMany);
        }
        (self.free_piece, self.free_pieces) = (self.m.pieces[i as usize].next, self.free_pieces - 1);
        Ok(i)
    }

    fn give_piece(&mut self, i: u32) {
        self.m.pieces[i as usize] = Piece { next: self.free_piece, ..Piece::FREE };
        (self.free_piece, self.free_pieces) = (i, self.free_pieces + 1);
    }

    /// Adds a piece where the file has none.
    fn insert(&mut self, id: u32, p: Piece) -> Result<(), Error> {
        let mut before = NONE;
        let mut i = self.m.nodes[id as usize].piece;
        while i != NONE && self.m.pieces[i as usize].at < p.at {
            (before, i) = (i, self.m.pieces[i as usize].next);
        }
        let overlaps = before != NONE && self.m.pieces[before as usize].at + self.m.pieces[before as usize].count > p.at
            || i != NONE && p.at + p.count > self.m.pieces[i as usize].at;
        if overlaps {
            return Err(Wrong);
        }
        let new = self.take_piece()?;
        self.m.pieces[new as usize] = Piece { next: i, ..p };
        if before == NONE {
            self.m.nodes[id as usize].piece = new;
        } else {
            self.m.pieces[before as usize].next = new;
        }
        Ok(())
    }

    /// Makes one piece of those that follow one another and are in the log.
    fn join(&mut self, id: u32) {
        let mut i = self.m.nodes[id as usize].piece;
        while i != NONE {
            let p = self.m.pieces[i as usize];
            if p.next == NONE {
                return;
            }
            let q = self.m.pieces[p.next as usize];
            if p.since == 0 && q.since == 0 && p.at + p.count == q.at && p.start + p.count == q.start {
                self.m.pieces[i as usize] = Piece { count: p.count + q.count, next: q.next, ..p };
                self.give_piece(p.next);
            } else {
                i = p.next;
            }
        }
    }

    /// Takes away the blocks behind a size.
    fn cut_pieces(&mut self, id: u32, size: u64) -> Result<(), Error> {
        let end = size.div_ceil(BLOCK as u64).min(NONE as u64) as u32;
        let mut before = NONE;
        let mut i = self.m.nodes[id as usize].piece;
        while i != NONE && self.m.pieces[i as usize].at + self.m.pieces[i as usize].count <= end {
            (before, i) = (i, self.m.pieces[i as usize].next);
        }
        if i == NONE {
            return Ok(());
        }
        let p = self.m.pieces[i as usize];
        let mut gone = i;
        if p.at < end {
            // The front stays, the rest is a piece of its own that goes.
            let stays = end - p.at;
            let new = self.take_piece()?;
            self.m.pieces[new as usize] = Piece { at: end, start: p.start + stays, count: p.count - stays, ..p };
            (self.m.pieces[i as usize].count, self.m.pieces[i as usize].next) = (stays, NONE);
            gone = new;
        } else if before == NONE {
            self.m.nodes[id as usize].piece = NONE;
        } else {
            self.m.pieces[before as usize].next = NONE;
        }
        self.leave(gone);
        Ok(())
    }

    // Blocks.

    fn is_used(&self, block: u32) -> bool {
        self.m.map[block as usize / 64] >> (block % 64) & 1 != 0
    }

    /// Whether one of these blocks is in use, a word of the map at a time: a file can be a terabyte in one piece.
    fn any_used(&self, start: u32, count: u32) -> bool {
        let (mut b, end) = (start as usize, start as usize + count as usize);
        while b < end {
            let n = (64 - b % 64).min(end - b);
            if self.m.map[b / 64] & (u64::MAX >> (64 - n)) << (b % 64) != 0 {
                return true;
            }
            b += n;
        }
        false
    }

    fn mark(&mut self, start: u32, count: u32, used: bool) {
        let (mut b, end) = (start as usize, start as usize + count as usize);
        while b < end {
            let n = (64 - b % 64).min(end - b);
            let bits = (u64::MAX >> (64 - n)) << (b % 64);
            let was = self.m.map[b / 64];
            if used { self.m.map[b / 64] |= bits } else { self.m.map[b / 64] &= !bits }
            if (was == u64::MAX) != (self.m.map[b / 64] == u64::MAX) {
                self.sum_up(b / 64, b / 64 + 1);
            }
            b += n;
        }
        if start >= self.shape.data() {
            self.free = if used { self.free - count } else { self.free + count };
        }
    }

    /// Says again which of these words of the map are full.
    fn sum_up(&mut self, from: usize, to: usize) {
        let set = |bits: &mut [u64], i: usize, full: bool| if full { bits[i / 64] |= 1 << (i % 64) } else { bits[i / 64] &= !(1 << (i % 64)) };
        for w in from..to {
            set(self.m.full[0], w, self.m.map[w] == u64::MAX);
        }
        for v in from / 64..to.div_ceil(64) {
            set(self.m.full[1], v, self.m.full[0][v] == u64::MAX);
        }
    }

    /// The first free block from one on.
    fn free_from(&self, from: u32) -> Option<u32> {
        if from >= self.shape.blocks {
            return None;
        }
        let w = from as usize / 64;
        let rest = !self.m.map[w] >> (from % 64);
        let b = if rest != 0 {
            from + rest.trailing_zeros()
        } else {
            let w = self.not_full_from(w + 1)?;
            w as u32 * 64 + (!self.m.map[w]).trailing_zeros()
        };
        (b < self.shape.blocks).then_some(b)
    }

    /// The first word of the map from one on that has a free block.
    fn not_full_from(&self, from: usize) -> Option<usize> {
        let [first, second] = &self.m.full;
        let mut v = from / 64;
        let rest = !*first.get(v)? >> (from % 64);
        if rest != 0 {
            return Some(from + rest.trailing_zeros() as usize).filter(|w| *w < self.m.map.len());
        }
        v += 1;
        let rest = !*second.get(v / 64)? >> (v % 64);
        if rest != 0 {
            v += rest.trailing_zeros() as usize;
        } else {
            let u = (v / 64 + 1..second.len()).find(|u| second[*u] != u64::MAX)?;
            v = u * 64 + (!second[u]).trailing_zeros() as usize;
        }
        let w = v * 64 + (!*first.get(v)?).trailing_zeros() as usize;
        (w < self.m.map.len()).then_some(w)
    }

    /// Free blocks side by side.
    fn free_run(&mut self, behind: Option<u32>, want: u32, keep: u32) -> Option<(u32, u32)> {
        let start = match behind.filter(|b| *b < self.shape.blocks && !self.is_used(*b)) {
            Some(b) => b,
            // A new place begins with some room behind it, as files grow.
            None => {
                let apart = self.look.next_multiple_of(256);
                let b = self.free_from(apart).or_else(|| self.free_from(self.shape.data()))?;
                self.look = b.saturating_add(want.max(keep)).min(self.shape.blocks);
                b
            }
        };
        let mut count = 1;
        while count < want && start + count < self.shape.blocks && !self.is_used(start + count) {
            count += 1;
        }
        Some((start, count))
    }

    /// Whether the lists fit together. For tests.
    pub fn check(&self) {
        let mut seen = 0u64;
        let mut pieces = 0;
        let mut chain = |first: u32| {
            let mut i = first;
            let mut end = 0;
            while i != NONE {
                let p = self.m.pieces[i as usize];
                assert!(p.count > 0 && (p.start..p.start + p.count).all(|b| self.is_used(b)), "a block of a file is free");
                (seen, pieces, end, i) = (seen + p.count as u64, pieces + 1, p.at.wrapping_add(p.count), p.next);
            }
            end
        };
        let mut nodes = 0;
        for (i, n) in self.m.nodes.iter().enumerate().filter(|(_, n)| n.mode != 0) {
            chain(n.piece);
            nodes += 1;
            if n.is_named() && i != 0 {
                assert_eq!(self.find(n.parent, n.name()), Some(i as u32));
            }
            assert!(n.is_named() || n.users > 0, "nobody needs it");
        }
        for mut first in [self.leaving[0], self.leaving[1], self.gone] {
            while first != NONE {
                chain(first);
                first = self.m.pieces[first as usize].at;
            }
        }
        let used: u64 = self.m.map.iter().map(|w| w.count_ones() as u64).sum();
        assert_eq!(used, seen + self.shape.data() as u64, "blocks");
        assert_eq!(used + self.free as u64, self.shape.blocks as u64, "free blocks");
        let bit = |bits: &[u64], i: usize| bits[i / 64] >> (i % 64) & 1 != 0;
        assert!((0..self.m.full[0].len() * 64).all(|w| bit(self.m.full[0], w) == self.m.map.get(w).is_none_or(|m| *m == u64::MAX)), "full words");
        assert!((0..self.m.full[1].len() * 64).all(|v| bit(self.m.full[1], v) == self.m.full[0].get(v).is_none_or(|f| *f == u64::MAX)), "full words of full words");
        let count = |mut i: u32, next: &dyn Fn(u32) -> u32| {
            let mut n = 0;
            while i != NONE {
                (i, n) = (next(i), n + 1);
            }
            n
        };
        assert_eq!(nodes + count(self.free_node, &|i| self.m.nodes[i as usize].next), self.shape.files, "files");
        let free = count(self.free_piece, &|i| self.m.pieces[i as usize].next);
        assert_eq!((pieces + free, self.free_pieces), (self.shape.pieces(), free), "pieces");
    }
}

/// Adds records behind those that are in a buffer, all or none.
fn put(buffer: &mut [u8], f: &mut Filled, records: &[Record]) -> bool {
    let after = |f: Filled, r: &Record| if f.count == 0 || f.used + r.size() > BLOCK { Filled { count: f.count + 1, used: HEAD + r.size() } } else { Filled { used: f.used + r.size(), ..f } };
    if records.iter().fold(*f, after).count * BLOCK > buffer.len() {
        return false;
    }
    for r in records {
        *f = after(*f, r);
        let block = &mut buffer[(f.count - 1) * BLOCK..][..BLOCK];
        r.write(&mut block[f.used - r.size()..f.used]);
        Header::set_used(block, f.used - HEAD);
    }
    true
}

#[cfg(test)]
mod tests;
#[cfg(test)]
mod probe;
