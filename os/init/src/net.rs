//! Keeps the machine in the network of the house: an address from the router, who knows names, and the time.
//!
//! shortcut: one cable at a time, and only with a router that gives addresses; add fixed ones when a home needs them.
use crate::dhcp::{self, Dhcp, NOWHERE, Place, SECOND, Step};
use crate::shared::Here;
use crate::time::Time;
use crate::{grave, say, sys};
use std::fs;
use std::io::Result;
use std::net::{Ipv4Addr, SocketAddr, UdpSocket};
use std::os::fd::{AsRawFd, OwnedFd};
use std::path::Path;
use std::sync::Mutex;
use std::sync::atomic::{AtomicBool, Ordering::Relaxed};

/// Where programs read who knows names. /etc/resolv.conf leads here.
const NAMES: &str = "/run/resolv.conf";
/// The clock was set by others, and not only from what we remember.
pub static CLOCK_KNOWN: AtomicBool = AtomicBool::new(false);
pub static HERE: Mutex<Option<Here>> = Mutex::new(None);

struct Card {
    name: String,
    number: i32,
    me: [u8; 6],
}

fn cards() -> Vec<Card> {
    let mut all = vec![];
    for e in fs::read_dir("/sys/class/net").into_iter().flatten().flatten() {
        let read = |file: &str| fs::read_to_string(e.path().join(file)).ok().map(|s| s.trim().to_owned());
        let (Some(kind), Some(number), Some(me)) = (read("type"), read("ifindex").and_then(|n| n.parse().ok()), read("address")) else { continue };
        let me: Vec<u8> = me.split(':').filter_map(|b| u8::from_str_radix(b, 16).ok()).collect();
        let (Ok(me), true) = (me.try_into(), kind == "1" && e.path().join("device").exists()) else { continue };
        all.push(Card { name: e.file_name().to_string_lossy().into_owned(), number, me });
    }
    all.sort_by_key(|c| c.number);
    all
}

fn plugged(card: &Card) -> bool {
    fs::read_to_string(Path::new("/sys/class/net").join(&card.name).join("carrier")).is_ok_and(|c| c.trim() == "1")
}

struct Net {
    talk: OwnedFd, // for asking the kernel; nothing is sent there
}

/// What the kernel wants to know about a card, in its own order.
#[repr(C)]
struct Ask {
    name: [u8; 16],
    body: [u8; 24],
}

impl Net {
    fn ask(&self, card: &str, what: u32, body: &[u8]) -> Result<()> {
        let mut ask = Ask { name: [0; 16], body: [0; 24] };
        ask.name[..card.len()].copy_from_slice(card.as_bytes());
        ask.body[..body.len()].copy_from_slice(body);
        sys::done(unsafe { libc::ioctl(self.talk.as_raw_fd(), what as _, &ask) }).map(drop)
    }

    fn up(&self, card: &str) -> Result<()> {
        self.ask(card, 0x8914, &((libc::IFF_UP | libc::IFF_MULTICAST | libc::IFF_BROADCAST) as i16).to_ne_bytes())
    }

    /// Changes where the machine is. Taking an address away takes its ways along.
    fn place(&self, card: &str, place: Place) -> Result<()> {
        self.ask(card, 0x8916, &address(NOWHERE))?;
        if place.address == NOWHERE {
            return Ok(());
        }
        self.ask(card, 0x8916, &address(place.address))?;
        self.ask(card, 0x891c, &address(place.mask))?;
        let Some(router) = place.router else { return Ok(()) };
        let mut way = unsafe { std::mem::zeroed::<libc::rtentry>() };
        let to = |a| unsafe { std::mem::transmute::<[u8; 16], libc::sockaddr>(address(a)) };
        (way.rt_dst, way.rt_gateway, way.rt_genmask) = (to(NOWHERE), to(router), to(NOWHERE));
        way.rt_flags = libc::RTF_UP | libc::RTF_GATEWAY;
        sys::done(unsafe { libc::ioctl(self.talk.as_raw_fd(), 0x890b, &way) }).map(drop)
    }
}

fn address(a: Ipv4Addr) -> [u8; 16] {
    let mut b = [0; 16];
    b[..2].copy_from_slice(&(libc::AF_INET as u16).to_ne_bytes());
    b[4..8].copy_from_slice(&a.octets());
    b
}

