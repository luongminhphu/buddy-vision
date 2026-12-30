//! Targeted tests, each for something that chance alone did not find; and measurements at full size, which are run by
//! name: try.sh --ignored big
use super::tests::*;
use super::*;

const SMALL: Shape = Shape::with(700, 30);

/// A file grows in memory only, is cut to a size between what is kept and what programs see, and the power goes.
/// What a file had comes free in parts, whether it is many pieces or a long one.
#[test]
fn what_is_gone_comes_free_in_parts() {
    let shape = Shape::with(60000, 200);
    let mut disk = Disk::new(shape.blocks);
    let mut s = make(&mut disk, shape, 7);
    let (free, _) = s.room();
    for (n, want) in [(200, 1), (1, 40000)] {
        let ids = [b"a", b"b"].map(|name| s.create(ROOT, name, FILE, 0).unwrap());
        for id in ids {
            for i in 0..n {
                s.allocate(id, i * (want + 1), want).unwrap();
            }
            if want > 1 {
                break;
            }
        }
        finish(&mut s, &mut disk);
        ids.iter().for_each(|id| s.remove(*id).unwrap());
        finish(&mut s, &mut disk);
        let (mut before, mut parts) = (s.room().0, 0);
        assert!(before < free && s.is_untidy());
        while s.tidy(16) {
            s.check();
            assert!(s.room().0 > before && s.room().0 - before <= 16 * 64, "as much as was asked for");
            (before, parts) = (s.room().0, parts + 1);
        }
        s.check();
        assert!(parts > 20 && s.room().0 == free && !s.is_untidy() && !s.more_to_come());
    }
}

#[test]
fn cut_above_kept_is_not_a_size() {
    let mut disk = Disk::new(SMALL.blocks);
    let mut s = make(&mut disk, SMALL, 99);
    let f = s.create(ROOT, b"f", FILE, 0).unwrap();
    let (at, n) = s.allocate(f, 0, 2).unwrap();
    assert_eq!(n, 2);
    disk.write(at, &fill(1, 0));
    disk.write(at + 1, &fill(1, 1));
    s.grow(f, 8192, 0);
    disk.flush();
    s.written(f, s.moment(), 8192, 0).unwrap();
    finish(&mut s, &mut disk); // 8192 bytes are kept
    s.grow(f, 20000, 0); // a program wrote more, the card has none of it
    s.cut(f, 12000, 0).unwrap();
    finish(&mut s, &mut disk);
    let after_log = open(&disk, SMALL).unwrap().node(f).unwrap().size;
    // the same state, only written as a whole to the other area
    s.begin_all();
    while !s.is_clean() {
        step(&mut s, &mut disk);
    }
    let after_all = open(&disk, SMALL).unwrap().node(f).unwrap().size;
    println!("after a cut the file has {after_log} bytes read from the log, {after_all} read from the list; kept were 8192");
    assert_eq!((after_log, after_all), (8192, 8192));
}

