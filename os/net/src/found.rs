//! What a review found: each of these failed once.
use super::*;
use smoltcp::wire::checksum;

fn ether(to: [u8; 6], sort: [u8; 2]) -> Vec<u8> {
    let mut f = to.to_vec();
    f.extend([2, 0, 0, 0, 0, 77]);
    f.extend(sort);
    f
}

pub fn tcp(from: Address, to: Address, seq: u32, ack: u32, flags: u8, data: &[u8], card: [u8; 6]) -> Vec<u8> {
    let mut f = ether(card, [8, 0]);
    f.extend(udp::ip_head(from.0, to.0, 6, 40 + data.len(), 0, 0x4000, 64));
    let mut t = vec![0; 20];
    t[..2].copy_from_slice(&from.1.to_be_bytes());
    t[2..4].copy_from_slice(&to.1.to_be_bytes());
    t[4..8].copy_from_slice(&seq.to_be_bytes());
    t[8..12].copy_from_slice(&ack.to_be_bytes());
    (t[12], t[13], t[14]) = (0x50, flags, 0x20);
    t.extend(data);
    let s = !checksum::combine(&[6, t.len() as u16, checksum::data(&f[26..34]), checksum::data(&t)]);
    t[16..18].copy_from_slice(&s.to_be_bytes());
    f.extend(t);
    f
}

/// (seq, ack, flags, payload size) of a TCP frame.
pub fn seen(f: &[u8]) -> Option<(u32, u32, u8, usize)> {
    if f.len() < 54 || f[12..14] != [8, 0] || f[23] != 6 {
        return None;
    }
    let n = |at: usize| u32::from_be_bytes(f[at..at + 4].try_into().unwrap());
    let whole = u16::from_be_bytes([f[16], f[17]]) as usize;
    Some((n(38), n(42), f[47], whole.checked_sub(20 + (f[46] >> 4) as usize * 4)?))
}

/// A connection a to b in which a has sent 10 bytes: (x, y, a's port, a's next seq, b's next seq).
fn talking(w: &mut World) -> (usize, usize, u16, u32, u32) {
    let (x, y, _) = w.pair(80);
    w.a.write(x, 10, |_, b| { b.fill(1); true }).unwrap();
    let (seq, ack, ..) = w.to_b.borrow().iter().filter_map(|f| seen(&f.1)).find(|s| s.3 == 10).expect("the ten bytes");
    w.run(50 * MS);
    assert_eq!(w.b.unread(y), 10);
    (x, y, w.a.names(x).0.1, seq.wrapping_add(10), ack)
}

/// RFC 5961 3.2, and Linux (tcp_validate_incoming): only a RST with exactly the next number ends a connection. One that
/// is only somewhere in the window gets a challenge ACK. Here any of 2^32 / 128 KB = 32768 guesses ends it.
#[test]
fn a_guessed_reset() {
    let mut w = world(1);
    let (_, y, port, seq, _) = talking(&mut w);
    let card = w.b.card_address();
    w.to_b.borrow_mut().push_front((0, tcp((HERE, port), (THERE, 80), seq.wrapping_add(50_000), 0, 4, &[], card)));
    w.run(5 * MS);
    assert!(w.b.talks(y) && w.b.error(y) == 0, "a RST 50000 bytes off the mark ended the connection");
}

/// A segment that was overtaken by a later one carries an older ACK. Linux takes its data (tcp_ack: old_ack), RFC 9293
/// 3.10.7.4 says the ACK "can be ignored", not the segment. Here the whole segment is dropped, and comes again only
/// after a timeout or three more.
#[test]
fn an_overtaken_segment() {
    let mut w = world(2);
    let (x, y, port, seq, ack) = talking(&mut w);
    w.b.write(y, 100, |_, _| true).unwrap();
    w.run(50 * MS); // a has acknowledged the 100
    assert_eq!(w.a.unread(x), 100);
    let card = w.b.card_address();
    w.to_b.borrow_mut().push_front((0, tcp((HERE, port), (THERE, 80), seq, ack, 0x10, &[7; 50], card)));
    w.run(MS);
    assert_eq!(w.b.unread(y), 60, "the data of a segment with an older ACK was thrown away");
}

