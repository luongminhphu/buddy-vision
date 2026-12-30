//! Drives the chip itself: loads the maker's program into it, tells it a model, and passes pictures through.
//!
//! The registers lie in three windows of the card (BAR 0, 2 and 4). Requests go through 4 KB of the chip's own memory;
//! pictures and numbers are fetched and brought by the chip itself, from lists of descriptors in memory that the machine
//! gave to it.

use crate::model::{Layer, Model, Result, Step};
use crate::words::{self, Ask, Limits, MOST, Place};
use std::ops::Range;
use std::sync::atomic::{Ordering, fence};
use std::time::{Duration, Instant};

/// What the chip needs from the machine it sits in.
pub trait Machine {
    /// A register in one of the card's windows. A card that is gone reads as all ones.
    fn read(&self, window: usize, at: usize) -> u32;
    fn write(&self, window: usize, at: usize, n: u32);
    /// Sleeps until the card asks for attention, or until then. It may also return for no reason.
    fn wait(&self, until: Instant) -> Result<()>;
    /// Memory for the chip alone: where it is, how much, and where the chip finds it. It starts at a multiple of 64 KB
    /// for the chip and stays as long as the machine does.
    fn memory(&self) -> (*mut u8, usize, u64);
    /// The most bytes the card may ask for at once, which limits a page: 128 to 4096.
    fn most(&self) -> u16;
}

pub struct Chip<M: Machine> {
    machine: M,
    model: Model,
    ways: Vec<Way>, // of the model's layers, in their order
    broken: Option<String>,
}

/// One layer's way between memory and the chip.
struct Way {
    channel: usize,
    list: Range<usize>, // in the memory for the chip
    page: usize,
    data: Range<usize>,
    next: usize, // descriptor
}

/// Registers in the first window.
const WHO: usize = 0x98;
const MASK: usize = 0x188;
const STATUS: usize = 0x18c;
const INTO: usize = 0x400; // channels that are done, by bit
const OUT: usize = 0x500;
const AIM: usize = 0x700; // what the third window shows: five registers
/// The third window, when it shows the page for requests.
const TALK: u64 = 0x6000_0000;
const ANSWER: usize = 0x640;
const NEWS: usize = 0xc80;
const BELL: usize = 0x1684;
/// Why the chip rang, when it was not about a channel: the upper eight bits of STATUS.
const RESET_DONE: u32 = 1 << 24;
const STARTED: u32 = 2 << 24; // and later: there is news
const ANSWERED: u32 = 4 << 24;
/// The most the chip's program may take for anything we ask.
const PATIENCE: Duration = Duration::from_secs(1);
/// Looks for itself so often, in case a ring is lost.
const LOOK: Duration = Duration::from_millis(20);

impl<M: Machine> Chip<M> {
    /// Starts the chip afresh, whatever it was doing, with the maker's program and one model.
    pub fn start(machine: M, program: &[u8], model: Model) -> Result<Chip<M>> {
        let mut chip = Chip { machine, model, ways: vec![], broken: None };
        chip.boot(program)?;
        chip.introduce()?;
        Ok(chip)
    }

    pub fn model(&self) -> &Model {
        &self.model
    }

    /// Passes one picture through. `fill` writes it where the chip will read it; `read` gets what comes out, in the order
    /// of the model's outputs. After an error the chip has to be started afresh.
    // shortcut: one picture at a time, which leaves the chip idle while the caller reads; two at once if the cameras ever need more
    pub fn run<T>(&mut self, fill: impl FnOnce(&mut [u8]), read: impl FnOnce(&[&[u8]]) -> T) -> Result<T> {
        if let Some(why) = &self.broken {
            return Err(why.clone());
        }
        let (memory, ..) = self.machine.memory();
        let input = &self.ways[self.ways.len() - 1];
        // Safety: the memory is there as long as the machine, and the chip has read all it wanted: the last run was done.
        fill(unsafe { std::slice::from_raw_parts_mut(memory.add(input.data.start), input.data.len()) });
        if let Err(why) = self.pass() {
            self.broken = Some(why.clone());
            return Err(why);
        }
        // Safety: as above; `pass` saw that the chip has brought all of it.
        let out: Vec<&[u8]> = self.ways[..self.ways.len() - 1].iter().map(|w| unsafe { std::slice::from_raw_parts(memory.add(w.data.start), w.data.len()) }).collect();
        Ok(read(&out))
    }

