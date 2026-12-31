//! Process 1 of a Buddy OS machine. It starts from memory, finds the disk that the system came from, mounts the system and
//! the data, keeps the network and the programs of the app going, and lets a new system in, on trial.
//!
//! Three things catch what goes wrong here. A program that ends, or stands still, is started again. When this one ends or
//! stands still, the kernel or the watchdog of the machine starts everything again. And a new system that does not show
//! within ten minutes that it works leads back to the old one.
mod boot;
mod dhcp;
mod disk;
mod net;
mod settings;
mod shared;
mod stick;
mod sys;
mod time;
mod verify;

use boot::Boot;
use std::fs::{self, File};
use std::io::{BufRead, BufReader, Error, Read, Result, Write};
use std::os::unix::fs::{MetadataExt, OpenOptionsExt, PermissionsExt, chown};
use std::os::unix::net::{UnixListener, UnixStream};
use std::os::unix::process::{CommandExt, ExitStatusExt};
use std::path::Path;
use std::process::{Command, ExitStatus, Stdio};
use std::sync::{Mutex, MutexGuard, OnceLock, PoisonError};
use std::sync::atomic::{AtomicBool, Ordering::Relaxed};
use std::sync::mpsc::{Receiver, RecvTimeoutError, Sender, channel};
use std::thread;
use std::time::{Duration, SystemTime};

/// The programs of the app never run as root. This is the number that the app has on Docker too, and the only one that may
/// ask for something at our door.
const APP: u32 = 10001;
const ASK: &str = "/run/buddy/init";
const TRIAL: u64 = 10 * 60; // seconds from when the programs start
const LOOK: Duration = Duration::from_secs(60);
/// Where each program shows that it is alive, by writing to the file of its name (BUDDY_ALIVE). Once it has, it may not be
/// silent for longer than this, which no busy machine takes. Before that it may take for ever: a long recovery, or a
/// database that is still being copied.
const ALIVE: &str = "/run/alive";
const SILENT: Duration = Duration::from_secs(3 * 60);
const GRACE: Duration = Duration::from_secs(20); // to end when asked, before it is made to
const CLOCK: &str = "/data/clock";
const NO_MORE_FD: u64 = 1 << 16;
const NO_MORE_THREADS: u32 = 4096;

struct Program {
    name: &'static str,
    /// Each has its own number, so one that was taken over cannot touch the others. The kernel knows no names for them.
    user: u32,
    words: &'static [&'static str],
    /// What it may change, and where it starts.
    home: &'static str,
    /// More folders of its own, which others may look into: where, for which group, and who may do what.
    folders: &'static [(&'static str, u32, u32)],
    given: &'static [(&'static str, &'static str)],
    memory: u64, // of all, in percent
    dear: i32,   // -1000 to 1000: who has to go first when there is none left
    end: i32,    // the signal that asks it to end
    /// Runs without the data too, and says that it is lost. The others would take the machine for a new one.
    alone: bool,
}

const DB: u32 = 70;
/// What this system may bring. A program that is not in it is not started. When the machine stops, the last one ends first.
const PROGRAMS: [Program; 3] = [
    Program { name: "buddy-spoke", user: APP, words: &["appliance"], home: "/data/spoke", folders: &[], given: &[], memory: 90, dear: 0, end: libc::SIGTERM, alone: true },
    // It ends at once and whole with SIGINT. With SIGTERM it would wait for the server to hang up.
    Program { name: "buddy-db", user: DB, words: &[], home: "/data/db", folders: &[("/run/db", APP, 0o2750)], given: &[("LOCPATH", "/lib/locale")], memory: 60, dear: -900, end: libc::SIGINT, alone: false },
    Program {
        name: "buddy-vision",
        user: APP,
        words: &[],
        home: "/data/server",
        folders: &[("/data/hub", APP, 0o755), ("/data/backups", APP, 0o700)],
        given: &[("BV_DATABASE_URL", "postgres://buddy@/buddy?host=/run/db"), ("BV_HTTPS", ":443")],
        memory: 70,
        dear: 0,
        end: libc::SIGTERM,
        // shortcut: nobody hears of it then, until the server has a page for that.
        alone: false,
    },
];

