//! What programs ask for, by Linux's numbers for 64 bit ARM.
use crate::memory::{AT_ONCE, Full, PAGE, Piece, READ, RUN, TOP, WRITE, up};
use crate::program::*;
use crate::things::{self, Kind};
use crate::turns::{All, Frame, PROGRAMS, THREADS, HOLDS, Held, Life, State, blockable, keep_floats};
use crate::{KOFF, cpu, date, files, random, say, since_start};
use core::arch::asm;

/// How much one call copies at most. Nobody else gets into the kernel meanwhile, and programs ask again for the rest.
const LONG: usize = 256 << 10;
/// The call waits. It is made again once something changed that the thread wants.
const LATER: isize = -10_000;
/// The registers are already as they should be.
const SET: isize = -10_001;
/// The thread waits, and whoever wakes it leaves the answer.
const TOLD: isize = -10_002;

pub fn answer(all: &mut All, t: usize, f: &mut Frame) {
    let (number, a) = (f.x[8], [f.x[0], f.x[1], f.x[2], f.x[3], f.x[4], f.x[5]]);
    cpu::visit_for(number);
    all.threads[t].again = false;
    match ask(all, t, f, number, a).unwrap_or_else(|e| e) {
        LATER => {
            f.at -= 4; // to the instruction that asked
            let until = all.threads[t].until;
            all.threads[t].again = true;
            all.wait(t, State::Change, until);
        }
        SET | TOLD => {}
        n => {
            f.x[0] = n as usize;
            let own = &mut all.threads[t];
            (own.until, own.done, own.place) = (0, 0, 0);
        }
    }
}

/// The thread waits until one of these changes.
fn later(all: &mut All, t: usize, wants: u128) -> isize {
    all.threads[t].wants = wants;
    LATER
}

/// Part of a call is done. It goes on at once, but others get into the kernel first.
fn go_on(all: &mut All, t: usize, f: &mut Frame, done: usize) -> isize {
    all.threads[t].done = done;
    f.at -= 4;
    SET
}

/// Whether the time of a call that waits is over. The first time it is asked, the time begins.
fn over(all: &mut All, t: usize, ns: u64) -> bool {
    let own = &mut all.threads[t];
    if own.until == 0 {
        own.until = since_start().saturating_add(ns);
    }
    since_start() >= own.until
}

fn held(all: &mut All, t: usize, number: usize) -> Result<usize, isize> {
    all.program(t).held.get(number).copied().flatten().map(|h| h.thing).ok_or(BAD_NUMBER)
}

/// Gives a thing the lowest free number.
fn hold(all: &mut All, t: usize, thing: usize, leave: bool, least: usize) -> Result<isize, isize> {
    let held = &mut all.program(t).held;
    match (least..HOLDS).find(|i| held[*i].is_none()) {
        Some(i) => {
            held[i] = Some(Held { thing, leave });
            Ok(i as isize)
        }
        None => {
            things::all().close(thing);
            Err(FULL)
        }
    }
}

fn put(all: &mut All, t: usize, at: usize, numbers: &[usize]) -> Result<isize, isize> {
    for (i, n) in numbers.iter().enumerate() {
        all.space(t).put(at.wrapping_add(i * 8), &n.to_le_bytes()).ok_or(BAD_ADDRESS)?;
    }
    Ok(0)
}

fn get(all: &mut All, t: usize, at: usize) -> Result<usize, isize> {
    let mut b = [0; 8];
    all.space(t).get(at, &mut b).ok_or(BAD_ADDRESS)?;
    Ok(usize::from_le_bytes(b))
}

fn get_half(all: &mut All, t: usize, at: usize) -> Result<u32, isize> {
    let mut b = [0; 4];
    all.space(t).get(at, &mut b).ok_or(BAD_ADDRESS)?;
    Ok(u32::from_le_bytes(b))
}

/// A time of a program, in seconds and nanoseconds.
fn time(all: &mut All, t: usize, at: usize) -> Result<u64, isize> {
    let (s, ns) = (get(all, t, at)? as u64, get(all, t, at.wrapping_add(8))? as u64);
    if ns >= 1_000_000_000 || s > i64::MAX as u64 {
        return Err(WRONG);
    }
    Ok(s.saturating_mul(1_000_000_000).saturating_add(ns))
}

/// A text of a program, up to its zero.
fn text(all: &mut All, t: usize, at: usize, to: &mut [u8]) -> Result<usize, isize> {
    let mut n = 0;
    loop {
        let page = all.space(t).page(at.checked_add(n).ok_or(BAD_ADDRESS)?, READ).ok_or(BAD_ADDRESS)?;
        let end = page.iter().position(|b| *b == 0);
        let part = &page[..end.unwrap_or(page.len())];
        to.get_mut(n..n + part.len()).ok_or(-36isize)?.copy_from_slice(part);
        n += part.len();
        if end.is_some() {
            return Ok(n);
        }
    }
}

