//! Finds the people in a picture, and turns the look of each, mostly clothes and build, into numbers that are alike for
//! the same person on the same day.
//!
//! bv-face and bv-look (look.rs) are both made from this.
//!
//! The models are YOLOX-Tiny (Apache 2.0) from Megvii and the ReID baseline of Tencent Youtu (Apache 2.0) in OpenCV Zoo.

use std::path::Path;
use std::sync::Arc;

use image::{RgbImage, imageops};
use tract_onnx::prelude::*;

pub type Model = Arc<TypedRunnableModel<TypedModel>>;

pub const SIDE: usize = 416; // what YOLOX looks at
pub const LOOK: (usize, usize) = (128, 256); // what the ReID model looks at
pub const MOST: usize = 8; // people in one picture
pub const LEAST: f32 = 0.5; // how sure it has to be
pub const FAINT: f32 = 0.2; // when somebody said that a person is there

pub struct Person {
    pub frame: [f32; 4], // left, top, width, height
    pub score: f32,
}

/// Something that finds people in a small picture: the processor, or a chip made for it.
pub trait Finder {
    /// Tells of everything that may be a person and of which it is as sure as `least`.
    fn find(&mut self, small: &RgbImage, least: f32, tell: &mut dyn FnMut(Cell)) -> TractResult<()>;
}

/// What the model says about one square of the picture: where from its corner somebody is, in squares, and how large, as
/// logarithms.
pub struct Cell {
    pub stride: usize,
    pub column: usize,
    pub row: usize,
    pub frame: [f32; 4],
    pub score: f32,
}

/// The people in a picture, from large to small.
pub fn find(finder: &mut dyn Finder, picture: &RgbImage, faint: bool) -> TractResult<Vec<Person>> {
    Ok(largest(all(finder, picture, if faint { FAINT } else { LEAST })?))
}

/// Everybody of whom the model is as sure as `least`, the surest first.
pub fn all(finder: &mut dyn Finder, picture: &RgbImage, least: f32) -> TractResult<Vec<Person>> {
    let (w, h) = picture.dimensions();
    if w < 16 || h < 16 {
        return Ok(vec![]);
    }
    let scale = SIDE as f32 / w.max(h) as f32;
    let (sw, sh) = (((w as f32 * scale) as u32).max(1), ((h as f32 * scale) as u32).max(1));
    let small = if scale < 1.0 { imageops::thumbnail(picture, sw, sh) } else { imageops::resize(picture, sw, sh, imageops::FilterType::Triangle) };
    let mut people = vec![];
    finder.find(&small, least, &mut |c| {
        let (x, y, s, r) = (c.column as f32, c.row as f32, c.stride as f32, c.frame);
        let (pw, ph) = (r[2].exp() * s, r[3].exp() * s);
        let (left, top) = (((r[0] + x) * s - pw / 2.0) / scale, ((r[1] + y) * s - ph / 2.0) / scale);
        let (right, bottom) = ((left + pw / scale).min(w as f32), (top + ph / scale).min(h as f32));
        let (left, top) = (left.max(0.0), top.max(0.0));
        if right - left >= 1.0 && bottom - top >= 1.0 {
            people.push(Person { frame: [left, top, right - left, bottom - top], score: c.score });
        }
    })?;
    Ok(apart(people))
}

/// The processor finds them.
impl Finder for Model {
    fn find(&mut self, small: &RgbImage, least: f32, tell: &mut dyn FnMut(Cell)) -> TractResult<()> {
        let blob = tract_ndarray::Array4::from_shape_fn((1, 3, SIDE, SIDE), |(_, c, y, x)| {
            small.get_pixel_checked(x as u32, y as u32).map_or(114.0, |p| p[2 - c] as f32) // blue comes first
        });
        let out = self.run(tvec!(Tensor::from(blob).into()))?;
        let mut rows = out[0].as_slice::<f32>()?.chunks_exact(85);
        for stride in [8, 16, 32] {
            let side = SIDE / stride;
            for (i, r) in rows.by_ref().take(side * side).enumerate() {
                let score = r[4] * r[5]; // something is there, and it is a person
                if score >= least {
                    tell(Cell { stride, column: i % side, row: i / side, frame: [r[0], r[1], r[2], r[3]], score });
                }
            }
        }
        Ok(())
    }
}

