//! The whole driver against the stand-in for the chip, with everything that can go wrong.

use crate::bench::{Bench, answer};
use crate::fake::{self, Edge, Fault};
use crate::{Chip, Model, Result};
use std::rc::Rc;

fn bench() -> Rc<Bench> {
    Bench::new(Box::new(answer))
}

fn edges() -> Vec<Edge> {
    let mut all = vec![Edge { into: true, height: 416, width: 416, features: 3, zero: 0., scale: 1. }];
    for grid in [52, 26, 13] {
        all.extend([4, 1, 80].map(|features| Edge { into: false, height: grid, width: grid, features, zero: 3., scale: 0.01 }));
    }
    all
}

fn start(b: &Rc<Bench>) -> Result<Chip<Rc<Bench>>> {
    Chip::start(b.clone(), &fake::program(), Model::read(fake::model(&edges()))?)
}

fn once(chip: &mut Chip<Rc<Bench>>, seed: usize) -> Result<()> {
    let mut picture = vec![];
    let fill = |b: &mut [u8]| {
        b.iter_mut().enumerate().for_each(|(i, b)| *b = (i * i / 7 + seed) as u8);
        picture = b.to_vec();
    };
    let got = chip.run(fill, |out| out.iter().map(|o| o.to_vec()).collect::<Vec<_>>())?;
    assert!(got == answer(&picture, &got.iter().map(|o| o.len()).collect::<Vec<_>>()));
    Ok(())
}

#[test]
fn a_thousand_pictures() {
    for most in [128, 256, 512, 4096] {
        let b = bench();
        b.most.set(most);
        let mut chip = start(&b).unwrap_or_else(|e| panic!("{e}: {:?}", b.fake.borrow().wrong));
        // What the chip loaded is what the file holds.
        let model = Model::read(fake::model(&edges())).unwrap();
        for (way, load) in model.loads.iter().enumerate() {
            let whole: Vec<u8> = load.pieces.iter().flat_map(|p| model.piece(p).to_vec()).collect();
            assert!(!whole.is_empty() && whole == b.fake.borrow().loaded[way]);
        }
        for i in 0..250 {
            once(&mut chip, i).unwrap_or_else(|e| panic!("{e}: {:?}", b.fake.borrow().wrong));
        }
        assert_eq!((&b.fake.borrow().wrong, b.fake.borrow().pictures), (&None, 250));
    }
}

#[test]
fn every_fault_is_said_and_a_fresh_start_mends_it() {
    use Fault::*;
    let early = [Gone, Mute, Stillborn, Silent(0), Silent(33), Silent(37), Refuses(42), Refuses(33), Rambles(72), Closed, Shrill];
    let late = [Gone, Hangs, HangsLate, Breaks, Hot, Shrill];
    // All at once, because each of them waits for a second or more.
    std::thread::scope(|s| {
        for (fault, is_late) in early.iter().map(|&f| (f, false)).chain(late.iter().map(|&f| (f, true))) {
            s.spawn(move || {
                let b = bench();
                let set = |f| b.fake.borrow_mut().fault = f;
                let why = if is_late {
                    let mut chip = start(&b).unwrap();
                    once(&mut chip, 1).unwrap();
                    set(fault);
                    let why = once(&mut chip, 2).unwrap_err();
                    set(None);
                    assert_eq!(once(&mut chip, 3).unwrap_err(), why, "a broken chip is not asked again");
                    why
                } else {
                    if fault == Mute {
                        start(&b).unwrap(); // only one that ran before has to get ready again
                    }
                    set(fault);
                    start(&b).err().unwrap()
                };
                println!("{fault:?}: {why}");
                match fault {
                    Gone => assert_eq!(why, "the AI chip is gone"),
                    Hot => assert!(why.contains("hot")),
                    _ => assert!(why.contains("AI chip")),
                }
                set(None);
                let mut chip = start(&b).unwrap_or_else(|e| panic!("after {fault:?}: {e}: {:?}", b.fake.borrow().wrong));
                (0..3).for_each(|i| once(&mut chip, i).unwrap());
                assert_eq!(b.fake.borrow().wrong, Option::None, "{fault:?}");
            });
        }
    });
}

#[test]
fn rings_that_are_lost_cost_little() {
    let b = bench();
    b.fake.borrow_mut().fault = Fault::Shy;
    let since = std::time::Instant::now();
    let mut chip = start(&b).unwrap();
    (0..5).for_each(|i| once(&mut chip, i).unwrap());
    assert!(since.elapsed().as_millis() < 3000, "{:?}", since.elapsed());
}

#[test]
fn a_warning_stops_nothing() {
    let b = bench();
    let mut chip = start(&b).unwrap();
    b.fake.borrow_mut().fault = Fault::Warns;
    (0..5).for_each(|i| once(&mut chip, i).unwrap());
    assert_eq!(b.fake.borrow().page_of_news() & 0xffff, 0, "the news were not marked as read");
}

#[test]
fn too_little_memory_is_said() {
    let b = bench();
    b.room.set(1 << 20);
    assert_eq!(start(&b).err().unwrap(), "the AI chip has too little memory for the model");
}

#[test]
fn a_damaged_file_is_refused_or_harmless() {
    let (whole, program) = (fake::model(&edges()), fake::program());
    let head = whole.len() - 110_048; // before what is loaded
    let mut seed = 1u64;
    let mut dice = || {
        seed = seed.wrapping_mul(0x5851_f42d_4c95_7f2d).wrapping_add(0x1405_7b7e_f767_814f);
        (seed >> 33) as usize
    };
    let limits = crate::words::Limits { word: 8, most_pieces: 16384, most_bytes: 4096, wanted_bytes: 4096, out_queue: 16384, larger: true, credit: 2048 };
    let mut read = 0;
    for _ in 0..20_000 {
        let mut file = whole.clone();
        for _ in 0..1 + dice() % 3 {
            file[dice() % head] = dice() as u8;
        }
        if dice() % 4 == 0 {
            file.truncate(dice() % whole.len());
        }
        if let Ok(m) = Model::read(file) {
            read += 1;
            let place = crate::words::Place { page: 512, ..Default::default() };
            let _ = crate::words::introduce(&m, &limits, 512, &vec![place; m.loads.len()], &vec![place; m.layers.len()]);
        }
    }
    assert!(read > 100, "{read}");
    for n in (0..program.len()).step_by(997) {
        assert!(Chip::start(bench(), &program[..n], Model::read(whole.clone()).unwrap()).is_err());
    }
}
