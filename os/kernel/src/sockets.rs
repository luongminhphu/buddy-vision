//! What programs do with connections, in Linux's words. Those with other machines go through the network library (../net).
//! Two programs in this machine, or one with itself, are joined by two pipes, with nothing in between.
//!
//! Each socket has the number of its place in the library, also when it does not use the network: so a port is taken by
//! one of them only, and is found the same way.
//! shortcut: IPv4 only; and between programs of this machine no datagrams, and no sockets with a name in a folder, which
//! PostgreSQL will want
use crate::calls::{get, get_half, held, hold, later, over};
use crate::memory::{PAGE, READ, Space, WRITE};
use crate::program::*;
use crate::things::{self, ENDED, IN, Kind, NONE, OTHER_ENDED, OUT, Words};
use crate::turns::All;
use crate::{cable, memory, since_start};
use core::fmt::Write;
use net::{Address, Ipv4Address, NOWHERE};

const NOT_SOCKET: isize = -88;
const NO_SUCH_OPTION: isize = -92;
const NO_SUCH_WAY: isize = -93;
const NO_SUCH_SORT: isize = -94;
const NO_SUCH_FAMILY: isize = -97;
const IS_CONNECTED: isize = -106;
const ON_ITS_WAY: isize = -115;
const STILL_ON_ITS_WAY: isize = -114;

const FAMILY: u16 = 2;
const PEEK: usize = 2;
const WHOLE_SIZE: usize = 0x20;
const DO_NOT_WAIT: usize = 0x40;
const NO_SIGNAL: usize = 0x4000;

const HOME: Ipv4Address = Ipv4Address::new(127, 0, 0, 1);

#[derive(Clone, Copy, PartialEq)]
enum Sort {
    Net,
    /// Joined by two pipes: one to read from and one to write to, or NONE once that way is shut.
    Pair([usize; 2]),
    /// Asks what cards and addresses there are, and which question is open.
    Cards(Option<(u16, u32, bool)>),
}

#[derive(Clone, Copy)]
struct Own {
    thing: usize,
    sort: Sort,
    datagrams: bool,
    family: u16,
    names: (Address, Address), // of a Pair
    /// Those of this machine that wait at the door: the first, the last, and how many; and the next after this one.
    first: usize,
    last: usize,
    waiting: usize,
    next: usize,
    patience: [u64; 2], // to read and to write, in ns; 0 is for ever
    hard: bool,         // breaks off when it is closed
    begun: bool,        // to connect, and nobody has asked yet how that went
    alive: (bool, u64, u64), // whether to ask the other now and then, after so many seconds, so many times
}

const NEW: Own = Own { thing: NONE, sort: Sort::Net, datagrams: false, family: FAMILY, names: ((NOWHERE, 0), (NOWHERE, 0)), first: NONE, last: NONE, waiting: 0, next: NONE, patience: [0; 2], hard: false, begun: false, alive: (false, 7200, 9) };

static OWN: Cell<&mut [Own]> = Cell::new(&mut []);

fn own(i: usize) -> &'static mut Own {
    &mut OWN.get()[i]
}

pub fn start() {
    *OWN.get() = memory::list(net::SOCKETS, |_| NEW);
}

/// The network has something new for it.
pub fn news(i: usize) {
    things::all().touch(own(i).thing);
}

pub fn ready(i: usize, all: &things::All) -> u32 {
    let o = own(i);
    match o.sort {
        Sort::Net => cable::net().ready(i) | if o.waiting > 0 { IN } else { 0 },
        Sort::Cards(question) => OUT | if question.is_some() { IN } else { 0 },
        Sort::Pair([from, to]) => {
            let (there, more) = if from == NONE { (0, false) } else { all.in_pipe(from) };
            let (room, reader) = if to == NONE { (true, false) } else { all.room_in_pipe(to) };
            (if there > 0 || !more { IN } else { 0 })
                | if more { 0 } else { OTHER_ENDED }
                | if room || !reader { OUT } else { 0 }
                | if !more && !reader { ENDED } else { 0 }
        }
    }
}

/// The last program lets go of it.
pub fn close(i: usize, all: &mut things::All) {
    let o = core::mem::replace(own(i), NEW);
    if let Sort::Pair(pipes) = o.sort {
        (0..2).filter(|end| pipes[*end] != NONE).for_each(|end| all.close_end(pipes[end], end));
    }
    let mut next = o.first;
    while next != NONE {
        let this = next;
        next = own(this).next;
        close(this, all);
    }
    if o.hard { cable::net().abort(i) } else { cable::net().close(i) }
}

