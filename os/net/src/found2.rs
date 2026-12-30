//! What a second review found, on the first TCP of our own: each of these failed there. The texts say what was wrong then.
use super::found::{seen, tcp};
use super::*;
use std::cell::Cell;
use std::rc::Rc;
use smoltcp::wire::checksum;

/// A TCP frame with options (padded to fours by the caller) and a window.
fn tcp_with(from: Address, to: Address, seq: u32, ack: u32, flags: u8, options: &[u8], data: &[u8], card: [u8; 6]) -> Vec<u8> {
    assert!(options.len() % 4 == 0);
    let mut f = card.to_vec();
    f.extend([2, 0, 0, 0, 0, 77, 8, 0]);
    f.extend(udp::ip_head(from.0, to.0, 6, 40 + options.len() + data.len(), 0, 0x4000, 64));
    let mut t = vec![0; 20];
    t[..2].copy_from_slice(&from.1.to_be_bytes());
    t[2..4].copy_from_slice(&to.1.to_be_bytes());
    t[4..8].copy_from_slice(&seq.to_be_bytes());
    t[8..12].copy_from_slice(&ack.to_be_bytes());
    (t[12], t[13], t[14]) = ((5 + options.len() as u8 / 4) << 4, flags, 0x20);
    t.extend(options);
    t.extend(data);
    let s = !checksum::combine(&[6, t.len() as u16, checksum::data(&f[26..34]), checksum::data(&t)]);
    t[16..18].copy_from_slice(&s.to_be_bytes());
    f.extend(t);
    f
}

/// The time (TSval) that a TCP frame carries.
fn time_of(f: &[u8]) -> Option<u32> {
    let (end, mut at) = (34 + (f[46] >> 4) as usize * 4, 54);
    while at < end && f[at] != 0 {
        if f[at] == 1 {
            at += 1;
            continue;
        }
        if f[at] == 8 {
            return Some(u32::from_be_bytes(f[at + 2..at + 6].try_into().unwrap()));
        }
        at += f[at + 1] as usize;
    }
    None
}

/// RFC 7323 5.3 R3 and Linux (tcp_replace_ts_recent is called from tcp_ack, after the sequence check): the time of the
/// other is remembered only from a segment that is acceptable. Here it is taken before the sequence number is looked at,
/// from any segment whose number is not after what was acknowledged: half of all numbers. A stranger who knows only the
/// two addresses and ports sends ONE segment with a time far ahead; from then on everything the real peer says is
/// "from long before" and thrown away, for 24 days.
#[test]
fn a_stranger_sets_the_clock() {
    let mut w = world(21);
    let (x, y, _) = w.pair(80);
    w.a.write(x, 10, |_, b| { b.fill(1); true }).unwrap();
    let frame = w.to_b.borrow().iter().find(|f| seen(&f.1).is_some_and(|s| s.3 == 10)).expect("the ten bytes").1.clone();
    let (seq, ..) = seen(&frame).unwrap();
    let time = time_of(&frame).expect("times are used");
    w.run(50 * MS);
    assert_eq!(w.b.unread(y), 10);
    let (port, card) = (w.a.names(x).0.1, w.b.card_address());
    // Far outside of what may come (a million bytes back), a wrong ack, and a time 2^30 ms ahead.
    let mut o = vec![1, 1, 8, 10];
    o.extend(time.wrapping_add(1 << 30).to_be_bytes());
    o.extend([0; 4]);
    w.to_b.borrow_mut().push_front((0, tcp_with((HERE, port), (THERE, 80), seq.wrapping_sub(1_000_000), 12345, 0x10, &o, &[], card)));
    w.run(5 * MS);
    w.a.write(x, 100, |_, b| { b.fill(2); true }).unwrap();
    w.run(30 * SECOND);
    assert_eq!(w.b.unread(y), 110, "one blind segment with a time far ahead, and nothing of the real peer is taken any more");
}

