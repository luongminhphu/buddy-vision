//! Finds the disk that this system came from, and makes room for the data on it at the first start.
//!
//! A disk of ours has a GPT with four partitions. The first is FAT, for the firmware, and says which system starts. The next
//! two have room for one system each. The last is all the rest, for the data. On a new disk it is small and called
//! "buddy-new". Only when it has got its size and its file system is it called "buddy-data". So a power cut in between only
//! means that this is done again, and nothing that holds data is ever formatted.
use crate::{grave, say, sys};
use std::fs::{self, File};
use std::io::{BufRead, BufReader, Error, Result};
use std::os::fd::AsRawFd;
use std::os::unix::fs::FileExt;
use std::process::{Command, Stdio};
use std::sync::{Mutex, TryLockError};
use std::time::Duration;

const SECTOR: u64 = 512;
const NEW: &str = "buddy-new";
const DATA: &str = "buddy-data";
pub const FLAGS: libc::c_ulong = libc::MS_NOSUID | libc::MS_NODEV | libc::MS_NOATIME;

/// Held while a tool may be at work. Two of them on one disk would ruin it, and whoever waits for what a program left behind
/// must not take away how a tool ended.
static TOOLS: Mutex<()> = Mutex::new(());

/// Does `f`, but not while a tool is at work.
pub fn unless_busy<T>(f: impl FnOnce() -> T) -> Option<T> {
    let _held = match TOOLS.try_lock() {
        Err(TryLockError::WouldBlock) => return None,
        held => held,
    };
    Some(f())
}

pub struct Disk {
    name: String,
    /// The partitions, from the first one on.
    pub parts: Vec<String>,
}

/// Every disk of ours that is there now. It is known by the name of its first partition.
fn ours() -> Vec<(Disk, String)> {
    let mut all = vec![];
    for e in fs::read_dir("/sys/class/block").into_iter().flatten().flatten() {
        let first = fs::read_to_string(e.path().join("uevent")).unwrap_or_default();
        let is = |word: &str| first.lines().any(|l| l == word);
        if !is("PARTN=1") || !is("PARTNAME=buddy-boot") {
            continue;
        }
        let (Ok(path), Ok(part)) = (fs::canonicalize(e.path()), e.file_name().into_string()) else { continue };
        let Some(name) = path.parent().and_then(|p| p.file_name()?.to_str()).map(str::to_owned) else { continue };
        let parts: Vec<_> = (1..=4).map(|n| format!("/dev/{}{n}", part.strip_suffix('1').unwrap_or(&part))).collect();
        if parts.iter().all(|p| fs::exists(p).unwrap_or(false)) {
            all.push((Disk { name, parts }, path.to_string_lossy().into_owned()));
        }
    }
    all.sort_by(|a, b| a.0.name.cmp(&b.0.name));
    all
}

/// The disk that this system came from. Those on USB take their time to wake up. When there is more than one of ours, the way
/// that the firmware read it tells: "/usb", "/nvme", "/mmc" or "/ata" is in the kernel's own name for it.
pub fn find(way: &str) -> Disk {
    loop {
        let late = sys::up() > Duration::from_secs(20);
        let mut all = ours();
        if let Some(i) = all.iter().position(|(_, path)| path.contains(way)).or((late && !all.is_empty()).then_some(0)) {
            if all.len() > 1 {
                grave!("there are {} disks with Buddy OS. This is the one at {}", all.len(), all[i].1);
            }
            return all.swap_remove(i).0;
        }
        if sys::up() > Duration::from_secs(60) {
            grave!("no disk of ours was found in a minute. Starting again");
            sys::restart(None);
        }
        sys::feed_dog();
        std::thread::sleep(Duration::from_millis(10));
    }
}

impl Disk {
    pub fn whole(&self) -> String {
        format!("/dev/{}", self.name)
    }
}

/// Mounts the data at `to`.
pub fn data(disk: &Disk, to: &str) -> Result<()> {
    unless_busy(|| sys::patiently(120, || mount(disk, to))).unwrap_or_else(|| Err(Error::other("it is being repaired")))
}