/// Makes a socket something that a program holds.
fn show(i: usize, patient: bool) -> Result<usize, isize> {
    let thing = things::all().new(Kind::Socket(i), patient).inspect_err(|_| close(i, things::all()))?;
    belongs(i, thing);
    Ok(thing)
}

fn belongs(i: usize, thing: usize) {
    own(i).thing = thing;
    if let Sort::Pair(pipes) = own(i).sort {
        (0..2).filter(|end| pipes[*end] != NONE).for_each(|end| things::all().is_end(pipes[end], end, thing));
    }
}

fn socket(all: &mut All, t: usize, number: usize) -> Result<(usize, bool), isize> {
    let thing = things::all().thing(held(all, t, number)?);
    match thing.kind {
        Kind::Socket(i) => Ok((i, thing.patient)),
        _ => Err(NOT_SOCKET),
    }
}

/* ---------- the memory of a program, in parts ---------- */

/// What a program names to be read or written: one piece of its memory or several, taken as one.
struct Parts {
    list: [core::mem::MaybeUninit<(usize, usize)>; 64], // the first `count` are written; the rest is never looked at
    count: usize,
    size: usize,
    at: usize, // in the whole
    part: usize,
    within: usize,
}

impl Parts {
    fn one(at: usize, size: usize) -> Parts {
        let mut p = Parts { list: [core::mem::MaybeUninit::uninit(); 64], count: 1, size, at: 0, part: 0, within: 0 };
        p.list[0].write((at, size));
        p
    }

    /// As many as there is room for: to say that less was done is always allowed, except for a datagram.
    fn several(all: &mut All, t: usize, at: usize, count: usize) -> Result<Parts, isize> {
        if count > 1024 {
            return Err(WRONG);
        }
        let mut p = Parts::one(0, 0);
        p.count = count.min(p.list.len());
        // All of them at once: one look at the program's memory for each page that they lie on, not two for each.
        let mut raw = [0u8; 64 * 16];
        all.space(t).get(at, &mut raw[..p.count * 16]).ok_or(BAD_ADDRESS)?;
        for i in 0..p.count {
            let word = |k: usize| usize::from_le_bytes(raw[i * 16 + k..i * 16 + k + 8].try_into().unwrap());
            p.list[i].write((word(0), word(8)));
            p.size = p.size.checked_add(word(8)).filter(|s| *s <= isize::MAX as usize).ok_or(WRONG)?;
        }
        Ok(p)
    }

    /// The next bytes from a place on, as they lie on one page.
    fn piece(&mut self, space: &mut Space, at: usize, most: usize, may: u32) -> Option<&'static mut [u8]> {
        if at < self.at {
            (self.at, self.part, self.within) = (0, 0, 0);
        }
        loop {
            let (start, size) = unsafe { self.list[..self.count].get(self.part)?.assume_init() };
            let left = size - self.within;
            if at - self.at >= left {
                (self.at, self.part, self.within) = (self.at + left, self.part + 1, 0);
                continue;
            }
            self.within += at - self.at;
            self.at = at;
            let page = space.page(start.checked_add(self.within)?, may)?;
            let n = page.len().min(size - self.within).min(most);
            return Some(&mut page[..n]);
        }
    }

    fn put(&mut self, space: &mut Space, at: usize, from: &[u8]) -> bool {
        let mut done = 0;
        while done < from.len() {
            let Some(to) = self.piece(space, at + done, from.len() - done, WRITE) else { return false };
            to.copy_from_slice(&from[done..done + to.len()]);
            done += to.len();
        }
        true
    }

    fn get(&mut self, space: &mut Space, at: usize, to: &mut [u8]) -> bool {
        let mut done = 0;
        while done < to.len() {
            let Some(from) = self.piece(space, at + done, to.len() - done, READ) else { return false };
            to[done..done + from.len()].copy_from_slice(from);
            done += from.len();
        }
        true
    }
}

/* ---------- names ---------- */

fn address(all: &mut All, t: usize, at: usize, size: usize) -> Result<Address, isize> {
    if size < 8 {
        return Err(WRONG);
    }
    let mut b = [0; 8];
    all.space(t).get(at, &mut b).ok_or(BAD_ADDRESS)?;
    if u16::from_le_bytes([b[0], b[1]]) != FAMILY {
        return Err(NO_SUCH_FAMILY);
    }
    Ok((Ipv4Address::new(b[4], b[5], b[6], b[7]), u16::from_be_bytes([b[2], b[3]])))
}

