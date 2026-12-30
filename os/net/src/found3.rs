//! What the second look at speed found: the app's own work on made-up lines. The ones that only measure are ignored:
//! `./try.sh --ignored found3::`.
use super::*;

fn env(name: &str, or: u64) -> u64 {
    std::env::var(name).ok().and_then(|x| x.parse().ok()).unwrap_or(or)
}

/// A camera: 25 pictures a second, 4 Mbit/s in all, every 50th a key frame of 200 kB.
pub struct Video {
    pub x: usize,
    pub y: usize,
    salt: usize,
    made: usize,
    sent: usize,
    got: usize,
    frames: VecDeque<(usize, u64)>, // where each ends, and when it was made
    n: u64,
    begin: u64,
    pub late: Vec<(u64, u64)>, // when made, and how long until all of it was read at the other end
}

impl Video {
    pub fn new(w: &mut World, port: u16, salt: usize) -> Self {
        let (x, y, _) = w.pair(port);
        Video { x, y, salt, made: 0, sent: 0, got: 0, frames: VecDeque::new(), n: 0, begin: w.shared.now.get() + salt as u64 * 237 * MS, late: vec![] }
    }

    pub fn turn(&mut self, w: &mut World) {
        let now = w.shared.now.get();
        while now >= self.begin + self.n * 40 * MS {
            self.made += if self.n % 50 == 0 { 200_000 } else { 800_000 / 49 };
            self.frames.push_back((self.made, self.begin + self.n * 40 * MS));
            self.n += 1;
        }
        give(&mut w.a, self.x, &mut self.sent, self.made, self.salt, 70_000);
        get(&mut w.b, self.y, &mut self.got, self.salt, 70_000);
        while self.frames.front().is_some_and(|f| f.0 <= self.got) {
            let (_, made) = self.frames.pop_front().unwrap();
            self.late.push((made, now - made));
        }
    }

    /// The middle, the 95th of 100 and the worst, in ms, of the pictures made in that time. What is not there yet counts as now.
    pub fn lateness(&self, w: &World, from: u64, to: u64) -> [u64; 3] {
        let now = w.shared.now.get();
        let mut l: Vec<u64> = self.late.iter().copied().chain(self.frames.iter().map(|f| (f.1, now - f.1))).filter(|f| f.0 >= from && f.0 < to).map(|f| f.1 / MS).collect();
        l.sort();
        if l.is_empty() { [0; 3] } else { [l[l.len() / 2], l[l.len() * 95 / 100], l[l.len() - 1]] }
    }
}

/// How long somebody else's packet would wait in the router now.
fn queue(w: &World) -> u64 {
    let (now, way) = (w.shared.now.get(), w.shared.way.get());
    w.to_b.borrow().back().map_or(0, |f| f.0.saturating_sub(now + way.long))
}

/// Somebody else in the house: an ordinary sender that grows until something is lost (Cubic, RFC 9438, without its
/// careful start), through the same router. Its packets are of no kind that we know, so `b` throws them away.
pub struct Cubic {
    window: f64,
    slow: bool,
    top: f64,
    since: u64,
    flying: usize,
    answers: VecDeque<(u64, bool)>,
    mends_until: u64,
    pub arrived: u64,
}

impl Cubic {
    pub fn new() -> Self {
        Cubic { window: 10.0, slow: true, top: 0.0, since: 0, flying: 0, answers: VecDeque::new(), mends_until: 0, arrived: 0 }
    }

    pub fn turn(&mut self, w: &mut World) {
        let (now, way) = (w.shared.now.get(), w.shared.way.get());
        while self.answers.front().is_some_and(|a| a.0 <= now) {
            let (_, there) = self.answers.pop_front().unwrap();
            self.flying -= 1;
            if there {
                self.arrived += 1514;
                if self.slow {
                    self.window += 1.0;
                } else {
                    let t = (now - self.since) as f64 / 1e9 - (self.top * 0.3 / 0.4).cbrt();
                    let goal = (0.4 * t * t * t + self.top).max(self.top * 0.7 + 3.0 * 0.3 / 1.7 * ((now - self.since) as f64 / (2.0 * way.long as f64)));
                    self.window += ((goal - self.window) / self.window).clamp(0.0, 0.5);
                }
            } else if now >= self.mends_until {
                (self.top, self.since, self.slow) = (self.window, now, false);
                self.window = (self.window * 0.7).max(2.0);
                self.mends_until = now + 2 * way.long + queue(w);
            }
        }
        let mut frame = vec![0u8; 1514];
        frame[12..14].copy_from_slice(&[0x88, 0xb5]);
        while (self.flying as f64) < self.window {
            let before = w.to_b.borrow().len();
            put(&w.shared, &w.to_b, &frame);
            let there = w.to_b.borrow().len() > before;
            let at = now + queue(w) + 2 * way.long;
            let i = self.answers.partition_point(|a| a.0 <= at);
            self.answers.insert(i, (at, there));
            self.flying += 1;
        }
    }
}

