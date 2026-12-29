//! The device tree: how the machine describes itself.
use crate::KOFF;
use core::ops::Range;

pub struct Machine {
    pub memory: Range<usize>, // physical, like the others
    pub files: Range<usize>,
    pub tree: Range<usize>,
    pub command: &'static str,
    pub seed: &'static [u8],
}

fn number(at: &[u8]) -> usize {
    at.iter().fold(0, |n, &b| n << 8 | b as usize)
}

/// Reads the tree at a virtual address. A machine that describes itself wrongly cannot start, so this may panic.
pub fn read(at: usize) -> Machine {
    let head = unsafe { core::slice::from_raw_parts(at as *const u8, 40) };
    assert_eq!(number(&head[..4]), 0xd00dfeed, "no device tree");
    let field = |i: usize| number(&head[i * 4..i * 4 + 4]);
    let all: &'static [u8] = unsafe { core::slice::from_raw_parts(at as *const u8, field(1)) };
    let (nodes, names) = (&all[field(2)..], &all[field(3)..]);
    let text = |b: &'static [u8]| core::str::from_utf8(b.split(|&c| c == 0).next().unwrap()).unwrap_or("");
    let mut m = Machine { memory: 0..0, files: 0..0, tree: at - KOFF..at - KOFF + all.len(), command: "", seed: &[] };
    let (mut i, mut node, mut depth) = (0, "", 0);
    loop {
        let token = number(&nodes[i..i + 4]);
        i += 4;
        match token {
            1 => {
                node = text(&nodes[i..]);
                depth += 1;
                i = (i + node.len() + 4) & !3;
            }
            2 => (node, depth) = ("", depth - 1),
            3 => {
                let size = number(&nodes[i..i + 4]);
                let name = text(&names[number(&nodes[i + 4..i + 8])..]);
                let value = &nodes[i + 8..i + 8 + size];
                i = (i + 8 + size + 3) & !3;
                match (depth, node, name) {
                    (2, n, "reg") if n.starts_with("memory@") && m.memory.is_empty() => {
                        let from = number(&value[..8]);
                        m.memory = from..from + number(&value[8..16]); // shortcut: the first piece, a big Pi has several
                    }
                    (2, "chosen", "linux,initrd-start") => m.files.start = number(value),
                    (2, "chosen", "linux,initrd-end") => m.files.end = number(value),
                    (2, "chosen", "bootargs") => m.command = text(value),
                    (2, "chosen", "rng-seed") => m.seed = value,
                    _ => {}
                }
            }
            9 => return m,
            _ => {}
        }
    }
}
