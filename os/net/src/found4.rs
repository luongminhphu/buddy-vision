//! What the fourth look found, each of which failed then, at connections without a block, at both beginning at once and at signs of life.
use super::found::{seen, tcp};
use super::*;

/// Lets only b live for a while; the test plays the other side.
fn visit(w: &mut World, ns: u64) {
    for _ in 0..ns / (MS / 10) {
        w.shared.now.set(w.shared.now.get() + MS / 10);
        w.b.home.1.set(0);
        w.b.tick(false);
    }
}

/// A door at b's port 80 and a knock from (HERE, 4000) with number 1000: b's number in its answer.
fn knocked(w: &mut World) -> (usize, u32) {
    let (x0, _, _) = w.pair(9000); // they know each other's cards
    w.a.close(x0);
    w.run(SECOND);
    let door = w.b.open(false).unwrap();
    w.b.bind(door, (NOWHERE, 80)).unwrap();
    w.b.listen(door, 5).unwrap();
    let card = w.b.card_address();
    w.to_a.borrow_mut().clear();
    w.to_b.borrow_mut().push_back((0, tcp((HERE, 4000), (THERE, 80), 1000, 0, 2, &[], card)));
    visit(w, 5 * MS);
    let (seq, ack, flags, _) = w.to_a.borrow().iter().filter_map(|f| seen(&f.1)).next_back().expect("an answer");
    assert_eq!((ack, flags), (1001, 0x12));
    w.to_a.borrow_mut().clear();
    (door, seq)
}

/// "Both began at once" is now any SYN+ACK in SynReceived that has the right numbers, and it goes on to be taken in like
/// any segment. But its first number is the SYN's, not that of its first byte: `takes` skips one byte of the DATA for it.
/// So the first byte is lost, every other byte lies one place too early, and the last one comes twice when it is sent
/// again (RFC 9293 3.10.7.4: data of a segment with SYN begins at SEG.SEQ+1).
#[test]
fn both_began_and_one_says_something_with_it() {
    let mut w = world(41);
    let (door, seq) = knocked(&mut w);
    let card = w.b.card_address();
    w.to_b.borrow_mut().push_back((0, tcp((HERE, 4000), (THERE, 80), 1000, seq.wrapping_add(1), 0x12, b"ABCDE", card)));
    visit(&mut w, 100 * MS);
    // What was not acknowledged goes again, as any sender does it.
    let ack = w.to_a.borrow().iter().filter_map(|f| seen(&f.1)).map(|s| s.1).next_back().expect("an answer");
    let had = ack.wrapping_sub(1001) as usize;
    w.to_b.borrow_mut().push_back((0, tcp((HERE, 4000), (THERE, 80), 1001 + had as u32, seq.wrapping_add(1), 0x10, &b"ABCDE"[had.min(5)..], card)));
    visit(&mut w, 5 * MS);
    let y = w.b.accept(door).expect("it came in");
    let mut got = vec![];
    let _ = w.b.read(y, 100, false, |_, b| { got.extend_from_slice(b); true });
    assert_eq!(String::from_utf8_lossy(&got), "ABCDE", "the other said ABCDE with its SYN+ACK");
}

/// The same with a last word and no data: one is taken from nothing (`s.data.len() - skip`). With the checks that the trials
/// and a kernel built for trying have, that stops the machine; without them the last word is only thrown away.
#[test]
fn both_began_and_one_ends_with_it() {
    let mut w = world(42);
    let (door, seq) = knocked(&mut w);
    let card = w.b.card_address();
    w.to_b.borrow_mut().push_back((0, tcp((HERE, 4000), (THERE, 80), 1000, seq.wrapping_add(1), 0x13, &[], card)));
    visit(&mut w, 5 * MS);
    assert!(w.b.accept(door).is_some());
}

/// A home with few blocks.
struct Few(Rc<Shared>, Cell<u64>, Cell<usize>);
use std::cell::Cell;
use std::rc::Rc;