enum Event {
    Ended,                 // some program did
    Restart,               // somebody asked for it, or the data is there again
    Again(&'static str),   // the app wants this program to end and start again
    Damaged,               // this system, on the disk
}

struct Running {
    program: &'static Program,
    pid: i32, // 0: not now
    since: Duration,
    falls: u32, // in a row
    next: Duration,
    wrote: Option<SystemTime>, // to its file in ALIVE, last
    heard: Option<Duration>,   // when that changed, once it has
    asked: bool,               // to end, for its silence
}

fn main() {
    if std::process::id() != 1 {
        eprintln!("this is process 1 of Buddy OS");
        std::process::exit(1);
    }
    // Whatever goes wrong is written down. When it is this thread, we end, and the kernel starts the machine again.
    std::panic::set_hook(Box::new(|p| grave!("fault: {p}")));
    if let Err(e) = start() {
        grave!("cannot go on: {e}");
        thread::sleep(Duration::from_secs(5)); // so that it can be read, and a broken disk is not worn out
    }
    sys::restart(BOOT.get().and_then(Boot::give_way))
}

static BOOT: OnceLock<Boot> = OnceLock::new();
/// How a repair of the data stands. While one runs, the door opens for the question how far it is, and for nothing else.
#[derive(PartialEq)]
enum Repair {
    Not,
    At(u64), // percent
    Done,
    Failed(String),
}
static REPAIR: Mutex<Repair> = Mutex::new(Repair::Not);

fn repair_now() -> MutexGuard<'static, Repair> {
    REPAIR.lock().unwrap_or_else(PoisonError::into_inner)
}
/// The machine is about to start again, so nothing new is begun.
static ENDING: AtomicBool = AtomicBool::new(false);

