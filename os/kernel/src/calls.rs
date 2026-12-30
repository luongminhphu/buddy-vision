//! What programs ask for, by Linux's numbers for 64 bit ARM.
use crate::memory::{AT_ONCE, Full, PAGE, Piece, READ, RUN, TOP, WRITE, up};
use crate::program::*;
use crate::things::{self, AT_END, DISK, FOLDER, Kind, LISTED, MAY_READ, MAY_WRITE};
use crate::turns::{All, Frame, PROGRAMS, THREADS, HOLDS, Held, Life, State, blockable, keep_floats};
use crate::{KOFF, cpu, date, disk, files, health, lent, random, say, since_start, sockets};
use core::arch::asm;

/// How much one call copies at most. Nobody else gets into the kernel meanwhile, and programs ask again for the rest.
const LONG: usize = 256 << 10;
/// The same for files on the card, where each page costs more.
const LONG_KEPT: usize = 128 << 10;
/// The call waits. It is made again once something changed that the thread wants.
const LATER: isize = -10_000;
/// How much of a folder one call lists at most: some hundred names.
const LISTING: usize = 8 << 10;
/// Rights that no new file gets.
const MASK: usize = 0o022;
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
pub fn later(all: &mut All, t: usize, wants: u128) -> isize {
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
pub fn over(all: &mut All, t: usize, ns: u64) -> bool {
    let own = &mut all.threads[t];
    if own.until == 0 {
        own.until = since_start().saturating_add(ns);
    }
    since_start() >= own.until
}

pub fn held(all: &mut All, t: usize, number: usize) -> Result<usize, isize> {
    all.program(t).held.get(number).copied().flatten().map(|h| h.thing).ok_or(BAD_NUMBER)
}

/// Gives a thing the lowest free number.
pub fn hold(all: &mut All, t: usize, thing: usize, leave: bool, least: usize) -> Result<isize, isize> {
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

/// Gives two things numbers, and tells them.
pub fn hold_both(all: &mut All, t: usize, things: [usize; 2], leave: bool, at: usize) -> Result<isize, isize> {
    let one = hold(all, t, things[0], leave, 0).inspect_err(|_| things::all().close(things[1]))?;
    let two = hold(all, t, things[1], leave, 0);
    let told = two.and_then(|two| put(all, t, at, &[one as usize | (two as usize) << 32]));
    if told.is_err() {
        // The program would never learn the numbers.
        for n in [Ok(one), two].into_iter().flatten() {
            let h = all.program(t).held[n as usize].take().unwrap();
            things::all().close(h.thing);
        }
    }
    told
}

pub fn put(all: &mut All, t: usize, at: usize, numbers: &[usize]) -> Result<isize, isize> {
    for (i, n) in numbers.iter().enumerate() {
        all.space(t).put(at.wrapping_add(i * 8), &n.to_le_bytes()).ok_or(BAD_ADDRESS)?;
    }
    Ok(0)
}

pub fn get(all: &mut All, t: usize, at: usize) -> Result<usize, isize> {
    let mut b = [0; 8];
    all.space(t).get(at, &mut b).ok_or(BAD_ADDRESS)?;
    Ok(usize::from_le_bytes(b))
}

pub fn get_half(all: &mut All, t: usize, at: usize) -> Result<u32, isize> {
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

/// A path as the files that come with the system are named: from the start, without "/" or "./" before it.
fn path<'a>(all: &mut All, t: usize, at: usize, to: &'a mut [u8; 256]) -> Result<&'a [u8], isize> {
    let n = text(all, t, at, to)?;
    Ok(short(&to[..n]))
}

fn short(mut path: &[u8]) -> &[u8] {
    while let Some(rest) = path.strip_prefix(b"/").or_else(|| path.strip_prefix(b"./")) {
        path = rest;
    }
    path
}

/// Whether the kernel writes this file itself, when somebody opens it.
fn is_made(path: &[u8]) -> bool {
    sockets::is_file(path) || health::is_file(path)
}

const HERE: i32 = -100; // the folder that a program is in, which is always the first

/// What a path of a program leads to.
enum Way<'a> {
    Shipped(&'static [u8]),
    /// On the memory card: the folder, the name in it, and what is there now. Without a name it is a folder itself.
    Kept(u32, &'a [u8], Option<u32>),
}

/// Follows a path, from a folder that the program holds or from the first one. What comes with the system hides what the
/// card has by the same name.
fn way<'a>(all: &mut All, t: usize, from: usize, at: usize, to: &'a mut [u8; 256]) -> Result<Way<'a>, isize> {
    let n = text(all, t, at, to)?;
    let path = &to[..n];
    if path.is_empty() {
        return Err(NO_FILE);
    }
    let mut here = store::ROOT;
    if path[0] != b'/' && from as i32 != HERE {
        let Kind::Kept { file, how, .. } = things::all().thing(held(all, t, from)?).kind else { return Err(NO_FOLDER) };
        if how & FOLDER == 0 {
            return Err(NO_FOLDER);
        }
        here = file;
    } else if let Some(data) = files::find(short(path)) {
        return Ok(Way::Shipped(data));
    }
    let store = disk::get().ok_or(NO_FILE)?.store();
    let mut names = path.split(|b| *b == b'/').filter(|n| !n.is_empty() && *n != b".").peekable();
    while let Some(name) = names.next() {
        let folder = store.node(here).map_err(|_| NO_FILE)?;
        if !folder.is_folder() {
            return Err(NO_FOLDER);
        }
        let there = if name == b".." { Some(folder.parent).filter(|p| *p != store::NONE) } else { store.find(here, name) };
        if names.peek().is_none() && name != b".." {
            return Ok(Way::Kept(here, name, there));
        }
        here = there.ok_or(NO_FILE)?;
    }
    Ok(Way::Kept(here, b"", Some(here)))
}

