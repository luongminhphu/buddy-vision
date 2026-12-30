//! Two machines and what stands around them, on a wire that loses, doubles, delays and spoils what goes over it. The time
//! is made up too, so an hour takes a moment.
use super::*;
use smoltcp::wire::{ArpOperation, ArpPacket, ArpRepr, DhcpMessageType as Say, DhcpPacket, DhcpRepr, EthernetAddress};
use std::cell::{Cell, RefCell};
use std::collections::VecDeque;
use std::rc::Rc;

const MS: u64 = 1_000_000;
const MASK: Ipv4Address = Ipv4Address::new(255, 255, 255, 0);
const ROUTER: Ipv4Address = Ipv4Address::new(10, 0, 0, 1);
const HERE: Ipv4Address = Ipv4Address::new(10, 0, 0, 2);
const THERE: Ipv4Address = Ipv4Address::new(10, 0, 0, 3);

#[derive(Clone)]
struct Luck(Rc<Cell<u64>>);

impl Luck {
    fn next(&self) -> u64 {
        self.0.set(self.0.get().wrapping_mul(0x5851_f42d_4c95_7f2d).wrapping_add(0x1405_7b7e_f767_814f));
        let x = self.0.get();
        (x ^ x >> 29).wrapping_mul(0x9e37_79b9_7f4a_7c15) >> 3
    }

    fn one_in(&self, n: u64) -> bool {
        n > 0 && self.next().is_multiple_of(n)
    }
}

/// What may go wrong on the wire, each once in so many frames.
#[derive(Clone, Copy, Default)]
struct Bad {
    lose: u64,
    double: u64,
    late: u64,
    spoil: u64,
}

/// How long the wire is, and what it takes. A router that has more waiting than for so long throws it away.
#[derive(Clone, Copy)]
struct Way {
    long: u64,
    speed: u64, // bytes a second; 0 is no limit
    queue: u64,
}

struct Shared {
    strips: Cell<u32>, // the kinds of TCP options (as bits) that something on the way takes out
    way: Cell<Way>,
    now: Cell<u64>,
    steps: Cell<u64>, // `enough` says so after this many questions
    luck: Luck,
    bad: Cell<Bad>,
    made: Cell<usize>, // blocks handed out
}

type Frames = Rc<RefCell<VecDeque<(u64, Vec<u8>)>>>;

struct Here(Rc<Shared>, Cell<u64>);

impl Home for Here {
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
        self.0.made.set(self.0.made.get() + 1);
        Some(vec![0xa5; BLOCK].leak())
    }
}

struct In(Rc<Shared>, Frames, Option<Vec<u8>>);
struct Out(Rc<Shared>, Frames, Vec<u8>, usize);

impl Coming for In {
    fn frame(&mut self) -> Option<&[u8]> {
        if self.2.is_none() && self.1.borrow().front().is_some_and(|f| f.0 <= self.0.now.get()) {
            self.2 = self.1.borrow_mut().pop_front().map(|f| f.1);
        }
        self.2.as_deref()
    }
    fn seen(&mut self) {
        self.2 = None;
    }
}

/// Makes nothing of those options, as an old machine or a careless router would.
fn strip(f: &mut [u8], kinds: u32) {
    if kinds == 0 || f[12..14] != [8, 0] || f[23] != 6 {
        return;
    }
    let (end, mut at) = (34 + (f[46] >> 4) as usize * 4, 54);
    while at < end && f[at] != 0 {
        let size = if f[at] == 1 { 1 } else { f[at + 1] as usize };
        if kinds >> f[at] & 1 != 0 {
            f[at..at + size].fill(1);
        }
        at += size;
    }
    let (size, sum) = (u16::from_be_bytes([f[16], f[17]]) as usize + 14, |b: &[u8]| smoltcp::wire::checksum::data(b));
    f[50..52].fill(0);
    let s = !smoltcp::wire::checksum::combine(&[6, size as u16 - 34, sum(&f[26..34]), sum(&f[34..size])]);
    f[50..52].copy_from_slice(&s.to_be_bytes());
}

fn put(shared: &Shared, to: &Frames, frame: &[u8]) {
    let (bad, luck, mut to) = (shared.bad.get(), &shared.luck, to.borrow_mut());
    if luck.one_in(bad.lose) {
        return;
    }
    let mut frame = frame.to_vec();
    strip(&mut frame, shared.strips.get());
    if luck.one_in(bad.spoil) {
        let at = luck.next() as usize % frame.len();
        frame[at] ^= 1 << (luck.next() % 8);
    }
    for _ in 0..if luck.one_in(bad.double) { 2 } else { 1 } {
        let (now, way) = (shared.now.get(), shared.way.get());
        let mut waits = 0;
        if way.speed > 0 {
            let free = to.back().map_or(0, |f| f.0.saturating_sub(way.long));
            waits = free.saturating_sub(now) + frame.len() as u64 * SECOND / way.speed;
            if waits > way.queue {
                continue;
            }
        }
        let at = now + waits + way.long + if luck.one_in(bad.late) { luck.next() % (3 * MS) } else { 0 };
        let i = to.partition_point(|f| f.0 <= at);
        to.insert(i, (at, frame.clone()));
    }
}

