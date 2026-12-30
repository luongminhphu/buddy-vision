//! What to say to the chip's own program: single requests, and the lists of steps that load a model and run it.
//! How the words look is a fact of the maker's program, version 4.24; `gold` in the trials holds what the maker's own
//! library says for the same models.

use crate::model::{Layer, Model, Result, Step};

/// The numbers of the requests, and which of the chip's two processors hears them.
#[derive(Clone, Copy, PartialEq, Debug)]
#[repr(u32)]
pub(crate) enum Ask {
    Who = 0,
    Heading = 32,
    Steps = 33,
    Switch = 37,
    WhoRuns = 42,
    Forget = 71,
    Limits = 72,
}

impl Ask {
    pub(crate) fn of_the_runner(self) -> bool {
        self != Ask::Who
    }
}

/// What the chip says about itself.
#[derive(Clone, Copy, Debug)]
pub(crate) struct Limits {
    pub(crate) word: u32, // its queues take so many bytes at once
    pub(crate) most_pieces: u16,
    pub(crate) most_bytes: u16, // in one piece
    pub(crate) wanted_bytes: u16,
    pub(crate) out_queue: u32,
    pub(crate) larger: bool, // larger pieces save power
    pub(crate) credit: u32,
}

impl Limits {
    pub(crate) fn read(said: &[u8]) -> Result<Limits> {
        let b: &[u8; 19] = said.get(..19).and_then(|b| b.try_into().ok()).ok_or("the chip says too little about itself")?;
        let (n, h) = (|i: usize| u32::from_le_bytes(b[i..i + 4].try_into().unwrap()), |i: usize| u16::from_le_bytes([b[i], b[i + 1]]));
        let l = Limits { word: n(0), most_pieces: h(4), most_bytes: h(6), wanted_bytes: h(8), out_queue: n(10), larger: b[14] != 0, credit: n(15) };
        if l.word == 0 || l.most_pieces == 0 { Err("the chip says strange things about itself".into()) } else { Ok(l) }
    }
}

/// A list of descriptors, and what it moves.
#[derive(Clone, Copy, Debug, Default)]
pub(crate) struct Place {
    pub(crate) name: u64, // any, as long as no two are the same
    pub(crate) at: u64, // for the chip
    pub(crate) page: u16,
    pub(crate) count: u32,
    pub(crate) bytes: u32,
}

impl Place {
    fn write(&self, to: &mut Vec<u8>) {
        to.push(0); // a list of descriptors
        to.extend(self.name.to_le_bytes());
        to.extend(self.page.to_le_bytes());
        to.extend(self.count.to_le_bytes());
        to.extend(self.bytes.to_le_bytes());
    }
}

/// Channels 0 to 15 bring things to the chip, first what it loads and then the pictures; 16 to 31 take numbers away.
pub(crate) fn channels(model: &Model) -> Vec<u8> {
    let (mut into, mut out) = (model.loads.len() as u8, 16);
    model
        .layers
        .iter()
        .map(|l| {
            let next = if l.into { &mut into } else { &mut out };
            *next += 1;
            *next - 1
        })
        .collect()
}

/// A layer cut to pieces for the way between memory and the chip: how many bytes in each, and how many.
fn pieces(l: &Layer, page: u16, limits: &Limits) -> Result<(u16, u16)> {
    let whole = l.size() as u32;
    let credit = credit(l, limits);
    let room = credit.checked_sub(page.into()).filter(|&r| r > 0).ok_or("the chip's queue is too small")?;
    let mut bytes = ((l.stride * l.room) as u32).next_multiple_of(8);
    while bytes > 0 && !(bytes < room && whole % bytes == 0 && bytes <= credit.min(65535)) {
        bytes -= 8;
    }
    if bytes == 0 || bytes % limits.word != 0 {
        return Err("no way to cut the pictures for the chip".into());
    }
    let mut count = whole / bytes;
    if limits.larger {
        let most = u32::from(limits.wanted_bytes).max(bytes);
        let (least, end) = (whole.div_ceil(most) as u16 as u32, whole.min(limits.most_pieces.into()));
        let words = whole / limits.word;
        count = match (least..end).find(|&n| words % n == 0 && u32::from(limits.most_bytes) >= whole / n) {
            Some(n) => n,
            None if u32::from(limits.most_pieces) < whole => count,
            None => whole,
        };
        bytes = whole / count;
    }
    if !l.into && bytes.saturating_add(8 + u32::from(page)) > limits.out_queue {
        return Err("the pieces of an output are too large for the chip".into());
    }
    Ok((bytes as u16, u16::try_from(count).map_err(|_| "a picture has too many pieces for the chip")?))
}

fn credit(l: &Layer, limits: &Limits) -> u32 {
    if l.credit == 0 { limits.credit } else { l.credit }
}

