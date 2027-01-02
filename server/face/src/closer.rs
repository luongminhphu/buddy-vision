//! Looks closer than the whole picture allows, and asks for a second opinion.
//!
//! The whole picture, shrunk to 416 px, loses who is far away or in the dark. So the pictures of an event get one more look,
//! at a window cut out at its own sharpness, where something moved or the whole look was faintly suspicious. Whoever either
//! look may have seen is looked at once more, mirrored and at another size, and told only if the two looks together say
//! more likely than not. A person keeps the score; a branch, an animal's leg or a hydrant mostly does not.

use image::{RgbImage, imageops};
use tract_onnx::prelude::*;

use crate::people::{self, FAINT, Finder, LEAST, MOST, Person, SIDE, overlap};

const SUSPICIOUS: f32 = 0.1; // worth a closer look
// Of the picture's height, for who the whole look is not sure of: passers-by far away are nobody's business.
const SMALLEST: f32 = 1.0 / 20.0;
const GREY: u32 = 160; // wide, to see what moved
const EVENTS: usize = 8; // remembered at once, as many as the server looks at

struct Grey {
    width: usize,
    height: usize,
    of: f32, // pixels of the picture in one of these
    light: Vec<u8>,
}

/// The events that are looked at in turns, the one of the latest picture last.
#[derive(Default)]
pub struct Watches(Vec<(u8, Watch)>);

impl Watches {
    /// The people in a picture. `tag` is the top byte of its length (see frame.rs): 0 for a picture for itself, else the
    /// event it belongs to, with the top bit on its first. Only a picture for itself may be `faint`.
    pub fn see(&mut self, finder: &mut dyn Finder, picture: &RgbImage, tag: u8, faint: bool) -> TractResult<Vec<Person>> {
        if tag == 0 {
            return people::find(finder, picture, faint);
        }
        let slot = tag & 0x7f;
        let mut watch = self.0.iter().position(|w| w.0 == slot).map(|i| self.0.remove(i).1).unwrap_or_default();
        if tag & 0x80 != 0 {
            watch = Watch::default();
        }
        let found = watch.see(finder, picture)?;
        if self.0.len() == EVENTS {
            self.0.remove(0);
        }
        self.0.push((slot, watch));
        Ok(found)
    }
}

/// What is remembered of one event: the picture before, and where was looked closely.
#[derive(Default)]
struct Watch {
    last: Option<Grey>,
    looked: Vec<[f32; 4]>,
}

impl Watch {
    /// The people in the next picture.
    fn see(&mut self, finder: &mut dyn Finder, picture: &RgbImage) -> TractResult<Vec<Person>> {
        let (w, h) = (picture.width() as f32, picture.height() as f32);
        if w < 16.0 || h < 16.0 {
            return Ok(vec![]);
        }
        let grey = grey(picture);
        let moving = self.last.as_ref().and_then(|last| moving(last, &grey));
        let mut sightings = people::all(finder, picture, SUSPICIOUS)?;
        let sure = sightings.iter().filter(|p| p.score >= LEAST).count(); // they come first
        if let Some([x, y, side, _]) = self.window(picture, &sightings, moving.as_deref().map(|m| (&grey, m))) {
            let cut = imageops::crop_imm(picture, x as u32, y as u32, side as u32, side as u32).to_image();
            for mut p in people::all(finder, &cut, FAINT)? {
                p.frame[0] += x;
                p.frame[1] += y;
                join(&mut sightings, sure, p);
            }
            self.looked.push([x, y, side, side]);
        }
        self.last = Some(grey);

        let mut order: Vec<(bool, Person)> = sightings.into_iter().enumerate().map(|(i, p)| (i < sure, p)).collect();
        order.retain(|(whole, p)| *whole || p.score >= FAINT && p.frame[3] >= h * SMALLEST);
        let size = |p: &Person| p.frame[2] * p.frame[3];
        order.sort_by(|a, b| b.0.cmp(&a.0).then(size(&b.1).total_cmp(&size(&a.1)))); // the whole look's first
        let mut seen = vec![];
        for (_, person) in order {
            if seen.len() == MOST {
                break;
            }
            if again(finder, picture, &person)? {
                seen.push(person);
            }
        }
        seen.sort_by(|a, b| size(b).total_cmp(&size(a)));
        Ok(seen)
    }