impl Going for Out {
    fn room(&mut self) -> Option<&mut [u8]> {
        (self.1.borrow().len() < self.3).then_some(&mut self.2[..])
    }
    fn send(&mut self, size: usize) {
        put(&self.0, &self.1, &self.2[..size]);
    }
}

type Machine = Net<Here, In, Out>;

struct World {
    shared: Rc<Shared>,
    a: Machine,
    b: Machine,
    to_a: Frames,
    to_b: Frames,
}

fn world(seed: u64) -> World {
    let shared = Rc::new(Shared { strips: Cell::new(0), way: Cell::new(Way { long: MS / 10, speed: 0, queue: 0 }), now: Cell::new(5 * SECOND), steps: Cell::new(1000), luck: Luck(Rc::new(Cell::new(seed))), bad: Cell::default(), made: Cell::new(0) });
    let (to_a, to_b) = (Frames::default(), Frames::default());
    let make = |from: &Frames, to: &Frames, n: u8| {
        Net::new(Here(shared.clone(), Cell::new(0)), In(shared.clone(), from.clone(), None), Out(shared.clone(), to.clone(), vec![0; FRAME], 256), [2, 0, 0, 0, 0, n])
    };
    let (mut a, mut b) = (make(&to_a, &to_b, 2), make(&to_b, &to_a, 3));
    for (net, address) in [(&mut a, HERE), (&mut b, THERE)] {
        net.dhcp.place = Place { address, mask: MASK, router: Some(ROUTER) };
        net.moved();
        net.time.next = u64::MAX;
    }
    World { shared, a, b, to_a, to_b }
}

impl World {
    /// Goes on to the next moment at which something happens, at most so far.
    fn step(&mut self, most: u64) {
        let arrives = [&self.to_a, &self.to_b].map(|f| f.borrow().front().map_or(u64::MAX, |f| f.0));
        let next = self.a.until().min(self.b.until()).min(arrives[0]).min(arrives[1]);
        let now = self.shared.now.get();
        self.shared.now.set(next.clamp(now + 1000, now + most.max(1000)));
        for net in [&mut self.a, &mut self.b] {
            net.home.1.set(0);
            net.tick(false);
        }
    }

    fn run(&mut self, ns: u64) {
        let end = self.shared.now.get() + ns;
        while self.shared.now.get() < end {
            self.step(end - self.shared.now.get());
        }
    }

    /// Runs until that is so, and says how long it took.
    fn until(&mut self, ns: u64, mut so: impl FnMut(&mut Self) -> bool) -> u64 {
        let since = self.shared.now.get();
        while !so(self) {
            assert!(self.shared.now.get() - since < ns, "it did not happen: {:?} {:?}", self.a, self.b);
            self.step(SECOND);
        }
        self.shared.now.get() - since
    }

    /// Both ends of a connection from a to b.
    fn pair(&mut self, port: u16) -> (usize, usize, usize) {
        let door = self.b.open(false).unwrap();
        self.b.bind(door, (NOWHERE, port)).unwrap();
        self.b.listen(door, 5).unwrap();
        let x = self.a.open(false).unwrap();
        self.a.connect(x, (THERE, port)).unwrap();
        let mut y = None;
        self.until(200 * SECOND, |w| {
            y = y.or_else(|| w.b.accept(door));
            y.is_some() && w.a.ready(x) & 4 != 0
        });
        (x, y.unwrap(), door)
    }

    fn audit(&self) {
        self.a.audit();
        self.b.audit();
    }
}

fn byte(at: usize, salt: usize) -> u8 {
    ((at * 31 + salt) ^ (at >> 8) ^ (at >> 16)) as u8
}

/// Writes what comes next of a long row of bytes; true when all of it is on its way.
fn give(net: &mut Machine, i: usize, done: &mut usize, all: usize, salt: usize, piece: usize) -> bool {
    while *done < all {
        match net.write(i, piece.min(all - *done), |at, b| {
            b.iter_mut().enumerate().for_each(|(k, b)| *b = byte(*done + at + k, salt));
            true
        }) {
            Ok(n) => *done += n,
            Err(AGAIN) => return false,
            Err(e) => panic!("writing: {e}"),
        }
    }
    true
}

/// Reads on, and looks at every byte. True at the end.
fn get(net: &mut Machine, i: usize, done: &mut usize, salt: usize, piece: usize) -> bool {
    loop {
        match net.read(i, piece, false, |at, b| {
            b.iter().enumerate().for_each(|(k, b)| assert_eq!(*b, byte(*done + at + k, salt), "at {}", *done + at + k));
            true
        }) {
            Ok(0) => return true,
            Ok(n) => *done += n,
            Err(AGAIN) => return false,
            Err(e) => panic!("reading: {e}"),
        }
    }
}

