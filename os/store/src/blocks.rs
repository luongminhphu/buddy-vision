//! How things lie on the disk. This is version 1; a disk in a home once has it, so it never changes: another way of
//! doing it is another version, and this one stays readable.
use crate::Error;

pub const BLOCK: usize = 4096;
const VERSION: u32 = 1;

/// What a disk was made for. All other sizes follow from these two.
#[derive(Clone, Copy, PartialEq, Debug)]
pub struct Shape {
    pub blocks: u32,
    pub files: u32,
}

impl Shape {
    /// For a disk of a size. A small one gets fewer files, as each costs memory.
    pub fn new(blocks: u32) -> Option<Shape> {
        let s = Shape { blocks, files: (blocks / 64).clamp(256, 16384) };
        (s.data() < blocks / 2 && blocks <= 1 << 31).then_some(s)
    }

    pub const fn pieces(&self) -> u32 {
        self.files * 4
    }

    /// The blocks in a buffer, which is the largest commit.
    pub const fn buffer_blocks(&self) -> u32 {
        16
    }

    pub const fn buffer(&self) -> usize {
        self.buffer_blocks() as usize * BLOCK
    }

    /// The most blocks that everything can take: each file with the longest name, and each piece. A block may stay a
    /// record short of full.
    pub const fn all(&self) -> u32 {
        let each = crate::records::LONGEST as u64;
        let bytes = self.files as u64 * (each + 21) + self.pieces() as u64 * 17;
        (bytes / (BLOCK - HEAD - crate::records::LONGEST - 21) as u64) as u32 + 2
    }

    pub const fn log_blocks(&self) -> u32 {
        if self.files > 4096 { 1024 } else { 128 }
    }

    pub const fn area(&self, which: u32) -> u32 {
        1 + which * (1 + self.all() + self.log_blocks())
    }

    pub const fn log(&self, which: u32) -> u32 {
        self.area(which) + 1 + self.all()
    }

    /// Where the blocks of files begin.
    pub const fn data(&self) -> u32 {
        self.area(2)
    }

    pub(crate) fn block(&self) -> [u8; BLOCK] {
        let mut b = [0; BLOCK];
        b[..8].copy_from_slice(b"BUDDYSTO");
        b[8..12].copy_from_slice(&VERSION.to_le_bytes());
        b[12..16].copy_from_slice(&self.blocks.to_le_bytes());
        b[16..20].copy_from_slice(&self.files.to_le_bytes());
        let sum = crc(0, &b[..20]);
        b[20..24].copy_from_slice(&sum.to_le_bytes());
        b
    }

    pub(crate) fn read(b: &[u8], disk: u32) -> Result<Shape, Error> {
        if b.len() < 24 || &b[..8] != b"BUDDYSTO" {
            return Err(Error::Empty);
        }
        let s = Shape { blocks: word(b, 12), files: word(b, 16) };
        let right = crc(0, &b[..20]) == word(b, 20) && word(b, 8) == VERSION && s.blocks <= disk.min(1 << 31) && (1..=65536).contains(&s.files) && s.data() < s.blocks;
        if right { Ok(s) } else { Err(Error::Damaged) }
    }
}

/// What every block of an area begins with.
#[derive(Clone, Copy, Debug)]
pub struct Header {
    pub number: u64, // of the area, one more each time
    pub place: u32,  // in the area: where it was meant to go
    pub first: u32,  // in a log: where its commit begins
    pub count: u32,  // of blocks in its commit; in a head: in the whole list
    pub used: u32,
    pub before: u32, // the sum of the block before it
    pub sum: u32,
}

pub const HEAD: usize = 36;
pub const HEAD_PLACE: u32 = u32::MAX;
pub const LOG_PLACE: u32 = 1 << 31;

/// So much of a block arrives as a whole, or not at all.
const SECTOR: usize = 512;

impl Header {
    /// A head is there or not, never in between, so its sum is only over what arrives as a whole. Else a second one that
    /// is cut short could complete a first one, for a list that is gone by then.
    fn summed(place: u32) -> usize {
        if place == HEAD_PLACE { SECTOR } else { BLOCK }
    }

    /// Whether a block says that it belongs to an area, be it whole or not.
    pub fn claims(b: &[u8], number: u64) -> bool {
        word(b, 4) as u64 | (word(b, 8) as u64) << 32 == number
    }

    pub fn read(b: &[u8]) -> Option<Header> {
        let h = Header { sum: word(b, 0), number: word(b, 4) as u64 | (word(b, 8) as u64) << 32, place: word(b, 12), first: word(b, 16), count: word(b, 20), used: word(b, 24), before: word(b, 28) };
        (word(b, 32) == u32::from_le_bytes(*b"LOG1") && h.used as usize <= BLOCK - HEAD && crc(0, &b[4..Self::summed(h.place)]) == h.sum).then_some(h)
    }

    /// Writes it in front of what is there, and gives the sum.
    pub fn write(&self, b: &mut [u8]) -> u32 {
        for (i, x) in [self.number as u32, (self.number >> 32) as u32, self.place, self.first, self.count, self.used, self.before, u32::from_le_bytes(*b"LOG1")].iter().enumerate() {
            b[4 + i * 4..8 + i * 4].copy_from_slice(&x.to_le_bytes());
        }
        b[HEAD + self.used as usize..BLOCK].fill(0);
        let sum = crc(0, &b[4..Self::summed(self.place)]);
        b[..4].copy_from_slice(&sum.to_le_bytes());
        sum
    }

    pub fn used(b: &[u8]) -> u32 {
        word(b, 24)
    }

    pub fn set_used(b: &mut [u8], used: usize) {
        b[24..28].copy_from_slice(&(used as u32).to_le_bytes());
    }
}

pub fn word(b: &[u8], at: usize) -> u32 {
    u32::from_le_bytes([b[at], b[at + 1], b[at + 2], b[at + 3]])
}

const TABLE: [[u32; 256]; 8] = {
    let mut t = [[0; 256]; 8];
    let mut i = 0;
    while i < 256 {
        let mut x = i as u32;
        let mut k = 0;
        while k < 8 {
            x = if x & 1 != 0 { x >> 1 ^ 0x82f6_3b78 } else { x >> 1 };
            k += 1;
        }
        t[0][i] = x;
        i += 1;
    }
    let mut n = 1;
    while n < 8 {
        let mut i = 0;
        while i < 256 {
            t[n][i] = t[n - 1][i] >> 8 ^ t[0][(t[n - 1][i] & 255) as usize];
            i += 1;
        }
        n += 1;
    }
    t
};

/// CRC-32C, eight bytes at a step.
pub fn crc(start: u32, bytes: &[u8]) -> u32 {
    let mut x = !start;
    let (eights, rest) = bytes.as_chunks::<8>();
    for e in eights {
        let (a, b) = (x ^ word(e, 0), word(e, 4));
        let at = |t: usize, w: u32, shift: u32| TABLE[t][(w >> shift & 255) as usize];
        x = at(7, a, 0) ^ at(6, a, 8) ^ at(5, a, 16) ^ at(4, a, 24) ^ at(3, b, 0) ^ at(2, b, 8) ^ at(1, b, 16) ^ at(0, b, 24);
    }
    !rest.iter().fold(x, |x, b| x >> 8 ^ TABLE[0][((x ^ *b as u32) & 255) as usize])
}
