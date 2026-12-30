//! The network card of the Raspberry Pi 4 generation: GENET version 5 on the chip, and next to it another chip (the PHY,
//! a BCM54213PE) that speaks to the cable. What the card reads and writes by itself does not go through the caches.
//! shortcut: every frame that the switch sends here is taken and the library passes over those of others; sums are made by
//! the processor. Both are the card's own to do when the network shows up among what costs time
use crate::memory::{self, share};
use crate::phy::{Change, Phy, Wires};
use crate::{KOFF, since_start, tree};
use net::{Coming, FRAME, Going};

const PORT: usize = 0x004;
const FLUSH: usize = 0x008;
const PINS: usize = 0x08c; // the wires between the two chips
const NEWS: usize = 0x200;
const NEWS_SEEN: usize = 0x208;
const NEWS_CALLS: usize = 0x214;
const IN_CONTROL: usize = 0x300;
const IN_SIZE: usize = 0x3b4;
const OUT_CONTROL: usize = 0x600;
const COMMAND: usize = 0x808;
const ME: usize = 0x80c;
const LONGEST: usize = 0x814;
const FORGET: usize = 0xb34;
const COUNTS: usize = 0xd80;
const PHY: usize = 0xe14;
const FILTER: usize = 0x8000 + 0x7c00;
const IN: usize = 0x2000;
const OUT: usize = 0x4000;
// Of both halves: a list of descriptors, 17 rings of which this driver uses the last, and what they have in common.
const RING: usize = 0xc00 + 16 * 0x40;
const RINGS: usize = 0x1040;
const RUN: usize = 0x1044;
const STOPPED: usize = 0x1048;
const BURST: usize = 0x104c;

const CAME: u32 = 1 << 13;
const WHOLE: u32 = 3 << 13; // the first and the last piece of a frame
const WRONG: u32 = 0x1f;
const LAST_RING: u32 = 1 << 16;
const RUNS: u32 = 1 | LAST_RING << 1;

const SIZE: usize = 256; // of a ring
const ROOM: usize = 2048; // of a buffer
const NOTE: usize = 64; // what the card says about a frame, or is told, in front of it
const HEAD: usize = NOTE + 2; // and two more in front of one that came, so that addresses in it are at multiples of four

#[derive(Clone, Copy)]
struct Genet(usize); // where it is

impl Genet {
    fn read(&self, what: usize) -> u32 {
        unsafe { ((self.0 + what) as *const u32).read_volatile() }
    }

    fn write(&self, what: usize, x: u32) {
        unsafe { ((self.0 + what) as *mut u32).write_volatile(x) };
    }

    fn descriptor(&self, half: usize, i: usize, buffer: usize) {
        self.write(half + i * 12 + 4, buffer as u32);
        self.write(half + i * 12 + 8, (buffer >> 32) as u32);
    }
}

impl Wires for Genet {
    fn ask(&self, phy: u32, what: u32, set: Option<u16>) {
        let how = if set.is_some() { 1 << 26 } else { 1 << 27 };
        self.write(PHY, 1 << 29 | how | phy << 21 | what << 16 | set.unwrap_or(0) as u32);
    }

    fn answer(&self) -> Option<Result<u16, ()>> {
        let x = self.read(PHY);
        (x & 1 << 29 == 0).then_some(if x & 1 << 28 != 0 { Err(()) } else { Ok(x as u16) })
    }
}

fn wait<T>(us: u64, mut f: impl FnMut() -> Option<T>) -> Option<T> {
    let until = since_start() + us * 1000;
    loop {
        // The clock first: the thing gets its chance after the last moment, however long an interruption lasted.
        let late = since_start() > until;
        match f() {
            None if !late => core::hint::spin_loop(),
            x => return x,
        }
    }
}

fn pause(us: u64) {
    wait(us, || None::<()>);
}

pub struct In {
    genet: Genet,
    memory: usize, // of the buffers, physical
    seen: u16, // how many frames, as the card counts them
    ready: u16, // up to which they have come
    size: usize, // of the one that is shown, with what is in front of it; or 0
    phy: Phy,
}

pub struct Out {
    genet: Genet,
    memory: usize,
    sent: u16,
    done: u16,
}

fn bytes(at: usize, size: usize) -> &'static mut [u8] {
    unsafe { core::slice::from_raw_parts_mut((at + KOFF) as *mut u8, size) }
}

