//! Gets the database of a hub ready, and becomes PostgreSQL. It never runs as root.
//!
//! At the first start it lays down the empty one that came with the system. On a second hub it first takes a whole copy of the
//! leading hub's, when the server asked for one in "copy": the leader is reached through the server's socket there, see
//! server/pair.go. On Docker, deploy/docker/db.sh does the same.
use std::fs::{self, File};
use std::io::{Error, ErrorKind, Result, Write};
use std::os::fd::AsRawFd;
use std::os::unix::fs::PermissionsExt;
use std::os::unix::process::CommandExt;
use std::path::Path;
use std::process::Command;
use std::time::Duration;

const EMPTY: &str = "/share/postgresql/new";
const ASKED: &str = "/hub/copy";

fn main() {
    let e = start();
    eprintln!("the database cannot start: {e}");
    std::process::exit(1)
}

fn start() -> Error {
    let home = std::env::var("HOME").unwrap_or_default();
    let home = Path::new(&home);
    if let Err(e) = prepare(home) {
        return e;
    }
    let memory = fs::read_to_string("/proc/meminfo").ok().and_then(|m| m.split_whitespace().nth(1)?.parse::<u64>().ok()).unwrap_or(1 << 20) >> 10;
    // A sixteenth for its own memory: what the kernel remembers of the files does the rest, and AI and video need room too.
    let own = (memory / 16).clamp(32, 512);
    let mut c = Command::new("/bin/postgres");
    c.arg("-D").arg(home.join("db"));
    // Said here and not in a file of the database, as that one may be a copy from a hub on Docker. Only this machine reaches it,
    // at a socket that belongs to the app.
    for word in [&format!("shared_buffers={own}MB"), &format!("effective_cache_size={}MB", memory / 2), "listen_addresses=", "unix_socket_directories=/run/db", "unix_socket_permissions=0770", "log_timezone=UTC", "timezone=UTC"] {
        c.args(["-c", word]);
    }
    c.exec()
}

fn prepare(home: &Path) -> Result<()> {
    let (db, next, copied) = (home.join("db"), home.join("next"), home.join("copied"));
    let asked = fs::read_to_string(ASKED).unwrap_or_default();
    let copy = !asked.trim().is_empty() && asked != fs::read_to_string(&copied).unwrap_or_default();
    if db.exists() && !copy {
        return Ok(());
    }
    loop {
        clear(&next)?;
        if !copy {
            lay(Path::new(EMPTY), &next)?;
            break;
        }
        fs::create_dir(&next)?;
        fs::set_permissions(&next, fs::Permissions::from_mode(0o700))?;
        let how = Command::new("/bin/pg_basebackup").args(["-d", "host=/hub port=5433 user=buddy application_name=buddy-second", "-R", "-X", "stream", "-c", "fast", "-D"]).arg(&next).status()?;
        if how.success() {
            break;
        }
        eprintln!("the copy did not finish ({how}). Again in 10 seconds");
        std::thread::sleep(Duration::from_secs(10));
    }
    settle(home)?;
    // What was here goes only now. If the power fails in between, a copy is simply taken again, and an empty one laid down.
    clear(&db)?;
    fs::rename(&next, &db)?;
    settle(home)?;
    if copy {
        File::create(&copied)?.write_all(asked.as_bytes())?;
        settle(home)?;
    }
    Ok(())
}

fn clear(folder: &Path) -> Result<()> {
    fs::remove_dir_all(folder).or_else(|e| if e.kind() == ErrorKind::NotFound { Ok(()) } else { Err(e) })
}

/// Everything there is on the disk, names too.
fn settle(folder: &Path) -> Result<()> {
    match unsafe { libc::syncfs(File::open(folder)?.as_raw_fd()) } {
        0 => Ok(()),
        _ => Err(Error::last_os_error()),
    }
}

fn lay(from: &Path, to: &Path) -> Result<()> {
    fs::create_dir(to)?;
    fs::set_permissions(to, fs::Permissions::from_mode(0o700))?;
    for one in fs::read_dir(from)? {
        let (one, to) = (one?, to);
        let to = to.join(one.file_name());
        if one.file_type()?.is_dir() {
            lay(&one.path(), &to)?;
        } else {
            fs::copy(one.path(), &to)?;
            fs::set_permissions(&to, fs::Permissions::from_mode(0o600))?;
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn an_empty_one_is_laid_down_whole() {
        let at = std::env::temp_dir().join(format!("buddy-db-{}", std::process::id()));
        let _ = fs::remove_dir_all(&at);
        fs::create_dir_all(at.join("from/base/1")).unwrap();
        fs::write(at.join("from/base/1/PG_VERSION"), "19\n").unwrap();
        fs::set_permissions(at.join("from/base/1/PG_VERSION"), fs::Permissions::from_mode(0o444)).unwrap();
        lay(&at.join("from"), &at.join("to")).unwrap();
        assert_eq!(fs::read_to_string(at.join("to/base/1/PG_VERSION")).unwrap(), "19\n");
        assert_eq!(fs::metadata(at.join("to/base/1/PG_VERSION")).unwrap().permissions().mode() & 0o777, 0o600);
        assert_eq!(fs::metadata(at.join("to")).unwrap().permissions().mode() & 0o777, 0o700, "PostgreSQL insists on it");
        settle(&at).unwrap();
        clear(&at).unwrap();
        clear(&at).unwrap();
    }
}
