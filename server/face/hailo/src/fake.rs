//! Stands in for the chip in the trials: its registers, its own program's side of every request, and the channels. It
//! knows only what the maker's files say, takes nothing on trust, and stops with words when something is not as it
//! should be. It does not know what the models find: it answers with whatever it was told.

use std::collections::HashMap;

/// The computer as the chip sees it.
pub trait Bus {
    /// Gets or puts bytes in memory. False if nothing is there for the chip.
    fn get(&mut self, at: u64, to: &mut [u8]) -> bool;
    fn put(&mut self, at: u64, from: &[u8]) -> bool;
    fn ring(&mut self);
}

/// What goes wrong.
#[derive(Clone, Copy, PartialEq, Debug)]
pub enum Fault {
    None,
    Gone,      // pulled out
    Mute,      // the bootloader does not get ready after a reset
    Stillborn, // the program does not start
    Silent(u32),
    Refuses(u32), // this request
    Rambles(u32),
    Hangs,     // takes a picture and gives nothing
    HangsLate, // gives all but the last output
    Breaks,    // a channel fails
    Hot,
    Warns, // that it gets hot, and goes on
    Closed, // no channel opens
    Shy,    // never rings, though it works
    Shrill, // rings again and again for nothing
}

/// Gets a picture and the sizes of the outputs by channel, and returns the outputs.
pub type Answer = Box<dyn FnMut(&[u8], &[usize]) -> Vec<Vec<u8>> + Send>;

pub struct Fake {
    pub fault: Fault,
    /// Also starts the maker's own program, or what looks like it.
    pub any_program: bool,
    /// What was wrong with what we were told.
    pub wrong: Option<String>,
    /// What each channel loaded.
    pub loaded: [Vec<u8>; 4],
    pub starts: usize,
    pub pictures: usize,
    answer: Answer,
    aim: [u32; 5],
    mask: u32,
    status: u32,
    done: [u32; 2], // channels, into the chip and out
    memory: HashMap<u64, u32>,
    page: [u32; 1024], // where the requests go
    channels: [Channel; 32],
    heard: Vec<(u32, Vec<u8>)>, // to load a model
    waiting: Option<Vec<u8>>,   // a picture that is there only in part
}

#[derive(Clone, Copy, Default)]
struct Channel {
    open: bool,
    fault: u8,
    list: u64,
    count: u32,
    page: u32,
    bytes: u32, // of a picture
    avail: u32,
    processed: u32,
}

const TALK: u32 = 0x6000_0000;

impl Fake {
    pub fn new(answer: Answer) -> Fake {
        let mut f = Fake {
            fault: Fault::None,
            any_program: false,
            wrong: None,
            loaded: Default::default(),
            starts: 0,
            pictures: 0,
            answer,
            aim: [0; 5],
            mask: 0,
            status: 0,
            done: [0; 2],
            memory: HashMap::new(),
            page: [0; 1024],
            channels: Default::default(),
            heard: vec![],
            waiting: None,
        };
        f.memory.insert(0xe0000, 1);
        f
    }

    pub fn read(&mut self, window: usize, at: usize) -> u32 {
        if self.fault == Fault::Gone {
            return u32::MAX;
        }
        match (window, at) {
            (0, 0x98) => 0x2864_1e60,
            (0, 0x188) => self.mask,
            (0, 0x18c) if self.fault == Fault::Shrill => self.status | 1 << 16,
            (0, 0x18c) => self.status,
            (0, 0x400) => self.done[0],
            (0, 0x500) => self.done[1] << 16,
            (0, 0x700..0x714) => self.aim[(at - 0x700) / 4],
            (2, 0..0x400) => {
                let c = &self.channels[at / 0x20];
                match (at % 0x20).checked_sub(if at / 0x20 < 16 { 0 } else { 0x10 }) {
                    Some(0) => c.open as u32 | c.avail << 16,
                    Some(4) => c.processed,
                    Some(8) => c.fault.into(),
                    _ => 0,
                }
            }
            (4, 0..0x1000) if self.aim[2] == TALK => self.page[at / 4],
            (4, 0..0x1000) => match u64::from(self.aim[2]) | u64::from(self.aim[3]) << 32 {
                _ if self.fault == Fault::Mute => 0,
                base => self.memory.get(&(base + at as u64)).copied().unwrap_or(0),
            },
            _ => {
                self.complain(format!("read of register {window}:{at:x}"));
                0
            }
        }
    }

