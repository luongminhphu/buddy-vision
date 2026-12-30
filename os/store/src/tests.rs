use super::*;
use std::collections::BTreeMap;

const SECTOR: usize = 512;

pub(super) struct Chance(pub u64);
impl Chance {
    pub fn next(&mut self) -> u64 {
        self.0 = self.0.wrapping_add(0x9e37_79b9_7f4a_7c15);
        let x = (self.0 ^ self.0 >> 30).wrapping_mul(0xbf58_476d_1ce4_e5b9);
        let x = (x ^ x >> 27).wrapping_mul(0x94d0_49bb_1331_11eb);
        x ^ x >> 31
    }
    pub fn below(&mut self, n: u64) -> u64 {
        self.next() % n
    }
}

/// Remembers what is written since the last flush. When the power goes, any part of that is there, in any order.
#[derive(Clone)]
pub(super) struct Disk {
    pub safe: Vec<u8>,
    pub now: Vec<u8>,
    loose: Vec<usize>, // sectors
}
impl Disk {
    pub fn new(blocks: u32) -> Disk {
        let old: Vec<u8> = (0..blocks as usize * BLOCK).map(|i| (i / 7) as u8 | 1).collect();
        Disk { safe: old.clone(), now: old, loose: vec![] }
    }
    pub fn write(&mut self, at: u32, b: &[u8]) {
        let at = at as usize * BLOCK;
        self.now[at..at + b.len()].copy_from_slice(b);
        self.loose.extend(at / SECTOR..(at + b.len()) / SECTOR);
    }
    pub fn flush(&mut self) {
        for s in self.loose.drain(..) {
            self.safe[s * SECTOR..][..SECTOR].copy_from_slice(&self.now[s * SECTOR..][..SECTOR]);
        }
    }
    pub fn cut(&mut self, c: &mut Chance) {
        let share = c.below(5); // nothing, some, all
        let (whole, chance) = (c.below(2) == 0, c.next()); // blocks arrive as a whole, or in pieces
        for s in std::mem::take(&mut self.loose) {
            if (if whole { Chance(chance ^ (s / 8) as u64).below(4) } else { c.below(4) }) < share {
                self.safe[s * SECTOR..][..SECTOR].copy_from_slice(&self.now[s * SECTOR..][..SECTOR]);
            }
        }
        self.now.clone_from(&self.safe);
    }
    pub fn read(&self, at: u32, b: &mut [u8]) -> bool {
        b.copy_from_slice(&self.now[at as usize * BLOCK..][..b.len()]);
        true
    }
}

pub(super) fn memory(shape: Shape) -> Memory<'static> {
    // leaked: a test ends soon. Filled with rubbish, as nothing says that it is clean.
    Memory {
        nodes: vec![Node { mode: 7, piece: 3, ..Node::FREE }; shape.files as usize].leak(),
        pieces: vec![Piece { count: 9, ..Piece::FREE }; shape.pieces() as usize].leak(),
        names: vec![5; (shape.files as usize * 2).next_power_of_two()].leak(),
        map: vec![0x5555; (shape.blocks as usize).div_ceil(64)].leak(),
        full: [vec![0x33; (shape.blocks as usize).div_ceil(64 * 64)].leak(), vec![0x33; (shape.blocks as usize).div_ceil(64 * 64 * 64)].leak()],
        buffers: [vec![0xaa; shape.buffer()].leak(), vec![0xaa; shape.buffer()].leak()],
    }
}

pub(super) fn make(disk: &mut Disk, shape: Shape, chance: u64) -> Store<'static> {
    let d = std::cell::RefCell::new(disk);
    Store::make(memory(shape), shape, chance, |at, b| { d.borrow_mut().write(at, b); true }, || { d.borrow_mut().flush(); true }).unwrap()
}

pub(super) fn open(disk: &Disk, shape: Shape) -> Result<Store<'static>, Error> {
    Store::open(memory(shape), shape, |at, b| disk.read(at, b))
}

