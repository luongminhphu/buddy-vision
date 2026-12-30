//! The network, from the frames of a card to what a program reads: finding others in the house, asking for an address and
//! for the time, connections and datagrams. The heart of a connection (TCP) is smoltcp's; all around it is ours, because
//! smoltcp looks at every socket for every packet, asks for one neighbour a second, and has no queue of those who
//! knock at a door. Here each connection is alone in a set of its own, found by its addresses.
//!
//! It knows nothing of the kernel. Whoever uses it calls `tick` when the card calls and when `until` says so, and hears
//! from `news` which sockets have something new. Every call does a bounded piece of work: `Home::enough` says when to stop.
//!
//! shortcut: IPv4 only; the app's cameras and spokes have it, and so does every home that has IPv6
#![cfg_attr(not(test), no_std)]

mod dhcp;
#[cfg(test)]
mod tests;
mod time;
mod udp;
mod wire;
use dhcp::Dhcp;
use smoltcp::iface::{Config, Interface, PollIngressSingleResult, PollResult, SocketHandle, SocketSet, SocketStorage};
use smoltcp::socket::tcp::{self, State};
use smoltcp::time::{Duration, Instant};
use smoltcp::wire::{HardwareAddress, IpAddress, IpCidr, IpEndpoint, IpListenEndpoint, Ipv4Cidr, Ipv4Packet};
pub use smoltcp::wire::Ipv4Address;
use time::Time;
pub use udp::LARGEST;
pub use wire::{MOST as FRAME, NOWHERE, Place};
use wire::{Port, Wire};

pub const SECOND: u64 = 1_000_000_000;
pub type Address = (Ipv4Address, u16);

/// The half of a card that brings frames.
pub trait Coming {
    /// The oldest that came. It stays until `seen`.
    fn frame(&mut self) -> Option<&[u8]>;
    fn seen(&mut self);
}

/// The half that takes them away.
pub trait Going {
    /// Room for a frame, if there is some now. The same room until `send`.
    fn room(&mut self) -> Option<&mut [u8]>;
    fn send(&mut self, size: usize);
}

/// What it needs from where it runs.
pub trait Home {
    fn now(&self) -> u64;
    /// This visit has taken long enough.
    fn enough(&self) -> bool;
    fn luck(&mut self) -> u64;
    /// A list that is there for good.
    fn list<T>(&mut self, size: usize, make: impl FnMut(usize) -> T) -> &'static mut [T];
    /// BLOCK bytes that are there for good, or none when memory is short.
    fn block(&mut self) -> Option<&'static mut [u8]>;
}

/// Room for what one connection has on its way, half in each direction.
/// At 100 ms there and back that lets 10 Mbit/s through.
pub const BLOCK: usize = 256 << 10;
const HALF: usize = BLOCK / 2;
/// And for the datagrams of one socket.
const SMALL: usize = BLOCK / 4;

pub const SOCKETS: usize = 512;
const CHAINS: usize = 2 * SOCKETS;
const NONE: usize = usize::MAX;
/// So many may knock at a door at once without having come in. One more takes the place of the oldest, unless that is so
/// new that its answer may still be on its way: then it has to knock again. So whoever floods the door must be faster than
/// 9000 a second to keep others out.
const KNOCKING: usize = 192;
const YOUNG: u64 = 20 * SECOND / 1000;
/// A connection whose program is gone may take this long to end.
const LAST_WORDS: u64 = 60 * SECOND;
/// So long without an answer that is owed, then it is over. (smoltcp has such a clock too, but it also runs while both have
/// nothing to say.)
const SILENCE: u64 = 120 * SECOND;
const FIRST_PORT: u16 = 32768;
const LAST_PORT: u16 = 60999;

// Linux's numbers for what went wrong.
pub const REFUSED: isize = -111;
pub const RESET: isize = -104;
pub const TIMED_OUT: isize = -110;
pub const NO_WAY: isize = -113;
pub const NO_NET: isize = -101;
pub const IN_USE: isize = -98;
pub const NOT_OURS: isize = -99;
pub const NO_ROOM: isize = -105;
pub const NOT_CONNECTED: isize = -107;
pub const TOO_LONG: isize = -90;
pub const CLOSED: isize = -32;
pub const AGAIN: isize = -11;
pub const FAULT: isize = -14;
pub const WRONG: isize = -22;

#[derive(Clone, Copy, PartialEq, Debug)]
enum Use {
    Free,
    New,  // a program holds it, and has not said yet what for
    Door, // where others knock
    Knock,  // one that has not come in
    Inside, // came in, and waits until the program takes it
    Talk,
    Left, // the program is gone, the connection ends by itself
    Udp,
}

struct Slot {
    sort: Use,
    set: SocketSet<'static>, // its connection, alone
    handle: Option<SocketHandle>,
    block: *mut u8, // what that one's buffers are in
    local: Address,
    remote: Address,
    next: usize, // in the chain of those with the same sum
    door: usize,
    order: u64,       // who came first
    inside: usize,    // how many wait inside this door
    most: usize,      // and how many may
    knocking: usize,
    until: u64,       // when one that is Left has to end
    heard: u64,       // the other said something then, or began to owe an answer
    owes: bool,
    busy: bool,       // it stands in the line of those with something to send
    new: bool,        // and in the one of those with news; both even when it is free again
    error: isize,     // what a program has not heard yet
    state: State,     // when it was last looked at
    unread: usize,
    wants_room: bool, // a program found no room and wants to hear when there is some
    stopped: bool,    // a program wants to read no more
    shares: bool,     // others may have the same port
    nodelay: bool,
    alive: Option<(u64, u64)>, // seconds of silence until a question whether the other is still there, and so many of them
    queue: Option<udp::Queue>,
    hops: u8,    // for groups
    group: Ipv4Address, // it wants to hear this group; one is what programs join per socket
}

/// First in, first out, each at most once.
struct Line {
    places: &'static mut [u16],
    from: usize,
    size: usize,
}

impl Slot {
    /// When the other has been silent for too long.
    fn gives_up(&self) -> u64 {
        let silence = self.alive.map_or(SILENCE, |a| a.0.saturating_mul(SECOND).saturating_mul(a.1 + 1));
        if self.owes && self.state != State::Closed { self.heard.saturating_add(silence) } else { u64::MAX }
    }

    /// The moment that goes out with every packet and comes back with its answer, unless the other end does not do so.
    fn stamp(&mut self, now: u64) {
        if let Some(h) = self.handle
            && let socket = self.set.get_mut::<tcp::Socket>(h)
            && socket.timestamp_enabled()
        {
            socket.set_tsval_generator(Some((now / (SECOND / 1000)) as u32));
        }
    }
}

impl Line {
    fn push(&mut self, i: usize) {
        self.places[(self.from + self.size) % SOCKETS] = i as u16;
        self.size += 1;
    }

    fn pop(&mut self) -> Option<usize> {
        self.size = self.size.checked_sub(1)?;
        self.from = (self.from + 1) % SOCKETS;
        Some(self.places[(self.from + SOCKETS - 1) % SOCKETS] as usize)
    }
}

