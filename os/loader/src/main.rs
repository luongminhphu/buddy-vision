//! The first of ours that runs on a machine with UEFI. It starts the system that `buddy/default` names, or once the one
//! that `buddy/next` names: a new one, on trial. That file is gone before the new system starts, so whatever happens to it,
//! a crash, a hang or a power cut, the next start is the old one again. A Raspberry Pi's own firmware does the same
//! ("tryboot"), and needs no loader.
//!
//! shortcut: Secure Boot is not used; sign this file and the kernels when a machine needs it.
#![no_std]
#![no_main]

use core::{ffi::c_void, ptr::null_mut};

type Status = usize;
type Handle = *mut c_void;
const BAD: Status = 1 << (usize::BITS - 1);
const READ: u64 = 1;
const WRITE: u64 = 2;

#[repr(C)]
#[derive(PartialEq)]
struct Guid(u32, u16, u16, [u8; 8]);
const LOADED: Guid = Guid(0x5b1b31a1, 0x9562, 0x11d2, [0x8e, 0x3f, 0, 0xa0, 0xc9, 0x69, 0x72, 0x3b]);
const VOLUME: Guid = Guid(0x964e5b22, 0x6459, 0x11d2, [0x8e, 0x39, 0, 0xa0, 0xc9, 0x69, 0x72, 0x3b]);
const PATH: Guid = Guid(0x09576e91, 0x6d3f, 0x11d2, [0x8e, 0x39, 0, 0xa0, 0xc9, 0x69, 0x72, 0x3b]);

/// The tables of UEFI 2.10, with a number for what is not used here: so many pointers.
#[repr(C)]
struct System {
    head: [u64; 3],
    maker: usize,
    revision: usize, // a u32, and the gap after it
    input: [usize; 2],
    output_handle: usize,
    output: *mut Output,
    error: [usize; 2],
    runtime: *mut Runtime,
    boot: *mut Boot,
}

#[repr(C)]
struct Output {
    reset: usize,
    write: unsafe extern "efiapi" fn(*mut Output, *const u16) -> Status,
}

#[repr(C)]
struct Runtime {
    head: [u64; 3],
    unused: [usize; 10],
    restart: unsafe extern "efiapi" fn(u32, Status, usize, *const c_void) -> !,
}

#[repr(C)]
struct Boot {
    head: [u64; 3],
    unused: [usize; 5],
    memory: unsafe extern "efiapi" fn(u32, usize, *mut *mut u8) -> Status,
    free: unsafe extern "efiapi" fn(*mut u8) -> Status,
    unused1: [usize; 9],
    protocol: unsafe extern "efiapi" fn(Handle, *const Guid, *mut *mut c_void) -> Status,
    unused2: [usize; 5],
    load: unsafe extern "efiapi" fn(u8, Handle, *const u8, *const c_void, usize, *mut Handle) -> Status,
    start: unsafe extern "efiapi" fn(Handle, *mut usize, *mut *mut u16) -> Status,
    unused3: [usize; 4],
    stall: unsafe extern "efiapi" fn(usize) -> Status,
    unused4: [usize; 11],
    crc32: unsafe extern "efiapi" fn(*const u8, usize, *mut u32) -> Status,
}

#[repr(C)]
struct Loaded {
    revision: usize,
    parent: Handle,
    system: usize,
    device: Handle,
    path: usize,
    reserved: usize,
    options_size: u32,
    options: *const c_void,
}

#[repr(C)]
struct Volume {
    revision: u64,
    open: unsafe extern "efiapi" fn(*mut Volume, *mut *mut File) -> Status,
}

#[repr(C)]
struct File {
    revision: u64,
    open: unsafe extern "efiapi" fn(*mut File, *mut *mut File, *const u16, u64, u64) -> Status,
    close: unsafe extern "efiapi" fn(*mut File) -> Status,
    delete: unsafe extern "efiapi" fn(*mut File) -> Status,
    read: unsafe extern "efiapi" fn(*mut File, *mut usize, *mut u8) -> Status,
}

/// Text in UTF-16 that always ends with a zero. What does not fit is left out, and then the text is not used.
struct Text<const N: usize> {
    to: [u16; N],
    size: usize,
    whole: bool,
}

