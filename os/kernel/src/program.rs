//! One program: how it starts, and what it asks the kernel for.
//! shortcut: a single program with a single thread and no interrupts; the scheduler comes next.
use crate::memory::{PAGE, Piece, READ, RUN, Space, TOP, WRITE, left, up};
use crate::{Console, date, files, power_off, random, read_reg, say, since_start};
use core::cell::UnsafeCell;

/// Something the kernel changes. There is one processor and the kernel is never interrupted, so there is one user at a time.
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

struct Open {
    file: &'static [u8],
    at: usize,
}

struct Program {
    space: Space,
    open: [Option<Open>; 64], // 0 is the input; 1 and 2 are the console
    heap: usize,
    heap_end: usize,
    calls: usize,
    touched: usize,
    started: u64,
}

static PROGRAM: Cell<Program> = Cell::new(Program { space: Space::new(), open: [const { None }; 64], heap: 0, heap_end: 0, calls: 0, touched: 0, started: 0 });

unsafe extern "C" {
    fn enter_program(entry: usize, stack: usize) -> !;
}

const STACK: usize = 8 << 20;

/// Starts what the command line says: a path and its arguments. "<file" is its input.
pub fn start(command: &'static str) -> ! {
    random::check();
    let p = PROGRAM.get();
    p.space.open();
    let words = || command.split_ascii_whitespace().filter(|w| !w.starts_with('<'));
    if let Some(input) = command.split_ascii_whitespace().find_map(|w| w.strip_prefix('<')) {
        p.open[0] = Some(Open { file: files::find(input.as_bytes()).expect("the input"), at: 0 });
    }
    let path = words().next().expect("a program to start");
    let elf = files::find(path.as_bytes()).expect("the program");
    let number = |at: usize, size: usize| elf[at..at + size].iter().rev().fold(0usize, |n, &b| n << 8 | b as usize);
    assert!(elf.starts_with(b"\x7fELF\x02\x01") && number(16, 2) == 2 && number(18, 2) == 183, "not a program for this machine");
    let (entry, heads, size, count) = (number(24, 8), number(32, 8), number(54, 2), number(56, 2));
    let mut seen = 0; // where the program finds its own heads
    for i in 0..count {
        let h = heads + i * size;
        let (kind, flags, from, to, inside, whole) = (number(h, 4), number(h + 4, 4) as u32, number(h + 8, 8), number(h + 16, 8), number(h + 32, 8), number(h + 40, 8));
        if kind != 1 {
            continue;
        }
        let may = flags >> 2 & 1 | flags & 2 | (flags & 1) << 2; // read, write, run: the other way round here
        let (start, end) = (to & !(PAGE - 1), up(to + whole));
        assert!(to % PAGE == from % PAGE && end < 1 << 32 && start >= PAGE, "a program that asks for strange places");
        if from <= heads && heads < from + inside {
            seen = to + heads - from;
        }
        p.space.add(Piece { start, end, may }).ok().expect("room for the program");
        if may & WRITE == 0 {
            for at in (start..up(to + inside)).step_by(PAGE) {
                let page = elf.as_ptr() as usize - crate::KOFF + (from & !(PAGE - 1)) + (at - start);
                p.space.show(at, page, may).expect("memory for the program");
            }
        } else {
            unsafe { core::ptr::copy_nonoverlapping(elf[from..from + inside].as_ptr(), to as *mut u8, inside) };
        }
        p.heap = p.heap.max(end);
    }
    unsafe { core::arch::asm!("ic iallu", "dsb ish", "isb") };
    p.heap_end = p.heap;

    let top = TOP - PAGE; // nothing above the stack
    p.space.add(Piece { start: top - STACK, end: top, may: READ | WRITE }).ok().expect("room for a stack");
    let mut stack = top;
    let mut push = |bytes: &[u8]| {
        stack -= bytes.len();
        unsafe { core::ptr::copy_nonoverlapping(bytes.as_ptr(), stack as *mut u8, bytes.len()) };
        stack
    };
    let mut luck = [0; 16];
    random::fill(&mut luck);
    let luck = push(&luck);
    let mut given = [0; 16];
    let mut n = 0;
    for w in words() {
        push(&[0]);
        given[n] = push(w.as_bytes());
        n += 1;
    }
    let name = given[0];
    let about = [(3, seen), (4, size), (5, count), (6, PAGE), (9, entry), (11, 0), (12, 0), (13, 0), (14, 0), (16, abilities()), (17, 100), (23, 0), (25, luck), (31, name), (0, 0)];
    let mut list = [0usize; 64];
    list[0] = n;
    list[1..=n].copy_from_slice(&given[..n]);
    let mut i = n + 3; // the arguments end with a zero, and so does the empty environment
    for (key, value) in about {
        (list[i], list[i + 1]) = (key, value);
        i += 2;
    }
    let sp = (stack - i * 8) & !15;
    unsafe { core::ptr::copy_nonoverlapping(list.as_ptr(), sp as *mut usize, i) };
    say!("starting {command}");
    p.started = since_start();
    unsafe { enter_program(entry, sp) }
}