/// Leaves one frame for each person, the surest first.
fn apart(mut people: Vec<Person>) -> Vec<Person> {
    people.sort_by(|a, b| b.score.total_cmp(&a.score));
    let mut kept: Vec<Person> = vec![];
    for p in people {
        if kept.iter().all(|k| overlap(&k.frame, &p.frame) < 0.45) {
            kept.push(p);
        }
    }
    kept
}

/// The largest people first, no more than MOST.
fn largest(mut kept: Vec<Person>) -> Vec<Person> {
    kept.sort_by(|a, b| (b.frame[2] * b.frame[3]).total_cmp(&(a.frame[2] * a.frame[3])));
    kept.truncate(MOST);
    kept
}

/// The numbers of how one person looks, of length 1 together.
pub fn look(model: &Model, picture: &RgbImage, [x, y, w, h]: [f32; 4]) -> TractResult<Vec<f32>> {
    let cut = imageops::crop_imm(picture, x as u32, y as u32, (w as u32).max(1), (h as u32).max(1)).to_image();
    let small = imageops::resize(&cut, LOOK.0 as u32, LOOK.1 as u32, imageops::FilterType::Triangle);
    let blob = tract_ndarray::Array4::from_shape_fn((1, 3, LOOK.1, LOOK.0), |(_, c, y, x)| {
        (small.get_pixel(x as u32, y as u32)[c] as f32 / 255.0 - [0.485, 0.456, 0.406][c]) / [0.229, 0.224, 0.225][c]
    });
    let out = model.run(tvec!(Tensor::from(blob).into()))?;
    Ok(unit(out[0].as_slice::<f32>()?))
}

pub fn load(path: &Path, width: usize, height: usize) -> TractResult<Model> {
    ready(tract_onnx::onnx().model_for_path(path)?, width, height)
}

/// A model made ready for pictures of one size.
pub fn ready(model: InferenceModel, width: usize, height: usize) -> TractResult<Model> {
    model.with_input_fact(0, f32::fact([1, 3, height, width]).into())?.into_optimized()?.into_runnable().map(Arc::new)
}

pub fn decode(jpeg: Vec<u8>) -> image::ImageResult<RgbImage> {
    let mut reader = image::ImageReader::with_format(std::io::Cursor::new(jpeg), image::ImageFormat::Jpeg);
    let mut limits = image::Limits::default();
    (limits.max_image_width, limits.max_image_height) = (Some(8192), Some(8192)); // a small file can claim to be huge
    reader.limits(limits);
    Ok(reader.decode()?.into_rgb8())
}

pub fn overlap(a: &[f32; 4], b: &[f32; 4]) -> f32 {
    let along = |i: usize| ((a[i] + a[i + 2]).min(b[i] + b[i + 2]) - a[i].max(b[i])).max(0.0);
    let both = along(0) * along(1);
    both / (a[2] * a[3] + b[2] * b[3] - both)
}

pub fn unit(numbers: &[f32]) -> Vec<f32> {
    let length = numbers.iter().map(|n| n * n).sum::<f32>().sqrt().max(1e-6);
    numbers.iter().map(|n| n / length).collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn one_frame_for_each_person() {
        let p = |x: f32, w: f32, score: f32| Person { frame: [x, 0.0, w, 100.0], score };
        let kept = largest(apart(vec![p(0.0, 40.0, 0.6), p(4.0, 40.0, 0.9), p(200.0, 60.0, 0.7)]));
        assert_eq!(kept.iter().map(|p| p.frame[0]).collect::<Vec<_>>(), [200.0, 4.0]);
    }
}