    fn pass(&mut self) -> Result<()> {
        for i in 0..self.ways.len() {
            let w = &self.ways[i];
            let (regs, count) = (registers(w.channel), w.list.len() / 16);
            let now = self.machine.read(2, regs);
            if now & 1 == 0 || now >> 16 != w.next as u32 {
                return Err(self.reason(format!("channel {} of the AI chip is not ready ({now:x})", w.channel)));
            }
            let end = self.describe(w.list.clone(), w.next, w.page, w.data.clone(), 0x2c); // ring here when done, or when failed
            self.ways[i].next = end % count;
            to_the_card();
            self.machine.write(2, regs, now & 0xffff | (self.ways[i].next as u32) << 16);
        }
        let until = Instant::now() + PATIENCE;
        let mut left: Vec<usize> = (0..self.ways.len()).collect();
        loop {
            self.hear(false)?;
            left.retain(|&i| {
                let w = &self.ways[i];
                let done = self.machine.read(2, registers(w.channel) + 4) & 0xffff;
                done != 0xffff && done as usize % (w.list.len() / 16) != w.next
            });
            if left.is_empty() {
                break;
            }
            if Instant::now() > until {
                let channels: Vec<usize> = left.iter().map(|&i| self.ways[i].channel).collect();
                return Err(self.reason(format!("the AI chip did not finish a picture in time (channels {channels:?})")));
            }
            self.machine.wait(until.min(Instant::now() + LOOK))?;
        }
        for w in &self.ways {
            let (state, fault) = (self.machine.read(2, registers(w.channel)), self.machine.read(2, registers(w.channel) + 8));
            if state & 1 == 0 || fault & 0xff != 0 {
                return Err(self.reason(format!("channel {} of the AI chip failed ({state:x}, {:x})", w.channel, fault & 0xff)));
            }
        }
        from_the_card();
        Ok(())
    }

    /// Writes the descriptors for `data`, from the one numbered `from` on, around the end of the list. Returns the number
    /// after the last. `last` says what happens after the last one.
    fn describe(&self, list: Range<usize>, from: usize, page: usize, data: Range<usize>, last: u32) -> usize {
        let (memory, size, address) = self.machine.memory();
        assert!(list.end <= size && data.end <= size && data.start.is_multiple_of(64));
        let (count, pages) = (list.len() / 16, data.len().div_ceil(page));
        assert!(pages < count || from == 0 && pages == count);
        for i in 0..pages {
            let at = data.start + i * page;
            let bytes = page.min(data.end - at);
            let to = address + at as u64;
            let words = [(bytes as u32) << 8 | 2 | if i + 1 == pages { last } else { 0 }, to as u32, (to >> 32) as u32, 0];
            // Safety: inside the list, by the first assertion and the remainder; a list starts at a multiple of 64 KB.
            unsafe { memory.add(list.start + (from + i) % count * 16).cast::<[u32; 4]>().write_volatile(words.map(u32::to_le)) };
        }
        from + pages
    }

    /// Clears what the chip rang for, and returns the part that is not about channels. News end up as an error if they
    /// mean that the chip has stopped.
    fn hear(&self, starting: bool) -> Result<u32> {
        let mut heard = 0;
        for turn in 0.. {
            let status = self.machine.read(0, STATUS);
            if status == u32::MAX {
                return Err("the AI chip is gone".into());
            }
            if status == 0 {
                break;
            }
            if turn == 64 {
                return Err(format!("the AI chip rings without end ({status:x})"));
            }
            self.machine.write(0, STATUS, status);
            for (bits, at) in [(0xff, INTO), (0xff00, OUT)] {
                if status & bits != 0 {
                    let done = self.machine.read(0, at);
                    self.machine.write(0, at, done);
                }
            }
            heard |= status & 0xff00_0000;
        }
        if !starting && heard & STARTED != 0 {
            let head = self.machine.read(4, NEWS);
            let what = self.machine.read(4, NEWS + 4 + 16);
            self.machine.write(4, NEWS, head & 0xffff_0000); // read
            if head & 0xffff != 0 {
                match what {
                    3 => return Err("the AI chip stopped because it is too hot".into()),
                    6 | 8 => return Err("the AI chip found an error in its own memory".into()),
                    12 => return Err("the AI chip failed while it ran the model".into()),
                    _ => {} // warnings, and what it mended itself
                }
            }
        }
        Ok(heard)
    }

