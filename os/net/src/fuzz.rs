//! Two machines that talk, programs that do odd things, and a stranger who sends frames that
//! are almost right. One world lives through all of it, so what leaks shows. `SEED=2 FRAMES=5000000 ./try.sh fuzz::`
use super::found::{seen, tcp};
use super::*;
use smoltcp::wire::checksum;
use std::collections::BTreeMap as HashMap;

struct Side {
    talks: Vec<usize>,
    doors: Vec<usize>,
    udps: Vec<usize>,
    up: bool,
}

fn fix_sums(f: &mut [u8]) {
    if f.len() < 34 || f[12..14] != [8, 0] {
        return;
    }
    let head = ((f[14] & 15) as usize * 4).clamp(20, f.len() - 14);
    f[24..26].fill(0);
    let s = !checksum::data(&f[14..14 + head]);
    f[24..26].copy_from_slice(&s.to_be_bytes());
    let body = 14 + head;
    let at = match f[23] { 6 => body + 16, 17 => body + 6, 1 | 2 => body + 2, _ => return };
    if f.len() < at + 2 || u16::from_be_bytes([f[20], f[21]]) & 0x3fff != 0 {
        return;
    }
    f[at..at + 2].fill(0);
    let size = (f.len() - body) as u16;
    let s = match f[23] {
        6 | 17 => !checksum::combine(&[f[23] as u16, size, checksum::data(&f[26..34]), checksum::data(&f[body..])]),
        _ => !checksum::data(&f[body..]),
    };
    f[at..at + 2].copy_from_slice(&s.to_be_bytes());
}