/// The steps of the chip's program that this driver uses.
mod step {
    pub const LOAD: u8 = 0;
    pub const START_CLUSTER: u8 = 1;
    pub const LET_IN: u8 = 2;
    pub const START_UNIT: u8 = 3;
    pub const START_UNIT_AS_SAID: u8 = 4;
    pub const STOP_UNIT: u8 = 5;
    pub const CONNECT_INPUT: u8 = 6;
    pub const CONNECT_OUTPUT: u8 = 7;
    pub const AWAIT_CLUSTER: u8 = 17;
    pub const AWAIT_MODULE: u8 = 20;
    pub const AWAIT_SWITCH: u8 = 21;
    pub const OPEN_LOAD: u8 = 22;
    pub const CLOSE_LOAD: u8 = 23;
    pub const MANY: u8 = 24;
    pub const START_CREDIT: u8 = 29;
    pub const RESET_CREDIT: u8 = 30;
    pub const RESET_BUFFERS: u8 = 31;
    pub const OPEN_INPUT: u8 = 32;
    pub const OPEN_OUTPUT: u8 = 33;
    pub const CHANGE_UNIT: u8 = 36;
    pub const CHANGE_INPUT: u8 = 37;
    pub const RESUME: u8 = 39;
    pub const NONE: u8 = 255; // ours: it only keeps others apart
}

type Said = (u8, Vec<u8>);

/// What must not be cut apart: a step, or the beginning of several alike and then each of them.
type Whole = Vec<u8>;

/// Everything the chip has to hear to know a model, in the order in which it wants to hear it.
/// `loads` and `layers` are the lists of descriptors for those of the model.
pub(crate) fn introduce(model: &Model, limits: &Limits, most_page: u16, loads: &[Place], layers: &[Place]) -> Result<Vec<(Ask, Vec<u8>)>> {
    let channels = channels(model);
    let mut inputs = vec![]; // what each input needs again and again
    let (mut opened, mut connected, mut changed) = (vec![(step::RESET_CREDIT, vec![])], vec![], vec![]);
    for ((l, place), &channel) in model.layers.iter().zip(layers).zip(&channels) {
        let (bytes, count) = pieces(l, place.page, limits)?;
        let frame = u32::from(bytes) * u32::from(count);
        let mut open = vec![channel];
        place.write(&mut open);
        let mut connect = vec![channel, l.stream];
        if !l.into {
            connect.push(l.network);
        }
        for n in [l.core_bytes, l.core_pieces, bytes, count, 0] {
            connect.extend(n.to_le_bytes());
        }
        let real = l.height * l.stride * l.room;
        let filled = l.size() - real;
        connect.extend(if filled > 0 { real as u32 } else { 0 }.to_le_bytes());
        connect.extend((filled as u16).to_le_bytes());
        connect.push(1); // the compiler set up what fills the pictures up
        place.write(&mut connect);
        if l.into {
            open.extend([l.stream, l.network]);
            open.extend(bytes.to_le_bytes());
            open.extend(frame.to_le_bytes());
            connect.extend(credit(l, limits).to_le_bytes());
            changed.push((step::CHANGE_INPUT, vec![channel]));
            inputs.push((l.stream, l.network, channel, frame));
        }
        opened.push((if l.into { step::OPEN_INPUT } else { step::OPEN_OUTPUT }, open));
        connected.push((if l.into { step::CONNECT_INPUT } else { step::CONNECT_OUTPUT }, connect));
    }
    connected.extend(inputs.iter().map(|i| (step::RESUME, vec![i.2, 1])));

    let say = |steps: &[Step], said: &mut Vec<Said>| -> Result<()> {
        let mut let_in = 0;
        for s in steps {
            said.push(match s {
                Step::Pause => (step::NONE, vec![]),
                Step::StopUnit { unit } => (step::STOP_UNIT, vec![*unit]),
                Step::StartUnit { unit, network, address: 1, count: 2 } => (step::START_UNIT, vec![*unit, *network]),
                Step::StartUnit { unit, network, address, count } => {
                    let mut b = vec![*unit, *network];
                    b.extend(address.to_le_bytes());
                    b.extend(count.to_le_bytes());
                    (step::START_UNIT_AS_SAID, b)
                }
                Step::StartCluster { cluster, setup } => (step::START_CLUSTER, [&[*cluster], &setup[..]].concat()),
                Step::AwaitCluster(n) => (step::AWAIT_CLUSTER, vec![*n]),
                Step::AwaitModule(n) => (step::AWAIT_MODULE, vec![*n]),
                Step::Load { way, bytes, .. } => {
                    let n = u16::try_from(bytes.div_ceil(loads[*way].page.into())).map_err(|_| "the model loads too much at once")?;
                    let mut b = n.to_le_bytes().to_vec();
                    b.push(*way as u8);
                    (step::LOAD, b)
                }
                Step::LetIn(stream) => {
                    if let_in == 0 {
                        said.extend(connected.iter().cloned());
                    }
                    let_in += 1;
                    let &(_, network, channel, frame) = inputs.iter().find(|i| i.0 == *stream).ok_or("the model waits for a picture that nothing sends")?;
                    let mut b = vec![channel, *stream, network];
                    b.extend(frame.to_le_bytes());
                    b.extend([1, 0]); // credit in bytes, from a list of descriptors
                    said.push((step::LET_IN, b));
                    if let_in == steps.iter().filter(|s| matches!(s, Step::LetIn(_))).count() {
                        said.push((step::START_CREDIT, vec![]));
                    }
                    continue;
                }
            });
        }
        Ok(())
    };
    let mut batch: Vec<Said> = model
        .begin
        .iter()
        .filter_map(|s| {
            let Step::StartUnit { unit, network, count, .. } = s else { return None };
            Some((step::CHANGE_UNIT, [&[*unit, *network], &count.to_le_bytes()[..]].concat()))
        })
        .collect();
    batch.push((step::RESET_BUFFERS, vec![]));
    batch.extend(changed);
    batch.push((step::START_CREDIT, vec![]));
    let mut begin: Vec<Said> = vec![];
    for (i, place) in loads.iter().enumerate() {
        let mut b = vec![i as u8, i as u8];
        place.write(&mut b);
        begin.push((step::OPEN_LOAD, b));
    }
    say(&model.begin, &mut begin)?;
    begin.extend((0..loads.len() as u8).map(|i| (step::CLOSE_LOAD, vec![i, i])));
    let mut run = vec![];
    say(&model.run, &mut run)?;
    run.push((step::AWAIT_SWITCH, vec![]));

    let mut heading = vec![1, 0, 1, 0, 1, 0, model.networks]; // one part, which starts before it is all there, and may change its pace
    heading.extend(most_page.min(512).to_le_bytes());
    heading.extend([1, 0]); // one picture at a time
    heading.extend([0; 16]);
    heading.push(loads.len() as u8);
    heading.extend((0..4).map(|i| if i < loads.len() as u8 { i } else { 0 }));
    let mut all = vec![(Ask::Heading, heading)];
    let both = [loads, layers].concat();
    for (kind, places, steps) in [(3, layers, opened.iter().map(alone).collect()), (2, layers, together(batch)), (0, &both[..], together(begin)), (1, layers, together(run))] {
        all.extend(cut(kind, places, &steps));
    }
    Ok(all)
}