fn start() -> Result<()> {
    use libc::{MS_NODEV as NODEV, MS_NOEXEC as NOEXEC, MS_NOSUID as NOSUID};
    sys::mount("proc", "/proc", "proc", NOSUID | NODEV | NOEXEC, "hidepid=invisible")?;
    sys::mount("sys", "/sys", "sysfs", NOSUID | NODEV | NOEXEC, "")?;
    sys::mount("dev", "/dev", "devtmpfs", NOSUID | NOEXEC, "mode=755")?;
    say!("starts");
    sys::done(unsafe { libc::sigprocmask(libc::SIG_BLOCK, &child_signal(), std::ptr::null_mut()) })?;
    sys::wake_dog();
    // One bad sector may keep a disk busy for longer than the watchdog waits.
    let patience = sys::patience(180);
    let given = fs::read_to_string("/proc/cmdline")?;
    let word = |name: &str| given.split_whitespace().find_map(|w| w.strip_prefix(name));
    let pi = firmware("partition").is_some();
    let (place, way) = if pi {
        (firmware("partition"), match firmware("boot-mode") { Some(1) => "/mmc", Some(4 | 5) => "/usb", Some(6) => "/nvme", _ => "/" })
    } else {
        (word("place=").and_then(|p| p.parse().ok()), word("way=").unwrap_or("/"))
    };
    let place @ (2 | 3) = place.unwrap_or(0) as usize else { return Err(Error::other("the kernel was not told where this system is")) };
    let on = disk::find(way);
    sys::mount(&on.parts[0], "/boot", "vfat", disk::FLAGS | NOEXEC | libc::MS_RDONLY, "")?;
    let at = |file: &str| File::open(format!("/boot/{file}")).and_then(|f| sys::sector_of(&f)).map_err(|e| Error::new(e.kind(), format!("{file}: {e}")));
    let boot = Boot {
        usual: at(if pi { "autoboot.txt" } else { "buddy/default" })?,
        next: at("buddy/next")?,
        first: on.parts[0].clone().into(),
        places: [on.parts[1].clone().into(), on.parts[2].clone().into()],
        ours: place,
        pi,
        keys: verify::KEYS,
        number: word("number=").and_then(|n| n.parse().ok()).unwrap_or(0),
        end: (on.whole().into(), end_of(&on.parts[place - 1])?),
        scratch: "/data".into(),
        seen: boot::Seen::default(),
    };
    sys::unmount("/boot")?; // from now on only those sectors are read and written, on the disk itself
    let boot = BOOT.get_or_init(|| boot);
    sys::mount(&on.parts[place - 1], "/ours", "vfat", disk::FLAGS | NOEXEC | libc::MS_RDONLY, "")?;
    let mut system = File::open("/ours/system")?;
    let sum = word("system=").map(String::from);
    // The file itself is mounted, without a second disk or a copy in memory in between.
    sys::mount("/ours/system", "/system", "erofs", NOSUID | NODEV | libc::MS_RDONLY, "")?;
    for (from, to) in [("/proc", "/system/proc"), ("/sys", "/system/sys"), ("/dev", "/system/dev")] {
        sys::mount(from, to, "", libc::MS_MOVE, "")?;
    }
    std::os::unix::fs::chroot("/system")?;
    std::env::set_current_dir("/")?;
    sys::mount("run", "/run", "tmpfs", NOSUID | NODEV | NOEXEC, "mode=755,size=16m")?;
    sys::mount("tmp", "/tmp", "tmpfs", NOSUID | NODEV | NOEXEC, "mode=1777,size=20%")?;
    fs::create_dir("/dev/shm")?;
    sys::mount("shm", "/dev/shm", "tmpfs", NOSUID | NODEV | NOEXEC, "mode=1777,size=40%")?;
    sys::mount("groups", "/sys/fs/cgroup", "cgroup2", NOSUID | NODEV | NOEXEC, "")?;
    fs::write("/sys/fs/cgroup/cgroup.subtree_control", "+memory +pids")?;
    fs::write("/proc/sys/kernel/printk_devkmsg", "on\n")?;
    fs::write("/proc/sys/kernel/hostname", "buddy\n")?;
    fs::write("/proc/sys/net/ipv4/ip_unprivileged_port_start", "80\n")?; // the app speaks HTTPS itself, without any rights
    let seconds = word("trial=").and_then(|s| s.parse().ok()).unwrap_or(TRIAL);
    // The loader could not start the usual one, now at least. Then nothing leads back, until the app says that this one stays.
    let last = word("last=").is_some();
    if last {
        grave!("the usual system could not be started, so this is the other one");
    }
    let trial = (boot.on_trial() && !last).then(|| Duration::from_secs(seconds));
    if trial.is_some() {
        say!("this system is on trial");
    }
    if let Some(bad) = boot.failed() {
        grave!("{bad} did not work, so this is the old system again");
    }
    drop(patience);
    // The network does not wait for the disk.
    thread::Builder::new().name("network".into()).spawn(net::run)?;
    let mut tries = 1;
    let lost = loop {
        match disk::data(&on, "/data") {
            Ok(()) => {
                say!("the data is there");
                break None;
            }
            // Nobody has a screen here. Without its data the app can still be reached, and say what is wrong.
            Err(e) if tries == 3 && trial.is_none() => {
                grave!("going on without the data: {e}");
                sys::mount("lost", "/data", "tmpfs", disk::FLAGS | NOEXEC, "size=5%,mode=755")?;
                fs::create_dir("/run/again")?;
                break Some(e.to_string());
            }
            Err(e) if tries == 3 => return Err(e),
            Err(e) => grave!("the data: {e}"),
        }
        tries += 1;
        for _ in 0..5 {
            sys::feed_dog();
            thread::sleep(Duration::from_secs(1));
        }
    };
    remember_clock();
    if lost.is_none() && let Err(e) = settings::take(&on.whole()) {
        grave!("what came with the image: {e}");
    }
    let (tell, hear) = channel();
    fs::create_dir(ALIVE)?;
    // Of its own, so that a program that fills its file takes nothing from the rest of /run.
    sys::mount("alive", ALIVE, "tmpfs", NOSUID | NODEV | NOEXEC, "mode=755,size=64k")?;
    if fs::exists("/bin/buddy-db")? {
        thread::Builder::new().name("database".into()).spawn(|| hear_database("/run/db/.s.PGSQL.5432".as_ref(), &format!("{ALIVE}/buddy-db")))?;
    }
    fs::create_dir("/run/buddy")?;
    let door = UnixListener::bind(ASK)?;
    chown(ASK, Some(0), Some(APP))?;
    fs::set_permissions(ASK, fs::Permissions::from_mode(0o660))?;
    let t = tell.clone();
    let on: &'static disk::Disk = Box::leak(Box::new(on));
    let broken: Option<&'static disk::Disk> = lost.as_ref().map(|_| on);
    if let Some(disk) = broken {
        let t = tell.clone();
        thread::Builder::new().name("again".into()).spawn(move || until_there(disk, &t))?;
    }
    if let Some(sum) = sum {
        let t = tell.clone();
        thread::Builder::new().name("look".into()).spawn(move || {
            thread::sleep(LOOK); // the programs start first
            // A damaged one on trial goes back, and the usual one leaves once.
            if boot::whole(&mut system, &sum) {
                boot.mend();
            } else {
                let _ = t.send(Event::Damaged);
            }
        })?;
    }
    if lost.is_none() && fs::exists("/bin/buddy-vision")? {
        thread::Builder::new().name("shared".into()).spawn(shared::run)?;
    }
    thread::Builder::new().name("door".into()).spawn(move || answer(door, boot, broken, &t))?;
    children(tell)?;
    keep(boot, trial.map(|t| t + sys::up()), &hear, lost.as_deref())
}