/// Commit A is cut so that only its second block arrives. Commit B at the same place begins with the same block and
/// is cut so that only its first arrives.
#[test]
fn halves_of_two_commits_with_the_same_first_block() {
    let mut disk = Disk::new(SMALL.blocks);
    let mut s = make(&mut disk, SMALL, 7);
    let m = s.create(ROOT, b"m", FILE, 0).unwrap();
    let v = s.create(ROOT, b"v", FILE, 0).unwrap();
    finish(&mut s, &mut disk);
    // A: 580 changes of rights fill the first block exactly; v gets a block of data in the second.
    for _ in 0..580 {
        s.set_mode(m, 0o600).unwrap();
    }
    let (d, _) = s.allocate(v, 0, 1).unwrap();
    disk.write(d, &fill(1, 0));
    s.grow(v, 4096, 0);
    disk.flush();
    s.written(v, s.moment(), 4096, 0).unwrap();
    s.commit();
    let Io::Write { at, bytes } = s.next() else { panic!() };
    assert_eq!(bytes.len(), 2 * BLOCK);
    let (at, second) = (at, bytes[BLOCK..].to_vec());
    disk.write(at + 1, &second);
    disk.flush(); // the second block arrived, the first did not: the power goes
    disk.now.clone_from(&disk.safe.clone());
    let mut s = open(&disk, SMALL).unwrap();
    assert_eq!(s.node(v).unwrap().size, 0);
    // B: the same changes of rights, then another file w gets the block that is free again.
    for _ in 0..580 {
        s.set_mode(m, 0o600).unwrap();
    }
    let w = s.create(ROOT, b"w", FILE, 0).unwrap();
    let (d2, _) = s.allocate(w, 0, 1).unwrap();
    assert_eq!(d, d2);
    disk.write(d2, &fill(2, 0));
    s.grow(w, 4096, 0);
    disk.flush();
    s.written(w, s.moment(), 4096, 0).unwrap();
    s.commit();
    let Io::Write { at: at2, bytes } = s.next() else { panic!() };
    // Only the first block arrives: the power goes. (A store that knows of the half goes elsewhere: then that is all.)
    let first = bytes[..BLOCK].to_vec();
    disk.write(at2, &first);
    disk.flush();
    let _ = at;
    disk.now.clone_from(&disk.safe.clone());
    let s = open(&disk, SMALL).unwrap();
    let mut got = [0; BLOCK];
    let size = s.node(v).unwrap().size;
    if let (Some(at), _) = s.at(v, 0) {
        disk.read(at, &mut got);
    }
    println!("v has {size} bytes; its block holds what was written to {}; w is {}", if got[..] == fill(2, 0)[..] { "w" } else if got[..] == fill(1, 0)[..] { "v" } else { "nobody" }, if s.find(ROOT, b"w").is_some() { "there" } else { "not there" });
    assert_eq!(size, 0, "no commit was ever whole after the first cut");
}

/// A size that no program can have made.
#[test]
fn a_size_from_the_disk_is_checked() {
    let mut disk = Disk::new(SMALL.blocks);
    let mut s = make(&mut disk, SMALL, 7);
    let f = s.create(ROOT, b"f", FILE, 0).unwrap();
    s.allocate(f, 0, 1).unwrap();
    s.grow(f, 4096, 0);
    s.written(f, s.moment(), 4096, 0).unwrap();
    s.say(&[Record::Size { id: f, size: u64::MAX - 100, time: 0 }]).unwrap();
    finish(&mut s, &mut disk);
    match open(&disk, SMALL) {
        Err(e) => println!("refused: {e:?}"),
        Ok(mut s) => {
            // what the kernel does after open
            let mut rounds = 0;
            while let Some(id) = s.too_long() {
                let size = s.node(id).unwrap().size;
                let _ = s.cut(id, size, 0);
                finish(&mut s, &mut disk);
                rounds += 1;
                assert!(rounds < 1000, "the kernel never gets out of its loop at the start");
            }
        }
    }
}

// ---------- size and time ----------
use std::time::Instant;

/// Only the areas are kept; what is in files goes nowhere.
struct Areas(Vec<u8>);
impl Areas {
    fn write(&mut self, at: u32, b: &[u8]) {
        let at = at as usize * BLOCK;
        if at + b.len() <= self.0.len() {
            self.0[at..at + b.len()].copy_from_slice(b);
        }
    }
}

fn big(blocks: u32) -> (Store<'static>, Areas, Shape) {
    let shape = Shape::new(blocks).unwrap();
    let a = std::cell::RefCell::new(Areas(vec![0; shape.data() as usize * BLOCK]));
    let s = Store::make(memory(shape), shape, 12345, |at, b| { a.borrow_mut().write(at, b); true }, || true).unwrap();
    (s, a.into_inner(), shape)
}

/// Runs what waits, and says the longest single call.
fn run(s: &mut Store, a: &mut Areas) -> (u128, u32) {
    let want = s.commit();
    let (mut worst, mut writes) = (0, 0);
    while !s.is_kept(want).unwrap() {
        let t = Instant::now();
        let io = s.next();
        let mut us = t.elapsed().as_micros();
        if let Io::Write { at, bytes } = io {
            let bytes = bytes.to_vec();
            a.write(at, &bytes);
            writes += bytes.len() as u32 / BLOCK as u32;
        }
        let t = Instant::now();
        s.done(true);
        us = us.max(t.elapsed().as_micros());
        worst = worst.max(us);
    }
    (worst, writes)
}