fn arp_request(from: Ipv4Address, card: [u8; 6], to: Ipv4Address) -> Vec<u8> {
    let mut f = ether([0xff; 6], [8, 6]);
    f[6..12].copy_from_slice(&card);
    f.extend([0, 1, 8, 0, 6, 4, 0, 1]);
    f.extend(card);
    f.extend(from.octets());
    f.extend([0; 6]);
    f.extend(to.octets());
    f
}

/// Neighbours that asked for us once and then say nothing are all asked again, and all given up, in the same visit:
/// one frame each, and one walk over all sockets each. `enough` is not asked.
#[test]
fn many_neighbours_fall_silent() {
    for (bits, count) in [(24, 250u32), (22, 1000)] {
        let mut w = world(3);
        let mask = Ipv4Address::from_bits(u32::MAX << (32 - bits));
        w.a.dhcp.place = Place { address: HERE, mask, router: Some(ROUTER) };
        w.a.moved();
        w.a.card = In(w.shared.clone(), w.to_a.clone(), None);
        w.a.wire.out.3 = 100_000; // a card that always has room
        for n in 0..count {
            let from = Ipv4Address::from_bits(HERE.to_bits() + 10 + n);
            w.to_a.borrow_mut().push_back((0, arp_request(from, [2, 0, 0, 1, (n >> 8) as u8, n as u8], HERE)));
        }
        w.shared.steps.set(u64::MAX);
        let (mut worst, mut frames, mut calls) = (std::time::Duration::ZERO, 0, 0);
        let end = w.shared.now.get() + 70 * SECOND;
        while w.shared.now.get() < end {
            let next = w.a.until().min(w.to_a.borrow().front().map_or(u64::MAX, |f| f.0));
            w.shared.now.set(next.clamp(w.shared.now.get() + MS, end)); // a kernel's clock ticks every millisecond
            let before = w.to_b.borrow().len();
            let since = std::time::Instant::now();
            w.a.tick(false);
            let took = since.elapsed();
            calls += 1;
            if w.shared.now.get() > 6 * SECOND {
                (worst, frames) = (worst.max(took), frames.max(w.to_b.borrow().len() - before));
            }
            w.to_b.borrow_mut().clear();
        }
        println!("/{bits}, {count} silent neighbours: the longest of {calls} visits took {worst:?} on this machine; one visit sent {frames} frames");
        assert!(frames <= 32, "{frames} frames in one visit");
    }
}

/// A router on the way says that our packets are too large (ICMP 3/4): what was lost goes out again in smaller ones, and
/// everything arrives. One who only guesses, and quotes what is not on its way, changes nothing.
#[test]
fn a_narrow_way() {
    for real in [true, false] {
        let mut w = world(4);
        let (x, y, port, seq, _) = talking(&mut w);
        let card = w.a.card_address();
        w.a.write(x, 20_000, |_, _| true).unwrap();
        w.to_b.borrow_mut().retain(|f| f.1.len() < 1414);
        let mut f = ether(card, [8, 0]);
        let quoted = tcp((HERE, port), (THERE, 80), if real { seq } else { seq.wrapping_add(1 << 20) }, 0, 0x10, &[], card);
        f.extend(udp::ip_head(ROUTER, HERE, 1, 20 + 8 + 28, 0, 0, 64));
        let mut icmp = vec![3, 4, 0, 0, 0, 0, (1400u16 >> 8) as u8, 1400u16 as u8];
        icmp.extend(&quoted[14..42]);
        let s = !checksum::data(&icmp);
        icmp[2..4].copy_from_slice(&s.to_be_bytes());
        f.extend(icmp);
        w.to_a.borrow_mut().push_front((0, f));
        let mut largest = 0;
        for _ in 0..60 {
            w.step(SECOND);
            for f in w.to_b.borrow().iter().filter(|f| f.1[12..14] == [8, 0] && f.1[23] == 6) {
                largest = largest.max(f.1.len() - 14);
            }
        }
        assert_eq!(w.b.unread(y), 20_010);
        assert_eq!(largest, if real { 1400 } else { 1500 });
    }
}

