//! Process 1 of a Buddy OS machine. It starts from memory, finds the disk that the system came from, mounts the system and
//! the data, keeps the network and the programs of the app going, and lets a new system in, on trial.
//!
//! Three things catch what goes wrong here. A program that ends is started again. When this one ends or stands still, the
//! kernel or the watchdog of the machine starts everything again. And a new system that does not show within ten minutes
//! that it works leads back to the old one.
mod boot;
mod dhcp;
mod disk;
mod net;
mod sys;
mod time;

use boot::Boot;
use std::fs::{self, File};
use std::io::{BufRead, BufReader, Error, Read, Result, Write};
use std::os::unix::fs::{MetadataExt, OpenOptionsExt, PermissionsExt, chown};
use std::os::unix::net::{UnixListener, UnixStream};
use std::os::unix::process::{CommandExt, ExitStatusExt};
use std::process::{Command, ExitStatus, Stdio};
use std::sync::mpsc::{Receiver, RecvTimeoutError, Sender, channel};
use std::thread;
use std::time::Duration;

/// The programs of the app never run as root. This is the number that they have on Docker too.
const APP: u32 = 10001;
const ASK: &str = "/run/buddy/init";
const TRIAL: u64 = 10 * 60; // seconds
const CLOCK: &str = "/data/clock";
const NO_MORE_FD: u64 = 1 << 16;

struct Program {
    name: &'static str,
    words: &'static [&'static str],
    /// What it may change, and where it starts.
    home: &'static str,
}

/// What this system may bring. A program that is not in it is not started.
const PROGRAMS: [Program; 1] = [Program { name: "buddy-spoke", words: &["appliance"], home: "/data/spoke" }];

enum Event {
    Ended,                 // some program did
    Restart,               // somebody asked for it
}

struct Running {
    program: &'static Program,
    pid: i32, // 0: not now
    since: Duration,
    falls: u32, // in a row
    next: Duration,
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
    sys::restart(None)
}

