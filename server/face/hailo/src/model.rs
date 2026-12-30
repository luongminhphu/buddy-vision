//! Reads a model that Hailo's compiler made (a HEF file): what the chip has to load, in which order, and which pictures
//! go in and which numbers come out.
//!
//! It takes models that fit the chip in one piece, which are the only ones that need no memory of ours while they run.
//! Everything else is refused with words that say why.

use std::ops::Range;

pub type Result<T> = std::result::Result<T, String>;

pub struct Model {
    pub(crate) file: Vec<u8>, // empty once the chip has all of it
    pub(crate) begin: Vec<Step>, // what loads the model
    pub(crate) run: Vec<Step>,   // what lets the pictures in
    pub(crate) loads: Vec<Load>, // one for each way in for what the chip loads
    pub(crate) layers: Vec<Layer>, // the outputs, then the inputs
    pub(crate) networks: u8,
}

/// One thing for the chip to do.
#[derive(Clone, PartialEq, Debug)]
pub(crate) enum Step {
    Pause, // nothing: it only keeps the steps before and after it apart
    StopUnit { unit: u8 },
    StartUnit { unit: u8, network: u8, address: u16, count: u32 },
    StartCluster { cluster: u8, setup: Vec<u8> },
    AwaitCluster(u8),
    AwaitModule(u8),
    Load { way: usize, pieces: Range<usize>, bytes: usize }, // which pieces of `loads[way]`, and how much they are
    LetIn(u8),
}

/// What the chip loads through one way in, piece by piece: places in the file.
#[derive(Default)]
pub(crate) struct Load {
    pub(crate) pieces: Vec<Range<usize>>,
}

/// A picture that goes in, or numbers that come out.
#[derive(Clone, Debug)]
pub struct Layer {
    pub name: String,
    pub into: bool, // the chip
    pub height: usize,
    pub width: usize,
    pub features: usize,
    pub stride: usize, // from one row of a feature to the next: the width, and what fills it up
    pub zero: f32,     // a number is (byte - zero) * scale
    pub scale: f32,
    pub order: Order,
    pub room: usize, // for features
    pub(crate) stream: u8,
    pub(crate) network: u8,
    pub(crate) core_bytes: u16, // in one piece, inside the chip
    pub(crate) core_pieces: u16,
    pub(crate) credit: u32, // what fits the chip's queue
}

/// How the bytes of a layer lie, always from the top row down.
#[derive(Clone, Copy, PartialEq, Debug)]
pub enum Order {
    Points, // the features of a point beside one another, as in a picture
    Rows,   // a row of the first feature, the same row of the next feature
    Other,
}

impl Layer {
    /// Of one picture, with what fills it up.
    pub fn size(&self) -> usize {
        (self.height * self.stride * self.room).next_multiple_of(8)
    }
}

const HEAD: usize = 44;

