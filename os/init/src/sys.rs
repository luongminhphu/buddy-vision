//! The few things that Rust's own library does not ask of Linux.
use std::ffi::CString;
use std::fs;
use std::io::{Error, Result, Write};
use std::os::fd::{AsRawFd, FromRawFd, OwnedFd};
use std::sync::OnceLock;
use std::time::Duration;

/// For calls that say -1 when something went wrong.
pub fn done(code: impl Into<i64>) -> Result<i64> {
    match code.into() {
        -1 => Err(Error::last_os_error()),
        n => Ok(n),
    }
}

pub fn own(fd: i32) -> Result<OwnedFd> {
    done(fd).map(|fd| unsafe { OwnedFd::from_raw_fd(fd as i32) })
}

pub fn c(s: &str) -> CString {
    CString::new(s).expect("a zero in a name")
}

pub fn mount(from: &str, to: &str, kind: &str, flags: libc::c_ulong, words: &str) -> Result<()> {
    let (f, t, k, w) = (c(from), c(to), c(kind), c(words));
    done(unsafe { libc::mount(f.as_ptr(), t.as_ptr(), k.as_ptr(), flags, w.as_ptr().cast()) }).map(drop).map_err(|e| Error::new(e.kind(), format!("{from} at {to}: {e}")))
}

pub fn unmount(from: &str) -> Result<()> {
    patiently(120, || done(unsafe { libc::umount2(c(from).as_ptr(), 0) })).map(drop)
}

/// How long the machine runs.
pub fn up() -> Duration {
    let mut t = unsafe { std::mem::zeroed::<libc::timespec>() };
    unsafe { libc::clock_gettime(libc::CLOCK_BOOTTIME, &mut t) };
    Duration::new(t.tv_sec as u64, t.tv_nsec as u32)
}

pub fn luck() -> u64 {
    let mut b = [0; 8];
    unsafe { libc::getrandom(b.as_mut_ptr().cast(), 8, 0) };
    u64::from_ne_bytes(b)
}

/// Everything written to that file is on the disk, and will not be read from memory any more.
pub fn settle(file: &fs::File) -> Result<()> {
    file.sync_all()?;
    let_go(file, 0, 0);
    Ok(())
}

/// So much of a file, or with 0 all from there on, need not stay in memory. What is not yet on the disk stays.
pub fn let_go(file: &fs::File, at: u64, length: u64) {
    unsafe { libc::posix_fadvise(file.as_raw_fd(), at as _, length as _, libc::POSIX_FADV_DONTNEED) };
}

/// So many bytes can still be written there without the disk's reserve for root.
pub fn free(path: &std::path::Path) -> Result<u64> {
    let path = CString::new(path.as_os_str().as_encoded_bytes())?;
    let mut s = unsafe { std::mem::zeroed::<libc::statvfs>() };
    done(unsafe { libc::statvfs(path.as_ptr(), &mut s) })?;
    Ok(s.f_bavail as u64 * s.f_frsize as u64)
}

/// Goes on with a CRC32, which begins and ends turned round: `!crc(!0, all)`.
pub fn crc(so_far: u32, b: &[u8]) -> u32 {
    b.iter().fold(so_far, |c, b| CRC[(c as u8 ^ b) as usize] ^ (c >> 8))
}

const CRC: [u32; 256] = {
    let mut all = [0; 256];
    let mut i = 0;
    while i < 256 {
        let (mut c, mut bit) = (i as u32, 0);
        while bit < 8 {
            c = if c & 1 == 1 { 0xedb8_8320 ^ (c >> 1) } else { c >> 1 };
            bit += 1;
        }
        all[i] = c;
        i += 1;
    }
    all
};

static LOG: OnceLock<fs::File> = OnceLock::new();

/// Writes a line into the kernel's own log, which is in memory and has a fixed size. Only what is grave also goes out at the
/// serial port, because that one is slow.
pub fn log(grave: bool, who: &str, what: &str) {
    let file = LOG.get_or_init(|| fs::File::options().write(true).open("/dev/kmsg").unwrap_or_else(|_| fs::File::options().write(true).open("/dev/null").unwrap()));
    // The kernel takes just under 1000 bytes in one go.
    for part in what.as_bytes().chunks(900) {
        // Without the end of a line it would wait for more, and not be shown.
        let line = [format!("<{}>{who}: ", if grave { 3 } else { 6 }).as_bytes(), part, b"\n"].concat();
        let _ = (&*file).write(&line);
    }
}