fn line(w: &World, mbit: u64, back_ms: u64, queue_ms: u64) {
    w.shared.way.set(Way { long: back_ms * MS / 2, speed: mbit * 1_000_000 / 8, queue: queue_ms * MS });
}

/// One camera to a phone, over lines as phones have them. How late the pictures are.
#[test]
#[ignore]
fn video_one() {
    for (mbit, back, q) in [(10, 50, 100), (6, 100, 200), (20, 150, 50)] {
        for lose in [0, 100, 30] {
            if env("ONLY", mbit * 1000 + lose) != mbit * 1000 + lose {
                continue;
            }
            let mut w = world(env("SEED", 1));
            line(&w, mbit, back, q);
            let mut v = Video::new(&mut w, 80, 0);
            w.shared.bad.set(Bad { lose, ..Bad::default() });
            let begin = w.shared.now.get();
            let (mut waits, mut looks) = (0, 0);
            while w.shared.now.get() < begin + 30 * SECOND {
                v.turn(&mut w);
                (waits, looks) = (waits + queue(&w), looks + 1);
                if env("SHOW", 0) > 0 && looks % env("SHOW", 0) == 0 {
                    println!("{} ms behind {} {:?}", (w.shared.now.get() - begin) / MS, v.made - v.got, w.a.slots[v.x].tcp.as_ref().unwrap());
                }
                w.step(MS);
            }
            println!("video {mbit:3} Mbit/s {back:3} ms queue {q:3} ms, one lost in {lose:3}: late {:?} ms (middle, 95 %, worst), queue {:.1} ms", v.lateness(&w, begin + 4 * SECOND, begin + 28 * SECOND), waits as f64 / looks as f64 / 1e6);
        }
    }
}

/// A Spoke: eight cameras over a home's line to the Hub. How late, how even, and how long the household waits.
#[test]
#[ignore]
fn video_spoke() {
    for (mbit, q) in [(50, 100), (50, 1000), (40, 1000), (30, 1000), (20, 300)] {
        for lose in [0, 100] {
            let mut w = world(env("SEED", 1));
            line(&w, mbit, 30, q);
            let mut v: Vec<_> = (0..8).map(|n| Video::new(&mut w, 80 + n, n as usize)).collect();
            w.shared.bad.set(Bad { lose, ..Bad::default() });
            let begin = w.shared.now.get();
            let (mut waits, mut most, mut looks) = (0, 0, 0);
            while w.shared.now.get() < begin + 30 * SECOND {
                v.iter_mut().for_each(|v| v.turn(&mut w));
                if w.shared.now.get() > begin + 4 * SECOND {
                    (waits, most, looks) = (waits + queue(&w), most.max(queue(&w)), looks + 1);
                }
                w.step(MS);
            }
            let l: Vec<_> = v.iter().map(|v| v.lateness(&w, begin + 4 * SECOND, begin + 28 * SECOND)).collect();
            println!("spoke {mbit:3} Mbit/s queue {q:4} ms, one lost in {lose:3}: middle {:?} 95 % {:?} worst {:?} ms, household waits {:.1} ms, at most {}", l.iter().map(|l| l[0]).collect::<Vec<_>>(), l.iter().map(|l| l[1]).collect::<Vec<_>>(), l.iter().map(|l| l[2]).max().unwrap(), waits as f64 / looks as f64 / 1e6, most / MS);
        }
    }
}