    /// The chip's own words for what went wrong, if it has any; else ours.
    fn reason(&self, ours: String) -> String {
        if self.machine.read(0, WHO) == u32::MAX { "the AI chip is gone".into() } else { self.hear(false).err().unwrap_or(ours) }
    }

    fn await_ring(&self, what: u32, patience: Duration, starting: bool) -> Result<bool> {
        let until = Instant::now() + patience;
        loop {
            if self.hear(starting)? & what != 0 {
                return Ok(true);
            }
            if Instant::now() > until {
                return Ok(false);
            }
            self.machine.wait(until.min(Instant::now() + LOOK))?;
        }
    }

    fn boot(&mut self, program: &[u8]) -> Result<()> {
        let parts = parts(program)?;
        let who = self.machine.read(0, WHO);
        if who == u32::MAX {
            return Err("the AI chip is gone".into());
        }
        if who & 0xffff != 0x1e60 {
            return Err(format!("the AI chip does not answer ({who:x})"));
        }
        self.let_it_ring();
        if self.machine.read(0, AIM + 8) == TALK as u32 {
            self.machine.write(4, BELL, 8); // an older program runs: stop it
            if !self.await_ring(RESET_DONE, 5 * PATIENCE, true)? {
                return Err("the AI chip did not stop its older program".into());
            }
            self.let_it_ring();
            self.soon(|c| c.peek(0xe0000) == 1).ok_or("the AI chip did not get ready for its program")?;
        }
        for (to, bytes) in parts {
            self.poke(to, bytes);
        }
        // Go. The chip itself checks the maker's signature, and then aims the window; so nobody else may do so any more.
        self.aim(0xe0000);
        self.machine.write(4, 0x980, 1);
        let started = self.await_ring(STARTED, 5 * PATIENCE, true)?;
        started.then(|| self.soon(|c| c.machine.read(0, AIM + 8) == TALK as u32)).flatten().ok_or("the AI chip did not start its program")?;
        Ok(())
    }

    /// Waits for something that the chip does not ring for. None if it does not come.
    fn soon(&self, there: impl Fn(&Self) -> bool) -> Option<()> {
        let until = Instant::now() + PATIENCE;
        while !there(self) {
            if Instant::now() > until {
                return None;
            }
            std::thread::sleep(Duration::from_millis(1));
        }
        Some(())
    }

    /// Forgets what the chip rang for, and lets it ring.
    fn let_it_ring(&self) {
        for at in [STATUS, OUT, INTO] {
            self.machine.write(0, at, u32::MAX);
        }
        self.machine.write(0, MASK, self.machine.read(0, MASK) | 0xff00_ffff);
    }

    /// Lets the third window show a place in the chip's memory. Returns what it showed before.
    fn aim(&self, to: u64) -> u64 {
        let before = u64::from(self.machine.read(0, AIM + 8)) | u64::from(self.machine.read(0, AIM + 12)) << 32;
        for (i, n) in [0x17, 0, to as u32, (to >> 32) as u32, 6].into_iter().enumerate() {
            self.machine.write(0, AIM + 4 * i, n);
        }
        self.machine.read(0, AIM + 8); // only now is it sure to be there
        before
    }

    fn peek(&self, at: u64) -> u32 {
        let before = self.aim(at & !0xfff);
        let n = self.machine.read(4, at as usize & 0xfff);
        self.aim(before);
        n
    }

    fn poke(&self, to: u64, bytes: &[u8]) {
        let before = self.aim(to & !0xfff);
        let mut done = 0;
        while done < bytes.len() {
            let at = to + done as u64;
            self.aim(at & !0xfff);
            let n = (0x1000 - (at as usize & 0xfff)).min(bytes.len() - done);
            self.put(at as usize & 0xfff, &bytes[done..done + n]);
            done += n;
        }
        self.aim(before);
    }

