//! What the server of a hub is told when it starts: the keys that it needs before it can open the database, and what the leading
//! hub gave this machine to become the second one. All else is in the app, and kept in the database.
//!
//! They come with the image: whoever makes the memory card or disk writes them into its free space, as with the link of a home
//! on a spoke's card. At the first start they move into a file that only this program can read.
use std::fs::{self, File};
use std::io::{Read, Result, Write};
use std::os::unix::fs::{FileExt, OpenOptionsExt};

pub const SEED: u64 = 2 << 20; // on the disk. A spoke's link is at 1 MiB
const ROOM: usize = 64 << 10;
const HEAD: &str = "BUDDYHUB\n";
const FILE: &str = "/data/settings";
const KEY: &str = "BV_SECRET_KEY";

/// Takes over what came with the image, and wipes it there: it holds keys.
pub fn take(disk: &str) -> Result<()> {
    let disk = File::options().read(true).write(true).open(disk)?;
    let mut raw = vec![0; ROOM];
    disk.read_exact_at(&mut raw, SEED)?;
    let Some(text) = parse(&raw) else { return Ok(()) };
    // What is new counts: somebody has just written it there, and the first start may have made a key of its own before it could be read.
    keep(&merge(&if fs::exists(FILE)? { fs::read_to_string(FILE)? } else { String::new() }, text))?;
    disk.write_all_at(&vec![0; ROOM], SEED)?;
    disk.sync_all()
}

fn parse(raw: &[u8]) -> Option<&str> {
    let text = std::str::from_utf8(&raw[..raw.iter().position(|b| *b == 0)?]).ok()?;
    text.strip_prefix(HEAD)
}

fn merge(old: &str, new: &str) -> String {
    let left = lines(old).filter(|(name, _)| !lines(new).any(|(n, _)| n == *name));
    left.chain(lines(new)).map(|(name, value)| format!("{name}={value}\n")).collect()
}

fn keep(text: &str) -> Result<()> {
    let new = format!("{FILE}.new");
    let mut f = File::options().write(true).create(true).truncate(true).mode(0o600).open(&new)?;
    f.write_all(text.as_bytes())?;
    f.sync_all()?;
    fs::rename(new, FILE)?;
    File::open("/data")?.sync_all()
}

pub fn all() -> Result<Vec<(String, String)>> {
    let mut text = if fs::exists(FILE)? { fs::read_to_string(FILE)? } else { String::new() };
    if !lines(&text).any(|(name, _)| name == KEY) {
        // Everything secret in the database is sealed with it, so it has to be on the disk before it is used once.
        let mut key = [0; 32];
        File::open("/dev/urandom")?.read_exact(&mut key)?;
        text = format!("{text}\n{KEY}={}\n", base64(&key));
        keep(&text)?;
    }
    Ok(lines(&text).map(|(a, b)| (a.into(), b.into())).collect())
}

/// Lines as in a .env file, without quotes. One that makes no sense is left out: a hub that lacks one word can still say so.
fn lines(text: &str) -> impl Iterator<Item = (&str, &str)> {
    text.lines().filter(|l| !l.starts_with('#')).filter_map(|l| l.split_once('=')).filter(|(name, value)| !name.is_empty() && !name.contains('\0') && !value.contains('\0'))
}

fn base64(raw: &[u8]) -> String {
    const LETTERS: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    raw.chunks(3).flat_map(|c| {
        let n = c.iter().fold(0u32, |n, b| n << 8 | *b as u32) << (8 * (3 - c.len()));
        (0..4).map(move |i| if i > c.len() { '=' } else { LETTERS[(n >> (18 - 6 * i) & 63) as usize] as char })
    }).collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn settings_are_read() {
        let mut raw = b"BUDDYHUB\n# from the leader\nA=1\n\nB=x=y\n".to_vec();
        assert_eq!(parse(&raw), None, "it has an end");
        raw.resize(ROOM, 0);
        assert_eq!(lines(parse(&raw).unwrap()).collect::<Vec<_>>(), [("A", "1"), ("B", "x=y")]);
        assert_eq!(parse(&[0; 100]), None);
        assert_eq!(lines("rubbish\n=x\r\nC=3\r\n").collect::<Vec<_>>(), [("C", "3")], "as Windows writes it too");
        assert_eq!(merge("KEY=mine\nD=4\n", "KEY=the leader's\nA=1"), "D=4\nKEY=the leader's\nA=1\n");
        assert_eq!(base64(b"any carnal pleas"), "YW55IGNhcm5hbCBwbGVhcw==");
        assert_eq!(base64(b"any carnal pleasu"), "YW55IGNhcm5hbCBwbGVhc3U=");
        assert_eq!(base64(b"any carnal pleasur"), "YW55IGNhcm5hbCBwbGVhc3Vy");
    }
}