/// The way changes under a camera's stream (Wi-Fi to 4G and back): second by second, how late and how full the queue.
#[test]
#[ignore]
fn video_moves() {
    for (mbit, back, q) in [(6, 120, 300), (8, 80, 300), (20, 200, 100), (20, 60, 100)] {
        let mut w = world(env("SEED", 1));
        line(&w, 40, 20, 50);
        let mut v = Video::new(&mut w, 80, 0);
        let begin = w.shared.now.get();
        let (mut waits, mut looks, mut queues) = (0, 0, vec![]);
        for second in 0..40 {
            match second {
                10 => line(&w, mbit, back, q),
                25 => line(&w, 40, 20, 50),
                _ => {}
            }
            while w.shared.now.get() < begin + (second + 1) * SECOND {
                v.turn(&mut w);
                (waits, looks) = (waits + queue(&w), looks + 1);
                w.step(MS);
            }
            if env("SHOW", 0) > 0 {
                println!("{second} {:?}", w.a.slots[v.x].tcp.as_ref().unwrap());
            }
            queues.push(waits / looks / MS);
            (waits, looks) = (0, 0);
        }
        let text: String = (0..38).map(|s| format!(" {}/{}", v.lateness(&w, begin + s * SECOND, begin + (s + 1) * SECOND)[2], queues[s as usize])).collect();
        println!("40 Mbit/s 20 ms, at 10 s to {mbit} Mbit/s {back} ms queue {q} ms, at 25 s back; worst lateness/queue ms each second:\n {text}");
    }
}

/// With somebody else's long transfer on the same line: what each gets, and the queue.
#[test]
#[ignore]
fn with_cubic() {
    for (mbit, back, q) in [(20, 40, 25), (20, 40, 100), (20, 40, 400), (50, 30, 200), (5, 60, 1000)] {
        for ours in [1, 3] {
            let mut w = world(env("SEED", 1));
            line(&w, mbit, back, q);
            let pairs: Vec<_> = (0..ours).map(|n| w.pair(80 + n)).collect();
            let (mut sent, mut got) = (vec![0; ours as usize], vec![0; ours as usize]);
            w.a.wire.out.3 = usize::MAX; // the other's packets wait in the router, not in our card
            let mut other = Cubic::new();
            let begin = w.shared.now.get();
            let (mut half, mut other_half, mut waits, mut looks) = (vec![], 0, 0, 0);
            while w.shared.now.get() < begin + 40 * SECOND {
                for (n, (x, y, _)) in pairs.iter().enumerate() {
                    give(&mut w.a, *x, &mut sent[n], usize::MAX, n, 70_000);
                    get(&mut w.b, *y, &mut got[n], n, 70_000);
                }
                other.turn(&mut w);
                if half.is_empty() && w.shared.now.get() >= begin + 10 * SECOND {
                    (half, other_half) = (got.clone(), other.arrived);
                }
                if !half.is_empty() {
                    (waits, looks) = (waits + queue(&w), looks + 1);
                }
                w.step(MS);
            }
            let part: Vec<_> = got.iter().zip(&half).map(|(g, h)| (g - h) as f64 * 8.0 / 30e6).collect();
            println!("{mbit:3} Mbit/s {back:3} ms queue {q:4} ms: ours {part:.1?}, Cubic {:.1} Mbit/s, queue {:.0} ms", (other.arrived - other_half) as f64 * 8.0 / 30e6, waits as f64 / looks as f64 / 1e6);
        }
    }
}

