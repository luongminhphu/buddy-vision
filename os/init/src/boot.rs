//! The systems on the disk: which one starts, which one is on trial, and how a new one gets there.
//!
//! There are two places, partitions 2 and 3, each for one whole system: a FAT file system that was made when it was built,
//! with the kernel, `init` (this program), `system` (all the rest, packed and read only) and what the firmware wants to know.
//! The very last sector of the place says which system is there, and is written only once all of it is.
//!
//! Partition 1 says which place starts, in small files that are never made, moved or made longer. Each has one sector, which is
//! written over on the disk itself, past the file system: nothing else there is touched, and it is the old one or the new one.
//! A new system is started once, and becomes the one that starts only when it has
//! shown that it works. Raspberry Pi calls this "tryboot_a_b"; every other machine has our loader.
use crate::{grave, say, sys, verify};
use sha2::{Digest, Sha256};
use std::collections::HashMap;
use std::fs::File;
use std::io::{Error, ErrorKind, Read, Result, Seek, SeekFrom, Write};
use std::os::unix::fs::{FileExt, OpenOptionsExt};
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex, PoisonError};

const SECTOR: u64 = 512;
const PIECE: usize = 1 << 20;
const LEFT: &str = "# left for its damage"; // to a Raspberry Pi, and to our loader, this line is nothing

/// What was read of the few sectors that decide. A sick disk may need half a minute to say that it cannot read one, so it is
/// asked only once, and that one counts as empty.
pub type Seen = Arc<Mutex<HashMap<(PathBuf, u64), [u8; SECTOR as usize]>>>;

#[derive(Clone)]
pub struct Boot {
    pub first: PathBuf, // partition 1
    pub usual: u64,     // where on it that says which place starts, in bytes
    pub next: u64,      // and which one is only tried
    pub places: [PathBuf; 2],
    pub ours: usize, // 2 or 3
    pub pi: bool,
    pub keys: verify::Keys, // whose new systems are taken
    pub number: u64,        // the running system's, as it was built into the kernel's line
    pub end: (PathBuf, u64), // the last sector of our place, on the whole disk: the place itself is shut while it is mounted
    pub scratch: PathBuf,   // a folder on the data, for a file that only we can reach
    pub seen: Seen,
}

fn bad<T>(what: impl Into<String>) -> Result<T> {
    Err(Error::new(ErrorKind::InvalidData, what.into()))
}

/// What the last sector of a place says, and the first of the file that brings a new system.
#[derive(Clone, Debug, PartialEq)]
struct Label {
    id: u64,
    size: u64,
}

impl Label {
    fn parse(raw: &[u8]) -> Option<Self> {
        let line = std::str::from_utf8(raw).ok()?.split_once('\n')?.0;
        let mut words = line.split(' ');
        let good = words.next()? == "buddy-system" && words.next()? == std::env::consts::ARCH;
        let label = Label { id: words.next()?.strip_prefix('s')?.parse().ok()?, size: words.next()?.parse().ok()? };
        words.next()?.parse::<u32>().ok()?; // a CRC32 of it all, which the signature has made needless
        (good && words.next().is_none() && label.id > 0 && label.size > 0).then_some(label)
    }
}

impl Boot {
    /// The system in a place, if there is a whole one.
    fn label(&self, place: usize) -> Option<Label> {
        let place = &self.places[place - 2];
        let end = File::open(place).and_then(|mut f| f.seek(SeekFrom::End(0))).ok()?;
        Label::parse(&self.sector(place, end.checked_sub(SECTOR)?))
    }

    fn sector(&self, of: &Path, at: u64) -> [u8; SECTOR as usize] {
        *self.seen.lock().unwrap_or_else(PoisonError::into_inner).entry((of.into(), at)).or_insert_with(|| {
            let mut raw = [0; SECTOR as usize];
            if let Err(e) = File::open(of).and_then(|f| f.read_exact_at(&mut raw, at)) {
                grave!("{} at {at}: {e}", of.display());
                raw = [0; SECTOR as usize];
            }
            raw
        })
    }