/// A path as the files are named: from the start, without "/" or "./" before it.
fn path<'a>(all: &mut All, t: usize, at: usize, to: &'a mut [u8; 256]) -> Result<&'a [u8], isize> {
    let n = text(all, t, at, to)?;
    let mut path = &to[..n];
    while let Some(rest) = path.strip_prefix(b"/").or_else(|| path.strip_prefix(b"./")) {
        path = rest;
    }
    Ok(path)
}

/// Goes over a program's memory page by page, until one is not used up. Waits only when nothing was done at all.
fn each_page(all: &mut All, t: usize, thing: usize, at: usize, size: usize, may: u32, mut f: impl FnMut(&mut [u8]) -> Result<usize, isize>) -> Result<isize, isize> {
    let mut done = 0;
    loop {
        let page = match size - done {
            0 if size > 0 => break,
            0 => &mut [],
            _ => at.checked_add(done).and_then(|at| all.space(t).page(at, may)).ok_or(BAD_ADDRESS).or_else(|e| if done > 0 { Ok(&mut [][..]) } else { Err(e) })?,
        };
        let n = page.len().min(size - done);
        match f(&mut page[..n]) {
            Ok(k) => {
                done += k;
                if k < n || n == 0 {
                    break;
                }
            }
            Err(_) if done > 0 => break,
            Err(AGAIN) if things::all().thing(thing).patient => return Err(later(all, t, things::all().waits_for(thing))),
            Err(e) => return Err(e),
        }
    }
    Ok(done as isize)
}

fn read(all: &mut All, t: usize, number: usize, at: usize, size: usize) -> Result<isize, isize> {
    let thing = held(all, t, number)?;
    each_page(all, t, thing, at, size.min(LONG), WRITE, |page| things::all().read(thing, page))
}

/// Writes what there is room for now.
fn write(all: &mut All, t: usize, number: usize, at: usize, size: usize) -> Result<isize, isize> {
    let thing = held(all, t, number)?;
    if things::all().would_cut(thing, size) {
        return Err(if things::all().thing(thing).patient { later(all, t, things::all().waits_for(thing)) } else { AGAIN });
    }
    let done = each_page(all, t, thing, at, size.min(LONG), READ, |page| things::all().write(thing, page));
    if done == Err(NO_READER) {
        all.signal_thread(t, 13);
    }
    done
}

/// Waits until everything is written, unless the program said that it does not want to wait.
fn write_all(all: &mut All, t: usize, number: usize, at: usize, size: usize) -> Result<isize, isize> {
    let thing = things::all().thing(held(all, t, number)?);
    let waits = thing.patient && matches!(thing.kind, Kind::ToPipe(_) | Kind::Console);
    let mut done = all.threads[t].done;
    loop {
        match write(all, t, number, at.wrapping_add(done), size - done) {
            Ok(n) => {
                done += n as usize;
                if !waits || done == size || n as usize == LONG {
                    return Ok(done as isize);
                }
            }
            Err(LATER) => {
                all.threads[t].done = done;
                return Err(LATER);
            }
            Err(e) => return if done > 0 { Ok(done as isize) } else { Err(e) },
        }
    }
}

/// What Linux tells about a file: only its kind, rights and size are real.
fn about(all: &mut All, t: usize, at: usize, kind: Kind) -> Result<isize, isize> {
    let (mode, size) = match kind {
        Kind::File { data, .. } => (0o100555, data.len()),
        Kind::FromPipe(_) | Kind::ToPipe(_) => (0o010600, 0),
        _ => (0o020666, 0),
    };
    let mut about = [0; 16];
    (about[2], about[6], about[7]) = (1 << 32 | mode, size, PAGE);
    put(all, t, at, &about)
}

/// The physical address of a word that threads wait for.
fn word(all: &mut All, t: usize, at: usize) -> Result<usize, isize> {
    if at % 4 != 0 {
        return Err(WRONG);
    }
    Ok(all.space(t).page(at, READ).ok_or(BAD_ADDRESS)?.as_ptr() as usize - KOFF)
}

fn value(word: usize) -> u32 {
    unsafe { ((word + KOFF) as *const u32).read_volatile() }
}