pub fn start(c: &tree::Cable) -> Result<(In, Out, [u8; 6]), &'static str> {
    let g = Genet(memory::device(c.at, 0x10000));
    let mut me = c.me;
    if me == [0; 6] {
        me[..4].copy_from_slice(&g.read(ME).to_be_bytes());
        me[4..].copy_from_slice(&(g.read(ME + 4) as u16).to_be_bytes());
    }
    // Whoever started the machine may have used it: nothing may go to memory by itself any more.
    g.write(NEWS_CALLS - 4, !0);
    g.write(COMMAND, g.read(COMMAND) & !3);
    for half in [OUT, IN] {
        g.write(half + RUN, 0);
        wait(5000, || (g.read(half + STOPPED) & 1 != 0).then_some(())).ok_or("the card does not stop")?;
    }
    for x in [2, 0] {
        g.write(FLUSH, x);
        pause(10);
    }
    g.write(COMMAND, 0);
    g.write(COMMAND, 1 << 13 | 1 << 15);
    pause(10);
    g.write(COMMAND, 0);
    g.write(FORGET, 1);
    pause(10);
    g.write(FORGET, 0);
    g.write(COUNTS, 7);
    g.write(COUNTS, 0);
    g.write(LONGEST, 1536);
    g.write(IN_CONTROL, g.read(IN_CONTROL) | 3); // the note in front, and the two bytes
    g.write(OUT_CONTROL, g.read(OUT_CONTROL) | 1);
    g.write(IN_SIZE, 1);
    g.write(FILTER, 0);
    g.write(PORT, 3); // the PHY is another chip

    let memory = memory::reachable(2 * SIZE * ROOM, &(0..1 << 40)).ok_or("no memory for the card")?;
    bytes(memory, 2 * SIZE * ROOM).fill(0);
    share((memory + KOFF) as *const u8, 2 * SIZE * ROOM, true);
    // The card may go on counting where it was: then so do we.
    let (came, went) = (g.read(IN + RING + 0x08) as u16, g.read(OUT + RING + 0x08) as u16);
    for (half, count, theirs) in [(IN, came, 0), (OUT, went, SIZE * ROOM)] {
        (0..SIZE).for_each(|i| g.descriptor(half, i, memory + theirs + i * ROOM));
        g.write(half + BURST, 8);
        let ring = half + RING;
        let at = (count as usize % SIZE * 3) as u32;
        for (what, x) in [
            (0x00, at),
            (0x04, 0),
            (0x0c, count as u32),
            (0x10, (SIZE << 16 | ROOM) as u32),
            (0x14, 0),
            (0x18, 0),
            (0x1c, SIZE as u32 * 3 - 1),
            (0x20, 0),
            (0x24, 1), // call for each
            (0x28, if half == IN { 5 << 16 | SIZE as u32 / 16 } else { 0 }),
            (0x2c, at),
            (0x30, 0),
        ] {
            g.write(ring + what, x);
        }
        g.write(half + RINGS, LAST_RING);
        g.write(half + RUN, RUNS);
    }

    g.write(NEWS_SEEN, !0);
    g.write(NEWS_CALLS, CAME);
    Ok((
        In { genet: g, memory, seen: came, ready: came, size: 0, phy: Phy::new(false) },
        Out { genet: g, memory: memory + SIZE * ROOM, sent: went, done: went },
        me,
    ))
}

impl In {
    pub fn heard(&self) {
        self.genet.write(NEWS_SEEN, self.genet.read(NEWS));
    }

    /// Whether the cable is in, and when to ask again.
    pub fn up(&mut self, now: u64) -> (bool, u64) {
        let g = self.genet;
        let (change, next) = self.phy.tick(&g, now);
        if let Change::In { speed, whole } = change {
            g.write(PINS, g.read(PINS) & !(1 << 16 | 1 << 5) | 1 << 6 | 1 << 4);
            // It takes everything (1 << 4), and nobody makes it wait (1 << 8, 1 << 28).
            g.write(COMMAND, 3 | speed << 2 | 1 << 4 | 1 << 8 | 1 << 28 | if whole { 0 } else { 1 << 10 });
        }
        (self.phy.up, next)
    }

    pub fn trouble(&self) -> Option<&'static str> {
        (self.phy.known == Some(false)).then_some("the chip at the cable is not known")
    }
}

impl Coming for In {
    fn frame(&mut self) -> Option<&[u8]> {
        let memory = self.memory;
        let at = |n: u16| memory + n as usize % SIZE * ROOM;
        while self.size == 0 {
            if self.seen == self.ready {
                self.ready = self.genet.read(IN + RING + 0x08) as u16;
                if self.seen == self.ready {
                    return None;
                }
            }
            let start = (at(self.seen) + KOFF) as *const u8;
            share(start, NOTE, true);
            let note = unsafe { (start as *const u32).read_volatile() };
            let size = (note >> 16) as usize & 0xfff;
            if note & (WHOLE | WRONG) == WHOLE && size > HEAD && size <= ROOM {
                share(unsafe { start.add(NOTE) }, size - NOTE, true);
                self.size = size;
            } else {
                self.give();
            }
        }
        Some(&bytes(at(self.seen), self.size)[HEAD..])
    }

    fn seen(&mut self) {
        self.size = 0;
        self.give();
    }
}

impl In {
    /// The buffer is the card's again. Nothing was written there, so nothing in the caches can go over what comes.
    fn give(&mut self) {
        self.seen = self.seen.wrapping_add(1);
        self.genet.write(IN + RING + 0x0c, self.seen as u32);
    }
}

impl Out {
    fn buffer(&self) -> usize {
        self.memory + self.sent as usize % SIZE * ROOM
    }
}

impl Going for Out {
    fn room(&mut self) -> Option<&mut [u8]> {
        if self.sent.wrapping_sub(self.done) as usize == SIZE {
            self.done = self.genet.read(OUT + RING + 0x08) as u16;
            if self.sent.wrapping_sub(self.done) as usize == SIZE {
                return None;
            }
        }
        Some(&mut bytes(self.buffer() + NOTE, FRAME)[..])
    }

    fn send(&mut self, size: usize) {
        let frame = bytes(self.buffer(), NOTE + size.max(60)); // the shortest that there may be
        frame[NOTE + size..].fill(0);
        share(frame.as_ptr(), frame.len(), false);
        // Its queue (all ones: the usual one), and the card adds the sum at the end.
        let what = (frame.len() as u32) << 16 | WHOLE | 0x3f << 7 | 1 << 6;
        self.genet.write(OUT + self.sent as usize % SIZE * 12, what);
        self.sent = self.sent.wrapping_add(1);
        self.genet.write(OUT + RING + 0x0c, self.sent as u32);
    }
}