    /// It is written anew, so what was seen no longer counts.
    fn forget(&self, of: &Path) {
        self.seen.lock().unwrap_or_else(PoisonError::into_inner).retain(|(path, _), _| path != of);
    }

    /// The number of the system in a place. The running one knows its own without the label too.
    fn id(&self, place: usize) -> Option<u64> {
        self.label(place).map(|l| l.id).or((place == self.ours && self.number > 0).then_some(self.number))
    }

    fn name(&self, place: usize) -> String {
        self.id(place).map(|id| format!("s{id}")).unwrap_or_default()
    }

    fn other(&self) -> usize {
        5 - self.ours
    }

    /// The place that starts when nothing else is said. If that cannot be read it is 2, as for our loader.
    fn usual(&self) -> usize {
        let said = self.read(self.usual);
        said.lines().find_map(|l| l.strip_prefix(if self.pi { "boot_partition=" } else { "" })?.parse().ok()).filter(|p| [2, 3].contains(p)).unwrap_or(2)
    }

    fn set_usual(&self, place: usize, left: bool) -> Result<()> {
        let left = if left { LEFT } else { "" };
        if self.pi {
            self.say(self.usual, &format!("[all]\ntryboot_a_b=1\nboot_partition={place}\n[tryboot]\nboot_partition={}\n{left}\n", 5 - place))
        } else {
            self.say(self.usual, &format!("{place}\n{left}\n"))
        }
    }

    /// One system was left for its damage, and no new one has come since. Then nobody leaves again, or with two damaged ones
    /// the machine would go from one to the other for ever.
    pub fn left(&self) -> bool {
        self.read(self.usual).lines().any(|l| l == LEFT)
    }

    /// We are the usual one, and damaged: away from here, once, if there is another one. See `give_way`.
    pub fn leave(&self) -> bool {
        !self.on_trial() && !self.left() && self.label(self.other()).is_some() && self.set_usual(self.ours, true).is_ok()
    }

    /// Is there a new one that has not been started yet?
    fn waiting(&self) -> bool {
        self.read(self.next).trim() == self.other().to_string() && self.label(self.other()).is_some()
    }

    pub fn on_trial(&self) -> bool {
        self.usual() != self.ours
    }

    /// A newer one that is here and has been started, although we are what usually starts: it has not worked.
    pub fn failed(&self) -> Option<String> {
        let (ours, other) = (self.id(self.ours)?, self.id(self.other())?);
        (other > ours && !self.waiting() && !self.on_trial()).then(|| self.name(self.other()))
    }

    /// For the app: which system runs, whether it is on trial, which one waits for a restart, and which one has not worked.
    pub fn state(&self) -> Result<String> {
        let waits = if self.waiting() { self.name(self.other()) } else { String::new() };
        Ok(format!("running={} trial={} waiting={waits} failed={}{}", self.name(self.ours), self.on_trial(), self.failed().unwrap_or_default(), if self.left() { " damaged=true" } else { "" }))
    }

    fn read(&self, at: u64) -> String {
        String::from_utf8_lossy(&self.sector(&self.first, at)).into_owned()
    }

    /// Writes over the one sector that such a file has, and nothing beside it.
    fn say(&self, at: u64, what: &str) -> Result<()> {
        self.lay_sector(&self.first, at, what)
    }

    fn lay_sector(&self, of: &Path, at: u64, what: &str) -> Result<()> {
        #[repr(align(4096))]
        struct Aligned([u8; SECTOR as usize]);
        let mut raw = Aligned([b'\n'; SECTOR as usize]);
        raw.0[..what.len()].copy_from_slice(what.as_bytes());
        let past_memory = if cfg!(test) { 0 } else { libc::O_DIRECT };
        let f = File::options().write(true).custom_flags(past_memory).open(of)?;
        self.forget(of);
        let done = f.write_all_at(&raw.0, at).and_then(|()| f.sync_all());
        self.forget(of); // the other thread may have looked meanwhile
        done
    }