/// The file at a path on the card.
fn kept(all: &mut All, t: usize, from: usize, at: usize) -> Result<u32, isize> {
    match way(all, t, from, at, &mut [0; 256])? {
        Way::Kept(_, _, file) => file.ok_or(NO_FILE),
        Way::Shipped(_) => Err(READ_ONLY),
    }
}

/// The card's answer. When it has none yet, the call waits.
fn card<T>(all: &mut All, t: usize, answer: Result<T, isize>) -> Result<T, isize> {
    answer.map_err(|e| if e == AGAIN { later(all, t, DISK) } else { e })
}

fn the_disk() -> Result<&'static mut disk::Disk, isize> {
    disk::get().ok_or(READ_ONLY)
}

fn read_kept(all: &mut All, t: usize, file: u32, from: u64, at: usize, size: usize) -> Result<usize, isize> {
    let space = all.space(t);
    let answer = the_disk()?.read(file, from, size.min(LONG_KEPT), |done, bytes, n| {
        let at = at.checked_add(done)?;
        match bytes {
            Some(bytes) => space.put(at, bytes),
            None => space.put(at, &[0; PAGE][..n]),
        }
    });
    card(all, t, answer)
}

fn write_kept(all: &mut All, t: usize, file: u32, to: u64, at: usize, size: usize) -> Result<usize, isize> {
    let space = all.space(t);
    let answer = the_disk()?.write(file, to, size.min(LONG_KEPT), |done, bytes| space.get(at.checked_add(done)?, bytes));
    card(all, t, answer)
}

/// Reads or writes a file of the card where the program is in it, and goes on from there.
fn kept_here(all: &mut All, t: usize, thing: usize, write: bool, at: usize, size: usize) -> Result<usize, isize> {
    let Kind::Kept { file, at: from, how } = things::all().thing(thing).kind else { return Err(BAD_NUMBER) };
    if how & if write { MAY_WRITE } else { MAY_READ } == 0 {
        return Err(if how & FOLDER != 0 { IS_FOLDER } else { BAD_NUMBER });
    }
    let from = if write && how & AT_END != 0 { the_disk()?.store().node(file).map_or(0, |n| n.size) } else { from };
    let n = if write { write_kept(all, t, file, from, at, size)? } else { read_kept(all, t, file, from, at, size)? };
    if let Kind::Kept { at, .. } = &mut things::all().thing(thing).kind {
        *at = from + n as u64;
    }
    Ok(n)
}