/// Where the last sector of a partition is, in bytes from the start of its disk.
fn end_of(part: &str) -> Result<u64> {
    let number = |what: &str| {
        let said = fs::read_to_string(format!("/sys/class/block/{}/{what}", part.trim_start_matches("/dev/")))?;
        said.trim().parse::<u64>().map_err(Error::other)
    };
    Ok((number("start")? + number("size")? - 1) * 512)
}

/// What a Raspberry Pi's firmware says about how it started: numbers, the largest byte first.
fn firmware(what: &str) -> Option<u32> {
    fs::read(format!("/proc/device-tree/chosen/bootloader/{what}")).ok()?.try_into().ok().map(u32::from_be_bytes)
}

/// The signal that a program has ended. It is blocked before there is a second thread, or that one would swallow it.
fn child_signal() -> libc::sigset_t {
    unsafe {
        let mut only = std::mem::zeroed();
        libc::sigemptyset(&mut only);
        libc::sigaddset(&mut only, libc::SIGCHLD);
        only
    }
}

/// Tells of every program that ends.
fn children(tell: Sender<Event>) -> Result<()> {
    thread::Builder::new().name("children".into()).spawn(move || {
        while tell.send(Event::Ended).is_ok() {
            unsafe { libc::sigwaitinfo(&child_signal(), std::ptr::null_mut()) };
        }
    })?;
    Ok(())
}

fn keep(boot: &Boot, mut trial: Option<Duration>, hear: &Receiver<Event>, lost: Option<&str>) -> Result<()> {
    let mut all: Vec<Running> = PROGRAMS.iter().filter(|p| lost.is_none() || p.alone).filter(|p| fs::exists(format!("/bin/{}", p.name)).unwrap_or(false))
        .map(|program| Running { program, pid: 0, since: Duration::ZERO, falls: 0, next: Duration::ZERO, wrote: None, heard: None, asked: false }).collect();
    let mut clock_saved = sys::up();
    loop {
        let now = sys::up();
        for r in all.iter_mut().filter(|r| r.pid == 0 && r.next <= now) {
            match run(r.program, lost) {
                Ok(pid) => (r.pid, r.since, r.wrote, r.heard, r.asked) = (pid, now, alive(r.program), None, false),
                Err(e) => {
                    grave!("{} cannot start: {e}", r.program.name);
                    fell(r, now);
                }
            }
        }
        sys::feed_dog();
        all.iter_mut().filter(|r| r.pid != 0).for_each(|r| listen(r, now));
        if trial.is_some_and(|t| now > t) && trial.take().is_some() && boot.on_trial() {
            grave!("this system has not shown that it works. Back to the old one");
            stop(&mut all);
            sys::restart(None);
        }
        if now - clock_saved > Duration::from_secs(3600) {
            clock_saved = now;
            save_clock();
        }
        match hear.recv_timeout(Duration::from_secs(1)) {
            // Each second too: while a tool is at work, nobody looks after what was left behind.
            Ok(Event::Ended) | Err(RecvTimeoutError::Timeout) => {
                while let Some((pid, how)) = ended(&all) {
                    // Everything else that ends here was left behind by a program, and needs no word.
                    if let Some(r) = all.iter_mut().find(|r| r.pid == pid) {
                        grave!("{} ended after {} s: {how}", r.program.name, (now - r.since).as_secs());
                        kill_rest(r.program);
                        clear_tmp(r.program.user);
                        fell(r, now);
                    }
                }
            }
            Ok(Event::Again(name)) => {
                if let Some(r) = all.iter().find(|r| r.program.name == name && r.pid != 0) {
                    unsafe { libc::kill(r.pid, r.program.end) };
                }
            }
            Ok(Event::Restart) => {
                say!("restarting");
                stop(&mut all);
                sys::restart(boot.words());
            }
            Ok(Event::Damaged) if trial.is_some() || boot.leave() => {
                grave!("this system is damaged on the disk. To the other one");
                stop(&mut all);
                sys::restart(boot.give_way());
            }
            Ok(Event::Damaged) => grave!("this system is damaged on the disk, and there is no better one"),
            Err(RecvTimeoutError::Disconnected) => return Err(Error::other("nobody tells what happens")),
        }
    }
}