/// Both sides connect to each other at the same moment (RFC 9293 3.5, figure 8). Each gets the other's SYN, answers
/// SYN+ACK, and gets a SYN+ACK. Here a SYN+ACK in SynReceived is only "our answer did not arrive": the answer goes again
/// and its ACK is never looked at. So two of ours answer each other for ever and neither is ever connected.
#[test]
fn both_connect_at_once() {
    let mut w = world(22);
    let (x0, _, _) = w.pair(9000); // they know each other's cards
    w.a.close(x0);
    w.run(SECOND);
    let (x, y) = (w.a.open(false).unwrap(), w.b.open(false).unwrap());
    w.a.bind(x, (NOWHERE, 5000)).unwrap();
    w.b.bind(y, (NOWHERE, 6000)).unwrap();
    w.a.connect(x, (THERE, 6000)).unwrap();
    w.b.connect(y, (HERE, 5000)).unwrap();
    let (mut frames, mut done) = (0, false);
    for _ in 0..2000 {
        w.step(10 * MS);
        frames += w.to_a.borrow().len() + w.to_b.borrow().len();
        if w.a.connecting(x) || w.b.connecting(y) {
            continue;
        }
        done = w.a.write(x, 1, |_, _| true) == Ok(1) && w.b.write(y, 1, |_, _| true) == Ok(1);
        if done {
            break;
        }
    }
    assert!(done, "neither is connected; {frames} frames were seen on the wire: {:?} {:?}", w.a, w.b);
}

/// 160 packets may be on their way (FLYING). A program sends small pieces at once (TCP_NODELAY), a router on the way then
/// says that it takes at most 576 bytes (RFC 1191): every packet has to go again in two. To cut one, the list needs one
/// more place, and has none: `next` says "nothing to send" for ever. Nothing goes out again, not even an answer to what
/// the other sends, and the library is asked again every 50 us (1.2 million visits in the minute below). In trials
/// `serve` notices first ("it wants to be asked, and has nothing to say"); without that check the last line fails.
#[test]
fn a_full_list_and_a_narrow_way() {
    let mut w = world(23);
    let (x, y, _) = w.pair(80);
    w.a.set_nodelay(x, true);
    // A while of talking, so that much may be on its way at once.
    let (mut sent, mut got) = (0, 0);
    while got < 2_000_000 {
        give(&mut w.a, x, &mut sent, 2_000_000, 0, 60_000);
        get(&mut w.b, y, &mut got, 0, 60_000);
        w.step(SECOND);
    }
    w.run(SECOND);
    // From now on the way takes 576 bytes at most.
    let narrow = |w: &mut World| w.to_b.borrow_mut().retain(|f| f.1.len() <= 14 + 576);
    let mut quoted = None;
    for _ in 0..160 {
        w.a.write(x, 600, |at, b| { b.iter_mut().enumerate().for_each(|(k, b)| *b = byte(sent + at + k, 0)); true }).unwrap();
        sent += 600;
        quoted = quoted.or(w.to_b.borrow().iter().find(|f| f.1.len() > 14 + 576).map(|f| f.1.clone()));
        narrow(&mut w);
    }
    let quoted = quoted.expect("a packet that is too large");
    let card = w.a.card_address();
    let mut f = card.to_vec();
    f.extend([2, 0, 0, 0, 0, 77, 8, 0]);
    f.extend(udp::ip_head(ROUTER, HERE, 1, 20 + 8 + 28, 0, 0, 64));
    let mut icmp = vec![3, 4, 0, 0, 0, 0, (576u16 >> 8) as u8, 576u16 as u8];
    icmp.extend(&quoted[14..42]);
    let s = !checksum::data(&icmp);
    icmp[2..4].copy_from_slice(&s.to_be_bytes());
    f.extend(icmp);
    w.to_a.borrow_mut().push_front((0, f));
    let all = sent;
    let (mut visits, since) = (0u64, w.shared.now.get());
    while got < all && w.shared.now.get() - since < 60 * SECOND {
        w.step(SECOND);
        visits += 1;
        narrow(&mut w);
        get(&mut w.b, y, &mut got, 0, 60_000);
    }
    assert_eq!(got, all, "after a minute the rest has not arrived; the library was visited {visits} times: {:?}", w.a);
}