impl Model {
    pub fn read(file: Vec<u8>) -> Result<Model> {
        let word = |at: usize| file.get(at..at + 4).map(|b| u32::from_be_bytes(b.try_into().unwrap()) as usize).ok_or("the model is cut off");
        if word(0)? != 0x01484546 {
            return Err("this file is no model for a Hailo chip".into());
        }
        if word(4)? != 2 {
            return Err(format!("the model has format {}, and only format 2 is known", word(4)?));
        }
        let loads_at = HEAD.checked_add(word(8)?).filter(|&n| n <= file.len()).ok_or("the model is cut off")?;
        let all = Fields::of(&file[HEAD..loads_at]);
        let mut chip = 0;
        let mut padded = false;
        let mut apart = false; // networks have numbers
        let mut needs = vec![];
        let mut groups = vec![];
        for (n, v) in all {
            match (n, v?) {
                (1, Value::Bytes(b)) => chip = Fields::of(b).number(1)?,
                (2, Value::Bytes(b)) => groups.push(b),
                (5, Value::Bytes(b)) => needs.push((Fields::of(b).number(1)?, Fields::of(b).text(2)?)),
                (6, Value::Bytes(b)) => match Fields::of(b).number(1)? {
                    8 => apart = true,
                    11 => padded = true,
                    _ => {}
                },
                _ => {}
            }
        }
        if !matches!(chip, 0 | 1 | 3) {
            return Err("the model is for another chip than a Hailo-8".into());
        }
        // What this driver does, or what does not change what it has to do.
        const KNOWN: [u64; 14] = [0, 3, 12, 13, 14, 15, 16, 17, 21, 22, 23, 24, 26, 27];
        if let Some((_, name)) = needs.iter().find(|(n, _)| !KNOWN.contains(n)) {
            return Err(format!("the model needs something this driver does not do: {name}"));
        }
        if ![12, 26].iter().all(|n| needs.iter().any(|(m, _)| m == n)) || !padded {
            return Err("the model comes from a compiler that is too old".into());
        }
        let [group] = groups[..] else { return Err("the model holds several networks".into()) };
        let mut core = None;
        for (n, v) in Fields::of(group) {
            if let (8, Value::Bytes(op)) = (n, v?) {
                if let Some(c) = Fields::of(op).bytes(4)? {
                    if core.replace(c).is_some() {
                        return Err("the model holds several networks".into());
                    }
                }
            }
        }
        let core = core.unwrap_or(group); // older compilers put it there
        let (mut contexts, mut about, mut begins, mut parts) = (vec![], &[][..], &[][..], 0);
        let mut names = 0;
        for (n, v) in Fields::of(core) {
            match (n, v?) {
                (1, Value::Bytes(b)) => about = b,
                (2, Value::Bytes(b)) => begins = b,
                (3, Value::Bytes(b)) => contexts.push(b),
                (6, Value::Bytes(_)) => names += 1,
                (7, Value::Bytes(_)) => parts += 1,
                _ => {}
            }
        }
        if parts > 0 || names > 1 {
            return Err("the model holds several networks".into());
        }
        if Fields::of(about).number(3)? != 0 {
            return Err("the model has its pictures on their side".into());
        }
        let ways = Fields::of(about).number(5)? as usize;
        if ways == 0 || ways > 4 {
            return Err("the model loads itself in a way that is not known".into());
        }
        let [context] = contexts[..] else { return Err("the model is too large for the chip in one piece".into()) };
        let mut model = Model { file: vec![], begin: vec![], run: vec![], loads: (0..ways).map(|_| Load::default()).collect(), layers: vec![], networks: 1 };
        for (n, v) in Fields::of(begins) {
            if let (1, Value::Bytes(b)) = (n, v?) {
                let steps = steps(b, &mut model.loads, loads_at, file.len(), apart)?;
                model.begin.extend(steps);
            }
        }
        for (n, v) in Fields::of(context) {
            match (n, v?) {
                (2, Value::Bytes(b)) => {
                    let mut none = [];
                    let steps = steps(b, &mut none, loads_at, file.len(), apart)?;
                    model.run.extend(steps);
                }
                (3, Value::Bytes(b)) => {
                    for (n, v) in Fields::of(b) {
                        if let (2, Value::Bytes(b)) = (n, v?) {
                            model.layers.push(layer(b)?);
                        }
                    }
                }
                _ => {}
            }
        }
        model.layers.sort_by_key(|l| l.into); // the outputs first; those alike stay in order
        let into = model.layers.iter().filter(|l| l.into).count();
        if into != 1 || into == model.layers.len() || model.layers.len() - into > 15 {
            return Err("the model wants several pictures at once, or gives too many outputs or none".into());
        }
        for l in &model.layers {
            if model.layers.iter().filter(|m| m.into == l.into && m.stream == l.stream).count() > 1 {
                return Err("two inputs or outputs of the model have the same number".into());
            }
        }
        for steps in [&model.begin, &model.run] {
            let lets = steps.iter().filter(|s| matches!(s, Step::LetIn(_))).count();
            let first = steps.iter().position(|s| matches!(s, Step::LetIn(_)));
            if lets == 0 || !steps[first.unwrap()..][..lets.min(steps.len() - first.unwrap())].iter().all(|s| matches!(s, Step::LetIn(_))) {
                return Err("the model lets its pictures in at several moments".into());
            }
            for s in steps.iter() {
                if let Step::LetIn(stream) = s
                    && !model.layers.iter().any(|l| l.into && l.stream == *stream)
                {
                    return Err("the model waits for a picture that nothing sends".into());
                }
            }
        }
        if model.loads.iter().any(|l| l.pieces.is_empty()) {
            return Err("the model loads itself in a way that is not known".into());
        }
        model.file = file;
        Ok(model)
    }

    /// The pictures that go in, and the numbers that come out.
    pub fn layers(&self) -> &[Layer] {
        &self.layers
    }

    /// How many pages of what the chip loads through one way: each row of pieces begins a new one.
    pub(crate) fn pages(&self, way: usize, page: usize) -> usize {
        self.begin.iter().map(|s| if let Step::Load { way: w, bytes, .. } = s && *w == way { bytes.div_ceil(page) } else { 0 }).sum()
    }

    pub(crate) fn piece(&self, piece: &Range<usize>) -> &[u8] {
        &self.file[piece.clone()]
    }
}