fn us<T>(f: impl FnOnce() -> T) -> (T, u128) {
    let t = Instant::now();
    let r = f();
    (r, t.elapsed().as_micros())
}

/// Cameras that record side by side, the way the kernel asks for blocks: 128 at a time, in turn.
#[test]
fn big_cameras() {
    for (cameras, segment) in [(1u32, 65536), (2, 65536), (4, 65536), (4, 2560)] {
        let (mut s, mut a, shape) = big(1 << 28);
        let mut files: Vec<(u32, u32)> = (0..cameras).map(|c| (s.create(ROOT, format!("cam{c}-0").as_bytes(), FILE, 0).unwrap(), 0)).collect();
        let mut written = 0u64;
        let mut made = cameras;
        let mut log_blocks = 0u64;
        'full: loop {
            // one round: 2 MB from each camera
            for _ in 0..4 {
                for f in files.iter_mut() {
                    let mut left = 128;
                    while left > 0 {
                        match s.allocate(f.0, f.1, left) {
                            Ok((_, n)) => { f.1 += n; left -= n; written += n as u64 }
                            Err(_) => break 'full,
                        }
                    }
                }
            }
            for f in files.iter_mut() {
                s.grow(f.0, f.1 as u64 * 4096, 0);
                let m = s.moment();
                while s.written(f.0, m, f.1 as u64 * 4096, 0) == Err(Busy) {
                    log_blocks += run(&mut s, &mut a).1 as u64;
                }
                // a new file every 256 MB
                if f.1 >= segment {
                    match s.create(ROOT, format!("cam-{made}").as_bytes(), FILE, 0) {
                        Ok(id) => { *f = (id, 0); made += 1 }
                        Err(Busy) => {}
                        Err(_) => break 'full,
                    }
                }
            }
            log_blocks += run(&mut s, &mut a).1 as u64;
        }
        let (free, all) = s.room();
        println!("{cameras} cameras, files of {} MB, on 1 TB: no room after {} GB in {made} files; {} of {} GB are free, {} of {} pieces; {} MB of log and lists written", segment >> 8, written >> 18, free >> 18, all >> 18, s.free_pieces, shape.pieces(), log_blocks >> 8);
        assert!(segment < 65536 || free < all / 100);
    }
}

