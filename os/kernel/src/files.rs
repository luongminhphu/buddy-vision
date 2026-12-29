//! The files that come with the system. They cannot change, and each starts on a page of its own, so a program that maps
//! one gets the very memory it was loaded into. Made by pack.py.
use crate::{KOFF, program::Cell};
use core::ops::Range;

static ALL: Cell<&[u8]> = Cell::new(&[]);

pub fn start(at: Range<usize>) {
    let all = unsafe { core::slice::from_raw_parts((at.start + KOFF) as *const u8, at.len()) };
    assert!(all.starts_with(b"BUDDYFS1") && at.start % 4096 == 0, "no files");
    *ALL.get() = all;
}

pub fn find(path: &[u8]) -> Option<&'static [u8]> {
    let all = *ALL.get();
    let number = |at: usize| u64::from_le_bytes(all[at..at + 8].try_into().unwrap()) as usize;
    (0..number(8)).map(|i| 64 + i * 128).find(|at| all[*at..at + 112].split(|&b| b == 0).next() == Some(path))
        .map(|at| &all[number(at + 112)..][..number(at + 120)])
}