fn ask(all: &mut All, t: usize, f: &mut Frame, number: usize, a: [usize; 6]) -> Result<isize, isize> {
    let id = all.threads[t].id;
    let p = all.threads[t].program;
    let space = all.space(t);
    things::all().maker = all.programs[p].id;
    let full = |_: Full| NO_MEMORY;
    // A piece of memory that a program names: whole pages of its own.
    let range = |at: usize, size: usize| match at.checked_add(size).filter(|end| at % PAGE == 0 && size > 0 && *end <= TOP) {
        Some(end) => Ok(at..up(end)),
        None => Err(WRONG),
    };
    Ok(match number {
        /* ---------- things held by number ---------- */
        56 => {
            let mut to = [0; 256];
            let path = path(all, t, a[1], &mut to)?;
            let kind = match (path, files::find(path)) {
                (b"dev/null", _) => Kind::Nothing,
                (_, Some(data)) if a[2] & 3 == 0 => Kind::File { data, at: 0 },
                (_, Some(_)) => return Err(-30), // nothing here can be written
                _ => return Err(NO_FILE),
            };
            let thing = things::all().new(kind, a[2] & 0x800 == 0)?;
            hold(all, t, thing, a[2] & 0x8_0000 != 0, 0)?
        }
        57 => {
            let h = all.program(t).held.get_mut(a[0]).and_then(Option::take).ok_or(BAD_NUMBER)?;
            things::all().close(h.thing);
            0
        }
        23 | 24 => {
            let thing = held(all, t, a[0])?;
            if number == 24 && (a[0] == a[1] || a[1] >= HOLDS) {
                return Err(WRONG);
            }
            things::all().thing(thing).users += 1;
            if number == 23 {
                return hold(all, t, thing, false, 0);
            }
            if let Some(old) = all.program(t).held[a[1]].replace(Held { thing, leave: a[2] & 0x8_0000 != 0 }) {
                things::all().close(old.thing);
            }
            a[1] as isize
        }
        25 => {
            let thing = held(all, t, a[0])?;
            let own = all.program(t).held[a[0]].as_mut().unwrap();
            match a[1] {
                0 | 1030 => {
                    things::all().thing(thing).users += 1;
                    return hold(all, t, thing, a[1] != 0, a[2]);
                }
                1 => own.leave as isize,
                2 => {
                    own.leave = a[2] & 1 != 0;
                    0
                }
                3 => {
                    let thing = things::all().thing(thing);
                    let way = match thing.kind {
                        Kind::File { .. } | Kind::FromPipe(_) => 0,
                        Kind::ToPipe(_) => 1,
                        _ => 2,
                    };
                    way | if thing.patient { 0 } else { 0x800 }
                }
                4 => {
                    things::all().thing(thing).patient = a[2] & 0x800 == 0;
                    0
                }
                _ => return Err(WRONG),
            }
        }
        59 => {
            let ends = things::all().pipe(a[1] & 0x800 == 0)?;
            let leave = a[1] & 0x8_0000 != 0;
            let from = hold(all, t, ends[0], leave, 0).inspect_err(|_| things::all().close(ends[1]))?;
            let to = hold(all, t, ends[1], leave, 0);
            let told = to.and_then(|to| put(all, t, a[0], &[from as usize | (to as usize) << 32]));
            if told.is_err() {
                // The program would never learn the numbers.
                for n in [Ok(from), to].into_iter().flatten() {
                    let h = all.program(t).held[n as usize].take().unwrap();
                    things::all().close(h.thing);
                }
            }
            told?
        }
        62 => {
            let thing = held(all, t, a[0])?;
            let Kind::File { data, at } = &mut things::all().thing(thing).kind else { return Err(-29) };
            let from = [0, *at, data.len()].get(a[2]).copied().ok_or(WRONG)?;
            *at = from.checked_add_signed(a[1] as isize).ok_or(WRONG)?;
            *at as isize
        }
        63 => read(all, t, a[0], a[1], a[2])?,
        64 => write_all(all, t, a[0], a[1], a[2])?,
        // shortcut: 66 may write less than was asked where Linux would wait; programs ask again for the rest
        65 | 66 => {
            let mut sum = 0;
            for i in 0..a[2].min(1024) {
                let part = a[1].wrapping_add(i * 16);
                let done = get(all, t, part).and_then(|at| Ok((at, get(all, t, part.wrapping_add(8))?)));
                let done = done.and_then(|(at, size)| match size {
                    0 => Ok((0, 0)),
                    _ => Ok((if number == 65 { read(all, t, a[0], at, size)? } else { write(all, t, a[0], at, size)? }, size)),
                });
                match done {
                    Ok((n, size)) => {
                        sum += n;
                        if (n as usize) < size || sum as usize >= LONG {
                            break;
                        }
                    }
                    Err(_) if sum > 0 => break,
                    Err(e) => return Err(e),
                }
            }
            sum
        }
        67 => {
            let thing = held(all, t, a[0])?;
            let Kind::File { data, .. } = things::all().thing(thing).kind else { return Err(-29) };
            let rest = &data[a[3].min(data.len())..];
            let n = rest.len().min(a[2]).min(LONG);
            space.put(a[1], &rest[..n]).ok_or(BAD_ADDRESS)?;
            n as isize
        }
        80 => {
            let thing = held(all, t, a[0])?;
            about(all, t, a[1], things::all().thing(thing).kind)?
        }
        79 => {
            let mut to = [0; 256];
            let path = path(all, t, a[1], &mut to)?;
            if path.is_empty() && a[3] & 0x1000 != 0 {
                let thing = held(all, t, a[0])?;
                return about(all, t, a[2], things::all().thing(thing).kind);
            }
            about(all, t, a[2], Kind::File { data: files::find(path).ok_or(NO_FILE)?, at: 0 })?
        }
        48 | 439 => {
            let mut to = [0; 256];
            files::find(path(all, t, a[1], &mut to)?).map(|_| 0).ok_or(NO_FILE)?
        }
        17 => {
            space.put(a[0], b"/\0").ok_or(BAD_ADDRESS)?;
            2
        }
        19 => {
            let thing = things::all().new(Kind::Count(a[0] as u64), a[1] & 0x800 == 0)?;
            hold(all, t, thing, a[1] & 0x8_0000 != 0, 0)?
        }

        /* ---------- waiting for several things ---------- */
        20 => {
            let thing = things::all().watch()?;
            hold(all, t, thing, a[0] & 0x8_0000 != 0, 0)?
        }
        21 => {
            let (list, thing) = (held(all, t, a[0])?, held(all, t, a[2])?);
            let (what, word) = if a[1] == 2 { (0, 0) } else { (get_half(all, t, a[3])?, get(all, t, a[3].wrapping_add(8))?) };
            things::all().set_watch(list, a[1], a[2], thing, what, word as u64)?;
            0
        }
        22 => {
            let list = held(all, t, a[0])?;
            if a[2] as i32 <= 0 {
                return Err(WRONG);
            }
            let n = things::all().watched(list, a[2].min(1 << 20), |i, what, word| {
                space.put(a[1].checked_add(i * 16)?, &(what as u64).to_le_bytes())?;
                space.put(a[1].checked_add(i * 16 + 8)?, &word.to_le_bytes())
            })?;
            let ms = a[3] as i32;
            match n.ok_or(BAD_ADDRESS)? {
                0 if ms < 0 || ms > 0 && !over(all, t, ms as u64 * 1_000_000) => return Err(later(all, t, things::all().waits_for(list))),
                n => n as isize,
            }
        }
        73 => {
            let ns = if a[2] == 0 { None } else { Some(time(all, t, a[2])?) };
            let (mut n, mut wants) = (0, 0);
            for i in 0..a[1].min(HOLDS) {
                let at = a[0].wrapping_add(i * 8);
                let asked = get(all, t, at)?;
                let number = asked as i32;
                let now = match held(all, t, number as usize) {
                    _ if number < 0 => 0,
                    Ok(thing) => {
                        wants |= things::all().waits_for(thing);
                        things::all().ready(thing).0 & (asked >> 32 & 0xffff | 0x18) as u32
                    }
                    Err(_) => 0x20,
                };
                space.put(at.wrapping_add(6), &(now as u16).to_le_bytes()).ok_or(BAD_ADDRESS)?;
                n += (now != 0) as isize;
            }
            match ns {
                None if n == 0 => return Err(later(all, t, wants)),
                Some(ns) if n == 0 && ns > 0 && !over(all, t, ns) => return Err(later(all, t, wants)),
                _ => n,
            }
        }

        /* ---------- memory ---------- */
        214 => {
            let to = a[0];
            if to >= space.heap_end && to < space.heap + (1 << 30) {
                let more = up(space.heap_end)..up(to);
                if !more.is_empty() && space.is_free(&more) {
                    space.add(Piece { start: more.start, end: more.end, may: READ | WRITE }).map_err(full)?;
                }
                if more.is_empty() || space.piece(more.end - 1).is_some() {
                    space.heap_end = to; // shortcut: it never shrinks
                }
            }
            space.heap_end as isize
        }
        215 => {
            let whole = range(a[0], a[1])?;
            let part = space.part(whole.start + all.threads[t].done..whole.end);
            space.drop(part.clone()).map_err(full)?;
            if part.end < whole.end {
                return Ok(go_on(all, t, f, part.end - whole.start));
            }
            0
        }
        216 => {
            let (old, new) = (range(a[0], a[1])?, range(a[0], a[2])?);
            let piece = space.piece(old.start).filter(|x| x.end >= old.end);
            if piece.is_none() && all.threads[t].done == 0 {
                return Err(BAD_ADDRESS); // when it goes on, it is cut already
            }
            if new.len() <= old.len() {
                let part = space.part(new.end + all.threads[t].done..old.end);
                space.drop(part.clone()).map_err(full)?;
                if part.end < old.end {
                    return Ok(go_on(all, t, f, part.end - new.end));
                }
                return Ok(a[0] as isize);
            }
            if a[3] & !1 != 0 {
                return Err(WRONG);
            }
            if a[3] & 1 == 0 {
                return Err(NO_MEMORY);
            }
            let done = all.threads[t].done;
            if let Some(piece) = piece.filter(|_| done == 0) {
                let to = space.room(new.len()).ok_or(NO_MEMORY)?;
                space.add(Piece { start: to, end: to + new.len(), may: piece.may }).map_err(full)?;
                all.threads[t].place = to;
            }
            let to = all.threads[t].place;
            let part = space.part(old.start + done..old.end);
            space.carry(part.clone(), to + done).ok_or(NO_MEMORY)?;
            space.drop(part.clone()).map_err(full)?;
            if part.end < old.end {
                return Ok(go_on(all, t, f, part.end - old.start));
            }
            to as isize
        }
        222 => {
            if a[1] == 0 || a[1] > TOP || a[2] as u32 & (WRITE | RUN) == WRITE | RUN {
                return Err(WRONG);
            }
            let (size, may, flags) = (up(a[1]), a[2] as u32 & 7, a[3]);
            let file = match flags & 0x20 {
                0 => {
                    let thing = held(all, t, a[4])?;
                    let Kind::File { data, .. } = things::all().thing(thing).kind else { return Err(-19) };
                    Some(data)
                }
                _ => None,
            };
            if file.is_some_and(|f| may & WRITE != 0 || a[5] % PAGE != 0 || a[5].checked_add(size).is_none_or(|end| end > up(f.len()))) {
                return Err(WRONG);
            }
            let wanted = range(a[0], size);
            let to = if all.threads[t].place != 0 {
                all.threads[t].place // the rest of a file
            } else if flags & 0x10 != 0 {
                let whole = wanted?;
                let part = space.part(whole.start + all.threads[t].done..whole.end);
                space.drop(part.clone()).map_err(full)?;
                if part.end < whole.end {
                    return Ok(go_on(all, t, f, part.end - whole.start));
                }
                if !space.is_free(&whole) {
                    return Ok(go_on(all, t, f, 0)); // another thread put something there meanwhile: once more
                }
                a[0]
            } else if let Some(r) = wanted.ok().filter(|r| r.start >= PAGE && r.end <= TOP - (1 << 30) && space.is_free(r)) {
                r.start // where the program would like it
            } else {
                space.room(size).ok_or(NO_MEMORY)?
            };
            if all.threads[t].place == 0 {
                space.add(Piece { start: to, end: to + size, may }).map_err(full)?;
                all.threads[t].done = 0; // what was there is gone
            }
            if let Some(file) = file {
                let from = all.threads[t].done;
                let end = size.min(from + AT_ONCE * PAGE);
                for at in (from..end).step_by(PAGE) {
                    space.show(to + at, file.as_ptr() as usize - KOFF + a[5] + at, may).ok_or(NO_MEMORY)?;
                }
                if end < size {
                    all.threads[t].place = to;
                    return Ok(go_on(all, t, f, end));
                }
            }
            to as isize
        }
        226 => {
            let may = a[2] as u32 & 7;
            let r = range(a[0], a[1])?;
            if may & (WRITE | RUN) == WRITE | RUN || !space.allows(r.start, r.len(), 0) {
                return Err(NO_MEMORY);
            }
            // shortcut: Linux would hand out a copy of a file's page here; nothing the app runs asks for one
            let part = space.part(r.start + all.threads[t].done..r.end);
            if may & WRITE != 0 && space.borrows(part.clone()) {
                return Err(-13);
            }
            space.allow(part.clone(), may).map_err(full)?;
            if part.end < r.end {
                return Ok(go_on(all, t, f, part.end - r.start));
            }
            0
        }
        // Advice. Only "I no longer need what is in there" changes anything, because it promises zeros.
        // shortcut: the pages of a file are kept, as it would have to be shown again
        233 => {
            let r = range(a[0], a[1])?;
            if a[2] == 4 && space.piece(r.start).is_some_and(|p| p.end >= r.end && p.may & WRITE != 0) {
                let part = space.part(r.start + all.threads[t].done..r.end);
                space.forget(part.clone());
                if part.end < r.end {
                    return Ok(go_on(all, t, f, part.end - r.start));
                }
            }
            0
        }

        /* ---------- threads and programs ---------- */
        220 => begin(all, t, f, a)?,
        221 => become_another(all, t, f, a)?,
        93 => {
            let clear = all.threads[t].clear;
            if clear != 0 && space.put(clear, &[0; 4]).is_some() {
                let w = word(all, t, clear)?;
                all.wake(w, u32::MAX, 1);
            }
            if all.programs[p].threads == 1 {
                all.end(p, (a[0] & 0xff) << 8, format_args!("with {}", a[0] as u8));
            } else {
                all.threads[t].state = State::Dead;
            }
            SET
        }
        94 => {
            all.end(p, (a[0] & 0xff) << 8, format_args!("with {}", a[0] as u8));
            SET
        }
        260 => {
            let (me, wanted) = (all.programs[p].id, a[0] as i32);
            let mine = |x: &crate::turns::Program| x.life != Life::Free && x.parent == me && (wanted <= 0 || x.id == wanted as usize);
            if !all.programs.iter().any(mine) {
                return Err(-10);
            }
            let Some(child) = all.programs.iter().position(|x| mine(x) && matches!(x.life, Life::Ended(_))) else {
                return if a[2] & 1 != 0 { Ok(0) } else { Err(later(all, t, things::PROGRAM)) };
            };
            let Life::Ended(how) = all.programs[child].life else { unreachable!() };
            if a[1] != 0 {
                space.put(a[1], &(how as u32).to_le_bytes()).ok_or(BAD_ADDRESS)?;
            }
            if a[3] != 0 {
                put(all, t, a[3], &[0; 18])?; // shortcut: how much it used is not counted
            }
            all.programs[child].life = Life::Free;
            all.programs[child].id as isize
        }
        96 => {
            all.threads[t].clear = a[0];
            id as isize
        }
        178 => id as isize,
        172 => all.programs[p].id as isize,
        173 => all.programs[p].parent as isize,
        174..=177 => 0,
        123 => {
            if a[1] < 8 {
                return Err(WRONG);
            }
            put(all, t, a[2], &[(1 << all.cpu_count) - 1])?;
            8
        }
        124 => {
            // To the end of the queue.
            f.x[0] = 0;
            all.ready_later(t);
            SET
        }
        98 => {
            let (how, bits) = (a[1] & 0x7f, if matches!(a[1] & 0x7f, 9 | 10) { a[5] as u32 } else { u32::MAX });
            let w = word(all, t, a[0])?;
            if bits == 0 {
                return Err(WRONG); // nobody could wake it
            }
            match how {
                0 | 9 => {
                    let mut until = 0;
                    if a[3] != 0 {
                        let ns = time(all, t, a[3])?;
                        until = match (how, a[1] & 0x100 != 0) {
                            (0, _) => since_start().saturating_add(ns),
                            (_, false) => ns,
                            (_, true) => since_start().saturating_add(ns.saturating_sub(date())),
                        }
                        .max(1);
                    }
                    if value(w) != a[2] as u32 {
                        return Err(AGAIN);
                    }
                    all.wait(t, State::Word(w, bits), until);
                    TOLD
                }
                1 | 10 => all.wake(w, bits, a[2].min(i32::MAX as usize)) as isize,
                3 | 4 => {
                    if how == 4 && value(w) != a[5] as u32 {
                        return Err(AGAIN);
                    }
                    let to = word(all, t, a[4])?;
                    let n = all.wake(w, u32::MAX, a[2].min(i32::MAX as usize));
                    (n + all.move_waiters(w, to, a[3])) as isize
                }
                _ => return Err(NOT_HERE),
            }
        }

        /* ---------- time and luck ---------- */
        101 | 115 => {
            let at = if number == 101 { a[0] } else { a[2] };
            let ns = time(all, t, at)?;
            let until = match (number, a[1] & 1, a[0]) {
                (115, 1, 0) => since_start().saturating_add(ns.saturating_sub(date())),
                (115, 1, _) => ns,
                _ => since_start().saturating_add(ns),
            };
            if until <= since_start() {
                return Ok(0);
            }
            all.wait(t, State::Time, until);
            TOLD
        }
        113 => {
            let ns = if matches!(a[0], 0 | 5) { date() } else { since_start() } as usize;
            put(all, t, a[1], &[ns / 1_000_000_000, ns % 1_000_000_000])?
        }
        114 => put(all, t, a[1], &[0, 1])?,
        278 => {
            let mut done = 0;
            while done < a[1].min(PAGE) {
                let mut part = [0; 256];
                let n = part.len().min(a[1].min(PAGE) - done);
                random::fill(&mut part[..n]);
                space.put(a[0].wrapping_add(done), &part[..n]).ok_or(BAD_ADDRESS)?;
                done += n;
            }
            done as isize
        }

        /* ---------- signals ---------- */
        134 => {
            if a[0] == 0 || a[0] > 64 || matches!(a[0], 9 | 19) && a[1] != 0 {
                return Err(WRONG);
            }
            let old = all.program(t).answers[a[0]];
            if a[1] != 0 {
                let mut new = [0; 4];
                for (i, n) in new.iter_mut().enumerate() {
                    *n = get(all, t, a[1].wrapping_add(i * 8))?;
                }
                all.program(t).answers[a[0]] = new;
            }
            if a[2] != 0 {
                put(all, t, a[2], &old)?;
            }
            0
        }
        135 => {
            let old = all.threads[t].blocked;
            if a[1] != 0 {
                let new = blockable(get(all, t, a[1])? << 1);
                all.threads[t].blocked = match a[0] {
                    0 => old | new,
                    1 => old & !new,
                    2 => new,
                    _ => return Err(WRONG),
                };
            }
            if a[2] != 0 {
                put(all, t, a[2], &[old as usize >> 1])?;
            }
            0
        }
        132 => {
            let (stack, size) = all.threads[t].other_stack;
            if a[1] != 0 {
                put(all, t, a[1], &[stack, if size == 0 { 2 } else { 0 }, size])?;
            }
            if a[0] != 0 {
                let off = get_half(all, t, a[0].wrapping_add(8))? & 2 != 0;
                all.threads[t].other_stack = if off { (0, 0) } else { (get(all, t, a[0])?, get(all, t, a[0].wrapping_add(16))?) };
            }
            0
        }
        139 => {
            all.signal_handled(t, f);
            SET
        }
        129..=131 => {
            let (who, signal) = if number == 131 { (a[1], a[2]) } else { (a[0], a[1]) };
            if signal > 63 {
                return Err(WRONG);
            }
            // Only itself and what it started.
            let mine = |all: &All, i: usize| i == p || all.programs[i].parent == all.programs[p].id && all.programs[i].life == Life::Alive;
            if number == 129 {
                let to = (0..all.programs.len()).find(|i| all.programs[*i].life != Life::Free && all.programs[*i].id == who).ok_or(-3isize)?;
                if !mine(all, to) {
                    return if matches!(all.programs[to].life, Life::Ended(_)) { Ok(0) } else { Err(NOT_ALLOWED) };
                }
                all.signal(to, signal);
            } else {
                let to = all.threads.iter().position(|x| !matches!(x.state, State::Free | State::Dead) && x.id == who).ok_or(-3isize)?;
                if !mine(all, all.threads[to].program) {
                    return Err(NOT_ALLOWED);
                }
                all.signal_thread(to, signal);
            }
            0
        }

        /* ---------- about the system ---------- */
        160 => {
            for (i, word) in [&b"Linux"[..], b"buddy", b"6.1.0-buddy", b"Buddy OS", b"aarch64", b""].into_iter().enumerate() {
                let mut to = [0; 65];
                to[..word.len()].copy_from_slice(word);
                space.put(a[0].wrapping_add(i * 65), &to).ok_or(BAD_ADDRESS)?;
            }
            0
        }
        261 => {
            if a[3] != 0 {
                let most = match a[1] {
                    7 => HOLDS,
                    3 => 8 << 20,
                    _ => usize::MAX,
                };
                put(all, t, a[3], &[most, most])?;
            }
            0
        }
        // Lists of locks to free after a crash, which nobody shares here; names; the place on the processor; terminals;
        // links; and newer ways to look at files and programs, for which every program has another way.
        #[cfg(feature = "try")]
        9000.. => crate::trying::call(number, a[0]),
        71 | 285 | 99 | 167 | 293 | 29 | 78 | 291 | 95 | 434 | 435 | 436 => return Err(if number == 78 { WRONG } else { NOT_HERE }),
        _ => {
            if all.programs[p].asked_unknown(number) {
                say!("{} asks for {number}, which this kernel does not know", all.programs[p].name());
            }
            NOT_HERE
        }
    })
}

