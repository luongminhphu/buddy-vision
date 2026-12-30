//! The chip on a real machine: Linux's way to hand a PCI Express card to one program (VFIO, with iommufd), which Buddy OS
//! speaks too. The card then reaches the memory given here and nothing else, and it is free again when the program ends.

use crate::chip::Machine;
use crate::model::Result;
use std::ffi::{c_int, c_long, c_ulong, c_void};
use std::fs::File;
use std::os::fd::{AsRawFd, FromRawFd, OwnedFd};
use std::os::unix::fs::FileExt;
use std::time::Instant;

// So few calls that no library is worth it.
unsafe extern "C" {
    fn ioctl(fd: c_int, what: c_ulong, ...) -> c_int;
    fn mmap(at: *mut c_void, size: usize, may: c_int, how: c_int, fd: c_int, from: c_long) -> *mut c_void;
    fn munmap(at: *mut c_void, size: usize) -> c_int;
    fn eventfd(from: u32, how: c_int) -> c_int;
    fn poll(all: *mut Poll, count: c_ulong, ms: c_int) -> c_int;
    fn read(fd: c_int, to: *mut c_void, size: usize) -> isize;
}

#[repr(C)]
struct Poll {
    fd: c_int,
    events: i16,
    seen: i16,
}

/// Room for the lists, the model and one picture. The one model so far needs six.
const ROOM: usize = 8 << 20;
const HAILO_8: u32 = 0x2864_1e60;

const fn vfio(n: c_ulong) -> c_ulong {
    0x3b00 + 100 + n
}

pub struct Card {
    // In this order: the card lets go of the memory before the memory goes.
    windows: [Option<Memory>; 5],
    _device: File,
    rings: OwnedFd,
    _reach: File,
    memory: Memory,
    at: u64,
    most: u16,
}

impl Card {
    /// The first Hailo-8 that this program may have. None if there is none.
    pub fn open() -> Result<Option<Card>> {
        let mut wrong = None;
        for i in 0..8 {
            // Where Linux says what a card is, one of another maker is left alone.
            if std::fs::read_to_string(format!("/sys/class/vfio-dev/vfio{i}/device/vendor")).is_ok_and(|v| v.trim() != "0x1e60") {
                continue;
            }
            let device = match File::options().read(true).write(true).open(format!("/dev/vfio/devices/vfio{i}")) {
                Ok(device) => device,
                Err(e) if e.kind() == std::io::ErrorKind::NotFound => continue,
                Err(e) => {
                    wrong = Some(format!("the AI chip is not given to this program: {e}")); // perhaps another one is
                    continue;
                }
            };
            match Card::with(device) {
                Ok(None) => {}
                Ok(card) => return Ok(card),
                Err(e) => wrong = Some(e),
            }
        }
        wrong.map_or(Ok(None), Err)
    }

    fn with(device: File) -> Result<Option<Card>> {
        let reach = File::options().read(true).write(true).open("/dev/iommu").map_err(|e| format!("nothing says what the AI chip may reach: {e}"))?;
        let mut bind = [16u32, 0, reach.as_raw_fd() as u32, 0];
        ask(&device, vfio(18), &mut bind, "the AI chip is in use, or not given to programs")?;
        let place = |i: u32| -> Result<(u64, u64)> {
            let mut r = [32u32, 0, i, 0, 0, 0, 0, 0];
            ask(&device, vfio(8), &mut r, "a part of the AI chip is not there")?;
            Ok((r[4] as u64 | (r[5] as u64) << 32, r[6] as u64 | (r[7] as u64) << 32)) // size, and where in the file
        };
        let (_, config) = place(7)?;
        let look = |at: u64| -> Result<u32> {
            let mut b = [0; 4];
            device.read_exact_at(&mut b, config + at).map_err(|e| format!("the AI chip does not say what it is: {e}"))?;
            Ok(u32::from_le_bytes(b))
        };
        if look(0)? != HAILO_8 {
            return Ok(None);
        }
        // Which abilities the card has is a list; the one of PCI Express is number 16.
        let (mut at, mut most) = (look(0x34)? as u64 & 0xfc, 128);
        for _ in 0..48 {
            if at < 0x40 {
                break;
            }
            let head = look(at)?;
            if head & 0xff == 0x10 {
                most = 128 << (look(at + 8)? >> 12 & 7).min(5);
            }
            at = (head >> 8 & 0xfc).into();
        }

        let mut space = [12u32, 0, 0];
        ask(&reach, 0x3b81, &mut space, "no room for what the AI chip may reach")?;
        let mut attach = [12u32, 0, space[2]];
        ask(&device, vfio(19), &mut attach, "the AI chip can not be kept to its own memory")?;
        let memory = Memory::new(None, ROOM)?;
        let mut ranges = [[0u64; 2]; 16];
        let mut which = Ranges { size: 32, space: space[2], count: 16, _none: 0, ranges: ranges.as_mut_ptr() as u64, grain: 0 };
        ask(&reach, 0x3b84, &mut which, "it is not known what the AI chip can reach")?;
        // Never address 0, which the maker's software takes for none.
        let at = ranges.iter().take(which.count as usize).map(|r| (r[0].max(1).next_multiple_of(0x10000), r[1])).find(|&(a, last)| last > a && last - a >= ROOM as u64 - 1);
        let at = at.ok_or("the AI chip can not reach enough memory")?.0;
        let mut map = Map { size: 40, flags: 7, space: space[2], _none: 0, ours: memory.at as u64, length: ROOM as u64, theirs: at };
        ask(&reach, 0x3b85, &mut map, "the AI chip does not get its memory")?;

        let mut windows = [const { None }; 5];
        for i in [0, 2, 4] {
            let (size, from) = place(i)?;
            if size < 0x2000 >> (i < 4) as u32 {
                return Err("the AI chip has a window that is too small".into());
            }
            windows[i as usize] = Some(Memory::new(Some((&device, from)), size as usize)?);
        }
        // Safety: a plain call; what comes back is ours alone.
        let rings = unsafe { eventfd(0, 0o2004000) };
        if rings < 0 {
            return Err(format!("no way to hear the AI chip: {}", std::io::Error::last_os_error()));
        }
        // Safety: as above.
        let rings = unsafe { OwnedFd::from_raw_fd(rings) };
        let mut irqs = [24u32, 1 << 2 | 1 << 5, 1, 0, 1, rings.as_raw_fd() as u32]; // by message, to this file
        ask(&device, vfio(10), &mut irqs, "the AI chip can not ring")?;
        let command = look(4)? as u16 | 6; // it answers in its windows, and may reach memory itself
        device.write_all_at(&command.to_le_bytes(), config + 4).map_err(|e| format!("the AI chip does not turn on: {e}"))?;
        Ok(Some(Card { windows, _device: device, rings, _reach: reach, memory, at, most }))
    }
}

