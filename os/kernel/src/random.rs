//! Random numbers: ChaCha20, which starts from what the machine gives at power-on: from the software that starts the
//! kernel, and from the processor's own source where there is one. Never from the first alone if both are there: on a
//! Raspberry Pi 5 with old software it was the same on every board and at every start (CVE-2026-13199).
//! Each answer also replaces the key, so
//! that a later look into memory does not tell what was handed out before.
use crate::{memory::PAGE, program::Cell, say, since_start};

static KEY: Cell<[u32; 8]> = Cell::new([0; 8]);

pub fn block(key: &[u32; 8], counter: u32, nonce: [u32; 3]) -> [u8; 64] {
    let mut start = [0x61707865, 0x3320646e, 0x79622d32, 0x6b206574, 0, 0, 0, 0, 0, 0, 0, 0, counter, nonce[0], nonce[1], nonce[2]];
    start[4..12].copy_from_slice(key);
    let mut x: [u32; 16] = start;
    let mut mix = |a: usize, b: usize, c: usize, d: usize| {
        for (left, right) in [(16, 12), (8, 7)] {
            x[a] = x[a].wrapping_add(x[b]);
            x[d] = (x[d] ^ x[a]).rotate_left(left);
            x[c] = x[c].wrapping_add(x[d]);
            x[b] = (x[b] ^ x[c]).rotate_left(right);
        }
    };
    for _ in 0..10 {
        (mix(0, 4, 8, 12), mix(1, 5, 9, 13), mix(2, 6, 10, 14), mix(3, 7, 11, 15));
        (mix(0, 5, 10, 15), mix(1, 6, 11, 12), mix(2, 7, 8, 13), mix(3, 4, 9, 14));
    }
    let mut out = [0; 64];
    for i in 0..16 {
        out[i * 4..i * 4 + 4].copy_from_slice(&x[i].wrapping_add(start[i]).to_le_bytes());
    }
    out
}

/// `source` is where the kernel sees the registers of a Raspberry Pi's own source (RNG200).
pub fn seed(given: &[u8], source: Option<usize>) {
    let mut own = [0; 64];
    let real = source.is_some_and(|at| read(at, &mut own).is_some());
    if source.is_some() && !real {
        say!("the processor's source of random numbers does not answer");
    }
    assert!(real || given.len() >= 32, "the machine gives no random start");
    for part in given.chunks(32).chain(own.chunks(32)) {
        let mut key = *KEY.get();
        for (k, b) in key.iter_mut().zip(part.chunks_exact(4)) {
            *k ^= u32::from_le_bytes(b.try_into().unwrap());
        }
        set_key(&block(&key, 0, [0; 3])[..32]);
    }
}

fn read(at: usize, to: &mut [u8]) -> Option<()> {
    let register = |i: usize| (at + i) as *mut u32;
    let since = since_start();
    unsafe {
        if register(0).read_volatile() & 0x1fff == 0 {
            // It is off: it throws away its first 0x40000 bits, which are less random, and starts.
            // shortcut: that is a quarter of a second at its speed; when a real board shows it, start it before all else
            register(0x10).write_volatile(0x4_0000);
            register(0x24).write_volatile(2 << 8);
            register(0).write_volatile(3 << 13 | 0x1fff);
        }
        for word in to.chunks_mut(4) {
            while register(0xc).read_volatile() <= 16 || register(0x24).read_volatile() & 0xff == 0 {
                if since_start() - since > 1_000_000_000 {
                    return None;
                }
            }
            word.copy_from_slice(&register(0x20).read_volatile().to_le_bytes());
        }
        (register(0x18).read_volatile() & 0x8000_0020 == 0).then_some(()) // it watches itself, and found nothing wrong
    }
}

fn set_key(from: &[u8]) {
    for (k, b) in KEY.get().iter_mut().zip(from.chunks(4)) {
        *k = u32::from_le_bytes(b.try_into().unwrap());
    }
}

pub fn fill(to: &mut [u8]) {
    let key = *KEY.get();
    set_key(&block(&key, 0, [0; 3])[..32]);
    for (i, part) in to.chunks_mut(64).enumerate() {
        part.copy_from_slice(&block(&key, i as u32 + 1, [0; 3])[..part.len()]);
    }
}

/// The size of some whole pages, fewer than a power of two.
pub fn pages(most: usize) -> usize {
    let mut b = [0; 8];
    fill(&mut b);
    (usize::from_le_bytes(b) & (most - 1)) * PAGE
}

/// The example of RFC 8439, 2.3.2.
pub fn check() {
    let key = core::array::from_fn(|i| u32::from_le_bytes(core::array::from_fn(|j| (i * 4 + j) as u8)));
    let out = block(&key, 1, [0x0900_0000, 0x4a00_0000, 0]);
    assert_eq!(out[..8], [0x10, 0xf1, 0xe7, 0xe4, 0xd1, 0x3b, 0x59, 0x15]);
}
