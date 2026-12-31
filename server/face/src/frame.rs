//! How a spoke and bv-look talk: each JPEG picture after its length (u32, big-endian), one line of JSON for each.

use std::io::{self, Read};

use crate::people::Person;

/// Far above what a spoke sends. A damaged length must not make it set gigabytes aside.
const MOST: usize = 8 << 20;

/// The next picture as it came, or None when there are no more.
pub fn next(input: &mut impl Read) -> io::Result<Option<Vec<u8>>> {
    let mut length = [0; 4];
    match input.read_exact(&mut length) {
        Err(e) if e.kind() == io::ErrorKind::UnexpectedEof => return Ok(None),
        other => other?,
    }
    let length = u32::from_be_bytes(length) as usize;
    if length > MOST {
        return Err(io::Error::other("the picture is too large"));
    }
    let mut jpeg = vec![0; length];
    input.read_exact(&mut jpeg)?;
    Ok(Some(jpeg))
}

pub fn line(people: &[Person]) -> String {
    let each: Vec<_> = people.iter().map(|p| {
        let [x, y, w, h] = p.frame;
        format!(r#"{{"x":{x},"y":{y},"width":{w},"height":{h},"score":{}}}"#, p.score)
    }).collect();
    format!(r#"{{"people":[{}]}}"#, each.join(","))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn pictures_come_one_after_the_other() {
        let mut input = &[0, 0, 0, 2, 7, 8, 0, 0, 0, 0][..];
        assert_eq!(next(&mut input).unwrap(), Some(vec![7, 8]));
        assert_eq!(next(&mut input).unwrap(), Some(vec![]));
        assert_eq!(next(&mut input).unwrap(), None);
    }

    #[test]
    fn a_broken_length_or_picture_ends_it() {
        assert!(next(&mut &[0xff, 0xff, 0xff, 0xff, 1][..]).is_err()); // nothing that large is set aside
        assert!(next(&mut &[0, 0, 0, 9, 1][..]).is_err()); // cut off
    }

    #[test]
    fn each_picture_gets_one_line() {
        assert_eq!(line(&[]), r#"{"people":[]}"#);
        let one = Person { frame: [1.0, 2.0, 3.5, 4.0], score: 0.5 };
        assert_eq!(line(&[one]), r#"{"people":[{"x":1,"y":2,"width":3.5,"height":4,"score":0.5}]}"#);
    }
}