    /// Our own label, written anew where the disk has lost it: our loader goes back to no place without one. Only for a
    /// system that has been found whole.
    pub fn mend(&self) {
        if self.label(self.ours).is_some() || self.number == 0 {
            return;
        }
        let label = format!("buddy-system {} s{} 1 0\n", std::env::consts::ARCH, self.number);
        match self.lay_sector(&self.end.0, self.end.1, &label) {
            Ok(()) => say!("the label of s{} was gone, and is written again", self.number),
            Err(e) => grave!("the label of s{} is gone, and cannot be written: {e}", self.number),
        }
        self.forget(&self.places[self.ours - 2]);
    }

    /// We are the usual one and cannot go on. If there is a whole system in the other place, it gets one start.
    pub fn give_way(&self) -> Option<&'static str> {
        if self.on_trial() || self.label(self.other()).is_none() || self.say(self.next, &format!("{}\n", self.other())).is_err() {
            return None;
        }
        self.words()
    }

    /// We work, so we are the one that starts from now on.
    pub fn keep(&self) -> Result<()> {
        if !self.on_trial() {
            return Ok(());
        }
        self.set_usual(self.ours, self.left())?;
        say!("{} works and stays", self.name(self.ours));
        Ok(())
    }

    /// Lays a new system down in the other place, so that the next start tries it. Nothing that ours needs is touched.
    /// Only one that is signed with a key of ours, see verify.rs.
    pub fn install(&self, mut from: File) -> Result<String> {
        if self.on_trial() {
            return Err(Error::other("the running system has yet to show that it works"));
        }
        let mut raw = [0; SECTOR as usize];
        from.read_exact(&mut raw).map_err(|_| Error::other("this is no system"))?;
        let Some(new) = Label::parse(&raw) else { return bad("this is no system for this machine") };
        // Without its label, the number that the running system was built with still says what is newer.
        let Some(ours) = self.id(self.ours) else { return Err(Error::other("the number of the running system is not known, so nothing can be called newer")) };
        if new.id <= ours {
            return bad(format!("s{} is not newer than s{ours}", new.id));
        }
        if from.metadata()?.len().checked_sub(SECTOR) != Some(new.size) {
            return bad("the new system is cut short");
        }
        let mut to = File::options().read(true).write(true).open(&self.places[self.other() - 2])?;
        let last = to.seek(SeekFrom::End(-(SECTOR as i64)))?;
        if new.size > last {
            return Err(Error::other("no room for the new system"));
        }
        // The copy below lands beside the database, which stops the app for good when it cannot write its log.
        let short = short_of(sys::free(&self.scratch)?, new.size);
        if short > 0 {
            return bad(format!("no room: {short} MB more is needed"));
        }
        // The app owns its file and may change it at any moment, also through memory that it has mapped, after closing it
        // (so a lease would not hold it either). What is checked and laid down is a copy that nobody else can reach.
        let mut own = File::options().read(true).write(true).mode(0o600).custom_flags(libc::O_TMPFILE).open(&self.scratch)?;
        let mut sum = Sha256::new();
        copy(&mut from, Some(&mut own), new.size, &mut |piece| sum.update(piece))?;
        let sum = sum.finalize();
        // Before anything is touched: a forged one must not cost us the system that we could go back to.
        if !verify::signed(&self.keys, &raw, &verify::said(new.id, new.size, &sum)) {
            return bad("the new system is damaged, or not signed by Buddy Vision");
        }
        own.rewind()?;
        // From here on there is none in that place, until all of the new one is.
        if self.waiting() {
            self.say(self.next, "0\n")?;
        }
        to.write_all(&[0; SECTOR as usize])?;
        to.sync_all()?;
        self.forget(&self.places[self.other() - 2]);
        to.seek(SeekFrom::Start(0))?;
        copy(&mut own, Some(&mut to), new.size, &mut |_| {})?;
        drop(own); // the read-back needs only the sum, and the database may need the room
        // One that fails this gets no label, so nothing starts it.
        to.rewind()?;
        let mut back = Sha256::new();
        copy(&mut to, None, new.size, &mut |piece| back.update(piece))?;
        if back.finalize() != sum {
            return Err(Error::other("the disk did not keep the new system"));
        }
        to.seek(SeekFrom::Start(last))?;
        to.write_all(&raw)?;
        to.sync_all()?;
        self.forget(&self.places[self.other() - 2]);
        if self.left() {
            self.set_usual(self.ours, false)?;
        }
        self.say(self.next, &format!("{}\n", self.other()))?;
        say!("s{} is in place and will be tried", new.id);
        Ok(format!("s{}", new.id))
    }

    /// What the firmware has to hear at a restart. A Raspberry Pi's tries the new one only when it is told so. From then on
    /// that one counts as started, as with our loader.
    pub fn words(&self) -> Option<&'static str> {
        (self.pi && self.waiting() && self.say(self.next, "0\n").is_ok()).then_some("0 tryboot")
    }
}