/// Path: mode, size, and what is in it.
type Files = BTreeMap<Vec<u8>, (u16, u64, u64)>;

fn path(s: &Store, mut id: u32) -> Vec<u8> {
    let mut parts = vec![];
    while id != ROOT {
        let n = s.node(id).unwrap();
        parts.push(n.name().to_vec());
        id = n.parent;
    }
    parts.reverse();
    parts.join(&b'/')
}

pub(super) fn all(s: &Store) -> Vec<u32> {
    let mut found = vec![];
    let mut todo = vec![ROOT];
    while let Some(folder) = todo.pop() {
        let mut i = s.list(folder, None);
        while let Some(id) = i {
            found.push(id);
            if s.node(id).unwrap().is_folder() {
                todo.push(id);
            }
            i = s.list(folder, Some(id));
        }
    }
    found
}

/// The bytes a block of a file has, the same each time it is written.
pub(super) fn fill(tag: u64, block: u32) -> Vec<u8> {
    let mut c = Chance(tag << 20 ^ block as u64);
    (0..BLOCK / 8).flat_map(|_| c.next().to_le_bytes()).collect()
}

pub(super) fn finish(s: &mut Store, disk: &mut Disk) {
    let want = s.commit();
    while !s.is_kept(want).unwrap() {
        step(s, disk);
    }
}

pub(super) fn step(s: &mut Store, disk: &mut Disk) {
    match s.next() {
        Io::Nothing => {}
        Io::Write { at, bytes } => disk.write(at, bytes),
        Io::Flush => disk.flush(),
    }
    s.done(true);
}

#[derive(Default)]
struct Seen {
    cuts: u32,
    lost: u32,
    alls: u32,
    busy: u32,
    full: u32,
    long: u32,
}