#[test]
fn everything_arrives() {
    let bads = [
        Bad::default(),
        Bad { lose: 50, ..Bad::default() },
        Bad { double: 20, late: 10, ..Bad::default() },
        Bad { lose: 100, double: 50, late: 30, spoil: 100 },
        Bad { lose: 7, double: 7, late: 7, spoil: 20 },
    ];
    for seed in 0..40 {
        let bad = bads[seed as usize % bads.len()];
        let mut w = world(seed * 7919 + 1);
        w.shared.bad.set(bad);
        if seed % 3 == 1 {
            w.shared.steps.set(20); // little is done in each visit
        }
        let (x, y, door) = w.pair(80);
        let all = if bad.lose == 7 { 100_000 } else { 3_000_000 };
        let (mut sent, mut got) = ([0; 2], [0; 2]);
        let mut shut = [false; 2];
        let took = w.until(3000 * SECOND, |w| {
            for (n, (net, i)) in [(&mut w.a, x), (&mut w.b, y)].into_iter().enumerate() {
                if give(net, i, &mut sent[n], all, n, 70_000) && !shut[n] {
                    net.shut(i, false, true).unwrap();
                    shut[n] = true;
                }
                assert!(!get(net, i, &mut got[n], 1 - n, 10_000) || got[n] == all, "the end came before all the rest");
            }
            got == [all; 2]
        });
        w.until(100 * SECOND, |w| w.a.read(x, 1, false, |_, _| true) == Ok(0) && w.b.read(y, 1, false, |_, _| true) == Ok(0));
        w.audit();
        w.a.close(x);
        w.b.close(y);
        w.b.close(door);
        w.run(80 * SECOND);
        w.audit();
        assert_eq!((w.a.in_use(), w.b.in_use()), ((0, 1), (0, 1)), "seed {seed}");
        if seed < 5 {
            println!("{bad} {} MB each way in {} ms", all as f64 / 1e6, took / MS, bad = ["nothing wrong:", "some lost:", "doubled, late:", "all of it:", "a bad wire:"][seed as usize]);
        }
    }
}

/// Others that cannot do all we can: small windows, no times, no word of what arrived out of order, small packets.
#[test]
fn old_machines() {
    for kinds in 0..16u32 {
        let strips = [2, 3, 4, 8].iter().enumerate().fold(0, |s, (i, kind)| s | (kinds >> i & 1) << kind);
        for lose in [0, 30] {
            let mut w = world(kinds as u64 * 3 + 1);
            w.shared.strips.set(strips | (strips >> 4 & 1) << 5);
            w.shared.bad.set(Bad { lose, double: lose, late: lose, ..Bad::default() });
            w.shared.way.set(Way { long: 5 * MS, speed: 0, queue: 0 });
            let (x, y, _) = w.pair(80);
            let (mut sent, mut got) = ([0; 2], [0; 2]);
            let took = w.until(100 * SECOND, |w| {
                for (n, (net, i)) in [(&mut w.a, x), (&mut w.b, y)].into_iter().enumerate() {
                    give(net, i, &mut sent[n], 500_000, n, 70_000);
                    get(net, i, &mut got[n], 1 - n, 10_000);
                }
                got == [500_000; 2]
            });
            println!("without {:?}, one lost in {lose}: 0.5 MB each way in {} ms", ["sizes", "large windows", "gaps", "times"].iter().enumerate().filter(|(i, _)| kinds >> i & 1 != 0).map(|x| x.1).collect::<Vec<_>>(), took / MS);
            assert!(took < if lose == 0 { SECOND } else { 20 * SECOND });
        }
    }
}

#[test]
fn nobody_there() {
    let mut w = world(3);
    let x = w.a.open(false).unwrap();
    w.a.connect(x, (THERE, 81)).unwrap();
    assert!(w.a.connecting(x) && w.a.ready(x) == 0);
    let took = w.until(SECOND, |w| w.a.ready(x) != 0);
    assert!(took < 5 * MS, "{took}");
    assert_eq!(w.a.ready(x), 0x201d);
    assert_eq!((w.a.error(x), w.a.error(x)), (REFUSED, 0));
    assert_eq!(w.a.read(x, 10, false, |_, _| true), Ok(0));
    assert_eq!(w.a.write(x, 10, |_, _| true), Err(CLOSED));
    w.a.close(x);
    // No such machine in the house.
    let x = w.a.open(false).unwrap();
    w.a.connect(x, (Ipv4Address::new(10, 0, 0, 99), 80)).unwrap();
    let took = w.until(5 * SECOND, |w| w.a.ready(x) != 0);
    assert!((2 * SECOND..4 * SECOND).contains(&took), "{took}");
    assert_eq!(w.a.write(x, 10, |_, _| true), Err(NO_WAY));
    w.a.close(x);
    // A machine that says nothing.
    w.pair(80);
    let x = w.a.open(false).unwrap();
    w.to_b.borrow_mut().clear();
    w.a.connect(x, (THERE, 80)).unwrap();
    let took = w.until(200 * SECOND, |w| {
        w.to_b.borrow_mut().retain(|f| f.1[12..14] == [8, 6]);
        w.a.ready(x) != 0
    });
    assert!((100 * SECOND..130 * SECOND).contains(&took), "{took}");
    assert_eq!(w.a.error(x), TIMED_OUT);
    w.a.close(x);
    w.audit();
}

