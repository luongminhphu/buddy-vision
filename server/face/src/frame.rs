//! How pictures come to bv-look, and to bv-face after what it wants of them: each JPEG after its length (u32, big-endian),
//! one line of JSON for each from bv-look. A picture is far below 16 MiB, so the top byte of the length is free for the
//! event that it belongs to (see closer.rs); 0 is a picture for itself, which is all that an older spoke sends.

use std::io::{self, Read};

use crate::people::Person;

/// Above the largest picture that is taken from a camera. A damaged length must not make it set much aside.
const MOST: usize = 10 << 20;

/// The top byte and the next picture as it came, or None when there are no more.
pub fn next(input: &mut impl Read) -> io::Result<Option<(u8, Vec<u8>)>> {
    let mut length = [0; 4];
    match input.read_exact(&mut length) {
        Err(e) if e.kind() == io::ErrorKind::UnexpectedEof => return Ok(None),
        other => other?,
    }
    let tag = length[0];
    let length = (u32::from_be_bytes(length) & 0xff_ffff) as usize;
    if length > MOST {
        return Err(io::Error::other("the picture is too large"));
    }
    let mut jpeg = vec![0; length];
    input.read_exact(&mut jpeg)?;
    Ok(Some((tag, jpeg)))
}

pub fn line(people: &[Person]) -> String {
    let each: Vec<_> = people.iter().map(|p| {
        let [x, y, w, h] = p.frame;
        format!(r#"{{"x":{x},"y":{y},"width":{w},"height":{h},"score":{}}}"#, p.score)
    }).collect();
    // "slots" tells a spoke that the top byte is understood: an older bv-look takes it for a part of the length and ends.
    format!(r#"{{"people":[{}],"slots":true}}"#, each.join(","))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn pictures_come_one_after_the_other() {
        let mut input = &[0x83, 0, 0, 2, 7, 8, 0, 0, 0, 0][..];
        assert_eq!(next(&mut input).unwrap(), Some((0x83, vec![7, 8])));
        assert_eq!(next(&mut input).unwrap(), Some((0, vec![])));
        assert_eq!(next(&mut input).unwrap(), None);
    }

    #[test]
    fn a_broken_length_or_picture_ends_it() {
        assert!(next(&mut &[0xff, 0xff, 0xff, 0xff, 1][..]).is_err()); // nothing that large is set aside
        assert!(next(&mut &[0, 0, 0, 9, 1][..]).is_err()); // cut off
    }

    #[test]
    fn each_picture_gets_one_line() {
        assert_eq!(line(&[]), r#"{"people":[],"slots":true}"#);
        let one = Person { frame: [1.0, 2.0, 3.5, 4.0], score: 0.5 };
        assert_eq!(line(&[one]), r#"{"people":[{"x":1,"y":2,"width":3.5,"height":4,"score":0.5}],"slots":true}"#);
    }
}