/// Hears whole packets, because a machine without an address is not given any. A filter in the kernel lets only a router's
/// answers through, or every picture of every camera would be copied for us.
fn ear(card: &Card) -> Result<OwnedFd> {
    let ear = sys::own(unsafe { libc::socket(libc::AF_PACKET, libc::SOCK_DGRAM | libc::SOCK_CLOEXEC | libc::SOCK_NONBLOCK, 0) })?;
    let op = |code, jt, jf, k| libc::sock_filter { code, jt, jf, k };
    let mut only = [
        op(0x30, 0, 0, 9),                      // the kind of packet
        op(0x15, 0, 4, 17),                     // a datagram
        op(0xb1, 0, 0, 0),                      // how long its head is
        op(0x48, 0, 0, 2),                      // to which door
        op(0x15, 0, 1, dhcp::OURS as u32),
        op(0x06, 0, 0, 0xffff),
        op(0x06, 0, 0, 0),
    ];
    let only = libc::sock_fprog { len: only.len() as u16, filter: only.as_mut_ptr() };
    let size = size_of_val(&only) as u32;
    sys::done(unsafe { libc::setsockopt(ear.as_raw_fd(), libc::SOL_SOCKET, libc::SO_ATTACH_FILTER, (&raw const only).cast(), size) })?;
    sys::done(unsafe { libc::bind(ear.as_raw_fd(), (&raw const *&everyone(card)).cast(), size_of::<libc::sockaddr_ll>() as u32) })?;
    Ok(ear)
}

fn everyone(card: &Card) -> libc::sockaddr_ll {
    let mut to = unsafe { std::mem::zeroed::<libc::sockaddr_ll>() };
    (to.sll_family, to.sll_protocol, to.sll_ifindex, to.sll_halen) = (libc::AF_PACKET as u16, (libc::ETH_P_IP as u16).to_be(), card.number, 6);
    to.sll_addr[..6].fill(0xff);
    to
}

/// Says when a cable goes in or out. What it says is not read: the state itself is.
fn cables() -> Result<OwnedFd> {
    let news = sys::own(unsafe { libc::socket(libc::AF_NETLINK, libc::SOCK_RAW | libc::SOCK_CLOEXEC | libc::SOCK_NONBLOCK, libc::NETLINK_ROUTE) })?;
    let mut to = unsafe { std::mem::zeroed::<libc::sockaddr_nl>() };
    (to.nl_family, to.nl_groups) = (libc::AF_NETLINK as u16, libc::RTMGRP_LINK as u32);
    sys::done(unsafe { libc::bind(news.as_raw_fd(), (&raw const to).cast(), size_of_val(&to) as u32) })?;
    Ok(news)
}