static DOGS: OnceLock<Vec<fs::File>> = OnceLock::new();

/// The machine's own watchdog, or each of them when it has more, starts everything again unless it hears from us. Only the
/// main thread feeds it, the one that everything depends on.
pub fn wake_dog() {
    let mut dogs = vec![];
    for one in fs::read_dir("/sys/class/watchdog").into_iter().flatten().flatten() {
        let Ok(dog) = fs::File::options().write(true).open(std::path::Path::new("/dev").join(one.file_name())) else { continue };
        let mut seconds = 15; // the longest that a Raspberry Pi's can wait
        match done(unsafe { libc::ioctl(dog.as_raw_fd(), 0xc004_5706u32 as _, &mut seconds) }) {
            Ok(_) => log(false, "init", &format!("the watchdog waits {seconds} s")),
            Err(e) => log(true, "init", &format!("the watchdog waits as long as it wants: {e}")),
        }
        dogs.push(dog);
    }
    if dogs.is_empty() {
        log(true, "init", "this machine has no watchdog");
    }
    let _ = DOGS.set(dogs);
}

/// Where the first sector of a file is on its partition, in bytes. The file system has to be FAT or alike.
pub fn sector_of(file: &fs::File) -> Result<u64> {
    let (mut block, mut size) = (0i32, 0i32);
    done(unsafe { libc::ioctl(file.as_raw_fd(), 1 as _, &mut block) })?; // FIBMAP
    done(unsafe { libc::ioctl(file.as_raw_fd(), 2 as _, &mut size) })?; // FIGETBSZ
    if block <= 0 || size <= 0 {
        return Err(Error::other("a file is nowhere"));
    }
    Ok(block as u64 * size as u64)
}

/// For the few calls that may rightly take longer than the watchdog waits, such as mounting a large disk after a power cut:
/// it is fed until the answer is dropped, but not longer than this. Another thread has no such right: the main one may hang.
pub fn patience(seconds: u64) -> Option<std::sync::mpsc::Sender<()>> {
    if unsafe { libc::gettid() } != unsafe { libc::getpid() } {
        return None;
    }
    let (held, wait) = std::sync::mpsc::channel();
    // Without that thread, for want of memory, it is only this once.
    feed_dog();
    let _ = std::thread::Builder::new().spawn(move || {
        for _ in 0..seconds {
            feed_dog();
            if wait.recv_timeout(Duration::from_secs(1)) != Err(std::sync::mpsc::RecvTimeoutError::Timeout) {
                break;
            }
        }
    });
    Some(held)
}

pub fn patiently<T>(seconds: u64, what: impl FnOnce() -> T) -> T {
    let _held = patience(seconds);
    what()
}

pub fn feed_dog() {
    for mut dog in DOGS.get().into_iter().flatten() {
        let _ = dog.write(b"1");
    }
}

#[macro_export]
macro_rules! say {
    ($($what:tt)*) => { $crate::sys::log(false, "init", &format!($($what)*)) };
}

#[macro_export]
macro_rules! grave {
    ($($what:tt)*) => { $crate::sys::log(true, "init", &format!($($what)*)) };
}

/// Starts the machine again, at once, when the disks have all. With words for the firmware of a Raspberry Pi, if there are any.
pub fn restart(words: Option<&str>) -> ! {
    patiently(120, || unsafe { libc::sync() });
    unsafe {
        if let Some(words) = words {
            let (one, two, how) = (libc::LINUX_REBOOT_MAGIC1, libc::LINUX_REBOOT_MAGIC2, libc::LINUX_REBOOT_CMD_RESTART2);
            libc::syscall(libc::SYS_reboot, one, two, how, c(words).as_ptr());
        }
        libc::reboot(libc::RB_AUTOBOOT);
    }
    std::process::exit(1) // the kernel cannot be without us, and starts again too
}
