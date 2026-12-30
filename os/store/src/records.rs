//! One change to what is known about files, as bytes.
use crate::NAME;
use crate::blocks::word;

#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Record<'a> {
    Make { id: u32, parent: u32, mode: u16, time: u64, name: &'a [u8] },
    Name { id: u32, parent: u32, name: &'a [u8] },
    Drop { id: u32 },
    Piece { id: u32, at: u32, start: u32, count: u32 },
    Size { id: u32, size: u64, time: u64 },
    Cut { id: u32, size: u64, time: u64 },
    Mode { id: u32, mode: u16 },
}

pub const LONGEST: usize = 20 + NAME;

impl<'a> Record<'a> {
    pub fn size(&self) -> usize {
        match self {
            Record::Make { name, .. } => 20 + name.len(),
            Record::Name { name, .. } => 10 + name.len(),
            Record::Drop { .. } => 5,
            Record::Piece { .. } => 17,
            Record::Size { .. } | Record::Cut { .. } => 21,
            Record::Mode { .. } => 7,
        }
    }

    pub fn write(&self, to: &mut [u8]) {
        let mut at = 0;
        let mut put = |b: &[u8]| {
            to[at..at + b.len()].copy_from_slice(b);
            at += b.len();
        };
        let n = |x: &u32| x.to_le_bytes();
        match self {
            Record::Make { id, parent, mode, time, name } => {
                put(&[1]);
                [&n(id)[..], &n(parent), &mode.to_le_bytes(), &time.to_le_bytes(), &[name.len() as u8], name].iter().for_each(|b| put(b));
            }
            Record::Name { id, parent, name } => {
                put(&[2]);
                [&n(id)[..], &n(parent), &[name.len() as u8], name].iter().for_each(|b| put(b));
            }
            Record::Drop { id } => {
                put(&[3]);
                put(&n(id));
            }
            Record::Piece { id, at, start, count } => {
                // There can be thousands at once: written in one go.
                let all = 4u8 as u128 | (*id as u128) << 8 | (*at as u128) << 40 | (*start as u128) << 72 | (*count as u128) << 104;
                put(&all.to_le_bytes());
                put(&[(count >> 24) as u8]);
            }
            Record::Size { id, size, time } | Record::Cut { id, size, time } => {
                put(&[if matches!(self, Record::Size { .. }) { 5 } else { 6 }]);
                [&n(id)[..], &size.to_le_bytes(), &time.to_le_bytes()].iter().for_each(|b| put(b));
            }
            Record::Mode { id, mode } => {
                put(&[7]);
                put(&n(id));
                put(&mode.to_le_bytes());
            }
        }
    }

    /// The first one in there, and how long it is.
    pub fn read(b: &'a [u8]) -> Option<(Record<'a>, usize)> {
        let need = match b.first()? {
            1 => 20,
            2 => 10,
            3 => 5,
            4 => 17,
            5 | 6 => 21,
            7 => 7,
            _ => return None,
        };
        if b.len() < need {
            return None;
        }
        let id = word(b, 1);
        let long = |at: usize| word(b, at) as u64 | (word(b, at + 4) as u64) << 32;
        let name = |at: usize| b.get(at + 1..at + 1 + b[at] as usize);
        let r = match b[0] {
            1 => Record::Make { id, parent: word(b, 5), mode: u16::from_le_bytes([b[9], b[10]]), time: long(11), name: name(19)? },
            2 => Record::Name { id, parent: word(b, 5), name: name(9)? },
            3 => Record::Drop { id },
            4 => Record::Piece { id, at: word(b, 5), start: word(b, 9), count: word(b, 13) },
            5 => Record::Size { id, size: long(5), time: long(13) },
            6 => Record::Cut { id, size: long(5), time: long(13) },
            _ => Record::Mode { id, mode: u16::from_le_bytes([b[5], b[6]]) },
        };
        Some((r, r.size()))
    }
}