/// Reads or writes a file of the card, all that a program asked for, a part in each visit. At a place, or where it is.
#[allow(clippy::too_many_arguments)]
fn all_kept(all: &mut All, t: usize, f: &mut Frame, thing: usize, write: bool, at: usize, size: usize, place: Option<usize>) -> Result<isize, isize> {
    let done = all.threads[t].done;
    let (at, rest) = (at.wrapping_add(done), size - done.min(size));
    let n = match place.map(|p| p.checked_add(done).filter(|p| *p <= isize::MAX as usize)) {
        Some(place) => part_at(all, t, thing, write, place.ok_or(WRONG)?, at, rest),
        None => kept_here(all, t, thing, write, at, rest),
    };
    match n {
        Ok(n) if n > 0 && done + n < size => Ok(go_on(all, t, f, done + n)),
        Ok(n) => Ok((done + n) as isize),
        Err(LATER) => Err(LATER),
        Err(_) if done > 0 => Ok(done as isize),
        Err(e) => Err(e),
    }
}

/// Lists what is in a folder of the card, as much as there is room for.
fn list(all: &mut All, t: usize, thing: usize, at: usize, size: usize) -> Result<isize, isize> {
    let Kind::Kept { file: folder, at: from, how } = things::all().thing(thing).kind else { return Err(NO_FOLDER) };
    if how & FOLDER == 0 {
        return Err(NO_FOLDER);
    }
    let (space, store) = (all.space(t), the_disk()?.store());
    let (mut from, mut done) = (from, 0);
    loop {
        let (file, name, next) = match from {
            0 => (folder, &b"."[..], 1),
            1 => (store.node(folder).map_err(|_| NO_FILE)?.parent.min(folder), &b".."[..], 2),
            _ => {
                let after = from.checked_sub(LISTED).map(|f| f as u32);
                let Some(file) = store.list(folder, after) else { break };
                (file, store.node(file).map_err(|_| NO_FILE)?.name(), LISTED + file as u64)
            }
        };
        let long = (19 + name.len() + 1).next_multiple_of(8);
        if done + long > size.min(LISTING) {
            if done == 0 {
                return Err(WRONG);
            }
            break;
        }
        let mut entry = [0; 20 + store::NAME + 8];
        entry[..8].copy_from_slice(&(file as u64 + 1).to_le_bytes());
        entry[8..16].copy_from_slice(&next.to_le_bytes());
        entry[16..18].copy_from_slice(&(long as u16).to_le_bytes());
        entry[18] = if store.node(file).is_ok_and(|n| n.is_folder()) { 4 } else { 8 };
        entry[19..19 + name.len()].copy_from_slice(name);
        space.put(at.checked_add(done).ok_or(BAD_ADDRESS)?, &entry[..long]).ok_or(BAD_ADDRESS)?;
        (from, done) = (next, done + long);
    }
    if let Kind::Kept { at, .. } = &mut things::all().thing(thing).kind {
        *at = from;
    }
    Ok(done as isize)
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
    if let Kind::Kept { .. } = things::all().thing(thing).kind {
        return kept_here(all, t, thing, false, at, size).map(|n| n as isize);
    }
    each_page(all, t, thing, at, size.min(LONG), WRITE, |page| things::all().read(thing, page))
}