    /// Through the third window, in whole words.
    fn put(&self, at: usize, bytes: &[u8]) {
        for (i, c) in bytes.chunks(4).enumerate() {
            let mut word = [0; 4];
            word[..c.len()].copy_from_slice(c);
            self.machine.write(4, at + 4 * i, u32::from_le_bytes(word));
        }
    }

    /// Asks the chip's program for something, and returns what it answers.
    fn ask(&self, ask: Ask, more: &[u8]) -> Result<Vec<u8>> {
        let mut said = (4 + more.len() as u32).to_le_bytes().to_vec();
        said.extend((ask as u32).to_le_bytes());
        said.extend(more);
        self.put(0, &said);
        self.machine.write(4, BELL, if ask.of_the_runner() { 2 } else { 1 });
        if !self.await_ring(ANSWERED, PATIENCE, false)? {
            return Err(self.reason(format!("the AI chip did not answer request {}", ask as u32)));
        }
        let size = self.machine.read(4, ANSWER) as usize;
        if !(8..=MOST).contains(&size) {
            return Err(format!("the AI chip gave a strange answer to request {}", ask as u32));
        }
        let mut answer: Vec<u8> = (0..size.div_ceil(4)).flat_map(|i| self.machine.read(4, ANSWER + 4 + 4 * i).to_le_bytes()).collect();
        answer.truncate(size);
        let faults = [0, 4].map(|i| u32::from_le_bytes(answer[i..i + 4].try_into().unwrap()));
        if faults != [0, 0] {
            return Err(format!("the AI chip refused request {} ({:x}, {:x})", ask as u32, faults[0], faults[1]));
        }
        Ok(answer.split_off(8))
    }

    /// Tells the chip the model, and lets it run.
    fn introduce(&mut self) -> Result<()> {
        self.ask(Ask::Who, &[])?;
        self.ask(Ask::WhoRuns, &[])?;
        self.ask(Ask::Switch, &[0, 0xff, 0, 0, 0, 0])?;
        self.ask(Ask::Forget, &[])?;
        let limits = Limits::read(&self.ask(Ask::Limits, &[])?)?;
        let (memory, size, address) = self.machine.memory();
        if address % 0x10000 != 0 || memory.addr() % 16 != 0 {
            return Err("the memory for the AI chip starts at a wrong place".into());
        }
        let most = self.machine.most();
        if !(128..=4096).contains(&most) || !most.is_power_of_two() {
            return Err("the AI chip may ask for too little at once".into());
        }
        let page = usize::from(most.min(512));

        // Lists start at multiples of 64 KB, for the chip; the data lie behind them.
        let mut used = 0usize;
        let mut take = |bytes: usize, grain: usize| {
            let at = used.next_multiple_of(grain);
            used = at + bytes;
            if used <= size { Ok(at..used) } else { Err("the AI chip has too little memory for the model".to_string()) }
        };
        let channels = words::channels(&self.model);
        let pages: Vec<usize> = (0..self.model.loads.len()).map(|i| self.model.pages(i, page)).collect();
        // One descriptor stays free, or a full list would look like an empty one.
        let load_lists = pages.iter().map(|n| take((n + 1) * 16, 0x10000)).collect::<Result<Vec<_>>>()?;
        self.ways = self.model.layers.iter().zip(&channels).map(|(l, &channel)| {
            let page = small_page(l, page);
            let count = (l.size().div_ceil(page) + 1).next_power_of_two().max(16);
            Ok(Way { channel: channel.into(), list: take(count * 16, 0x10000)?, page, data: 0..0, next: 0 })
        }).collect::<Result<_>>()?;
        for (w, l) in self.ways.iter_mut().zip(&self.model.layers) {
            w.data = take(l.size(), 4096)?;
        }
        let load_data = pages.iter().map(|n| take(n * page, 4096)).collect::<Result<Vec<_>>>()?;
        if load_lists.iter().chain(self.ways.iter().map(|w| &w.list)).any(|l| l.len() / 16 > 0xffff) {
            return Err("the model is too large for the AI chip".into());
        }
        // Safety: ours, and the chip does not use it before it hears of the model.
        unsafe { memory.write_bytes(0, used) };
        let mut next = vec![(0, 0); pages.len()]; // bytes and descriptors
        for s in &self.model.begin {
            let Step::Load { way, pieces, bytes } = s else { continue };
            let (at, descriptor) = next[*way];
            let row = load_data[*way].start + at..load_data[*way].start + at + bytes;
            let mut to = row.start;
            for p in &self.model.loads[*way].pieces[pieces.clone()] {
                let p = self.model.piece(p);
                assert!(to + p.len() <= load_data[*way].end);
                // Safety: inside `load_data`.
                unsafe { memory.add(to).copy_from_nonoverlapping(p.as_ptr(), p.len()) };
                to += p.len();
            }
            let end = self.describe(load_lists[*way].clone(), descriptor, page, row, 0x1c); // ring inside the chip
            next[*way] = ((at + bytes).next_multiple_of(page), end);
        }
        to_the_card();

        let place = |i: usize, list: &Range<usize>, page: usize, bytes: usize| Place { name: 0x100 + i as u64, at: address + list.start as u64, page: page as u16, count: (list.len() / 16) as u32, bytes: bytes as u32 };
        let loads: Vec<Place> = load_lists.iter().enumerate().map(|(i, l)| place(i, l, page, pages[i] * page)).collect();
        let layers: Vec<Place> = self.ways.iter().enumerate().map(|(i, w)| place(loads.len() + i, &w.list, w.page, w.data.len())).collect();
        for (ask, b) in words::introduce(&self.model, &limits, most, &loads, &layers)? {
            self.ask(ask, &b)?;
        }
        self.ask(Ask::Switch, &[1, 0, 1, 0, 0, 0])?;
        let closed = |c: &Self| c.ways.iter().map(|w| w.channel).find(|&w| c.machine.read(2, registers(w)) & 1 == 0);
        if self.soon(|c| closed(c).is_none()).is_none() {
            return Err(self.reason(format!("the AI chip did not open channel {}", closed(self).unwrap_or(0))));
        }
        self.model.file = vec![]; // the chip has it now
        Ok(())
    }
}