pub struct Net<H: Home, I: Coming, O: Going> {
    pub home: H,
    pub card: I,
    wire: Wire<O>,
    face: Interface,
    nobody: SocketSet<'static>,
    slots: &'static mut [Slot],
    when: &'static mut [u64], // a socket wants to be looked at then
    free: Line,
    chains: &'static mut [usize],
    secret: u64,
    busy: Line,
    news: Line,
    blocks: &'static mut [*mut u8], // free ones
    blocks_free: usize,
    small: &'static mut [*mut u8],
    small_free: usize,
    order: u64,
    earliest: u64,
    asked: (u64, u64), // when to see whether an answer about groups is due, and until when; the first is u64::MAX when nobody asked
    starved: bool, // in the last visit nobody came to send
    more: bool, // the last tick left frames where they are
    full: bool, // and the card had no room for more
    up: bool,
    dhcp: Dhcp,
    time: Time,
    date: Option<(u64, u64)>,
    pieces: &'static mut [udp::Pieces],
    number: u16, // of the next datagram that goes in pieces
    pub changed: u64, // counts new places
}

fn ip(a: Address) -> IpEndpoint {
    IpEndpoint { addr: IpAddress::Ipv4(a.0), port: a.1 }
}

impl Line {
    fn new(home: &mut impl Home) -> Self {
        Line { places: home.list(SOCKETS, |_| 0), from: 0, size: 0 }
    }
}

impl<H: Home, I: Coming, O: Going> Net<H, I, O> {
    pub fn new(mut home: H, card: I, out: O, me: [u8; 6]) -> Self {
        let mut wire = Wire::new(out, me, &mut home);
        let mut config = Config::new(HardwareAddress::Ip);
        config.random_seed = home.luck();
        let mut storage = home.list(SOCKETS, |_| SocketStorage::EMPTY).iter_mut();
        let nothing = |set| Slot {
            sort: Use::Free,
            set,
            handle: None,
            block: core::ptr::null_mut(),
            local: (NOWHERE, 0),
            remote: (NOWHERE, 0),
            next: NONE,
            door: NONE,
            order: 0,
            inside: 0,
            most: 0,
            knocking: 0,
            until: u64::MAX,
            heard: 0,
            owes: false,
            busy: false,
            new: false,
            error: 0,
            state: State::Closed,
            unread: 0,
            wants_room: false,
            stopped: false,
            shares: false,
            nodelay: false,
            alive: None,
            queue: None,
            hops: 1,
            group: NOWHERE,
        };
        let mut free = Line::new(&mut home);
        (0..SOCKETS).for_each(|i| free.push(i));
        Net {
            face: Interface::new(config, &mut Port { came: None, wire: &mut wire }, Instant::ZERO),
            wire,
            nobody: SocketSet::new(&mut [][..]),
            slots: home.list(SOCKETS, |_| nothing(SocketSet::new(core::slice::from_mut(storage.next().unwrap())))),
            when: home.list(SOCKETS, |_| u64::MAX),
            free,
            chains: home.list(CHAINS, |_| NONE),
            secret: home.luck() | 1,
            busy: Line::new(&mut home),
            news: Line::new(&mut home),
            blocks: home.list(SOCKETS, |_| core::ptr::null_mut()),
            blocks_free: 0,
            small: home.list(SOCKETS + 4, |_| core::ptr::null_mut()),
            small_free: 0,
            order: 0,
            earliest: u64::MAX,
            asked: (u64::MAX, 0),
            starved: false,
            more: false,
            full: false,
            up: false,
            dhcp: Dhcp::new(),
            time: Time::new(),
            date: None,
            pieces: udp::pieces(&mut home),
            number: home.luck() as u16,
            changed: 0,
            home,
            card,
        }
    }

    /* ---------- finding a socket ---------- */

    fn sum(&self, key: u64) -> usize {
        ((key ^ self.secret).wrapping_mul(0x9e37_79b9_7f4a_7c15) >> 32) as usize % CHAINS
    }

    /// Where a socket stands: a connection by both its ends, everything else by its port.
    fn chain_of(&self, i: usize) -> usize {
        let s = &self.slots[i];
        match s.sort {
            Use::New | Use::Door | Use::Udp => self.sum(s.local.1 as u64),
            _ => self.sum((s.remote.0.to_bits() as u64) << 32 | (s.remote.1 as u64) << 16 | s.local.1 as u64),
        }
    }

    fn link(&mut self, i: usize) {
        let c = self.chain_of(i);
        self.slots[i].next = self.chains[c];
        self.chains[c] = i;
    }

    fn unlink(&mut self, i: usize) {
        if self.slots[i].local.1 == 0 {
            return; // it has no port yet, so it stands nowhere
        }
        let c = self.chain_of(i);
        let next = core::mem::replace(&mut self.slots[i].next, NONE);
        let mut at = self.chains[c];
        if at == i {
            self.chains[c] = next;
            return;
        }
        while self.slots[at].next != i {
            at = self.slots[at].next;
        }
        self.slots[at].next = next;
    }

    fn chain(&self, key: u64) -> impl Iterator<Item = usize> {
        let first = Some(self.chains[self.sum(key)]).filter(|i| *i != NONE);
        core::iter::successors(first, |i| Some(self.slots[*i].next).filter(|i| *i != NONE))
    }

    fn talk(&self, from: Address, to: Address) -> Option<usize> {
        let key = (from.0.to_bits() as u64) << 32 | (from.1 as u64) << 16 | to.1 as u64;
        self.chain(key).find(|i| {
            let s = &self.slots[*i];
            matches!(s.sort, Use::Knock | Use::Inside | Use::Talk | Use::Left) && s.remote == from && s.local == to
        })
    }

    /// The door that somebody knocks at who wants to go there. One for just that address goes before one for all.
    pub fn door(&self, to: Address) -> Option<usize> {
        let fits = |i: &usize| {
            let s = &self.slots[*i];
            s.sort == Use::Door && s.local.1 == to.1 && (s.local.0 == to.0 || s.local.0 == NOWHERE)
        };
        self.chain(to.1 as u64).filter(fits).max_by_key(|i| self.slots[*i].local.0 != NOWHERE)
    }

    /// Whether a socket may not have that port, because another one has it.
    fn taken(&self, i: usize, udp: bool, want: Address) -> bool {
        self.chain(want.1 as u64).any(|j| {
            let (s, me) = (&self.slots[j], &self.slots[i]);
            let same = j != i && s.local.1 == want.1 && if udp { s.sort == Use::Udp } else { matches!(s.sort, Use::New | Use::Door) };
            same && (s.local.0 == want.0 || s.local.0 == NOWHERE || want.0 == NOWHERE) && !(me.shares && s.shares && s.sort != Use::Door)
        })
    }

    fn any_port(&mut self, good: impl Fn(&Self, u16) -> bool) -> Result<u16, isize> {
        let count = (LAST_PORT - FIRST_PORT) as u64 + 1;
        let first = self.home.luck() % count;
        // As many as there can be in use: then one is free, unless all are.
        (0..2 * SOCKETS as u64).map(|n| FIRST_PORT + ((first + n) % count) as u16).find(|p| good(self, *p)).ok_or(IN_USE)
    }