    pub fn write(&mut self, bus: &mut dyn Bus, window: usize, at: usize, n: u32) {
        if self.fault == Fault::Gone {
            return;
        }
        match (window, at) {
            (0, 0x188) => self.mask = n,
            (0, 0x18c) => self.status &= !n,
            (0, 0x400) => self.done[0] &= !n,
            (0, 0x500) => self.done[1] &= !(n >> 16),
            (0, 0x700..0x714) => self.aim[(at - 0x700) / 4] = n,
            (2, 0..0x400) => self.launch(bus, at, n),
            (4, 0x1684) if self.aim[2] == TALK => match n {
                1 | 2 => self.asked(bus, n),
                8 => {
                    self.forget();
                    self.aim[2] = 0;
                    self.ring(bus, 1 << 24);
                }
                _ => self.complain(format!("bell {n}")),
            },
            (4, 0..0x1000) if self.aim[2] == TALK => self.page[at / 4] = n,
            (4, 0..0x1000) => {
                if self.aim[..2] != [0x17, 0] || self.aim[4] != 6 {
                    self.complain("a write through a window that is not aimed".into());
                }
                let to = (u64::from(self.aim[2]) | u64::from(self.aim[3]) << 32) + at as u64;
                self.memory.insert(to, n);
                if to == 0xe0980 && n == 1 {
                    self.boot(bus);
                }
            }
            _ => self.complain(format!("write of register {window}:{at:x}")),
        }
    }

    pub fn page_of_news(&self) -> u32 {
        self.page[0xc80 / 4]
    }

    fn complain(&mut self, what: String) {
        self.wrong.get_or_insert(what);
    }

    fn forget(&mut self) {
        self.channels = Default::default();
        self.heard.clear();
        self.waiting = None;
    }

    fn ring(&mut self, bus: &mut dyn Bus, why: u32) {
        self.status |= why;
        if self.mask & why != 0 && self.fault != Fault::Shy {
            bus.ring();
        }
    }

    fn boot(&mut self, bus: &mut dyn Bus) {
        let word = |at: u64| self.memory.get(&at).copied().unwrap_or(0);
        for (head, code) in [(0xe0030, 0x60000), (0xa0000, 0xc0000)] {
            let size = word(head + 20);
            if word(head) != 0x1dd8_9de0 || !self.any_program && word(code + u64::from(size) / 4 * 4 - 4) != SEAL {
                return self.complain(format!("the program at {code:x} is not whole"));
            }
        }
        if !self.any_program && [word(0xe0048 + 0x344), word(0xe0390 + 0x394)] != [SEAL; 2] {
            return self.complain("the signatures are not whole".into());
        }
        if self.fault != Fault::Stillborn {
            self.starts += 1;
            self.aim = [0x17, 0, TALK, 0, 6];
            self.page = [0; 1024];
            self.forget();
            self.ring(bus, 2 << 24);
        }
    }

    fn tell(&mut self, bus: &mut dyn Bus, event: u32) {
        self.page[0xc80 / 4..][..6].copy_from_slice(&[1 | 28 << 16, 0, 0, 0, 0, event]);
        self.ring(bus, 2 << 24);
    }