#[test]
fn breaking_off() {
    let mut w = world(4);
    let (x, y, _) = w.pair(80);
    // Somebody lets go while there is still something to read: the other hears of it.
    w.a.write(x, 1000, |_, _| true).unwrap();
    w.run(10 * MS);
    w.b.close(y);
    w.run(10 * MS);
    assert_eq!(w.a.read(x, 10, false, |_, _| true), Err(RESET));
    assert_eq!(w.a.read(x, 10, false, |_, _| true), Ok(0));
    w.a.close(x);
    w.run(MS);
    assert_eq!(w.a.in_use().0, 0);
    // The other machine starts again and knows nothing any more.
    let (x, _, _) = w.pair(81);
    let mut new = world(5);
    std::mem::swap(&mut new.b.slots, &mut w.b.slots);
    std::mem::swap(&mut new.b.chains, &mut w.b.chains);
    w.a.write(x, 1000, |_, _| true).unwrap();
    w.until(SECOND, |w| w.a.ready(x) & 8 != 0);
    assert_eq!(w.a.write(x, 10, |_, _| true), Err(RESET));
    // The cable is out: what is on its way fails after two minutes.
    let mut w = world(6);
    let (x, _, _) = w.pair(80);
    w.shared.bad.set(Bad { lose: 1, ..Bad::default() });
    w.a.write(x, 1000, |_, _| true).unwrap();
    let took = w.until(200 * SECOND, |w| w.a.ready(x) & 8 != 0);
    assert!((110 * SECOND..125 * SECOND).contains(&took), "{took}");
    assert_eq!(w.a.error(x), TIMED_OUT);
}

#[test]
fn an_hour_of_silence() {
    let mut w = world(7);
    let (x, y, _) = w.pair(80);
    let (p, q, _) = w.pair(81);
    w.a.set_alive(p, Some((15, 3)));
    w.run(3600 * SECOND);
    w.a.write(x, 1000, |_, _| true).unwrap();
    w.a.write(p, 1000, |_, _| true).unwrap();
    w.run(10 * MS);
    assert_eq!((w.b.unread(y), w.b.unread(q)), (1000, 1000));
    // Only the one that asks finds out that the other is gone.
    w.shared.bad.set(Bad { lose: 1, ..Bad::default() });
    w.run(100 * SECOND);
    assert_eq!((w.a.error(x), w.a.error(p)), (0, TIMED_OUT));
}

fn syn(from: Address, to: Address, me: [u8; 6]) -> Vec<u8> {
    let mut f = me.to_vec();
    f.extend([2, 0, 0, 0, 0, 77, 8, 0]);
    f.extend(udp::ip_head(from.0, to.0, 6, 40, 0, 0x4000, 64));
    let mut t = [0; 20];
    t[..2].copy_from_slice(&from.1.to_be_bytes());
    t[2..4].copy_from_slice(&to.1.to_be_bytes());
    (t[12], t[13], t[14]) = (0x50, 2, 0x20);
    let s = !smoltcp::wire::checksum::combine(&[6, 20, smoltcp::wire::checksum::data(&f[26..34]), smoltcp::wire::checksum::data(&t)]);
    t[16..18].copy_from_slice(&s.to_be_bytes());
    f.extend(t);
    f
}

#[test]
fn a_flood_at_the_door() {
    let mut w = world(8);
    let (x, y, door) = w.pair(80);
    let me = w.b.card_address();
    for round in 0..3000u32 {
        for k in 0..10 {
            let from = Ipv4Address::from_bits(0x0b00_0000 + round * 10 + k);
            w.to_b.borrow_mut().push_front((0, syn((from, 1000), (THERE, 80), me)));
        }
        w.step(MS);
        if round % 100 == 0 {
            w.audit();
        }
    }
    assert!(w.b.in_use().0 <= KNOCKING + 2, "{:?}", w.b.in_use());
    // The old one still works, and a new one comes in while it goes on.
    w.a.write(x, 5, |_, _| true).unwrap();
    let z = w.a.open(false).unwrap();
    w.a.connect(z, (THERE, 80)).unwrap();
    w.until(4 * SECOND, |w| {
        let from = Ipv4Address::from_bits(0x0c00_0000 + w.shared.now.get() as u32 / 1000);
        w.to_b.borrow_mut().push_front((0, syn((from, 1000), (THERE, 80), me)));
        w.run(MS / 5);
        w.b.accept(door).is_some() && w.b.unread(y) == 5
    });
    // Those who came in and are not taken hold up only their own door.
    for _ in 0..20 {
        let z = w.a.open(false).unwrap();
        w.a.connect(z, (THERE, 80)).unwrap();
        w.run(MS);
    }
    w.run(3 * SECOND);
    let inside = std::iter::from_fn(|| w.b.accept(door)).count();
    assert_eq!(inside, 5);
    w.audit();
    w.run(200 * SECOND);
    w.b.close(door);
    w.audit();
}

