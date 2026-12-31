//! Stands in for a program of the app while Buddy OS is tried: it does what the trial asks at port 7000, one line each time.
//! Called "init" it stands in for that one too, as one that hangs, and called "buddy-db" for as much of the database as init
//! asks it.
use std::fs::{self, File};
use std::io::{BufRead, BufReader, Read, Result, Write};
use std::net::{TcpListener, TcpStream};
use std::os::fd::{AsRawFd, FromRawFd, OwnedFd};
use std::os::unix::net::UnixStream;
use std::process::{Command, Stdio};
use std::time::{Duration, Instant};

fn main() {
    if std::process::id() == 1 {
        // As if a new init, or the kernel under it, stood still before it has seen to the watchdog.
        println!("hanging");
        std::thread::sleep(Duration::from_secs(9999));
    }
    if std::env::args().next().is_some_and(|name| name.ends_with("buddy-db")) {
        database();
    }
    if std::env::args().nth(1).as_deref() == Some("stay") {
        std::thread::sleep(Duration::from_secs(9999));
    }
    if let (Some(how @ ("kill" | "stop")), Some(pid)) = (std::env::args().nth(1).as_deref(), std::env::args().nth(2)) {
        unsafe extern "C" {
            fn kill(pid: i32, signal: i32) -> i32;
        }
        std::process::exit(unsafe { kill(pid.parse().unwrap(), if how == "kill" { 9 } else { 19 }) });
    }
    println!("the stand-in is here, with {:?}", std::env::args().collect::<Vec<_>>());
    for who in TcpListener::bind("0.0.0.0:7000").unwrap().incoming().flatten() {
        std::thread::spawn(move || {
            let mut said = BufReader::new(who.try_clone().unwrap());
            let mut line = String::new();
            while said.read_line(&mut line).is_ok_and(|n| n > 0) {
                if let Some(more) = line.trim().strip_prefix("send ") {
                    let _ = send(&who, more); // the other side counts what arrives
                    break;
                }
                let answer = act(line.trim()).unwrap_or_else(|e| format!("error {e}"));
                if (&who).write_all(format!("{}\n", answer.trim_end().replace('\n', "|")).as_bytes()).is_err() {
                    break;
                }
                line.clear();
            }
        });
    }
}