/// Several long transfers of ours on one line, beginning one after another: what each gets in the last ten seconds, and
/// the queue. MBIT, BACK, QUEUE, MANY, SHOW.
#[test]
#[ignore]
fn own() {
    let lines = [(20, 40, 100), (5, 20, 300), (50, 30, 1000), (10, 60, 1000)];
    for (mbit, back, q) in if env("MBIT", 0) > 0 { vec![(env("MBIT", 0), env("BACK", 40), env("QUEUE", 100))] } else { lines.to_vec() } {
        for many in if env("MANY", 0) > 0 { vec![env("MANY", 0) as u16] } else { vec![2, 3, 8] } {
            let mut w = world(env("SEED", 1));
            line(&w, mbit, back, q);
            let pairs: Vec<_> = (0..many).map(|n| w.pair(80 + n)).collect();
            let (mut sent, mut got) = (vec![0; many as usize], vec![0; many as usize]);
            let begin = w.shared.now.get();
            let (mut half, mut waits, mut looks) = (vec![], 0, 0);
            while w.shared.now.get() < begin + 30 * SECOND {
                let now = w.shared.now.get();
                for (n, (x, y, _)) in pairs.iter().enumerate() {
                    if now >= begin + n as u64 * SECOND {
                        give(&mut w.a, *x, &mut sent[n], usize::MAX, n, 70_000);
                    }
                    get(&mut w.b, *y, &mut got[n], n, 70_000);
                }
                if half.is_empty() && now >= begin + 20 * SECOND {
                    half = got.clone();
                }
                if !half.is_empty() {
                    (waits, looks) = (waits + queue(&w), looks + 1);
                }
                if env("SHOW", 0) > 0 && (now - begin) / MS % env("SHOW", 0) == 0 {
                    pairs.iter().for_each(|p| println!("{} {:?}", (now - begin) / MS, w.a.slots[p.0].tcp.as_ref().unwrap()));
                }
                w.step(MS);
            }
            let part: Vec<_> = got.iter().zip(&half).map(|(g, h)| (g - h) as f64 * 8.0 / 10e6).collect();
            let (least, most) = (part.iter().cloned().fold(f64::MAX, f64::min), part.iter().cloned().fold(0.0, f64::max));
            println!("{mbit:3} Mbit/s {back:3} ms queue {q:4} ms, {many} of ours: {:.0} % used, least {least:.1} most {most:.1} Mbit/s, queue {:.0} ms", part.iter().sum::<f64>() * 100.0 / mbit as f64, waits as f64 / looks as f64 / 1e6);
        }
    }
}

/// What a packet costs on this machine (not a Pi): one long transfer, alone and beside many open connections that say
/// nothing, and thirty cameras at once. Time for both ends and the made-up wire together.
#[test]
#[ignore]
fn cpu() {
    for (others, senders, mbit) in if env("BYTES", 0) > 0 { vec![(0, 30, 400)] } else { vec![(0, 1, 0), (200, 1, 0), (0, 1, 50), (200, 1, 50), (0, 30, 400), (200, 30, 400)] } {
        let mut w = world(1);
        w.shared.way.set(Way { long: MS / 5, speed: mbit * 1_000_000 / 8, queue: 5 * MS });
        w.shared.steps.set(1 << 40);
        w.a.wire.out.3 = usize::MAX;
        w.b.wire.out.3 = usize::MAX;
        let door = w.b.open(false).unwrap();
        w.b.bind(door, (NOWHERE, 9)).unwrap();
        w.b.listen(door, 250).unwrap();
        let mut idle = vec![];
        for _ in 0..others {
            let x = w.a.open(false).unwrap();
            w.a.connect(x, (THERE, 9)).unwrap();
            w.run(MS);
            idle.push((x, w.b.accept(door).expect("it came in")));
        }
        let pairs: Vec<_> = (0..senders).map(|n| w.pair(80 + n)).collect();
        let (mut sent, mut got) = (vec![0; pairs.len()], vec![0; pairs.len()]);
        let (clock, begin, mut steps) = (std::time::Instant::now(), w.shared.now.get(), 0u64);
        while got.iter().sum::<usize>() < env("BYTES", 60_000_000) as usize {
            for (n, (x, y, _)) in pairs.iter().enumerate() {
                give(&mut w.a, *x, &mut sent[n], usize::MAX, n, 70_000);
                get(&mut w.b, *y, &mut got[n], n, 70_000);
            }
            w.step(MS);
            steps += 1;
        }
        let (took, all) = (clock.elapsed().as_nanos() as u64, got.iter().sum::<usize>() as u64);
        println!("{senders:2} sending at {:4.0} Mbit/s beside {others:3} silent ones: {:5} ns a packet of 1448, {:6} ns a visit", all as f64 * 8e3 / (w.shared.now.get() - begin) as f64, took * 1448 / all, took / steps / 2);
    }
}

/// The first seconds of a long transfer: how long the household waits behind its beginning, and how much is lost.
#[test]
#[ignore]
fn begins() {
    for (mbit, back, q) in [(20, 40, 100), (5, 20, 300), (50, 30, 1000), (10, 100, 50)] {
        let mut w = world(env("SEED", 1));
        line(&w, mbit, back, q);
        let (x, y, _) = w.pair(80);
        let (mut sent, mut got, begin) = (0, 0, w.shared.now.get());
        let (mut waits, mut most, mut looks) = (0, 0, 0);
        while w.shared.now.get() < begin + 3 * SECOND {
            give(&mut w.a, x, &mut sent, usize::MAX, 0, 70_000);
            get(&mut w.b, y, &mut got, 0, 70_000);
            (waits, most, looks) = (waits + queue(&w), most.max(queue(&w)), looks + 1);
            w.step(MS);
        }
        println!("{mbit:3} Mbit/s {back:3} ms queue {q:4} ms, first 3 s: {:.1} Mbit/s, queue {:.0} ms, at most {} ms", got as f64 * 8.0 / 3e6, waits as f64 / looks as f64 / 1e6, most / MS);
    }
}