#[test]
fn many_at_once() {
    let mut w = world(9);
    let door = w.b.open(false).unwrap();
    w.b.bind(door, (NOWHERE, 80)).unwrap();
    w.b.listen(door, 1000).unwrap();
    // More than there are places: some connections go through one after the other, for as long as it takes.
    let (mut open, mut left, mut served, mut there) = (vec![], 3000, 0, vec![]);
    w.until(1000 * SECOND, |w| {
        while left > 0 && open.len() < 200 {
            let Ok(x) = w.a.open(false) else { break };
            if w.a.connect(x, (THERE, 80)).is_err() {
                w.a.close(x);
                break;
            }
            open.push((x, false));
            left -= 1;
        }
        open.retain_mut(|(x, asked)| {
            if !*asked && w.a.ready(*x) & 4 != 0 {
                w.a.write(*x, 100, |_, b| { b.fill(7); true }).unwrap();
                *asked = true;
            }
            let mut sum = 0;
            let end = *asked && w.a.read(*x, 500, false, |_, b| { sum += b.len(); true }).is_ok();
            if end {
                assert_eq!(sum, 200);
                w.a.close(*x);
                served += 1;
            }
            !end
        });
        there.extend(std::iter::from_fn(|| w.b.accept(door)));
        there.retain(|y| {
            let end = w.b.read(*y, 500, false, |_, _| true).is_ok();
            if end {
                w.b.write(*y, 200, |_, _| true).unwrap();
                w.b.close(*y);
            }
            !end
        });
        served == 3000
    });
    println!("3000 short connections, 200 at a time, took {} ms", (w.shared.now.get() - 5 * SECOND) / MS);
    w.audit();
    w.run(80 * SECOND);
    assert_eq!((w.a.in_use().0, w.b.in_use().0), (0, 1));
}

#[test]
fn a_whole_house_is_asked_at_once() {
    let mut w = world(10);
    let all: Vec<_> = (2..=254u8).filter(|n| *n != 2).map(|n| {
        let x = w.a.open(false).unwrap();
        w.a.connect(x, (Ipv4Address::new(10, 0, 0, n), 80)).unwrap();
        x
    }).collect();
    let asked = w.to_b.borrow().iter().filter(|f| f.1[12..14] == [8, 6] && f.1[21] == 1).count();
    assert_eq!(asked, 252 + 1, "with the announcement");
    w.run(5 * SECOND);
    let errors: Vec<_> = all.iter().map(|x| w.a.error(*x)).collect();
    assert_eq!((errors[0], errors.iter().filter(|e| **e == NO_WAY).count()), (REFUSED, 251));
    w.audit();
}

#[test]
fn datagrams() {
    let mut w = world(11);
    let (x, y) = (w.a.open(true).unwrap(), w.b.open(true).unwrap());
    w.b.bind(y, (NOWHERE, 3702)).unwrap();
    let z = w.b.open(true).unwrap();
    assert_eq!(w.b.bind(z, (NOWHERE, 3702)), Err(IN_USE));
    for size in [0, 1, 7, 1471, 1472, 1473, 2952, 2953, 9000, 16000] {
        let sent = w.a.write_to(x, Some((THERE, 3702)), size, |at, b| { b.iter_mut().enumerate().for_each(|(k, b)| *b = byte(at + k, 5)); true });
        assert_eq!(sent, Ok(size));
        w.run(MS);
        let mut got: Vec<u8> = vec![];
        let (whole, from, to) = w.b.read_from(y, 70000, false, |_, b| { got.extend(b); true }).unwrap();
        assert_eq!((whole, from.0, to, got.len()), (size, HERE, THERE, size));
        assert!(got.iter().enumerate().all(|(k, b)| *b == byte(k, 5)), "{size}");
        // And back.
        assert_eq!(w.b.write_to(y, Some(from), 3, |_, _| true), Ok(3));
        w.run(MS);
        assert_eq!(w.a.read_from(x, 2, false, |_, _| true).map(|r| r.0), Ok(3));
    }
    assert_eq!(w.b.read_from(y, 10, false, |_, _| true), Err(AGAIN));
    assert_eq!(w.a.write_to(x, Some((THERE, 1)), LARGEST + 1, |_, _| true), Err(TOO_LONG));
    // A group: heard by all that listen at that port, and only after someone joined.
    let group = Ipv4Address::new(239, 255, 255, 250);
    for join in [false, true] {
        if join {
            w.b.set_group(z, group, true).unwrap();
            w.b.set_shares(y, true);
            w.b.set_shares(z, true);
            w.b.bind(z, (group, 3702)).unwrap();
            assert!(w.to_a.borrow().iter().any(|f| f.1[23] == 2), "nobody told the switch");
        }
        w.a.write_to(x, Some((group, 3702)), 9, |_, _| true).unwrap();
        w.a.write_to(x, Some((Ipv4Address::BROADCAST, 3702)), 8, |_, _| true).unwrap();
        w.run(MS);
        let read = |w: &mut World, i| w.b.read_from(i, 100, false, |_, _| true).map(|r| r.0);
        assert_eq!((read(&mut w, y), read(&mut w, z)), if join { (Ok(9), Ok(9)) } else { (Ok(9), Err(AGAIN)) });
        assert_eq!((read(&mut w, y), read(&mut w, z)), (Ok(8), Err(AGAIN)));
    }
    // One that said whom it talks to hears nobody else.
    let c = w.b.open(true).unwrap();
    w.b.connect(c, (HERE, 9)).unwrap();
    let to = w.b.names(c).0;
    w.a.write_to(x, Some(to), 5, |_, _| true).unwrap();
    w.run(MS);
    assert_eq!(w.b.ready(c), 4);
    // Nobody reads: what is too much is lost, the rest stays whole.
    for _ in 0..200 {
        w.a.write_to(x, Some((THERE, 3702)), 1000, |_, _| true).unwrap();
        w.run(MS);
    }
    let n = std::iter::from_fn(|| w.b.read_from(y, 2000, false, |_, _| true).ok()).inspect(|r| assert_eq!(r.0, 1000)).count();
    assert_eq!(n, SMALL / 1016);
    w.a.close(x);
    [y, z, c].into_iter().for_each(|i| w.b.close(i));
    w.audit();
    assert_eq!((w.a.in_use().0, w.b.in_use().0), (0, 0));
}