fn mount(disk: &Disk, to: &str) -> Result<()> {
    let file = File::options().read(true).write(true).open(format!("/dev/{}", disk.name))?;
    let size = fs::read_to_string(format!("/sys/class/block/{}/size", disk.name))?.trim().parse::<u64>().map_err(Error::other)?;
    let part = &disk.parts[3];
    let mut table = Table::read(&file, size)?;
    if table.name(3) == NEW {
        let (first, last) = table.grow(size)?;
        table.write(&file, size)?;
        resize(&file, 4, first, last)?;
        say!("the first start: making room for the data, {} MB", (last - first + 1) * SECTOR >> 20);
        // Whole groups of the file system are laid out when they are needed, so this takes a moment on any size.
        run("mke2fs", &["-q", "-F", "-t", "ext4", "-L", "buddy", "-m", "1", "-b", "4096", "-E", "lazy_itable_init=1,lazy_journal_init=0", part], &[0], None)?;
        File::open(part)?.sync_all()?;
        table.rename(3, DATA);
        table.write(&file, size)?;
    } else if table.name(3) != DATA {
        return Err(Error::other("the last partition is not ours"));
    }
    check(part)?;
    // After a power cut a large one may be busy for a while with what was being deleted.
    sys::patiently(1800, || sys::mount(part, to, "ext4", FLAGS, "errors=panic"))
}

/// Puts right what a power cut or a worn disk has done, as far as that loses nothing. 1 means repaired.
fn check(part: &str) -> Result<()> {
    mend(&File::options().read(true).write(true).open(part)?)?;
    run("e2fsck", &["-p", part], &[0, 1], None)
}

/// The head of an ext4 has two sectors, the sum of both is in the second, and at each start it is written over without a
/// journal. When the power fails between the two, one is new and one is old. They differ in counts and times only, which
/// e2fsck then puts right, but without a sum that fits it would not even begin.
fn mend(part: &impl FileExt) -> Result<()> {
    let mut head = [0; 1024];
    part.read_exact_at(&mut head, 1024)?;
    let sum = head[..1020].iter().fold(!0u32, |s, b| (0..8).fold(s ^ *b as u32, |s, _| (s >> 1) ^ (0x82f6_3b78 & (s & 1).wrapping_neg())));
    let sums = u32::from_le_bytes(head[100..104].try_into().unwrap()) & 0x400 != 0;
    if head[56..58] != [0x53, 0xef] || !sums || head[1020..] == sum.to_le_bytes() {
        return Ok(());
    }
    grave!("the head of the data was only half written");
    part.write_all_at(&sum.to_le_bytes(), 1024 + 1020)
}

/// Repairs at any price. What cannot be read or understood is lost, so this only runs when somebody has said so.
/// `at` hears how far it is, in percent.
pub fn repair(disk: &Disk, at: &dyn Fn(u64)) -> Result<()> {
    let _held = TOOLS.lock();
    if crate::ENDING.load(std::sync::atomic::Ordering::Relaxed) {
        return Err(Error::other("the data can be read again"));
    }
    run("e2fsck", &["-y", "-f", "-C", "1", &disk.parts[3]], &[0, 1], Some(at))
}

/// A line that e2fsck -C writes: "<pass> <done> <of> <disk>". Each of its five passes has the share that e2fsck itself
/// gives it on a screen.
fn percent(line: &str) -> Option<u64> {
    const TILL: [u64; 6] = [0, 70, 90, 92, 95, 100];
    let mut words = line.split(' ').map(str::parse::<u64>);
    let (pass, done, of) = (words.next()?.ok()?, words.next()?.ok()?, words.next()?.ok()?);
    let (from, to) = (*TILL.get(usize::try_from(pass.checked_sub(1)?).ok()?)?, *TILL.get(pass as usize)?);
    Some(from + done.min(of).saturating_mul(to - from) / of.max(1))
}