/// RFC 9293 3.7.1 (MUST-14/-16): no segment may be larger than what the other said it takes. Small machines (cameras
/// and sensors with lwIP or uIP) say 256 or less, and have no room for more. Here 536 is the least, whatever was said.
#[test]
fn the_other_takes_small_packets_only() {
    let mut w = world(24);
    let (x0, _, _) = w.pair(9000);
    w.a.close(x0);
    w.run(SECOND);
    let door = w.b.open(false).unwrap();
    w.b.bind(door, (NOWHERE, 80)).unwrap();
    w.b.listen(door, 5).unwrap();
    let (me, card) = ((HERE, 4000), w.b.card_address());
    let visit = |w: &mut World, ns: u64| {
        for _ in 0..ns / (MS / 10) {
            w.shared.now.set(w.shared.now.get() + MS / 10);
            w.b.home.1.set(0);
            w.b.tick(false);
        }
    };
    w.to_b.borrow_mut().push_back((0, tcp_with(me, (THERE, 80), 1000, 0, 2, &[2, 4, 1, 0], &[], card))); // takes 256
    visit(&mut w, 5 * MS);
    let (seq, ack, flags, _) = w.to_a.borrow().iter().filter_map(|f| seen(&f.1)).next_back().expect("an answer");
    assert_eq!((ack, flags), (1001, 0x12));
    w.to_a.borrow_mut().clear();
    w.to_b.borrow_mut().push_back((0, tcp(me, (THERE, 80), 1001, seq.wrapping_add(1), 0x10, &[], card)));
    visit(&mut w, 5 * MS);
    let y = w.b.accept(door).expect("it came in");
    w.b.write(y, 2000, |_, _| true).unwrap();
    visit(&mut w, 5 * MS);
    let largest = w.to_a.borrow().iter().filter_map(|f| seen(&f.1)).map(|s| s.3).max().unwrap();
    assert!(largest <= 256, "the other takes 256 bytes in a segment, and got {largest}");
}

/// 32 pieces may wait behind gaps (GAPS). When the list is full, the segment that comes next in the row is "one too
/// many" as well, unless it reaches the first piece: it is thrown away, every time it comes again. A sender that has
/// waited in vain sends only that first segment, again and again (RFC 5681 3.1: after a timeout one segment; Linux,
/// and every camera without SACK): so when more than one packet is missing at the front and 32 pieces lie behind,
/// nothing is ever taken again.
#[test]
fn the_next_bytes_and_a_full_list() {
    let mut w = world(25);
    let (x, y, _) = w.pair(80);
    w.a.write(x, 10, |_, b| { b.fill(7); true }).unwrap();
    let (seq, ack, ..) = w.to_b.borrow().iter().filter_map(|f| seen(&f.1)).find(|s| s.3 == 10).expect("the ten bytes");
    w.run(50 * MS);
    assert_eq!(w.b.read(y, 10, false, |_, _| true), Ok(10));
    let (port, card, next) = (w.a.names(x).0.1, w.b.card_address(), seq.wrapping_add(10));
    // The test plays a from here on. Of 20000 bytes the first 3000 are lost, and after that every second packet.
    for k in 0..32u32 {
        let at = next.wrapping_add(3000 + 500 * k);
        w.to_b.borrow_mut().push_back((0, tcp((HERE, port), (THERE, 80), at, ack, 0x10, &[7; 250], card)));
    }
    w.run(50 * MS);
    // Nothing is heard in time: the first packet goes again, and again.
    for _ in 0..10 {
        w.to_b.borrow_mut().push_back((0, tcp((HERE, port), (THERE, 80), next, ack, 0x10, &[7; 1000], card)));
        w.run(SECOND);
        w.to_a.borrow_mut().clear();
    }
    assert_eq!(w.b.unread(y), 1000, "the next 1000 bytes came ten times and were not taken");
}