/// A router that gives addresses, and one who knows the time.
struct Router {
    gives: Ipv4Address,
    lasts: u32,
    answers: bool,
    heard: Vec<Say>,
}

impl Router {
    fn look(&mut self, w: &mut World) {
        let frames: Vec<_> = w.to_b.borrow_mut().drain(..).map(|f| f.1).collect();
        for f in frames {
            let reply = |w: &World, from: Address, to: Address, body: &[u8]| {
                let mut p = vec![0; 28];
                p.extend(body);
                udp::wrap(&mut p, from, to, 64);
                let mut f = w.a.card_address().to_vec();
                f.extend([2, 0, 0, 0, 0, 1, 8, 0]);
                f.extend(p);
                put(&w.shared, &w.to_a, &f);
            };
            if f[12..14] == [8, 6] {
                let Ok(ArpRepr::EthernetIpv4 { source_hardware_addr, source_protocol_addr, target_protocol_addr, .. }) = ArpRepr::parse(&ArpPacket::new_checked(&f[14..]).unwrap()) else { continue };
                if target_protocol_addr == ROUTER {
                    let me = EthernetAddress([2, 0, 0, 0, 0, 1]);
                    let say = ArpRepr::EthernetIpv4 { operation: ArpOperation::Reply, source_hardware_addr: me, source_protocol_addr: ROUTER, target_hardware_addr: source_hardware_addr, target_protocol_addr: source_protocol_addr };
                    let mut to = source_hardware_addr.0.to_vec();
                    to.extend(me.0);
                    to.extend([8, 6]);
                    to.resize(42, 0);
                    say.emit(&mut ArpPacket::new_unchecked(&mut to[14..]));
                    put(&w.shared, &w.to_a, &to);
                }
            } else if f[23] == 17 && f[36..38] == [0, 67] {
                let p = DhcpPacket::new_checked(&f[42..]).unwrap();
                let asked = DhcpRepr::parse(&p).unwrap();
                self.heard.push(asked.message_type);
                if !self.answers {
                    continue;
                }
                let wants = asked.requested_ip.unwrap_or(asked.client_ip);
                let message_type = match asked.message_type {
                    Say::Discover => Say::Offer,
                    _ if wants == self.gives => Say::Ack,
                    _ => Say::Nak,
                };
                let say = DhcpRepr {
                    message_type,
                    your_ip: if message_type == Say::Nak { NOWHERE } else { self.gives },
                    router: Some(ROUTER),
                    subnet_mask: Some(MASK),
                    server_identifier: Some(ROUTER),
                    lease_duration: Some(self.lasts),
                    client_identifier: None,
                    requested_ip: None,
                    parameter_request_list: None,
                    dns_servers: Some([ROUTER].into_iter().collect()),
                    additional_options: &[smoltcp::wire::DhcpOption { kind: 42, data: &[10, 0, 0, 1] }],
                    ..asked
                };
                let mut b = vec![0; say.buffer_len()];
                say.emit(&mut DhcpPacket::new_unchecked(&mut b[..])).unwrap();
                reply(w, (ROUTER, 67), (Ipv4Address::BROADCAST, 68), &b);
            } else if f[23] == 17 && f[36..38] == [0, 123] && f[30..34] == [10, 0, 0, 1] {
                let mut b = f[42..90].to_vec();
                b.copy_within(40..48, 24);
                (b[0], b[1]) = (0x24, 2);
                let s = (1_800_000_000 + w.shared.now.get() / SECOND + 2_208_988_800) as u32;
                b[32..36].copy_from_slice(&s.to_be_bytes());
                b[40..44].copy_from_slice(&s.to_be_bytes());
                b[44..48].fill(0);
                reply(w, (ROUTER, 123), (Ipv4Address::new(f[26], f[27], f[28], f[29]), u16::from_be_bytes([f[34], f[35]])), &b);
            }
        }
    }

    /// Lets time pass, with the cable in or out.
    fn run(&mut self, w: &mut World, ns: u64, up: bool) {
        let end = w.shared.now.get() + ns;
        w.a.tick(up);
        self.look(w);
        while w.shared.now.get() < end {
            let next = w.a.until().min(w.to_a.borrow().front().map_or(u64::MAX, |f| f.0));
            w.shared.now.set(next.clamp(w.shared.now.get() + 1000, end.max(w.shared.now.get() + 1000)));
            w.a.home.1.set(0);
            w.a.tick(up);
            self.look(w);
        }
    }
}