/// Runs one of the tools for file systems. A large disk may keep it busy for minutes, so the watchdog is fed meanwhile, but
/// not for ever.
fn run(program: &str, words: &[&str], good: &[i32], at: Option<&dyn Fn(u64)>) -> Result<()> {
    let _held = sys::patience(12 * 3600);
    let said = File::create("/run/said")?;
    let out = if at.is_some() { Stdio::piped() } else { said.try_clone()?.into() };
    let mut child = Command::new(format!("/bin/{program}")).args(words).stdin(Stdio::null()).stdout(out).stderr(said).spawn()?;
    // How far it is comes between its other words, and is read while it works.
    if let (Some(at), Some(out)) = (at, child.stdout.take()) {
        for line in BufReader::new(out).split(b'\n') {
            let line = line?;
            let line = String::from_utf8_lossy(&line);
            match percent(&line) {
                Some(done) => at(done),
                None => sys::log(false, program, &line),
            }
        }
    }
    let how = loop {
        if let Some(how) = child.try_wait()? {
            break how;
        }
        std::thread::sleep(Duration::from_millis(5));
    };
    for line in fs::read("/run/said")?.split(|b| *b == b'\n').filter(|l| !l.is_empty()) {
        sys::log(false, program, &String::from_utf8_lossy(line));
    }
    if how.code().is_some_and(|c| good.contains(&c)) { Ok(()) } else { Err(Error::other(format!("{program}: {how}"))) }
}

/// Tells the kernel that a partition has another size now, though another one of that disk is in use.
fn resize(disk: &File, number: i32, first: u64, last: u64) -> Result<()> {
    #[repr(C)]
    struct Part {
        start: i64,
        length: i64,
        number: i32,
        names: [u8; 128],
    }
    #[repr(C)]
    struct Ask {
        what: i32,
        flags: i32,
        size: i32,
        part: *mut Part,
    }
    let mut part = Part { start: (first * SECTOR) as i64, length: ((last - first + 1) * SECTOR) as i64, number, names: [0; 128] };
    let ask = Ask { what: 3, flags: 0, size: size_of::<Part>() as i32, part: &mut part };
    sys::done(unsafe { libc::ioctl(disk.as_raw_fd(), 0x1269, &ask) }).map(drop)
}

/// The list of partitions (GPT). It stands twice on a disk: at the beginning, and at the end.
struct Table {
    head: Vec<u8>,
    list: Vec<u8>,
}

const ENTRY: usize = 128;

fn number(b: &[u8], at: usize) -> u64 {
    u64::from_le_bytes(b[at..at + 8].try_into().unwrap())
}

impl Table {
    fn at(disk: &impl FileExt, sector: u64) -> Result<Self> {
        let mut head = vec![0; SECTOR as usize];
        disk.read_exact_at(&mut head, sector * SECTOR)?;
        let mut unsummed = head[..92].to_vec();
        unsummed[16..20].fill(0);
        let whole = &head[..8] == b"EFI PART" && head[12..16] == 92u32.to_le_bytes() && head[16..20] == crc(&unsummed).to_le_bytes();
        // 128 entries of 128 bytes, as every tool makes them
        if !whole || number(&head, 24) != sector || head[80..84] != 128u32.to_le_bytes() || head[84..88] != 128u32.to_le_bytes() {
            return Err(Error::other("no list of partitions"));
        }
        let mut list = vec![0; 128 * ENTRY];
        disk.read_exact_at(&mut list, number(&head, 72) * SECTOR)?;
        if head[88..92] != crc(&list).to_le_bytes() {
            return Err(Error::other("the list of partitions is damaged"));
        }
        Ok(Table { head, list })
    }

    /// The first, or when the power failed while that was written, the other.
    fn read(disk: &impl FileExt, size: u64) -> Result<Self> {
        Self::at(disk, 1).or_else(|e| Self::at(disk, size - 1).map_err(|_| e))
    }

    fn name(&self, i: usize) -> String {
        let name = self.list[i * ENTRY + 56..(i + 1) * ENTRY].as_chunks::<2>().0.iter().map(|c| u16::from_le_bytes(*c)).take_while(|c| *c != 0);
        char::decode_utf16(name).map(|c| c.unwrap_or('?')).collect()
    }

    fn rename(&mut self, i: usize, name: &str) {
        let to = &mut self.list[i * ENTRY + 56..(i + 1) * ENTRY];
        to.fill(0);
        to.chunks_exact_mut(2).zip(name.encode_utf16()).for_each(|(to, c)| to.copy_from_slice(&c.to_le_bytes()));
    }

