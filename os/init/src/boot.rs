//! The systems on the first partition: which one starts, which one is on trial, and how a new one gets there.
//!
//! Each system is a folder: "s" and a number that only grows. It holds the kernel, `init` (this program), `system` (all the
//! rest, packed and read only), and what the firmware wants to know. One small file says which folder starts. A new system is
//! started once, by another small file, and becomes the one that starts only when it has shown that it works.
use crate::{say, sys};
use std::fs::{self, File};
use std::io::{Error, ErrorKind, Read, Result, Seek, Write};
use std::path::{Path, PathBuf};

const SPARE: u64 = 4 << 20; // left free, for the small files

#[derive(Clone)]
pub struct Boot {
    root: PathBuf,
    ours: String,
}

fn bad<T>(what: impl Into<String>) -> Result<T> {
    Err(Error::new(ErrorKind::InvalidData, what.into()))
}

/// The number in a system's name.
fn number(name: &str) -> Option<u64> {
    let digits = name.strip_prefix('s')?;
    (!digits.starts_with('0') && digits.len() < 20 && digits.bytes().all(|b| b.is_ascii_digit())).then(|| digits.parse().ok())?
}

fn file_allowed(name: &str) -> bool {
    let board = |n: &str| !n.is_empty() && n.len() < 60 && n.bytes().all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'-');
    matches!(name, "kernel" | "init" | "system" | "cmdline" | "cmdline.txt" | "config.txt") || name.strip_suffix(".dtb").is_some_and(board)
}

impl Boot {
    pub fn new(root: &str, ours: &str) -> Result<Self> {
        if number(ours).is_none() {
            return bad(format!("{ours:?} is no system"));
        }
        Ok(Boot { root: root.into(), ours: ours.into() })
    }

    /// A Raspberry Pi reads config.txt itself. Every other machine has our loader.
    fn pi(&self) -> bool {
        self.root.join("config.txt").exists()
    }

    /// The system that starts when nothing else is said.
    fn usual(&self) -> Result<String> {
        if !self.pi() {
            return Ok(fs::read_to_string(self.root.join("buddy/default"))?.trim().to_owned());
        }
        let config = fs::read_to_string(self.root.join("config.txt"))?;
        let folder = config.lines().rev().find_map(|l| l.trim().strip_prefix("os_prefix="));
        folder.map(|f| f.trim_end_matches('/').to_owned()).ok_or_else(|| Error::other("config.txt names no system"))
    }

    pub fn on_trial(&self) -> Result<bool> {
        Ok(self.usual()? != self.ours)
    }

    /// A newer one that is here, although we are what usually starts: it has not worked.
    pub fn failed(&self) -> Option<String> {
        let ours = number(&self.ours)?;
        let newest = self.systems().filter_map(|s| number(&s)).max()?;
        (newest > ours && !self.on_trial().ok()?).then(|| format!("s{newest}"))
    }

    /// For the app: which system runs, whether it is on trial, and which one has not worked.
    pub fn state(&self) -> Result<String> {
        Ok(format!("running={} trial={} failed={}", self.ours, self.on_trial()?, self.failed().unwrap_or_default()))
    }

    fn systems(&self) -> impl Iterator<Item = String> {
        fs::read_dir(&self.root).into_iter().flatten().flatten().filter_map(|e| e.file_name().into_string().ok()).filter(|n| number(n).is_some())
    }

    fn writable(&self, yes: bool) -> Result<()> {
        if cfg!(test) {
            return Ok(());
        }
        let how = libc::MS_REMOUNT | libc::MS_NOSUID | libc::MS_NODEV | libc::MS_NOEXEC | libc::MS_NOATIME | if yes { 0 } else { libc::MS_RDONLY };
        sys::mount("", self.root.to_str().unwrap(), "", how, "")
    }