/// Programs that do anything, and the power goes at any moment, again and again on the same disk.
fn life(seed: u64, seen: &mut Seen) {
    let c = &mut Chance(seed);
    let shape = Shape::with(600 + c.below(200) as u32, 30);
    let mut disk = Disk::new(shape.blocks);
    let mut s = make(&mut disk, shape, c.next());
    let mut now = Files::new();
    let mut tags = 0;
    for _ in 0..12 {
        // What it was when each commit began, from the last kept one on.
        let mut states = vec![now.clone()];
        let mut kept = s.committed;
        let first = kept;
        let mut held: Vec<u32> = vec![];
        let time = 5;
        for _ in 0..c.below(250) {
            if c.below(3) == 0 {
                s.tidy(c.below(4) as u32); // or none of it, and the next commit pays
            }
            let ids = all(&s);
            let any = |c: &mut Chance| if ids.is_empty() { None } else { Some(ids[c.below(ids.len() as u64) as usize]) };
            let folder = |c: &mut Chance| any(c).filter(|i| s.node(*i).unwrap().is_folder()).unwrap_or(ROOT);
            let name = |c: &mut Chance| vec![b'a' + c.below(12) as u8; 1 + c.below(3) as usize * 47];
            let full = |s: &Store, f: u32, n: &[u8]| { let mut p = path(s, f); if f != ROOT { p.push(b'/') } p.extend(n); p };
            let result = match c.below(14) {
                0..=2 => {
                    let (f, n) = (folder(c), name(c));
                    let p = full(&s, f, &n);
                    let mode = if c.below(4) == 0 { FOLDER | 0o700 } else { FILE | 0o600 };
                    let there = now.contains_key(&p);
                    let r = s.create(f, &n, mode, time);
                    assert!(!there || r == Err(Exists));
                    r.map(|_| {
                        tags += 1;
                        now.insert(p, (mode, 0, tags));
                    })
                }
                3..=6 => match any(c).filter(|i| !s.node(*i).unwrap().is_folder()) {
                    Some(id) => {
                        // More at the end, sometimes with a hole before it.
                        let p = path(&s, id);
                        let (_, size, tag) = now[&p];
                        let from = size.div_ceil(BLOCK as u64) as u32 + if c.below(4) == 0 { 2 } else { 0 };
                        let count = 1 + c.below(20) as u32;
                        let mut at = from;
                        while at < from + count {
                            if let (Some(_), n) = s.at(id, at) {
                                at += n; // written before, behind the end
                                continue;
                            }
                            let Ok((start, n)) = s.allocate(id, at, from + count - at) else { seen.full += 1; break };
                            for i in 0..n {
                                disk.write(start + i, &fill(tag, at + i));
                            }
                            at += n;
                        }
                        let size = if at > from { at as u64 * BLOCK as u64 - c.below(4000) } else { size };
                        s.grow(id, size, time);
                        let moment = s.moment();
                        disk.flush();
                        // Another one is being written meanwhile: no flush has seen that yet.
                        let more = at.max(from);
                        if c.below(2) == 0 && s.at(id, more).0.is_none() && let Ok((start, _)) = s.allocate(id, more, 1) {
                            disk.write(start, &fill(tag, more));
                        }
                        let mut r = s.written(id, moment, size, time);
                        while r == Err(Busy) {
                            // Again, when there is room. Until then the commits that begin have the old size.
                            seen.busy += 1;
                            s.commit();
                            begin(&mut s, &now, &mut states);
                            step(&mut s, &mut disk);
                            r = s.written(id, moment, size, time);
                        }
                        now.get_mut(&p).unwrap().1 = size;
                        r
                    }
                    None => Ok(()),
                },
                7 => match any(c) {
                    Some(id) => {
                        let p = path(&s, id);
                        if c.below(3) == 0 && !held.contains(&id) {
                            s.hold(id);
                            held.push(id);
                        }
                        s.remove(id).map(|_| assert!(now.remove(&p).is_some()))
                    }
                    None => Ok(()),
                },
                8 | 9 => match any(c) {
                    Some(id) => {
                        let (f, n, old) = (folder(c), name(c), path(&s, id));
                        let new = full(&s, f, &n);
                        s.rename(id, f, &n).map(|_| {
                            if new != old {
                                now.remove(&new);
                            }
                            let mut under = old.clone();
                            under.push(b'/');
                            let moved: Vec<_> = now.iter().filter(|(p, _)| **p == old || p.starts_with(&under)).map(|(p, v)| (p.clone(), *v)).collect();
                            moved.iter().for_each(|(p, _)| { now.remove(p); });
                            for (p, v) in moved {
                                now.insert([&new[..], &p[old.len()..]].concat(), v);
                            }
                        })
                    }
                    None => Ok(()),
                },
                10 => match any(c).filter(|i| !s.node(*i).unwrap().is_folder()) {
                    Some(id) => {
                        let p = path(&s, id);
                        let size = c.below(now[&p].1 + 1);
                        s.cut(id, size, time).map(|_| {
                            // Blocks are filled as a whole here, so only whole ones may come after it.
                            now.get_mut(&p).unwrap().1 = size;
                        })
                    }
                    None => Ok(()),
                },
                11 => match any(c) {
                    Some(id) => {
                        // Many at once, to fill a commit.
                        let mode = c.below(0o777) as u16;
                        let mut r = Ok(());
                        for _ in 0..if c.below(8) == 0 { 6000 } else { 1 } {
                            r = s.set_mode(id, mode);
                            if r.is_ok() {
                                let v = now.get_mut(&path(&s, id)).unwrap();
                                v.0 = v.0 & SORT | mode;
                            }
                        }
                        r
                    }
                    None => Ok(()),
                },
                12 => {
                    if let Some(id) = held.pop() {
                        s.let_go(id);
                    }
                    Ok(())
                }
                _ => {
                    s.commit();
                    Ok(())
                }
            };
            if result == Err(Busy) {
                seen.busy += 1;
                s.commit();
            }
            for _ in 0..c.below(4) {
                begin(&mut s, &now, &mut states);
                seen.alls += (s.work == Work::Head) as u32;
                step(&mut s, &mut disk);
            }
            kept = s.committed;
            if c.below(8) == 0 {
                s.check();
                same(&s, &disk, &now, false).unwrap();
            }
        }
        // Often just when much is on its way.
        if c.below(2) == 0 {
            if c.below(2) == 0 && s.work == Work::Idle && s.pending.count > 0 {
                states.push(now.clone());
                s.begin_all();
                s.asked = s.committed + 1;
            } else {
                s.commit();
            }
            for _ in 0..c.below(7) {
                begin(&mut s, &now, &mut states);
                step(&mut s, &mut disk);
            }
            kept = s.committed;
            begin(&mut s, &now, &mut states);
            if let Io::Write { at, bytes } = s.next() {
                disk.write(at, bytes);
            }
        }
        // The power goes. What was kept is there, and nothing but what was once so.
        disk.cut(c);
        s = open(&disk, shape).unwrap_or_else(|e| panic!("seed {seed}: {e:?}"));
        s.check();
        seen.cuts += 1;
        if c.below(2) == 0 {
            while let Some(id) = s.too_long() {
                seen.long += 1;
                let size = s.node(id).unwrap().size;
                while let Err(e) = s.cut(id, size, 5) {
                    assert_eq!(e, Busy);
                    finish(&mut s, &mut disk);
                }
            }
            finish(&mut s, &mut disk);
            s = open(&disk, shape).unwrap();
            assert!(all(&s).iter().all(|i| { let end = s.node(*i).unwrap().size.div_ceil(BLOCK as u64) as u32; s.at(*i, end) == (None, u32::MAX - end) }));
        }
        let from = (kept - first) as usize;
        let which = (from..states.len()).find(|i| same(&s, &disk, &states[*i], true).is_ok());
        let which = which.unwrap_or_else(|| panic!("seed {seed}: {:?}", same(&s, &disk, &states[from], true)));
        seen.lost += (which + 1 < states.len()) as u32;
        now = states[which].clone();
    }
}