/// A camera's stream from a Spoke while somebody in the house sends something long (Cubic) through the same router.
#[test]
#[ignore]
fn video_cubic() {
    for (mbit, back, q) in [(20, 40, 100), (20, 40, 400), (50, 30, 200), (10, 40, 1000)] {
        let mut w = world(env("SEED", 1));
        line(&w, mbit, back, q);
        let mut v = Video::new(&mut w, 80, 0);
        w.a.wire.out.3 = usize::MAX;
        let (mut other, begin) = (Cubic::new(), w.shared.now.get());
        while w.shared.now.get() < begin + 40 * SECOND {
            v.turn(&mut w);
            if w.shared.now.get() >= begin + 5 * SECOND {
                other.turn(&mut w);
            }
            if env("SHOW", 0) == mbit && (w.shared.now.get() - begin) / MS % 500 == 0 {
                let p = &w.a.slots[v.x].tcp.as_ref().unwrap().pace;
                println!("{:5} ms behind {:7} may fly {:6} speed {:4} kbit/s shortest {:3} ms queue {:3} ms", (w.shared.now.get() - begin) / MS, v.made - v.got, p.most, p.speed() * 8 / 1000, p.shortest / MS, queue(&w) / MS);
            }
            w.step(MS);
        }
        println!("video beside Cubic, {mbit:3} Mbit/s {back:3} ms queue {q:4} ms: late {:?} ms (middle, 95 %, worst), Cubic {:.1} Mbit/s", v.lateness(&w, begin + 10 * SECOND, begin + 38 * SECOND), other.arrived as f64 * 8.0 / 35e6);
    }
}

/* ---------- these failed before the changes ---------- */

/// A program that always has more to write than there is room for is not "silent": what arrives is what the way takes.
/// It was taken for silence, so the first hurry (2.9 times as fast as the way) never ended.
#[test]
fn a_full_buffer_is_not_silence() {
    let mut w = world(1);
    line(&w, 20, 40, 25);
    let (x, y, _) = w.pair(80);
    w.shared.bad.set(Bad { lose: 100, ..Bad::default() });
    let (mut sent, mut got, begin) = (0, 0, w.shared.now.get());
    while w.shared.now.get() < begin + 5 * SECOND {
        give(&mut w.a, x, &mut sent, usize::MAX, 0, 70_000);
        get(&mut w.b, y, &mut got, 0, 70_000);
        w.step(MS);
    }
    let t = format!("{:?}", w.a.slots[x].tcp.as_ref().unwrap());
    assert!(!t.contains("step: Hurry"), "after five seconds it still hurries: {t}");
}

/// Somebody else in the house fills the router's deep queue (Cubic) while we send something long. Everything takes
/// seven times as long then. With the test above mended and nothing else, we went on taking the old time for the
/// way's length, so that a seventh of our share was on its way: 2.5 of 50 Mbit/s. (Before, the hurry that never ended
/// hid this.)
#[test]
fn somebody_else_fills_the_queue() {
    let mut w = world(1);
    line(&w, 50, 30, 200);
    let (x, y, _) = w.pair(80);
    w.a.wire.out.3 = usize::MAX;
    let (mut sent, mut got, mut other, begin) = (0, 0, Cubic::new(), w.shared.now.get());
    while w.shared.now.get() < begin + 30 * SECOND {
        give(&mut w.a, x, &mut sent, usize::MAX, 0, 70_000);
        get(&mut w.b, y, &mut got, 0, 70_000);
        other.turn(&mut w);
        w.step(MS);
    }
    assert!(got * 8 > 30 * 3_300_000, "{:.1} Mbit/s for us, {:.1} for the other", got as f64 * 8.0 / 30e6, other.arrived as f64 * 8.0 / 30e6);
}