impl Home for Few {
    fn now(&self) -> u64 {
        self.0.now.get()
    }
    fn enough(&self) -> bool {
        self.1.set(self.1.get() + 1);
        self.1.get() > self.0.steps.get()
    }
    fn luck(&mut self) -> u64 {
        self.0.luck.next()
    }
    fn list<T>(&mut self, size: usize, make: impl FnMut(usize) -> T) -> &'static mut [T] {
        (0..size).map(make).collect::<Vec<_>>().leak()
    }
    fn block(&mut self) -> Option<&'static mut [u8]> {
        self.2.set(self.2.get().checked_sub(1)?);
        Some(vec![0x5a; BLOCK].leak())
    }
}

fn write_on<H: Home>(net: &mut Net<H, In, Out>, i: usize, done: &mut usize, all: usize, salt: usize) -> Result<(), isize> {
    while *done < all {
        match net.write(i, (all - *done).min(50_000), |at, b| {
            b.iter_mut().enumerate().for_each(|(k, b)| *b = byte(*done + at + k, salt));
            true
        }) {
            Ok(n) => *done += n,
            Err(AGAIN) => return Ok(()),
            Err(e) => return Err(e),
        }
    }
    Ok(())
}

/// Ok(true) at the end.
fn read_on<H: Home>(net: &mut Net<H, In, Out>, i: usize, done: &mut usize, salt: usize, most: usize) -> Result<bool, isize> {
    let mut left = most;
    while left > 0 {
        match net.read(i, left.min(30_000), false, |at, b| {
            b.iter().enumerate().for_each(|(k, b)| assert_eq!(*b, byte(*done + at + k, salt), "a wrong byte at {}", *done + at + k));
            true
        }) {
            Ok(0) => return Ok(true),
            Ok(n) => (*done, left) = (*done + n, left - n),
            Err(AGAIN) => return Ok(false),
            Err(e) => return Err(e),
        }
    }
    Ok(false)
}

/// No block in two hands, none lost.
fn blocks<H: Home>(net: &Net<H, In, Out>, all: usize, left: usize) {
    let mut seen: Vec<*mut u8> = net.blocks[..net.blocks_free].to_vec();
    seen.extend(net.slots.iter().filter(|s| s.tcp.is_some() && !s.block.is_null()).map(|s| s.block));
    let count = seen.len();
    seen.sort();
    seen.dedup();
    assert_eq!(seen.len(), count, "a block in two hands");
    assert_eq!(count, all - left, "blocks lost");
    for s in net.slots.iter() {
        assert!(s.block.is_null() || s.tcp.is_some() || s.queue.is_some(), "a free place with a block");
        assert!(!s.block.is_null() || !matches!(s.sort, Use::Inside | Use::Talk) || s.tcp.as_ref().is_some_and(|t| t.state == State::Closed) || s.state == State::SynSent, "{:?} {:?} without a block", s.sort, s.state);
    }
}

struct Talk {
    x: usize,
    y: Option<usize>,
    salt: usize,
    all: [usize; 2],  // what a, and what s has to say
    sent: [usize; 2],
    got: [usize; 2], // what s, and what a has read
    ended: [bool; 2], // s, a have read the end
    failed: bool,
    reads: [bool; 2], // s's and a's program read at all
    closed: [bool; 2], // a's, s's program let go
}

