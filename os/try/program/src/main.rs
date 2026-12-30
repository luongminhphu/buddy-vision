//! Stands in for a program of the app while Buddy OS is tried: it does what the trial asks at port 7000, one line each time.
//! Called "init" it stands in for that one too, as one that hangs.
use std::fs::{self, File};
use std::io::{BufRead, BufReader, Read, Result, Write};
use std::net::{TcpListener, TcpStream};
use std::os::unix::net::UnixStream;
use std::process::Command;
use std::time::Duration;

fn main() {
    if std::process::id() == 1 {
        // As if a new init, or the kernel under it, stood still before it has seen to the watchdog.
        println!("hanging");
        std::thread::sleep(Duration::from_secs(9999));
    }
    if std::env::args().nth(1).as_deref() == Some("stay") {
        std::thread::sleep(Duration::from_secs(9999));
    }
    println!("the stand-in is here, with {:?}", std::env::args().collect::<Vec<_>>());
    for who in TcpListener::bind("0.0.0.0:7000").unwrap().incoming().flatten() {
        std::thread::spawn(move || {
            let mut said = BufReader::new(who.try_clone().unwrap());
            let mut line = String::new();
            while said.read_line(&mut line).is_ok_and(|n| n > 0) {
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
        "list" => fs::read_dir(more)?.flatten().map(|e| e.file_name().to_string_lossy().into_owned() + " ").collect(),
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
        "crash" => std::process::abort(),
        "clock" => std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap().as_millis().to_string(),
        "name" => format!("{:?}", std::net::ToSocketAddrs::to_socket_addrs(&(more, 80))?.collect::<Vec<_>>()),
        "alone" => fs::read_dir("/proc")?.flatten().filter(|e| e.file_name().to_string_lossy().bytes().all(|b| b.is_ascii_digit())).count().to_string(),
        "env" => format!("{:?}", std::env::vars().collect::<Vec<_>>()),
        _ => "what?".into(),
    })
}