fn alive(p: &Program) -> Option<SystemTime> {
    fs::metadata(format!("{ALIVE}/{}", p.name)).and_then(|m| m.modified()).ok()
}

/// Ends one that stands still; that it ended starts it again, as any other. Only whether the time of its file changed
/// counts, not what it says, so a clock that jumps does no harm.
fn listen(r: &mut Running, now: Duration) {
    let wrote = alive(r.program);
    if wrote != r.wrote {
        (r.wrote, r.heard) = (wrote, Some(now));
    }
    match r.heard.map(|heard| now - heard) {
        Some(silent) if silent > SILENT + GRACE => kill_rest(r.program),
        Some(silent) if silent > SILENT && !r.asked => {
            grave!("{} stands still", r.program.name);
            r.asked = true;
            unsafe { libc::kill(r.pid, r.program.end) };
        }
        _ => {}
    }
}

/// PostgreSQL does not tell of itself, so it is asked, as a client would that wants to know about TLS: one letter comes back
/// while it recovers too. Nothing is logged for that, and nobody signs in.
fn hear_database(socket: &Path, file: &str) {
    loop {
        thread::sleep(Duration::from_secs(10));
        if answers(socket).is_ok() {
            let _ = fs::write(file, "1");
        }
    }
}

fn answers(socket: &Path) -> Result<()> {
    let mut door = UnixStream::connect(socket)?;
    door.set_read_timeout(Some(Duration::from_secs(30)))?;
    door.write_all(&[0, 0, 0, 8, 4, 210, 22, 47])?; // SSLRequest
    door.read_exact(&mut [0])
}

/// Again at once the first time, and then after 1, 2, 4 seconds, up to 30.
fn fell(r: &mut Running, now: Duration) {
    if now - r.since > Duration::from_secs(60) {
        r.falls = 0;
    }
    let wait = if r.falls == 0 { 0 } else { (1 << (r.falls - 1).min(5)).min(30) };
    (r.pid, r.falls, r.next) = (0, r.falls + 1, now + Duration::from_secs(wait));
}

/// One that has ended. Those of the app are asked for by their number, the others only while no tool of ours is among them.
fn ended(all: &[Running]) -> Option<(i32, ExitStatus)> {
    let look = |who| {
        let mut how = 0;
        let pid = unsafe { libc::waitpid(who, &mut how, libc::WNOHANG) };
        (pid > 0).then(|| (pid, ExitStatus::from_raw(how)))
    };
    all.iter().filter(|r| r.pid != 0).find_map(|r| look(r.pid)).or_else(|| disk::unless_busy(|| look(-1))?)
}

/// Perhaps the disk only slept, or its cable is in again, or it has been repaired.
fn until_there(disk: &disk::Disk, tell: &Sender<Event>) {
    loop {
        thread::sleep(Duration::from_secs(60));
        if disk::data(disk, "/run/again").is_ok() {
            say!("the data can be read again");
            ENDING.store(true, Relaxed);
            let _ = sys::unmount("/run/again");
            let _ = tell.send(Event::Restart);
            return;
        }
    }
}

fn group(p: &Program) -> String {
    format!("/sys/fs/cgroup/{}", p.name)
}