    /// The new name goes into one sector, so the file is the old one or the new one, never half.
    fn say(&self, file: &str, what: &str) -> Result<()> {
        let (new, to) = (self.root.join("new"), self.root.join(file));
        let mut f = File::create(&new)?;
        f.write_all(what.as_bytes())?;
        f.sync_all()?;
        fs::rename(&new, &to)?;
        self.settle()
    }

    /// All that was changed is on the disk for good. On FAT the first call hands everything to the disk, names too, but lets
    /// the disk keep it in its own memory. Only the second one makes it write that down.
    fn settle(&self) -> Result<()> {
        let root = File::open(&self.root)?;
        sys::done(unsafe { libc::syncfs(std::os::fd::AsRawFd::as_raw_fd(&root)) })?;
        root.sync_all()
    }

    fn config(&self, system: &str) -> Result<String> {
        Ok(format!("{}\nos_prefix={system}/\n", fs::read_to_string(self.root.join(system).join("config.txt"))?.trim_end()))
    }

    /// We work, so we are the one that starts from now on.
    pub fn keep(&self) -> Result<()> {
        if !self.on_trial()? {
            return Ok(());
        }
        self.writable(true)?;
        let done = if self.pi() { self.config(&self.ours).and_then(|c| self.say("config.txt", &c)) } else { self.say("buddy/default", &format!("{}\n", self.ours)) };
        self.writable(false)?;
        done.inspect(|_| say!("{} works and stays", self.ours))
    }

    /// Puts a new system beside ours, so that the next start tries it. Nothing that ours needs is touched, and the small
    /// file comes last. The program that asks has checked who made it.
    pub fn install(&self, mut from: File) -> Result<String> {
        if self.on_trial()? {
            return Err(Error::other("the running system has yet to show that it works"));
        }
        self.writable(true)?;
        let done = self.lay_down(&mut from);
        self.writable(false)?;
        done
    }

    fn lay_down(&self, from: &mut File) -> Result<String> {
        let whole = from.metadata()?.len();
        let Some(Entry { name, size: size @ 1..=32 }) = Entry::next(from)? else { return bad("this is no system") };
        let mut id = String::new();
        (&*from).take(size).read_to_string(&mut id)?;
        let id = id.trim().to_owned();
        let (Some(new), true) = (number(&id), name == "id") else { return bad("this is no system") };
        if new <= number(&self.ours).unwrap() {
            return bad(format!("{id} is not newer than {}", self.ours));
        }
        for file in ["tryboot.txt", "buddy/next", "new"] {
            match fs::remove_file(self.root.join(file)) {
                Err(e) if e.kind() != ErrorKind::NotFound => return Err(e),
                _ => {}
            }
        }
        for old in self.systems().filter(|s| *s != self.ours).collect::<Vec<_>>() {
            fs::remove_dir_all(self.root.join(old))?;
        }
        self.settle()?;
        if free(&self.root)? < whole + SPARE {
            return Err(Error::other("no room for the new system"));
        }
        let folder = self.root.join(&id);
        fs::create_dir(&folder)?;
        let mut have = vec![];
        from.seek(std::io::SeekFrom::Start(1024))?;
        while let Some(e) = Entry::next(from)? {
            if !file_allowed(&e.name) || have.contains(&e.name) {
                return bad(format!("unexpected in a system: {:?}", e.name));
            }
            let at = from.stream_position()?;
            let mut to = File::options().write(true).create_new(true).open(folder.join(&e.name))?;
            if std::io::copy(&mut (&*from).take(e.size), &mut to)? != e.size {
                return bad("the new system is cut short");
            }
            sys::settle(&to)?;
            from.seek(std::io::SeekFrom::Start(at))?;
            if !same(&mut (&*from).take(e.size), &mut File::open(folder.join(&e.name))?)? {
                return Err(Error::other(format!("the disk did not keep {}", e.name)));
            }
            from.seek(std::io::SeekFrom::Start(at + e.size.next_multiple_of(512)))?;
            have.push(e.name);
        }
        for need in ["kernel", "init", "system", if self.pi() { "config.txt" } else { "cmdline" }] {
            if !have.iter().any(|h| h == need) {
                return bad(format!("the new system lacks {need}"));
            }
        }
        self.settle()?;
        if self.pi() { self.say("tryboot.txt", &self.config(&id)?)? } else { self.say("buddy/next", &format!("{id}\n"))? }
        say!("{id} is in place and will be tried");
        Ok(id)
    }