    fn asked(&mut self, bus: &mut dyn Bus, who: u32) {
        let size = self.page[0] as usize;
        if !(4..=1500).contains(&size) {
            return self.complain(format!("a request of {size} bytes"));
        }
        let b: Vec<u8> = self.page[1..].iter().flat_map(|w| w.to_le_bytes()).take(size).collect();
        let (what, b) = (u32::from_le_bytes(b[..4].try_into().unwrap()), &b[4..]);
        let app = matches!(what, 0 | 7 | 46 | 51);
        if (who == 1) != app {
            self.complain(format!("request {what} to the wrong processor"));
        }
        let mut answer = vec![0; 8];
        match what {
            0 => answer.extend([0; 160]),
            42 => answer.extend([0; 12]),
            71 => self.forget(),
            72 => {
                for n in [8u32.to_le_bytes().to_vec(), 16384u16.to_le_bytes().to_vec(), 4096u16.to_le_bytes().to_vec(), 4096u16.to_le_bytes().to_vec(), 16384u32.to_le_bytes().to_vec(), vec![1], 2048u32.to_le_bytes().to_vec()] {
                    answer.extend(n);
                }
            }
            32 | 33 => self.heard.push((what, b.to_vec())),
            37 if b == [0, 0xff, 0, 0, 0, 0] => self.channels = Default::default(),
            37 if b == [1, 0, 1, 0, 0, 0] => {
                if let Err(why) = self.load(bus) {
                    self.complain(why);
                    answer[0] = 0x99;
                }
            }
            _ => self.complain(format!("request {what}: {b:x?}")),
        }
        match self.fault {
            Fault::Silent(n) if n == what => return,
            Fault::Refuses(n) if n == what => answer[..8].copy_from_slice(&[7, 0, 0, 0, 9, 0, 0, 0]),
            _ => {}
        }
        answer.resize(answer.len().next_multiple_of(4), 0);
        self.page[0x640 / 4] = if self.fault == Fault::Rambles(what) { 0xffff } else { answer.len() as u32 };
        for (i, w) in answer.chunks(4).enumerate() {
            self.page[0x644 / 4 + i] = u32::from_le_bytes(w.try_into().unwrap());
        }
        self.ring(bus, 4 << 24);
    }

    /// Goes through the steps, opens the channels and gets what is to be loaded.
    fn load(&mut self, bus: &mut dyn Bus) -> Result<(), String> {
        let heard = std::mem::take(&mut self.heard);
        if heard.first().map(|h| h.0) != Some(32) || heard.iter().filter(|h| h.0 == 32).count() != 1 {
            return Err("a model without a heading".into());
        }
        self.loaded = Default::default();
        let mut kinds = vec![];
        let mut at = 1;
        while at < heard.len() {
            let mut all = vec![];
            let kind = heard[at].1[1 + 512 + 2];
            let mut lists = HashMap::new();
            loop {
                let b = &heard.get(at).ok_or("steps without an end")?.1;
                at += 1;
                let long = |i: usize| u64::from_le_bytes(b[1 + 8 * i..][..8].try_into().unwrap());
                for i in 0..usize::from(b[0]) {
                    lists.insert(long(i), long(32 + i));
                }
                if b[513] != u8::from(all.is_empty()) || b[515] != kind || b.len() - 520 != u32::from_le_bytes(b[516..520].try_into().unwrap()) as usize {
                    return Err("steps with a wrong beginning".into());
                }
                all.extend(&b[520..]);
                if b[514] == 1 {
                    break;
                }
            }
            kinds.push(kind);
            self.go(bus, &all, &lists)?;
        }
        if kinds != [3, 2, 0, 1] {
            return Err(format!("steps in the order {kinds:?}"));
        }
        if self.fault != Fault::Closed {
            self.channels.iter_mut().for_each(|c| c.open = c.bytes > 0);
        }
        Ok(())
    }