/// Writes what there is room for now.
fn write(all: &mut All, t: usize, number: usize, at: usize, size: usize) -> Result<isize, isize> {
    let thing = held(all, t, number)?;
    if let Kind::Kept { .. } = things::all().thing(thing).kind {
        return kept_here(all, t, thing, true, at, size).map(|n| n as isize);
    }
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

/// Reads or writes a file at a place, wherever the program is in it.
fn part_at(all: &mut All, t: usize, thing: usize, write: bool, place: usize, at: usize, size: usize) -> Result<usize, isize> {
    match things::all().thing(thing).kind {
        Kind::Kept { file, how, .. } if how & if write { MAY_WRITE } else { MAY_READ } != 0 => {
            if write { write_kept(all, t, file, place as u64, at, size) } else { read_kept(all, t, file, place as u64, at, size) }
        }
        Kind::Kept { how, .. } => Err(if how & FOLDER != 0 { IS_FOLDER } else { BAD_NUMBER }),
        _ => Err(-29),
    }
}

/// What Linux tells about a file: only its kind, rights and size are real.
fn about(all: &mut All, t: usize, at: usize, kind: Kind) -> Result<isize, isize> {
    if let Kind::Kept { file, .. } = kind {
        let n = *the_disk()?.store().node(file).map_err(|_| NO_FILE)?;
        let mut about = [0; 16];
        let (s, ns) = ((n.time / 1_000_000_000) as usize, (n.time % 1_000_000_000) as usize);
        (about[0], about[1], about[2], about[6], about[7], about[8]) = (1, file as usize + 1, (n.is_named() as usize) << 32 | n.mode as usize, n.size as usize, PAGE, n.size.div_ceil(512) as usize);
        (about[9], about[10], about[11], about[12], about[13], about[14]) = (s, ns, s, ns, s, ns); // shortcut: one time for all three
        return put(all, t, at, &about);
    }
    let (mode, size) = match kind {
        Kind::File { data, .. } => (0o100555, data.len()),
        Kind::Made { size, .. } => (0o100444, size),
        Kind::Socket(_) => (0o140777, 0),
        Kind::FromPipe(_) | Kind::ToPipe(_) => (0o010600, 0),
        _ => (0o020666, 0),
    };
    let mut about = [0; 16];
    (about[2], about[6], about[7]) = (1 << 32 | mode, size, PAGE);
    if let Kind::Made { .. } = kind {
        about[11] = crate::cable::net().changed as usize; // whoever reads it again only when it is newer finds out
    }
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
    things::all().asks(p, all.programs[p].id);
    let full = |_: Full| NO_MEMORY;
    // A piece of memory that a program names: whole pages of its own.
    let range = |at: usize, size: usize| match at.checked_add(size).filter(|end| at % PAGE == 0 && size > 0 && *end <= TOP) {
        Some(end) => Ok(at..up(end)),
        None => Err(WRONG),
    };
    Ok(match number {
        /* ---------- things held by number ---------- */
        56 => {
            let (mut to, flags) = ([0; 256], a[2]);
            let name = path(all, t, a[1], &mut to)?;
            let kind = if name == b"dev/null" {
                Kind::Nothing
            } else if let Some(part) = lent::part(name) {
                if lent::is_starting() {
                    return Ok(later(all, t, things::SLOT));
                }
                lent::open(part)?
            } else if is_made(name) {
                if flags & 3 != 0 {
                    return Err(READ_ONLY);
                }
                let thing = things::all().made(true, |to| {
                    if health::is_file(name) {
                        return health::write_file(name, to, all);
                    }
                    sockets::write_file(name, to);
                    Ok(())
                })?;
                return hold(all, t, thing, flags & 0x8_0000 != 0, 0);
            } else {
                match way(all, t, a[0], a[1], &mut to)? {
                    Way::Shipped(data) if flags & 3 == 0 => Kind::File { data, at: 0 },
                    Way::Shipped(_) => return Err(READ_ONLY),
                    Way::Kept(folder, name, there) => {
                        let (makes, disk) = (flags & 0x40 != 0, the_disk()?);
                        let file = match there {
                            Some(_) if makes && flags & 0x80 != 0 => return Err(-17),
                            Some(file) => file,
                            None if makes => {
                                let made = disk.create(folder, name, store::FILE | (a[3] & 0o777 & !MASK) as u16);
                                card(all, t, made)?
                            }
                            None => return Err(NO_FILE),
                        };
                        let is_folder = disk.store().node(file).is_ok_and(|n| n.is_folder());
                        if is_folder && (flags & 3 != 0 || makes) {
                            return Err(IS_FOLDER);
                        }
                        if !is_folder && flags & 0x4000 != 0 {
                            return Err(NO_FOLDER);
                        }
                        if flags & 0x200 != 0 && flags & 3 != 0 {
                            let cut = disk.resize(file, 0);
                            card(all, t, cut)?;
                        }
                        let how = match flags & 3 {
                            _ if is_folder => FOLDER,
                            0 => MAY_READ,
                            1 => MAY_WRITE,
                            _ => MAY_READ | MAY_WRITE,
                        };
                        disk.store().hold(file);
                        Kind::Kept { file, at: 0, how: how | if flags & 0x400 != 0 { AT_END } else { 0 } }
                    }
                }
            };
            let thing = things::all().new(kind, flags & 0x800 == 0).inspect_err(|_| {
                match kind {
                    Kind::Kept { file, .. } => disk::get().unwrap().let_go(file),
                    Kind::Lent(part) => lent::close(part),
                    _ => {}
                }
            })?;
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
                        Kind::File { .. } | Kind::Made { .. } | Kind::FromPipe(_) => 0,
                        Kind::ToPipe(_) => 1,
                        Kind::Kept { how, .. } if how & MAY_WRITE == 0 => 0,
                        Kind::Kept { how, .. } => (how & MAY_READ == 0) as isize | if how & MAY_READ != 0 { 2 } else { 0 } | if how & AT_END != 0 { 0x400 } else { 0 },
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
            hold_both(all, t, ends, a[1] & 0x8_0000 != 0, a[0])?
        }
        62 => {
            let thing = held(all, t, a[0])?;
            let go = |at: usize, end: usize| [0, at, end].get(a[2]).and_then(|from| from.checked_add_signed(a[1] as isize)).filter(|to| *to <= isize::MAX as usize).ok_or(WRONG);
            match &mut things::all().thing(thing).kind {
                Kind::File { data, at } => {
                    *at = go(*at, data.len())?;
                    *at as isize
                }
                Kind::Made { size, at, .. } => {
                    *at = go(*at, *size)?;
                    *at as isize
                }
                Kind::Kept { file, at, .. } => {
                    let size = the_disk()?.store().node(*file).map_or(0, |n| n.size);
                    *at = go(*at as usize, size as usize)? as u64;
                    *at as isize
                }
                _ => return Err(-29),
            }
        }
        63 => {
            let thing = held(all, t, a[0])?;
            match things::all().thing(thing).kind {
                Kind::Kept { .. } => all_kept(all, t, f, thing, false, a[1], a[2], None)?,
                Kind::Socket(_) => sockets::plain(all, t, a[0], false, a[1], a[2], false)?,
                _ => read(all, t, a[0], a[1], a[2])?,
            }
        }
        64 | 68 => {
            let thing = held(all, t, a[0])?;
            match things::all().thing(thing).kind {
                Kind::Kept { .. } => all_kept(all, t, f, thing, true, a[1], a[2], (number == 68).then_some(a[3]))?,
                Kind::Lent(part) => {
                    let mut b = [0; 2];
                    space.get(a[1], b.get_mut(..a[2]).ok_or(WRONG)?).ok_or(BAD_ADDRESS)?;
                    lent::write(part, if number == 68 { a[3] } else { 0 }, &b[..a[2]])? as isize
                }
                _ if number == 68 => return Err(-29),
                Kind::Socket(_) => sockets::plain(all, t, a[0], true, a[1], a[2], false)?,
                _ => write_all(all, t, a[0], a[1], a[2])?,
            }
        }
        // shortcut: 66 may write less than was asked where Linux would wait; programs ask again for the rest
        65 | 66 | 69 | 70 => {
            let thing = held(all, t, a[0])?;
            if let (Kind::Socket(_), 65 | 66) = (things::all().thing(thing).kind, number) {
                return sockets::plain(all, t, a[0], number == 66, a[1], a[2], true);
            }
            let mut sum = 0;
            for i in 0..a[2].min(1024) {
                let part = a[1].wrapping_add(i * 16);
                let done = get(all, t, part).and_then(|at| Ok((at, get(all, t, part.wrapping_add(8))?)));
                let done = done.and_then(|(at, size)| match size {
                    0 => Ok((0, 0)),
                    _ => {
                        let n = match number {
                            65 => read(all, t, a[0], at, size)?,
                            66 => write(all, t, a[0], at, size)?,
                            _ => {
                                let place = a[3].checked_add(sum as usize).filter(|p| *p <= isize::MAX as usize).ok_or(WRONG)?;
                                part_at(all, t, thing, number == 70, place, at, size)? as isize
                            }
                        };
                        Ok((n, size))
                    }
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
            let data = match things::all().thing(thing).kind {
                Kind::File { data, .. } => data,
                Kind::Kept { .. } => return all_kept(all, t, f, thing, false, a[1], a[2], Some(a[3])),
                Kind::Lent(part) => {
                    let mut b = [0; 256];
                    let n = lent::read(part, a[3], &mut b[..a[2].min(256)])?;
                    space.put(a[1], &b[..n]).ok_or(BAD_ADDRESS)?;
                    return Ok(n as isize);
                }
                _ => return Err(-29),
            };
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
            if is_made(path) {
                return about(all, t, a[2], Kind::Made { page: 0, size: 0, at: 0 });
            }
            let kind = match way(all, t, a[0], a[1], &mut to)? {
                Way::Shipped(data) => Kind::File { data, at: 0 },
                Way::Kept(_, _, file) => Kind::Kept { file: file.ok_or(NO_FILE)?, at: 0, how: 0 },
            };
            about(all, t, a[2], kind)?
        }
        48 | 439 => {
            if is_made(path(all, t, a[1], &mut [0; 256])?) {
                return Ok(0);
            }
            match way(all, t, a[0], a[1], &mut [0; 256])? {
                Way::Kept(_, _, None) => return Err(NO_FILE),
                Way::Shipped(_) if a[2] & 2 != 0 => return Err(READ_ONLY),
                _ => 0,
            }
        }

        /* ---------- files on the memory card ---------- */
        34 => match way(all, t, a[0], a[1], &mut [0; 256])? {
            Way::Kept(_, _, Some(_)) | Way::Shipped(_) => return Err(-17),
            Way::Kept(folder, name, None) => {
                let made = the_disk()?.create(folder, name, store::FOLDER | (a[2] & 0o777 & !MASK) as u16);
                card(all, t, made)?;
                0
            }
        },
        35 => {
            let (file, disk) = (kept(all, t, a[0], a[1])?, the_disk()?);
            match (disk.store().node(file).is_ok_and(|n| n.is_folder()), a[2] & 0x200 != 0) {
                (true, false) => return Err(IS_FOLDER),
                (false, true) => return Err(NO_FOLDER),
                _ => {}
            }
            let gone = disk.remove(file);
            card(all, t, gone)?;
            0
        }
        38 | 276 => {
            let file = kept(all, t, a[0], a[1])?;
            let mut to = [0; 256];
            let Way::Kept(folder, name, there) = way(all, t, a[2], a[3], &mut to)? else { return Err(READ_ONLY) };
            if number == 276 && a[4] & !1 != 0 {
                return Err(WRONG);
            }
            if number == 276 && a[4] & 1 != 0 && there.is_some() {
                return Err(-17);
            }
            let renamed = the_disk()?.rename(file, folder, name);
            card(all, t, renamed)?;
            0
        }
        45 | 46 => {
            let file = if number == 45 {
                kept(all, t, HERE as usize, a[0])?
            } else {
                match things::all().thing(held(all, t, a[0])?).kind {
                    Kind::Kept { file, how, .. } if how & MAY_WRITE != 0 => file,
                    _ => return Err(WRONG),
                }
            };
            if a[1] > isize::MAX as usize {
                return Err(WRONG);
            }
            let cut = the_disk()?.resize(file, a[1] as u64);
            if !card(all, t, cut)? {
                return Ok(go_on(all, t, f, 1)); // a large cut, in parts
            }
            0
        }
        52 | 53 => {
            let (file, mode) = if number == 53 {
                (kept(all, t, a[0], a[1])?, a[2])
            } else {
                match things::all().thing(held(all, t, a[0])?).kind {
                    Kind::Kept { file, .. } => (file, a[1]),
                    _ => return Err(READ_ONLY),
                }
            };
            let set = the_disk()?.set_mode(file, (mode & 0o7777) as u16);
            card(all, t, set)?;
            0
        }
        // Whose file it is: there is one user. shortcut: 88, the time of a file, is not taken over from a program
        54 | 88 if a[1] != 0 => {
            kept(all, t, a[0], a[1])?;
            0
        }
        55 | 88 => {
            held(all, t, a[0])?;
            0
        }
        61 => {
            let thing = held(all, t, a[0])?;
            list(all, t, thing, a[1], a[2])?
        }
        43 | 44 => {
            if number == 43 {
                way(all, t, HERE as usize, a[0], &mut [0; 256])?;
            } else {
                held(all, t, a[0])?;
            }
            let (free, whole) = the_disk()?.room();
            let files = the_disk()?.store().files();
            put(all, t, a[1], &[0x4275_6464, PAGE, whole as usize, free as usize, free as usize, files as usize, files as usize, 0, store::NAME, PAGE, 0, 0, 0, 0, 0])?
        }
        81..=83 => {
            let what = if number == 81 {
                None
            } else {
                match things::all().thing(held(all, t, a[0])?).kind {
                    Kind::Kept { file, how, .. } => Some((how & FOLDER == 0).then_some(file)),
                    Kind::File { .. } => return Ok(0),
                    _ => return Err(WRONG),
                }
            };
            let Some(disk) = disk::get() else { return Ok(0) };
            // What it waits for is noted; when a signal comes in between, it asks again for another.
            if all.threads[t].done == 0 {
                let until = if let Some(file) = what { disk.keep(file) } else { disk.keep_all() };
                all.threads[t].done = card(all, t, until)? as usize;
            }
            let until = all.threads[t].done as u64;
            if until != 0 && !(if what.is_some() { disk.is_over(until)? } else { disk.all_kept(until)? }) {
                return Err(later(all, t, DISK));
            }
            0
        }
        29 => {
            let thing = held(all, t, a[0])?;
            match (things::all().thing(thing).kind, a[1]) {
                (Kind::Socket(i), 0x541b) => {
                    space.put(a[2], &(sockets::unread(i) as u32).to_le_bytes()).ok_or(BAD_ADDRESS)?;
                    0
                }
                (_, 0x5421) => {
                    things::all().thing(thing).patient = get_half(all, t, a[2])? == 0;
                    0
                }
                (Kind::Lent(part), what) => {
                    let done = all.threads[t].done;
                    match lent::ask(part, space, what, a[2], done, |n| held(all, t, n))? {
                        Some(done) => return Ok(go_on(all, t, f, done)),
                        None => 0,
                    }
                }
                _ => return Err(NOT_HERE), // a terminal: there is none
            }
        }
        166 => MASK as isize, // shortcut: nobody can change it
        17 => {
            space.put(a[0], b"/\0").ok_or(BAD_ADDRESS)?;
            2
        }
        19 => {
            if a[1] & !0x8_0800 != 0 {
                return Err(WRONG);
            }
            let thing = things::all().new(Kind::Count(a[0] as u64), a[1] & 0x800 == 0)?;
            hold(all, t, thing, a[1] & 0x8_0000 != 0, 0)?
        }

        /* ---------- waiting for several things ---------- */
        20 => {
            if a[0] & !0x8_0000 != 0 {
                return Err(WRONG);
            }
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
                let mut one = [0; 16];
                one[..4].copy_from_slice(&what.to_le_bytes());
                one[8..].copy_from_slice(&word.to_le_bytes());
                space.put(a[1].checked_add(i * 16)?, &one)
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
            // 64 at a time: one look at the program's memory to read them and one to answer, not two for each.
            let (count, mut b) = (a[1].min(HOLDS), [0u8; 64 * 8]);
            for first in (0..count).step_by(64) {
                let (at, b) = (a[0].wrapping_add(first * 8), &mut b[..(count - first).min(64) * 8]);
                space.get(at, b).ok_or(BAD_ADDRESS)?;
                for one in b.chunks_exact_mut(8) {
                    let asked = u64::from_le_bytes((&*one).try_into().unwrap());
                    let number = asked as i32;
                    let now = match held(all, t, number as usize) {
                        _ if number < 0 => 0,
                        Ok(thing) => {
                            wants |= things::all().waits_for(thing);
                            things::all().ready(thing) & (asked >> 32 & 0xffff | 0x18) as u32
                        }
                        Err(_) => 0x20,
                    };
                    one[6..].copy_from_slice(&(now as u16).to_le_bytes());
                    n += (now != 0) as isize;
                }
                space.put(at, b).ok_or(BAD_ADDRESS)?;
            }
            match ns {
                None if n == 0 => return Err(later(all, t, wants)),
                Some(ns) if n == 0 && ns > 0 && !over(all, t, ns) => return Err(later(all, t, wants)),
                _ => n,
            }
        }

        /* ---------- connections ---------- */
        198..=212 | 242 | 243 | 269 => sockets::ask(all, t, number, a)?,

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
                    match things::all().thing(thing).kind {
                        Kind::File { data, .. } => Some(data),
                        Kind::Lent(part) if flags & 0x11 == 1 => return lent::show(part, space, size, may, a[5]),
                        _ => return Err(-19),
                    }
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
            if space.is_lent(part.clone()) {
                return Err(-13); // what it may do with a card's pages stays as it is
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
        71 | 285 | 99 | 167 | 293 | 78 | 291 | 95 | 434 | 435 | 436 => return Err(if number == 78 { WRONG } else { NOT_HERE }),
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
        for i in 0..HOLDS {
            let h = all.programs[p].held[i];
            h.iter().for_each(|h| things::all().thing(h.thing).users += 1);
            all.programs[to].held[i] = h;
        }
        let (parent, answers, family) = (all.programs[p].id, all.programs[p].answers, all.programs[p].family);
        let own = &mut all.programs[to];
        (own.life, own.id, own.parent, own.space, own.answers) = (Life::Alive, id, parent, space, answers);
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