    /* ---------- sockets come and go ---------- */

    /// One that has nothing left to do but to wait for stray packets goes before its time.
    fn make_room(&mut self) -> bool {
        let old = |i: &usize| self.slots[*i].sort == Use::Left && self.slots[*i].state == State::TimeWait;
        (0..SOCKETS).filter(old).min_by_key(|i| self.slots[*i].until).map(|i| self.release(i)).is_some()
    }

    fn slot(&mut self) -> Option<usize> {
        if self.free.size == 0 {
            self.make_room();
        }
        let i = self.free.pop()?;
        let s = &mut self.slots[i];
        (s.local, s.remote, s.door, s.inside, s.most, s.knocking) = ((NOWHERE, 0), (NOWHERE, 0), NONE, 0, 0, 0);
        (s.until, s.error, s.state, s.unread, s.owes) = (u64::MAX, 0, State::Closed, 0, false);
        (s.wants_room, s.stopped, s.shares, s.nodelay, s.alive) = (false, false, false, false, None);
        (s.queue, s.hops, s.group) = (None, 1, NOWHERE);
        Some(i)
    }

    fn block(&mut self) -> Option<*mut u8> {
        if self.blocks_free == 0 {
            return self.home.block().map(|b| b.as_mut_ptr());
        }
        self.blocks_free -= 1;
        Some(self.blocks[self.blocks_free])
    }

    fn small_block(&mut self) -> Option<*mut u8> {
        if self.small_free == 0 {
            let b = self.block()?;
            for n in 0..BLOCK / SMALL {
                self.small[n] = unsafe { b.add(n * SMALL) };
            }
            self.small_free = BLOCK / SMALL;
        }
        self.small_free -= 1;
        Some(self.small[self.small_free])
    }

    fn release(&mut self, i: usize) {
        self.unlink(i);
        let s = &mut self.slots[i];
        if let Some(h) = s.handle.take() {
            s.set.remove(h);
            self.blocks[self.blocks_free] = s.block;
            self.blocks_free += 1;
        }
        if s.queue.take().is_some() {
            self.small[self.small_free] = s.block;
            self.small_free += 1;
        }
        s.sort = Use::Free;
        self.when[i] = u64::MAX;
        self.free.push(i);
    }

    pub fn open(&mut self, udp: bool) -> Result<usize, isize> {
        let i = self.slot().ok_or(NO_ROOM)?;
        self.slots[i].sort = Use::New;
        if udp {
            let Some(b) = self.small_block() else {
                self.release(i);
                return Err(NO_ROOM);
            };
            let s = &mut self.slots[i];
            (s.sort, s.block) = (Use::Udp, b);
            s.queue = Some(udp::Queue::new(unsafe { core::slice::from_raw_parts_mut(b, SMALL) }));
        }
        Ok(i)
    }