impl<const N: usize> Text<N> {
    fn new() -> Self {
        Text { to: [0; N], size: 0, whole: true }
    }

    fn add(mut self, bytes: &[u8]) -> Self {
        for b in bytes {
            if self.size + 1 < N {
                self.to[self.size] = *b as u16;
                self.size += 1;
            } else {
                self.whole = false;
            }
        }
        self
    }
}

struct Loader {
    us: Handle,
    boot: &'static Boot,
    output: *mut Output,
    device: Handle,
    root: *mut File,
}

/// A system's name: "s" and a number. Anything else in these files is damage.
fn name(raw: &[u8]) -> Option<&[u8]> {
    let end = raw.iter().position(|b| b.is_ascii_whitespace()).unwrap_or(raw.len());
    let raw = &raw[..end];
    let [b's', digits @ ..] = raw else { return None };
    ((1..=19).contains(&digits.len()) && digits.iter().all(u8::is_ascii_digit)).then_some(raw)
}

impl Loader {
    fn say(&self, what: &[u8]) {
        let line = Text::<128>::new().add(b"Buddy OS: ").add(what).add(b"\r\n");
        unsafe { ((*self.output).write)(self.output, line.to.as_ptr()) };
    }

    fn open(&self, path: &[&[u8]], how: u64) -> Option<*mut File> {
        let path = path.iter().fold(Text::<128>::new(), |t, p| t.add(p));
        let mut file = null_mut();
        (path.whole && unsafe { ((*self.root).open)(self.root, &mut file, path.to.as_ptr(), how, 0) } == 0).then_some(file)
    }