fn act(line: &str) -> Result<String> {
    let (what, more) = line.split_once(' ').unwrap_or((line, ""));
    Ok(match what {
        "init" => {
            let mut init = UnixStream::connect("/run/buddy/init")?;
            init.write_all(format!("{more}\n").as_bytes())?;
            let mut said = String::new();
            init.read_to_string(&mut said)?;
            said
        }
        // Only when it is on the disk does the trial hear so.
        "write" => {
            let mut f = File::options().append(true).create(true).open("records")?;
            f.write_all(format!("{more}\n").as_bytes())?;
            f.sync_data()?;
            "ok".into()
        }
        "fetch" => {
            let (from, size) = more.split_once(' ').unwrap();
            let mut f = File::create("new.tar")?;
            std::io::copy(&mut TcpStream::connect(from)?, &mut f)?;
            f.sync_all()?;
            assert_eq!(f.metadata()?.len().to_string(), size);
            "ok".into()
        }
        // Much that nobody was promised, so that the disk has something to lose.
        "litter" => {
            fs::write(format!("litter{more}"), vec![more.len() as u8; 3 << 20])?;
            "ok".into()
        }
        "read" => fs::read_to_string(more)?,
        "owner" => std::os::unix::fs::MetadataExt::uid(&fs::metadata(more)?).to_string(),
        "list" => fs::read_dir(more)?.flatten().map(|e| e.file_name().to_string_lossy().into_owned() + " ").collect(),
        "put" => more.split_once(' ').map(|(to, text)| fs::write(to, text)).unwrap().map(|()| "ok".into())?,
        "touch" => File::create(more).map(|_| "ok".into())?,
        "stay" => {
            Command::new(std::env::current_exe()?).arg("stay").spawn()?;
            "ok".into()
        }
        // All the memory that there is, or as many threads.
        "eat" => {
            let mut all = vec![];
            loop {
                all.push(vec![1u8; 16 << 20]);
            }
        }
        "threads" => (0..100_000).take_while(|_| std::thread::Builder::new().stack_size(16 << 10).spawn(|| std::thread::sleep(Duration::from_secs(30))).is_ok()).count().to_string(),
        // One question to the hub's database, as one of its own programs. "ok" means that it has promised to keep it.
        "sql" => sql(more)?,
        // All of a name that may be seen, which are those of the same user.
        "kill" | "stop" => {
            for e in fs::read_dir("/proc")?.flatten() {
                if fs::read_to_string(e.path().join("comm")).is_ok_and(|name| name.trim() == more) {
                    Command::new(std::env::current_exe()?).arg(what).arg(e.file_name()).status()?;
                }
            }
            "ok".into()
        }
        // Which way of TCP the app uses for the connection from this port of the other side.
        "congestion" => congestion(more.parse().unwrap())?,
        "run" => run(more, Stdio::null())?,
        // The same, with a file as what it reads.
        "feed" => {
            let (from, more) = more.split_once(' ').unwrap();
            run(more, File::open(from)?.into())?
        }
        // As the real app does while it answers, and then not a single step more.
        "beat" => {
            let file = std::env::var("BUDDY_ALIVE").unwrap();
            std::thread::spawn(move || loop {
                let _ = fs::write(&file, "1");
                std::thread::sleep(Duration::from_secs(1));
            });
            "ok".into()
        }
        "freeze" => {
            unsafe extern "C" {
                fn raise(signal: i32) -> i32;
            }
            unsafe { raise(19) }; // SIGSTOP: all of it stands still
            "ok".into()
        }
        "pid" => std::process::id().to_string(),
        "mtime" => format!("{:?}", fs::metadata(more)?.modified()?),
        "crash" => std::process::abort(),
        "clock" => std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap().as_millis().to_string(),
        "name" => format!("{:?}", std::net::ToSocketAddrs::to_socket_addrs(&(more, 80))?.collect::<Vec<_>>()),
        "alone" => fs::read_dir("/proc")?.flatten().filter(|e| e.file_name().to_string_lossy().bytes().all(|b| b.is_ascii_digit())).count().to_string(),
        "env" => format!("{:?}", std::env::vars().collect::<Vec<_>>()),
        _ => "what?".into(),
    })
}

/// Answers as PostgreSQL does to the question for TLS, until there is a file that says to stand still.
fn database() -> ! {
    fs::write("/run/db/pid", std::process::id().to_string()).unwrap();
    let _ = fs::remove_file("/run/db/.s.PGSQL.5432");
    let door = std::os::unix::net::UnixListener::bind("/run/db/.s.PGSQL.5432").unwrap();
    let mut left = vec![];
    for mut who in door.incoming().flatten() {
        if fs::exists("/tmp/stall").unwrap_or(false) {
            left.push(who);
        } else if who.read_exact(&mut [0; 8]).is_ok() {
            let _ = who.write_all(b"N");
        }
    }
    std::process::exit(1)
}