fn begin(s: &mut Store, now: &Files, states: &mut Vec<Files>) {
    if s.work == Work::Idle && s.asked > s.committed {
        states.push(now.clone());
    }
}

fn same(s: &Store, disk: &Disk, want: &Files, bytes: bool) -> Result<(), String> {
    let ids = all(s);
    if ids.len() != want.len() {
        return Err(format!("{} files, not {}", ids.len(), want.len()));
    }
    for id in ids {
        let (n, p) = (s.node(id).unwrap(), path(s, id));
        let Some(&(mode, size, tag)) = want.get(&p) else { return Err(format!("{p:?} should not be there")) };
        if (n.mode, n.size) != (mode, size) {
            return Err(format!("{p:?} is {:o} {}, not {mode:o} {size}", n.mode, n.size));
        }
        // Also behind its end: a file that grows shows what is there.
        for b in 0..if bytes { size.div_ceil(BLOCK as u64) as u32 + 40 } else { 0 } {
            if let (Some(at), _) = s.at(id, b) {
                let mut got = [0; BLOCK];
                disk.read(at, &mut got);
                assert!(got[..] == fill(tag, b)[..], "block {b} of {p:?} has something else");
            }
        }
    }
    Ok(())
}

#[test]
fn the_power_goes_at_any_moment() {
    let mut seen = Seen::default();
    let rounds = std::env::var("ROUNDS").map_or(300, |r| r.parse().unwrap());
    let from = std::env::var("SEED").map_or(0, |r| r.parse().unwrap());
    (from..from + rounds).for_each(|seed| life(seed, &mut seen));
    println!("{} cuts, {} lost a commit that was on its way, {} full writes, {} times busy, {} times full, {} too long", seen.cuts, seen.lost, seen.alls, seen.busy, seen.full, seen.long);
    assert!(rounds < 300 || seen.lost > 50 && seen.alls > 50 && seen.busy > 50 && seen.full > 50 && seen.long > 10);
}