    fn read<'a>(&self, path: &[&[u8]], to: &'a mut [u8]) -> Option<&'a [u8]> {
        let file = self.open(path, READ)?;
        let mut size = to.len();
        let done = unsafe { ((*file).read)(file, &mut size, to.as_mut_ptr()) };
        unsafe { ((*file).close)(file) };
        (done == 0).then(|| &to[..size])
    }

    /// The one on trial, but only once its file is gone for good.
    fn next<'a>(&self, to: &'a mut [u8]) -> Option<&'a [u8]> {
        const FILE: &[u8] = b"\\buddy\\next";
        let raw = self.read(&[FILE], to)?;
        let file = self.open(&[FILE], READ | WRITE)?;
        // Zero, and not the warning that it could not be deleted. Then it must not be found either.
        let gone = unsafe { ((*file).delete)(file) } == 0;
        if !gone || self.open(&[FILE], READ).is_some() {
            self.say(b"the disk cannot be written, so nothing new is tried");
            return None;
        }
        name(raw)
    }

    /// Comes back only when the system did not start.
    fn start(&self, system: &[u8]) {
        let mut own = [0; 512];
        let own = self.read(&[b"\\", system, b"\\cmdline"], &mut own).unwrap_or(b"");
        let (seal, own) = own.trim_ascii().split_at(own.iter().position(|b| *b == b' ').unwrap_or(0));
        let words = Text::<1024>::new().add(b"system=").add(system).add(b" initrd=\\").add(system).add(b"\\init ").add(own);
        let mut path = [0; 1024];
        let kernel = Text::<64>::new().add(b"\\").add(system).add(b"\\kernel");
        let Some(()) = self.path(&kernel, &mut path) else { return self.say(b"unusual disk") };
        let Some(raw) = self.kernel(system, seal) else { return self.say(b"a kernel is missing or damaged") };
        let mut image = null_mut();
        let done = unsafe { (self.boot.load)(0, self.us, path.as_ptr(), raw.as_ptr().cast(), raw.len(), &mut image) };
        unsafe { (self.boot.free)(raw.as_mut_ptr()) };
        if !words.whole || done != 0 {
            return self.say(b"a kernel cannot be loaded");
        }
        let mut loaded = null_mut();
        if unsafe { (self.boot.protocol)(image, &LOADED, &mut loaded) } != 0 {
            return;
        }
        let loaded = loaded.cast::<Loaded>();
        unsafe {
            (*loaded).options = words.to.as_ptr().cast();
            (*loaded).options_size = (words.size as u32 + 1) * 2;
            (self.boot.start)(image, null_mut(), null_mut());
        }
        self.say(b"the kernel came back");
    }

    /// The kernel in memory, when it is what was packed: "kernel=<crc32>:<size>" says so. A damaged one may start and stand
    /// still for ever, as no watchdog is awake yet.
    fn kernel(&self, system: &[u8], seal: &[u8]) -> Option<&'static mut [u8]> {
        let (crc, size) = core::str::from_utf8(seal.strip_prefix(b"kernel=")?).ok()?.split_once(':')?;
        let (crc, size) = (crc.parse::<u32>().ok()?, size.parse::<u32>().ok()? as usize);
        let mut at = null_mut();
        if unsafe { (self.boot.memory)(2, size + 1, &mut at) } != 0 {
            return None;
        }
        let to = unsafe { core::slice::from_raw_parts_mut(at, size + 1) };
        let mut sum = 0;
        let good = self.read(&[b"\\", system, b"\\kernel"], to).is_some_and(|raw| {
            raw.len() == size && unsafe { (self.boot.crc32)(raw.as_ptr(), size, &mut sum) } == 0 && sum == crc
        });
        if !good {
            unsafe { (self.boot.free)(at) };
            return None;
        }
        Some(&mut to[..size])
    }

    /// Where a file is, in the firmware's own words: the way to the disk, then the name.
    fn path<const N: usize>(&self, file: &Text<N>, to: &mut [u8]) -> Option<()> {
        let mut disk = null_mut();
        if unsafe { (self.boot.protocol)(self.device, &PATH, &mut disk) } != 0 {
            return None;
        }
        let disk = disk.cast::<u8>();
        let mut at = 0;
        loop {
            let head = unsafe { disk.add(at).cast::<[u8; 4]>().read() };
            if head[0] == 0x7f {
                break;
            }
            let size = u16::from_le_bytes([head[2], head[3]]) as usize;
            if size < 4 {
                return None;
            }
            to.get_mut(at..at + size)?.copy_from_slice(unsafe { core::slice::from_raw_parts(disk.add(at), size) });
            at += size;
        }
        let size = 4 + (file.size + 1) * 2;
        let to = to.get_mut(at..at + size + 4)?;
        to[..4].copy_from_slice(&[4, 4, size as u8, (size >> 8) as u8]);
        for (to, from) in to[4..].chunks_exact_mut(2).zip(&file.to[..=file.size]) {
            to.copy_from_slice(&from.to_le_bytes());
        }
        to[size..].copy_from_slice(&[0x7f, 0xff, 4, 0]);
        Some(())
    }
}

#[unsafe(no_mangle)]
extern "efiapi" fn efi_main(us: Handle, system: *const System) -> Status {
    let system = unsafe { &*system };
    let boot = unsafe { &*system.boot };
    let (mut loaded, mut volume, mut root) = (null_mut(), null_mut(), null_mut());
    if unsafe { (boot.protocol)(us, &LOADED, &mut loaded) } != 0 {
        return BAD | 14;
    }
    let device = unsafe { (*loaded.cast::<Loaded>()).device };
    if unsafe { (boot.protocol)(device, &VOLUME, &mut volume) } != 0 {
        return BAD | 14;
    }
    let volume = volume.cast::<Volume>();
    if unsafe { ((*volume).open)(volume, &mut root) } != 0 {
        return BAD | 14;
    }
    let loader = Loader { us, boot, output: system.output, device, root };
    let mut raw = [0; 32];
    if let Some(system) = loader.next(&mut raw) {
        loader.start(system);
    }
    let mut raw = [0; 32];
    if let Some(system) = loader.read(&[b"\\buddy\\default"], &mut raw).and_then(name) {
        loader.start(system);
    }
    // Perhaps the disk was not awake yet, or the memory was in use in an odd way. Nobody is there to press a key.
    loader.say(b"nothing here can be started. Again in 10 seconds");
    unsafe {
        (boot.stall)(10_000_000);
        ((*system.runtime).restart)(0, 0, 0, null_mut())
    }
}

#[panic_handler]
fn panic(_: &core::panic::PanicInfo) -> ! {
    loop {}
}