#[repr(C)]
struct Ranges {
    size: u32,
    space: u32,
    count: u32,
    _none: u32,
    ranges: u64,
    grain: u64,
}

#[repr(C)]
struct Map {
    size: u32,
    flags: u32,
    space: u32,
    _none: u32,
    ours: u64,
    length: u64,
    theirs: u64,
}

/// `T` is what this call takes; its first number is its size.
fn ask<T>(file: &File, what: c_ulong, with: &mut T, or: &str) -> Result<()> {
    // Safety: every caller passes the structure of the call, and its true size in it.
    if unsafe { ioctl(file.as_raw_fd(), what, with as *mut T) } < 0 { Err(format!("{or}: {}", std::io::Error::last_os_error())) } else { Ok(()) }
}

/// Memory that goes when nobody needs it any more: ours, or a window of the card.
struct Memory {
    at: *mut u8,
    size: usize,
}

// Safety: it belongs to whoever has it; nothing ties it to one thread.
unsafe impl Send for Memory {}

impl Memory {
    fn new(of: Option<(&File, u64)>, size: usize) -> Result<Memory> {
        let (how, fd, from) = of.map_or((0x8022, -1, 0), |(f, from)| (1, f.as_raw_fd(), from as c_long)); // private, of no file, there at once; or shared
        // Safety: a new place, which nothing else uses.
        let at = unsafe { mmap(std::ptr::null_mut(), size, 3, how, fd, from) };
        if at as isize == -1 { Err(format!("no memory for the AI chip: {}", std::io::Error::last_os_error())) } else { Ok(Memory { at: at.cast(), size }) }
    }
}

impl Drop for Memory {
    fn drop(&mut self) {
        // Safety: made by `new`, and gone after this.
        unsafe { munmap(self.at.cast(), self.size) };
    }
}

impl Card {
    fn register(&self, window: usize, at: usize) -> *mut u32 {
        let w = self.windows[window].as_ref().unwrap();
        assert!(at % 4 == 0 && at + 4 <= w.size);
        // Safety: inside, by the line above.
        unsafe { w.at.add(at).cast() }
    }
}

impl Machine for Card {
    fn read(&self, window: usize, at: usize) -> u32 {
        // Safety: a register of a card that is ours.
        u32::from_le(unsafe { self.register(window, at).read_volatile() })
    }

    fn write(&self, window: usize, at: usize, n: u32) {
        // Safety: as above.
        unsafe { self.register(window, at).write_volatile(n.to_le()) }
    }

    fn wait(&self, until: Instant) -> Result<()> {
        let ms = until.saturating_duration_since(Instant::now()).as_micros().div_ceil(1000) as c_int;
        let mut p = Poll { fd: self.rings.as_raw_fd(), events: 1, seen: 0 };
        // Safety: one file, and room for the one number that it gives. It never blocks.
        unsafe {
            if poll(&mut p, 1, ms) > 0 {
                let mut rang = 0u64;
                read(p.fd, (&raw mut rang).cast(), 8);
            }
        }
        Ok(())
    }

    fn memory(&self) -> (*mut u8, usize, u64) {
        (self.memory.at, self.memory.size, self.at)
    }

    fn most(&self) -> u16 {
        self.most
    }
}