fn start() -> Result<()> {
    use libc::{MS_NODEV as NODEV, MS_NOEXEC as NOEXEC, MS_NOSUID as NOSUID};
    sys::mount("proc", "/proc", "proc", NOSUID | NODEV | NOEXEC, "hidepid=invisible")?;
    sys::mount("sys", "/sys", "sysfs", NOSUID | NODEV | NOEXEC, "")?;
    sys::mount("dev", "/dev", "devtmpfs", NOSUID | NOEXEC, "mode=755")?;
    say!("starts");
    sys::done(unsafe { libc::sigprocmask(libc::SIG_BLOCK, &child_signal(), std::ptr::null_mut()) })?;
    sys::wake_dog();
    let given = fs::read_to_string("/proc/cmdline")?;
    let ours = given.split_whitespace().find_map(|w| w.strip_prefix("system=")).ok_or_else(|| Error::other("the kernel was not told which system this is"))?;
    let on = disk::find(ours);
    // The file itself is mounted, without a second disk or a copy in memory in between.
    sys::mount(&format!("/boot/{ours}/system"), "/system", "erofs", NOSUID | NODEV | libc::MS_RDONLY, "")?;
    for (from, to) in [("/proc", "/system/proc"), ("/sys", "/system/sys"), ("/dev", "/system/dev"), ("/boot", "/system/boot")] {
        sys::mount(from, to, "", libc::MS_MOVE, "")?;
    }
    std::os::unix::fs::chroot("/system")?;
    std::env::set_current_dir("/")?;
    sys::mount("run", "/run", "tmpfs", NOSUID | NODEV | NOEXEC, "mode=755,size=16m")?;
    sys::mount("tmp", "/tmp", "tmpfs", NOSUID | NODEV | NOEXEC, "mode=1777")?;
    fs::create_dir("/dev/shm")?;
    sys::mount("shm", "/dev/shm", "tmpfs", NOSUID | NODEV | NOEXEC, "mode=1777")?;
    sys::mount("groups", "/sys/fs/cgroup", "cgroup2", NOSUID | NODEV | NOEXEC, "")?;
    fs::write("/proc/sys/kernel/printk_devkmsg", "on\n")?;
    fs::write("/proc/sys/kernel/hostname", "buddy\n")?;
    let boot = Boot::new("/boot", ours)?;
    let seconds = given.split_whitespace().find_map(|w| w.strip_prefix("trial=")?.parse().ok()).unwrap_or(TRIAL);
    let trial = boot.on_trial()?.then(|| Duration::from_secs(seconds));
    if trial.is_some() {
        say!("this system is on trial");
    }
    if let Some(bad) = boot.failed() {
        grave!("{bad} did not work, so this is the old system again");
    }
    // The network does not wait for the disk.
    thread::Builder::new().name("network".into()).spawn(net::run)?;
    disk::data(&on, "/data")?;
    remember_clock();
    say!("the data is there");
    let (tell, hear) = channel();
    fs::create_dir("/run/buddy")?;
    let door = UnixListener::bind(ASK)?;
    chown(ASK, Some(0), Some(APP))?;
    fs::set_permissions(ASK, fs::Permissions::from_mode(0o660))?;
    let (b, t) = (boot.clone(), tell.clone());
    thread::Builder::new().name("door".into()).spawn(move || answer(door, &b, &t))?;
    children(tell)?;
    keep(&boot, trial, &hear)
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

fn keep(boot: &Boot, mut trial: Option<Duration>, hear: &Receiver<Event>) -> Result<()> {
    let mut all: Vec<Running> = PROGRAMS.iter().filter(|p| fs::exists(format!("/bin/{}", p.name)).unwrap_or(false))
        .map(|program| Running { program, pid: 0, since: Duration::ZERO, falls: 0, next: Duration::ZERO }).collect();
    let mut clock_saved = sys::up();
    loop {
        let now = sys::up();
        for r in all.iter_mut().filter(|r| r.pid == 0 && r.next <= now) {
            match run(r.program) {
                Ok(pid) => (r.pid, r.since) = (pid, now),
                Err(e) => {
                    grave!("{} cannot start: {e}", r.program.name);
                    fell(r, now);
                }
            }
        }
        sys::feed_dog();
        if trial.is_some_and(|t| now > t) && trial.take().is_some() && boot.on_trial()? {
            grave!("this system has not shown that it works. Back to the old one");
            stop(&mut all);
            sys::restart(None);
        }
        if now - clock_saved > Duration::from_secs(3600) {
            clock_saved = now;
            save_clock();
        }
        match hear.recv_timeout(Duration::from_secs(1)) {
            Ok(Event::Ended) => {
                while let Some((pid, how)) = ended() {
                    // Everything else that ends here was left behind by a program, and needs no word.
                    if let Some(r) = all.iter_mut().find(|r| r.pid == pid) {
                        grave!("{} ended after {} s: {how}", r.program.name, (now - r.since).as_secs());
                        kill_rest(r.program);
                        fell(r, now);
                    }
                }
            }
            Ok(Event::Restart) => {
                say!("restarting");
                stop(&mut all);
                sys::restart(boot.words());
            }
            Err(RecvTimeoutError::Timeout) => {}
            Err(RecvTimeoutError::Disconnected) => return Err(Error::other("nobody tells what happens")),
        }
    }
}

/// Again at once the first time, and then after 1, 2, 4 seconds, up to 30.
fn fell(r: &mut Running, now: Duration) {
    if now - r.since > Duration::from_secs(60) {
        r.falls = 0;
    }
    let wait = if r.falls == 0 { 0 } else { (1 << (r.falls - 1).min(5)).min(30) };
    (r.pid, r.falls, r.next) = (0, r.falls + 1, now + Duration::from_secs(wait));
}

fn ended() -> Option<(i32, ExitStatus)> {
    let mut how = 0;
    let pid = unsafe { libc::waitpid(-1, &mut how, libc::WNOHANG) };
    (pid > 0).then(|| (pid, ExitStatus::from_raw(how)))
}

fn group(p: &Program) -> String {
    format!("/sys/fs/cgroup/{}", p.name)
}

fn run(p: &'static Program) -> Result<i32> {
    // What it leaves behind when it ends is found by its group.
    if !fs::exists(group(p))? {
        fs::create_dir(group(p))?;
    }
    fs::create_dir_all(p.home)?;
    chown(p.home, Some(APP), Some(APP))?;
    fs::set_permissions(p.home, fs::Permissions::from_mode(0o700))?;
    let members = File::options().write(true).open(group(p) + "/cgroup.procs")?;
    let (said, says) = std::io::pipe()?;
    let mut c = Command::new(format!("/bin/{}", p.name));
    c.args(p.words).env_clear().env("HOME", p.home).env("PATH", "/bin").current_dir(p.home);
    if !net::CLOCK_KNOWN.load(std::sync::atomic::Ordering::Relaxed) {
        c.env("BUDDY_OLD_CLOCK", "1");
    }
    c.stdin(Stdio::null()).stdout(says.try_clone()?).stderr(says);
    unsafe {
        c.pre_exec(move || {
            (&members).write_all(b"0")?;
            // The rights of root go after this, and nothing it starts can get them back.
            sys::done(libc::prctl(libc::PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0))?;
            let files = libc::rlimit { rlim_cur: NO_MORE_FD, rlim_max: NO_MORE_FD };
            sys::done(libc::setrlimit(libc::RLIMIT_NOFILE, &files))?;
            sys::done(libc::setgroups(0, std::ptr::null()))?;
            sys::done(libc::setgid(APP))?;
            sys::done(libc::setuid(APP)).map(drop)
        });
    }
    let child = c.spawn()?;
    say!("{} starts", p.name);
    thread::Builder::new().name("words".into()).stack_size(64 << 10).spawn(move || {
        // A program that never ends its line does not fill the memory.
        let mut said = BufReader::new(said);
        let mut line = vec![];
        while said.by_ref().take(4096).read_until(b'\n', &mut line).is_ok_and(|n| n > 0) {
            sys::log(false, p.name, String::from_utf8_lossy(&line).trim_end());
            line.clear();
        }
    })?;
    Ok(child.id() as i32)
}

fn kill_rest(p: &Program) {
    if let Err(e) = fs::write(group(p) + "/cgroup.kill", "1") {
        grave!("what {} left behind: {e}", p.name);
    }
}

/// Lets every program end by itself, for up to 20 seconds, and then takes the disk away.
fn stop(all: &mut [Running]) {
    for r in all.iter().filter(|r| r.pid != 0) {
        unsafe { libc::kill(r.pid, libc::SIGTERM) };
    }
    for _ in 0..200 {
        sys::feed_dog();
        while let Some((pid, _)) = ended() {
            all.iter_mut().filter(|r| r.pid == pid).for_each(|r| r.pid = 0);
        }
        if all.iter().all(|r| r.pid == 0) {
            break;
        }
        thread::sleep(Duration::from_millis(100));
    }
    for r in all.iter() {
        kill_rest(r.program);
    }
    save_clock();
    for _ in 0..100 {
        while ended().is_some() {}
        if sys::unmount("/data").is_ok() {
            return;
        }
        thread::sleep(Duration::from_millis(10));
    }
    grave!("the data is still in use"); // its journal keeps it whole
}

fn save_clock() {
    let now = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap_or_default().as_nanos();
    let saved = fs::write("/data/clock.new", now.to_string()).and_then(|()| fs::rename("/data/clock.new", CLOCK));
    if let Err(e) = saved {
        grave!("the time was not written down: {e}");
    }
}

/// A Raspberry Pi 4 starts in 1970. Then it goes on from when it last was on, until somebody tells the time.
fn remember_clock() {
    let was = fs::read_to_string(CLOCK).ok().and_then(|s| s.parse::<u64>().ok()).unwrap_or(0);
    let now = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap_or_default().as_nanos() as u64;
    if was > now && !net::CLOCK_KNOWN.load(std::sync::atomic::Ordering::Relaxed) && let Err(e) = net::jump(was) {
        grave!("the clock: {e}");
    }
}

/// Programs of the app ask here, one line each: "state", "keep", "install <file>" or "restart". The answer is one line too:
/// "ok" or "error", and more words.
fn answer(door: UnixListener, boot: &Boot, tell: &Sender<Event>) {
    for who in door.incoming().flatten() {
        let _ = who.set_read_timeout(Some(Duration::from_secs(5)));
        let _ = who.set_write_timeout(Some(Duration::from_secs(5)));
        let said = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| hear(&who, boot, tell)));
        let words = match said {
            Ok(Ok(w)) => format!("ok {w}\n"),
            Ok(Err(e)) => format!("error {}\n", e.to_string().replace('\n', " ")),
            Err(_) => "error a fault of ours\n".into(),
        };
        let _ = (&who).write_all(words.as_bytes());
    }
}

fn hear(who: &UnixStream, boot: &Boot, tell: &Sender<Event>) -> Result<String> {
    let mut line = String::new();
    BufReader::new(who.take(4096)).read_line(&mut line)?;
    let (what, more) = line.trim_end().split_once(' ').unwrap_or((line.trim_end(), ""));
    match what {
        "state" => boot.state(),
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
        "restart" => tell.send(Event::Restart).map(|()| String::new()).map_err(Error::other),
        _ => Err(Error::other("what?")),
    }
}