/// A machine with few blocks serves many who come and go: some read slowly, some not at all, some go away in the middle,
/// and time goes by in leaps. Whatever arrives is right, no end comes early, and no block is in two hands or lost.
#[test]
fn few_blocks_and_many_who_come() {
    let env = |name: &str, or: u64| std::env::var(name).map_or(or, |v| v.parse().unwrap());
    for seed in env("SEED", 1)..env("SEED", 1) + env("SEEDS", 6) {
        let few = 2 + seed as usize % 4;
        let mut w = world(seed * 31 + 5);
        let (to_s, from_s) = (w.to_b.clone(), w.to_a.clone());
        let mut s = Net::new(Few(w.shared.clone(), Cell::new(0), Cell::new(few)), In(w.shared.clone(), to_s.clone(), None), Out(w.shared.clone(), from_s.clone(), vec![0; FRAME], 256), [2, 0, 0, 0, 0, 9]);
        s.dhcp.place = Place { address: THERE, mask: MASK, router: Some(ROUTER) };
        s.moved();
        s.time.next = u64::MAX;
        w.b.dhcp.place = Place { address: NOWHERE, mask: MASK, router: None }; // b is not there
        w.b.moved();
        let door = s.open(false).unwrap();
        s.bind(door, (NOWHERE, 80)).unwrap();
        s.listen(door, 16).unwrap();
        let luck = w.shared.luck.clone();
        let r = |n: usize| (luck.next() % n.max(1) as u64) as usize;
        if seed % 2 == 0 {
            w.shared.bad.set(Bad { lose: 40, double: 60, late: 30, spoil: 0 });
        }
        w.shared.way.set(Way { long: 2 * MS, speed: 0, queue: 0 });
        let mut talks: Vec<Talk> = vec![];
        let mut salt = 0;
        for round in 0..env("ROUNDS", 30_000) {
            match r(40) {
                0 if talks.len() < 12 => {
                    let x = w.a.open(false).unwrap();
                    if w.a.connect(x, (THERE, 80)).is_ok() {
                        salt += 1;
                        talks.push(Talk { x, y: None, salt, all: [r(400_000), r(600_000)], sent: [0; 2], got: [0; 2], ended: [false; 2], failed: false, reads: [r(4) > 0, r(3) > 0], closed: [false; 2] });
                    } else {
                        w.a.close(x);
                    }
                }
                1 => {
                    // Somebody goes away, whatever is still on its way.
                    if let Some(t) = talks.iter_mut().nth(r(12)) {
                        let side = r(2);
                        if !t.closed[side] && (side == 0 || t.y.is_some()) {
                            t.closed[side] = true;
                            if side == 0 { w.a.close(t.x) } else { s.close(t.y.unwrap()) }
                        }
                    }
                }
                2 if r(30) == 0 => w.shared.now.set(w.shared.now.get() + r(100) as u64 * SECOND),
                _ => {}
            }
            while let Some(y) = s.accept(door) {
                let from = s.names(y).1;
                let t = talks.iter_mut().find(|t| !t.closed[0] && t.y.is_none() && w.a.names(t.x).0 == from);
                match t {
                    Some(t) => t.y = Some(y),
                    None => s.close(y), // its program is gone already
                }
            }
            for t in talks.iter_mut() {
                // a's program
                if !t.closed[0] && !t.failed && !w.a.connecting(t.x) {
                    let mut over = write_on(&mut w.a, t.x, &mut t.sent[0], t.all[0], t.salt).is_err();
                    if t.reads[1] && !over {
                        match read_on(&mut w.a, t.x, &mut t.got[1], t.salt + 1000, 20_000) {
                            Ok(true) if !t.ended[1] => {
                                assert!(t.closed[1] && t.got[1] == t.sent[1], "seed {seed}: the end came to a before all the rest: {} of {}, closed {}", t.got[1], t.sent[1], t.closed[1]);
                                t.ended[1] = true;
                            }
                            Ok(_) => {}
                            Err(_) => over = true,
                        }
                    }
                    t.failed |= over;
                    if t.sent[0] == t.all[0] && (t.ended[1] || !t.reads[1]) || over {
                        t.closed[0] = true;
                        w.a.close(t.x);
                    }
                }
                // s's program
                if let Some(y) = t.y.filter(|_| !t.closed[1]) {
                    let mut over = write_on(&mut s, y, &mut t.sent[1], t.all[1], t.salt + 1000).is_err();
                    if t.reads[0] && !over {
                        match read_on(&mut s, y, &mut t.got[0], t.salt, 20_000) {
                            Ok(true) if !t.ended[0] => {
                                assert!(t.closed[0] && t.got[0] == t.sent[0], "seed {seed}: the end came to s before all the rest: {} of {}, closed {}", t.got[0], t.sent[0], t.closed[0]);
                                t.ended[0] = true;
                            }
                            Ok(_) => {}
                            Err(_) => over = true,
                        }
                    }
                    if t.sent[1] == t.all[1] || over {
                        t.closed[1] = true;
                        s.close(y);
                    }
                }
            }
            talks.retain(|t| !(t.closed[0] && (t.closed[1] || t.y.is_none())));
            let now = w.shared.now.get();
            w.shared.now.set(now + MS / 2);
            for _ in 0..2 {
                w.a.home.1.set(0);
                w.a.tick(false);
                s.home.1.set(0);
                s.tick(false);
            }
            while s.news().is_some() {}
            while w.a.news().is_some() {}
            if round % 64 == 0 {
                s.audit();
                w.a.audit();
                blocks(&s, few, s.home.2.get());
            }
        }
        // All go, and after a while nothing is left.
        for t in talks.iter() {
            if !t.closed[0] { w.a.close(t.x) }
            if let Some(y) = t.y.filter(|_| !t.closed[1]) { s.close(y) }
        }
        for _ in 0..400_000 {
            w.shared.now.set(w.shared.now.get() + MS);
            w.a.home.1.set(0);
            w.a.tick(false);
            s.home.1.set(0);
            s.tick(false);
            while let Some(y) = s.accept(door) { s.close(y) }
        }
        s.audit();
        blocks(&s, few, s.home.2.get());
        assert_eq!((s.in_use().0, w.a.in_use().0), (1, 0), "seed {seed}: sockets that are left");
        assert_eq!(s.in_use().1, few - s.home.2.get(), "seed {seed}: blocks that are not free again");
    }
}