/// A new thread, or a new program that borrows this one's memory until it becomes another.
fn begin(all: &mut All, t: usize, f: &mut Frame, a: [usize; 6]) -> Result<isize, isize> {
    let flags = a[0];
    let (memory, thread, parent_waits) = (flags & 0x100 != 0, flags & 0x1_0000 != 0, flags & 0x4000 != 0);
    if !memory {
        return Err(NOT_HERE); // shortcut: no copies of a whole program, which PostgreSQL will need
    }
    let p = all.threads[t].program;
    // One that goes wrong leaves enough for the others.
    let id = all.programs[p].id;
    let children = all.programs.iter().filter(|x| x.life != Life::Free && x.parent == id).count();
    if thread && all.programs[p].threads >= THREADS / 2 || !thread && children >= PROGRAMS / 2 {
        return Err(AGAIN);
    }
    let to = if thread { p } else { all.new_program().ok_or(AGAIN)? };
    let new = all.new_thread(to).ok_or(AGAIN)?;
    let id = all.threads[new].id;
    if !thread {
        let space = all.programs[p].space;
        all.spaces[space].users += 1;
        let (parent, held, answers, family) = (all.programs[p].id, all.programs[p].held, all.programs[p].answers, all.programs[p].family);
        held.iter().flatten().for_each(|h| things::all().thing(h.thing).users += 1);
        let own = &mut all.programs[to];
        (own.life, own.id, own.parent, own.space, own.held, own.answers) = (Life::Alive, id, parent, space, held, answers);
        own.family = family;
        own.starter = if parent_waits { t + 1 } else { 0 };
        own.begin();
        own.set_name(b"(starting)");
    }
    let blocked = all.threads[t].blocked;
    let own = &mut all.threads[new];
    unsafe {
        keep_floats(&mut own.floats);
        asm!("mrs {}, tpidr_el0", out(reg) own.own);
    }
    own.blocked = blocked;
    own.frame = *f;
    own.frame.x[0] = 0;
    if a[1] != 0 {
        own.frame.sp = a[1];
    }
    if flags & 0x8_0000 != 0 {
        own.own = a[3];
    }
    if flags & 0x20_0000 != 0 {
        own.clear = a[4];
    }
    for (bit, at) in [(0x10_0000, a[2]), (0x100_0000, a[4])] {
        if flags & bit != 0 {
            let _ = all.space(t).put(at, &(id as u32).to_le_bytes());
        }
    }
    all.ready(new);
    if parent_waits && !thread {
        f.x[0] = id;
        all.wait(t, State::Child(to), 0);
        return Ok(TOLD);
    }
    Ok(id as isize)
}

