//! Compares what this driver says with what the maker's own library says for the same models, byte by byte.
//! `golds.sh` writes the record; it and the models stay out of the repository, because they are the maker's.

use crate::model::{Model, Step};
use crate::words::{Ask, Limits, Place, introduce};
use std::collections::HashMap;

fn field(line: &str, name: &str) -> u64 {
    line.split(' ').find_map(|w| w.strip_prefix(name)?.strip_prefix('=')).unwrap().parse().unwrap()
}

#[test]
#[ignore = "needs $GOLD, the record of the maker's library"]
fn says_the_same() {
    let gold = std::path::PathBuf::from(std::env::var("GOLD").unwrap());
    let usual = "8,16384,4096,4096,16384,1,2048";
    for (record, model, most, limits) in [
        ("yolox", "yolox_tiny-v2.18.0", 4096, usual),
        ("yolox-p256", "yolox_tiny-v2.18.0", 256, usual),
        ("yolox-p128", "yolox_tiny-v2.18.0", 128, usual),
        ("yolox-c1", "yolox_tiny-v2.18.0", 4096, "8,4096,2048,1024,16384,1,2048"),
        ("yolox-c2", "yolox_tiny-v2.18.0", 512, "8,65535,8192,2048,8192,0,1024"),
        ("yolox17", "yolox_tiny-v2.17.0", 4096, usual),
        ("scrfd_500m", "scrfd_500m", 4096, usual),
        ("arcface_mobilefacenet", "arcface_mobilefacenet", 4096, usual),
        ("repvgg_a0_person_reid_512", "repvgg_a0_person_reid_512", 4096, usual),
    ] {
        let model = Model::read(std::fs::read(gold.join("../dl").join(model).with_extension("hef")).unwrap_or_else(|_| std::fs::read(gold.join(format!("../dl/{model}.hef"))).unwrap())).unwrap();
        let l: Vec<u32> = limits.split(',').map(|n| n.parse().unwrap()).collect();
        let limits = Limits { word: l[0], most_pieces: l[1] as u16, most_bytes: l[2] as u16, wanted_bytes: l[3] as u16, out_queue: l[4], larger: l[5] != 0, credit: l[6] };
        let log = std::fs::read_to_string(gold.join(format!("{record}.log"))).unwrap();
        // The lists, by name; a circular one is for a layer.
        let lists: Vec<(u64, u64, u64, bool)> = log
            .lines()
            .filter(|l| l.starts_with("LIST"))
            .map(|l| (u64::from_str_radix(l.split(' ').nth(1).unwrap(), 16).unwrap(), field(l, "count"), field(l, "page"), field(l, "circ") == 1))
            .collect();
        let of = |name: u64, bytes: u32| {
            let l = lists.iter().find(|l| l.0 == name).unwrap();
            Place { name, at: 0, page: l.2 as u16, count: l.1 as u32, bytes }
        };
        let sizes: HashMap<u64, u32> = log.lines().filter(|l| l.starts_with("LAUNCH")).map(|l| (u64::from_str_radix(l.split("list=").nth(1).unwrap().split(' ').next().unwrap(), 16).unwrap(), field(l, "size") as u32)).collect();
        // They make the lists of the inputs first.
        let circular: Vec<u64> = lists.iter().filter(|l| l.3).map(|l| l.0).collect();
        let into = model.layers.iter().filter(|l| l.into).count();
        let names = circular[into..].iter().chain(&circular[..into]);
        let layers: Vec<Place> = names.zip(&model.layers).map(|(&n, l)| (assert_eq!(sizes[&n], l.size() as u32), of(n, sizes[&n])).1).collect();
        let loads: Vec<Place> = lists.iter().filter(|l| !l.3).enumerate().map(|(way, l)| of(l.0, model.pages(way, l.2 as usize) as u32 * l.2 as u32)).collect();
        let said = introduce(&model, &limits, most, &loads, &layers).unwrap();
        let theirs: Vec<&str> = log.lines().filter_map(|l| l.strip_prefix("CTRL ")).filter(|l| l.starts_with("32 ") || l.starts_with("33 ")).collect();
        assert_eq!(said.len(), theirs.len(), "{record}");
        for (i, ((ask, b), theirs)) in said.iter().zip(theirs).enumerate() {
            let all = [&(*ask as u32).to_le_bytes()[..], b].concat();
            let ours: String = all.iter().map(|b| format!("{b:02x}")).collect();
            let theirs = theirs.split(' ').nth(1).unwrap();
            if ours != theirs {
                let at = ours.bytes().zip(theirs.bytes()).position(|(a, b)| a != b).unwrap_or(0);
                panic!("{record}: request {i} of {} {} bytes, theirs {}; differs at {}:\n{}\n{}", ["32", "33"][(*ask == Ask::Steps) as usize], ours.len() / 2, theirs.len() / 2, at / 2, &ours[at & !1..(at + 120).min(ours.len()) & !1], &theirs[at & !1..(at + 120).min(theirs.len()) & !1]);
            }
        }
        // What is loaded, row by row.
        let mut next = vec![0; model.loads.len()];
        for s in &model.begin {
            let Step::Load { way, pieces, bytes } = s else { continue };
            let row: Vec<u8> = model.loads[*way].pieces[pieces.clone()].iter().flat_map(|p| model.piece(p).to_vec()).collect();
            let theirs = std::fs::read(gold.join(record).join(format!("prog{:x}-{}.bin", loads[*way].name, next[*way]))).unwrap();
            assert!(row == theirs && row.len() == *bytes, "{record}: {way} from {}", next[*way]);
            next[*way] += bytes.div_ceil(loads[*way].page.into());
        }
        println!("{record}: {} requests, all the same", said.len());
    }
}