#[test]
#[ignore]
fn big_times() {
    let (mut s, mut a, shape) = big(1 << 28);
    println!("1 TB: {} files, {} pieces, list {} blocks, log {} blocks, files begin at block {}; a Node is {} bytes, a Piece {}; map {} MB", shape.files, shape.pieces(), shape.all(), shape.log_blocks(), shape.data(), size_of::<Node>(), size_of::<Piece>(), shape.blocks / 8 >> 20);
    // A file in many pieces.
    let f = s.create(ROOT, b"many", FILE, 0).unwrap();
    let n = 60000;
    let (_, t) = us(|| for i in 0..n { s.allocate(f, 2 * i, 1).unwrap(); });
    println!("a file in {n} pieces: making it took {} ms", t / 1000);
    let (_, t) = us(|| s.at(f, 2 * n - 2));
    println!("  at() of its last block: {t} us");
    let (_, t) = us(|| s.allocate(f, 2 * n, 1).unwrap());
    println!("  allocate() behind its end: {t} us");
    s.grow(f, 2 * n as u64 * 4096, 0);
    let m = s.moment();
    let mut worst = 0;
    let mut commit = 0;
    loop {
        let (r, t) = us(|| s.written(f, m, u64::MAX, 0));
        worst = worst.max(t);
        if r != Err(Busy) { break }
        commit = commit.max(run(&mut s, &mut a).0);
    }
    commit = commit.max(run(&mut s, &mut a).0);
    println!("  written(): {worst} us the longest call; next()/done() of its commits: {commit} us");
    // 30 files more with the longest names, to make commits and lists full
    let (_, t) = us(|| s.remove(f).unwrap());
    println!("  remove(): {t} us");
    let (w, _) = run(&mut s, &mut a);
    println!("  next()/done() of the commit that frees its {n} pieces: {w} us");

    // Everything there can be: 16383 files, 4 pieces each.
    let mut ids = vec![];
    while let Ok(id) = s.create(ROOT, format!("{:0255}", ids.len()).as_bytes(), FILE, 0) {
        ids.push(id);
        if ids.len() % 100 == 0 { run(&mut s, &mut a); }
    }
    for (k, id) in ids.iter().enumerate() {
        for i in 0..4 {
            if s.allocate(*id, i * 3, 2).is_err() { break }
        }
        s.grow(*id, 11 * 4096, 0);
        while s.written(*id, s.moment(), 11 * 4096, 0) == Err(Busy) { run(&mut s, &mut a); }
        if k % 100 == 0 { run(&mut s, &mut a); }
    }
    run(&mut s, &mut a);
    println!("{} files, {} pieces free", ids.len(), s.free_pieces);
    let (_, t) = us(|| s.too_long());
    println!("  too_long(): {t} us");
    let (_, t) = us(|| s.find(ROOT, format!("{:0255}", 9999).as_bytes()));
    println!("  find(): {t} us");
    // a commit that is a whole buffer
    let mut k = 0;
    while s.set_mode(ids[k % ids.len()], 0o600).is_ok() { k += 1 }
    let (w, blocks) = run(&mut s, &mut a);
    println!("  a commit of {blocks} blocks: {w} us the longest next()/done()");
    s.begin_all();
    let (mut worst, mut blocks) = (0, 0);
    while !s.is_clean() {
        let t = Instant::now();
        let io = s.next();
        if let Io::Write { at, bytes } = io {
            let b = bytes.to_vec();
            a.write(at, &b);
            blocks += b.len() / BLOCK;
        }
        s.done(true);
        worst = worst.max(t.elapsed().as_micros());
    }
    println!("  everything to the other area: {blocks} blocks, {worst} us the longest next()+done()");
    let (r, t) = us(|| Store::open(memory(shape), shape, |at, b: &mut [u8]| { b.copy_from_slice(&a.0[at as usize * BLOCK..][..b.len()]); true }));
    println!("  open(): {} ms", t / 1000);
    drop(r.unwrap());
    // rm -r: all of them go with one commit
    let (_, t) = us(|| for id in &ids[..2000] { s.remove(*id).unwrap(); });
    println!("  2000 files removed: {} us each", t / 2000);
    let (w, _) = run(&mut s, &mut a);
    println!("  next()/done() of the commit that frees their 8000 pieces: {w} us");

    // A disk that is all but full: one block is free, just behind where the look began.
    let look = s.look;
    s.free = shape.blocks - shape.data();
    s.mark(shape.data(), shape.blocks - shape.data(), true);
    s.mark(look - 300, 1, false);
    let g = s.create(ROOT, b"g", FILE, 0).unwrap();
    let (r, t) = us(|| s.allocate(g, 0, 1));
    println!("1 TB all but full: allocate() {r:?} took {t} us");
    let (r, t) = us(|| s.allocate(g, 5, 1));
    println!("1 TB full: allocate() {r:?} took {t} us");
}

/// One file of nearly a terabyte in one piece: what the start reads.
#[test]
#[ignore]
fn big_open() {
    let (mut s, mut a, shape) = big(1 << 28);
    let f = s.create(ROOT, b"one", FILE, 0).unwrap();
    let ((_, n), t) = us(|| s.allocate(f, 0, u32::MAX - 1).unwrap());
    println!("allocate() of {} GB at once: {} ms", n >> 18, t / 1000);
    s.grow(f, n as u64 * 4096, 0);
    s.written(f, s.moment(), u64::MAX, 0).unwrap();
    run(&mut s, &mut a);
    let (r, t) = us(|| Store::open(memory(shape), shape, |at, b: &mut [u8]| { b.copy_from_slice(&a.0[at as usize * BLOCK..][..b.len()]); true }));
    r.unwrap();
    println!("open() with one piece of {} GB: {} ms", n >> 18, t / 1000);
    s.remove(f).unwrap();
    println!("the commit that frees it: {} us the longest next()/done()", run(&mut s, &mut a).0);
}