const SMALL: Shape = Shape::with(700, 30);

/// Every single moment of making a file safe the way programs do it: the old one is there, or the new one.
#[test]
fn a_file_is_the_old_or_the_new() {
    for cut in 0.. {
        for seed in 0..20 {
            let mut disk = Disk::new(SMALL.blocks);
            let mut s = make(&mut disk, SMALL, 99);
            let old = s.create(ROOT, b"set", FILE, 0).unwrap();
            let (at, _) = s.allocate(old, 0, 1).unwrap();
            disk.write(at, &fill(1, 0));
            s.grow(old, 100, 0);
            disk.flush();
            s.written(old, s.moment(), 100, 0).unwrap();
            finish(&mut s, &mut disk);
            let new = s.create(ROOT, b"set.new", FILE, 0).unwrap();
            let (at, _) = s.allocate(new, 0, 1).unwrap();
            disk.write(at, &fill(2, 0));
            s.grow(new, 200, 0);
            disk.flush();
            s.written(new, s.moment(), 200, 0).unwrap();
            s.rename(new, ROOT, b"set").unwrap();
            let want = s.commit();
            for _ in 0..cut {
                step(&mut s, &mut disk);
            }
            let kept = s.is_kept(want).unwrap();
            // one more write that is on its way
            if let Io::Write { at, bytes } = s.next() {
                disk.write(at, bytes);
            }
            disk.cut(&mut Chance(seed));
            let s = open(&disk, SMALL).unwrap();
            let id = s.find(ROOT, b"set").unwrap();
            let size = s.node(id).unwrap().size;
            assert!(size == 200 || size == 100 && !kept, "{size} after {cut} steps");
            let mut got = [0; BLOCK];
            disk.read(s.at(id, 0).0.unwrap(), &mut got);
            assert!(got[..] == fill(size / 100, 0)[..]);
            if kept && seed == 19 {
                return;
            }
        }
    }
}

/// A commit of several blocks is cut short, and so is another one at the same place. No mixture of them counts.
#[test]
fn two_halves_are_no_commit() {
    let c = &mut Chance(3);
    let mut whole = 0;
    for _ in 0..300 {
        let mut disk = Disk::new(SMALL.blocks);
        make(&mut disk, SMALL, 7);
        for round in 1..4u64 {
            let mut s = open(&disk, SMALL).unwrap();
            let id = s.create(ROOT, &[b'a' + round as u8], FILE, 0).unwrap();
            for _ in 0..2500 {
                s.set_mode(id, round as u16).unwrap();
            }
            s.create(ROOT, b"last", FILE, round).unwrap();
            s.commit();
            for _ in 0..c.below(4) {
                step(&mut s, &mut disk);
            }
            if let Io::Write { at, bytes } = s.next() {
                disk.write(at, bytes);
            }
            disk.cut(c);
            let s = open(&disk, SMALL).unwrap();
            if let Some(id) = s.find(ROOT, b"last") {
                let own = s.find(ROOT, &[b'a' + s.node(id).unwrap().time as u8]).unwrap();
                assert_eq!(s.node(own).unwrap().mode, FILE | s.node(id).unwrap().time as u16);
                whole += 1;
                break;
            }
            assert_eq!(all(&s).len(), 0);
            s.check();
        }
    }
    assert!((50..290).contains(&whole), "{whole}");
}

/// What no cut can do is told, and never made good by something older.
#[test]
fn damage_is_told() {
    let mut disk = Disk::new(SMALL.blocks);
    let mut s = make(&mut disk, SMALL, 7);
    for i in 0..5 {
        s.create(ROOT, &[b'a' + i], FILE, 0).unwrap();
        finish(&mut s, &mut disk);
    }
    let area = (s.number % 2) as u32;
    assert_eq!(all(&open(&disk, SMALL).unwrap()).len(), 5);
    for at in [SMALL.area(area) + 1, SMALL.log(area), SMALL.log(area) + 3] {
        let mut bad = disk.clone();
        bad.now[at as usize * BLOCK + 40] ^= 1;
        assert_eq!(open(&bad, SMALL).err(), Some(Damaged), "block {at}");
    }
    // The last commit looks like one that was cut short.
    disk.now[(SMALL.log(area) + 4) as usize * BLOCK + 40] ^= 1;
    assert_eq!(all(&open(&disk, SMALL).unwrap()).len(), 4);
}

