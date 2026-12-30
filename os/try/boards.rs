//! Reads the device trees that the maker of the Raspberry Pi gives out, on any computer: boards <4|5> <file>...
//! The addresses are those of the chips' own descriptions, not what the reader happened to say.
#[path = "../kernel/src/tree.rs"]
#[allow(dead_code)]
mod tree;
use tree::{Ask, Bridge, Cable, Card, Five, Heat, Port};

fn main() {
    let mut names = std::env::args().skip(1);
    let four = names.next().unwrap() == "4";
    for file in names {
        let all: &'static [u8] = Box::leak(std::fs::read(&file).unwrap().into_boxed_slice());
        let m = tree::read(all, 0x1000);
        let cpus: Vec<_> = m.cpus.iter().map(|c| (c.number, c.waits_at)).collect();
        let memory: Vec<_> = m.memory.iter().cloned().collect();
        if four {
            assert_eq!(m.port, Some(Port::Mini(0xfe21_5040)));
            assert_eq!((m.interrupts, m.watchdog, m.ask), ([0xff84_1000, 0xff84_2000], Some(0xfe10_0000), Ask::Nobody));
            assert_eq!(m.random, Some(0xfe10_4000));
            // It sees the first gigabyte, 3 GB higher.
            assert_eq!(m.card, Some(Card { at: 0xfe34_0000, more: None, line: 158, clock: None, reach: 0..0x4000_0000, shift: 0xc000_0000 }));
            assert_eq!(m.net, Some(Cable { at: 0xfd58_0000, line: 189, me: [0; 6] }));
            // Its window ends where the machine's own registers begin, and it does not reach beyond 3 GB.
            // On the others it is for the USB chip.
            let slot = file.contains("cm4");
            assert_eq!(m.bridge, slot.then_some(Bridge { at: 0xfd50_0000, line: 180, window: 0x6_0000_0000..0x6_4000_0000, there: 0xc000_0000, reach: 0..0xc000_0000, speed: 0, lanes: 0, five: None }));
            assert_eq!((m.south, m.fan), (None, false));
            let heat = m.heat.unwrap();
            assert_eq!(heat, Heat { at: 0xfd5d_2200, step: -487, zero: 410_040 });
            assert_eq!([1 << 10 | 700, 1 << 16 | 700, 700, 1 << 10, 1 << 10 | 0x3ff].map(|said| heat.degrees(said)), [Some(69_140), Some(69_140), None, None, None]);
            assert_eq!(cpus, [(0, Some(0xd8)), (1, Some(0xe0)), (2, Some(0xe8)), (3, Some(0xf0))]);
            assert_eq!(m.reserved.iter().next(), Some(&(0..0x1000))); // where the processors wait
            assert_eq!(memory, [0..0x3b40_0000, 0x4000_0000..0xfc00_0000, 0x1_0000_0000..0x1_8000_0000, 0x1_8000_0000..0x2_0000_0000]);
        } else {
            assert_eq!(m.port, Some(Port::Pl011(0x10_7d00_1000)));
            assert_eq!((m.interrupts, m.ask), ([0x10_7fff_9000, 0x10_7fff_a000], Ask::Smc));
            assert_eq!(m.random, Some(0x10_7d20_8000));
            assert_eq!(m.card, Some(Card { at: 0x10_00ff_f000, more: Some(0x10_00ff_f400), line: 305, clock: Some(200_000_000), reach: 0..1 << 32, shift: 0 }));
            assert_eq!(m.net, None); // it is behind another chip
            let five = Some(Five { reset: (0x10_0150_4330, 1 << 11), settle: 0x10_0011_9500 });
            assert_eq!(m.bridge, Some(Bridge { at: 0x10_0011_0000, line: 256, window: 0x1b_8000_0000..0x1c_0000_0000, there: 0x8000_0000, reach: 0..0x10_0000_0000, speed: 2, lanes: 1, five }));
            let five = Some(Five { reset: (0x10_0150_4330, 1 << 12), settle: 0x10_0011_9500 });
            assert_eq!(m.south, Some((Bridge { at: 0x10_0012_0000, line: 266, window: 0x1f_0000_0000..0x1f_ffff_fffc, there: 0, reach: 0..0x10_0000_0000, speed: 2, lanes: 4, five }, [0; 6])));
            assert_eq!(m.heat, Some(Heat { at: 0x10_7d54_2200, step: -550, zero: 450_000 }));
            assert_eq!(m.fan, !file.contains("500"));
            assert_eq!(cpus, [(0, None), (0x100, None), (0x200, None), (0x300, None)]);
            assert_eq!(m.hidden.iter().next(), Some(&(0..0x8_0000))); // the machine's software
            assert_eq!(memory, [0..0x3fc0_0000, 0x4000_0000..0x4_0000_0000]);
        }
        assert_eq!((m.files, m.seed.len(), m.tree), (0x2000_0000..0x2100_0000, 32, 0x1000..0x1000 + all.len()));
    }
}