/// Tells a program a name: as much as it has room for, and how long it is.
fn tell_name(all: &mut All, t: usize, i: usize, name: Address, at: usize, size: usize) -> Result<(), isize> {
    if at == 0 {
        return Ok(());
    }
    let (o, mut b) = (own(i), [0; 16]);
    b[..2].copy_from_slice(&o.family.to_le_bytes());
    let long = match (o.sort, o.family) {
        (Sort::Cards(_), _) => {
            b[4..8].copy_from_slice(&(name.1 as u32).to_le_bytes());
            12
        }
        (_, FAMILY) => {
            b[2..4].copy_from_slice(&name.1.to_be_bytes());
            b[4..8].copy_from_slice(&name.0.octets());
            16
        }
        _ => 2,
    };
    let room = get_half(all, t, size)? as usize;
    if room > i32::MAX as usize {
        return Err(WRONG);
    }
    all.space(t).put(at, &b[..long.min(room)]).ok_or(BAD_ADDRESS)?;
    all.space(t).put(size, &(long as u32).to_le_bytes()).ok_or(BAD_ADDRESS)
}

fn names(i: usize) -> (Address, Address) {
    match own(i).sort {
        Sort::Net => cable::net().names(i),
        Sort::Pair(_) => own(i).names,
        Sort::Cards(_) => ((NOWHERE, i as u16 + 1), (NOWHERE, 0)),
    }
}

/// Whether an address leads back to this machine.
fn is_here(a: Ipv4Address) -> bool {
    a.is_loopback() || a == NOWHERE || a == cable::net().place().0.address
}

/* ---------- to come together ---------- */

/// Joins two sockets by two pipes.
fn join(i: usize, j: usize, names: (Address, Address), family: u16) -> Result<(), isize> {
    let there = things::all().new_pipe()?;
    let back = things::all().new_pipe().inspect_err(|_| (0..2).for_each(|end| things::all().close_end(there, end)))?;
    (own(i).sort, own(i).names, own(i).family) = (Sort::Pair([back, there]), names, family);
    (own(j).sort, own(j).names, own(j).family) = (Sort::Pair([there, back]), (names.1, names.0), family);
    Ok(())
}

/// To a door in this machine: that is done at once, or not at all.
fn connect_here(i: usize, mut to: Address) -> Result<(), isize> {
    if to.0 == NOWHERE {
        to.0 = HOME;
    }
    let net = cable::net();
    let door = net.door(to).ok_or(net::REFUSED)?;
    if net.names(i).0.1 == 0 {
        net.bind(i, (NOWHERE, 0))?;
    }
    let from = (to.0, net.names(i).0.1);
    // Nobody holds the other end until it is taken in: the last quarter is not for those. That is also
    // all that keeps many from waiting at one door.
    if net.in_use().0 >= net::SOCKETS / 4 * 3 {
        return Err(net::NO_ROOM);
    }
    let j = net.open(false)?;
    join(i, j, (from, to), FAMILY).inspect_err(|_| close(j, things::all()))?;
    belongs(i, own(i).thing);
    let d = own(door);
    match d.last {
        NONE => d.first = j,
        last => own(last).next = j,
    }
    (d.last, d.waiting) = (j, d.waiting + 1);
    things::all().touch(d.thing);
    Ok(())
}

fn connect(all: &mut All, t: usize, number: usize, at: usize, size: usize) -> Result<isize, isize> {
    let (i, patient) = socket(all, t, number)?;
    let (o, net) = (own(i), cable::net());
    if o.sort != Sort::Net {
        return Err(if matches!(o.sort, Sort::Pair(_)) { IS_CONNECTED } else { WRONG });
    }
    if !o.begun {
        let to = address(all, t, at, size)?;
        if o.datagrams {
            return net.connect(i, to).map(|_| 0);
        }
        if net.connected(i) {
            return Err(IS_CONNECTED);
        }
        if is_here(to.0) {
            return connect_here(i, to).map(|_| 0);
        }
        net.connect(i, to)?;
        o.begun = true;
        if !patient {
            return Err(ON_ITS_WAY);
        }
    } else if net.connecting(i) && !patient {
        return Err(STILL_ON_ITS_WAY);
    }
    if net.connecting(i) {
        if o.patience[1] > 0 && over(all, t, o.patience[1]) {
            return Err(ON_ITS_WAY);
        }
        return Err(later(all, t, things::all().waits_for(o.thing)));
    }
    o.begun = false;
    match net.error(i) {
        0 => Ok(0),
        e => Err(e),
    }
}