/// When blocks run out, one whose program is gone gives way "when it gets nowhere". But one that has nothing left to say
/// except its last word counts as stuck from the first moment (`rest == 0`: LAST_WAIT is less than half of LAST_WORDS),
/// also while that last word is still on its way or has to go again. It is thrown away without a word: the other, who
/// only reads, never hears the end and never a refusal. Linux sends the FIN again, and says RST when it gives up an
/// orphan for want of memory (tcp_out_of_resources).
#[test]
fn the_last_word_gives_way() {
    let mut w = world(43);
    let (to_s, from_s) = (w.to_b.clone(), w.to_a.clone());
    let mut s = Net::new(Few(w.shared.clone(), Cell::new(0), Cell::new(1)), In(w.shared.clone(), to_s.clone(), None), Out(w.shared.clone(), from_s.clone(), vec![0; FRAME], 256), [2, 0, 0, 0, 0, 9]);
    s.dhcp.place = Place { address: THERE, mask: MASK, router: Some(ROUTER) };
    s.moved();
    s.time.next = u64::MAX;
    w.b.dhcp.place = Place { address: NOWHERE, mask: MASK, router: None }; // b is not there
    w.b.moved();
    let door = s.open(false).unwrap();
    s.bind(door, (NOWHERE, 80)).unwrap();
    s.listen(door, 16).unwrap();
    let go = |w: &mut World, s: &mut Net<Few, In, Out>, ns: u64| {
        for _ in 0..ns / (MS / 2) {
            w.shared.now.set(w.shared.now.get() + MS / 2);
            w.a.home.1.set(0);
            w.a.tick(false);
            s.home.1.set(0);
            s.tick(false);
        }
    };
    let x = w.a.open(false).unwrap();
    w.a.connect(x, (THERE, 80)).unwrap();
    go(&mut w, &mut s, 2 * SECOND);
    let y = s.accept(door).expect("the first came in");
    assert_eq!(s.write(y, 100, |_, _| true), Ok(100));
    go(&mut w, &mut s, SECOND);
    assert_eq!(w.a.read(x, 1000, false, |_, _| true), Ok(100));
    // The program at s is done. Its last word is lost on the way, once.
    s.close(y);
    let lost = from_s.borrow().iter().filter(|f| seen(&f.1).is_some_and(|t| t.2 & 1 != 0)).count();
    assert_eq!(lost, 1, "the last word");
    from_s.borrow_mut().clear();
    // Somebody else comes.
    let x2 = w.a.open(false).unwrap();
    w.a.connect(x2, (THERE, 80)).unwrap();
    go(&mut w, &mut s, 5 * SECOND); // the last word goes again first, and then there is room
    assert!(s.accept(door).is_some(), "the second came in");
    go(&mut w, &mut s, 300 * SECOND);
    assert_ne!(w.a.read(x, 1000, false, |_, _| true), Err(AGAIN), "five minutes later the reader has heard neither the end nor a refusal");
}