/// The life of the app: cameras record side by side, a database grows slowly, the oldest recording goes when room is short.
#[test]
#[ignore]
fn big_years() {
    let (mut s, mut a, shape) = big(1 << 24); // 64 GB
    let cameras = 4;
    let mut files: Vec<(u32, u32)> = (0..cameras).map(|c| (s.create(ROOT, format!("c{c}").as_bytes(), FILE, 0).unwrap(), 0)).collect();
    let mut tables: Vec<(u32, u32)> = (0..40).map(|c| (s.create(ROOT, format!("t{c}").as_bytes(), FILE, 0).unwrap(), 0)).collect();
    let mut old = std::collections::VecDeque::new();
    let (mut made, mut written, mut worst, mut most, mut stuck) = (0, 0u64, 0, 0, 0);
    let mut worst_run = 0;
    let mut round = 0u64;
    while written < 400 << 18 && stuck < 3 {
        round += 1;
        let mut full = false;
        for _ in 0..4 {
            for f in files.iter_mut() {
                let mut left = 128;
                while left > 0 && !full {
                    let (r, t) = us(|| s.allocate(f.0, f.1, left));
                    worst = worst.max(t);
                    match r {
                        Ok((_, n)) => { f.1 += n; left -= n; written += n as u64 }
                        Err(_) => full = true,
                    }
                }
            }
        }
        // a table of the database gets a page or two
        let t = &mut tables[(round % 40) as usize];
        if let Ok((_, n)) = s.allocate(t.0, t.1, 2) { t.1 += n }
        for f in files.iter_mut().chain(tables.iter_mut()) {
            s.grow(f.0, f.1 as u64 * 4096, 0);
            let m = s.moment();
            while s.written(f.0, m, f.1 as u64 * 4096, 0) == Err(Busy) { run(&mut s, &mut a); }
        }
        for f in files.iter_mut() {
            if f.1 >= 65536 {
                old.push_back(f.0);
                made += 1;
                loop {
                    match s.create(ROOT, format!("v{made}").as_bytes(), FILE, 0) {
                        Ok(id) => { *f = (id, 0); break }
                        Err(Busy) => { run(&mut s, &mut a); }
                        Err(e) => panic!("{e:?}"),
                    }
                }
            }
        }
        while s.room().0 < 1 << 19 && let Some(id) = old.pop_front() {
            while s.remove(id) == Err(Busy) { run(&mut s, &mut a); }
            run(&mut s, &mut a);
        }
        worst_run = worst_run.max(run(&mut s, &mut a).0);
        most = most.max(shape.pieces() - s.free_pieces);
        stuck = if full { stuck + 1 } else { 0 };
    }
    s.check();
    println!("64 GB card, {} GB written through it: {}; at most {most} of {} pieces in use; the longest allocate() {worst} us, commit step {worst_run} us", written >> 18, if stuck > 0 { "NO ROOM though the oldest were removed" } else { "never full" }, shape.pieces());
}

#[test]
#[ignore]
fn big_sum() {
    let b = vec![7u8; 16 * BLOCK];
    let mut best = u128::MAX;
    for _ in 0..200 {
        let (x, t) = us(|| (0..16).map(|i| blocks::crc(0, &b[i * BLOCK + 4..(i + 1) * BLOCK])).fold(0u32, |a, b| a ^ b));
        std::hint::black_box(x);
        best = best.min(t);
    }
    println!("the sums of 16 blocks: {best} us");
}