    fn go(&mut self, bus: &mut dyn Bus, mut b: &[u8], lists: &HashMap<u64, u64>) -> Result<(), String> {
        let place = |b: &[u8]| -> Result<Channel, String> {
            let list = *lists.get(&u64::from_le_bytes(b[1..9].try_into().unwrap())).ok_or("a list without a place")?;
            let (page, count) = (u32::from(u16::from_le_bytes([b[9], b[10]])), u32::from_le_bytes(b[11..15].try_into().unwrap()));
            if list % 0x10000 != 0 || !(64..=4096).contains(&page) || !page.is_power_of_two() || count > 0x10000 || b[0] != 0 {
                return Err(format!("a list at {list:x} of {count} pages of {page}"));
            }
            Ok(Channel { list, count, page, bytes: u32::from_le_bytes(b[15..19].try_into().unwrap()), ..Default::default() })
        };
        let mut loads: [Option<Channel>; 4] = Default::default();
        let mut many = (0, 0);
        while !b.is_empty() {
            let kind = if many.0 > 0 {
                many.0 -= 1;
                many.1
            } else {
                if b.len() < 5 || b[1..5] != [0xff; 4] {
                    return Err("a step without a time".into());
                }
                let k = b[0];
                b = &b[5..];
                k
            };
            let size = match kind {
                0 | 24 => 3,
                1 => 44,
                2 => 9,
                3 | 23 | 39 => 2,
                4 => 8,
                5 | 17 | 20 | 37 => 1,
                6 => 42,
                7 => 39,
                21 | 29 | 30 | 31 => 0,
                22 => 21,
                32 => 28,
                33 => 20,
                36 => 6,
                _ => return Err(format!("step {kind}")),
            };
            let (s, rest) = b.split_at_checked(size).ok_or("a step that is cut off")?;
            b = rest;
            match kind {
                24 => many = (s[0], s[2]),
                22 => loads[usize::from(s[0])] = Some(place(&s[2..])?),
                32 | 33 => {
                    let c = place(&s[1..])?;
                    if (s[0] < 16) != (kind == 32) || !c.count.is_power_of_two() {
                        return Err(format!("channel {} the wrong way or with {} pages", s[0], c.count));
                    }
                    self.channels[usize::from(s[0])] = c;
                }
                0 => {
                    let way = usize::from(s[2]);
                    let c = loads[way].as_mut().ok_or("loading through a closed channel")?;
                    c.avail += u32::from(u16::from_le_bytes([s[0], s[1]]));
                    if c.avail >= c.count {
                        return Err("more to load than the list holds".into());
                    }
                    let mut c = *c;
                    while c.processed < c.avail {
                        let (_, bits) = fetch(bus, &mut c, &mut self.loaded[way])?;
                        if (bits != 0) != (c.processed == c.avail) {
                            return Err("a row that does not ring at its end".into());
                        }
                    }
                    loads[way] = Some(c);
                }
                _ => {}
            }
        }
        Ok(())
    }

    fn launch(&mut self, bus: &mut dyn Bus, at: usize, n: u32) {
        let i = at / 0x20;
        let c = &mut self.channels[i];
        if at % 0x20 != if i < 16 { 0 } else { 0x10 } || !c.open || n & 0xffff != 1 || n >> 16 >= c.count {
            return self.complain(format!("write of {n:x} to channel {i} at {at:x}"));
        }
        c.avail = n >> 16;
        if let Err(why) = self.work(bus) {
            self.complain(why);
        }
    }