    /// Where to look closely: at what the whole look found faint, else where most moved. Places not looked at first.
    fn window(&self, picture: &RgbImage, sightings: &[Person], moving: Option<(&Grey, &[bool])>) -> Option<[f32; 4]> {
        let (w, h) = (picture.width() as f32, picture.height() as f32);
        // A small picture is enlarged, at most twice.
        let side = (w.max(h) / 3.0).clamp(SIDE as f32 / 2.0, SIDE as f32).floor();
        let around = |cx: f32, cy: f32| [(cx - side / 2.0).min(w - side).max(0.0).floor(), (cy - side / 2.0).min(h - side).max(0.0).floor(), side, side];
        let new = |x: f32, y: f32| !self.looked.iter().any(|l| (x - l[0]).abs() < side / 2.0 && (y - l[1]).abs() < side / 2.0);
        let suspicious = sightings
            .iter()
            .filter(|p| p.score < LEAST && p.frame[3] >= h * SMALLEST && p.frame[2].max(p.frame[3]) < side * 0.8)
            .map(|p| {
                let [x, y, pw, ph] = p.frame;
                let at = around(x + pw / 2.0, y + ph / 2.0);
                (p.score * if new(at[0], at[1]) { 1.0 } else { 0.25 }, at)
            })
            .max_by(|a, b| a.0.total_cmp(&b.0));
        if let Some((_, at)) = suspicious {
            return Some(at);
        }
        let (grey, moving) = moving?;
        let mut best: Option<(f32, [f32; 4])> = None;
        let steps = |most: f32| {
            let n = ((most - side).max(0.0) / (side / 4.0)).ceil() as usize;
            (0..=n).map(move |i| (i as f32 * (most - side).max(0.0) / n.max(1) as f32).floor())
        };
        for y in steps(h) {
            for x in steps(w) {
                let (mut count, mut sx, mut sy) = (0, 0.0, 0.0);
                for (i, _) in moving.iter().enumerate().filter(|m| *m.1) {
                    let (px, py) = (((i % grey.width) as f32 + 0.5) * grey.of, ((i / grey.width) as f32 + 0.5) * grey.of);
                    if (x..x + side).contains(&px) && (y..y + side).contains(&py) {
                        (count, sx, sy) = (count + 1, sx + px, sy + py);
                    }
                }
                let worth = count as f32 * if new(x, y) { 1.0 } else { 0.25 };
                if count >= 3 && best.is_none_or(|b| worth > b.0) {
                    best = Some((worth, around(sx / count as f32, sy / count as f32))); // what moved in the middle
                }
            }
        }
        best.map(|b| b.1)
    }
}

/// The second opinion: a cut around who was seen, mirrored, in which the find is a quarter as high (or wide) as the cut,
/// as far as there is picture. True if the two scores add up to 1, that is, their log-odds to nothing or more.
fn again(finder: &mut dyn Finder, picture: &RgbImage, person: &Person) -> TractResult<bool> {
    let [x, y, w, h] = person.frame;
    let (pw, ph) = (picture.width() as f32, picture.height() as f32);
    let side = (4.0 * w.max(h)).floor().max(16.0);
    let (cw, ch) = (side.min(pw), side.min(ph));
    let (left, top) = ((x + w / 2.0 - cw / 2.0).clamp(0.0, pw - cw).floor(), (y + h / 2.0 - ch / 2.0).clamp(0.0, ph - ch).floor());
    let cut = imageops::flip_horizontal(&imageops::crop_imm(picture, left as u32, top as u32, cw as u32, ch as u32).to_image());
    let there = [cw - (x - left) - w, y - top, w, h];
    Ok(people::all(finder, &cut, 1.0 - person.score)?.iter().any(|p| overlap(&p.frame, &there) > 0.3))
}

/// Adds what the window showed: the same person is kept once, as sure as the surer look. The first `sure` ones are what
/// the whole look is sure of, and stay as they are.
fn join(sightings: &mut Vec<Person>, sure: usize, new: Person) {
    let same = |a: &[f32; 4], b: &[f32; 4]| {
        let along = |i: usize| ((a[i] + a[i + 2]).min(b[i] + b[i + 2]) - a[i].max(b[i])).max(0.0);
        // Cut off by the window's edge, one frame lies within the other.
        overlap(a, b) >= 0.45 || along(0) * along(1) > 0.8 * (a[2] * a[3]).min(b[2] * b[3])
    };
    match sightings.iter().position(|s| same(&s.frame, &new.frame)) {
        None => sightings.push(new),
        Some(i) if i >= sure && sightings[i].score < new.score => sightings[i] = new,
        Some(_) => {}
    }
}