/// One operation: its trigger, then what to do. What the chip loads in a row through one way becomes one step.
fn steps(operation: &[u8], loads: &mut [Load], loads_at: usize, end: usize, apart: bool) -> Result<Vec<Step>> {
    let mut steps = vec![];
    let mut triggered = false;
    let mut row: Vec<Step> = vec![]; // what is loaded now, one step for each way, the latest first
    for (n, v) in Fields::of(operation) {
        let Value::Bytes(b) = v? else { continue };
        if n == 1 {
            if Fields::of(b).bytes(3)?.is_none() {
                return Err("the model waits for something that is not known".into());
            }
            triggered = true;
            steps.push(Step::Pause);
        }
        if n != 2 {
            continue;
        }
        let mut step = None;
        for (kind, v) in Fields::of(b) {
            let Value::Bytes(b) = v? else { continue };
            let f = Fields::of(b);
            let unit = || -> Result<u8> {
                let (unit, cluster) = (f.number(1)?, f.number(2)?);
                if unit > 15 || cluster > 7 { Err("the model names a part that the chip does not have".into()) } else { Ok((cluster as u8) << 4 | unit as u8) }
            };
            if kind == 16 {
                let (offset, size, way) = (f.number(1)?, f.number(2)?, f.number(3)? as usize);
                let load = loads.get_mut(way).ok_or("the model loads itself in a way that is not known")?;
                let from = usize::try_from(offset).ok().and_then(|o| o.checked_add(loads_at)).ok_or("the model is cut off")?;
                let to = from.checked_add(size as usize).filter(|&t| t <= end).ok_or("the model is cut off")?;
                if size == 0 || size % 8 != 0 {
                    return Err("the model holds a piece of a wrong size".into());
                }
                load.pieces.push(from..to);
                let now = load.pieces.len();
                match row.iter_mut().find_map(|r| if let Step::Load { way: w, pieces, bytes } = r && *w == way { Some((pieces, bytes)) } else { None }) {
                    Some((pieces, bytes)) => (pieces.end, *bytes) = (now, *bytes + to - from),
                    None => row.insert(0, Step::Load { way, pieces: now - 1..now, bytes: to - from }),
                }
                continue;
            }
            step = Some(match kind {
                5 => {
                    let l3 = f.bytes(11)?.map(Fields::of);
                    let (cut, offset) = match l3 {
                        Some(l) if l.number(3)? != 0 => (l.number(1)?, l.number(2)?),
                        _ => (f.number(2)? & 0x7f, (f.number(2)? >> 7 & 0xfff) << 3),
                    };
                    let mut setup = vec![small(cut)?];
                    setup.extend(u16::try_from(offset).map_err(|_| "the model has a number that is too large")?.to_le_bytes());
                    setup.extend((f.number(3)? as u32).to_le_bytes());
                    setup.extend((f.number(6)? as u32).to_le_bytes());
                    setup.extend(f.number(4)?.to_le_bytes());
                    setup.extend(f.number(5)?.to_le_bytes());
                    for n in 7..11 {
                        setup.extend((f.number(n)? as u32).to_le_bytes());
                    }
                    Step::StartCluster { cluster: small(f.number(1)?)?, setup }
                }
                6 => Step::AwaitCluster(small(f.number(1)?)?),
                7 => Step::StopUnit { unit: unit()? },
                8 => Step::StartUnit {
                    unit: unit()?,
                    network: if apart { small(f.number(6)?)? } else { 0 },
                    address: u16::try_from(f.number(3)?).map_err(|_| "the model has a number that is too large")?,
                    count: u32::try_from(f.number(4)?).map_err(|_| "the model has a number that is too large")?,
                },
                9 => Step::Pause,
                10 => Step::LetIn(small(f.number(1)?)?),
                11 => Step::AwaitModule(small(f.number(1)?)?),
                _ => return Err(format!("the model asks for something this driver does not do: {kind}")),
            });
        }
        if let Some(step) = step {
            steps.append(&mut row);
            steps.push(step);
        }
    }
    steps.append(&mut row);
    if triggered { Ok(steps) } else { Err("the model has a step without a beginning".into()) }
}

