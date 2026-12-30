//! Finds people with an AI chip where the machine has one, and with the processor where it has none, or while it fails.

use std::path::Path;
use std::sync::mpsc;
use std::time::{Duration, Instant};

use hailo::{Card, Machine, Order};
use image::RgbImage;
use tract_onnx::prelude::*;

use crate::people::{Cell, Finder, SIDE};

/// The same model, made ready for the chip by its maker: he trained it with red first, and gives the outputs one by one.
struct Chip<M: Machine> {
    chip: hailo::Chip<M>,
    outputs: [[usize; 3]; 3], // for each stride: the frames, whether something is there, and what
}

impl<M: Machine> Chip<M> {
    fn start(card: M, program: &[u8], model: Vec<u8>) -> hailo::Result<Chip<M>> {
        let model = hailo::Model::read(model)?;
        let fits = |l: &hailo::Layer, side: usize, features: usize| l.order == Order::Rows && [l.height, l.width, l.features] == [side, side, features];
        let layers = model.layers();
        let out = |side: usize, features: usize| layers.iter().position(|l| !l.into && fits(l, side, features)).ok_or("the model for the AI chip finds something else than people");
        let mut outputs = [[0; 3]; 3];
        for (o, stride) in outputs.iter_mut().zip([8, 16, 32]) {
            *o = [out(SIDE / stride, 4)?, out(SIDE / stride, 1)?, out(SIDE / stride, 80)?];
        }
        if !layers.iter().any(|l| l.into && fits(l, SIDE, 3)) {
            return Err("the model for the AI chip looks at pictures of another size".into());
        }
        Ok(Chip { chip: hailo::Chip::start(card, program, model)?, outputs })
    }
}

impl<M: Machine> Finder for Chip<M> {
    fn find(&mut self, small: &RgbImage, least: f32, tell: &mut dyn FnMut(Cell)) -> TractResult<()> {
        let layers = self.chip.model().layers().to_vec();
        let input = layers.iter().find(|l| l.into).unwrap();
        let fill = |to: &mut [u8]| {
            // A row of red, one of green, one of blue, and then the next row of the picture. Each is made beside and
            // brought at once: the chip's memory may be out of the caches, where every single byte takes its time.
            let (width, bytes) = (small.width() as usize, small.as_raw());
            let mut row = vec![114; input.stride];
            for (i, to) in to.chunks_exact_mut(input.stride).enumerate() {
                match bytes.get(i / 3 * width * 3..).filter(|b| !b.is_empty()) {
                    Some(from) => row.iter_mut().zip(from[i % 3..].iter().step_by(3)).take(width).for_each(|(to, from)| *to = *from),
                    None => row.fill(114),
                }
                to.copy_from_slice(&row);
            }
        };
        let outputs = self.outputs;
        let read = |out: &[&[u8]]| {
            for (which, stride) in outputs.iter().zip([8, 16, 32]) {
                let [frames, there, what] = which.map(|i| (&layers[i], out[i]));
                let sures = out[which[1]].to_vec(); // at once, as above
                let there = (there.0, &sures[..]);
                let number = |(l, b): (&hailo::Layer, &[u8]), feature: usize, row: usize, column: usize| (b[(row * l.room + feature) * l.stride + column] as f32 - l.zero) * l.scale;
                for row in 0..SIDE / stride {
                    for column in 0..SIDE / stride {
                        let sure = number(there, 0, row, column);
                        if sure < least {
                            continue; // nearly always
                        }
                        let score = sure * number(what, 0, row, column); // the first thing it knows is a person
                        if score >= least {
                            tell(Cell { stride, column, row, frame: std::array::from_fn(|i| number(frames, i, row, column)), score });
                        }
                    }
                }
            }
        };
        self.chip.run(fill, read).map_err(TractError::msg)
    }
}

type Load<'a> = Box<dyn Fn() -> TractResult<Box<dyn Finder>> + 'a>;
type Started = hailo::Result<Option<Box<dyn Finder>>>;
/// Begins to start the chip, and gives what waits so long to hear how that went. None: not yet.
type Start = Box<dyn FnMut() -> Box<dyn FnMut(Duration) -> Option<Started>>>;