    /// Makes a connection's own part, with room for what it has on its way.
    fn equip(&mut self, i: usize) -> Result<&mut tcp::Socket<'static>, isize> {
        let b = self.block().ok_or(NO_ROOM)?;
        let part = |n: usize| tcp::SocketBuffer::new(unsafe { core::slice::from_raw_parts_mut(b.add(n * HALF), HALF) });
        let mut socket = tcp::Socket::new(part(0), part(1));
        socket.set_congestion_control(tcp::CongestionControl::Reno);
        socket.set_tsval_generator(Some(1));
        let s = &mut self.slots[i];
        s.block = b;
        let h = s.set.add(socket);
        s.handle = Some(h);
        self.options(i);
        Ok(self.slots[i].set.get_mut(h))
    }

    fn options(&mut self, i: usize) {
        let s = &mut self.slots[i];
        let Some(h) = s.handle else { return };
        let (nodelay, alive) = (s.nodelay, s.alive);
        let socket = s.set.get_mut::<tcp::Socket>(h);
        socket.set_nagle_enabled(!nodelay);
        socket.set_keep_alive(alive.map(|a| Duration::from_secs(a.0)));
    }

    pub fn set_nodelay(&mut self, i: usize, on: bool) {
        self.slots[i].nodelay = on;
        self.options(i);
        self.serve(i, By::Us);
    }

    pub fn set_alive(&mut self, i: usize, alive: Option<(u64, u64)>) {
        self.slots[i].alive = alive;
        self.options(i);
        self.serve(i, By::Us);
    }

    pub fn set_shares(&mut self, i: usize, on: bool) {
        self.slots[i].shares = on;
    }

    pub fn set_hops(&mut self, i: usize, hops: u8) {
        self.slots[i].hops = hops;
    }

    /// Hears a group from now on, or no longer.
    /// shortcut: one group for each socket, which is what the search for cameras needs
    pub fn set_group(&mut self, i: usize, group: Ipv4Address, on: bool) -> Result<(), isize> {
        let old = self.slots[i].group;
        if !group.is_multicast() {
            return Err(WRONG);
        }
        match on {
            true if old == group => return Err(IN_USE),
            true if old != NOWHERE => return Err(NO_ROOM),
            true => {
                self.face.join_multicast_group(group).map_err(|_| NO_ROOM)?;
                self.slots[i].group = group;
            }
            false if old != group => return Err(NOT_OURS),
            false => self.leave_group(i),
        }
        self.wire.now = self.home.now();
        self.face.poll_egress(instant(self.wire.now), &mut Port { came: None, wire: &mut self.wire }, &mut self.nobody);
        Ok(())
    }

    fn leave_group(&mut self, i: usize) {
        let group = core::mem::replace(&mut self.slots[i].group, NOWHERE);
        if group != NOWHERE && !self.slots.iter().any(|s| s.sort == Use::Udp && s.group == group) {
            let _ = self.face.leave_multicast_group(group);
        }
    }

    pub fn bind(&mut self, i: usize, want: Address) -> Result<(), isize> {
        let udp = self.slots[i].sort == Use::Udp;
        if self.slots[i].local.1 != 0 || !udp && self.slots[i].sort != Use::New {
            return Err(WRONG);
        }
        if want.0 != NOWHERE && want.0 != self.wire.place.address && !want.0.is_loopback() && !(udp && (want.0.is_multicast() || self.wire.place.is_everyone(want.0))) {
            return Err(NOT_OURS);
        }
        let port = match want.1 {
            0 => self.any_port(|net, p| !net.taken(i, udp, (want.0, p)))?,
            p if self.taken(i, udp, want) => {
                let _ = p;
                return Err(IN_USE);
            }
            p => p,
        };
        self.slots[i].local = (want.0, port);
        self.link(i);
        Ok(())
    }

    pub fn listen(&mut self, i: usize, most: usize) -> Result<(), isize> {
        if !matches!(self.slots[i].sort, Use::New | Use::Door) {
            return Err(WRONG);
        }
        if self.slots[i].local.1 == 0 {
            self.bind(i, (NOWHERE, 0))?;
        }
        let s = &mut self.slots[i];
        // shortcut: at most 128 wait inside, each with all its room; programs take them in at once
        (s.sort, s.most) = (Use::Door, most.clamp(1, 128));
        Ok(())
    }

    /// Begins to connect. News come when it is done, or not. For datagrams it only says who the other is.
    pub fn connect(&mut self, i: usize, to: Address) -> Result<(), isize> {
        let me = self.wire.place.address;
        if to.1 == 0 {
            return Err(NOT_OURS);
        }
        if me == NOWHERE || self.wire.place.next(to.0).is_none() {
            return Err(NO_NET);
        }
        if self.slots[i].sort == Use::Udp {
            if self.slots[i].local.1 == 0 {
                self.bind(i, (NOWHERE, 0))?;
            }
            let s = &mut self.slots[i];
            s.remote = to;
            if s.local.0 == NOWHERE {
                s.local.0 = me;
            }
            return Ok(());
        }
        if self.slots[i].sort != Use::New {
            return Err(WRONG);
        }
        if to.0.is_multicast() || self.wire.place.is_everyone(to.0) {
            return Err(NO_NET);
        }
        let bound = self.slots[i].local.1;
        let port = match bound {
            0 => self.any_port(|net, p| net.talk(to, (me, p)).is_none() && !net.taken(i, false, (NOWHERE, p)))?,
            p if self.talk(to, (me, p)).is_some() => {
                let _ = p;
                return Err(NOT_OURS);
            }
            p => p,
        };
        self.equip(i)?;
        self.unlink(i);
        let s = &mut self.slots[i];
        (s.sort, s.local, s.remote, s.state) = (Use::Talk, (me, port), to, State::SynSent);
        self.link(i);
        let s = &mut self.slots[i];
        let h = s.handle.unwrap();
        let begun = s.set.get_mut::<tcp::Socket>(h).connect(self.face.context(), ip(to), ip((me, port)));
        debug_assert!(begun.is_ok());
        self.serve(i, By::Us);
        Ok(())
    }

    /// Somebody knocks at a door. When the first packet makes no sense nothing stays of it.
    fn knock(&mut self, door: usize, from: Address, to: Address, packet: &[u8]) {
        let d = &self.slots[door];
        if d.inside >= d.most {
            return; // they knock again
        }
        if d.knocking >= KNOCKING {
            let old = (0..SOCKETS).filter(|i| self.slots[*i].sort == Use::Knock && self.slots[*i].door == door).min_by_key(|i| self.slots[*i].order);
            match old {
                Some(i) if self.slots[i].until + YOUNG <= self.wire.now => self.release_knock(i),
                _ => return,
            }
        }
        // Whoever knocks must not take the last places, or no program here could connect to anyone.
        if self.free.size <= SOCKETS / 8 && !self.make_room() {
            // Then the oldest at any door gives way, as at a full one: many who never come in fill the places of all
            // doors before any door has its share.
            let old = (0..SOCKETS).filter(|i| self.slots[*i].sort == Use::Knock).min_by_key(|i| self.slots[*i].order);
            match old {
                Some(i) if self.slots[i].until + YOUNG <= self.wire.now => self.release_knock(i),
                _ => return,
            }
        }
        let Some(i) = self.slot() else { return };
        self.order += 1;
        let (nodelay, alive) = (self.slots[door].nodelay, self.slots[door].alive);
        let s = &mut self.slots[i];
        (s.sort, s.local, s.remote, s.door, s.order, s.state) = (Use::Knock, to, from, door, self.order, State::Listen);
        (s.nodelay, s.alive, s.until) = (nodelay, alive, self.wire.now); // since when, as long as it knocks
        self.link(i);
        self.slots[door].knocking += 1;
        let Ok(socket) = self.equip(i) else { return self.release_knock(i) };
        let _ = socket.listen(IpListenEndpoint { addr: Some(IpAddress::Ipv4(to.0)), port: to.1 });
        self.came(i, packet);
    }

    fn release_knock(&mut self, i: usize) {
        self.slots[self.slots[i].door].knocking -= 1;
        self.release(i);
    }

    /// Takes in the one that has waited inside for the longest time.
    pub fn accept(&mut self, door: usize) -> Option<usize> {
        if self.slots[door].inside == 0 {
            return None;
        }
        let i = (0..SOCKETS).filter(|i| self.slots[*i].sort == Use::Inside && self.slots[*i].door == door).min_by_key(|i| self.slots[*i].order)?;
        self.slots[door].inside -= 1;
        (self.slots[i].sort, self.slots[i].door) = (Use::Talk, NONE);
        Some(i)
    }

    pub fn close(&mut self, i: usize) {
        match self.slots[i].sort {
            Use::Door => {
                self.slots[i].sort = Use::New;
                for j in 0..SOCKETS {
                    if self.slots[j].door == i && matches!(self.slots[j].sort, Use::Knock | Use::Inside) {
                        self.slots[j].door = NONE;
                        self.leave(j, true);
                    }
                }
                self.release(i);
            }
            Use::Udp => {
                self.leave_group(i);
                self.release(i);
            }
            Use::New => self.release(i),
            _ => self.leave(i, false),
        }
    }

    /// Nobody holds this connection any more. It says goodbye, or breaks off when somebody still talks to it.
    fn leave(&mut self, i: usize, hard: bool) {
        let s = &mut self.slots[i];
        let socket = s.set.get_mut::<tcp::Socket>(s.handle.unwrap());
        if socket.state() == State::SynSent {
            return self.release(i);
        }
        if hard || s.unread > 0 { socket.abort() } else { socket.close() }
        (s.sort, s.until) = (Use::Left, self.home.now() + LAST_WORDS);
        self.serve(i, By::Us);
    }

    /// Breaks off at once when the program lets go.
    pub fn abort(&mut self, i: usize) {
        if self.slots[i].handle.is_some() { self.leave(i, true) } else { self.close(i) }
    }

    /// The program will read, or write, no more.
    pub fn shut(&mut self, i: usize, read: bool, write: bool) -> Result<(), isize> {
        let s = &mut self.slots[i];
        let Some(h) = s.handle.filter(|_| s.state != State::SynSent) else { return Err(NOT_CONNECTED) };
        s.stopped |= read;
        if write {
            s.set.get_mut::<tcp::Socket>(h).close();
        }
        self.tell(i);
        self.serve(i, By::Us);
        Ok(())
    }

    /* ---------- what goes through them ---------- */

    /// Reads what there is, or only looks at it. `f` gets each piece with its place in the whole, and may refuse it.
    pub fn read(&mut self, i: usize, size: usize, keep: bool, mut f: impl FnMut(usize, &[u8]) -> bool) -> Result<usize, isize> {
        let s = &mut self.slots[i];
        let Some(h) = s.handle else { return Err(NOT_CONNECTED) };
        let socket = s.set.get_mut::<tcp::Socket>(h);
        let mut done = 0;
        if keep {
            let part = socket.peek(size).unwrap_or(&[]);
            if !f(0, part) {
                return Err(FAULT);
            }
            done = part.len();
        }
        while !keep && done < size && !s.stopped {
            let n = socket.recv(|part| {
                let n = part.len().min(size - done);
                if n > 0 && f(done, &part[..n]) { (n, Some(n)) } else { (0, (n == 0).then_some(0)) }
            });
            match n {
                Ok(Some(0)) | Err(_) => break,
                Ok(Some(n)) => done += n,
                Ok(None) if done > 0 => break,
                Ok(None) => return Err(FAULT),
            }
        }
        s.unread = socket.recv_queue();
        let open = socket.may_recv() || matches!(s.state, State::SynSent | State::SynReceived);
        if done > 0 {
            if !keep {
                self.serve(i, By::Us); // the other may send more now
            }
            return Ok(done);
        }
        match core::mem::take(&mut s.error) {
            0 if size == 0 || s.stopped || !open => Ok(0),
            0 => Err(AGAIN),
            e => Err(e),
        }
    }

    /// Takes over what there is room for, and sends what may go now.
    pub fn write(&mut self, i: usize, size: usize, mut f: impl FnMut(usize, &mut [u8]) -> bool) -> Result<usize, isize> {
        let s = &mut self.slots[i];
        let Some(h) = s.handle else { return Err(CLOSED) };
        let socket = s.set.get_mut::<tcp::Socket>(h);
        let mut done = 0;
        while done < size {
            let n = socket.send(|part| {
                let n = part.len().min(size - done);
                if n > 0 && f(done, &mut part[..n]) { (n, Some(n)) } else { (0, (n == 0).then_some(0)) }
            });
            match n {
                Ok(Some(0)) => break,
                Ok(Some(n)) => done += n,
                Ok(None) if done > 0 => break,
                Ok(None) => return Err(FAULT),
                Err(_) if done > 0 => break,
                Err(_) if matches!(s.state, State::SynSent | State::SynReceived) => return Err(AGAIN),
                Err(_) => return Err(match core::mem::take(&mut s.error) { 0 => CLOSED, e => e }),
            }
        }
        s.wants_room = done < size;
        if done > 0 {
            self.serve(i, By::Us);
        }
        if done == 0 && size > 0 { Err(AGAIN) } else { Ok(done) }
    }

    /// Reads the oldest datagram, or as much of it as there is room for: its whole size, and from whom it is.
    pub fn read_from(&mut self, i: usize, size: usize, keep: bool, mut f: impl FnMut(usize, &[u8]) -> bool) -> Result<(usize, Address, Ipv4Address), isize> {
        let s = &mut self.slots[i];
        let queue = s.queue.as_mut().ok_or(NOT_CONNECTED)?;
        if let e @ ..0 = core::mem::take(&mut s.error) {
            return Err(e);
        }
        let Some((from, to, [a, b])) = queue.first() else { return if s.stopped { Ok((0, (NOWHERE, 0), NOWHERE)) } else { Err(AGAIN) } };
        let whole = a.len() + b.len();
        let (a, b) = (&a[..a.len().min(size)], &b[..b.len().min(size.saturating_sub(a.len()))]);
        if !f(0, a) || !b.is_empty() && !f(a.len(), b) {
            return Err(FAULT);
        }
        if !keep {
            queue.drop_first();
        }
        Ok((whole, from, to))
    }

    /// Sends a datagram, whole or not at all.
    pub fn write_to(&mut self, i: usize, to: Option<Address>, size: usize, mut f: impl FnMut(usize, &mut [u8]) -> bool) -> Result<usize, isize> {
        let s = &mut self.slots[i];
        if let e @ ..0 = core::mem::take(&mut s.error) {
            return Err(e);
        }
        let to = to.or(Some(s.remote).filter(|r| r.1 != 0)).ok_or(-89isize)?;
        let me = self.wire.place.address;
        if size > LARGEST {
            return Err(TOO_LONG);
        }
        if me == NOWHERE || self.wire.place.next(to.0).is_none() && !to.0.is_multicast() && !to.0.is_broadcast() {
            return Err(NO_NET);
        }
        if to.1 == 0 {
            return Err(WRONG);
        }
        if self.slots[i].local.1 == 0 {
            self.bind(i, (NOWHERE, 0))?;
        }
        self.wire.now = self.home.now();
        let hops = if to.0.is_multicast() { self.slots[i].hops } else { 64 };
        let from = (me, self.slots[i].local.1);
        let whole = udp::HEAD + size;
        let sent = if 20 + whole <= wire::PACKET {
            self.wire.packet(20 + whole, |b| {
                f(0, &mut b[28..]).then(|| udp::wrap(b, from, to, hops))
            })
        } else {
            self.in_pieces(from, to, hops, size, f)
        };
        match sent {
            Some(Some(())) => Ok(size),
            Some(None) => Err(FAULT),
            None => {
                self.slots[i].wants_room = true;
                self.earliest = self.earliest.min(self.home.now() + WAIT);
                Err(AGAIN)
            }
        }
    }

    /// The first piece holds the sum over all, so they are gone through once before. One that finds no room any more is
    /// lost, and the datagram with it.
    fn in_pieces(&mut self, from: Address, to: Address, hops: u8, size: usize, mut f: impl FnMut(usize, &mut [u8]) -> bool) -> Option<Option<()>> {
        let whole = udp::HEAD + size;
        let mut head = [0; udp::HEAD];
        udp::head(&mut head, from, to, whole);
        let (mut sum, mut at) = (0, 0);
        let mut part = [0; 1024];
        while at < size {
            let n = part.len().min(size - at);
            if !f(at, &mut part[..n]) {
                return Some(None);
            }
            sum = udp::add_sum(sum, &part[..n]);
            at += n;
        }
        let sum = !udp::add_sum(udp::sum(from.0, to.0, whole, &head), &sum.to_be_bytes());
        head[6..].copy_from_slice(&if sum == 0 { 0xffff } else { sum }.to_be_bytes());
        self.number = self.number.wrapping_add(1);
        let mut at = 0;
        while at < whole {
            let n = udp::PIECE.min(whole - at);
            let more = if at + n < whole { 0x2000 } else { 0 };
            let ip = udp::ip_head(from.0, to.0, 17, 20 + n, self.number, more | (at / 8) as u16, hops);
            let sent = self.wire.packet(20 + n, |b| {
                b[..20].copy_from_slice(&ip);
                let skip = if at == 0 { udp::HEAD } else { 0 };
                b[20..20 + skip].copy_from_slice(&head[..skip]);
                f((at + skip) - udp::HEAD, &mut b[20 + skip..]).then_some(())
            });
            if sent != Some(Some(())) && (at == 0 || sent.is_some()) {
                return sent;
            }
            at += n;
        }
        Some(Some(()))
    }

    /// What can be done with it now, as Linux's poll says it.
    pub fn ready(&self, i: usize) -> u32 {
        const IN: u32 = 1;
        const OUT: u32 = 4;
        const FAILED: u32 = 8;
        const ENDED: u32 = 0x10;
        const OTHER_ENDED: u32 = 0x2000;
        let s = &self.slots[i];
        let failed = if s.error != 0 { FAILED } else { 0 };
        if let Some(q) = &s.queue {
            return failed | if s.wants_room { 0 } else { OUT } | if q.is_empty() && failed == 0 { 0 } else { IN };
        }
        if s.sort == Use::Door {
            return if s.inside > 0 { IN } else { 0 };
        }
        let Some(h) = s.handle else { return OUT | ENDED };
        let socket = s.set.get::<tcp::Socket>(h);
        if s.state == State::SynSent {
            return 0;
        }
        let reads = !s.stopped && matches!(s.state, State::SynReceived | State::Established | State::FinWait1 | State::FinWait2);
        let writes = matches!(s.state, State::Established | State::CloseWait);
        let mut now = failed;
        if s.unread > 0 || !reads {
            now |= IN;
        }
        if !reads {
            now |= OTHER_ENDED;
        }
        if !writes || HALF - socket.send_queue() >= HALF / 4 {
            now |= OUT;
        }
        if !reads && !writes {
            now |= ENDED;
        }
        now
    }

    /// What went wrong since it was asked last, or 0.
    pub fn error(&mut self, i: usize) -> isize {
        core::mem::take(&mut self.slots[i].error)
    }

    pub fn names(&self, i: usize) -> (Address, Address) {
        (self.slots[i].local, self.slots[i].remote)
    }

    /// Whether a connection is still on its way.
    pub fn connecting(&self, i: usize) -> bool {
        self.slots[i].state == State::SynSent && self.slots[i].handle.is_some()
    }

    /// Whether others may knock there.
    pub fn listens(&self, i: usize) -> bool {
        self.slots[i].sort == Use::Door
    }

    /// Whether somebody is still at the other end.
    pub fn talks(&self, i: usize) -> bool {
        self.slots[i].handle.is_some() && self.slots[i].state != State::Closed
    }

    pub fn connected(&self, i: usize) -> bool {
        self.slots[i].handle.is_some()
    }

    /// How much waits to be read.
    pub fn unread(&self, i: usize) -> usize {
        match &self.slots[i].queue {
            Some(q) => q.first().map_or(0, |(_, _, [a, b])| a.len() + b.len()),
            None => self.slots[i].unread,
        }
    }

    /* ---------- the card ---------- */

    fn tell(&mut self, i: usize) {
        if !core::mem::replace(&mut self.slots[i].new, true) {
            self.news.push(i);
        }
    }

    /// The next socket that has something new.
    pub fn news(&mut self) -> Option<usize> {
        let i = self.news.pop()?;
        self.slots[i].new = false;
        Some(i)
    }

    fn later(&mut self, i: usize) {
        if !core::mem::replace(&mut self.slots[i].busy, true) {
            self.busy.push(i);
        }
    }

    /// Lets a connection send what it may send now.
    fn serve(&mut self, i: usize, by: By) {
        if self.slots[i].handle.is_none() {
            return;
        }
        self.wire.now = self.home.now();
        self.wire.full = false;
        self.slots[i].stamp(self.wire.now);
        loop {
            if self.home.enough() {
                self.later(i);
                break;
            }
            let mut port = Port { came: None, wire: &mut self.wire };
            if self.face.poll_egress(instant(port.wire.now), &mut port, &mut self.slots[i].set) == PollResult::None {
                if self.wire.full {
                    self.full = true;
                    self.later(i);
                }
                break;
            }
        }
        self.look(i, by);
    }

    /// Sees what became of a connection: who has to hear of it, and when it wants to be looked at again.
    fn look(&mut self, i: usize, by: By) {
        let now = self.wire.now;
        let s = &mut self.slots[i];
        let Some(h) = s.handle else { return };
        let socket = s.set.get::<tcp::Socket>(h);
        let (state, unread, gone) = (socket.state(), socket.recv_queue(), socket.remote_endpoint().is_none());
        let room = s.wants_room && HALF - socket.send_queue() >= HALF / 4;
        let was = core::mem::replace(&mut s.state, state);
        if s.sort == Use::Knock {
            match state {
                State::Listen | State::Closed => return self.release_knock(i),
                State::SynReceived => {}
                _ => {
                    (s.sort, s.until) = (Use::Inside, u64::MAX);
                    let door = s.door;
                    self.slots[door].knocking -= 1;
                    self.slots[door].inside += 1;
                    self.tell(door);
                }
            }
        }
        let s = &mut self.slots[i];
        if state == State::Closed && was != State::Closed && s.error == 0 {
            s.error = match (was, by) {
                (State::LastAck | State::Closing | State::TimeWait, _) | (_, By::Us) => 0,
                (State::SynSent, By::Them) => REFUSED,
                (_, By::Them) => RESET,
                (_, By::Clock) => TIMED_OUT,
            };
        }
        let news = state != was || unread > s.unread || room;
        s.unread = unread;
        s.wants_room &= !room;
        if s.sort == Use::Left && state == State::Closed && gone {
            return self.release(i);
        }
        // What was sent, and not acknowledged, is owed. Whoever asks now and then whether the other is there always waits.
        let owes = s.alive.is_some() || self.slots[i].set.get::<tcp::Socket>(h).send_queue() > 0 || matches!(state, State::SynSent | State::SynReceived | State::FinWait1 | State::Closing | State::LastAck);
        let s = &mut self.slots[i];
        if owes && !s.owes || by == By::Them {
            s.heard = now;
        }
        s.owes = owes;
        let until = s.gives_up().min(if s.sort == Use::Left { s.until } else { u64::MAX });
        if news {
            self.tell(i);
        }
        let at = match self.face.poll_at(instant(now), &self.slots[i].set) {
            Some(t) => (t.total_micros() as u64).saturating_mul(1000).max(now + SECOND / 1000), // what could be done now is done
            None => u64::MAX,
        };
        let at = at.min(until);
        self.when[i] = at;
        self.earliest = self.earliest.min(at);
    }

    /// A packet for a connection.
    fn came(&mut self, i: usize, packet: &[u8]) {
        let mut port = Port { came: Some(packet), wire: &mut self.wire };
        self.slots[i].stamp(port.wire.now);
        let _: PollIngressSingleResult = self.face.poll_ingress_single(instant(port.wire.now), &mut port, &mut self.slots[i].set);
        // What it made of it is seen first, so that the reason is right.
        self.look(i, By::Them);
        if self.slots[i].handle.is_some() {
            self.serve(i, By::Clock);
        }
    }

    /// Something that belongs to nobody here gets the answer it deserves, if any.
    fn strange(&mut self, packet: &[u8]) {
        let mut port = Port { came: Some(packet), wire: &mut self.wire };
        self.face.poll_ingress_single(instant(port.wire.now), &mut port, &mut self.nobody);
        self.face.poll_egress(instant(self.wire.now), &mut Port { came: None, wire: &mut self.wire }, &mut self.nobody);
    }

    fn take(&mut self, frame: &[u8]) {
        if frame.len() < wire::HEAD || frame[0] & 1 == 0 && frame[..6] != self.wire.me {
            return;
        }
        let bytes = &frame[wire::HEAD..];
        match u16::from_be_bytes([frame[12], frame[13]]) {
            0x0806 => return self.wire.heard(bytes),
            0x0800 => {}
            _ => return,
        }
        let Ok(p) = Ipv4Packet::new_checked(bytes) else { return };
        if p.version() != 4 || p.header_len() < 20 || !p.verify_checksum() {
            return;
        }
        let (from, to, me) = (p.src_addr(), p.dst_addr(), self.wire.place.address);
        let whole = &bytes[..p.total_len() as usize];
        let body = p.payload();
        let sort = u8::from(p.next_header());
        if sort == 17 {
            // Whoever has no address yet is told about one whatever address is on it.
            if body.len() >= udp::HEAD && body[2..4] == dhcp::OURS.to_be_bytes() && body[..2] == dhcp::THEIRS.to_be_bytes() {
                return self.address(from, to, body);
            }
        }
        let many = to.is_multicast() || self.wire.place.is_everyone(to);
        if me == NOWHERE || to != me && !many || from.is_multicast() || from.is_broadcast() || from.is_unspecified() || from.is_loopback() || from == me {
            return;
        }
        let in_pieces = p.more_frags() || p.frag_offset() != 0;
        match sort {
            17 if in_pieces => {
                let key = (from, to, p.ident());
                if let Some(n) = udp::add_piece(self.pieces, self.wire.now, key, p.frag_offset() as usize, p.more_frags(), body) {
                    let whole = unsafe { &*(self.pieces[n].whole() as *const [u8]) }; // stays as it is until the next piece
                    self.datagram(from, to, whole, many);
                }
            }
            _ if in_pieces => {} // nobody cuts connections into pieces: both sides say what fits
            17 => self.datagram(from, to, body, many),
            6 if to == me && body.len() >= 20 => {
                let (from, to) = ((from, u16::from_be_bytes([body[0], body[1]])), (to, u16::from_be_bytes([body[2], body[3]])));
                let first = body[13] & 0b1_0111 == 0b10; // SYN, and none of FIN, RST and ACK
                match self.talk(from, to) {
                    // A new one with the same ends, while the old one only waits for stray packets.
                    Some(i) if first && self.slots[i].state == State::TimeWait && self.slots[i].sort == Use::Left => self.release(i),
                    Some(i) => return self.came(i, whole),
                    None => {}
                }
                match self.door(to) {
                    Some(d) if first => self.knock(d, from, to, whole),
                    _ => self.strange(whole),
                }
            }
            1 if body.len() >= 36 && body[..2] == [3, 4] => self.narrow(body),
            1 => self.strange(whole),
            2 => {
                // A switch asks who listens. The answer is due within so many tenths of a second.
                if let [0x11, within, ..] = *body {
                    self.asked = (self.wire.now, self.wire.now + within as u64 * SECOND / 10 + SECOND);
                }
                self.strange(whole);
            }
            _ => {}
        }
    }

    /// A router says that a packet of ours was too large for its way, and quotes how that began.
    fn narrow(&mut self, body: &[u8]) {
        let half = |k: usize| u16::from_be_bytes([body[k], body[k + 1]]);
        let ip = |k: usize| Ipv4Address::new(body[k], body[k + 1], body[k + 2], body[k + 3]);
        if body[8] != 0x45 || body[17] != 6 {
            return;
        }
        if let Some(i) = self.talk((ip(24), half(30)), (ip(20), half(28)))
            && let s = &mut self.slots[i]
            && let Some(h) = s.handle
        {
            s.set.get_mut::<tcp::Socket>(h).narrow(half(6) as usize, u32::from_be_bytes([body[32], body[33], body[34], body[35]]));
        }
    }

    fn address(&mut self, from: Ipv4Address, to: Ipv4Address, body: &[u8]) {
        let Some(body) = udp::right(from, to, body) else { return };
        let luck = self.home.luck();
        if self.dhcp.heard(body, self.wire.now, luck, self.wire.me) {
            self.moved();
        }
    }

    /// The place may be another now.
    fn moved(&mut self) {
        let place = self.dhcp.place;
        self.changed += 1;
        if self.wire.place == place {
            return;
        }
        let same = self.wire.place.address == place.address;
        self.wire.moved(place);
        let groups = |net: &mut Self, join: bool| {
            for i in 0..SOCKETS {
                let g = net.slots[i].group;
                if net.slots[i].sort == Use::Udp && g != NOWHERE {
                    let _ = if join { net.face.join_multicast_group(g) } else { net.face.leave_multicast_group(g) };
                }
            }
        };
        groups(self, false);
        self.face.update_ip_addrs(|all| {
            all.clear();
            if place.address != NOWHERE {
                let _ = all.push(IpCidr::Ipv4(Ipv4Cidr::new(place.address, place.mask.to_bits().leading_ones() as u8)));
            }
        });
        if place.address != NOWHERE {
            groups(self, true);
            self.wire.announce();
            self.time.begin(self.wire.now);
        }
        if !same {
            // Connections from the old address find out, and end.
            (0..SOCKETS).filter(|i| self.slots[*i].handle.is_some()).for_each(|i| self.when[i] = 0);
            self.earliest = 0;
        }
    }

    fn datagram(&mut self, from: Ipv4Address, to: Ipv4Address, body: &[u8], many: bool) {
        let Some(data) = udp::right(from, to, body) else { return };
        let port = |at: usize| u16::from_be_bytes([body[at], body[at + 1]]);
        let (from, to, me) = ((from, port(0)), (to, port(2)), self.wire.place.address);
        if from.1 == time::PORT && to.1 == self.time.port && to.1 != 0 {
            let now = self.wire.now;
            if let Some(date) = self.time.heard(from.0, data, now) {
                self.date = Some((date, now));
            }
            return;
        }
        let fits = move |s: &Slot| {
            s.sort == Use::Udp && s.local.1 == to.1 && (s.local.0 == NOWHERE || s.local.0 == to.0 || many && s.remote.1 != 0 && s.local.0 == me) && (s.remote.1 == 0 || s.remote == from)
        };
        let mut next = if many {
            self.chain(to.1 as u64).next()
        } else {
            // The one that is most sure that it is meant.
            self.chain(to.1 as u64).filter(|i| fits(&self.slots[*i])).max_by_key(|i| (self.slots[*i].remote.1 != 0, self.slots[*i].local.0 != NOWHERE))
        };
        while let Some(i) = next {
            next = Some(self.slots[i].next).filter(|n| many && *n != NONE);
            if fits(&self.slots[i]) && self.slots[i].queue.as_mut().unwrap().put(from, to.0, data) {
                self.tell(i);
            }
        }
    }

    /// What time it is, once others have said so: nanoseconds since 1970, and at which of ours.
    pub fn date(&mut self) -> Option<(u64, u64)> {
        self.date.take()
    }

    /// Where we are, and whom to ask for names.
    pub fn place(&self) -> (Place, [Ipv4Address; dhcp::SERVERS]) {
        (self.wire.place, self.dhcp.names)
    }

    pub fn card_address(&self) -> [u8; 6] {
        self.wire.me
    }

    pub fn is_up(&self) -> bool {
        self.up
    }

    pub fn neighbours(&self) -> impl Iterator<Item = (Ipv4Address, [u8; 6])> {
        self.wire.known()
    }

    /// Does what there is to do now, as long as `Home` lets it.
    pub fn tick(&mut self, up: bool) {
        let now = self.home.now();
        self.wire.now = now;
        (self.more, self.full) = (false, false);
        if up != self.up {
            self.up = up;
            let luck = self.home.luck();
            self.dhcp.link(up, now, luck);
        }
        // When frames alone filled the visit before, those who want to send go first in this one.
        let sends_first = core::mem::take(&mut self.starved);
        loop {
            if self.home.enough() || sends_first {
                self.more = true;
                break;
            }
            let Some(frame) = self.card.frame() else { break };
            let frame = unsafe { &*(frame as *const [u8]) }; // it stays until `seen`, and nothing below touches the card's half
            self.wire.now = self.home.now();
            self.take(frame);
            self.card.seen();
        }
        if now >= self.earliest {
            self.earliest = u64::MAX;
            for i in 0..SOCKETS {
                if self.when[i] <= now {
                    self.when[i] = u64::MAX;
                    self.later(i);
                } else {
                    self.earliest = self.earliest.min(self.when[i]);
                }
                if self.slots[i].wants_room && self.slots[i].sort == Use::Udp {
                    self.slots[i].wants_room = false;
                    self.tell(i);
                }
            }
        }
        for n in 0..self.busy.size {
            if self.home.enough() {
                self.starved = n == 0;
                break;
            }
            let Some(i) = self.busy.pop() else { break };
            self.slots[i].busy = false;
            let s = &mut self.slots[i];
            if let Some(h) = s.handle && now >= s.gives_up().min(if s.sort == Use::Left { s.until } else { u64::MAX }) {
                s.set.get_mut::<tcp::Socket>(h).abort();
                (s.error, s.heard) = (TIMED_OUT, now);
                s.until = s.until.max(now + SECOND);
            }
            self.serve(i, By::Clock);
        }
        if now >= self.asked.0 {
            self.face.poll_egress(instant(now), &mut Port { came: None, wire: &mut self.wire }, &mut self.nobody);
            self.asked.0 = if now < self.asked.1 { now + SECOND / 5 } else { u64::MAX };
        }
        let (slots, when, place) = (&mut self.slots, &mut self.when, self.wire.place);
        self.wire.tick(|lost| {
            for (s, when) in slots.iter_mut().zip(when.iter_mut()) {
                if s.sort == Use::Talk && s.state == State::SynSent && place.next(s.remote.0) == Some(lost) {
                    s.set.get_mut::<tcp::Socket>(s.handle.unwrap()).abort();
                    (s.error, *when, self.earliest) = (NO_WAY, 0, 0);
                }
            }
        });
        if now >= self.dhcp.next {
            let (luck, me, before) = (self.home.luck(), self.wire.me, self.dhcp.place);
            let mut packet = [0; wire::PACKET];
            let size = self.dhcp.tick(now, luck, me, &mut packet[28..]);
            if let Some(size) = size {
                self.dhcp.wrap(&mut packet, size);
                self.wire.to_all(&packet[..28 + size]);
            }
            if self.dhcp.place != before {
                self.moved();
            }
        }
        if self.up && self.wire.place.address != NOWHERE && now >= self.time.next {
            let luck = self.home.luck();
            if let Ok(port) = self.any_port(|net, p| net.chain(p as u64).next().is_none())
                && let Some((ask, whom)) = self.time.tick(now, luck, port, &self.dhcp.times)
            {
                let from = (self.wire.place.address, port);
                self.wire.packet(28 + ask.len(), |b| {
                    b[28..].copy_from_slice(&ask);
                    udp::wrap(b, from, (whom, time::PORT), 64);
                    Some(())
                });
            }
        }
    }

    /// When `tick` has to be called at the latest.
    pub fn until(&self) -> u64 {
        if self.more {
            return 0;
        }
        if self.busy.size > 0 {
            return if self.full { self.wire.now + WAIT } else { 0 };
        }
        let time = if self.up && self.wire.place.address != NOWHERE { self.time.next } else { u64::MAX };
        self.earliest.min(self.asked.0).min(self.wire.until()).min(self.dhcp.next).min(time)
    }
}