/// Two routers give addresses. We asked the first for its offer; what the second says then is not for us (RFC 2131
/// 4.4.1, and udhcpc and dhclient look at who answers).
#[test]
fn another_router_says_no() {
    let me = [2, 0, 0, 0, 0, 2];
    let said = |d: &mut Dhcp, what: Say, from: Ipv4Address, gives: Ipv4Address| {
        let say = DhcpRepr {
            message_type: what, transaction_id: d.number, secs: 0, client_hardware_address: EthernetAddress(me), client_ip: NOWHERE,
            your_ip: gives, server_ip: NOWHERE, router: Some(from), subnet_mask: Some(MASK), relay_agent_ip: NOWHERE, broadcast: false,
            requested_ip: None, client_identifier: None, server_identifier: Some(from), parameter_request_list: None, dns_servers: None,
            max_size: None, lease_duration: Some(3600), renew_duration: None, rebind_duration: None, additional_options: &[],
        };
        let mut b = vec![0; say.buffer_len()];
        say.emit(&mut DhcpPacket::new_unchecked(&mut b[..])).unwrap();
        d.heard(&b, SECOND, 5, me)
    };
    let (first, second) = (Ipv4Address::new(10, 0, 0, 1), Ipv4Address::new(10, 0, 0, 9));
    for what in [Say::Nak, Say::Ack] {
        let mut d = Dhcp::new();
        d.link(true, SECOND, 1);
        let mut b = [0; 1472];
        d.tick(SECOND, 1, me, &mut b).unwrap();
        said(&mut d, Say::Offer, first, Ipv4Address::new(10, 0, 0, 50));
        assert_eq!(d.step, dhcp::Step::Take);
        let changed = said(&mut d, what, second, Ipv4Address::new(10, 66, 0, 50));
        assert!(!changed && d.step == dhcp::Step::Take, "{what:?} of a router that was not asked was taken: {:?}", d.place);
    }
}

/// A switch asks who still listens to which group (IGMP). The answer is due some seconds later, and nothing wakes us
/// for it: `until` does not know. Switches then stop passing the group on, and cameras are found no more.
#[test]
fn the_switch_asks_who_listens() {
    let mut w = world(5);
    let u = w.a.open(true).unwrap();
    let group = Ipv4Address::new(239, 255, 255, 250);
    w.a.set_group(u, group, true).unwrap();
    w.a.bind(u, (NOWHERE, 3702)).unwrap();
    w.run(SECOND);
    w.to_b.borrow_mut().clear();
    let all = Ipv4Address::new(224, 0, 0, 1);
    let mut f = ether([1, 0, 0x5e, 0, 0, 1], [8, 0]);
    f.extend(udp::ip_head(ROUTER, all, 2, 28, 0, 0, 1));
    let mut q = vec![0x11, 100, 0, 0, 0, 0, 0, 0];
    let s = !checksum::data(&q);
    q[2..4].copy_from_slice(&s.to_be_bytes());
    f.extend(q);
    w.to_a.borrow_mut().push_front((0, f));
    let mut told = false;
    for _ in 0..3000 {
        w.step(10 * MS);
        told |= w.to_b.borrow().iter().any(|f| f.1[12..14] == [8, 0] && f.1[23] == 2);
        w.to_b.borrow_mut().clear();
    }
    if !told {
        // That it is only the waking: anything that makes us send lets the answer out.
        let v = w.a.open(true).unwrap();
        w.a.set_group(v, Ipv4Address::new(239, 1, 2, 3), true).unwrap();
        let late = w.to_b.borrow().iter().filter(|f| f.1[23] == 2 && f.1[30..34] == group.octets()).count();
        assert_eq!(late, 1, "the answer is not even waiting");
    }
    assert!(told, "30 seconds after the question nobody has answered");
}

/// The router gives another address while a connection is open: the connection has to end and its place come back.
#[test]
fn another_address() {
    let mut w = world(6);
    let (x, _, _, _, _) = talking(&mut w);
    w.a.dhcp.place.address = Ipv4Address::new(10, 0, 0, 77);
    w.a.moved();
    w.run(3 * SECOND);
    assert!(w.a.ready(x) & 0x18 != 0, "the connection from the old address does not know: ready {:#x}", w.a.ready(x));
    w.a.close(x);
    w.run(130 * SECOND);
    w.a.audit();
    assert_eq!(w.a.in_use().0, 0);
}