    fn work(&mut self, bus: &mut dyn Bus) -> Result<(), String> {
        for i in 0..16 {
            let mut c = self.channels[i];
            if !c.open || c.avail == c.processed % c.count {
                continue;
            }
            let mut picture = vec![];
            let mut bits = 0;
            while c.avail != c.processed % c.count {
                bits = fetch(bus, &mut c, &mut picture)?.1;
            }
            self.channels[i] = c;
            if picture.len() != c.bytes as usize || bits != 0x2c {
                return Err(format!("a picture of {} bytes, not {}, that ends with {bits:x}", picture.len(), c.bytes));
            }
            self.pictures += 1;
            self.waiting = Some(picture);
            match self.fault {
                Fault::Hot => self.tell(bus, 3),
                Fault::Warns => self.tell(bus, 2),
                _ => {}
            }
            self.done[0] |= 1 << i;
            self.ring(bus, 1);
        }
        let outs: Vec<usize> = (16..32).filter(|&i| self.channels[i].open).collect();
        if self.waiting.is_none() || outs.iter().any(|&i| self.channels[i].avail == self.channels[i].processed % self.channels[i].count) || matches!(self.fault, Fault::Hangs | Fault::Hot) {
            return Ok(());
        }
        let sizes: Vec<usize> = outs.iter().map(|&i| self.channels[i].bytes as usize).collect();
        let answers = (self.answer)(&self.waiting.take().unwrap(), &sizes);
        for (&i, answer) in outs.iter().zip(&answers) {
            if self.fault == Fault::HangsLate && Some(&i) == outs.last() {
                break;
            }
            if self.fault == Fault::Breaks {
                (self.channels[i].open, self.channels[i].fault) = (false, 4);
            }
            let mut c = self.channels[i];
            let mut rest = &answer[..];
            let mut bits = 0;
            while c.avail != c.processed % c.count {
                let (size, to, b) = descriptor(bus, &c)?;
                let (now, later) = rest.split_at_checked(size).ok_or("room for more than there is")?;
                if !bus.put(to, now) {
                    return Err(format!("no memory at {to:x}"));
                }
                (rest, bits) = (later, b);
                c.processed = c.processed % c.count + 1;
            }
            if !rest.is_empty() || bits != 0x2c {
                return Err(format!("{} bytes too few for channel {i}, or a wrong end {bits:x}", rest.len()));
            }
            self.channels[i] = c;
            self.done[1] |= 1 << (i - 16);
        }
        self.ring(bus, 0x100);
        Ok(())
    }
}

fn descriptor(bus: &mut dyn Bus, c: &Channel) -> Result<(usize, u64, u32), String> {
    let mut b = [0; 16];
    if !bus.get(c.list + u64::from(c.processed % c.count) * 16, &mut b) {
        return Err("a list outside the memory".into());
    }
    let w: Vec<u32> = b.chunks(4).map(|b| u32::from_le_bytes(b.try_into().unwrap())).collect();
    let size = w[0] >> 8;
    if w[0] & 3 != 2 || w[0] & 0xc0 != 0 || w[1] & 0x3f != 0 || w[3] != 0 || size == 0 || size > c.page {
        return Err(format!("a wrong descriptor {w:x?}"));
    }
    Ok((size as usize, u64::from(w[1]) | u64::from(w[2]) << 32, w[0] & 0x3c))
}

fn fetch(bus: &mut dyn Bus, c: &mut Channel, to: &mut Vec<u8>) -> Result<(usize, u32), String> {
    let (size, at, bits) = descriptor(bus, c)?;
    let from = to.len();
    to.resize(from + size, 0);
    if !bus.get(at, &mut to[from..]) {
        return Err(format!("no memory at {at:x}"));
    }
    c.processed = c.processed % c.count + 1;
    Ok((size, bits))
}

const SEAL: u32 = 0x5ea1_5ea1;

/// Something in the form of the maker's program.
pub fn program() -> Vec<u8> {
    let part = |code: usize| {
        let mut b: Vec<u8> = [0x1dd8_9de0, 0, 4, 24, 0, code as u32].iter().flat_map(|w: &u32| w.to_le_bytes()).collect();
        b.extend((0..code / 4 - 1).flat_map(|i| (i as u32).to_le_bytes()));
        b.extend(SEAL.to_le_bytes());
        b
    };
    let mut all = part(0x18074);
    all.extend([0x348u32, 0x398].iter().flat_map(|w| w.to_le_bytes()));
    for size in [0x348, 0x398] {
        all.extend(vec![1; size - 4]);
        all.extend(SEAL.to_le_bytes());
    }
    all.extend(part(0xda24));
    all
}

/// An input or output of a made-up model.
pub struct Edge {
    pub into: bool,
    pub height: usize,
    pub width: usize,
    pub features: usize,
    pub zero: f32,
    pub scale: f32,
}