/// The other has no room for more than two minutes (a program that does not read: a player on pause), and is asked
/// now and then whether that is still so. The questions are up to 60 s apart (MOST_WAIT), and SILENCE is 120 s since the
/// last accepted answer: when ONE question or its answer is lost, the connection is broken off with TIMED_OUT, though the
/// other is there and answers every question that reaches it. Linux asks 15 times in vain first (tcp_retries2).
#[test]
fn no_room_and_one_question_lost() {
    for lose in [false, true] {
        let mut w = world(44);
        w.shared.way.set(Way { long: 5 * MS, speed: 0, queue: 0 });
        let (x, y, _) = w.pair(80);
        let mut sent = 0;
        give(&mut w.a, x, &mut sent, 1_000_000, 0, 70_000);
        w.run(SECOND);
        give(&mut w.a, x, &mut sent, 1_000_000, 0, 70_000);
        assert_eq!(sent, 2 * HALF, "one half waits at b, one at a");
        let (begin, mut lost) = (w.shared.now.get(), 0);
        while w.shared.now.get() < begin + 900 * SECOND {
            w.step(SECOND);
            if lose && lost == 0 && w.shared.now.get() > begin + 300 * SECOND {
                lost = w.to_b.borrow().iter().filter(|f| seen(&f.1).is_some()).count();
                w.to_b.borrow_mut().retain(|f| seen(&f.1).is_none());
                if lost > 0 {
                    w.shared.way.set(Way { long: 6 * MS, speed: 0, queue: 0 }); // and the way is not always the same
                }
            }
        }
        assert_eq!(lost, lose as usize);
        assert!(w.a.talks(x) && w.a.error(x) == 0, "b has had no room for 15 minutes and answered every question that reached it; {lost} was lost, and a gave up: {}", w.a.error(x));
        // And when b reads, all of it arrives.
        let mut got = 0;
        w.until(100 * SECOND, |w| {
            give(&mut w.a, x, &mut sent, 1_000_000, 0, 70_000);
            get(&mut w.b, y, &mut got, 0, 100_000);
            got == 1_000_000
        });
    }
}