/// A block with a good sum that is not the one that belongs there: from elsewhere, or from before.
#[test]
fn a_block_that_is_not_the_right_one() {
    let mut disk = Disk::new(SMALL.blocks);
    let mut s = make(&mut disk, SMALL, 7);
    for i in 0..3 {
        s.create(ROOT, &[b'a' + i], FILE, 0).unwrap();
        finish(&mut s, &mut disk);
    }
    let area = (s.number % 2) as u32;
    let whole = all(&open(&disk, SMALL).unwrap()).len();
    for (block, of_log) in [(SMALL.log(area) + 2, true), (SMALL.area(area) + 1, false)] {
        for field in [4, 8, 12, 16, 20, 28] { // number (two words), place, first, count, before
            if !of_log && matches!(field, 16 | 20) {
                continue; // says nothing there
            }
            let mut bad = disk.clone();
            let b = &mut bad.now[block as usize * BLOCK..][..BLOCK];
            b[field] ^= 2;
            let sum = blocks::crc(0, &b[4..]);
            b[..4].copy_from_slice(&sum.to_le_bytes());
            if !of_log {
                // Its head knows that sum, so only the field itself is wrong.
                let head = &mut bad.now[SMALL.area(area) as usize * BLOCK..][..SECTOR];
                head[28..32].copy_from_slice(&sum.to_le_bytes());
                let sum = blocks::crc(0, &head[4..]);
                head[..4].copy_from_slice(&sum.to_le_bytes());
            }
            match open(&bad, SMALL) {
                Ok(s) => assert!(of_log && all(&s).len() < whole, "block {block}, field {field}"),
                Err(e) => assert_eq!(e, Damaged),
            }
        }
    }
}

/// A disk of a later kernel is left alone.
#[test]
fn a_newer_disk() {
    let mut b = SMALL.block();
    assert_eq!(Shape::read(&b, 700), Ok(SMALL));
    b[16] = 1; // it needs something
    let sum = blocks::crc(0, &b[12..SECTOR]);
    b[8..12].copy_from_slice(&sum.to_le_bytes());
    assert_eq!(Shape::read(&b, 700), Err(Newer));
    let mut b = SMALL.block();
    b[28] = 1; // another number of pieces
    let sum = blocks::crc(0, &b[12..SECTOR]);
    b[8..12].copy_from_slice(&sum.to_le_bytes());
    assert_eq!(Shape::read(&b, 700), Err(Newer));
}