fn accept(all: &mut All, t: usize, a: [usize; 6], flags: usize) -> Result<isize, isize> {
    let (door, patient) = socket(all, t, a[0])?;
    let (o, net) = (own(door), cable::net());
    if o.datagrams || o.sort != Sort::Net {
        return Err(-95);
    }
    if !net.listens(door) {
        return Err(WRONG);
    }
    let i = if o.first != NONE {
        let i = o.first;
        (o.first, o.waiting) = (own(i).next, o.waiting - 1);
        if o.first == NONE {
            o.last = NONE;
        }
        own(i).next = NONE;
        i
    } else if let Some(i) = net.accept(door) {
        own(i).alive = o.alive;
        i
    } else if !patient || o.patience[0] > 0 && over(all, t, o.patience[0]) {
        return Err(AGAIN);
    } else {
        return Err(later(all, t, things::all().waits_for(o.thing)));
    };
    let thing = show(i, flags & 0x800 == 0)?;
    let number = hold(all, t, thing, flags & 0x8_0000 != 0, 0)?;
    // Whoever gives a bad place for the name finds out by itself: the connection is there.
    let _ = tell_name(all, t, i, names(i).1, a[1], a[2]);
    Ok(number)
}

/* ---------- to read and to write ---------- */

fn cards(i: usize, kind: u16, number: u32, end: bool, to: &mut [u8; 512]) -> usize {
    let (net, me) = (cable::net(), i as u32 + 1);
    let (place, _) = net.place();
    let mut size = 0;
    let mut message = |kind: u16, head: &[u8], parts: &[(u16, &[u8])]| {
        let start = size;
        let mut put = |b: &[u8]| {
            to[size..size + b.len()].copy_from_slice(b);
            size = (size + b.len()).next_multiple_of(4);
        };
        put(&[0; 16]);
        put(head);
        for (what, value) in parts {
            put(&((*what as u32) << 16 | value.len() as u32 + 4).to_le_bytes());
            put(value);
        }
        let long = (size - start) as u32;
        to[start..start + 4].copy_from_slice(&long.to_le_bytes());
        to[start + 4..start + 6].copy_from_slice(&kind.to_le_bytes());
        to[start + 6] = 2; // one of several
        to[start + 8..start + 12].copy_from_slice(&number.to_le_bytes());
        to[start + 12..start + 16].copy_from_slice(&me.to_le_bytes());
    };
    let card = net.card_address();
    let up = if net.is_up() { 0x1_0040u32 } else { 0 };
    // 18 asks for the cards, 22 for their addresses; anything else has an empty answer.
    for (card_number, name, sort, flags, long, address) in [(1u32, &b"lo\0"[..], 772u16, 0x1_0049u32, 65536u32, &[0; 6]), (2, b"eth0\0", 1, 0x1003 | up, 1500, &card)] {
        if kind == 18 && !end {
            let mut head = [0; 16];
            head[2..4].copy_from_slice(&sort.to_le_bytes());
            head[4..8].copy_from_slice(&card_number.to_le_bytes());
            head[8..12].copy_from_slice(&flags.to_le_bytes());
            message(16, &head, &[(3, name), (4, &long.to_le_bytes()), (1, address)]);
        }
        let (address, mask) = if card_number == 1 { (HOME, 8) } else { (place.address, place.mask.to_bits().leading_ones() as u8) };
        if kind == 22 && !end && address != NOWHERE {
            let n = card_number.to_le_bytes();
            message(20, &[FAMILY as u8, mask, 0x80, if card_number == 1 { 254 } else { 0 }, n[0], n[1], n[2], n[3]], &[(1, &address.octets()), (2, &address.octets()), (3, name)]);
        }
    }
    if end || !matches!(kind, 18 | 22) {
        message(3, &[0; 4], &[]);
    }
    size
}

/// Reads once: how much, how long the whole was, and from whom.
fn read_once(all: &mut All, t: usize, i: usize, parts: &mut Parts, flags: usize) -> Result<(usize, usize, Address), isize> {
    let (space, o, size) = (all.space(t), own(i), parts.size);
    match &mut o.sort {
        Sort::Cards(question) => {
            let (kind, number, end) = question.ok_or(AGAIN)?;
            let mut b = [0; 512];
            let whole = cards(i, kind, number, end, &mut b);
            if !parts.put(space, 0, &b[..whole.min(size)]) {
                return Err(BAD_ADDRESS);
            }
            if flags & PEEK == 0 {
                *question = (!end && matches!(kind, 18 | 22)).then_some((kind, number, true));
            }
            Ok((whole.min(size), whole, (NOWHERE, 0)))
        }
        Sort::Pair([from, _]) => {
            let mut done = 0;
            // shortcut: PEEK of a connection inside this machine is not known
            if flags & PEEK != 0 {
                return Err(-95);
            }
            while done < size && *from != NONE {
                let Some(to) = parts.piece(space, done, size - done, WRITE) else { return if done > 0 { Ok((done, done, o.names.1)) } else { Err(BAD_ADDRESS) } };
                match things::all().read_pipe(*from, to) {
                    Ok(0) => break,
                    Ok(n) => done += n,
                    Err(_) if done > 0 => break,
                    Err(e) => return Err(e),
                }
            }
            Ok((done, done, o.names.1))
        }
        Sort::Net if o.datagrams => {
            let (whole, from, _) = cable::net().read_from(i, size, flags & PEEK != 0, |at, b| parts.put(space, at, b))?;
            Ok((whole.min(size), whole, from))
        }
        Sort::Net => cable::net().read(i, size, flags & PEEK != 0, |at, b| parts.put(space, at, b)).map(|n| (n, n, (NOWHERE, 0))),
    }
}

