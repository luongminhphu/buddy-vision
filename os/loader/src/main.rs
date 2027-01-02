//! The first of ours that runs on a machine with UEFI. Partition 1 of the disk is where it lies. The file `buddy/default`
//! there says which place starts, 2 or 3: these partitions have room for one system each. `buddy/next` names one that is
//! started once: a new one, on trial. That is taken back before the new system starts, so whatever happens to it, a crash, a
//! hang or a power cut, the next start is the old one again. A Raspberry Pi's own firmware does the same ("tryboot_a_b"),
//! and needs no loader.
//!
//! When the usual one cannot be started, the other one is, but only with its label: the last sector of its place, which init
//! writes once all of a new system is there and found signed.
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
const SECTOR: usize = 512;

#[repr(C)]
#[derive(PartialEq)]
struct Guid(u32, u16, u16, [u8; 8]);
const LOADED: Guid = Guid(0x5b1b31a1, 0x9562, 0x11d2, [0x8e, 0x3f, 0, 0xa0, 0xc9, 0x69, 0x72, 0x3b]);
const VOLUME: Guid = Guid(0x964e5b22, 0x6459, 0x11d2, [0x8e, 0x39, 0, 0xa0, 0xc9, 0x69, 0x72, 0x3b]);
const BLOCKS: Guid = Guid(0x964e5b21, 0x6459, 0x11d2, [0x8e, 0x39, 0, 0xa0, 0xc9, 0x69, 0x72, 0x3b]);
/// How a label of a system for this chip begins, see ../../init/src/boot.rs.
const LABEL: &[u8] = if cfg!(target_arch = "aarch64") { b"buddy-system aarch64 s" } else { b"buddy-system x86_64 s" };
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
    unused4: usize,
    connect: unsafe extern "efiapi" fn(Handle, *const c_void, *const c_void, bool) -> Status,
    unused5: [usize; 5],
    handles: unsafe extern "efiapi" fn(u32, *const Guid, *const c_void, *mut usize, *mut *mut Handle) -> Status,
    unused6: [usize; 3],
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
struct Blocks {
    revision: u64,
    media: *const Media,
    reset: usize,
    read: unsafe extern "efiapi" fn(*mut Blocks, u32, u64, usize, *mut u8) -> Status,
}

#[repr(C)]
struct Media {
    id: u32,
    flags: [u8; 5], // removable, present, a partition, read only, write caching
    block: u32,
    align: u32,
    last: u64,
}

#[repr(C)]
struct File {
    revision: u64,
    open: unsafe extern "efiapi" fn(*mut File, *mut *mut File, *const u16, u64, u64) -> Status,
    close: unsafe extern "efiapi" fn(*mut File) -> Status,
    delete: usize,
    read: unsafe extern "efiapi" fn(*mut File, *mut usize, *mut u8) -> Status,
    write: unsafe extern "efiapi" fn(*mut File, *mut usize, *const u8) -> Status,
    unused: [usize; 4],
    flush: unsafe extern "efiapi" fn(*mut File) -> Status,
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

/// The parts of a way to a device, in the firmware's own words: a kind, a kind within that, and what belongs to it.
fn nodes(mut at: *const u8) -> impl Iterator<Item = &'static [u8]> {
    core::iter::from_fn(move || {
        let head = unsafe { at.cast::<[u8; 4]>().read() };
        let size = u16::from_le_bytes([head[2], head[3]]) as usize;
        if head[0] == 0x7f || size < 4 {
            return None;
        }
        let node = unsafe { core::slice::from_raw_parts(at, size) };
        at = unsafe { at.add(size) };
        Some(node)
    })
}

/// The number of a partition, if this is one.
fn partition(node: &[u8]) -> Option<u32> {
    (node.len() == 42 && node[..2] == [4, 1]).then(|| u32::from_le_bytes([node[4], node[5], node[6], node[7]]))
}

fn read<'a>(root: *mut File, path: &[u8], to: &'a mut [u8]) -> Option<&'a [u8]> {
    let file = open(root, path, READ)?;
    let mut size = to.len();
    let done = unsafe { ((*file).read)(file, &mut size, to.as_mut_ptr()) };
    unsafe { ((*file).close)(file) };
    (done == 0).then(|| &to[..size])
}

fn open(root: *mut File, path: &[u8], how: u64) -> Option<*mut File> {
    let path = Text::<64>::new().add(path);
    let mut file = null_mut();
    (path.whole && unsafe { ((*root).open)(root, &mut file, path.to.as_ptr(), how, 0) } == 0).then_some(file)
}