#[test]
fn an_address_and_the_time() {
    let mut w = world(12);
    w.a.dhcp.place = Place::NONE;
    w.a.moved();
    let mut r = Router { gives: Ipv4Address::new(10, 0, 0, 50), lasts: 3600, answers: true, heard: vec![] };
    assert_eq!({ let x = w.a.open(false).unwrap(); let e = w.a.connect(x, (THERE, 1)); w.a.close(x); e }, Err(NO_NET));
    r.run(&mut w, SECOND / 100, true);
    assert_eq!(w.a.place(), (Place { address: r.gives, mask: MASK, router: Some(ROUTER) }, [ROUTER, NOWHERE, NOWHERE]));
    let (date, at) = w.a.date().expect("the time");
    assert_eq!(date / SECOND, 1_800_000_000 + at / SECOND);
    // Half an hour later it asks for more, and has it.
    r.heard.clear();
    r.run(&mut w, 10 * 3600 * SECOND, true);
    assert!((19..=21).contains(&r.heard.len()) && r.heard.iter().all(|h| *h == Say::Request), "{:?}", r.heard);
    let changed = w.a.changed;
    // The cable goes out and in: the same address, and connections do not even notice.
    r.run(&mut w, 10 * SECOND, false);
    assert_eq!(w.a.place().0.address, r.gives);
    r.heard.clear();
    r.run(&mut w, SECOND, true);
    assert_eq!((w.a.place().0.address, &r.heard[..]), (r.gives, &[Say::Request][..]));
    assert_eq!(w.a.changed, changed + 1);
    // In another house, where that address is no good.
    r.run(&mut w, SECOND, false);
    r.gives = Ipv4Address::new(10, 0, 0, 60);
    r.run(&mut w, SECOND, true);
    assert_eq!(w.a.place().0.address, r.gives);
    // The router is gone: the address lasts as long as it said, and not longer.
    r.answers = false;
    r.run(&mut w, 1700 * SECOND, true);
    assert_eq!(w.a.place().0.address, r.gives);
    r.run(&mut w, 1900 * SECOND, true);
    assert_eq!(w.a.place().0, Place::NONE);
    r.answers = true;
    r.run(&mut w, 20 * SECOND, true);
    assert_eq!(w.a.place().0.address, r.gives);
    w.a.audit();
}

/// Frames that make no sense, or almost: nothing breaks, and afterwards all goes on.
#[test]
fn nonsense() {
    let rounds = std::env::var("ROUNDS").map_or(30, |r| r.parse().unwrap());
    for seed in 0..rounds {
        let mut w = world(seed + 100);
        let luck = w.shared.luck.clone();
        let (x, y, door) = w.pair(80);
        let u = w.b.open(true).unwrap();
        w.b.bind(u, (NOWHERE, 3702)).unwrap();
        w.a.write(x, 5000, |_, _| true).unwrap();
        let v = w.a.open(true).unwrap();
        w.a.write_to(v, Some((THERE, 3702)), 5000, |_, _| true).unwrap();
        let mut known: Vec<Vec<u8>> = vec![syn((HERE, 5), (THERE, 80), w.b.card_address())];
        for n in 0..3000 {
            known.extend(w.to_b.borrow().iter().map(|f| f.1.clone()).take(20));
            if known.len() > 200 {
                known.drain(..100);
            }
            let mut f = known[luck.next() as usize % known.len()].clone();
            for _ in 0..luck.next() % 4 {
                let at = luck.next() as usize % f.len();
                f[at] = luck.next() as u8;
            }
            if luck.one_in(5) {
                f.truncate(luck.next() as usize % (f.len() + 1));
            }
            if luck.one_in(20) {
                f = (0..luck.next() % 1514).map(|_| luck.next() as u8).collect();
            }
            // Mostly with right sums, or it would not get far.
            if f.len() >= 34 && f[12..14] == [8, 0] && !luck.one_in(5) {
                f[24..26].fill(0);
                let s = !smoltcp::wire::checksum::data(&f[14..34]);
                f[24..26].copy_from_slice(&s.to_be_bytes());
                let at = match f[23] { 6 => 50, 17 => 40, _ => 0 };
                if at > 0 && f.len() > at + 2 {
                    f[at..at + 2].fill(0);
                    let size = f.len() as u16 - 34;
                    let s = !smoltcp::wire::checksum::combine(&[f[23] as u16, size, smoltcp::wire::checksum::data(&f[26..34]), smoltcp::wire::checksum::data(&f[34..])]);
                    f[at..at + 2].copy_from_slice(&s.to_be_bytes());
                }
            }
            w.to_b.borrow_mut().push_front((0, f));
            w.step(luck.next() % (10 * MS));
            match luck.next() % 8 {
                0 => drop(w.b.read(y, 3000, false, |_, _| true)),
                1 => drop(w.b.write(y, 3000, |_, _| true)),
                2 => drop(w.b.read_from(u, 3000, false, |_, _| true)),
                3 => drop(w.a.write(x, 3000, |_, _| true)),
                4 => w.b.accept(door).into_iter().for_each(|i| w.b.close(i)),
                _ => {}
            }
            if n % 100 == 0 {
                w.audit();
            }
        }
        // What was said about neighbours in between is forgotten after some minutes at most.
        w.run(200 * SECOND);
        let (x, y, _) = w.pair(443);
        w.a.write(x, 5, |_, _| true).unwrap();
        w.run(SECOND);
        assert_eq!(w.b.unread(y), 5);
        w.audit();
    }
}