/// A program writes, and closes. The other program reads a minute later (a phone that slept, a slow line). Linux goes
/// on for as long as the other answers; here everything that has not arrived 60 s after close() is thrown away and
/// the connection is reset: the reader gets a part, and an error.
#[test]
fn closed_and_not_yet_read() {
    let mut w = world(26);
    let (x, y, _) = w.pair(80);
    let mut sent = 0;
    give(&mut w.a, x, &mut sent, 200_000, 0, 200_000);
    w.run(SECOND);
    give(&mut w.a, x, &mut sent, 200_000, 0, 200_000);
    assert_eq!(sent, 200_000, "128 KB wait at b, the rest at a");
    w.a.close(x);
    w.run(70 * SECOND);
    let mut got = 0;
    for _ in 0..100 {
        if std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| get(&mut w.b, y, &mut got, 0, 60_000))).is_err() {
            break;
        }
        w.step(SECOND);
    }
    assert_eq!(got, 200_000, "the reader was 70 s late, and the end of what was written is gone");
}

/// A home with as much room for connections as the kernel gives on a Pi with 1 GB (cable.rs: a 32nd of the memory).
struct Poor(Rc<Shared>, Cell<u64>, Cell<usize>);

impl Home for Poor {
    fn now(&self) -> u64 {
        self.0.now.get()
    }
    fn enough(&self) -> bool {
        self.1.set(self.1.get() + 1);
        self.1.get() > 1000
    }
    fn luck(&mut self) -> u64 {
        self.0.luck.next()
    }
    fn list<T>(&mut self, size: usize, make: impl FnMut(usize) -> T) -> &'static mut [T] {
        (0..size).map(make).collect::<Vec<_>>().leak()
    }
    fn block(&mut self) -> Option<&'static mut [u8]> {
        self.2.set(self.2.get().checked_sub(1)?);
        Some(vec![0; BLOCK].leak())
    }
}

/// Everyone who knocks gets a whole block (264 KB) at once, and keeps it for two minutes when he never comes in. The
/// places that knocking may take are counted in sockets (192 a door, 448 in all), not in blocks: a Pi with 1 GB has
/// 121 blocks, one with 2 GB 242. Two made-up knocks a second take them all, and then no program can connect to
/// anyone (a camera, the other machine) and nobody honest comes in, for as long as the stranger goes on.
#[test]
fn knocks_take_all_the_blocks() {
    let blocks = (1usize << 30) / 32 / BLOCK;
    let w = world(27);
    let (to_me, from_me) = (Frames::default(), Frames::default());
    let mut net = Net::new(Poor(w.shared.clone(), Cell::new(0), Cell::new(blocks)), In(w.shared.clone(), to_me.clone(), None), Out(w.shared.clone(), from_me.clone(), vec![0; FRAME], 256), [2, 0, 0, 0, 0, 3]);
    net.dhcp.place = Place { address: THERE, mask: MASK, router: Some(ROUTER) };
    net.moved();
    net.time.next = u64::MAX;
    let door = net.open(false).unwrap();
    net.bind(door, (NOWHERE, 80)).unwrap();
    net.listen(door, 64).unwrap();
    let me = net.card_address();
    let mut refused = vec![];
    for n in 0..600u32 {
        to_me.borrow_mut().push_back((0, syn((Ipv4Address::from_bits(0x0b00_0000 + n), 1000), (THERE, 80), me)));
        w.shared.now.set(w.shared.now.get() + SECOND / 2);
        net.home.1.set(0);
        net.tick(false);
        from_me.borrow_mut().clear();
        // Every ten seconds a program here wants to talk to a camera.
        if n % 20 == 19 {
            let x = net.open(false).unwrap();
            refused.push(net.connect(x, (HERE, 554)).is_err());
            net.close(x);
        }
    }
    net.audit();
    let (sockets, _) = net.in_use();
    assert!(!refused.iter().any(|r| *r), "{blocks} blocks, {sockets} sockets in use; two knocks a second for five minutes, and of 30 tries to connect to a camera {} found no room", refused.iter().filter(|r| **r).count());
}