/// Steps of one kind in a row are said as one, as far as the chip knows how.
fn together(steps: Vec<Said>) -> Vec<Whole> {
    const KNOWN: [u8; 6] = [step::LOAD, step::START_CLUSTER, step::START_UNIT, step::START_UNIT_AS_SAID, step::STOP_UNIT, step::CHANGE_UNIT];
    let mut all = vec![];
    for same in steps.chunk_by(|a, b| a.0 == b.0) {
        for some in same.chunks(255) {
            if some.len() > 1 && KNOWN.contains(&some[0].0) {
                all.push(alone(&(step::MANY, vec![some.len() as u8, 0, some[0].0])));
                all.extend(some.iter().map(|s| s.1.clone()));
            } else {
                all.extend(some.iter().filter(|s| s.0 != step::NONE).map(alone));
            }
        }
    }
    all
}

fn alone((kind, b): &Said) -> Whole {
    [&[*kind, 0xff, 0xff, 0xff, 0xff], &b[..]].concat() // the chip writes the time in the middle
}

/// The most bytes in one request.
pub(crate) const MOST: usize = 1500;

/// A list of steps in as many requests as it takes.
fn cut(kind: u8, places: &[Place], steps: &[Whole]) -> Vec<(Ask, Vec<u8>)> {
    const HEAD: usize = 1 + 64 * 8 + 3 + 4;
    let mut chunks: Vec<Vec<u8>> = vec![vec![]];
    for one in steps {
        if chunks.last().unwrap().len() + one.len() > MOST - 4 - HEAD {
            chunks.push(vec![]);
        }
        chunks.last_mut().unwrap().extend(one);
    }
    let last = chunks.len() - 1;
    let all = chunks.iter().enumerate().map(|(i, chunk)| {
        let mut b = vec![places.len() as u8];
        for what in [|p: &Place| p.name, |p: &Place| p.at] {
            b.extend(places.iter().map(what).chain(std::iter::repeat(0)).take(32).flat_map(u64::to_le_bytes));
        }
        b.extend([(i == 0) as u8, (i == last) as u8, kind]);
        b.extend((chunk.len() as u32).to_le_bytes());
        b.extend(chunk);
        (Ask::Steps, b)
    });
    all.collect()
}

