#![allow(unsafe_code)]
#![allow(unused)]

#[derive(Debug)]
pub(crate) struct Rand {
    key: [u64; 2],
    count: u64,
}

impl Rand {
    pub(crate) const fn new(seed: u64) -> Self {
        Self {
            key: [seed, seed.rotate_left(32) ^ 0x9e37_79b9_7f4a_7c15],
            count: 0,
        }
    }

    pub(crate) fn rand_u32(&mut self) -> u32 {
        // Buddy OS: SipHash-2-4 of a counter. Whoever connects to us sees these numbers, as the first of a connection,
        // and must not be able to tell the ones that others get.
        self.count += 1;
        let mut v = [
            self.key[0] ^ 0x736f_6d65_7073_6575,
            self.key[1] ^ 0x646f_7261_6e64_6f6d,
            self.key[0] ^ 0x6c79_6765_6e65_7261,
            self.key[1] ^ 0x7465_6462_7974_6573,
        ];
        let mut rounds = |v: &mut [u64; 4], n: usize| {
            for _ in 0..n {
                v[0] = v[0].wrapping_add(v[1]);
                v[2] = v[2].wrapping_add(v[3]);
                v[1] = v[1].rotate_left(13) ^ v[0];
                v[3] = v[3].rotate_left(16) ^ v[2];
                v[0] = v[0].rotate_left(32);
                v[2] = v[2].wrapping_add(v[1]);
                v[0] = v[0].wrapping_add(v[3]);
                v[1] = v[1].rotate_left(17) ^ v[2];
                v[3] = v[3].rotate_left(21) ^ v[0];
                v[2] = v[2].rotate_left(32);
            }
        };
        for word in [self.count, 8 << 56] {
            v[3] ^= word;
            rounds(&mut v, 2);
            v[0] ^= word;
        }
        v[2] ^= 0xff;
        rounds(&mut v, 4);
        (v[0] ^ v[1] ^ v[2] ^ v[3]) as u32
    }

    pub(crate) fn rand_u16(&mut self) -> u16 {
        let n = self.rand_u32();
        (n ^ (n >> 16)) as u16
    }

    pub(crate) fn rand_source_port(&mut self) -> u16 {
        loop {
            let res = self.rand_u16();
            if res > 1024 {
                return res;
            }
        }
    }
}