    /// Gives the last partition all that is left of the disk. The first and the last sector of it.
    fn grow(&mut self, size: u64) -> Result<(u64, u64)> {
        let first = number(&self.list, 3 * ENTRY + 32);
        let last = ((size - 33) & !2047) - 1; // the other list needs 33 sectors
        if first >= last || self.list[4 * ENTRY..].iter().any(|b| *b != 0) {
            return Err(Error::other("unusual partitions"));
        }
        self.list[3 * ENTRY + 40..3 * ENTRY + 48].copy_from_slice(&last.to_le_bytes());
        Ok((first, last))
    }

    /// Writes both, the other one first: at any moment one of them is whole.
    fn write(&mut self, disk: &File, size: u64) -> Result<()> {
        for (here, there, list) in [(size - 1, 1, size - 33), (1, size - 1, 2)] {
            for (at, n) in [(24, here), (32, there), (48, size - 34), (72, list)] {
                self.head[at..at + 8].copy_from_slice(&n.to_le_bytes());
            }
            self.head[88..92].copy_from_slice(&crc(&self.list).to_le_bytes());
            self.head[16..20].fill(0);
            let sum = crc(&self.head[..92]);
            self.head[16..20].copy_from_slice(&sum.to_le_bytes());
            disk.write_all_at(&self.list, list * SECTOR)?;
            disk.write_all_at(&self.head, here * SECTOR)?;
            disk.sync_all()?;
        }
        Ok(())
    }
}

fn crc(b: &[u8]) -> u32 {
    !sys::crc(!0, b)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn how_far_a_repair_is() {
        assert_eq!(percent("1 0 80 /dev/sda4"), Some(0));
        assert_eq!(percent("1 40 80 /dev/sda4"), Some(35));
        assert_eq!(percent("2 80 80 /dev/sda4"), Some(90));
        assert_eq!(percent("5 3 3 /dev/sda4"), Some(100));
        for no in ["", "0 1 2 x", "6 1 2 x", "Pass 1: Checking inodes, blocks, and sizes", "/dev/sda4: 11/128000 files", "1 2", "1 9 0 x"] {
            assert!(percent(no).is_none_or(|p| p <= 70), "{no}");
        }
    }

    /// Tables made by another tool are read, and ours are good in its eyes.
    #[test]
    fn another_tool_agrees() {
        let path = std::env::temp_dir().join(format!("buddy-gpt-{}", std::process::id()));
        let (small, large) = ((64 << 20) / SECTOR, (300 << 20) / SECTOR);
        let tool = |words: &[&str], script: &str| {
            use std::io::Write;
            let mut c = Command::new("sfdisk").args(words).arg(&path).stdin(Stdio::piped()).stdout(Stdio::piped()).stderr(Stdio::piped()).spawn().unwrap();
            c.stdin.take().unwrap().write_all(script.as_bytes()).unwrap();
            let out = c.wait_with_output().unwrap();
            assert!(out.status.success(), "{out:?}");
            String::from_utf8([out.stdout, out.stderr].concat()).unwrap()
        };
        let disk = File::options().read(true).write(true).create(true).truncate(true).open(&path).unwrap();
        disk.set_len(small * SECTOR).unwrap();
        tool(&["-q"], "label: gpt\nstart=2048, size=16384, type=U, name=buddy-boot\nstart=18432, size=20480, name=buddy-a\nstart=38912, size=20480, name=buddy-b\nstart=59392, type=L, name=buddy-new\n");
        disk.set_len(large * SECTOR).unwrap(); // the image, on a larger disk
        let mut t = Table::read(&disk, large).unwrap();
        assert_eq!((t.name(0), t.name(3)), ("buddy-boot".into(), NEW.into()));
        let (first, last) = t.grow(large).unwrap();
        t.rename(3, DATA);
        t.write(&disk, large).unwrap();
        let seen = tool(&["--verify"], "");
        assert!(seen.contains("No errors detected"), "{seen}");
        let seen = tool(&["--dump"], "");
        assert!(seen.contains(&format!("start={first:>12}, size={:>12}", last - first + 1)) && seen.contains("name=\"buddy-data\""), "{seen}");
        // The power failed in the middle of the first: the other one still tells.
        disk.write_all_at(&[7; 300], SECTOR + 40).unwrap();
        assert_eq!(Table::read(&disk, large).unwrap().name(3), DATA);
        fs::remove_file(&path).unwrap();
    }
}