impl Loader {
    fn say(&self, what: &[u8]) {
        let line = Text::<128>::new().add(b"Buddy OS: ").add(what).add(b"\r\n");
        unsafe { ((*self.output).write)(self.output, line.to.as_ptr()) };
    }

    fn protocol(&self, of: Handle, which: &Guid) -> Option<*mut c_void> {
        let mut to = null_mut();
        (unsafe { (self.boot.protocol)(of, which, &mut to) } == 0).then_some(to)
    }

    /// The place that a file on partition 1 names. Anything but 2 or 3 is damage, or none.
    fn place(&self, file: &[u8]) -> Option<u8> {
        read(self.root, file, &mut [0; SECTOR])?.first().copied().filter(|p| [b'2', b'3'].contains(p))
    }

    /// The one on trial, but only once its number is gone for good. The file keeps its size, so one sector changes.
    fn next(&self) -> Option<u8> {
        const FILE: &[u8] = b"\\buddy\\next";
        let place = self.place(FILE)?;
        let mut none = [b'\n'; SECTOR];
        none[0] = b'0';
        let mut size = SECTOR;
        let file = open(self.root, FILE, READ | WRITE)?;
        let gone = unsafe { ((*file).write)(file, &mut size, none.as_ptr()) == 0 && ((*file).flush)(file) == 0 };
        unsafe { ((*file).close)(file) };
        if !gone || size != SECTOR || self.place(FILE).is_some() {
            self.say(b"the disk cannot be written, so nothing new is tried");
            return None;
        }
        Some(place)
    }

    /// Partition 2 or 3 of the disk that we are on, and how Linux names such a disk.
    fn find(&self, place: u8) -> Option<(Handle, &'static [u8])> {
        let ours = self.protocol(self.device, &PATH)?.cast::<u8>();
        let mut way: &[u8] = b"/";
        for n in nodes(ours) {
            way = match (n[0], n[1]) {
                (3, 5 | 0xf | 0x10) => b"/usb",
                (3, 0x12) => b"/ata",
                (3, 0x17) => b"/nvme",
                (3, 0x1a | 0x1d) => b"/mmc",
                _ => way,
            };
        }
        let (mut size, mut all) = (0, null_mut());
        if unsafe { (self.boot.handles)(2, &PATH, null_mut(), &mut size, &mut all) } != 0 {
            return None;
        }
        let same = |other: *const u8| {
            let (mut a, mut b) = (nodes(ours), nodes(other));
            loop {
                match (a.next(), b.next()) {
                    (Some(a), Some(b)) if a == b => {}
                    // Partitions are the last part of a way.
                    (Some(a), Some(b)) => return partition(a).is_some() && partition(b) == Some((place - b'0') as u32),
                    _ => return false,
                }
            }
        };
        let all = unsafe { core::slice::from_raw_parts(all, size) };
        all.iter().find(|h| self.protocol(**h, &PATH).is_some_and(|p| same(p.cast()))).map(|h| (*h, way))
    }

    /// Has init finished laying a system down there? Only a sector that reads and is no label says that it has not: one
    /// that the disk cannot read shuts out nothing, and the seal still guards what is there.
    fn labelled(&self, device: Handle) -> bool {
        #[repr(align(4096))]
        struct Aligned([u8; 4096]);
        let mut raw = Aligned([0; 4096]);
        let Some(of) = self.protocol(device, &BLOCKS).map(|b| b.cast::<Blocks>()) else { return true };
        let media = unsafe { &*(*of).media };
        let size = media.block as usize;
        let read = (SECTOR..=raw.0.len()).contains(&size)
            && unsafe { ((*of).read)(of, media.id, media.last, size, raw.0.as_mut_ptr()) } == 0;
        !read || raw.0[size - SECTOR..].starts_with(LABEL)
    }

