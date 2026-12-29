//! How a program starts: its file, its arguments, and the memory it finds.
use crate::memory::{PAGE, Piece, READ, RUN, Space, TOP, WRITE, place, up};
use crate::{KOFF, files, random, read_reg};
use core::cell::UnsafeCell;

/// Something the kernel changes. Only the processor that holds the kernel's lock is here, so there is one user at a time.
pub struct Cell<T>(UnsafeCell<T>);

unsafe impl<T> Sync for Cell<T> {}

impl<T> Cell<T> {
    pub const fn new(x: T) -> Cell<T> {
        Cell(UnsafeCell::new(x))
    }

    #[allow(clippy::mut_from_ref)]
    pub fn get(&self) -> &mut T {
        unsafe { &mut *self.0.get() }
    }
}

// Linux's numbers for what went wrong.
pub const NOT_ALLOWED: isize = -1;
pub const NO_FILE: isize = -2;
pub const NOT_RUNNABLE: isize = -8;
pub const BAD_NUMBER: isize = -9;
pub const AGAIN: isize = -11;
pub const NO_MEMORY: isize = -12;
pub const BAD_ADDRESS: isize = -14;
pub const WRONG: isize = -22;
pub const NO_FOLDER: isize = -20;
pub const IS_FOLDER: isize = -21;
pub const FULL: isize = -24;
pub const READ_ONLY: isize = -30;
pub const NO_READER: isize = -32;
pub const NOT_HERE: isize = -38;

const STACK: usize = 8 << 20;
/// Where a program returns to after it has handled a signal.
pub const RETURN: usize = TOP - PAGE;