/// The chip if it works, else the processor. Starting the chip takes a while, and one that is broken takes seconds; so
/// nobody waits for it longer than the processor needs to get ready, which finds the people until it is there.
pub struct Either<'a> {
    start: Start,
    chip: Option<Box<dyn Finder>>,
    starting: Option<Box<dyn FnMut(Duration) -> Option<Started>>>,
    seen: bool, // there is a chip, or was
    /// When to try the chip again, and how long to wait after that. None where there is no chip.
    again: Option<(Instant, Duration)>,
    wrong: Option<String>, // why the chip does not work
    load: Load<'a>,
    processor: Option<Box<dyn Finder>>,
}

const REST: Duration = Duration::from_secs(60);
const READY: Duration = Duration::from_secs(1); // about what the processor takes to load its model

impl<'a> Either<'a> {
    /// The maker's files are not part of this program: without them the processor does it.
    pub fn new(folder: &Path, load: Load<'a>) -> TractResult<Either<'a>> {
        let files = [folder.join("hailo8_fw.bin"), folder.join("yolox_tiny.hef")];
        let start = move || -> hailo::Result<Option<Chip<Card>>> {
            let [Ok(program), Ok(model)] = files.each_ref().map(std::fs::read) else { return Ok(None) };
            let Some(card) = Card::open()? else { return Ok(None) };
            Chip::start(card, &program, model).map(Some)
        };
        Either::with(
            Box::new(move || {
                let (tell, told) = mpsc::channel();
                let start = start.clone();
                std::thread::spawn(move || tell.send(start()));
                Box::new(move |wait| match told.recv_timeout(wait) {
                    Ok(how) => Some(how.map(|chip| chip.map(|c| Box::new(c) as Box<dyn Finder>))),
                    Err(mpsc::RecvTimeoutError::Timeout) => None,
                    Err(_) => Some(Err("the driver of the AI chip failed".into())),
                })
            }),
            load,
        )
    }

    fn with(start: Start, load: Load<'a>) -> TractResult<Either<'a>> {
        let mut e = Either { start, chip: None, starting: None, seen: false, again: Some((Instant::now(), REST)), wrong: None, load, processor: None };
        e.try_the_chip(READY);
        if e.chip.is_none() {
            e.processor = Some((e.load)()?); // a home without its models hears of it now
        }
        Ok(e)
    }

    fn try_the_chip(&mut self, wait: Duration) {
        if self.starting.is_none() && self.chip.is_none() && self.again.is_some_and(|(at, _)| Instant::now() >= at) {
            self.starting = Some((self.start)());
        }
        let Some(how) = self.starting.as_mut().and_then(|s| s(wait)) else { return };
        self.starting = None;
        let rest = self.again.map_or(REST, |a| a.1);
        match how {
            Ok(Some(chip)) => {
                (self.chip, self.seen, self.wrong) = (Some(chip), true, None);
                self.processor = None; // some 100 MB
                eprintln!("the AI chip finds the people");
            }
            Ok(None) if self.seen => self.failed("the AI chip is gone".into(), rest),
            Ok(None) => self.again = None,
            Err(why) => self.failed(why, rest),
        }
    }

    fn failed(&mut self, why: String, rest: Duration) {
        eprintln!("{why}; the processor finds the people, and the chip is tried again in {} minutes", rest.as_secs() / 60);
        self.seen = true;
        self.again = Some((Instant::now() + rest, (rest * 2).min(60 * REST)));
        self.wrong = Some(why);
    }

    /// How the chip does, for the server: works, failed with the reason, starting or none.
    pub fn state(&self) -> String {
        match &self.wrong {
            _ if self.chip.is_some() => r#"{"state":"works"}"#.into(),
            Some(why) => {
                let plain: String = why.chars().map(|c| if c.is_control() || c == '"' || c == '\\' { ' ' } else { c }).collect();
                format!(r#"{{"state":"failed","why":"{plain}"}}"#)
            }
            None if self.starting.is_some() => r#"{"state":"starting"}"#.into(),
            None => r#"{"state":"none"}"#.into(),
        }
    }

    /// Hears whether the chip is ready by now, also while there is no picture to look at.
    pub fn listen(&mut self) {
        if self.starting.is_some() {
            self.try_the_chip(Duration::ZERO);
        }
    }
}

impl Finder for Either<'_> {
    fn find(&mut self, small: &RgbImage, least: f32, tell: &mut dyn FnMut(Cell)) -> TractResult<()> {
        self.try_the_chip(Duration::ZERO);
        if let Some(chip) = &mut self.chip {
            match chip.find(small, least, tell) {
                Ok(()) => return Ok(()),
                Err(why) => {
                    self.chip = None; // closes it, so that the next start is a fresh one
                    let rest = self.again.map_or(REST, |(at, rest)| if at.elapsed() > rest { REST } else { rest }); // it did well for a while
                    self.failed(why.to_string(), rest);
                }
            }
        }
        if self.processor.is_none() {
            self.processor = Some((self.load)()?);
        }
        self.processor.as_mut().unwrap().find(small, least, tell)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::people;
    use hailo::bench::Bench;
    use hailo::fake::{self, Edge, Fault};
    use std::cell::Cell as Shared;
    use std::rc::Rc;

    /// As the maker's numbers are: features one after another in each row.
    fn put(to: &mut [u8], l: &hailo::Layer, [feature, row, column]: [usize; 3], n: f32) {
        to[(row * l.room + feature) * l.stride + column] = (n / l.scale + l.zero).round().clamp(0.0, 255.0) as u8;
    }

    fn model() -> Vec<u8> {
        let mut edges = vec![Edge { into: true, height: SIDE, width: SIDE, features: 3, zero: 0.0, scale: 1.0 }];
        for side in [13, 52, 26] {
            edges.extend([(1, 0.0, 1.0 / 255.0), (80, 0.0, 1.0 / 255.0), (4, 100.0, 0.03)].map(|(features, zero, scale)| Edge { into: false, height: side, width: side, features, zero, scale }));
        }
        fake::model(&edges)
    }

    #[test]
    fn a_chip_finds_somebody_and_the_processor_takes_over_when_it_fails() {
        let layers = hailo::Model::read(model()).unwrap().layers().to_vec();
        let bench = Bench::new(Box::new(move |picture, sizes| {
            // A picture of 832 x 416 is half as large to the model; below it is grey. Red comes first.
            let at = |row: usize, color: usize, column: usize| picture[(row * 3 + color) * SIDE + column];
            assert_eq!([at(0, 0, 0), at(207, 1, 415), at(207, 2, 3), at(208, 0, 0), at(415, 2, 415)], [200, 100, 50, 114, 114]);
            let mut out: Vec<Vec<u8>> = sizes.iter().map(|&n| vec![0; n]).collect();
            for (l, b) in layers.iter().zip(&mut out).filter(|(l, _)| l.height == 26) {
                match l.features {
                    1 => put(b, l, [0, 5, 7], 0.9),
                    80 => put(b, l, [0, 5, 7], 0.8),
                    _ => [0.5, 0.25, 0.6, 1.2].iter().enumerate().for_each(|(i, &n)| put(b, l, [i, 5, 7], n)),
                }
            }
            out
        }));
        struct Nobody(Rc<Shared<usize>>);
        impl Finder for Nobody {
            fn find(&mut self, _: &RgbImage, _: f32, _: &mut dyn FnMut(Cell)) -> TractResult<()> {
                self.0.set(self.0.get() + 1);
                Ok(())
            }
        }
        let asked = Rc::new(Shared::new(0));
        let (card, counted) = (bench.clone(), asked.clone());
        let mut finder = Either {
            start: Box::new(move || {
                let mut how = Some(Chip::start(card.clone(), &fake::program(), model()).map(|c| Some(Box::new(c) as Box<dyn Finder>)));
                Box::new(move |_| how.take())
            }),
            chip: None,
            starting: None,
            seen: false,
            again: Some((Instant::now(), REST)),
            wrong: None,
            load: Box::new(move || Ok(Box::new(Nobody(counted.clone())))),
            processor: None,
        };
        let picture = RgbImage::from_pixel(832, 416, image::Rgb([200, 100, 50]));
        for _ in 0..3 {
            let found = people::find(&mut finder, &picture, false).unwrap();
            let [p] = &found[..] else { panic!("{} people", found.len()) };
            let (w, h) = (0.6f32.exp() * 32.0, 1.2f32.exp() * 32.0);
            for (a, b) in p.frame.iter().zip([7.5 * 32.0 - w / 2.0, 5.25 * 32.0 - h / 2.0, w, h]) {
                assert!((a - b).abs() < 2.0, "{:?}", p.frame);
            }
            assert!((p.score - 0.72).abs() < 0.01);
        }
        assert_eq!((asked.get(), finder.state().as_str()), (0, r#"{"state":"works"}"#));
        bench.fake.borrow_mut().fault = Fault::Gone;
        assert!(people::find(&mut finder, &picture, false).unwrap().is_empty());
        let state = finder.state();
        assert!(state.starts_with(r#"{"state":"failed","why":"the AI chip"#), "{state}");
        bench.fake.borrow_mut().fault = Fault::None;
        assert!(people::find(&mut finder, &picture, false).unwrap().is_empty()); // not yet again
        assert_eq!((asked.get(), bench.fake.borrow().starts), (2, 1));
        finder.again = Some((Instant::now(), REST));
        assert_eq!(people::find(&mut finder, &picture, false).unwrap().len(), 1);
        assert_eq!((asked.get(), bench.fake.borrow().starts, &bench.fake.borrow().wrong), (2, 2, &None));
        assert_eq!(finder.state(), r#"{"state":"works"}"#);
    }

    /// The maker's file goes through the driver, the network that he made it from stands in for the chip, and the people
    /// are where the processor finds them with its own.
    #[test]
    #[ignore = "needs $HAILO, a folder with the maker's files, and a picture of people"]
    fn the_same_people_as_the_processor() {
        let at = |name: &str| std::path::PathBuf::from(std::env::var("HAILO").unwrap()).join(name);
        let hef = std::fs::read(at("yolox_tiny.hef")).unwrap();
        let layers = hailo::Model::read(hef.clone()).unwrap().layers().to_vec();
        let names = ["Conv_261", "Sigmoid_263", "Sigmoid_264", "Conv_282", "Sigmoid_284", "Sigmoid_285", "Conv_303", "Sigmoid_305", "Sigmoid_306"];
        let network = tract_onnx::onnx().model_for_path(at("yolox_tiny.onnx")).unwrap().with_output_names(names).unwrap();
        let network = network.with_input_fact(0, f32::fact([1, 3, SIDE, SIDE]).into()).unwrap().into_optimized().unwrap().into_runnable().unwrap();
        let bench = Bench::new(Box::new(move |picture, sizes| {
            let blob = tract_ndarray::Array4::from_shape_fn((1, 3, SIDE, SIDE), |(_, c, y, x)| {
                (picture[(y * 3 + c) * SIDE + x] as f32 - [123.675, 116.28, 103.53][c]) / [58.395, 57.12, 57.375][c]
            });
            let seen = network.run(tvec!(Tensor::from(blob).into())).unwrap();
            let mut out: Vec<Vec<u8>> = sizes.iter().map(|&n| vec![0; n]).collect();
            for (l, b) in layers.iter().filter(|l| !l.into).zip(&mut out) {
                let from = seen.iter().find(|t| t.shape() == [1, l.features, l.height, l.width]).unwrap().to_array_view::<f32>().unwrap();
                for ((_, feature, row, column), &n) in from.into_dimensionality::<tract_ndarray::Ix4>().unwrap().indexed_iter() {
                    put(b, l, [feature, row, column], n);
                }
            }
            out
        }));
        let program = std::fs::read(at("hailo8_fw.bin")).unwrap_or_else(|_| fake::program());
        bench.fake.borrow_mut().any_program = true;
        let mut chip = Chip::start(bench.clone(), &program, hef).unwrap_or_else(|e| panic!("{e}: {:?}", bench.fake.borrow().wrong));
        let mut processor = crate::load(&at("yolox.onnx"), SIDE, SIDE).unwrap();
        let picture = crate::decode(std::fs::read(at("people.jpg")).unwrap()).unwrap();
        let (a, b) = (people::find(&mut chip, &picture, false).unwrap(), people::find(&mut processor, &picture, false).unwrap());
        a.iter().zip(&b).for_each(|(a, b)| println!("{:?} {:.2}, {:?} {:.2}: {:.2}", a.frame, a.score, b.frame, b.score, crate::overlap(&a.frame, &b.frame)));
        assert!(!a.is_empty() && a.len() == b.len() && a.iter().zip(&b).all(|(a, b)| crate::overlap(&a.frame, &b.frame) > 0.75));
        assert_eq!(bench.fake.borrow().wrong, None);
    }
}