fn grey(picture: &RgbImage) -> Grey {
    let (w, h) = picture.dimensions();
    let height = (GREY * h / w).clamp(1, 4 * GREY);
    let small = imageops::thumbnail(picture, GREY, height);
    let light = small.pixels().map(|p| ((p[0] as u32 * 2 + p[1] as u32 * 5 + p[2] as u32) / 8) as u8).collect();
    Grey { width: GREY as usize, height: height as usize, of: w as f32 / GREY as f32, light }
}

/// Which parts changed, once the change of the whole light is taken off. None where nothing can be told: the camera
/// changed its size, or nearly all changed, as when it switches between day and night.
fn moving(last: &Grey, now: &Grey) -> Option<Vec<bool>> {
    if (last.width, last.height) != (now.width, now.height) {
        return None;
    }
    let middle = |mut v: Vec<i16>| {
        let at = v.len() / 2;
        *v.select_nth_unstable(at).1
    };
    let change: Vec<i16> = now.light.iter().zip(&last.light).map(|(&a, &b)| a as i16 - b as i16).collect();
    let all = middle(change.clone());
    let own: Vec<i16> = change.iter().map(|c| (c - all).abs()).collect();
    let least = (4 * middle(own.clone())).clamp(14, 48); // above the noise of a dark picture
    let moving: Vec<bool> = own.iter().map(|&c| c > least).collect();
    (moving.iter().filter(|&&m| m).count() * 2 < moving.len()).then_some(moving)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::people::Cell;

    /// Stands in for the model: somebody is where the picture is white, and it is as sure as the green says, the surer
    /// the larger it gets to see them.
    struct White {
        asked: Vec<(usize, usize)>, // the sizes it was asked about
        sharp: usize,               // rows it needs to be really sure
    }

    fn white() -> White {
        White { asked: vec![], sharp: 40 }
    }

    impl Finder for White {
        fn find(&mut self, small: &RgbImage, least: f32, tell: &mut dyn FnMut(Cell)) -> TractResult<()> {
            self.asked.push((small.width() as usize, small.height() as usize));
            let lit: Vec<(u32, u32, u8)> = small.enumerate_pixels().filter(|p| p.2[0] > 200).map(|(x, y, p)| (x, y, p[1])).collect();
            let Some(green) = lit.iter().map(|p| p.2).max() else { return Ok(()) };
            let (left, right) = (lit.iter().map(|p| p.0).min().unwrap(), lit.iter().map(|p| p.0).max().unwrap() + 1);
            let (top, bottom) = (lit.iter().map(|p| p.1).min().unwrap(), lit.iter().map(|p| p.1).max().unwrap() + 1);
            let score = if (bottom - top) as usize >= self.sharp { 0.9 } else { green as f32 / 255.0 };
            if score >= least {
                let (w, h) = ((right - left) as f32, (bottom - top) as f32);
                let frame = [(left as f32 + w / 2.0) / 8.0, (top as f32 + h / 2.0) / 8.0, (w / 8.0).ln(), (h / 8.0).ln()];
                tell(Cell { stride: 8, column: 0, row: 0, frame, score });
            }
            Ok(())
        }
    }

    fn picture(at: Option<[u32; 2]>, sure: f32) -> RgbImage {
        figure(at, 110, sure)
    }

    fn figure(at: Option<[u32; 2]>, tall: u32, sure: f32) -> RgbImage {
        let mut p = RgbImage::from_pixel(1920, 1080, image::Rgb([60, 0, 60])); // no green: nobody to White
        if let Some([x, y]) = at {
            for (px, py) in (x..x + 40).flat_map(|px| (y..y + tall).map(move |py| (px, py))) {
                p.put_pixel(px, py, image::Rgb([255, (sure * 255.0).ceil() as u8, 255]));
            }
        }
        p
    }

    #[test]
    fn who_is_far_is_found_close_where_something_moved() {
        let (mut watch, mut finder) = (Watch::default(), white());
        assert!(watch.see(&mut finder, &picture(None, 0.0)).unwrap().is_empty());
        assert_eq!(finder.asked, [(416, 234)]); // nothing moved, nothing suspicious: one look
        let seen = watch.see(&mut finder, &picture(Some([1500, 600]), 0.0)).unwrap();
        let [p] = &seen[..] else { panic!("{}", seen.len()) };
        assert_eq!(finder.asked[2], (416, 416), "{:?}", finder.asked);
        for (a, b) in p.frame.iter().zip([1500.0, 600.0, 40.0, 110.0]) {
            assert!((a - b).abs() < 2.0, "{:?}", p.frame);
        }
    }

    /// Sure as `first` in the whole look, and as `second` in the square cuts.
    struct Twice(f32, f32);

    impl Finder for Twice {
        fn find(&mut self, small: &RgbImage, least: f32, tell: &mut dyn FnMut(Cell)) -> TractResult<()> {
            let sure = if small.width() == small.height() { self.1 } else { self.0 };
            White { sharp: usize::MAX, ..white() }.find(small, 0.0, &mut |c| {
                if sure >= least {
                    tell(Cell { score: sure, ..c });
                }
            })
        }
    }

    #[test]
    fn who_is_told_the_two_looks_must_find_more_likely_than_not() {
        for (first, second, told) in [(0.9, 0.9, 1), (0.9, 0.05, 0), (0.6, 0.3, 0), (0.6, 0.45, 1), (0.3, 0.8, 1), (0.3, 0.4, 0)] {
            let seen = Watch::default().see(&mut Twice(first, second), &picture(Some([900, 500]), 0.5)).unwrap();
            assert_eq!(seen.len(), told, "{first} {second}");
        }
    }

    #[test]
    fn who_is_tiny_and_only_the_window_sees_is_nobody() {
        for (tall, told) in [(48, 0), (60, 1)] {
            // under and over a twentieth of 1080
            let (mut watch, mut finder) = (Watch::default(), white());
            watch.see(&mut finder, &picture(None, 0.0)).unwrap();
            assert_eq!(watch.see(&mut finder, &figure(Some([900, 500]), tall, 0.0)).unwrap().len(), told, "{tall}");
        }
    }

    /// Sure of somebody tiny in the whole look, and of nine larger ones only faintly.
    #[test]
    fn who_the_whole_look_is_sure_of_is_never_lost() {
        struct Crowd;
        impl Finder for Crowd {
            fn find(&mut self, small: &RgbImage, least: f32, tell: &mut dyn FnMut(Cell)) -> TractResult<()> {
                if small.width() == small.height() {
                    // the second look: in the middle, a quarter of the cut high
                    tell(Cell { stride: 8, column: 26, row: 26, frame: [0.0, 0.0, 6.5f32.ln(), 13f32.ln()], score: 0.9 });
                } else {
                    let mut at = |column, row, w: f32, h: f32, score: f32| {
                        if score >= least {
                            tell(Cell { stride: 32, column, row, frame: [0.5, 0.5, (w / 32.0).ln(), (h / 32.0).ln()], score });
                        }
                    };
                    at(0, 1, 3.0, 6.0, 0.6); // 28 pixels high of 1080: under a twentieth
                    (2..11).for_each(|c| at(c, 3, 10.0, 40.0, 0.3));
                }
                Ok(())
            }
        }
        let found = Watches::default().see(&mut Crowd, &picture(None, 0.0), 0x81, false).unwrap();
        assert!(found.len() == MOST && found.iter().any(|p| p.frame[3] < 1080.0 / 20.0), "{}", found.len());
    }

    #[test]
    fn each_event_has_its_own_memory_and_only_the_latest_are_kept() {
        let (mut watches, mut finder) = (Watches::default(), white());
        let empty = picture(None, 0.0);
        let moved = picture(Some([1500, 600]), 0.0); // found only by comparing with the picture before
        let mut see = |tag, p: &RgbImage| watches.see(&mut finder, p, tag, false).unwrap().len();
        assert_eq!((see(0x81, &empty), see(0x82, &empty), see(1, &moved)), (0, 0, 1)); // taken in turns
        assert_eq!(see(0x82, &moved), 0); // a new event knows nothing of before
        assert_eq!((see(2, &empty), see(2, &moved)), (0, 1));
        assert_eq!((see(0, &empty), see(0, &moved)), (0, 0)); // for itself
        assert_eq!(see(3, &moved), 0); // never heard of: as a first one
        assert_eq!(see(0x83, &empty), 0);
        (4..12).for_each(|slot| assert_eq!(see(0x80 | slot, &empty), 0));
        assert_eq!((see(3, &moved), see(11, &moved)), (0, 1)); // the oldest went
        assert_eq!(watches.0.len(), EVENTS);
    }

    #[test]
    fn the_whole_light_going_is_not_movement() {
        let grey = |light: Vec<u8>| Grey { width: 10, height: 10, of: 1.0, light };
        let mut after = vec![180; 100];
        after[55] = 20;
        let moved = moving(&grey(vec![90; 100]), &grey(after)).unwrap();
        assert_eq!(moved.iter().filter(|&&m| m).count(), 1);
        assert!(moving(&grey((0..100).collect()), &grey((0..100).rev().collect())).is_none()); // day turned to night
    }
}