/// One file that grows in memory, is written some time later, and is cut at any size in between; the power goes at
/// any moment. Afterwards it is what was kept at the start of some commit, and every block of it is there.
#[test]
fn grown_written_cut() {
    let rounds: u64 = std::env::var("ROUNDS").map_or(300, |r| r.parse().unwrap());
    let from: u64 = std::env::var("SEED").map_or(0, |r| r.parse().unwrap());
    for seed in from..from + rounds {
        let c = &mut Chance(seed ^ 0xfeed);
        let mut disk = Disk::new(SMALL.blocks);
        let mut s = make(&mut disk, SMALL, c.next());
        let f = s.create(ROOT, b"f", FILE, 0).unwrap();
        finish(&mut s, &mut disk);
        type State = (u64, Vec<u64>); // size, and what each block holds
        let (mut mem, mut kept): (State, State) = ((0, vec![]), (0, vec![]));
        let mut tag = 1;
        for _life in 0..8 {
            let mut states = vec![kept.clone()];
            let first = s.committed;
            let steps = |s: &mut Store, disk: &mut Disk, states: &mut Vec<State>, kept: &State, n: u64| {
                for _ in 0..n {
                    if s.work == Work::Idle && s.asked > s.committed {
                        states.push(kept.clone());
                    }
                    step(s, disk);
                }
            };
            for _ in 0..c.below(40) {
                match c.below(6) {
                    0 | 1 => {
                        let mut at = mem.1.len() as u32;
                        let end = at + 1 + c.below(6) as u32;
                        while at < end {
                            if let (Some(_), n) = s.at(f, at) {
                                // behind the end from before a cut of the power: tidied at the start, so never here
                                panic!("seed {seed}: {n} blocks behind the end");
                            }
                            let Ok((start, n)) = s.allocate(f, at, end - at) else { break };
                            for i in 0..n {
                                disk.write(start + i, &fill(tag, at + i));
                                mem.1.push(tag);
                            }
                            at += n;
                        }
                        mem.0 = (at as u64 * BLOCK as u64).saturating_sub(c.below(4000)).max(mem.0);
                        s.grow(f, mem.0, 0);
                    }
                    2 => {
                        disk.flush();
                        let m = s.moment();
                        while s.written(f, m, mem.0, 0) == Err(Busy) {
                            s.commit();
                            steps(&mut s, &mut disk, &mut states, &kept, 1);
                        }
                        kept = mem.clone();
                    }
                    3 => {
                        let size = c.below(mem.0 + 1);
                        match s.cut(f, size, 0) {
                            Ok(()) => {
                                tag += 1;
                                mem.0 = size;
                                mem.1.truncate(size.div_ceil(BLOCK as u64) as usize);
                                kept.0 = kept.0.min(size);
                                kept.1.truncate(kept.0.div_ceil(BLOCK as u64) as usize);
                            }
                            Err(Busy) => { s.commit(); }
                            Err(e) => panic!("seed {seed}: {e:?}"),
                        }
                    }
                    4 => { s.commit(); }
                    _ => {}
                }
                steps(&mut s, &mut disk, &mut states, &kept, c.below(4));
            }
            if c.below(2) == 0 {
                s.commit();
                steps(&mut s, &mut disk, &mut states, &kept, c.below(6));
                if s.work == Work::Idle && s.asked > s.committed {
                    states.push(kept.clone());
                }
                if let Io::Write { at, bytes } = s.next() {
                    disk.write(at, bytes);
                }
            }
            let done = (s.committed - first) as usize;
            disk.cut(c);
            s = open(&disk, SMALL).unwrap_or_else(|e| panic!("seed {seed}: {e:?}"));
            while let Some(id) = s.too_long() {
                let size = s.node(id).unwrap().size;
                while s.cut(id, size, 0) == Err(Busy) { finish(&mut s, &mut disk); }
            }
            finish(&mut s, &mut disk);
            s.check();
            let size = s.node(f).unwrap().size;
            let fits = |want: &State| {
                want.0 == size && (0..size.div_ceil(BLOCK as u64) as u32).all(|b| {
                    let mut got = [0; BLOCK];
                    s.at(f, b).0.is_some_and(|at| disk.read(at, &mut got) && got[..] == fill(want.1[b as usize], b)[..])
                })
            };
            let Some(which) = (done.min(states.len() - 1)..states.len()).find(|i| fits(&states[*i])) else {
                panic!("seed {seed}: the file has {size} bytes; kept were {:?}", states[done.min(states.len() - 1)..].iter().map(|s| s.0).collect::<Vec<_>>());
            };
            kept = states[which].clone();
            mem = kept.clone();
        }
    }
}

