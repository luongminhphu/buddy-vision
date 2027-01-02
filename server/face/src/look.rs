//! bv-look finds the people in pictures, and nothing else: no faces, no looks, no chip. A spoke that is cut off from the
//! hub runs it (see spoke/look.go). The model is inside the program, so the spoke fetches one signed file.
//!
//! Input and output: see frame.rs. A damaged picture has nobody in it.

use std::io::Write;

use tract_onnx::prelude::*;

mod closer;
mod frame;
#[allow(dead_code)] // the looks of people are for bv-face only
mod people;

/// YOLOX-Tiny, see the Dockerfile for where it comes from.
const MODEL: &[u8] = include_bytes!(env!("BV_YOLOX"));

fn main() -> TractResult<()> {
    let mut finder = people::ready(tract_onnx::onnx().model_for_read(&mut &MODEL[..])?, people::SIDE, people::SIDE)?;
    let (mut input, mut output) = (std::io::stdin().lock(), std::io::stdout().lock());
    let mut events = closer::Watches::default();
    while let Some((tag, jpeg)) = frame::next(&mut input)? {
        let picture = people::decode(jpeg).unwrap_or_default();
        writeln!(output, "{}", frame::line(&events.see(&mut finder, &picture, tag, false)?))?;
        output.flush()?;
    }
    Ok(())
}