/// The list of packets on their way is full, the way gets narrow, packets are lost, doubled and late, and the program
/// ends: cutting and joining in every mix.
#[test]
fn full_list_narrow_way_bad_wire() {
    use smoltcp::wire::checksum;
    let env = |name: &str, or: u64| std::env::var(name).map_or(or, |v| v.parse().unwrap());
    for seed in env("SEED", 1)..env("SEED", 1) + env("SEEDS", 20) {
        let mut w = world(seed * 131 + 7);
        w.shared.way.set(Way { long: (1 + seed % 4 * 5) * MS, speed: 0, queue: 0 });
        let (x, y, _) = w.pair(80);
        w.a.set_nodelay(x, true);
        let (mut sent, mut got) = (0, 0);
        while got < 1_000_000 {
            give(&mut w.a, x, &mut sent, 1_000_000, 0, 60_000);
            get(&mut w.b, y, &mut got, 0, 60_000);
            w.step(SECOND);
        }
        w.run(SECOND);
        let wide = [576, 620, 1000][seed as usize % 3];
        // The router throws away what is too large, and says so.
        let card = w.a.card_address();
        let narrow = |w: &mut World| {
            let large = w.to_b.borrow().iter().find(|f| f.1.len() > 14 + wide).map(|f| f.1.clone());
            w.to_b.borrow_mut().retain(|f| f.1.len() <= 14 + wide);
            if let Some(quoted) = large {
                let mut f = card.to_vec();
                f.extend([2, 0, 0, 0, 0, 77, 8, 0]);
                f.extend(udp::ip_head(ROUTER, HERE, 1, 20 + 8 + 28, 0, 0, 64));
                let mut icmp = vec![3, 4, 0, 0, 0, 0, (wide >> 8) as u8, wide as u8];
                icmp.extend(&quoted[14..42]);
                let s = !checksum::data(&icmp);
                icmp[2..4].copy_from_slice(&s.to_be_bytes());
                f.extend(icmp);
                w.to_a.borrow_mut().push_front((0, f));
            }
        };
        let piece = [600, 1400, 700, 1448][seed as usize / 3 % 4];
        let piece = if piece > wide { piece } else { 1448 };
        for _ in 0..256 + seed % 3 * 50 {
            let Ok(n) = w.a.write(x, piece, |at, b| { b.iter_mut().enumerate().for_each(|(k, b)| *b = byte(sent + at + k, 0)); true }) else { break };
            sent += n;
            // Some arrive all the same, so that the other tells of pieces behind gaps.
            let luck = w.shared.luck.clone();
            w.to_b.borrow_mut().retain(|f| f.1.len() <= 14 + wide || luck.one_in(3));
        }
        w.shared.bad.set([Bad::default(), Bad { lose: 10, double: 10, late: 5, spoil: 0 }, Bad { lose: 4, double: 0, late: 3, spoil: 0 }][seed as usize % 3]);
        w.run((seed % 5) * 20 * MS);
        narrow(&mut w);
        let mut all = sent;
        let (since, mut closed, mut end) = (w.shared.now.get(), false, false);
        while !end && w.shared.now.get() - since < 300 * SECOND {
            w.step(SECOND);
            narrow(&mut w);
            w.a.audit();
            if !closed && seed % 2 == 0 && sent < all + 300_000 {
                give(&mut w.a, x, &mut sent, all + 300_000, 0, 5_000);
            } else if !closed {
                all = sent;
                closed = true;
                w.a.shut(x, false, true).unwrap();
            }
            end = get(&mut w.b, y, &mut got, 0, 60_000);
            assert!(!end || closed && got == all, "seed {seed}: the end came at {got} of {all}");
        }
        assert!(end, "seed {seed}: after five minutes {got} of {all} has arrived, and no end: {:?}", w.a);
    }
}