fn run(p: &'static Program, lost: Option<&str>) -> Result<i32> {
    // What it leaves behind when it ends is found by its group.
    if !fs::exists(group(p))? {
        fs::create_dir(group(p))?;
        // One that eats all memory, or starts others without end, is stopped before the machine stands still.
        let memory = fs::read_to_string("/proc/meminfo")?.split_whitespace().nth(1).and_then(|k| k.parse::<u64>().ok()).ok_or_else(|| Error::other("how much memory?"))?;
        // No memory.high: without swap it only slows a program down until it stands still, and nothing ends it.
        fs::write(group(p) + "/memory.max", (memory / 100 * p.memory * 1024).to_string())?;
        fs::write(group(p) + "/pids.max", NO_MORE_THREADS.to_string())?;
    }
    for (folder, group, mode) in [(p.home, p.user, 0o700)].iter().chain(p.folders) {
        fs::create_dir_all(folder)?;
        chown(folder, Some(p.user), Some(*group))?;
        fs::set_permissions(folder, fs::Permissions::from_mode(*mode))?;
    }
    let beat = format!("{ALIVE}/{}", p.name);
    File::create(&beat)?;
    chown(&beat, Some(p.user), Some(p.user))?;
    fs::set_permissions(&beat, fs::Permissions::from_mode(0o600))?;
    let members = File::options().write(true).open(group(p) + "/cgroup.procs")?;
    let (said, says) = std::io::pipe()?;
    let mut c = Command::new(format!("/bin/{}", p.name));
    c.args(p.words).env_clear().env("HOME", p.home).env("PATH", "/bin").env("BUDDY_ALIVE", &beat).envs(p.given.iter().copied()).current_dir(p.home);
    if p.name == "buddy-vision" {
        c.envs(settings::all()?);
    }
    if !net::CLOCK_KNOWN.load(Relaxed) {
        c.env("BUDDY_OLD_CLOCK", "1");
    }
    if let Some(why) = lost {
        c.env("BUDDY_DATA_LOST", why);
    }
    let (user, dear) = (p.user, p.dear.to_string());
    c.stdin(Stdio::null()).stdout(says.try_clone()?).stderr(says);
    unsafe {
        c.pre_exec(move || {
            (&members).write_all(b"0")?;
            sys::done(libc::sigprocmask(libc::SIG_UNBLOCK, &child_signal(), std::ptr::null_mut()))?;
            fs::write("/proc/self/oom_score_adj", &dear)?;
            // The rights of root go after this, and nothing it starts can get them back.
            sys::done(libc::prctl(libc::PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0))?;
            let files = libc::rlimit { rlim_cur: NO_MORE_FD, rlim_max: NO_MORE_FD };
            sys::done(libc::setrlimit(libc::RLIMIT_NOFILE, &files))?;
            sys::done(libc::setgroups(0, std::ptr::null()))?;
            sys::done(libc::setgid(user))?;
            sys::done(libc::setuid(user)).map(drop)
        });
    }
    thread::Builder::new().name("words".into()).stack_size(64 << 10).spawn(move || {
        // A program that never ends its line does not fill the memory.
        let mut said = BufReader::new(said);
        let mut line = vec![];
        while said.by_ref().take(4096).read_until(b'\n', &mut line).is_ok_and(|n| n > 0) {
            sys::log(false, p.name, String::from_utf8_lossy(&line).trim_end());
            line.clear();
        }
    })?;
    let child = c.spawn()?;
    say!("{} starts", p.name);
    Ok(child.id() as i32)
}

fn kill_rest(p: &Program) {
    if let Err(e) = fs::write(group(p) + "/cgroup.kill", "1") {
        grave!("what {} left behind: {e}", p.name);
    }
}

/// What it left in memory as files would count against the next one.
fn clear_tmp(user: u32) {
    for one in fs::read_dir("/tmp").into_iter().flatten().flatten().filter(|e| e.metadata().is_ok_and(|m| m.uid() == user)) {
        let _ = if one.file_type().is_ok_and(|t| t.is_dir()) { fs::remove_dir_all(one.path()) } else { fs::remove_file(one.path()) };
    }
}

/// Lets one program after the other end by itself, each for up to 20 seconds, and then takes the disk away.
fn stop(all: &mut [Running]) {
    ENDING.store(true, Relaxed);
    for i in (0..all.len()).rev() {
        if all[i].pid != 0 {
            unsafe { libc::kill(all[i].pid, all[i].program.end) };
        }
        for _ in 0..200 {
            sys::feed_dog();
            while let Some((pid, _)) = ended(all) {
                all.iter_mut().filter(|r| r.pid == pid).for_each(|r| r.pid = 0);
            }
            if all[i].pid == 0 {
                break;
            }
            thread::sleep(Duration::from_millis(100));
        }
        kill_rest(all[i].program);
    }
    save_clock();
    for _ in 0..100 {
        while ended(all).is_some() {}
        if sys::unmount("/data").is_ok() {
            return;
        }
        thread::sleep(Duration::from_millis(10));
    }
    grave!("the data is still in use"); // its journal keeps it whole
}

fn save_clock() {
    let now = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap_or_default().as_nanos();
    // A slow disk may be busy with much else.
    let saved = sys::patiently(120, || fs::write("/data/clock.new", now.to_string()).and_then(|()| fs::rename("/data/clock.new", CLOCK)));
    if let Err(e) = saved {
        grave!("the time was not written down: {e}");
    }
}