impl<H: Home, I: Coming, O: Going> Net<H, I, O> {
    /// Goes through all lists and stops the machine when one is wrong. Only for trying.
    pub fn audit(&self) {
        let count = |f: &dyn Fn(&Slot) -> bool| self.slots.iter().filter(|s| f(s)).count();
        assert_eq!(count(&|s| s.sort == Use::Free), self.free.size, "free sockets");
        let mut stand = 0;
        for c in 0..CHAINS {
            let mut i = self.chains[c];
            while i != NONE {
                assert!(self.chain_of(i) == c && self.slots[i].sort != Use::Free, "a socket in a wrong chain");
                (i, stand) = (self.slots[i].next, stand + 1);
            }
        }
        assert_eq!(stand, count(&|s| s.sort != Use::Free && s.local.1 != 0), "sockets in chains");
        for (i, s) in self.slots.iter().enumerate() {
            let own = |sort: Use| count(&|x| x.sort == sort && x.door == i);
            assert!(s.sort != Use::Door || s.inside == own(Use::Inside) && s.knocking == own(Use::Knock), "who is at a door");
            assert_eq!(s.handle.is_some(), matches!(s.sort, Use::Knock | Use::Inside | Use::Talk | Use::Left), "a connection without its part");
            assert_eq!(s.queue.is_some(), s.sort == Use::Udp, "datagrams without a queue");
        }
        assert_eq!(count(&|s| s.busy), self.busy.size, "the line of the busy");
        assert_eq!(count(&|s| s.new), self.news.size, "the line of news");
    }