/// A program connects, and the other machine (or a firewall in front of it: iptables REJECT) says with ICMP 3/3 that
/// nobody is there; a router says 3/1 when the machine is off. Linux ends connect() at once with ECONNREFUSED or
/// EHOSTUNREACH (lx/claims2.py shows it). Here nothing is made of it: the program waits two minutes for TIMED_OUT.
#[test]
fn nobody_there_says_the_router() {
    for (code, error) in [(3, REFUSED), (1, NO_WAY)] {
        let mut w = world(28);
        let (x0, _, _) = w.pair(9000);
        w.a.close(x0);
        w.run(SECOND);
        w.to_b.borrow_mut().clear();
        let x = w.a.open(false).unwrap();
        w.a.connect(x, (THERE, 81)).unwrap();
        let sent = w.to_b.borrow_mut().pop_back().expect("the first packet").1;
        assert_eq!(seen(&sent).map(|s| s.2), Some(2));
        let mut f = w.a.card_address().to_vec();
        f.extend([2, 0, 0, 0, 0, 3, 8, 0]);
        f.extend(udp::ip_head(THERE, HERE, 1, 20 + 8 + 28, 0, 0, 64));
        let mut icmp = vec![3, code, 0, 0, 0, 0, 0, 0];
        icmp.extend(&sent[14..42]);
        let s = !checksum::data(&icmp);
        icmp[2..4].copy_from_slice(&s.to_be_bytes());
        f.extend(icmp);
        w.to_a.borrow_mut().push_back((0, f));
        for _ in 0..50 {
            w.shared.now.set(w.shared.now.get() + 100 * MS);
            w.a.home.1.set(0);
            w.a.tick(false);
            w.to_b.borrow_mut().clear(); // b is silent
        }
        assert!(!w.a.connecting(x), "ICMP 3/{code}: five seconds later the program still waits");
        assert_eq!(w.a.error(x), error);
    }
}

/// The other machine is gone (power cut). The program asked to be told (SO_KEEPALIVE: after 10 s, 3 times), and is
/// told after 40 s. But "the other said something" is noted for every packet that finds the connection, also one that
/// is thrown away for its numbers: a stranger who sends any nonsense with the right addresses every few seconds keeps
/// a dead connection "alive" for ever, and what was written is sent again for ever.
#[test]
fn nonsense_keeps_the_dead_alive() {
    for stranger in [false, true] {
        let mut w = world(29);
        let (x, _, port, seq, _) = {
            let (x, y, _) = w.pair(80);
            w.a.write(x, 10, |_, b| { b.fill(1); true }).unwrap();
            let (seq, ack, ..) = w.to_b.borrow().iter().filter_map(|f| seen(&f.1)).find(|s| s.3 == 10).unwrap();
            w.run(50 * MS);
            (x, y, w.a.names(x).0.1, seq, ack)
        };
        w.a.set_alive(x, Some((10, 3)));
        let card = w.a.card_address();
        for n in 0..3000 {
            w.shared.now.set(w.shared.now.get() + 100 * MS);
            w.a.home.1.set(0);
            w.a.tick(false);
            w.to_b.borrow_mut().clear(); // b is dead
            if stranger && n % 50 == 0 {
                // From b's address, with numbers that are far from right.
                w.to_a.borrow_mut().push_back((0, tcp((THERE, 80), (HERE, port), seq.wrapping_add(0x4000_0000), 77, 0x10, &[], card)));
            }
        }
        assert!(!w.a.talks(x), "five minutes after the other died{}, the program has not been told", if stranger { ", with a stranger's nonsense every 5 s" } else { "" });
    }
}