/// Runs for good. An error means: begin again.
pub fn keep() -> Result<()> {
    let net = Net { talk: sys::own(unsafe { libc::socket(libc::AF_INET, libc::SOCK_DGRAM | libc::SOCK_CLOEXEC, 0) })? };
    net.up("lo")?;
    let news = cables()?;
    let clock = UdpSocket::bind("0.0.0.0:0")?;
    clock.set_nonblocking(true)?;
    let mut time = Time::new();
    let mut now_on: Option<(Card, Dhcp, Option<OwnedFd>)> = None;
    let mut b = vec![0; 2048];
    loop {
        // Which cable? Cards may come later than us, too.
        if now_on.as_ref().is_none_or(|(card, ..)| !plugged(card)) {
            let all = cards();
            for card in &all {
                if let Err(e) = net.up(&card.name) {
                    grave!("{}: {e}", card.name); // the others may work
                }
            }
            let next = all.into_iter().find(plugged);
            match (&mut now_on, next) {
                (Some((old, dhcp, _)), next) if next.as_ref().is_none_or(|n| n.number == old.number) => {
                    if dhcp.step != Step::Off && next.is_none() {
                        say!("the cable is out");
                        dhcp.link(false, now(), sys::luck());
                    }
                }
                (old, Some(card)) => {
                    if let Some((old, ..)) = old {
                        here(None);
                        net.place(&old.name, Place::NONE)?;
                    }
                    say!("{} has a cable", card.name);
                    *old = Some((card, Dhcp::new(), None));
                }
                _ => {}
            }
        }
        let mut until = if now_on.is_none() { now() + SECOND } else { u64::MAX };
        if let Some((card, dhcp, ear_)) = &mut now_on {
            let (now, before) = (now(), dhcp.place);
            if dhcp.step == Step::Off && plugged(card) {
                dhcp.link(true, now, sys::luck());
            }
            if matches!(dhcp.step, Step::Off | Step::Have) && now < dhcp.next {
                *ear_ = None; // nothing is expected
            }
            if let Some(size) = dhcp.tick(now, sys::luck(), card.me, &mut b[28..]) {
                let ear = match ear_ {
                    Some(ear) => ear,
                    None => ear_.insert(ear(card)?),
                };
                dhcp.wrap(&mut b, size);
                let to = everyone(card);
                // What is lost is asked again anyway.
                unsafe { libc::sendto(ear.as_raw_fd(), b.as_ptr().cast(), 28 + size, 0, (&raw const to).cast(), size_of_val(&to) as u32) };
            }
            if let Some(ear) = ear_ {
                while let size @ 1.. = unsafe { libc::recv(ear.as_raw_fd(), b.as_mut_ptr().cast(), b.len(), 0) } {
                    if let Some(said) = dhcp::unwrap(&b[..size as usize]) {
                        dhcp.heard(said, now, sys::luck(), card.me);
                    }
                }
            }
            if dhcp.place != before {
                here(None);
                net.place(&card.name, dhcp.place)?;
                here((dhcp.place.address != NOWHERE).then_some(Here { card: card.number, me: card.me, address: dhcp.place.address, mask: dhcp.place.mask }));
                let names: String = dhcp.names.iter().filter(|n| **n != NOWHERE).map(|n| format!("nameserver {n}\n")).collect();
                fs::write(format!("{NAMES}.new"), names)?;
                fs::rename(format!("{NAMES}.new"), NAMES)?;
                match dhcp.place.address {
                    NOWHERE => say!("the address is gone"),
                    a => say!("our address is {a}"),
                }
                time.begin(now);
            }
            if dhcp.place.address != NOWHERE {
                if let Some((ask, whom)) = time.tick(now, sys::luck(), &dhcp.times) {
                    let _ = clock.send_to(&ask, (whom, crate::time::PORT));
                }
                until = until.min(time.next);
            }
            until = until.min(dhcp.next);
            if ear_.is_some() && matches!(dhcp.step, Step::Off | Step::Have) {
                until = now; // once more, to close it
            }
        }
        while let Ok((size, SocketAddr::V4(from))) = clock.recv_from(&mut b) {
            if let Some(real) = time.heard(*from.ip(), &b[..size], now()) {
                set(real)?;
            }
        }
        let wait = until.saturating_sub(now()).div_ceil(1_000_000).min(60_000) as i32;
        let ear = now_on.as_ref().and_then(|(.., e)| e.as_ref()).map_or(-1, |e| e.as_raw_fd());
        let mut all = [news.as_raw_fd(), clock.as_raw_fd(), ear].map(|fd| libc::pollfd { fd, events: libc::POLLIN, revents: 0 });
        unsafe { libc::poll(all.as_mut_ptr(), 3, wait) };
        while unsafe { libc::recv(news.as_raw_fd(), b.as_mut_ptr().cast(), b.len(), 0) } > 0 {}
    }
}

fn here(now: Option<Here>) {
    *HERE.lock().unwrap_or_else(|e| e.into_inner()) = now;
}

fn now() -> u64 {
    sys::up().as_nanos() as u64
}

/// Sets the clock: at once when it is far off, and else bit by bit, so that no moment comes twice.
fn set(real: u64) -> Result<()> {
    let is = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap_or_default().as_nanos() as i64;
    let off = real as i64 - is;
    let mut how = unsafe { std::mem::zeroed::<libc::timex>() };
    if off.unsigned_abs() > SECOND / 5 {
        jump(real)?;
        say!("the clock was {} ms off", off / 1_000_000);
    } else {
        (how.modes, how.offset) = (libc::ADJ_OFFSET_SINGLESHOT, off / 1000);
        sys::done(unsafe { libc::adjtimex(&mut how) })?;
    }
    // The kernel then keeps the chip's own clock right too, if there is one.
    how = unsafe { std::mem::zeroed() };
    (how.modes, how.maxerror, how.esterror) = (libc::ADJ_STATUS | libc::ADJ_MAXERROR | libc::ADJ_ESTERROR, 0, 0);
    sys::done(unsafe { libc::adjtimex(&mut how) })?;
    CLOCK_KNOWN.store(true, Relaxed);
    Ok(())
}

pub fn jump(to: u64) -> Result<()> {
    let to = libc::timespec { tv_sec: (to / SECOND) as _, tv_nsec: (to % SECOND) as _ };
    sys::done(unsafe { libc::clock_settime(libc::CLOCK_REALTIME, &to) }).map(drop)
}

/// Keeps it up for good, whatever happens.
pub fn run() {
    loop {
        match std::panic::catch_unwind(keep) {
            Ok(Err(e)) => grave!("network: {e}"),
            _ => grave!("network: a fault of ours"),
        }
        std::thread::sleep(std::time::Duration::from_secs(1));
    }
}