/// Reads, and waits until there is something.
fn read(all: &mut All, t: usize, number: usize, parts: &mut Parts, flags: usize) -> Result<(usize, usize, Address), isize> {
    let (i, patient) = socket(all, t, number)?;
    match read_once(all, t, i, parts, flags) {
        Err(AGAIN) if patient && flags & DO_NOT_WAIT == 0 => {
            let o = own(i);
            if o.patience[0] > 0 && over(all, t, o.patience[0]) {
                return Err(AGAIN);
            }
            Err(later(all, t, things::all().waits_for(o.thing)))
        }
        n => n,
    }
}

fn write_once(all: &mut All, t: usize, i: usize, parts: &mut Parts, from: usize, to: Option<Address>) -> Result<usize, isize> {
    let (space, o, size) = (all.space(t), own(i), parts.size - from);
    match &mut o.sort {
        Sort::Cards(question) => {
            let mut b = [0; 16];
            if size < 16 {
                return Err(WRONG);
            }
            if !parts.get(space, from, &mut b) {
                return Err(BAD_ADDRESS);
            }
            *question = Some((u16::from_le_bytes([b[4], b[5]]), u32::from_le_bytes([b[8], b[9], b[10], b[11]]), false));
            things::all().touch(o.thing);
            Ok(size)
        }
        Sort::Pair([_, to]) => {
            if *to == NONE {
                return Err(NO_READER);
            }
            let mut done = 0;
            while done < size {
                let Some(b) = parts.piece(space, from + done, size - done, READ) else { return if done > 0 { Ok(done) } else { Err(BAD_ADDRESS) } };
                match things::all().write_pipe(*to, b) {
                    Ok(n) => done += n,
                    Err(_) if done > 0 => break,
                    Err(e) => return Err(e),
                }
            }
            Ok(done)
        }
        Sort::Net if o.datagrams => {
            if to.or(Some(names(i).1)).is_some_and(|to| is_here(to.0) && to.1 != 0) {
                return Err(net::NO_NET);
            }
            cable::net().write_to(i, to, size, |at, b| parts.get(space, at, b))
        }
        Sort::Net => cable::net().write(i, size, |at, b| parts.get(space, from + at, b)),
    }
}

/// Writes, and waits until all of it is on its way.
fn write(all: &mut All, t: usize, number: usize, parts: &mut Parts, flags: usize, to: Option<Address>) -> Result<isize, isize> {
    let (i, patient) = socket(all, t, number)?;
    let (o, waits) = (own(i), patient && flags & DO_NOT_WAIT == 0);
    let mut done = core::mem::take(&mut all.threads[t].done).min(parts.size); // of this message only: sendmmsg has more
    let again = match write_once(all, t, i, parts, done, to) {
        Ok(n) => {
            done += n;
            waits && done < parts.size && !o.datagrams
        }
        Err(AGAIN) => {
            if !waits && done == 0 {
                return Err(AGAIN);
            }
            waits
        }
        Err(e) if done == 0 => {
            if e == NO_READER && flags & NO_SIGNAL == 0 {
                all.signal_thread(t, 13);
            }
            return Err(e);
        }
        Err(_) => false, // the next one finds out
    };
    if !again {
        return Ok(done as isize);
    }
    if o.patience[1] > 0 && over(all, t, o.patience[1]) {
        return if done > 0 { Ok(done as isize) } else { Err(AGAIN) };
    }
    all.threads[t].done = done;
    Err(later(all, t, things::all().waits_for(o.thing)))
}

/// read, write, readv and writev on a socket.
pub fn plain(all: &mut All, t: usize, number: usize, writes: bool, at: usize, size: usize, several: bool) -> Result<isize, isize> {
    let mut parts = if several { Parts::several(all, t, at, size)? } else { Parts::one(at, size) };
    if writes { write(all, t, number, &mut parts, 0, None) } else { read(all, t, number, &mut parts, 0).map(|n| n.0 as isize) }
}