#[repr(align(4096))]
struct Code(#[allow(dead_code)] [u32; 1024]);
static RETURN_CODE: Code = {
    let mut code = [0; 1024];
    (code[0], code[1]) = (0xd280_1168, 0xd400_0001); // mov x8, #139; svc #0
    Code(code)
};

unsafe extern "C" {
    static SHARED: u8;
}

/// What a program is started with: its arguments, then its environment, each ending with a zero.
pub struct Words {
    pub bytes: [u8; 1 << 16],
    pub size: usize,
    pub arguments: usize,
    pub count: usize,
}

pub static WORDS: Cell<Words> = Cell::new(Words { bytes: [0; 1 << 16], size: 0, arguments: 0, count: 0 });

impl Words {
    pub fn clear(&mut self) {
        (self.size, self.arguments, self.count) = (0, 0, 0);
    }

    pub fn add(&mut self, word: &[u8], argument: bool) -> Result<(), isize> {
        let to = self.bytes.get_mut(self.size..self.size + word.len() + 1).ok_or(-7isize)?;
        to[..word.len()].copy_from_slice(word);
        self.added(word.len(), argument)
    }

    /// Takes in a word that was written after the last one.
    pub fn added(&mut self, size: usize, argument: bool) -> Result<(), isize> {
        *self.bytes.get_mut(self.size + size).ok_or(-7isize)? = 0;
        self.size += size + 1;
        self.arguments += argument as usize;
        self.count += 1;
        Ok(())
    }
}

/// Puts a program into an empty space. Answers where it starts and where its stack ends.
pub fn load(space: &mut Space, path: &[u8], words: &Words) -> Result<(usize, usize), isize> {
    let elf = files::find(path).ok_or(NO_FILE)?;
    fill(space, elf, words).unwrap_or(Err(NOT_RUNNABLE))
}

fn fill(space: &mut Space, elf: &'static [u8], words: &Words) -> Option<Result<(usize, usize), isize>> {
    let number = |at: usize, size: usize| Some(elf.get(at..at + size)?.iter().rev().fold(0usize, |n, &b| n << 8 | b as usize));
    let kind = number(16, 2)?;
    if !elf.starts_with(b"\x7fELF\x02\x01") || !(kind == 2 || kind == 3) || number(18, 2)? != 183 {
        return None;
    }
    let base = if kind == 3 { 0x50_0000_0000 + random::pages(1 << 22) } else { 0 };
    let (entry, heads, size, count) = (number(24, 8)?, number(32, 8)?, number(54, 2)?, number(56, 2)?);
    let mut seen = 0; // where the program finds its own heads
    for i in 0..count {
        let h = heads.checked_add(i * size)?;
        let (kind, flags, from, to, inside, whole) = (number(h, 4)?, number(h + 4, 4)? as u32, number(h + 8, 8)?, number(h + 16, 8)?, number(h + 32, 8)?, number(h + 40, 8)?);
        if kind == 3 {
            return None; // it wants a helper from Linux to start
        }
        if kind != 1 || whole == 0 {
            continue;
        }
        if whole >= 1 << 32 || to >= 1 << 32 || inside > whole {
            return None;
        }
        let to = to + base;
        let data = elf.get(from..from.checked_add(inside)?)?;
        let may = flags >> 2 & READ | flags & WRITE | (flags & 1) * RUN;
        let (start, end) = (to & !(PAGE - 1), up(to + whole));
        if to % PAGE != from % PAGE || start < PAGE || !space.is_free(&(start..end)) {
            return None;
        }
        if from <= heads && heads < from + inside {
            seen = to + heads - from;
        }
        if space.add(Piece { start, end, may }).is_err() {
            return Some(Err(NO_MEMORY));
        }
        if may & WRITE == 0 {
            for at in (start..up(to + inside)).step_by(PAGE) {
                let page = elf.as_ptr() as usize - KOFF + (from & !(PAGE - 1)) + (at - start);
                if space.show(at, page, may).is_none() {
                    return Some(Err(NO_MEMORY));
                }
            }
        } else if space.put(to, data).is_none() {
            return Some(Err(NO_MEMORY));
        }
        space.heap = space.heap.max(end);
    }
    unsafe { core::arch::asm!("dsb ishst", "ic ialluis", "dsb ish", "isb") };
    space.heap_end = space.heap;
    Some(stack(space, words, seen, base + entry, size, count).ok_or(NO_MEMORY).map(|sp| (base + entry, sp)))
}

fn stack(space: &mut Space, words: &Words, seen: usize, entry: usize, size: usize, count: usize) -> Option<usize> {
    let shared = RETURN - PAGE; // the page with the clock, see boot.s
    space.add(Piece { start: shared, end: TOP, may: READ | RUN }).ok()?;
    space.show(RETURN, place(&RETURN_CODE), READ | RUN)?;
    space.show(shared, place(&raw const SHARED), READ | RUN)?;
    let top = shared - PAGE - random::pages(1 << 16); // nothing in between
    space.add(Piece { start: top - STACK, end: top, may: READ | WRITE }).ok()?;
    let mut luck = [0; 16];
    random::fill(&mut luck);
    let luck_at = top - 16;
    space.put(luck_at, &luck)?;
    let mut word = luck_at - words.size;
    space.put(word, &words.bytes[..words.size])?;
    let about = [(3, seen), (4, size), (5, count), (6, PAGE), (9, entry), (11, 0), (12, 0), (13, 0), (14, 0), (16, abilities()), (17, 100), (23, 0), (25, luck_at), (31, word), (33, shared), (0, 0)];
    let sp = (word - (1 + words.count + 2 + about.len() * 2) * 8) & !15;
    let mut at = sp;
    let mut push = |x: usize| {
        at += 8;
        space.put(at - 8, &x.to_le_bytes())
    };
    push(words.arguments)?;
    for (i, w) in words.bytes[..words.size].split_inclusive(|b| *b == 0).enumerate() {
        if i == words.arguments {
            push(0)?;
        }
        push(word)?;
        word += w.len();
    }
    if words.count == words.arguments {
        push(0)?;
    }
    push(0)?;
    for (key, value) in about {
        push(key)?;
        push(value)?;
    }
    Some(sp)
}

/// What this processor can do, in Linux's words, for programs that choose the fastest way.
fn abilities() -> usize {
    let has = read_reg!("id_aa64isar0_el1");
    let bit = |field: usize, least: usize, bit: usize| ((has >> field & 15 >= least) as usize) << bit;
    0b11 | bit(4, 1, 3) | bit(4, 2, 4) | bit(8, 1, 5) | bit(12, 1, 6) | bit(16, 1, 7)
}