/// A Raspberry Pi 4 starts in 1970. Then it goes on from when it last was on, until somebody tells the time.
fn remember_clock() {
    let was = fs::read_to_string(CLOCK).ok().and_then(|s| s.parse::<u64>().ok()).unwrap_or(0);
    let now = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap_or_default().as_nanos() as u64;
    if was > now && !net::CLOCK_KNOWN.load(Relaxed) && let Err(e) = net::jump(was) {
        grave!("the clock: {e}");
    }
}

/// Programs of the app ask here, one line each: "state", "keep", "install <file>", "again <program>", "restart" or "repair". The answer is one line too:
/// "ok" or "error", and more words. "state" ends with "repair=<percent|done|failed why=...>" once one was asked for.
fn answer(door: UnixListener, boot: &Boot, broken: Option<&'static disk::Disk>, tell: &Sender<Event>) {
    for who in door.incoming().flatten() {
        let _ = who.set_read_timeout(Some(Duration::from_secs(5)));
        let _ = who.set_write_timeout(Some(Duration::from_secs(5)));
        let said = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| hear(&who, boot, broken, tell)));
        let words = match said {
            Ok(Ok(w)) => format!("ok {w}\n"),
            Ok(Err(e)) => format!("error {}\n", e.to_string().replace('\n', " ")),
            Err(_) => "error a fault of ours\n".into(),
        };
        let _ = (&who).write_all(words.as_bytes());
    }
}

fn hear(who: &UnixStream, boot: &Boot, broken: Option<&'static disk::Disk>, tell: &Sender<Event>) -> Result<String> {
    // All of it at once, or not at all: nobody keeps the others waiting with one letter after the other.
    let mut line = [0; 4096];
    let size = (&*who).read(&mut line)?;
    let line = std::str::from_utf8(&line[..size]).ok().filter(|l| l.ends_with('\n')).ok_or_else(|| Error::other("what?"))?;
    let (what, more) = line.trim_end().split_once(' ').unwrap_or((line.trim_end(), ""));
    if ENDING.load(Relaxed) {
        return Err(Error::other("the machine is about to start again"));
    }
    if what != "state" && matches!(*repair_now(), Repair::At(_)) {
        return Err(Error::other("the data is being repaired"));
    }
    match what {
        "state" => Ok(boot.state()?
            + &match &*repair_now() {
                Repair::Not => String::new(),
                Repair::At(percent) => format!(" repair={percent}"),
                Repair::Done => " repair=done".into(),
                Repair::Failed(why) => format!(" repair=failed why={why}"),
            }),
        "keep" => boot.keep().map(|()| String::new()),
        "install" => {
            // Only a file that the app itself could read. We may read everything.
            let file = File::options().read(true).custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK).open(more)?;
            let is = file.metadata()?;
            if !is.is_file() || is.uid() != APP {
                return Err(Error::other("not a file of the app"));
            }
            boot.install(file)
        }
        // It may take hours, so the answer is at once, and "state" tells the rest.
        "repair" => {
            let disk = broken.ok_or_else(|| Error::other("the data is not broken"))?;
            *repair_now() = Repair::At(0);
            let work = move || {
                let end = disk::repair(disk, &|percent| *repair_now() = Repair::At(percent));
                *repair_now() = end.map_or_else(|e| Repair::Failed(e.to_string().replace('\n', " ")), |()| Repair::Done);
            };
            thread::Builder::new().name("repair".into()).spawn(work).inspect_err(|e| *repair_now() = Repair::Failed(e.to_string()))?;
            Ok(String::new())
        }
        // A second hub takes the copy of the leader's database when its own starts.
        "again" => {
            let p = PROGRAMS.iter().find(|p| p.name == more).ok_or_else(|| Error::other("what?"))?;
            tell.send(Event::Again(p.name)).map(|()| String::new()).map_err(Error::other)
        }
        // the Zigbee stick that the app was told to use; "stick" alone takes it back
        "stick" => stick::hand(more, "/sys/class/tty".as_ref(), "/dev".as_ref(), APP).map(|()| String::new()),
        "restart" => {
            ENDING.store(true, Relaxed);
            tell.send(Event::Restart).map(|()| String::new()).map_err(Error::other)
        }
        _ => Err(Error::other("what?")),
    }
}