/// Is a file still what was packed? `sum` is "<crc>:<size>".
pub fn whole(file: &mut File, sum: &str) -> bool {
    let Some((crc, size)) = sum.split_once(':').and_then(|(c, s)| Some((c.parse::<u32>().ok()?, s.parse::<u64>().ok()?))) else { return false };
    let good = |file: &mut File| {
        let mut is = !0;
        file.rewind().and_then(|()| copy(file, None, size, &mut |piece| is = sys::crc(is, piece))).is_ok() && !is == crc
    };
    // Once more from the disk itself: it may have been a passing fault.
    good(file) || (sys::settle(file).is_ok() && good(file))
}

/// What is left free for the database's log while the copy is there: sixteen pieces of it, far more than the app writes
/// in the minutes that an update takes.
const LOG_ROOM: u64 = 256 << 20;

/// How many MB are missing for a copy of `size`.
fn short_of(free: u64, size: u64) -> u64 {
    (size + LOG_ROOM).saturating_sub(free).div_ceil(1 << 20)
}

/// Reads so much, writes it down for good if it has to go somewhere, and shows each piece. The memory stays small.
fn copy(from: &mut File, mut to: Option<&mut File>, size: u64, see: &mut dyn FnMut(&[u8])) -> Result<()> {
    let mut piece = vec![0; PIECE];
    let mut left = size;
    while left > 0 {
        let now = left.min(PIECE as u64) as usize;
        from.read_exact(&mut piece[..now])?;
        see(&piece[..now]);
        if to.is_none() {
            sys::let_go(from, size - left, now as u64); // the whole system would stay held, for one look
        }
        left -= now as u64;
        if let Some(to) = &mut to {
            to.write_all(&piece[..now])?;
            if left % (16 << 20) == 0 || left < PIECE as u64 {
                sys::settle(to)?;
            }
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use ed25519_dalek::{Signer, SigningKey};
    use std::fs;

    const ROOM: usize = 3 << 20;

    fn crc(b: &[u8]) -> u32 {
        !sys::crc(!0, b)
    }

    /// The key with which the trials sign, and another one that the machine does not know.
    fn key(n: u8) -> SigningKey {
        SigningKey::from_bytes(&[n; 32])
    }

    fn pack(id: u64, body: &[u8]) -> Vec<u8> {
        sign(&key(1), id, id, body)
    }

    /// A header that says `id`, signed as if it said `as_id`.
    fn sign(with: &SigningKey, id: u64, as_id: u64, body: &[u8]) -> Vec<u8> {
        let signature = with.sign(verify::said(as_id, body.len() as u64, &Sha256::digest(body)).as_bytes()).to_bytes();
        let hex: String = signature.iter().map(|b| format!("{b:02x}")).collect();
        let mut all = format!("buddy-system {} s{id} {} {}\nsignature {hex}\n", std::env::consts::ARCH, body.len(), crc(body)).into_bytes();
        all.resize(512, 0);
        [&all, body].concat()
    }

    fn machine(name: &str, pi: bool) -> Boot {
        let p = std::env::temp_dir().join(format!("buddy-boot-{}-{name}-{pi}", std::process::id()));
        let _ = fs::remove_dir_all(&p);
        fs::create_dir_all(&p).unwrap();
        let usual = if pi { "[all]\ntryboot_a_b=1\nboot_partition=2\n[tryboot]\nboot_partition=3" } else { "2" };
        fs::write(p.join("first"), format!("{:x<512}{usual:\n<512}{:\n<512}{:x<512}", "", "0", "")).unwrap();
        let mut a = vec![0; ROOM];
        a[ROOM - 512..].copy_from_slice(&pack(5, b"old")[..512]);
        fs::write(p.join("a"), a).unwrap();
        fs::write(p.join("b"), vec![0; ROOM]).unwrap();
        Boot { places: [p.join("a"), p.join("b")], first: p.join("first"), usual: 512, next: 1024, ours: 2, pi, keys: [Some(key(1).verifying_key().to_bytes()), Some(key(2).verifying_key().to_bytes())], seen: Seen::default(), number: 5, end: (p.join("a"), (ROOM - 512) as u64), scratch: p }
    }

    fn file(b: &Boot, raw: &[u8]) -> File {
        let new = b.first.with_file_name("new");
        fs::write(&new, raw).unwrap();
        File::open(new).unwrap()
    }

    #[test]
    fn a_new_system_is_tried_and_stays() {
        assert_eq!(crc(b"123456789"), 0xcbf4_3926);
        for pi in [false, true] {
            let old = machine("good", pi);
            let body: Vec<u8> = (0..ROOM - 512).map(|i| (i / 7) as u8).collect(); // exactly as large as the place
            assert_eq!(old.state().unwrap(), "running=s5 trial=false waiting= failed=");
            assert_eq!(old.words(), None);
            assert_eq!(old.install(file(&old, &pack(12, &body))).unwrap(), "s12");
            assert_eq!(old.state().unwrap(), "running=s5 trial=false waiting=s12 failed=");
            assert!(fs::read(&old.places[1]).unwrap().starts_with(&body));
            assert_eq!(old.words(), pi.then_some("0 tryboot"));
            if !pi {
                old.say(old.next, "0\n").unwrap(); // as the loader does
            }
            assert_eq!(old.words(), None, "tried once");
            assert_eq!(old.state().unwrap(), "running=s5 trial=false waiting= failed=s12", "seen from the old one: it came back");
            assert_eq!(old.give_way(), pi.then_some("0 tryboot"), "if we fell now, the other one would get a start");
            old.say(old.next, "0\n").unwrap();
            let new = Boot { ours: 3, ..old.clone() };
            assert_eq!(new.give_way(), None, "one on trial just goes back");
            assert_eq!(new.state().unwrap(), "running=s12 trial=true waiting= failed=");
            assert!(new.install(file(&new, &pack(13, b"x"))).is_err(), "nothing is laid down while on trial");
            new.keep().unwrap();
            let around = fs::read(&new.first).unwrap();
            assert!(around.len() == 2048 && around[..512] == [b'x'; 512] && around[1536..] == [b'x'; 512], "nothing beside it is touched");
            assert_eq!(new.state().unwrap(), "running=s12 trial=false waiting= failed=");
            assert_eq!(new.install(file(&new, &pack(13, b"x"))).unwrap(), "s13", "and the next one goes where the first was");
            assert_eq!(new.state().unwrap(), "running=s12 trial=false waiting=s13 failed=");
            fs::remove_dir_all(old.first.parent().unwrap()).unwrap();
        }
    }

    #[test]
    fn a_damaged_one_is_left_only_once() {
        for pi in [false, true] {
            let old = machine("left", pi);
            assert!(!old.leave(), "there is no other one");
            old.install(file(&old, &pack(9, b"new"))).unwrap();
            old.say(old.next, "0\n").unwrap();
            assert!(old.leave() && !old.on_trial() && !old.leave());
            assert_eq!(old.state().unwrap(), "running=s5 trial=false waiting= failed=s9 damaged=true");
            let new = Boot { ours: 3, ..old.clone() };
            assert!(!new.leave(), "one on trial goes back without that");
            new.keep().unwrap();
            assert!(!new.on_trial() && !new.leave(), "both are damaged: we stay");
            new.install(file(&new, &pack(10, b"newer"))).unwrap();
            assert!(new.leave(), "now there is a better one");
            fs::remove_dir_all(old.first.parent().unwrap()).unwrap();
        }
    }

    #[test]
    fn what_is_not_a_system_changes_nothing_that_starts() {
        let b = machine("bad", false);
        let good = pack(9, &[7; 5000]);
        let turned = |at: usize| {
            let mut g = good.clone();
            g[at] ^= 1;
            g
        };
        let body = [7; 5000];
        let unsigned = String::from_utf8_lossy(&good[..512]).replace("signature ", "signaturx ").into_bytes();
        // Forged by another, a signature of another number or of other bytes (with the CRC that fits them), and none.
        let header = String::from_utf8_lossy(&good[..512]).replace(&crc(&body).to_string(), &crc(&[8; 5000]).to_string());
        let mut mixed = header.trim_end_matches('\0').as_bytes().to_vec();
        mixed.resize(512, 0);
        mixed.extend([8; 5000]);
        let mut wrong = vec![sign(&key(3), 9, 9, &body), sign(&key(1), 90, 9, &body), mixed, [&unsigned[..], &body].concat()];
        wrong.extend([pack(5, b"same"), pack(4, b"older"), pack(0, b"none"), pack(9, &vec![1; ROOM - 511]), pack(9, b""), [&good[..], b"x"].concat()]);
        wrong.extend([0, 1, 511, 512, 513, 5000].map(|cut| good[..cut].to_vec()));
        wrong.extend([0, 14, 20, 512, 5511].map(turned));
        wrong.push(String::from_utf8_lossy(&good).replace(std::env::consts::ARCH, "other").into_bytes());
        for (i, w) in wrong.iter().enumerate() {
            assert!(b.install(file(&b, w)).is_err(), "number {i} was taken");
            assert_eq!(b.state().unwrap(), "running=s5 trial=false waiting= failed=", "number {i}");
        }
        assert_eq!(b.install(file(&b, &good)).unwrap(), "s9");
        for w in [turned(600), sign(&key(3), 10, 10, &body)] {
            assert!(b.install(file(&b, &w)).is_err());
            assert_eq!(b.state().unwrap(), "running=s5 trial=false waiting=s9 failed=", "a bad one does not cost the one that waits");
        }
        assert_eq!(b.install(file(&b, &sign(&key(2), 10, 10, &body))).unwrap(), "s10", "the spare key is as good");
        let without = Boot { keys: [None, None], ..b.clone() };
        assert!(without.install(file(&without, &pack(11, &body))).is_err(), "a build without keys takes nothing");
        fs::remove_dir_all(b.first.parent().unwrap()).unwrap();
    }

    #[test]
    fn a_full_disk_is_said_with_what_is_missing() {
        assert_eq!(short_of(LOG_ROOM + 100, 100), 0);
        assert_eq!(short_of(LOG_ROOM + 100, 101), 1);
        assert_eq!(short_of(0, 44 << 20), 300);
    }

    #[test]
    fn a_lost_label_is_written_again() {
        let b = machine("mend", false);
        let mut a = fs::read(&b.places[0]).unwrap();
        a[ROOM - 512..].fill(0);
        fs::write(&b.places[0], a).unwrap();
        assert_eq!(b.state().unwrap(), "running=s5 trial=false waiting= failed=", "it knows its number without it");
        b.mend();
        assert_eq!(b.state().unwrap(), "running=s5 trial=false waiting= failed=");
        let unknown = Boot { number: 0, ..b.clone() };
        fs::write(&unknown.places[0], vec![0; ROOM]).unwrap();
        unknown.forget(&unknown.places[0]);
        unknown.mend();
        assert!(unknown.install(file(&unknown, &pack(9, b"new"))).is_err(), "nothing is newer than the unknown");
        fs::remove_dir_all(b.first.parent().unwrap()).unwrap();
    }

    /// The app owns the file that it hands over, and may change it at any moment: after init has checked it, while init
    /// copies it. Whatever it does then, the place holds the system that waited or all of the signed one, never anything else.
    #[test]
    fn a_file_that_changes_under_the_copy_gets_nothing_in() {
        use std::sync::atomic::{AtomicBool, Ordering::Relaxed};
        const BIG: usize = 96 << 20;
        let b = machine("race", false);
        for (place, label) in [(0, Some(pack(5, b"old"))), (1, None)] {
            let mut all = vec![0; BIG];
            if let Some(l) = label {
                all[BIG - 512..].copy_from_slice(&l[..512]);
            }
            fs::write(&b.places[place], all).unwrap();
        }
        assert_eq!(b.install(file(&b, &pack(9, &[7; 5000]))).unwrap(), "s9");
        // A real, signed, newer system, as anybody can fetch it once it is published. Its second half becomes the app's own.
        let real = pack(10, &vec![3; BIG - (8 << 20)]);
        let new = b.first.with_file_name("new");
        fs::write(&new, &real).unwrap();
        static OVER: AtomicBool = AtomicBool::new(false);
        let (place, path, half) = (b.places[1].clone(), new.clone(), real.len() / 2);
        let app = std::thread::spawn(move || {
            // The app cannot see the place; it has other signs (which pages of its file are in memory). This one is the trial's.
            let mut label = [1; 512];
            while label != [0; 512] && !OVER.load(Relaxed) {
                File::open(&place).unwrap().read_exact_at(&mut label, (BIG - 512) as u64).unwrap();
            }
            File::options().write(true).open(&path).unwrap().write_all_at(&vec![0xEE; half], half as u64).unwrap();
        });
        let said = b.install(File::open(&new).unwrap());
        OVER.store(true, Relaxed);
        app.join().unwrap();
        let there = fs::read(&b.places[1]).unwrap();
        let forged = there[..real.len() - 512].iter().filter(|b| **b == 0xEE).count();
        assert_eq!(forged, 0, "{forged} bytes that nobody signed are in the place, after {said:?}");
        match said {
            Ok(_) => assert_eq!(b.state().unwrap(), "running=s5 trial=false waiting=s10 failed="),
            Err(_) => assert_eq!(b.state().unwrap(), "running=s5 trial=false waiting=s9 failed=", "a bad one does not cost the one that waits"),
        }
        fs::remove_dir_all(b.first.parent().unwrap()).unwrap();
    }

    /// The label of the running system cannot be read (a worn disk): then nothing is known to be newer.
    #[test]
    fn without_its_own_number_nothing_older_gets_in() {
        let b = machine("nolabel", false);
        let mut a = fs::read(&b.places[0]).unwrap();
        let end = a.len() - 512;
        a[end..].fill(0); // as `sector` gives it when the disk cannot read it
        fs::write(&b.places[0], a).unwrap();
        let said = b.install(file(&b, &pack(1, b"the oldest there ever was")));
        assert!(said.is_err(), "s1 was taken: {said:?}");
        fs::remove_dir_all(b.first.parent().unwrap()).unwrap();
    }
}