/// A made-up model in the maker's format, with these inputs and outputs. It loads nothing that means anything.
pub fn model(edges: &[Edge]) -> Vec<u8> {
    fn varint(to: &mut Vec<u8>, mut n: u64) {
        while n > 127 {
            to.push(n as u8 | 128);
            n >>= 7;
        }
        to.push(n as u8);
    }
    fn number(to: &mut Vec<u8>, field: u64, n: u64) {
        varint(to, field << 3);
        varint(to, n);
    }
    fn real(to: &mut Vec<u8>, field: u64, r: f32) {
        varint(to, field << 3 | 5);
        to.extend(r.to_le_bytes());
    }
    fn bytes(to: &mut Vec<u8>, field: u64, b: &[u8]) {
        varint(to, field << 3 | 2);
        varint(to, b.len() as u64);
        to.extend(b);
    }
    fn numbers(all: &[(u64, u64)]) -> Vec<u8> {
        let mut b = vec![];
        all.iter().for_each(|&(f, n)| number(&mut b, f, n));
        b
    }
    let action = |kind: u64, all: &[(u64, u64)]| {
        let mut b = vec![];
        bytes(&mut b, kind, &numbers(all));
        b
    };
    let operation = |actions: &[Vec<u8>]| {
        let (mut trigger, mut b) = (vec![], vec![]);
        bytes(&mut trigger, 3, &[]);
        bytes(&mut b, 1, &trigger);
        actions.iter().for_each(|a| bytes(&mut b, 2, a));
        b
    };
    let mut data: Vec<u8> = vec![];
    let mut actions = vec![];
    for (i, size) in [16usize, 5000 * 8, 24, 70000, 8].into_iter().enumerate() {
        actions.push(action(16, &[(1, data.len() as u64), (2, size as u64), (3, i as u64 % 2)]));
        data.extend((0..size).map(|k| (k * 7 + i) as u8));
        if i == 2 {
            actions.push(action(7, &[(1, 3), (2, 1)]));
            actions.push(action(7, &[(1, 4), (2, 1)]));
        }
    }
    actions.push(action(8, &[(1, 3), (2, 1), (3, 1), (4, 2)]));
    actions.push(action(10, &[(1, 0)]));
    let (mut begins, mut context, mut layers) = (vec![], vec![], vec![]);
    bytes(&mut begins, 1, &operation(&actions));
    bytes(&mut context, 2, &operation(&[action(10, &[(1, 0)]), action(11, &[(1, 2)])]));
    let mut streams = [0, 0];
    for e in edges {
        let stream = &mut streams[e.into as usize];
        let stride = e.width.next_multiple_of(8);
        let base = numbers(&[(1, e.height as u64), (2, e.height as u64), (3, e.width as u64), (4, stride as u64), (5, e.features as u64), (6, e.features as u64), (7, 1), (8, *stream), (9, stride as u64), (10, (e.height * e.features) as u64), (12, 1)]);
        *stream += 1;
        let (mut scales, mut info, mut edge) = (vec![], vec![], vec![]);
        real(&mut scales, 1, e.zero);
        real(&mut scales, 2, e.scale);
        bytes(&mut info, 1, format!("layer {}", e.features).as_bytes());
        bytes(&mut info, 2, &base);
        bytes(&mut info, 3, &scales);
        number(&mut edge, 1, !e.into as u64);
        bytes(&mut edge, 3, &info);
        bytes(&mut layers, 2, &edge);
    }
    bytes(&mut context, 3, &layers);
    let mut core = vec![];
    bytes(&mut core, 1, &numbers(&[(5, 2)]));
    bytes(&mut core, 2, &begins);
    bytes(&mut core, 3, &context);
    let mut all = vec![];
    bytes(&mut all, 1, &[]);
    bytes(&mut all, 2, &core);
    for needed in [12, 26] {
        bytes(&mut all, 5, &numbers(&[(1, needed)]));
    }
    bytes(&mut all, 6, &numbers(&[(1, 11)]));
    let mut file: Vec<u8> = [0x0148_4546, 2, all.len() as u32].iter().flat_map(|w: &u32| w.to_be_bytes()).collect();
    file.resize(44, 0);
    file.extend(all);
    file.extend(data);
    file
}