    /// How many sockets there are, and how many blocks are free again.
    pub fn in_use(&self) -> (usize, usize) {
        (SOCKETS - self.free.size, self.blocks_free)
    }
}

/// A card without room has some again after this time: at 1 Gbit/s it sends 8 frames meanwhile.
const WAIT: u64 = 100_000;

/// On whose account something changed.
#[derive(Clone, Copy, PartialEq)]
enum By {
    Us,
    Them,
    Clock,
}

fn instant(ns: u64) -> Instant {
    Instant::from_micros((ns / 1000) as i64)
}

#[cfg(test)]
impl<H: Home, I: Coming, O: Going> std::fmt::Debug for Net<H, I, O> {
    fn fmt(&self, f: &mut std::fmt::Formatter) -> std::fmt::Result {
        writeln!(f, "now {} until {} more {} busy {} earliest {}", self.home.now(), self.until(), self.more, self.busy.size, self.earliest)?;
        for (i, s) in self.slots.iter().enumerate().filter(|(_, s)| s.sort != Use::Free).take(12) {
            writeln!(f, "  {i} {:?} {:?} {:?}-{:?} unread {} error {} when {} busy {} {:?}", s.sort, s.state, s.local, s.remote, s.unread, s.error, self.when[i], s.busy, s.handle.map(|h| { let t = s.set.get::<tcp::Socket>(h); (t.send_queue(), t.state()) }))?;
        }
        Ok(())
    }
}