    /// Comes back only when the system did not start.
    fn start(&self, place: u8, last: &[u8]) {
        let Some((device, way)) = self.find(place) else { return self.say(b"a place for a system is missing") };
        if !last.is_empty() && !self.labelled(device) {
            return self.say(b"the other place holds no whole system");
        }
        // The firmware may have looked only at the partition that it started from.
        unsafe { (self.boot.connect)(device, null_mut(), null_mut(), true) };
        let mut root = null_mut();
        if !self.protocol(device, &VOLUME).map(|v| v.cast::<Volume>()).is_some_and(|v| unsafe { ((*v).open)(v, &mut root) } == 0) {
            return self.say(b"a place holds no system");
        }
        let mut own = [0; SECTOR];
        let own = read(root, b"\\cmdline", &mut own).unwrap_or(b"").trim_ascii();
        let (seal, own) = own.split_at(own.iter().position(|b| *b == b' ').unwrap_or(0));
        let words = Text::<1024>::new().add(b"place=").add(&[place]).add(b" way=").add(way).add(b" initrd=\\init").add(last).add(own);
        let mut path = [0; 1024];
        let Some(()) = self.path(device, &mut path) else { return self.say(b"unusual disk") };
        let mut sums = core::str::from_utf8(seal.strip_prefix(b"sealed=").unwrap_or(b"")).unwrap_or("").split(':').map(|n| n.parse::<u32>().ok());
        let mut next = || sums.next().flatten();
        let (Some(k), Some(k_size), Some(i), Some(i_size)) = (next(), next(), next(), next()) else { return self.say(b"a system is not sealed") };
        // The kernel reads init by itself, later. Here it is only looked at.
        let Some(raw) = self.sealed(root, b"\\init", i, i_size) else { return self.say(b"an init is missing or damaged") };
        unsafe { (self.boot.free)(raw.as_mut_ptr()) };
        let Some(raw) = self.sealed(root, b"\\kernel", k, k_size) else { return self.say(b"a kernel is missing or damaged") };
        let mut image = null_mut();
        let done = unsafe { (self.boot.load)(0, self.us, path.as_ptr(), raw.as_ptr().cast(), raw.len(), &mut image) };
        unsafe { (self.boot.free)(raw.as_mut_ptr()) };
        let (true, 0, Some(loaded)) = (words.whole, done, self.protocol(image, &LOADED)) else { return self.say(b"a kernel cannot be loaded") };
        let loaded = loaded.cast::<Loaded>();
        unsafe {
            (*loaded).options = words.to.as_ptr().cast();
            (*loaded).options_size = (words.size as u32 + 1) * 2;
            (self.boot.start)(image, null_mut(), null_mut());
        }
        self.say(b"the kernel came back");
    }

    /// A file in memory, when it is what was packed. A damaged kernel may start and stand still for ever, as no watchdog is
    /// awake yet, and a damaged init would start the machine again and again.
    fn sealed(&self, root: *mut File, name: &[u8], crc: u32, size: u32) -> Option<&'static mut [u8]> {
        let size = size as usize;
        let mut at = null_mut();
        if unsafe { (self.boot.memory)(2, size + 1, &mut at) } != 0 {
            return None;
        }
        let to = unsafe { core::slice::from_raw_parts_mut(at, size + 1) };
        let mut sum = 0;
        let good = read(root, name, to).is_some_and(|raw| {
            raw.len() == size && unsafe { (self.boot.crc32)(raw.as_ptr(), size, &mut sum) } == 0 && sum == crc
        });
        if !good {
            unsafe { (self.boot.free)(at) };
            return None;
        }
        Some(&mut to[..size])
    }

    /// The way to the kernel: the way to its partition, then the name.
    fn path(&self, device: Handle, to: &mut [u8]) -> Option<()> {
        let mut at = 0;
        for n in nodes(self.protocol(device, &PATH)?.cast()) {
            to.get_mut(at..at + n.len())?.copy_from_slice(n);
            at += n.len();
        }
        let file = Text::<16>::new().add(b"\\kernel");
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
    let mut loader = Loader { us, boot: unsafe { &*system.boot }, output: system.output, device: null_mut(), root: null_mut() };
    let Some(loaded) = loader.protocol(us, &LOADED) else { return BAD | 14 };
    loader.device = unsafe { (*loaded.cast::<Loaded>()).device };
    let Some(volume) = loader.protocol(loader.device, &VOLUME) else { return BAD | 14 };
    let volume = volume.cast::<Volume>();
    if unsafe { ((*volume).open)(volume, &mut loader.root) } != 0 {
        return BAD | 14;
    }
    if let Some(place) = loader.next() {
        loader.start(place, b"");
    }
    let usual = loader.place(b"\\buddy\\default").unwrap_or(b'2');
    loader.start(usual, b"");
    // Better the one from before than none. It is told, as nothing else is left to go back to.
    loader.start(b'2' + b'3' - usual, b" last=1");
    // Perhaps the disk was not awake yet, or the memory was in use in an odd way. Nobody is there to press a key.
    loader.say(b"nothing here can be started. Again in 10 seconds");
    unsafe {
        (loader.boot.stall)(10_000_000);
        ((*system.runtime).restart)(0, 0, 0, null_mut())
    }
}

#[panic_handler]
fn panic(_: &core::panic::PanicInfo) -> ! {
    loop {}
}