/// What this processor can do, in Linux's words, for programs that choose the fastest way.
fn abilities() -> usize {
    let has = read_reg!("id_aa64isar0_el1");
    let field = |at: usize| has >> at & 15;
    0b11 | (field(4) >= 1) as usize * 1 << 3 | (field(4) >= 2) as usize * 1 << 4 | (field(8) >= 1) as usize * 1 << 5 | (field(12) >= 1) as usize * 1 << 6 | (field(16) >= 1) as usize * 1 << 7
}

/// What a program had in its registers.
#[repr(C)]
pub struct Frame {
    x: [usize; 31],
    sp: usize,
    at: usize,
    state: usize,
}

#[unsafe(no_mangle)]
extern "C" fn trap(which: usize, f: &mut Frame) {
    let p = PROGRAM.get();
    let (why, place) = (read_reg!("esr_el1"), read_reg!("far_el1"));
    let kind = why >> 26;
    match (which, kind) {
        (8, 0x15) => {
            p.calls += 1;
            f.x[0] = call(p, f.x[8], [f.x[0], f.x[1], f.x[2], f.x[3], f.x[4], f.x[5]]) as usize;
        }
        // Nothing at this address yet, whether the program or the kernel on its behalf was there.
        (8, 0x20 | 0x24) | (4, 0x25) if why & 0x3c == 4 && place < TOP => {
            p.touched += 1;
            let may = if kind == 0x20 { RUN } else if why & 1 << 6 != 0 { WRITE } else { READ };
            if !p.space.touch(place, may) {
                end(p, format_args!("no memory at {place:#x}, wanted at {:#x}", f.at));
            }
        }
        (8, _) => end(p, format_args!("stopped at {:#x}, address {place:#x}, reason {why:#x}", f.at)),
        _ => panic!("trap {which} at {:#x}, address {place:#x}, reason {why:#x}", f.at),
    }
}

fn end(p: &mut Program, how: core::fmt::Arguments) -> ! {
    let ms = (since_start() - p.started) / 1_000_000;
    say!("{how}; it ran {ms} ms, made {} calls, touched new memory {} times, held {} MB at most; {} MB are free", p.calls, p.touched, p.space.most >> 8, left() >> 20);
    power_off()
}

const NO_FILE: isize = -2;
const BAD_NUMBER: isize = -9;
const NO_MEMORY: isize = -12;
const BAD_ADDRESS: isize = -14;
const WRONG: isize = -22;
const TOO_MANY: isize = -24;
const NOT_HERE: isize = -38;

/// A program's own bytes, once it is sure that they are its own.
fn bytes(p: &Program, at: usize, size: usize) -> Result<&'static [u8], isize> {
    match size {
        0 => Ok(&[]),
        _ if p.space.allows(at, size, READ) => Ok(unsafe { core::slice::from_raw_parts(at as *const u8, size) }),
        _ => Err(BAD_ADDRESS),
    }
}

fn bytes_mut(p: &Program, at: usize, size: usize) -> Result<&'static mut [u8], isize> {
    match size {
        0 => Ok(&mut []),
        _ if p.space.allows(at, size, READ | WRITE) => Ok(unsafe { core::slice::from_raw_parts_mut(at as *mut u8, size) }),
        _ => Err(BAD_ADDRESS),
    }
}

