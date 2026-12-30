//! Finds the faces in pictures and turns each into 128 numbers that are alike for the same person.
//! Nothing is kept, and nothing leaves the machine: the server decides whom to compare with.
//!
//! Arguments: the folder with the models. Input: JPEG pictures, each after its length (u32, big-endian).
//! Output: one line of JSON for each picture, a list of faces from large to small.
//!
//! With "people" as the second argument it finds people instead (see people.rs). Each length then follows a byte: 1 to
//! read the faces too, plus 2 to tell about people it is hardly sure of. Each line is {"people": [...], "faces": [...],
//! "chip": {...}}, where the last says how the AI chip does (see chip.rs). A third argument is the folder with the files that
//! the chip's maker gives; without it they are looked for beside the models.
//!
//! The models are YuNet (MIT) and SFace (Apache 2.0) from OpenCV Zoo, and are used the way OpenCV does.

use std::io::{Read, Write};
use std::path::Path;
use std::sync::Arc;

use image::{RgbImage, imageops};
use tract_onnx::prelude::*;

mod chip;
mod people;

type Model = Arc<TypedRunnableModel<TypedModel>>;

const SIDE: usize = 640; // what YuNet looks at
const HEAD: usize = 320; // of that for the upper part of one person, so that it sees four at once
const FACE: usize = 112; // what SFace looks at
const MOST: usize = 10; // faces in one picture

/// Where SFace expects the eyes, the nose and the corners of the mouth.
const STANDARD: [[f32; 2]; 5] =
    [[38.2946, 51.6963], [73.5318, 51.5014], [56.0252, 71.7366], [41.5493, 92.3655], [70.7299, 92.2041]];

struct Face {
    frame: [f32; 4], // left, top, width, height
    marks: [[f32; 2]; 5],
    score: f32,
}