fn layer(edge: &[u8]) -> Result<Layer> {
    let e = Fields::of(edge);
    if e.number(2)? != 0 || e.bytes(5)?.map_or(Ok(0), |c| Fields::of(c).number(3))? != 0 {
        return Err("the model has an input or output of a kind that is not known".into());
    }
    let info = Fields::of(e.bytes(3)?.ok_or("the model has an input or output without a description")?);
    let base = Fields::of(info.bytes(2)?.ok_or("the model has an input or output without a size")?);
    let numbers = Fields::of(info.bytes(3)?.unwrap_or(&[]));
    let into = e.number(1)? == 0;
    let few = |n: u32| base.number(n).and_then(|v| if v == 0 || v > 0xffff { Err("the model has an input or output of a strange size".to_string()) } else { Ok(v as usize) });
    let (height, width, features, stride, room) = (few(1)?, few(3)?, few(5)?, few(4)?, few(6)?);
    if few(12)? != 1 || few(2)? != height || room < features || stride < width || info.number(6)? != 0 || base.number(16)? != 0 {
        return Err("the model has an input or output of a kind that is not known".into());
    }
    let order = match base.number(7)? {
        0 | 2 => Order::Points,
        1 => Order::Rows,
        3 | 7 => Order::Other,
        n => return Err(format!("the model has an input or output of a kind that is not known: {n}")),
    };
    if height * stride * room > 16 << 20 {
        return Err("the model has an input or output that is too large".into());
    }
    Ok(Layer {
        name: info.text(1)?,
        into,
        height,
        width,
        features,
        stride,
        zero: numbers.real(1)?,
        scale: numbers.real(2)?,
        order,
        room,
        stream: small(base.number(8)?).ok().filter(|&s| s < 32).ok_or("the model has too many inputs or outputs")?,
        network: small(e.number(6)?)?,
        core_bytes: few(9)? as u16,
        core_pieces: few(10)? as u16,
        credit: base.number(15)? as u32,
    })
}

fn small(n: u64) -> Result<u8> {
    u8::try_from(n).map_err(|_| "the model has a number that is too large".into())
}

/// Goes through what a protocol buffer holds.
#[derive(Clone, Copy)]
struct Fields<'a> {
    rest: &'a [u8],
}

enum Value<'a> {
    Number(u64),
    Bytes(&'a [u8]),
}

impl<'a> Fields<'a> {
    fn of(rest: &'a [u8]) -> Fields<'a> {
        Fields { rest }
    }

    fn varint(&mut self) -> Option<u64> {
        let mut n = 0;
        for i in 0..10 {
            let (&b, rest) = self.rest.split_first()?;
            self.rest = rest;
            n |= u64::from(b & 0x7f) << (7 * i);
            if b < 0x80 {
                return Some(n);
            }
        }
        None
    }

    fn take(&mut self, n: usize) -> Option<&'a [u8]> {
        let (a, rest) = self.rest.split_at_checked(n)?;
        self.rest = rest;
        Some(a)
    }

    fn one(&mut self) -> Option<(u32, Value<'a>)> {
        let key = self.varint()?;
        let value = match key & 7 {
            0 => Value::Number(self.varint()?),
            1 => Value::Number(u64::from_le_bytes(self.take(8)?.try_into().unwrap())),
            2 => {
                let n = usize::try_from(self.varint()?).ok()?;
                Value::Bytes(self.take(n)?)
            }
            5 => Value::Number(u32::from_le_bytes(self.take(4)?.try_into().unwrap()).into()),
            _ => return None,
        };
        Some((u32::try_from(key >> 3).ok()?, value))
    }

    /// The last one counts, as protocol buffers want it.
    fn number(self, n: u32) -> Result<u64> {
        let mut found = 0;
        for (m, v) in self {
            if let (true, Value::Number(v)) = (m == n, v?) {
                found = v;
            }
        }
        Ok(found)
    }

    fn real(self, n: u32) -> Result<f32> {
        let r = f32::from_bits(self.number(n)? as u32);
        if r.is_finite() { Ok(r) } else { Err("the model has a number that is none".into()) }
    }

    fn bytes(self, n: u32) -> Result<Option<&'a [u8]>> {
        let mut found = None;
        for (m, v) in self {
            if let (true, Value::Bytes(v)) = (m == n, v?) {
                found = Some(v);
            }
        }
        Ok(found)
    }

    fn text(self, n: u32) -> Result<String> {
        Ok(String::from_utf8_lossy(self.bytes(n)?.unwrap_or(&[])).into_owned())
    }
}

impl<'a> Iterator for Fields<'a> {
    type Item = (u32, Result<Value<'a>>);

    fn next(&mut self) -> Option<Self::Item> {
        if self.rest.is_empty() {
            return None;
        }
        Some(self.one().map(|(n, v)| (n, Ok(v))).unwrap_or_else(|| {
            self.rest = &[];
            (0, Err("the model is damaged".into()))
        }))
    }
}