/// A small picture gets small pages: the chip fetches or brings a whole one.
fn small_page(l: &Layer, page: usize) -> usize {
    if l.size() < page { l.size().next_power_of_two().max(64) } else { page }
}

/// Where a channel has the registers for the side of the memory.
fn registers(channel: usize) -> usize {
    channel * 0x20 + if channel < 16 { 0 } else { 0x10 }
}

/// What was written to memory is there before the card hears of it.
fn to_the_card() {
    #[cfg(target_arch = "aarch64")]
    // Safety: only an order.
    unsafe {
        std::arch::asm!("dmb oshst", options(nostack, preserves_flags))
    };
    fence(Ordering::SeqCst);
}

/// What the card said is done is there before it is read.
fn from_the_card() {
    #[cfg(target_arch = "aarch64")]
    // Safety: only an order.
    unsafe {
        std::arch::asm!("dmb oshld", options(nostack, preserves_flags))
    };
    fence(Ordering::SeqCst);
}

/// The parts of the maker's program, and where each goes. The order counts.
fn parts(program: &[u8]) -> Result<Vec<(u64, &[u8])>> {
    let mut rest = program;
    let mut take = |n: usize| {
        let (a, b) = rest.split_at_checked(n).ok_or("the program for the AI chip is cut off")?;
        rest = b;
        Ok::<_, String>(a)
    };
    let word = |b: &[u8], i: usize| u32::from_le_bytes(b[4 * i..4 * i + 4].try_into().unwrap()) as usize;
    let head = take(24)?;
    let code = take(word(head, 5))?;
    let sizes = take(8)?;
    let (key, content) = (take(word(sizes, 0))?, take(word(sizes, 1))?);
    let second = take(24)?;
    let more = take(word(second, 5))?;
    if !rest.is_empty() || [word(head, 0), word(second, 0)] != [0x1dd8_9de0; 2] || code.len() > 0x40000 || more.len() > 0x20000 || key.len() > 0x348 || content.len() > 0x5f0 {
        return Err("the program for the AI chip is not one".into());
    }
    if [2, 3].map(|i| word(head, i)) != [4, 24] {
        return Err(format!("the program for the AI chip has version {}.{}, and this driver speaks to 4.24", word(head, 2), word(head, 3)));
    }
    Ok(vec![(0xe0030, head), (0x60000, code), (0xe0048, key), (0xe0390, content), (0xc0000, more), (0xa0000, second)])
}