fn main() -> TractResult<()> {
    let folder = std::env::args_os().nth(1).unwrap_or_default();
    let at = |name: &str, width, height| load(&Path::new(&folder).join(name), width, height);
    let faces = || TractResult::Ok((at("yunet.onnx", SIDE, SIDE)?, at("sface.onnx", FACE, FACE)?));
    let (mut input, mut output) = (std::io::stdin().lock(), std::io::stdout().lock());
    if std::env::args_os().nth(2).is_some_and(|a| a == "people") {
        let of_the_maker = std::env::args_os().nth(3).unwrap_or(folder.clone());
        let mut finder = chip::Either::new(Path::new(&of_the_maker), Box::new(|| Ok(Box::new(at("yolox.onnx", people::SIDE, people::SIDE)?))))?;
        let looker = at("person.onnx", people::LOOK.0, people::LOOK.1)?;
        let mut readers = None; // most homes start without a face to compare with
        let mut wants = [0];
        while input.read_exact(&mut wants).is_ok() {
            let Some(picture) = next(&mut input)? else { break };
            let mut list = Vec::new();
            let mut heads = Vec::new();
            for p in people::find(&mut finder, &picture, wants[0] & 2 != 0)? {
                heads.push(head(p.frame));
                let look = people::look(&looker, &picture, p.frame)?;
                let [x, y, w, h] = p.frame;
                list.push(format!(r#"{{"x":{x},"y":{y},"width":{w},"height":{h},"score":{},"look":{look:?}}}"#, p.score));
            }
            let mut seen = String::new();
            if wants[0] & 1 != 0 && !list.is_empty() {
                if readers.is_none() {
                    readers = Some(faces()?);
                }
                let (finder, reader) = readers.as_ref().unwrap();
                // In a whole picture from a camera a face is too small once YuNet has shrunk it.
                seen = numbers_of(reader, &picture, find(finder, HEAD, &picture, &heads)?)?;
            }
            finder.listen();
            writeln!(output, r#"{{"people":[{}],"faces":[{seen}],"chip":{}}}"#, list.join(","), finder.state())?;
            output.flush()?;
        }
        return Ok(());
    }
    let (finder, reader) = faces()?;
    while let Some(picture) = next(&mut input)? {
        let whole = [0.0, 0.0, picture.width() as f32, picture.height() as f32];
        writeln!(output, "[{}]", numbers_of(&reader, &picture, find(&finder, SIDE, &picture, &[whole])?)?)?;
        output.flush()?;
    }
    Ok(())
}

/// The next picture, or None when there are no more. One that can't be read is empty, so nobody is in it.
fn next(input: &mut impl Read) -> TractResult<Option<RgbImage>> {
    let mut length = [0; 4];
    if input.read_exact(&mut length).is_err() {
        return Ok(None);
    }
    let mut jpeg = vec![0; u32::from_be_bytes(length) as usize];
    input.read_exact(&mut jpeg)?;
    Ok(Some(decode(jpeg).unwrap_or_default()))
}

/// Where the head of somebody is, with room for a bow and for a frame that is a little off.
fn head([x, y, w, h]: [f32; 4]) -> [f32; 4] {
    [x - w * 0.15, y - h * 0.05, w * 1.3, (h * 0.5).max(w)]
}

fn numbers_of(reader: &Model, picture: &RgbImage, mut faces: Vec<Face>) -> TractResult<String> {
    faces.sort_by(|a, b| (b.frame[2] * b.frame[3]).total_cmp(&(a.frame[2] * a.frame[3])));
    let mut line = Vec::new();
    for f in faces.into_iter().take(MOST) {
        let numbers = read(reader, picture, &f)?;
        let [x, y, w, h] = f.frame;
        line.push(format!(r#"{{"x":{x},"y":{y},"width":{w},"height":{h},"score":{},"turned":{},"numbers":{numbers:?}}}"#, f.score, turned(&f.marks)));
    }
    Ok(line.join(","))
}

fn decode(jpeg: Vec<u8>) -> image::ImageResult<RgbImage> {
    let mut reader = image::ImageReader::with_format(std::io::Cursor::new(jpeg), image::ImageFormat::Jpeg);
    let mut limits = image::Limits::default();
    (limits.max_image_width, limits.max_image_height) = (Some(8192), Some(8192)); // a small file can claim to be huge
    reader.limits(limits);
    Ok(reader.decode()?.into_rgb8())
}

fn load(path: &Path, width: usize, height: usize) -> TractResult<Model> {
    tract_onnx::onnx().model_for_path(path)?.with_input_fact(0, f32::fact([1, 3, height, width]).into())?.into_optimized()?.into_runnable().map(Arc::new)
}

/// The faces in some parts of a picture. The model sees each part as large as side, next to each other.
fn find(model: &Model, side: usize, picture: &RgbImage, parts: &[[f32; 4]]) -> TractResult<Vec<Face>> {
    let across = SIDE / side;
    let mut faces: Vec<Face> = vec![];
    for some in parts.chunks(across * across) {
        let tiles: Vec<_> = some.iter().map(|part| tile(picture, *part, side)).collect();
        let blob = tract_ndarray::Array4::from_shape_fn((1, 3, SIDE, SIDE), |(_, c, y, x)| {
            let seen = tiles.get(y / side * across + x / side).and_then(|(small, ..)| small.get_pixel_checked((x % side) as u32, (y % side) as u32));
            seen.map_or(0.0, |p| p[2 - c] as f32) // blue comes first
        });
        let out = model.run(tvec!(Tensor::from(blob).into()))?;
        for (k, stride) in [8, 16, 32].into_iter().enumerate() {
            let part = |i: usize| out[i * 3 + k].as_slice::<f32>();
            let (class, object, frame, marks) = (part(0)?, part(1)?, part(2)?, part(3)?);
            let (columns, s) = (SIDE / stride, stride as f32);
            for i in 0..columns * columns {
                let score = (class[i].clamp(0.0, 1.0) * object[i].clamp(0.0, 1.0)).sqrt();
                let (column, row) = (i % columns * stride / side, i / columns * stride / side);
                let Some((_, left, top, scale)) = tiles.get(row * across + column).filter(|_| score >= 0.8) else { continue };
                let (x, y) = ((i % columns) as f32, (i / columns) as f32);
                let b = &frame[i * 4..][..4];
                let (fw, fh) = (b[2].exp() * s, b[3].exp() * s);
                let at = |u: f32, v: f32| [(u - (column * side) as f32) / scale + left, (v - (row * side) as f32) / scale + top];
                let [fx, fy] = at((x + b[0]) * s - fw / 2.0, (y + b[1]) * s - fh / 2.0);
                faces.push(Face {
                    frame: [fx, fy, fw / scale, fh / scale],
                    marks: std::array::from_fn(|n| at((marks[i * 10 + n * 2] + x) * s, (marks[i * 10 + n * 2 + 1] + y) * s)),
                    score,
                });
            }
        }
    }
    faces.sort_by(|a, b| b.score.total_cmp(&a.score));
    let mut kept: Vec<Face> = vec![];
    for f in faces {
        if kept.iter().all(|k| overlap(&k.frame, &f.frame) < 0.3) {
            kept.push(f);
        }
    }
    Ok(kept)
}

/// A part of a picture, at most as large as side; where it starts, and how much smaller it became.
fn tile(picture: &RgbImage, [x, y, w, h]: [f32; 4], side: usize) -> (RgbImage, f32, f32, f32) {
    let edge = |v: f32, most: u32| (v.max(0.0) as u32).min(most);
    let (left, top) = (edge(x, picture.width()), edge(y, picture.height()));
    let (w, h) = (edge(x + w, picture.width()) - left, edge(y + h, picture.height()) - top);
    if w < 16 || h < 16 {
        return (RgbImage::default(), 0.0, 0.0, 1.0);
    }
    let scale = (side as f32 / w.max(h) as f32).min(1.0);
    let small = |v: u32| ((v as f32 * scale) as u32).max(1);
    (imageops::thumbnail(&*imageops::crop_imm(picture, left, top, w, h), small(w), small(h)), left as f32, top as f32, scale)
}

fn overlap(a: &[f32; 4], b: &[f32; 4]) -> f32 {
    let along = |i: usize| ((a[i] + a[i + 2]).min(b[i] + b[i + 2]) - a[i].max(b[i])).max(0.0);
    let both = along(0) * along(1);
    both / (a[2] * a[3] + b[2] * b[3] - both)
}

/// How far a face is turned to the side: 0 looks straight, 1 has the nose above an eye.
fn turned(m: &[[f32; 2]; 5]) -> f32 {
    let (half, middle) = ((m[1][0] - m[0][0]).abs() / 2.0, (m[0][0] + m[1][0]) / 2.0);
    ((m[2][0] - middle).abs() / half.max(1.0)).min(9.0)
}

/// The turn, size and shift that bring the standard points to these: a, b, x, y in (ax - by + x, bx + ay + y).
fn placed(marks: &[[f32; 2]; 5]) -> [f32; 4] {
    let mean = |p: &[[f32; 2]; 5], i: usize| p.iter().map(|q| q[i]).sum::<f32>() / 5.0;
    let (sx, sy, mx, my) = (mean(&STANDARD, 0), mean(&STANDARD, 1), mean(marks, 0), mean(marks, 1));
    let (mut a, mut b, mut size) = (0.0, 0.0, 0.0);
    for (s, m) in STANDARD.iter().zip(marks) {
        let (x, y, u, v) = (s[0] - sx, s[1] - sy, m[0] - mx, m[1] - my);
        a += x * u + y * v;
        b += x * v - y * u;
        size += x * x + y * y;
    }
    (a, b) = (a / size, b / size);
    [a, b, mx - a * sx + b * sy, my - b * sx - a * sy]
}

/// The numbers of one face, of length 1 together.
fn read(model: &Model, picture: &RgbImage, face: &Face) -> TractResult<Vec<f32>> {
    let [a, b, dx, dy] = placed(&face.marks);
    let fine = (a.hypot(b).ceil() as usize).clamp(1, 8); // a large face is averaged, not skipped through
    let mut blob = tract_ndarray::Array4::<f32>::zeros((1, 3, FACE, FACE));
    for y in 0..FACE {
        for x in 0..FACE {
            let mut sum = [0.0; 3];
            for part in 0..fine * fine {
                let inside = |i: usize| (i as f32 + 0.5) / fine as f32 - 0.5;
                let (u, v) = (x as f32 + inside(part % fine), y as f32 + inside(part / fine));
                let color = between(picture, a * u - b * v + dx, b * u + a * v + dy);
                (0..3).for_each(|c| sum[c] += color[c]);
            }
            (0..3).for_each(|c| blob[[0, c, y, x]] = sum[c] / (fine * fine) as f32);
        }
    }
    let out = model.run(tvec!(Tensor::from(blob).into()))?;
    Ok(unit(out[0].as_slice::<f32>()?))
}

fn unit(numbers: &[f32]) -> Vec<f32> {
    let length = numbers.iter().map(|n| n * n).sum::<f32>().sqrt().max(1e-6);
    numbers.iter().map(|n| n / length).collect()
}

/// The colour between four pixels; black outside.
fn between(picture: &RgbImage, x: f32, y: f32) -> [f32; 3] {
    let (left, top) = (x.floor(), y.floor());
    let mut color = [0.0; 3];
    for (px, wx) in [(left, 1.0 - x + left), (left + 1.0, x - left)] {
        for (py, wy) in [(top, 1.0 - y + top), (top + 1.0, y - top)] {
            if px >= 0.0 && py >= 0.0 && let Some(p) = picture.get_pixel_checked(px as u32, py as u32) {
                (0..3).for_each(|c| color[c] += p[c] as f32 * wx * wy);
            }
        }
    }
    color
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_face_is_placed_where_it_was() {
        // Turned a quarter, three times as large and moved.
        let marks = STANDARD.map(|[x, y]| [-3.0 * y + 700.0, 3.0 * x + 50.0]);
        let [a, b, dx, dy] = placed(&marks);
        for (s, m) in STANDARD.iter().zip(&marks) {
            assert!((a * s[0] - b * s[1] + dx - m[0]).abs() < 0.01 && (b * s[0] + a * s[1] + dy - m[1]).abs() < 0.01);
        }
    }

    #[test]
    fn a_part_of_a_picture_knows_its_place() {
        let picture = RgbImage::new(1000, 800);
        let (small, left, top, scale) = tile(&picture, [-10.0, 300.0, 650.0, 640.0], 320);
        assert_eq!((small.width(), small.height(), left, top, scale), (320, 250, 0.0, 300.0, 0.5));
        assert_eq!(tile(&picture, [995.0, 0.0, 50.0, 50.0], 320).0.width(), 0);
    }

    #[test]
    fn a_nose_tells_the_side() {
        assert!(turned(&STANDARD) < 0.05);
        let mut side = STANDARD;
        side[2][0] = side[1][0];
        assert!(turned(&side) > 0.95);
    }

    #[test]
    fn what_is_no_picture_is_refused() {
        assert!(decode(b"no".to_vec()).is_err());
    }
}