/// Two of our machines on a wire that loses much, a lot in both directions: when both had to send again, each threw away
/// what the other said, and nothing went on for ever. `SEEDS=200 ./try.sh found::stand_still`
#[test]
fn stand_still() {
    const ALL: usize = 3_000_000;
    for seed in 0..std::env::var("SEEDS").map_or(40, |v| v.parse::<u64>().unwrap()) {
        let mut w = world(seed * 7919 + 1);
        w.shared.bad.set(Bad { lose: 20, ..Bad::default() });
        let (x, y, _) = w.pair(80);
        let (mut sent, mut got, mut last, mut since) = ([0; 2], [0; 2], [0; 2], w.shared.now.get());
        while got != [ALL; 2] {
            for (n, (net, i)) in [(&mut w.a, x), (&mut w.b, y)].into_iter().enumerate() {
                give(net, i, &mut sent[n], ALL, n, 70_000);
                get(net, i, &mut got[n], 1 - n, 10_000);
            }
            if got != last {
                (last, since) = (got, w.shared.now.get());
            }
            assert!(w.shared.now.get() - since < 300 * SECOND, "seed {seed}: nothing arrives any more, {got:?}");
            w.step(SECOND);
        }
    }
}

/// Three doors, and a stranger who knocks four times a second at them with made-up addresses. No door has its 192,
/// so nobody's old knock gives way; but together they hold all places that knocking may take, and nobody comes in.
#[test]
fn a_trickle_at_three_doors() {
    let mut w = world(7);
    let doors: Vec<usize> = [80, 443, 8554].into_iter().map(|port| {
        let d = w.b.open(false).unwrap();
        w.b.bind(d, (NOWHERE, port)).unwrap();
        w.b.listen(d, 64).unwrap();
        d
    }).collect();
    let me = w.b.card_address();
    let mut let_in = vec![];
    // Three minutes of a hundred knocks a second; every ten seconds somebody honest tries, as patiently as Linux does
    // (again after 1, 2, 4, 8 seconds).
    let rate = std::env::var("RATE").map_or(100, |v| v.parse::<u32>().unwrap());
    let (x0, _, _) = w.pair(9000); // so that they know each other's cards
    w.a.close(x0);
    for n in 0..180 * rate {
        let from = Ipv4Address::from_bits(0x0b00_0000 + n);
        w.to_b.borrow_mut().push_front((0, syn((from, 1000), (THERE, [80, 443, 8554][n as usize % 3]), me)));
        w.run(SECOND / rate as u64);
        w.to_a.borrow_mut().retain(|f| f.1[..6] == [2, 0, 0, 0, 0, 2]); // the router's side of the wire is not ours
        if n % (10 * rate) == 10 * rate - 1 {
            let x = w.a.open(false).unwrap();
            w.a.connect(x, (THERE, 80)).unwrap();
            let before = w.shared.now.get();
            let mut came = false;
            while !came && w.shared.now.get() - before < 20 * SECOND {
                let from = Ipv4Address::from_bits(0x0d00_0000 + (w.shared.now.get() / MS) as u32);
                w.to_b.borrow_mut().push_front((0, syn((from, 1000), (THERE, [80, 443, 8554][(w.shared.now.get() / MS) as usize % 3]), me)));
                w.run(SECOND / rate as u64);
                w.to_a.borrow_mut().retain(|f| f.1[..6] == [2, 0, 0, 0, 0, 2]);
                came = w.b.accept(doors[0]).map(|y| w.b.close(y)).is_some();
            }
            let_in.push(came);
            w.a.close(x);
        }
    }
    println!("an honest one came in within 20 s: {let_in:?}; sockets in use {:?}", w.b.in_use());
    w.audit();
    assert!(let_in.iter().all(|c| *c), "a hundred knocks a second kept honest ones out");
}

/// A knock that claims to come from the address of everyone in the house (10.0.0.255) is answered, to every machine
/// in the house, again and again for two minutes.
#[test]
fn a_knock_from_everyone() {
    let mut w = world(9);
    let door = w.b.open(false).unwrap();
    w.b.bind(door, (NOWHERE, 80)).unwrap();
    w.b.listen(door, 5).unwrap();
    let me = w.b.card_address();
    w.to_b.borrow_mut().push_front((0, syn((Ipv4Address::new(10, 0, 0, 255), 1000), (THERE, 80), me)));
    let mut to_all = 0;
    for _ in 0..130 {
        w.step(SECOND);
        to_all += w.to_a.borrow().iter().filter(|f| f.1[..6] == [0xff; 6] && f.1[12..14] == [8, 0] && f.1[23] == 6).count();
        w.to_a.borrow_mut().clear();
    }
    assert_eq!(to_all, 0, "answers to one made-up knock went to every machine in the house");
}