/// What a program says about a message: its parts and where the name is.
fn message(all: &mut All, t: usize, at: usize, whole: bool) -> Result<(Parts, usize, usize), isize> {
    let mut raw = [0u8; 32];
    all.space(t).get(at, &mut raw).ok_or(BAD_ADDRESS)?;
    let word = |k: usize| usize::from_le_bytes(raw[k..k + 8].try_into().unwrap());
    let (name, long, list, count) = (word(0), word(8) as u32 as usize, word(16), word(24));
    // shortcut: 64 parts of a datagram, more when a program sends such
    if count > 1024 || whole && count > 64 {
        return Err(net::TOO_LONG);
    }
    Ok((Parts::several(all, t, list, count)?, name, long))
}

fn send_message(all: &mut All, t: usize, number: usize, at: usize, flags: usize) -> Result<isize, isize> {
    let (i, _) = socket(all, t, number)?;
    let (mut parts, name, long) = message(all, t, at, own(i).datagrams)?;
    let to = if name == 0 || !own(i).datagrams { None } else { Some(address(all, t, name, long)?) };
    write(all, t, number, &mut parts, flags, to)
}

fn take_message(all: &mut All, t: usize, number: usize, at: usize, flags: usize) -> Result<isize, isize> {
    let (i, _) = socket(all, t, number)?;
    let (mut parts, name, _) = message(all, t, at, own(i).datagrams)?;
    let (n, whole, from) = read(all, t, number, &mut parts, flags)?;
    if own(i).datagrams {
        tell_name(all, t, i, from, name, at.wrapping_add(8))?;
    } else if name != 0 {
        all.space(t).put(at.wrapping_add(8), &[0; 4]).ok_or(BAD_ADDRESS)?;
    }
    // Nothing beside it, and whether it was longer than the room for it.
    let cut = if whole > n { WHOLE_SIZE } else { 0 };
    crate::calls::put(all, t, at.wrapping_add(40), &[0, cut])?;
    Ok(if flags & WHOLE_SIZE != 0 { whole } else { n } as isize)
}

/* ---------- options ---------- */

fn set_option(all: &mut All, t: usize, a: [usize; 6]) -> Result<isize, isize> {
    let (i, _) = socket(all, t, a[0])?;
    let (o, net) = (own(i), cable::net());
    let mut word = |n: usize| if a[4] < n * 4 + 4 { Err(WRONG) } else { get_half(all, t, a[3].wrapping_add(n * 4)) };
    let nets = o.sort == Sort::Net;
    match (a[1], a[2]) {
        (1, 13) => o.hard = word(0)? != 0 && word(1)? == 0,
        (1, 20 | 21) => {
            let mut long = |n| get(all, t, a[3].wrapping_add(n));
            if a[4] < 16 {
                return Err(WRONG);
            }
            o.patience[a[2] - 20] = (long(0)? as u64).saturating_mul(1_000_000_000).saturating_add((long(8)? as u64).saturating_mul(1000)).min(i64::MAX as u64);
        }
        (1, 9) => o.alive.0 = word(0)? != 0,
        (6, 4) => o.alive.1 = word(0)?.clamp(1, 32767) as u64,
        (6, 6) => o.alive.2 = word(0)?.clamp(1, 127) as u64,
        // Whether others may have the same port. For connections Linux only means those that are over, which is so here
        // anyway.
        (1, 2) if !o.datagrams => {}
        (1, 2 | 15) if nets => net.set_shares(i, word(0)? != 0),
        (6, 1) if nets && !o.datagrams => net.set_nodelay(i, word(0)? != 0),
        (0, 33) if nets && o.datagrams => net.set_hops(i, if a[4] >= 4 { word(0)?.min(255) as u8 } else { let mut b = [1]; all.space(t).get(a[3], &mut b).ok_or(BAD_ADDRESS)?; b[0] }),
        (0, 35 | 36) if nets && o.datagrams => return net.set_group(i, Ipv4Address::from_bits(word(0)?.swap_bytes()), a[2] == 35).map(|_| 0),
        // Sizes of buffers, sorts of service, hops, the card to use, time between questions: things are as they are.
        (1, 2 | 6 | 7 | 8 | 12 | 15) | (6, 1 | 5 | 9 | 12 | 18) | (0, 1 | 2 | 10 | 32 | 34) => {}
        _ => return Err(NO_SUCH_OPTION),
    }
    if nets && !o.datagrams && matches!((a[1], a[2]), (1, 9) | (6, 4 | 6)) {
        net.set_alive(i, o.alive.0.then_some((o.alive.1, o.alive.2)));
    }
    Ok(0)
}