/// "Whoever never comes in costs no more than his place": but the block is handed out before the segment is judged
/// (`comes_in` looks at the ACK number only). One who has seen our answer, and so knows the number, says ACK with a
/// sequence number far outside the window: that is challenged, the knock stays a knock, and keeps the block for as long
/// as it may knock (two minutes), 192 of them at a door whatever its backlog is. A Pi with 1 GB has 124 blocks: one
/// machine takes them all with three packets a second, and then no program here can connect to anyone and nobody honest
/// comes in (what `found2::knocks_take_all_the_blocks` was about, by another way).
#[test]
fn a_knock_with_a_block() {
    let all = (1usize << 30) / 16 / BLOCK;
    let mut w = world(45);
    let (to_s, from_s) = (w.to_b.clone(), w.to_a.clone());
    let mut s = Net::new(Few(w.shared.clone(), Cell::new(0), Cell::new(all)), In(w.shared.clone(), to_s.clone(), None), Out(w.shared.clone(), from_s.clone(), vec![0; FRAME], 256), [2, 0, 0, 0, 0, 9]);
    s.dhcp.place = Place { address: THERE, mask: MASK, router: Some(ROUTER) };
    s.moved();
    s.time.next = u64::MAX;
    w.b.dhcp.place = Place { address: NOWHERE, mask: MASK, router: None }; // b is not there
    w.b.moved();
    let door = s.open(false).unwrap();
    s.bind(door, (NOWHERE, 80)).unwrap();
    s.listen(door, 8).unwrap();
    // They get to know each other's cards.
    let x = w.a.open(false).unwrap();
    w.a.connect(x, (THERE, 80)).unwrap();
    for _ in 0..30_000 {
        w.shared.now.set(w.shared.now.get() + MS);
        w.a.home.1.set(0);
        w.a.tick(false);
        s.home.1.set(0);
        s.tick(false);
        if let Some(y) = s.accept(door) {
            s.close(y);
            w.a.close(x);
        }
    }
    assert_eq!((s.in_use().0, all - s.home.2.get() - s.in_use().1), (1, 0), "only the door is left, and no block is in use");
    // From here on a is played by the test.
    let card = s.card_address();
    // a answers only when it is asked for its card.
    let mut visit = |s: &mut Net<Few, In, Out>, ns: u64| {
        let mut answers = vec![];
        for _ in 0..ns / MS {
            w.shared.now.set(w.shared.now.get() + MS);
            s.home.1.set(0);
            s.tick(false);
            answers.extend(from_s.borrow().iter().filter_map(|f| seen(&f.1)));
            from_s.borrow_mut().retain(|f| seen(&f.1).is_none());
            w.a.home.1.set(0);
            w.a.tick(false);
        }
        answers
    };
    let mut refused = vec![];
    for n in 0..600u32 {
        let me = (HERE, 2000 + n as u16);
        to_s.borrow_mut().push_back((0, tcp(me, (THERE, 80), 1000, 0, 2, &[], card)));
        let answer = visit(&mut s, 250 * MS).into_iter().find(|a| a.2 == 0x12);
        if let Some((seq, ..)) = answer {
            to_s.borrow_mut().push_back((0, tcp(me, (THERE, 80), 1001u32.wrapping_add(0x4000_0000), seq.wrapping_add(1), 0x10, &[], card)));
        }
        visit(&mut s, 250 * MS);
        assert!(s.accept(door).is_none(), "none of them comes in");
        if n % 20 == 19 {
            let x = s.open(false).unwrap();
            refused.push(s.connect(x, (HERE, 554)).is_err());
            s.close(x);
        }
    }
    s.audit();
    let held = s.slots.iter().filter(|x| x.sort == Use::Knock && !x.block.is_null()).count();
    assert!(!refused.iter().any(|r| *r), "{all} blocks; {held} are held by those who only knock, and of 30 tries to connect to a camera {} found no room", refused.iter().filter(|r| **r).count());
}

