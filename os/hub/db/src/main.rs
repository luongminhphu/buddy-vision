//! Gets the database of a hub ready, and becomes PostgreSQL. It never runs as root.
//!
//! At the first start it lays down the empty one that came with the system. On a second hub it first takes a whole copy of the
//! leading hub's, when the server asked for one in "copy": the leader is reached through the server's socket there, see
//! server/pair.go. On Docker, deploy/docker/db.sh does the same.
use std::fs::{self, File};
use std::io::{Error, ErrorKind, Read, Result, Write};
use std::os::fd::AsRawFd;
use std::os::unix::fs::{FileExt, PermissionsExt};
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
    for word in [&format!("shared_buffers={own}MB"), &format!("effective_cache_size={}MB", memory / 2), "listen_addresses=", "wal_compression=lz4", "unix_socket_directories=/run/db", "unix_socket_permissions=0770", "log_timezone=UTC", "timezone=UTC"] {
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
            let mut id = [0; 8];
            File::open("/dev/urandom")?.read_exact(&mut id)?;
            id[7] &= 0x7f; // as PostgreSQL's own, never negative
            name(&next, id)?;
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

/// Gives the empty database a number of its own. PostgreSQL knows by it that a copy and its leader belong together, and all empty
/// ones came with the same. It stands in the control file, before a CRC, and at the head of each file of the log.
fn name(db: &Path, id: [u8; 8]) -> Result<()> {
    let control = db.join("global/pg_control");
    let mut raw = fs::read(&control)?;
    let end = (8..raw.len().min(512) - 4).step_by(4).find(|n| raw[*n..n + 4] == crc32c(&raw[..*n]).to_le_bytes()).ok_or_else(|| Error::other("an unknown control file"))?;
    raw[..8].copy_from_slice(&id);
    let crc = crc32c(&raw[..end]).to_le_bytes();
    raw[end..end + 4].copy_from_slice(&crc);
    fs::write(control, raw)?;
    for one in fs::read_dir(db.join("pg_wal"))? {
        let one = one?;
        if one.file_type()?.is_file() {
            File::options().write(true).open(one.path())?.write_all_at(&id, 24)?;
        }
    }
    Ok(())
}

fn crc32c(all: &[u8]) -> u32 {
    !all.iter().fold(!0, |crc, b| (0..8).fold(crc ^ *b as u32, |c, _| c >> 1 ^ if c & 1 == 1 { 0x82f6_3b78 } else { 0 }))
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
        assert_eq!(crc32c(b"123456789"), 0xe306_9283);
        let db = at.join("to");
        fs::create_dir(db.join("global")).unwrap();
        fs::create_dir(db.join("pg_wal")).unwrap();
        fs::write(db.join("pg_wal/000000010000000000000001"), [7; 64]).unwrap();
        let mut raw = [5; 1000];
        let crc = crc32c(&raw[..296]);
        raw[296..300].copy_from_slice(&crc.to_le_bytes());
        fs::write(db.join("global/pg_control"), raw).unwrap();
        name(&db, [9; 8]).unwrap();
        let now = fs::read(db.join("global/pg_control")).unwrap();
        assert!(now[..8] == [9; 8] && now[8..296] == [5; 288] && now[296..300] == crc32c(&now[..296]).to_le_bytes() && now[300..] == [5; 700]);
        let log = fs::read(db.join("pg_wal/000000010000000000000001")).unwrap();
        assert!(log[..24] == [7; 24] && log[24..32] == [9; 8] && log[32..] == [7; 32]);
        settle(&at).unwrap();
        clear(&at).unwrap();
        clear(&at).unwrap();
    }
}