/// Borrows the app's sockets, which one program of a user may of another's, and asks the right one.
fn congestion(port: u16) -> Result<String> {
    unsafe extern "C" {
        fn syscall(number: i64, ...) -> i64;
        fn getsockopt(socket: i32, level: i32, what: i32, value: *mut u8, length: *mut u32) -> i32;
    }
    const PIDFD_OPEN: i64 = 434; // the same on both kinds of chip
    const PIDFD_GETFD: i64 = 438;
    let own = |fd: i64| if fd < 0 { Err(std::io::Error::last_os_error()) } else { Ok(unsafe { OwnedFd::from_raw_fd(fd as i32) }) };
    for p in fs::read_dir("/proc")?.flatten() {
        if fs::read_to_string(p.path().join("comm")).is_ok_and(|name| name.trim() == "buddy-vision") {
            let app = own(unsafe { syscall(PIDFD_OPEN, p.file_name().to_string_lossy().parse::<i32>().unwrap(), 0) })?;
            for fd in fs::read_dir(p.path().join("fd"))?.flatten() {
                if !fs::read_link(fd.path()).is_ok_and(|to| to.to_string_lossy().starts_with("socket:")) {
                    continue;
                }
                let theirs: i32 = fd.file_name().to_string_lossy().parse().unwrap();
                let socket = TcpStream::from(own(unsafe { syscall(PIDFD_GETFD, app.as_raw_fd(), theirs, 0) })?);
                if socket.peer_addr().is_ok_and(|from| from.port() == port) {
                    let (mut name, mut length) = ([0u8; 16], 16u32);
                    if unsafe { getsockopt(socket.as_raw_fd(), 6, 13, name.as_mut_ptr(), &mut length) } != 0 {
                        Err(std::io::Error::last_os_error())?;
                    }
                    return Ok(String::from_utf8_lossy(&name).trim_end_matches('\0').into());
                }
            }
        }
    }
    Ok("no such connection".into())
}

fn run(line: &str, input: Stdio) -> Result<String> {
    let mut words = line.split(' ');
    let said = Command::new(format!("/bin/{}", words.next().unwrap())).args(words).stdin(input).output()?;
    Ok(format!("{} {}{}", said.status, String::from_utf8_lossy(&said.stdout), String::from_utf8_lossy(&said.stderr)))
}

/// "<bytes> <piece> <ms>": sends that much, one piece each so many ms as video does, or all at once with 0.
fn send(mut to: &TcpStream, how: &str) -> Result<()> {
    let n: Vec<u64> = how.split(' ').map(|n| n.parse().unwrap()).collect();
    to.set_nodelay(true)?; // a piece of video is not held back until the one before it is answered
    let piece = vec![0; n[1] as usize];
    let began = Instant::now();
    for i in 0..n[0] / n[1] {
        std::thread::sleep((began + Duration::from_millis(i * n[2])).saturating_duration_since(Instant::now()));
        to.write_all(&piece)?;
    }
    Ok(())
}

/// The little of PostgreSQL's protocol that a trial needs: one question, and the first column of the answers.
fn sql(ask: &str) -> Result<String> {
    let mut db = UnixStream::connect("/run/db/.s.PGSQL.5432")?;
    db.set_read_timeout(Some(Duration::from_secs(15)))?;
    let hello = b"\0\x03\0\0user\0buddy\0database\0buddy\0\0";
    db.write_all(&(hello.len() as u32 + 4).to_be_bytes())?;
    db.write_all(hello)?;
    let mut all = vec![];
    let mut asked = false;
    loop {
        let mut head = [0; 5];
        db.read_exact(&mut head)?;
        let mut body = vec![0; u32::from_be_bytes(head[1..].try_into().unwrap()) as usize - 4];
        db.read_exact(&mut body)?;
        match head[0] {
            b'Z' if asked => return Ok(if all.is_empty() { "ok".into() } else { all.join("|") }),
            b'Z' => {
                asked = true;
                db.write_all(b"Q")?;
                db.write_all(&(ask.len() as u32 + 5).to_be_bytes())?;
                db.write_all(ask.as_bytes())?;
                db.write_all(&[0])?;
            }
            b'D' => {
                let size = i32::from_be_bytes(body[2..6].try_into().unwrap()).max(0) as usize;
                all.push(String::from_utf8_lossy(&body[6..6 + size]).into_owned());
            }
            b'E' => return Err(std::io::Error::other(String::from_utf8_lossy(&body).replace('\0', " "))),
            _ => {}
        }
    }
}