fn get_option(all: &mut All, t: usize, a: [usize; 6]) -> Result<isize, isize> {
    let (i, _) = socket(all, t, a[0])?;
    let o = own(i);
    let nets = o.sort == Sort::Net;
    let value = match (a[1], a[2]) {
        (1, 4) => {
            o.begun = false;
            if nets { -cable::net().error(i) as u32 } else { 0 }
        }
        (1, 3) => if o.datagrams { 2 } else { 1 },
        (1, 7 | 8) => 128 << 10,
        (1, 9) => o.alive.0 as u32,
        (1, 13) => {
            let mut long = [0; 8]; // on, and no second to wait
            long[0] = o.hard as u8;
            let room = get_half(all, t, a[4])? as usize;
            if room > i32::MAX as usize {
                return Err(WRONG);
            }
            all.space(t).put(a[3], &long[..room.min(8)]).ok_or(BAD_ADDRESS)?;
            all.space(t).put(a[4], &(room.min(8) as u32).to_le_bytes()).ok_or(BAD_ADDRESS)?;
            return Ok(0);
        }
        (1, 30) => (nets && cable::net().listens(i)) as u32,
        (1, 38) => if o.family != FAMILY { 0 } else if o.datagrams { 17 } else { 6 },
        (1, 39) => o.family as u32,
        (1, 2 | 6 | 15) | (6, 1) => 1,
        (6, 4) => o.alive.1 as u32,
        (6, 6) => o.alive.2 as u32,
        _ => return Err(NO_SUCH_OPTION),
    };
    let room = get_half(all, t, a[4])? as usize;
    if room > i32::MAX as usize {
        return Err(WRONG);
    }
    all.space(t).put(a[3], &value.to_le_bytes()[..room.min(4)]).ok_or(BAD_ADDRESS)?;
    all.space(t).put(a[4], &(room.min(4) as u32).to_le_bytes()).ok_or(BAD_ADDRESS)?;
    Ok(0)
}

/* ---------- the calls ---------- */

pub fn ask(all: &mut All, t: usize, number: usize, a: [usize; 6]) -> Result<isize, isize> {
    let net = cable::net();
    Ok(match number {
        198 => {
            let (sort, flags) = (a[1] & 0xf, a[1]);
            let datagrams = match (a[0], sort, a[2]) {
                (2, 1, 0 | 6) => false,
                (2, 2, 0 | 17) | (16, 2 | 3, 0) => true,
                (2, 3, _) => return Err(NOT_ALLOWED),
                (2, 1 | 2, _) | (16, 2 | 3, _) => return Err(NO_SUCH_WAY),
                (2 | 16, ..) => return Err(NO_SUCH_SORT),
                _ => return Err(NO_SUCH_FAMILY),
            };
            let i = net.open(datagrams && a[0] == 2)?;
            (own(i).datagrams, own(i).family) = (datagrams, a[0] as u16);
            if a[0] == 16 {
                own(i).sort = Sort::Cards(None);
            }
            let thing = show(i, flags & 0x800 == 0)?;
            hold(all, t, thing, flags & 0x8_0000 != 0, 0)?
        }
        199 => {
            if (a[0], a[1] & 0xf, a[2]) != (1, 1, 0) {
                return Err(if a[0] == 1 { NO_SUCH_SORT } else { NO_SUCH_FAMILY });
            }
            let (patient, leave) = (a[1] & 0x800 == 0, a[1] & 0x8_0000 != 0);
            let i = net.open(false)?;
            let j = net.open(false).inspect_err(|_| close(i, things::all()))?;
            join(i, j, ((NOWHERE, 0), (NOWHERE, 0)), 1).inspect_err(|_| {
                close(i, things::all());
                close(j, things::all());
            })?;
            let one = show(i, patient).inspect_err(|_| close(j, things::all()))?;
            let two = show(j, patient).inspect_err(|_| things::all().close(one))?;
            crate::calls::hold_both(all, t, [one, two], leave, a[3])?
        }
        200 => {
            let (i, _) = socket(all, t, a[0])?;
            match own(i).sort {
                Sort::Net => net.bind(i, address(all, t, a[1], a[2])?)?,
                Sort::Cards(_) => {}
                Sort::Pair(_) => return Err(WRONG),
            }
            0
        }
        201 => {
            let (i, _) = socket(all, t, a[0])?;
            if own(i).datagrams || own(i).sort != Sort::Net {
                return Err(-95);
            }
            net.listen(i, a[1] as u32 as usize)?;
            0
        }
        202 => accept(all, t, a, 0)?,
        242 => accept(all, t, a, a[3])?,
        203 => connect(all, t, a[0], a[1], a[2])?,
        204 | 205 => {
            let (i, _) = socket(all, t, a[0])?;
            let (here, there) = names(i);
            if number == 205 && there.1 == 0 && own(i).family == FAMILY || number == 205 && own(i).sort == Sort::Net && !own(i).datagrams && (net.connecting(i) || !net.talks(i)) {
                return Err(net::NOT_CONNECTED);
            }
            if a[1] == 0 {
                return Err(BAD_ADDRESS);
            }
            tell_name(all, t, i, if number == 204 { here } else { there }, a[1], a[2])?;
            0
        }
        206 => {
            let (i, _) = socket(all, t, a[0])?;
            let to = if a[4] == 0 || !own(i).datagrams || own(i).sort != Sort::Net { None } else { Some(address(all, t, a[4], a[5])?) };
            write(all, t, a[0], &mut Parts::one(a[1], a[2]), a[3], to)?
        }
        207 => {
            let (n, whole, from) = read(all, t, a[0], &mut Parts::one(a[1], a[2]), a[3])?;
            let (i, _) = socket(all, t, a[0])?;
            if own(i).datagrams {
                tell_name(all, t, i, from, a[4], a[5])?;
            } else if a[4] != 0 && a[5] != 0 {
                all.space(t).put(a[5], &[0; 4]).ok_or(BAD_ADDRESS)?;
            }
            if a[3] & WHOLE_SIZE != 0 && own(i).datagrams { whole as isize } else { n as isize }
        }
        208 => set_option(all, t, a)?,
        209 => get_option(all, t, a)?,
        210 => {
            let (i, _) = socket(all, t, a[0])?;
            let (reads, writes) = (a[1] != 1, a[1] != 0);
            if a[1] > 2 {
                return Err(WRONG);
            }
            if let Sort::Pair(pipes) = &mut own(i).sort {
                for (end, _) in [reads, writes].into_iter().enumerate().filter(|x| x.1) {
                    if let p @ 0..NONE = core::mem::replace(&mut pipes[end], NONE) {
                        things::all().close_end(p, end);
                    }
                }
                things::all().touch(own(i).thing);
            } else {
                net.shut(i, reads, writes)?;
            }
            0
        }
        211 => send_message(all, t, a[0], a[1], a[2])?,
        212 => take_message(all, t, a[0], a[1], a[2])?,
        243 | 269 => {
            let mut n = 0;
            let since = since_start();
            while n < a[2].min(1024) && (n == 0 || since_start() - since < 100_000) {
                let at = a[1].wrapping_add(n * 64);
                let flags = a[3] & 0xffff | if n > 0 { DO_NOT_WAIT } else { 0 };
                match if number == 269 { send_message(all, t, a[0], at, flags) } else { take_message(all, t, a[0], at, flags) } {
                    Ok(size) => all.space(t).put(at.wrapping_add(56), &(size as u32).to_le_bytes()).ok_or(BAD_ADDRESS)?,
                    Err(_) if n > 0 => break,
                    Err(e) => return Err(e),
                }
                n += 1;
            }
            n as isize
        }
        _ => NOT_HERE,
    })
}