#[test]
fn fuzz() {
    let env = |name: &str, or: u64| std::env::var(name).map_or(or, |v| v.parse().unwrap());
    let (seed, frames) = (env("SEED", 1), env("FRAMES", 300_000));
    let mut w = world(seed);
    if env("WRAP", 0) == 1 {
        w.shared.now.set((1u64 << 32) * MS - 20 * SECOND); // the 32 bit clock of milliseconds turns over soon
    }
    let luck = w.shared.luck.clone();
    let r = |n: u64| luck.next() % n.max(1);
    let cards = [w.a.card_address(), w.b.card_address()];
    let mut sides = [Side { talks: vec![], doors: vec![], udps: vec![], up: false }, Side { talks: vec![], doors: vec![], udps: vec![], up: false }];
    let mut known: Vec<Vec<u8>> = vec![];
    let mut numbers: HashMap<(u16, u16, bool), (u32, u32)> = HashMap::new(); // by ports and direction: next seq, ack
    let mut asked: [Option<(Ipv4Address, u16, [u8; 8])>; 2] = [None, None]; // the last question for the time
    let group = Ipv4Address::new(239, 255, 255, 250);
    let (mut dates, mut epochs, mut sent) = (0u64, 0u64, 0u64);
    let (mut came_in, mut read, mut errors) = (0u64, 0u64, HashMap::<isize, u64>::new());
    for net in [&mut w.a, &mut w.b] {
        net.dhcp.ends = u64::MAX / 2;
    }
    let mut n = 0;
    while sent < frames {
        n += 1;
        // ----- what goes over the wire is looked at -----
        for (q, to_b) in [(&w.to_a, false), (&w.to_b, true)] {
            for f in q.borrow().iter().rev().take(4) {
                if let Some((seq, ack, flags, size)) = seen(&f.1) {
                    let ports = (u16::from_be_bytes([f.1[34], f.1[35]]), u16::from_be_bytes([f.1[36], f.1[37]]));
                    numbers.insert((ports.0, ports.1, to_b), (seq.wrapping_add(size as u32 + (flags & 3 != 0) as u32), ack));
                } else if f.1.len() >= 90 && f.1[12..14] == [8, 0] && f.1[23] == 17 && f.1[36..38] == [0, 123] {
                    asked[!to_b as usize] = Some((Ipv4Address::new(f.1[30], f.1[31], f.1[32], f.1[33]), u16::from_be_bytes([f.1[34], f.1[35]]), f.1[82..90].try_into().unwrap()));
                }
                if r(8) == 0 {
                    known.push(f.1.clone());
                }
            }
        }
        if known.len() > 300 {
            known.drain(..150);
        }
        if numbers.len() > 2000 {
            numbers.clear();
        }
        // ----- the stranger -----
        for _ in 0..r(4) {
            let t = r(2) as usize; // whom it is for
            let (me, other) = ([HERE, THERE][t], [THERE, HERE][t]);
            let net = if t == 0 { &w.a } else { &w.b };
            let mine = net.place().0.address;
            let odd = |a: Ipv4Address| match r(12) {
                0 => Ipv4Address::BROADCAST,
                1 => NOWHERE,
                2 => Ipv4Address::new(127, 0, 0, 1),
                3 => mine,
                4 => group,
                5 => Ipv4Address::new(10, 0, 0, 255),
                6 => Ipv4Address::from_bits(r(1 << 32) as u32),
                7 => Ipv4Address::new(10, 0, 0, r(256) as u8),
                _ => a,
            };
            let near = |x: u32| x.wrapping_add(match r(10) {
                0 => 1,
                1 => u32::MAX,
                2 => r(3000) as u32,
                3 => (r(3000) as u32).wrapping_neg(),
                4 => r(200_000) as u32,
                5 => (r(200_000) as u32).wrapping_neg(),
                6 => r(1 << 32) as u32,
                7 => 1 << 31,
                _ => 0,
            });
            let bytes = |n: u64| (0..n).map(|_| luck.next() as u8).collect::<Vec<u8>>();
            let mut f = match r(12) {
                // a segment that fits a connection, or almost
                0..=3 if !numbers.is_empty() => {
                    let keys: Vec<_> = numbers.keys().filter(|k| k.2 == (t == 1)).copied().collect();
                    if keys.is_empty() { continue }
                    let k = keys[r(keys.len() as u64) as usize];
                    let (seq, ack) = numbers[&k];
                    let flags = match r(8) { 0 => 4, 1 => 0x14, 2 => 2, 3 => 0x12, 4 => 0x11, 5 => luck.next() as u8, _ => 0x10 };
                    let size = match r(4) { 0 => 0, 1 => r(20), 2 => 1460, _ => r(1461) };
                    let mut f = tcp((odd(other), k.0), (odd(me), k.1), near(seq), near(ack), flags, &bytes(size), cards[t]);
                    if r(3) == 0 {
                        // options, sensible ones and others
                        let opts: Vec<u8> = match r(6) {
                            0 => vec![2, 4, 0, 0, 3, 3, 15, 1],
                            1 => vec![3, 3, 255, 1, 4, 2, 0, 0],
                            2 => vec![8, 10, 0, 0, 0, 0, 0xff, 0xff, 0xff, 0xff, 1, 1],
                            3 => vec![5, 10, 0, 0, 0, 1, 0, 0, 0, 2, 1, 1],
                            4 => vec![2, 0, 0, 0],
                            _ => bytes(4 * (1 + r(10))),
                        };
                        let opts = &opts[..opts.len() & !3];
                        f.splice(54..54, opts.iter().copied());
                        f[46] = ((5 + opts.len() / 4) as u8) << 4;
                        let whole = (f.len() - 14) as u16;
                        f[16..18].copy_from_slice(&whole.to_be_bytes());
                    }
                    f
                }
                // a knock
                4 => tcp((odd(Ipv4Address::from_bits(0x0b00_0000 + r(5000) as u32)), r(65536) as u16), (me, [80, 81, 3702, r(65536) as u16][r(4) as usize]), r(1 << 32) as u32, 0, 2, &bytes(r(3) * r(100)), cards[t]),
                // pieces of datagrams
                5 | 6 => {
                    let at = match r(5) { 0 => 0, 1 => 8189, 2 => r(8192), 3 => r(2100), _ => r(4) * 185 };
                    let more = r(3) != 0;
                    let size = match r(4) { 0 => 1480, 1 => 8 * r(186), 2 => r(1481), _ => 8 };
                    let mut f = cards[t].to_vec();
                    f.extend([2, 0, 0, 0, 0, 77, 8, 0]);
                    f.extend(udp::ip_head(odd(other), odd(me), if r(20) == 0 { 6 } else { 17 }, 20 + size as usize, r(4) as u16, (more as u16) << 13 | at as u16, 64));
                    let mut body = bytes(size);
                    if at == 0 && body.len() >= 8 {
                        body[..8].copy_from_slice(&[9, 9, 0x0e, 0x76, (r(70) as u8), r(256) as u8, 0, 0]);
                    }
                    f.extend(body);
                    f
                }
                // who is where
                7 => {
                    let mut f = if r(2) == 0 { cards[t].to_vec() } else { vec![0xff; 6] };
                    let card = [2 * r(2) as u8, 0, 0, 0, r(3) as u8, r(256) as u8];
                    f.extend(card);
                    f.extend([8, 6, 0, 1, 8, 0, 6, 4, 0, 1 + r(2) as u8]);
                    f.extend(card);
                    f.extend(if r(2) == 0 { ROUTER } else { odd(Ipv4Address::new(10, 0, 0, r(256) as u8)) }.octets());
                    f.extend([0; 6]);
                    f.extend(odd(me).octets());
                    f
                }
                // an address
                8 => {
                    let from = Ipv4Address::new(10, 0, 0, 1 + r(2) as u8);
                    let say = DhcpRepr {
                        message_type: [Say::Offer, Say::Ack, Say::Ack, Say::Nak, Say::Discover][r(5) as usize],
                        transaction_id: if r(8) == 0 { r(1 << 32) as u32 } else { net.dhcp.number },
                        secs: 0,
                        client_hardware_address: EthernetAddress(cards[t]),
                        client_ip: NOWHERE,
                        your_ip: if r(4) == 0 { odd(me) } else { me },
                        server_ip: NOWHERE,
                        router: [None, Some(ROUTER), Some(ROUTER), Some(odd(ROUTER))][r(4) as usize],
                        subnet_mask: [None, Some(MASK), Some(MASK), Some(MASK), Some(NOWHERE), Some(Ipv4Address::BROADCAST), Some(Ipv4Address::new(255, 0, 255, 0)), Some(Ipv4Address::new(255, 255, 0, 0))][r(8) as usize],
                        relay_agent_ip: NOWHERE,
                        broadcast: false,
                        requested_ip: None,
                        client_identifier: None,
                        server_identifier: if r(8) == 0 { None } else { Some(from) },
                        parameter_request_list: None,
                        dns_servers: None,
                        max_size: None,
                        lease_duration: [None, Some(0), Some(1), Some(61), Some(3600), Some(3600), Some(u32::MAX)][r(7) as usize],
                        renew_duration: None,
                        rebind_duration: None,
                        additional_options: &[smoltcp::wire::DhcpOption { kind: 42, data: &[10, 0, 0, 1, 10, 0, 0, 1, 9][..r(10) as usize] }, smoltcp::wire::DhcpOption { kind: 6, data: &[10, 0, 0, 1, 1, 1, 1, 1, 8, 8, 8, 8, 9, 9, 9, 9, 7][..r(18) as usize] }],
                    };
                    let mut b = vec![0; 28 + say.buffer_len()];
                    say.emit(&mut DhcpPacket::new_unchecked(&mut b[28..])).unwrap();
                    udp::wrap(&mut b, (from, 67), ([Ipv4Address::BROADCAST, me][r(2) as usize], 68), 64);
                    let mut f = cards[t].to_vec();
                    f.extend([2, 0, 0, 0, 0, 1, 8, 0]);
                    f.extend(b);
                    f
                }
                // the time
                9 => {
                    let Some((whom, port, word)) = asked[t] else { continue };
                    let mut b = vec![0; 28 + 48];
                    let s = match r(6) { 0 => 0, 1 => u32::MAX, 2 => 1 << 31, 3 => r(1 << 32) as u32, _ => (1_800_000_000u64 + 2_208_988_800) as u32 };
                    b[28] = [0x24, 0x24, 0x24, 0xe4, 0x23, luck.next() as u8][r(6) as usize];
                    b[29] = [1, 2, 3, 0, 16, 255][r(6) as usize];
                    b[28 + 24..28 + 32].copy_from_slice(&word);
                    b[28 + 32..28 + 36].copy_from_slice(&near(s).to_be_bytes());
                    b[28 + 40..28 + 44].copy_from_slice(&s.to_be_bytes());
                    b[28 + 44..28 + 48].copy_from_slice(&(r([1000, 1 << 32][r(2) as usize]) as u32).to_be_bytes());
                    udp::wrap(&mut b, (if r(8) == 0 { ROUTER } else { whom }, 123), (me, port), 64);
                    let mut f = cards[t].to_vec();
                    f.extend([2, 0, 0, 0, 0, 1, 8, 0]);
                    f.extend(b);
                    f
                }
                // pings, complaints, and the switch's questions
                10 => {
                    let sort = 1 + r(2) as u8;
                    let mut body = match (sort, r(5)) {
                        (1, 0) => { let mut b = vec![8, 0, 0, 0, 1, 2, 3, 4]; b.extend(bytes(r(1473))); b }
                        (1, 1) => { let mut b = vec![3, r(16) as u8, 0, 0, 0, 0, 5, 0]; b.extend(known.get(r(known.len() as u64) as usize).map_or(vec![], |k| k[14.min(k.len())..k.len().min(14 + 28 + r(30) as usize)].to_vec())); b }
                        (2, 0) => vec![0x11, r(256) as u8, 0, 0, 0, 0, 0, 0],
                        (2, 1) => { let mut b = vec![0x11, r(256) as u8, 0, 0]; b.extend(group.octets()); b }
                        (2, 2) => { let mut b = vec![[0x16, 0x17, 0x12, 0x22][r(4) as usize], 0, 0, 0]; b.extend(group.octets()); b.extend(bytes(r(8))); b }
                        _ => bytes(r(64)),
                    };
                    body.truncate(1480);
                    let to = if sort == 2 { [Ipv4Address::new(224, 0, 0, 1), group, me][r(3) as usize] } else { odd(me) };
                    let mut f = cards[t].to_vec();
                    f.extend([2, 0, 0, 0, 0, 1, 8, 0]);
                    f.extend(udp::ip_head(odd(other), to, sort, 20 + body.len(), 7, 0, 1));
                    f.extend(body);
                    f
                }
                _ if !known.is_empty() => known[r(known.len() as u64) as usize].clone(),
                _ => continue,
            };
            // and what else may be wrong with it
            if r(3) == 0 {
                for _ in 0..1 + r(3) {
                    let at = r(f.len() as u64) as usize;
                    f[at] = match r(3) { 0 => luck.next() as u8, 1 => f[at] ^ 1 << r(8), _ => [0, 0xff, 0x45, 0x4f, 0x50, 0xf0][r(6) as usize] };
                }
            }
            if r(12) == 0 {
                f.truncate(r(f.len() as u64 + 1) as usize);
            }
            if r(40) == 0 {
                f.extend(bytes(r(1514u64.saturating_sub(f.len() as u64) + 1)));
            }
            if r(40) == 0 {
                f = bytes(r(1515));
            }
            if r(6) != 0 {
                fix_sums(&mut f);
            }
            [&w.to_a, &w.to_b][t].borrow_mut().push_front((0, f));
            sent += 1;
        }
        // ----- time passes -----
        let most = match r(400) { 0 => r(4000) * SECOND, 1..=4 => r(20) * SECOND, 5..=50 => r(300) * MS, _ => r(3 * MS) };
        let end = w.shared.now.get() + most.max(1000);
        while w.shared.now.get() < end {
            let arrives = [&w.to_a, &w.to_b].map(|f| f.borrow().front().map_or(u64::MAX, |f| f.0));
            let next = w.a.until().min(w.b.until()).min(arrives[0]).min(arrives[1]);
            let now = w.shared.now.get();
            w.shared.now.set(next.clamp(now + 1000, end.max(now + 1000)));
            w.shared.steps.set(if r(4) == 0 { 1 + r(30) } else { 1000 });
            for (net, side) in [&mut w.a, &mut w.b].into_iter().zip(&sides) {
                net.home.1.set(0);
                net.tick(side.up);
            }
        }
        // ----- the programs -----
        for t in 0..2 {
            let (net, side) = (if t == 0 { &mut w.a } else { &mut w.b }, &mut sides[t]);
            let other = [THERE, HERE][t];
            if r(5) == 0 {
                while net.news().is_some() {}
            }
            if net.date().is_some() {
                dates += 1;
            }
            let pick = |v: &Vec<usize>| (!v.is_empty()).then(|| r(v.len() as u64) as usize);
            match r(60) {
                0 if side.talks.len() < 40 => {
                    if let Ok(x) = net.open(false) {
                        if r(4) == 0 { let _ = net.bind(x, (NOWHERE, [0, 80, 5000 + r(8) as u16][r(3) as usize])); }
                        match net.connect(x, ([other, other, other, Ipv4Address::new(10, 0, 0, 99), Ipv4Address::new(1, 1, 1, 1)][r(5) as usize], [80, 80, 81, 82][r(4) as usize])) {
                            Ok(()) => side.talks.push(x),
                            Err(_) => net.close(x),
                        }
                    }
                }
                1 if side.doors.len() < 3 => {
                    if let Ok(d) = net.open(false) {
                        let _ = net.bind(d, ([NOWHERE, net.place().0.address][r(2) as usize], [80, 81, 0][r(3) as usize]));
                        match net.listen(d, r(200) as usize) { Ok(()) => side.doors.push(d), Err(_) => net.close(d) }
                    }
                }
                2 if side.udps.len() < 6 => {
                    if let Ok(u) = net.open(true) {
                        net.set_shares(u, r(2) == 0);
                        let _ = net.bind(u, ([NOWHERE, NOWHERE, group][r(3) as usize], [3702, 3702, 0][r(3) as usize]));
                        if r(2) == 0 { let _ = net.set_group(u, group, true); }
                        if r(4) == 0 { let _ = net.connect(u, (other, 3702)); }
                        side.udps.push(u);
                    }
                }
                3..=5 => for d in side.doors.clone() {
                    while let Some(y) = net.accept(d) {
                        came_in += 1;
                        if r(6) == 0 { net.close(y) } else { side.talks.push(y) }
                    }
                },
                6..=20 => if let Some(k) = pick(&side.talks) {
                    let _ = net.write(side.talks[k], [1, 100, 3000, 70_000, 200_000][r(5) as usize], |_, b| { b.fill(3); r(200) != 0 });
                },
                21..=35 => if let Some(k) = pick(&side.talks) {
                    match net.read(side.talks[k], [0, 1, 1000, 100_000, 300_000][r(5) as usize], r(8) == 0, |_, _| r(200) != 0) {
                        Ok(n) => read += n as u64,
                        Err(e) => *errors.entry(e).or_default() += 1,
                    }
                },
                36 | 37 => if let Some(k) = pick(&side.talks) {
                    let _ = net.shut(side.talks[k], r(2) == 0, r(2) == 0);
                },
                38 | 39 => if let Some(k) = pick(&side.talks) {
                    let i = side.talks.swap_remove(k);
                    if r(3) == 0 { net.abort(i) } else { net.close(i) }
                },
                40 => if let Some(k) = pick(&side.talks) {
                    net.set_alive(side.talks[k], [None, Some((1, 1)), Some((30, 3)), Some((1, 127)), Some((32767, 127))][r(5) as usize]);
                    net.set_nodelay(side.talks[k], r(2) == 0);
                    let i = side.talks[k];
                    let _ = (net.ready(i), net.error(i), net.names(i), net.connecting(i), net.talks(i), net.unread(i));
                },
                41 if r(10) == 0 => if let Some(k) = pick(&side.doors) {
                    net.close(side.doors.swap_remove(k));
                },
                42..=46 => if let Some(k) = pick(&side.udps) {
                    let to = [(other, 3702), (group, 3702), (Ipv4Address::BROADCAST, 3702), (Ipv4Address::new(10, 0, 0, 98), 1), (Ipv4Address::new(8, 8, 8, 8), 53)][r(5) as usize];
                    let _ = net.write_to(side.udps[k], if r(5) == 0 { None } else { Some(to) }, [0, 10, 1472, 1473, 9000, 16000, 65507][r(7) as usize], |_, b| { b.fill(4); r(300) != 0 });
                },
                47..=50 => if let Some(k) = pick(&side.udps) {
                    let _ = net.read_from(side.udps[k], [0, 10, 70_000][r(3) as usize], r(8) == 0, |_, _| r(300) != 0);
                    let _ = (net.ready(side.udps[k]), net.unread(side.udps[k]));
                },
                51 if r(4) == 0 => if let Some(k) = pick(&side.udps) {
                    if r(2) == 0 { let _ = net.set_group(side.udps[k], group, r(2) == 0); } else { net.close(side.udps.swap_remove(k)) }
                },
                52 if r(30) == 0 => side.up = !side.up,
                53 if r(50) == 0 => net.time.next = 0,
                54 if r(100) == 0 => w.shared.bad.set([Bad::default(), Bad { lose: 20, double: 20, late: 10, spoil: 50 }, Bad { lose: 3, ..Bad::default() }, Bad { lose: 1, ..Bad::default() }][r(4) as usize]),
                _ => {}
            }
        }
        if n % 500 == 0 {
            w.audit();
        }
        // ----- now and then all let go, and nothing may be left -----
        if n % 40_000 == 0 || sent >= frames {
            epochs += 1;
            w.shared.bad.set(Bad::default());
            w.shared.steps.set(1000);
            for (net, side) in [&mut w.a, &mut w.b].into_iter().zip(&mut sides) {
                for i in side.talks.drain(..).chain(side.udps.drain(..)) {
                    net.close(i);
                }
                for d in side.doors.drain(..) {
                    while let Some(y) = net.accept(d) {
                        net.close(y);
                    }
                    net.close(d);
                }
                side.up = false;
            }
            // Back where they were, as when the router gives the old address again.
            for (net, address) in [(&mut w.a, HERE), (&mut w.b, THERE)] {
                net.tick(false);
                net.dhcp.place = Place { address, mask: MASK, router: Some(ROUTER) };
                net.dhcp.ends = u64::MAX / 2;
                net.dhcp.next = u64::MAX;
                net.moved();
            }
            w.run(400 * SECOND);
            w.audit();
            assert_eq!((w.a.in_use().0, w.b.in_use().0), (0, 0), "sockets are left after all were closed (epoch {epochs}): {:?} {:?}", w.a, w.b);
            let blocks = |net: &Machine| (net.blocks_free, net.small_free);
            let (a, b) = (blocks(&w.a), blocks(&w.b));
            assert_eq!(a.0 + b.0 + (a.1 + b.1) / (BLOCK / SMALL), w.shared.made.get(), "blocks are lost: {a:?} {b:?}");
            // And all still works.
            let (x, y, door) = w.pair(443);
            w.a.write(x, 5, |_, _| true).unwrap();
            w.run(SECOND);
            assert_eq!(w.b.unread(y), 5);
            [x].into_iter().for_each(|i| w.a.close(i));
            [y, door].into_iter().for_each(|i| w.b.close(i));
            w.run(100 * SECOND);
            numbers.clear();
        }
    }
    println!("seed {seed}: {sent} frames, {epochs} times all closed, {dates} times told, {} blocks, {} days went by, {came_in} came in, {read} bytes read, errors {errors:?}",
        w.shared.made.get(), w.shared.now.get() / SECOND / 86400);
}
