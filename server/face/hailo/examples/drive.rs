//! Drives the chip that the machine lends it, with a made-up model whose answers are known: the check of the kernel, the
//! card and the driver in one. Whatever goes wrong with the chip, it starts it again.
//!
//!   drive <pictures> [<failures that are to come>]

use hailo::bench::answer;
use hailo::fake::{self, Edge};
use hailo::{Card, Chip, Model};
use std::time::{Duration, Instant};

fn start() -> Result<Chip<Card>, String> {
    let mut edges = vec![Edge { into: true, height: 416, width: 416, features: 3, zero: 0., scale: 1. }];
    for grid in [52, 26, 13] {
        edges.extend([4, 1, 80].map(|features| Edge { into: false, height: grid, width: grid, features, zero: 0., scale: 1. }));
    }
    let card = Card::open()?.ok_or("there is no AI chip")?;
    if Card::open().is_ok_and(|c| c.is_some()) {
        return Err("WRONG: the card was given twice".into());
    }
    Chip::start(card, &fake::program(), Model::read(fake::model(&edges))?)
}

fn main() {
    let mut numbers = std::env::args().skip(1).map(|a| a.parse::<usize>().unwrap());
    let (pictures, expected) = (numbers.next().unwrap_or(100), numbers.next().unwrap_or(0));
    let (mut done, mut failures, mut chip) = (0, 0, None);
    let (mut starts, mut runs) = (vec![], vec![]);
    while done < pictures {
        let since = Instant::now();
        let went = match &mut chip {
            None => start().map(|c| {
                starts.push(since.elapsed());
                chip = Some(c);
            }),
            Some(c) => {
                let picture = std::cell::RefCell::new(vec![]);
                let fill = |b: &mut [u8]| {
                    b.iter_mut().enumerate().for_each(|(i, b)| *b = (i * 7 + i / 991 + done * 13) as u8);
                    *picture.borrow_mut() = b.to_vec();
                };
                let mut took = Duration::ZERO;
                let same = c.run(fill, |out| {
                    took = since.elapsed();
                    let sizes: Vec<usize> = out.iter().map(|o| o.len()).collect();
                    out.iter().zip(answer(&picture.borrow(), &sizes)).all(|(a, b)| *a == b)
                });
                same.map(|same| {
                    assert!(same, "WRONG: picture {done} came out as another");
                    runs.push(took);
                    done += 1;
                })
            }
        };
        if let Err(why) = went {
            println!("drive: {why}");
            assert!(!why.contains("WRONG"));
            failures += 1;
            chip = None;
            assert!(failures <= expected, "WRONG: more failures than there should be");
        }
    }
    runs.sort();
    starts.sort();
    println!("drive: {done} pictures; a start took {:?}, a picture {:?} mostly", starts[starts.len() / 2], runs[runs.len() / 2]);
    assert_eq!(failures, expected, "WRONG: fewer failures than there should be");
    println!("drive: fine");
}