/// How much of a socket waits to be read.
pub fn unread(i: usize) -> usize {
    match own(i).sort {
        Sort::Pair([from, _]) if from != NONE => things::all().in_pipe(from).0,
        Sort::Net => cable::net().unread(i),
        _ => 0,
    }
}

/* ---------- files about the network ---------- */

pub fn is_file(path: &[u8]) -> bool {
    matches!(path, b"etc/resolv.conf" | b"proc/net/arp")
}

pub fn write_file(path: &[u8], to: &mut Words) {
    let net = cable::net();
    if path == b"etc/resolv.conf" {
        for server in net.place().1.iter().filter(|s| **s != NOWHERE) {
            let _ = writeln!(to, "nameserver {server}");
        }
        return;
    }
    let _ = writeln!(to, "IP address       HW type     Flags       HW address            Mask     Device");
    // shortcut: as many as fit on a page, some 50 of a large house
    for (address, [a, b, c, d, e, f]) in net.neighbours().take(PAGE / 80 - 1) {
        let _ = writeln!(to, "{address:<16} 0x1         0x2         {a:02x}:{b:02x}:{c:02x}:{d:02x}:{e:02x}:{f:02x}     *        eth0");
    }
}

#[cfg(feature = "try")]
pub fn audit() {
    let (mut held, all) = (0, things::all());
    for i in 0..net::SOCKETS {
        let o = own(i);
        if o.thing != NONE {
            assert!(matches!(all.thing(o.thing).kind, Kind::Socket(s) if s == i), "a socket without its thing");
            held += 1;
        }
        let at_door = core::iter::successors(Some(o.first).filter(|j| *j != NONE), |j| Some(own(*j).next).filter(|j| *j != NONE)).inspect(|j| assert!(matches!(own(*j).sort, Sort::Pair(_)) && own(*j).thing == NONE)).count();
        assert!(at_door == o.waiting, "who waits at a door");
    }
    assert!(held <= cable::net().in_use().0, "sockets");
}