/// The program becomes another one, with the same number and the things it was told to keep.
fn become_another(all: &mut All, t: usize, f: &mut Frame, a: [usize; 6]) -> Result<isize, isize> {
    let p = all.threads[t].program;
    if all.programs[p].threads != 1 {
        return Err(WRONG); // shortcut: only with one thread, as after every start of a program
    }
    let mut to = [0; 256];
    let path = path(all, t, a[0], &mut to)?;
    files::find(path).ok_or(NO_FILE)?;
    let words = WORDS.get();
    words.clear();
    for (list, arguments) in [(a[1], true), (a[2], false)] {
        for i in 0.. {
            let at = if list == 0 { 0 } else { get(all, t, list.wrapping_add(i * 8))? };
            if at == 0 {
                break;
            }
            let from = words.size;
            let n = text(all, t, at, words.bytes.get_mut(from..).ok_or(-7isize)?).map_err(|e| if e == -36 { -7 } else { e })?;
            words.added(n, arguments)?;
        }
    }
    let new = all.new_space().ok_or(NO_MEMORY)?;
    let (entry, sp) = load(&mut all.spaces[new], path, words).inspect_err(|_| all.drop_space(new))?;
    let old = core::mem::replace(&mut all.programs[p].space, new);
    all.see(new);
    all.drop_space(old);
    all.stands_alone(p);
    for i in 0..HOLDS {
        if let Some(h) = all.programs[p].held[i].filter(|h| h.leave) {
            all.programs[p].held[i] = None;
            things::all().close(h.thing);
        }
    }
    for answer in all.programs[p].answers.iter_mut().filter(|a| a[0] > 1) {
        *answer = [0; 4];
    }
    all.programs[p].set_name(path);
    all.programs[p].begin();
    let own = &mut all.threads[t];
    (own.other_stack, own.clear) = ((0, 0), 0);
    unsafe { asm!("msr tpidr_el0, xzr") };
    *f = Frame { x: [0; 31], sp, at: entry, state: crate::turns::first_state() };
    Ok(SET)
}
