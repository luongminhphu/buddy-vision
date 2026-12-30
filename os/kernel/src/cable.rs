//! The network card and the network library (../net) meet the rest of the kernel here: it is looked after on the way
//! through the kernel, and what became possible is told to those who wait.
#[cfg(feature = "emulated")]
use crate::virtio;
use crate::{KOFF, cpu, genet, memory, program::Cell, random, say, since_start, sockets, tree::Machine};
use net::{BLOCK, Coming, Going, Home, NOWHERE, Net, SOCKETS};

/// After so long in one visit the network goes on in the next one, a little later, so that programs run in between.
const ENOUGH: u64 = 100_000;
const PAUSE: u64 = 30_000;

pub struct Here {
    room: core::slice::ChunksExactMut<'static, u8>,
}

impl Home for Here {
    fn now(&self) -> u64 {
        since_start()
    }

    fn enough(&self) -> bool {
        cpu::visited() > ENOUGH
    }

    fn luck(&mut self) -> u64 {
        let mut b = [0; 8];
        random::fill(&mut b);
        u64::from_le_bytes(b)
    }

    fn list<T>(&mut self, size: usize, make: impl FnMut(usize) -> T) -> &'static mut [T] {
        memory::list(size, make)
    }

    fn block(&mut self) -> Option<&'static mut [u8]> {
        self.room.next()
    }
}

/// The cards that this kernel has a driver for. Without one there are still connections inside the machine.
pub enum Card<G, #[cfg(feature = "emulated")] V> {
    Nobody,
    Genet(G),
    #[cfg(feature = "emulated")]
    Virtio(V),
}

#[cfg(feature = "emulated")]
type In = Card<genet::In, virtio::In>;
#[cfg(feature = "emulated")]
type Out = Card<genet::Out, virtio::Out>;
#[cfg(not(feature = "emulated"))]
type In = Card<genet::In>;
#[cfg(not(feature = "emulated"))]
type Out = Card<genet::Out>;

impl Coming for In {
    fn frame(&mut self) -> Option<&[u8]> {
        match self {
            Card::Nobody => None,
            Card::Genet(c) => c.frame(),
            #[cfg(feature = "emulated")]
            Card::Virtio(c) => c.frame(),
        }
    }

    fn seen(&mut self) {
        match self {
            Card::Nobody => {}
            Card::Genet(c) => c.seen(),
            #[cfg(feature = "emulated")]
            Card::Virtio(c) => c.seen(),
        }
    }
}

impl Going for Out {
    fn room(&mut self) -> Option<&mut [u8]> {
        match self {
            Card::Nobody => None,
            Card::Genet(c) => c.room(),
            #[cfg(feature = "emulated")]
            Card::Virtio(c) => c.room(),
        }
    }

    fn send(&mut self, size: usize) {
        match self {
            Card::Nobody => {}
            Card::Genet(c) => c.send(size),
            #[cfg(feature = "emulated")]
            Card::Virtio(c) => c.send(size),
        }
    }
}

impl In {
    /// Its interrupt came.
    fn heard(&mut self) {
        match self {
            Card::Nobody => {}
            Card::Genet(c) => c.heard(),
            #[cfg(feature = "emulated")]
            Card::Virtio(c) => c.heard(),
        }
    }

    /// Whether the cable is in, and when to ask again.
    fn up(&mut self, now: u64) -> (bool, u64) {
        match self {
            Card::Nobody => (false, u64::MAX),
            Card::Genet(c) => c.up(now),
            #[cfg(feature = "emulated")]
            Card::Virtio(c) => (c.up(), now + net::SECOND),
        }
    }
}

struct Cable {
    net: Net<Here, In, Out>,
    line: usize,
    called: bool,
    rest: u64, // it does nothing until then
    up: bool,
    ask: u64, // when to look whether the cable is in
    told: u64, // which place was told
}

static CABLE: Cell<Option<Cable>> = Cell::new(None);

pub fn net() -> &'static mut Net<Here, impl Coming, impl Going> {
    &mut CABLE.get().as_mut().unwrap().net
}

pub fn start(m: &Machine, total: usize) {
    // Room for what connections have on their way, for good: they never wait for memory that programs hold, and never
    // take any from them. A 16th of the memory, as large as that of all sockets at most.
    let size = (total / 16 / BLOCK).min(SOCKETS) * BLOCK;
    let at = memory::reachable(size, &(0..usize::MAX)).expect("memory in one piece for connections") + KOFF;
    let room = unsafe { core::slice::from_raw_parts_mut(at as *mut u8, size) }.chunks_exact_mut(BLOCK);
    let mut home = Here { room };
    let (mut card, mut out, mut me, mut line) = (Card::Nobody, Card::Nobody, [0; 6], 0);
    if let Some(c) = &m.net {
        match genet::start(c) {
            Ok((i, o, address)) => (card, out, me, line) = (Card::Genet(i), Card::Genet(o), address, c.line),
            Err(why) => say!("no network: {why}"),
        }
    }
    #[cfg(feature = "emulated")]
    if m.net.is_none() && m.watchdog.is_none() && let Some((i, o, address, l)) = virtio::start() {
        (card, out, me, line) = (Card::Virtio(i), Card::Virtio(o), address, l);
    }
    if me == [0; 6] || me[0] & 1 != 0 {
        me[..].copy_from_slice(&home.luck().to_le_bytes()[..6]);
        me[0] = me[0] & 0xfc | 2; // one of our own, not of a maker
    }
    sockets::start();
    *CABLE.get() = Some(Cable { net: Net::new(home, card, out, me), line, called: true, rest: 0, up: false, ask: 0, told: 0 });
    if line != 0 {
        let [a, b, c, d, e, f] = me;
        say!("the network card is {a:02x}:{b:02x}:{c:02x}:{d:02x}:{e:02x}:{f:02x}; {} MB for connections", size >> 20);
        cpu::listen(line);
    }
}

pub fn heard(line: usize) {
    if let Some(c) = CABLE.get().as_mut().filter(|c| c.line == line) {
        c.net.card.heard();
        c.called = true;
    }
}

/// The scheduler looks at the clock.
pub fn tick(now: u64) {
    let Some(c) = CABLE.get() else { return };
    if now >= c.ask {
        let up;
        (up, c.ask) = c.net.card.up(now);
        if up != c.up {
            (c.up, c.called) = (up, true);
            say!("the network cable is {}", if up { "in" } else { "out" });
        }
    }
    if now >= c.rest && (c.called || now >= c.net.until()) {
        c.called = false;
        c.net.tick(c.up);
        if cpu::visited() > ENOUGH {
            c.rest = since_start() + PAUSE;
        }
    }
    while let Some(i) = c.net.news() {
        sockets::news(i);
    }
    if let Some((date, at)) = c.net.date() {
        crate::set_date(date, at);
    }
    if c.net.changed != c.told {
        c.told = c.net.changed;
        let (place, _) = c.net.place();
        if place.address != NOWHERE {
            say!("this machine is {}", place.address);
        }
    }
}

pub fn until() -> u64 {
    CABLE.get().as_ref().map_or(u64::MAX, |c| if c.called { 0 } else { c.net.until() }.max(c.rest).min(c.ask))
}

#[cfg(feature = "try")]
pub fn audit() {
    if let Some(c) = CABLE.get() {
        c.net.audit();
    }
}