fn put(p: &Program, at: usize, numbers: &[u64]) -> isize {
    match bytes_mut(p, at, numbers.len() * 8) {
        Ok(to) => {
            for (to, n) in to.chunks_mut(8).zip(numbers) {
                to.copy_from_slice(&n.to_le_bytes());
            }
            0
        }
        Err(e) => e,
    }
}

fn call(p: &mut Program, number: usize, a: [usize; 6]) -> isize {
    ask(p, number, a).unwrap_or_else(|e| e)
}

fn ask(p: &mut Program, number: usize, a: [usize; 6]) -> Result<isize, isize> {
    // A piece of memory that a program names: whole pages of its own.
    let range = |at: usize, size: usize| match at.checked_add(size).filter(|end| at % PAGE == 0 && size > 0 && *end <= TOP) {
        Some(end) => Ok(at..up(end)),
        None => Err(WRONG),
    };
    let full = |_| NO_MEMORY;
    Ok(match number {
        // Files.
        56 => {
            let mut path = [0; 256];
            let mut n = 0;
            loop {
                let b = bytes(p, a[1] + n, 1)?[0];
                if b == 0 || n == path.len() {
                    break;
                }
                path[n] = b;
                n += 1;
            }
            let file = files::find(&path[..n]).filter(|_| a[2] & 3 == 0).ok_or(NO_FILE)?;
            let free = (3..p.open.len()).find(|i| p.open[*i].is_none()).ok_or(TOO_MANY)?;
            p.open[free] = Some(Open { file, at: 0 });
            free as isize
        }
        57 => p.open.get_mut(a[0]).and_then(Option::take).map(|_| 0).ok_or(BAD_NUMBER)?,
        62 => {
            let o = p.open.get_mut(a[0]).and_then(Option::as_mut).ok_or(BAD_NUMBER)?;
            let from = [0, o.at, o.file.len()].get(a[2]).copied().ok_or(WRONG)?;
            o.at = from.checked_add_signed(a[1] as isize).ok_or(WRONG)?;
            o.at as isize
        }
        63 => {
            let to = bytes_mut(p, a[1], a[2])?;
            read(p, a[0], to)?
        }
        64 => write(a[0], bytes(p, a[1], a[2])?)?,
        65 | 66 => {
            let list = bytes(p, a[1], a[2].min(1024) * 16)?;
            let mut sum = 0;
            for v in list.chunks(16) {
                let at = |i: usize| usize::from_le_bytes(v[i..i + 8].try_into().unwrap());
                let done = if number == 65 { read(p, a[0], bytes_mut(p, at(0), at(8))?)? } else { write(a[0], bytes(p, at(0), at(8))?)? };
                sum += done;
                if (done as usize) < at(8) {
                    break;
                }
            }
            sum
        }
        80 => {
            let o = p.open.get(a[0]).and_then(Option::as_ref);
            if o.is_none() && a[0] > 2 {
                return Err(BAD_NUMBER);
            }
            // Its kind and rights, and its size.
            let (kind, size) = o.map_or((0o020600, 0), |o| (0o100444, o.file.len() as u64));
            let mut about = [0; 16];
            (about[2], about[6], about[7]) = (1 << 32 | kind, size, 4096);
            put(p, a[1], &about)
        }
        25 => (a[0] < 3 || p.open.get(a[0]).is_some_and(Option::is_some)).then_some(0).ok_or(BAD_NUMBER)?,
        73 => 0, // whether there is anything new on 0, 1 and 2: Rust asks at the start whether they are open

        // Memory.
        214 => {
            let to = a[0];
            if to >= p.heap && to < p.heap + (1 << 30) && to > p.heap_end && up(to) > up(p.heap_end) {
                p.space.add(Piece { start: up(p.heap_end), end: up(to), may: READ | WRITE }).map_err(full)?;
            }
            if to >= p.heap_end && to < p.heap + (1 << 30) {
                p.heap_end = to; // shortcut: it never shrinks
            }
            p.heap_end as isize
        }
        215 => {
            p.space.drop(range(a[0], a[1])?).map_err(full)?;
            0
        }
        216 => {
            let (old, new) = (range(a[0], a[1])?, range(a[0], a[2])?);
            let piece = p.space.piece(old.start).filter(|x| x.end >= old.end).ok_or(BAD_ADDRESS)?;
            if new.len() <= old.len() {
                if new.end < old.end {
                    p.space.drop(new.end..old.end).map_err(full)?;
                }
                return Ok(a[0] as isize);
            }
            if a[3] & !1 != 0 {
                return Err(WRONG);
            }
            if a[3] & 1 == 0 {
                return Err(NO_MEMORY);
            }
            let to = p.space.room(new.len()).ok_or(NO_MEMORY)?;
            p.space.add(Piece { start: to, end: to + new.len(), may: piece.may }).map_err(full)?;
            p.space.carry(old.clone(), to).ok_or(NO_MEMORY)?;
            p.space.drop(old).map_err(full)?;
            to as isize
        }
        222 => {
            let (size, may, flags) = (up(a[1]), a[2] as u32 & 7, a[3]);
            if size == 0 || a[1] > TOP || may & (WRITE | RUN) == WRITE | RUN {
                return Err(WRONG);
            }
            let file = match flags & 0x20 {
                0 => Some(p.open.get(a[4]).and_then(Option::as_ref).ok_or(BAD_NUMBER)?.file),
                _ => None,
            };
            if file.is_some_and(|f| may & WRITE != 0 || a[5] % PAGE != 0 || a[5] + size > up(f.len())) {
                return Err(WRONG);
            }
            let to = if flags & 0x10 != 0 {
                let r = range(a[0], size)?;
                p.space.drop(r).map_err(full)?;
                a[0]
            } else {
                p.space.room(size).ok_or(NO_MEMORY)?
            };
            p.space.add(Piece { start: to, end: to + size, may }).map_err(full)?;
            for at in (0..size).step_by(PAGE).filter(|_| file.is_some()) {
                p.space.show(to + at, file.unwrap().as_ptr() as usize - crate::KOFF + a[5] + at, may).ok_or(NO_MEMORY)?;
            }
            to as isize
        }
        226 => {
            let may = a[2] as u32 & 7;
            let r = range(a[0], a[1])?;
            if may & (WRITE | RUN) == WRITE | RUN || !p.space.allows(r.start, r.len(), 0) {
                return Err(NO_MEMORY);
            }
            p.space.allow(r, may).map_err(full)?;
            0
        }
        233 => 0, // advice about memory

        // Time and luck.
        113 => {
            let since = since_start();
            let ns = if a[0] == 0 || a[0] == 5 { date() * 1_000_000_000 + since % 1_000_000_000 } else { since };
            put(p, a[1], &[ns / 1_000_000_000, ns % 1_000_000_000])
        }
        278 => {
            random::fill(bytes_mut(p, a[0], a[1])?);
            a[1] as isize
        }

        // Signals are taken note of and never sent: a program that fails ends.
        134 | 135 | 132 => {
            let (old, size) = if number == 132 { (a[1], 24) } else { (a[2], if number == 134 { 32 } else { 8 }) };
            if old != 0 {
                bytes_mut(p, old, size)?.fill(0);
                if number == 132 {
                    bytes_mut(p, old + 8, 1)?[0] = 2; // there was none
                }
            }
            0
        }
        96 | 172 | 178 => 1, // its number
        174..=177 => 0,
        124 => 0,
        93 | 94 => end(p, format_args!("the program ended with {}", a[0] as i32)),
        _ => {
            say!("the program asks for {number}, which this kernel does not know");
            NOT_HERE
        }
    })
}

fn read(p: &mut Program, number: usize, to: &mut [u8]) -> Result<isize, isize> {
    let o = p.open.get_mut(number).and_then(Option::as_mut).ok_or(BAD_NUMBER)?;
    let rest = &o.file[o.at.min(o.file.len())..];
    let n = to.len().min(rest.len());
    to[..n].copy_from_slice(&rest[..n]);
    o.at += n;
    Ok(n as isize)
}

fn write(number: usize, what: &[u8]) -> Result<isize, isize> {
    if number != 1 && number != 2 {
        return Err(BAD_NUMBER);
    }
    Console.put(what);
    Ok(what.len() as isize)
}