    /// What the firmware has to hear at a restart.
    pub fn words(&self) -> Option<&'static str> {
        (self.pi() && self.root.join("tryboot.txt").exists()).then_some("0 tryboot")
    }
}

fn free(path: &Path) -> Result<u64> {
    let mut s = unsafe { std::mem::zeroed::<libc::statvfs>() };
    sys::done(unsafe { libc::statvfs(sys::c(path.to_str().unwrap()).as_ptr(), &mut s) })?;
    #[allow(clippy::unnecessary_cast)] // not the same size on every chip
    Ok(s.f_bavail as u64 * s.f_frsize as u64)
}

fn same(a: &mut impl Read, b: &mut impl Read) -> Result<bool> {
    let (mut one, mut two) = (vec![0; 1 << 16], vec![0; 1 << 16]);
    loop {
        let size = a.read(&mut one)?;
        if size == 0 {
            return Ok(b.read(&mut two[..1])? == 0);
        }
        match b.read_exact(&mut two[..size]) {
            Err(e) if e.kind() == ErrorKind::UnexpectedEof => return Ok(false),
            r => r?,
        }
        if one[..size] != two[..size] {
            return Ok(false);
        }
    }
}

/// One file in a tar.
struct Entry {
    name: String,
    size: u64,
}

impl Entry {
    fn next(from: &mut File) -> Result<Option<Self>> {
        let mut b = [0; 512];
        match from.read_exact(&mut b) {
            Err(e) if e.kind() == ErrorKind::UnexpectedEof => return bad("the new system is cut short"),
            r => r?,
        }
        if b == [0; 512] {
            return Ok(None);
        }
        let text = |b: &[u8]| std::str::from_utf8(b).ok().map(|s| s.trim_matches([' ', '\0']).to_owned());
        let octal = |b: &[u8]| text(b).and_then(|s| u64::from_str_radix(&s, 8).ok());
        let sum: u64 = b.iter().enumerate().map(|(i, b)| if (148..156).contains(&i) { 32 } else { *b as u64 }).sum();
        let (Some(name), Some(size), Some(said)) = (text(&b[..100]), octal(&b[124..136]), octal(&b[148..156])) else { return bad("unreadable") };
        if said != sum || !matches!(b[156], 0 | b'0') {
            return bad("the new system is damaged");
        }
        Ok(Some(Entry { name, size }))
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::process::Command;

    fn place(name: &str) -> PathBuf {
        let p = std::env::temp_dir().join(format!("buddy-boot-{}-{name}", std::process::id()));
        let _ = fs::remove_dir_all(&p);
        fs::create_dir_all(p.join("boot/buddy")).unwrap();
        p
    }

    fn pack(p: &Path, id: &str, files: &[(&str, &[u8])]) -> File {
        let from = p.join("from");
        let _ = fs::remove_dir_all(&from);
        fs::create_dir(&from).unwrap();
        fs::write(from.join("id"), id).unwrap();
        files.iter().for_each(|(n, b)| fs::write(from.join(n), b).unwrap());
        let tar = p.join("new.tar");
        let ok = Command::new("tar").arg("-C").arg(&from).arg("--format=ustar").arg("-cf").arg(&tar).arg("id").args(files.iter().map(|(n, _)| n)).status().unwrap();
        assert!(ok.success());
        File::open(tar).unwrap()
    }

    const GOOD: &[(&str, &[u8])] = &[("kernel", &[1; 5000]), ("init", b"i"), ("system", &[3; 200_000]), ("cmdline", b"quiet\n"), ("config.txt", b"arm_64bit=1\n")];

    #[test]
    fn a_new_system_is_tried_and_stays() {
        for pi in [false, true] {
            let p = place(if pi { "pi" } else { "pc" });
            let root = p.join("boot");
            for old in ["s5", "s3"] {
                fs::create_dir(root.join(old)).unwrap();
                fs::write(root.join(old).join("kernel"), old).unwrap();
            }
            if pi { fs::write(root.join("config.txt"), "arm_64bit=1\nos_prefix=s5/\n") } else { fs::write(root.join("buddy/default"), "s5\n") }.unwrap();
            let boot = Boot::new(root.to_str().unwrap(), "s5").unwrap();
            assert!(!boot.on_trial().unwrap() && boot.failed().is_none());
            assert_eq!(boot.words(), None);
            assert_eq!(boot.install(pack(&p, "s12", GOOD)).unwrap(), "s12");
            assert!(!root.join("s3").exists() && root.join("s5/kernel").exists());
            assert_eq!(fs::read(root.join("s12/system")).unwrap(), [3; 200_000]);
            assert_eq!(boot.usual().unwrap(), "s5");
            assert_eq!(boot.words(), pi.then_some("0 tryboot"));
            // Seen from the old one, later: it came back.
            assert_eq!(boot.failed().as_deref(), Some("s12"));
            let new = Boot::new(root.to_str().unwrap(), "s12").unwrap();
            assert!(new.on_trial().unwrap() && new.failed().is_none());
            assert!(new.install(pack(&p, "s13", GOOD)).is_err(), "nothing is laid down while on trial");
            new.keep().unwrap();
            assert!(!new.on_trial().unwrap() && root.join("s5").exists());
            fs::remove_dir_all(&p).unwrap();
        }
    }

    #[test]
    fn what_is_not_a_system_changes_nothing_that_starts() {
        let p = place("bad");
        let root = p.join("boot");
        fs::create_dir(root.join("s5")).unwrap();
        fs::write(root.join("buddy/default"), "s5\n").unwrap();
        let boot = Boot::new(root.to_str().unwrap(), "s5").unwrap();
        let without = |n: &str| GOOD.iter().copied().filter(|(m, _)| *m != n).collect::<Vec<_>>();
        let with = |n: &'static str| [GOOD, &[(n, b"x".as_slice())]].concat();
        let mut wrong = vec![pack(&p, "s5", GOOD), pack(&p, "s4", GOOD), pack(&p, "s-1", GOOD), pack(&p, "../s9", GOOD), pack(&p, "", GOOD)];
        wrong.extend(["kernel", "init", "system", "cmdline"].map(|n| pack(&p, "s9", &without(n))));
        wrong.extend(["passwd", ".dtb", "A.dtb"].map(|n| pack(&p, "s9", &with(n))));
        // Cut short, at many places, and with one bit turned in the head of a file.
        for cut in [0, 100, 512, 700, 1024, 1500, 3000, 100_000, 208_000] {
            drop(pack(&p, "s9", GOOD));
            let f = File::options().read(true).write(true).open(p.join("new.tar")).unwrap();
            f.set_len(cut).unwrap();
            fs::rename(p.join("new.tar"), p.join("cut")).unwrap();
            wrong.push(f);
        }
        drop(pack(&p, "s9", GOOD));
        let mut b = fs::read(p.join("new.tar")).unwrap();
        b[1024 + 130] ^= 1;
        fs::write(p.join("new.tar"), b).unwrap();
        wrong.push(File::open(p.join("new.tar")).unwrap());
        for (i, f) in wrong.into_iter().enumerate() {
            assert!(boot.install(f).is_err(), "number {i} was taken");
            assert!(!root.join("buddy/next").exists() && boot.usual().unwrap() == "s5" && root.join("s5").exists(), "number {i}");
        }
        assert!(boot.install(pack(&p, "s9", GOOD)).is_ok(), "and a good one still goes in after all that");
        fs::remove_dir_all(&p).unwrap();
    }
}