/// One that only knocks, one that only waits for strays, and one that has come in get every kind of segment with numbers
/// that are right, almost right and wrong, while blocks are short. The lists stay right, and in the end nothing is left.
#[test]
fn every_kind_of_segment() {
    let env = |name: &str, or: u64| std::env::var(name).map_or(or, |v| v.parse().unwrap());
    for seed in env("SEED", 1)..env("SEED", 1) + env("SEEDS", 4) {
        let few = [1, 2, 3, 8, 30][seed as usize % 5];
        let mut w = world(seed * 17 + 3);
        let (to_s, from_s) = (w.to_b.clone(), w.to_a.clone());
        let mut s = Net::new(Few(w.shared.clone(), Cell::new(0), Cell::new(few)), In(w.shared.clone(), to_s.clone(), None), Out(w.shared.clone(), from_s.clone(), vec![0; FRAME], 256), [2, 0, 0, 0, 0, 9]);
        s.dhcp.place = Place { address: THERE, mask: MASK, router: Some(ROUTER) };
        s.moved();
        s.time.next = u64::MAX;
        w.b.dhcp.place = Place { address: NOWHERE, mask: MASK, router: None };
        w.b.moved();
        let door = s.open(false).unwrap();
        s.bind(door, (NOWHERE, 80)).unwrap();
        s.listen(door, 4).unwrap();
        let card = s.card_address();
        let luck = w.shared.luck.clone();
        let r = |n: u64| luck.next() % n.max(1);
        // By port: our next number, theirs, and the socket at s when it came in.
        let mut ports: Vec<(u16, u32, Option<u32>, Option<usize>)> = vec![];
        let mut port = 3000;
        for round in 0..env("ROUNDS", 150_000) {
            w.shared.now.set(w.shared.now.get() + [MS / 10, MS, 50 * MS, 3 * SECOND][(r(40) / 13) as usize % 4]);
            s.home.1.set(0);
            s.tick(false);
            // What s says: its numbers, by port.
            for f in from_s.borrow().iter() {
                if let Some((seq, _, flags, size)) = seen(&f.1) {
                    let to = u16::from_be_bytes([f.1[36], f.1[37]]);
                    if let Some(p) = ports.iter_mut().find(|p| p.0 == to) {
                        p.2 = Some(seq.wrapping_add(size as u32 + (flags & 3 != 0) as u32));
                    }
                }
            }
            from_s.borrow_mut().retain(|f| seen(&f.1).is_none());
            w.a.home.1.set(0);
            w.a.tick(false); // says only what its card is
            w.to_b.borrow_mut().retain(|f| seen(&f.1).is_none());
            while let Some(y) = s.accept(door) {
                let from = s.names(y).1.1;
                ports.iter_mut().find(|p| p.0 == from).unwrap().3 = Some(y);
            }
            match r(12) {
                0 if ports.len() < 10 => {
                    port += 1;
                    ports.push((port, 1001, None, None));
                    to_s.borrow_mut().push_back((0, tcp((HERE, port), (THERE, 80), 1000, 0, 2, &[], card)));
                }
                1 => {
                    // The program at s does something with one that came in.
                    let n = r(ports.len() as u64) as usize;
                    if let Some(y) = ports.get(n).and_then(|p| p.3) {
                        match r(6) {
                            0 => { s.close(y); ports[n].3 = None; }
                            1 => { s.abort(y); ports[n].3 = None; }
                            2 => { let _ = s.shut(y, r(2) == 0, true); }
                            3 => { let _ = s.write(y, r(3000) as usize, |_, _| true); }
                            _ => { let _ = s.read(y, r(3000) as usize, false, |_, _| true); }
                        }
                    }
                }
                2 if r(8) == 0 => {
                    let n = r(ports.len() as u64) as usize;
                    if n < ports.len() && ports[n].3.is_none() {
                        ports.swap_remove(n);
                    }
                }
                _ => {
                    let n = r(ports.len() as u64) as usize;
                    if let Some(p) = ports.get_mut(n) {
                        let off = |x: u32| x.wrapping_add([0, 0, 0, 0, 0, 0, 0, 0, 0, 1, u32::MAX, 2, 100, HALF as u32, (HALF as u32).wrapping_neg(), 0x4000_0000, 0x8000_0000][r(17) as usize]);
                        let flags = [0x10, 0x10, 0x10, 0x18, 0x11, 0x11, 0x12, 0x02, 0x04, 0x14, 0x13, 0x00, 0x01, r(64) as u8][r(14) as usize];
                        let data = vec![7; [0, 0, 1, 100, 1400][r(5) as usize]];
                        let (seq, ack) = (off(p.1), off(p.2.unwrap_or(0)));
                        to_s.borrow_mut().push_back((0, tcp((HERE, p.0), (THERE, 80), seq, ack, flags, &data, card)));
                        if seq == p.1 && r(3) > 0 {
                            p.1 = p.1.wrapping_add(data.len() as u32 + (flags & 1) as u32); // it goes on, or says it again
                        }
                    }
                }
            }
            if round % 16 == 0 {
                s.audit();
                blocks(&s, few, s.home.2.get());
            }
        }
        for p in ports.iter() {
            if let Some(y) = p.3 { s.close(y) }
        }
        for _ in 0..400 {
            w.shared.now.set(w.shared.now.get() + SECOND);
            s.home.1.set(0);
            s.tick(false);
            from_s.borrow_mut().clear();
            while let Some(y) = s.accept(door) { s.close(y) }
        }
        s.audit();
        blocks(&s, few, s.home.2.get());
        assert_eq!((s.in_use().0, s.in_use().1), (1, few - s.home.2.get()), "seed {seed}: what is left");
    }
}