/// Records that are well formed and say anything at all, with good sums: the disk of somebody who means harm.
#[test]
fn records_that_mean_harm() {
    let c = &mut Chance(77);
    let (mut opened, mut refused) = (0, 0);
    let long = [b'x'; 256];
    for round in 0..6000 {
        let mut disk = Disk::new(SMALL.blocks);
        let mut s = make(&mut disk, SMALL, 7);
        for (i, name) in [b"a", b"b", b"c", b"d"].iter().enumerate() {
            s.create(ROOT, &name[..], if i == 2 { FOLDER } else { FILE }, 0).unwrap();
        }
        let n = 1 + c.below(5);
        let mut used = 300;
        for _ in 0..n {
            // mostly what could be, with numbers at the edges; now and then anything
            let wild = c.below(25) == 0;
            let id = if wild { [0, 3, 29, 30, 31, u32::MAX][c.below(6) as usize] } else { [1, 2, 4][c.below(3) as usize] };
            let parent = if wild { [1, 2, 30, u32::MAX][c.below(4) as usize] } else { [0, 3][c.below(2) as usize] };
            let mode = if wild { [0, 0o120000, 0o7777, c.next() as u16][c.below(4) as usize] } else { FILE };
            let name: &[u8] = if wild { [&b""[..], b".", b"..", b"a/b", &long[..]][c.below(5) as usize] } else { [&b"e"[..], b"f", &long[..255]][c.below(3) as usize] };
            let mut word = |c: &mut Chance| {
                used += 40;
                [0, 1, 2, 3, 30, used, used, used, 1 << 31, u32::MAX - 1, u32::MAX, c.next() as u32][c.below(12) as usize]
            };
            let size = |c: &mut Chance| [0, 1, 4095, 4096, 4097, 100000, LARGEST, LARGEST + 1, u64::MAX - 4096, u64::MAX, c.next()][c.below(11) as usize];
            let r = match c.below(9) {
                0..=2 => Record::Make { id, parent, mode, time: c.next(), name },
                3 => Record::Name { id, parent, name },
                4 => Record::Drop { id },
                5 | 6 if !wild => {
                    used += 40;
                    Record::Piece { id, at: [0, 5, 50, 1 << 20, u32::MAX - 30, u32::MAX - 31][c.below(6) as usize], start: used, count: [1, 2, 30][c.below(3) as usize] }
                }
                5 | 6 => Record::Piece { id, at: word(c), start: word(c), count: word(c) },
                7 => if c.below(2) == 0 { Record::Size { id, size: size(c), time: 0 } } else { Record::Cut { id, size: size(c), time: 0 } },
                _ => Record::Mode { id, mode },
            };
            assert!(put(s.m.buffers[0], &mut s.pending, &[r]));
        }
        finish(&mut s, &mut disk);
        let Ok(mut s) = open(&disk, SMALL) else { refused += 1; continue };
        opened += 1;
        s.check();
        // What the kernel does with it.
        let mut turns = 0;
        while let Some(id) = s.too_long() {
            let size = s.node(id).unwrap().size;
            if s.cut(id, size, 0) == Err(Busy) { finish(&mut s, &mut disk); }
            turns += 1;
            assert!(turns < 200, "round {round}: never done with files that are too long");
        }
        for id in all(&s) {
            let node = *s.node(id).unwrap();
            assert!(node.size <= LARGEST);
            let _ = (s.at(id, 0), s.at(id, u32::MAX), s.allocate(id, c.next() as u32, 3), s.cut(id, node.size / 2, 0), s.written(id, s.moment(), u64::MAX, 0), s.rename(id, ROOT, b"z"));
        }
        s.begin_all();
        while !s.is_clean() { step(&mut s, &mut disk); }
        s.check();
        open(&disk, SMALL).unwrap_or_else(|e| panic!("round {round}: what was read is not read again: {e:?}")).check();
    }
    println!("{opened} opened, {refused} refused");
    assert!(opened > 500 && refused > 500);
}