/// Anything may be on a disk, with good sums too. It is read or refused; it never brings the kernel down.
#[test]
fn rubbish_is_refused() {
    let c = &mut Chance(1);
    let mut opened = 0;
    let mut disk = Disk::new(SMALL.blocks);
    let mut s = make(&mut disk, SMALL, 7);
    for i in 0..12 {
        let mode = if i % 4 == 0 { FOLDER } else { FILE };
        let folder = if i == 5 { s.find(ROOT, b"a").unwrap() } else { ROOT };
        let id = s.create(folder, &[b'a' + i], mode, 0).unwrap();
        if mode == FILE {
            s.allocate(id, i as u32, 3).unwrap();
            s.grow(id, 50000, 0);
            s.written(id, s.moment(), 50000, 0).unwrap();
        }
        if i == 6 {
            finish(&mut s, &mut disk);
            s.begin_all();
            while s.work != Work::Idle {
                step(&mut s, &mut disk);
            }
        }
    }
    finish(&mut s, &mut disk);
    let area = (s.number % 2) as u32;
    for _ in 0..40000 {
        let mut bad = Disk { safe: vec![], now: disk.now.clone(), loose: vec![] };
        let list = c.below(2) == 0;
        let at = if list { SMALL.area(area) + 1 } else { SMALL.log(area) } as usize * BLOCK;
        let block = &mut bad.now[at..at + BLOCK];
        let used = Header::used(block) as usize;
        for _ in 0..1 + c.below(3) {
            let what = [0, 1, 2, 3, 4, 5, 6, 7, 29, 255, c.next() as u8][c.below(11) as usize];
            block[if c.below(10) == 0 { 4 + c.below(32) as usize } else { HEAD + c.below(used as u64) as usize }] = what;
        }
        let sum = blocks::crc(0, &block[4..]);
        block[..4].copy_from_slice(&sum.to_le_bytes());
        if list {
            // The head and the log know the sum of the list: make them fit too.
            let head = SMALL.area(area) as usize * BLOCK;
            bad.now[head + 28..head + 32].copy_from_slice(&sum.to_le_bytes());
            let sum = blocks::crc(0, &bad.now[head + 4..head + SECTOR]);
            bad.now[head..head + 4].copy_from_slice(&sum.to_le_bytes());
        }
        if let Ok(s) = open(&bad, SMALL) {
            s.too_long();
            s.check();
            opened += 1;
        }
        let mut block = bad.now[..BLOCK].to_vec();
        block[c.below(24) as usize] = c.next() as u8;
        let _ = Store::shape(&block, SMALL.blocks).map(|s| (s.data(), s.pieces()));
    }
    assert!(opened > 1000, "{opened}");
}

/// All files and all pieces that there can be, with the longest names, fit where everything is written.
#[test]
fn everything_fits() {
    let shape = Shape::with(4000, 300);
    let mut disk = Disk::new(shape.blocks);
    let mut s = make(&mut disk, shape, 7);
    let mut n = 0u32;
    while let Ok(id) = s.create(ROOT, format!("{n:0NAME$}").as_bytes(), FILE, 0) {
        n += 1;
        for i in 0..5 {
            if s.allocate(id, i * 3, 2).is_err() {
                break;
            }
        }
        s.grow(id, 14 * 4096, 0);
        s.written(id, s.moment(), 14 * 4096, 0).unwrap();
        finish(&mut s, &mut disk);
    }
    assert_eq!((n, s.free_pieces, s.free_node), (299, 1, NONE));
    s.begin_all();
    while s.work != Work::Idle {
        assert!(s.walk.blocks <= shape.all(), "{}", s.walk.blocks);
        step(&mut s, &mut disk);
    }
    println!("{} of {} blocks", s.walk.blocks, shape.all());
    assert_eq!(all(&open(&disk, shape).unwrap()).len(), 299);
    // Files can still be made shorter, in the middle of a piece, one with each commit.
    let ids: Vec<_> = all(&s).into_iter().filter(|i| s.at(*i, 1).0.is_some()).collect();
    s.cut(ids[0], 4096, 0).unwrap();
    assert_eq!(s.cut(ids[1], 4096, 0), Err(Busy));
    finish(&mut s, &mut disk);
    s.cut(ids[1], 4096, 0).unwrap();
    s.check();
}

#[test]
fn a_disk_that_fails_is_told() {
    let mut disk = Disk::new(SMALL.blocks);
    let mut s = make(&mut disk, SMALL, 7);
    s.create(ROOT, b"a", FILE, 0).unwrap();
    let want = s.commit();
    s.next();
    s.done(false);
    assert_eq!(s.is_kept(want), Err(Broken));
    assert_eq!(s.create(ROOT, b"b", FILE, 0), Err(Broken));
    assert_eq!(s.next(), Io::Nothing);
}

#[test]
fn sums() {
    assert_eq!(blocks::crc(0, b"123456789"), 0xe306_9283);
}