/// How fast it goes on a wire that loses some, over a longer way. Not a check: `try.sh --ignored speed`.
#[test]
#[ignore]
fn speed() {
    for lose in [0, 1000, 300, 100, 50, 20] {
        let mut took = [0; 9];
        for (seed, t) in took.iter_mut().enumerate() {
            let mut w = world(seed as u64 * 77 + 1);
            let (x, y, _) = w.pair(80);
            w.shared.bad.set(Bad { lose, ..Bad::default() });
            let (mut sent, mut got) = (0, 0);
            *t = w.until(3000 * SECOND, |w| {
                give(&mut w.a, x, &mut sent, 3_000_000, 1, 70_000);
                get(&mut w.b, y, &mut got, 1, 70_000);
                got == 3_000_000
            }) / MS;
        }
        took.sort();
        println!("one lost in {lose}: 3 MB in {took:?} ms");
    }
}

/// Several connections over one way: what each gets of it, and how long the others in the house wait behind them.
#[test]
#[ignore]
fn ways() {
    let get_env = |name: &str, or: u64| std::env::var(name).ok().and_then(|x| x.parse().ok()).unwrap_or(or);
    let lines = [(100, 10_000, 5, 20), (1000, 1000, 1, 5), (20, 20_000, 25, 100), (5, 10_000, 50, 300)]; // Mbit/s, us one way, queue ms (small, large)
    for (speed, long, small, large) in lines {
        for queue in [small, large] {
            for lose in [0, 100, 20] {
                for many in [1, 3] {
                    let mut w = world(get_env("SEED", 1));
                    w.shared.way.set(Way { long: long * 1000, speed: speed * 1_000_000 / 8, queue: queue * MS });
                    let pairs: Vec<_> = (0..many).map(|n| w.pair(80 + n)).collect();
                    w.shared.bad.set(Bad { lose, ..Bad::default() });
                    let (mut sent, mut got) = (vec![0; many as usize], vec![0; many as usize]);
                    let end = w.shared.now.get() + 20 * SECOND;
                    let (mut waits, mut longest, mut looks, mut half) = (0, 0, 0, vec![]);
                    let mut next = 0;
                    while w.shared.now.get() < end {
                        for (n, (x, y, _)) in pairs.iter().enumerate() {
                            // They begin one second after another.
                            if w.shared.now.get() + 20 * SECOND >= end + n as u64 * SECOND {
                                give(&mut w.a, *x, &mut sent[n], usize::MAX, n, 70_000);
                            }
                            get(&mut w.b, *y, &mut got[n], n, 70_000);
                        }
                        let now = w.shared.now.get();
                        if half.is_empty() && now + 10 * SECOND >= end {
                            half = got.clone();
                        }
                        if now >= next && !half.is_empty() {
                            next = now + MS;
                            let wait = w.to_b.borrow().back().map_or(0, |f| f.0.saturating_sub(now + long * 1000));
                            (waits, longest, looks) = (waits + wait, longest.max(wait), looks + 1);
                        }
                        w.step(MS);
                    }
                    let part: Vec<_> = got.iter().zip(&half).map(|(g, h)| (g - h) as f64 * 8.0 / 1e6 / 10.0).collect();
                    println!("{speed:4} Mbit/s, {:3} ms there and back, queue {queue:3} ms, one lost in {lose:3}: {:5.1} % used, each {part:.1?}, others wait {:.1} ms, at most {:.1}", long * 2 / 1000, part.iter().sum::<f64>() * 100.0 / speed as f64, waits as f64 / looks as f64 / 1e6, longest as f64 / 1e6);
                }
            }
        }
    }
}

/// Shows what one connection does from moment to moment.
#[test]
#[ignore]
fn trace() {
    let e = |name: &str, or: u64| std::env::var(name).ok().and_then(|x| x.parse().ok()).unwrap_or(or);
    let mut w = world(e("SEED", 1));
    w.shared.way.set(Way { long: e("US", 100) * 1000, speed: e("MBIT", 0) * 1_000_000 / 8, queue: e("QUEUE", 20) * MS });
    let (x, y, _) = w.pair(80);
    w.shared.bad.set(Bad { lose: e("LOSE", 0), ..Bad::default() });
    let (mut sent, mut got, mut old) = (0, 0, 0);
    let begin = w.shared.now.get();
    for n in 0..e("LINES", 40) {
        while w.shared.now.get() < begin + (n + 1) * e("STEP", 1000) * 1000 {
            give(&mut w.a, x, &mut sent, usize::MAX, 0, 70_000);
            get(&mut w.b, y, &mut got, 0, 70_000);
            w.step(MS);
        }
        println!("{:8} us {:7.1} Mbit/s {:?}", (w.shared.now.get() - begin) / 1000, (got - old) as f64 * 8.0 / e("STEP", 1000) as f64, w.a.slots[x].tcp.as_ref().unwrap());
        old = got;
    }
}

#[path = "found.rs"]
mod found;
#[path = "found2.rs"]
mod found2;
#[path = "found3.rs"]
mod found3;
#[path = "found4.rs"]
mod found4;
#[path = "fuzz.rs"]
mod fuzz;
