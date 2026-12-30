//! The address that people and spokes use belongs to whichever of two hubs leads. The server says in a file whether that is
//! this one, as on Docker, where server/sharedaddress.go does what is done here. It may not change the network itself.
use crate::{grave, net, say, sys};
use std::fs::File;
use std::io::{Error, Read, Result};
use std::net::Ipv4Addr;
use std::os::fd::{AsRawFd, OwnedFd};
use std::os::unix::fs::OpenOptionsExt;
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

const WISH: &str = "/data/hub/address"; // leaderAddress in server/pair.go
const LASTS: u64 = 20; // seconds. A server that hangs must not keep it
const FORCE: Duration = Duration::from_secs(60); // the leader takes it even if another machine still answers there
const ANNOUNCE: Duration = Duration::from_secs(30);

/// Which card we are at, and where.
#[derive(Clone, Copy, PartialEq, Debug)]
pub struct Here {
    pub card: i32,
    pub me: [u8; 6],
    pub address: Ipv4Addr,
    pub mask: Ipv4Addr,
}

#[derive(PartialEq, Debug)]
struct Wish {
    address: Ipv4Addr,
    hold: bool, // this machine leads. Or else: only while nobody else has it
}

/// {"address":"192.168.1.9","mode":"hold","at":1767110400}, and nothing that is old or makes no sense.
fn wish(text: &str, now: u64) -> Option<Wish> {
    let word = |name: &str| text.split_once(&format!("\"{name}\":\""))?.1.split_once('"').map(|(w, _)| w);
    let at: u64 = text.split_once("\"at\":")?.1.split(|c: char| !c.is_ascii_digit()).next()?.parse().ok()?;
    let address: Ipv4Addr = word("address")?.parse().ok()?;
    let mode = word("mode")?;
    (at.abs_diff(now) <= LASTS && address.is_private() && matches!(mode, "hold" | "spare")).then_some(Wish { address, hold: mode == "hold" })
}

/// Only an address of our own network, and not one that means something else there.
fn fits(a: Ipv4Addr, here: &Here) -> bool {
    let (a, own, mask) = (a.to_bits(), here.address.to_bits(), here.mask.to_bits());
    mask != u32::MAX && a & mask == own & mask && a != own && a & !mask != 0 && a | mask != u32::MAX
}

pub fn run() {
    let mut held: Option<(Ipv4Addr, Here)> = None;
    let mut wanted: Option<Instant> = None;
    let mut announced = Instant::now();
    loop {
        std::thread::sleep(Duration::from_secs(2));
        let now = SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_secs();
        let here = *net::HERE.lock().unwrap_or_else(|e| e.into_inner());
        let want = read().and_then(|text| wish(&text, now)).zip(here).filter(|(w, here)| fits(w.address, here));
        if let Some((address, place)) = held {
            if want.as_ref().is_some_and(|(w, here)| w.address == address && *here == place) {
                if announced.elapsed() > ANNOUNCE {
                    announced = Instant::now();
                    announce(&place, address);
                }
                continue;
            }
            say!("the shared address {address} is let go");
            if let Err(e) = change(&place, address, false) {
                grave!("the shared address stays: {e}"); // the card may be gone, and the address with it
            }
            held = None;
        }
        let Some((want, here)) = want else {
            wanted = None;
            continue;
        };
        let since = *wanted.get_or_insert_with(Instant::now);
        match taken(&here, want.address) {
            Ok(true) if !want.hold || since.elapsed() < FORCE => continue,
            Err(e) => {
                grave!("who has the shared address? {e}");
                continue;
            }
            _ => {}
        }
        match change(&here, want.address, true) {
            Ok(()) => {
                say!("the shared address {} is here", want.address);
                announce(&here, want.address);
                (held, announced) = (Some((want.address, here)), Instant::now());
            }
            Err(e) => grave!("the shared address: {e}"),
        }
    }
}

/// The folder is the server's, so what is there may be anything.
fn read() -> Option<String> {
    let file = File::options().read(true).custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK).open(WISH).ok()?;
    let mut text = String::new();
    file.metadata().ok()?.is_file().then(|| file.take(1000).read_to_string(&mut text))?.ok()?;
    Some(text)
}

/// Puts the address on the card beside its own, or takes it away.
fn change(here: &Here, address: Ipv4Addr, add: bool) -> Result<()> {
    let s = sys::own(unsafe { libc::socket(libc::AF_NETLINK, libc::SOCK_RAW | libc::SOCK_CLOEXEC, libc::NETLINK_ROUTE) })?;
    let (kind, more) = if add { (libc::RTM_NEWADDR, libc::NLM_F_CREATE | libc::NLM_F_REPLACE) } else { (libc::RTM_DELADDR, 0) };
    let mut b = vec![];
    b.extend(40u32.to_ne_bytes());
    b.extend(kind.to_ne_bytes());
    b.extend(((libc::NLM_F_REQUEST | libc::NLM_F_ACK | more) as u16).to_ne_bytes());
    b.extend([0; 8]);
    b.extend([libc::AF_INET as u8, 32, 0, 0]);
    b.extend(here.card.to_ne_bytes());
    for what in [libc::IFA_LOCAL, libc::IFA_ADDRESS] {
        b.extend(8u16.to_ne_bytes());
        b.extend(what.to_ne_bytes());
        b.extend(address.octets());
    }
    sys::done(unsafe { libc::send(s.as_raw_fd(), b.as_ptr().cast(), b.len(), 0) } as i64)?;
    let mut back = [0u8; 512];
    let size = sys::done(unsafe { libc::recv(s.as_raw_fd(), back.as_mut_ptr().cast(), back.len(), 0) } as i64)?;
    match back[..size as usize].get(16..20).map(|e| i32::from_ne_bytes(e.try_into().unwrap())) {
        Some(0) => Ok(()),
        Some(e) => Err(Error::from_raw_os_error(-e)),
        None => Err(Error::other("the kernel's answer is cut short")),
    }
}

fn arp(here: &Here) -> Result<(OwnedFd, libc::sockaddr_ll)> {
    let arp = (libc::ETH_P_ARP as u16).to_be();
    let s = sys::own(unsafe { libc::socket(libc::AF_PACKET, libc::SOCK_DGRAM | libc::SOCK_CLOEXEC, arp as i32) })?;
    let mut to = unsafe { std::mem::zeroed::<libc::sockaddr_ll>() };
    (to.sll_family, to.sll_protocol, to.sll_ifindex, to.sll_halen, to.sll_addr) = (libc::AF_PACKET as u16, arp, here.card, 6, [255, 255, 255, 255, 255, 255, 0, 0]);
    sys::done(unsafe { libc::bind(s.as_raw_fd(), (&raw const to).cast(), size_of_val(&to) as u32) })?;
    Ok((s, to))
}

/// "Who has `whom`? Tell `from`."
fn question(me: [u8; 6], from: Ipv4Addr, whom: Ipv4Addr) -> [u8; 28] {
    let mut b = [0; 28];
    b[..8].copy_from_slice(&[0, 1, 8, 0, 6, 4, 0, 1]);
    b[8..14].copy_from_slice(&me);
    b[14..18].copy_from_slice(&from.octets());
    b[24..].copy_from_slice(&whom.octets());
    b
}

/// Another machine has it, or is about to take it as we are.
fn is_theirs(b: &[u8], me: [u8; 6], address: Ipv4Addr) -> bool {
    let a = address.octets();
    b.len() >= 28 && b[..6] == [0, 1, 8, 0, 6, 4] && b[8..14] != me && (b[14..18] == a || b[14..18] == [0; 4] && b[24..28] == a)
}

fn taken(here: &Here, address: Ipv4Addr) -> Result<bool> {
    let (s, to) = arp(here)?;
    let ask = question(here.me, Ipv4Addr::UNSPECIFIED, address);
    let mut b = [0u8; 100];
    for _ in 0..3 {
        sys::done(unsafe { libc::sendto(s.as_raw_fd(), ask.as_ptr().cast(), ask.len(), 0, (&raw const to).cast(), size_of_val(&to) as u32) } as i64)?;
        let end = Instant::now() + Duration::from_millis(700);
        while let left @ 1.. = end.saturating_duration_since(Instant::now()).as_millis() as i32 {
            let mut one = libc::pollfd { fd: s.as_raw_fd(), events: libc::POLLIN, revents: 0 };
            if sys::done(unsafe { libc::poll(&mut one, 1, left) })? == 0 {
                break;
            }
            let size = sys::done(unsafe { libc::recv(s.as_raw_fd(), b.as_mut_ptr().cast(), b.len(), 0) } as i64)?;
            if is_theirs(&b[..size as usize], here.me, address) {
                return Ok(true);
            }
        }
    }
    Ok(false)
}

/// The others must not keep the old machine in mind.
fn announce(here: &Here, address: Ipv4Addr) {
    let tell = || -> Result<()> {
        let (s, to) = arp(here)?;
        let b = question(here.me, address, address);
        for _ in 0..2 {
            sys::done(unsafe { libc::sendto(s.as_raw_fd(), b.as_ptr().cast(), b.len(), 0, (&raw const to).cast(), size_of_val(&to) as u32) } as i64)?;
        }
        Ok(())
    };
    if let Err(e) = tell() {
        grave!("the shared address is not announced: {e}");
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_wish_is_read() {
        let at = Ipv4Addr::new(192, 168, 1, 9);
        let text = r#"{"address":"192.168.1.9","mode":"hold","at":1000}"#;
        assert_eq!(wish(text, 1015), Some(Wish { address: at, hold: true }));
        assert_eq!(wish(&(text.replace("hold", "spare") + "\n"), 990), Some(Wish { address: at, hold: false }));
        assert!(wish(&text.replace("1000}", r#"1000,"more":"5"}"#), 1000).is_some(), "a word added later changes nothing");
        for (bad, now) in [(text.to_string(), 1021), (text.replace("hold", ""), 1000), (text.replace("192.168.1.9", "8.8.8.8"), 1000), (text.replace("1000", "x"), 1000), (String::new(), 0), ("\"at\":".into(), 0)] {
            assert_eq!(wish(&bad, now), None, "{bad}");
        }
        let here = Here { card: 1, me: [0; 6], address: Ipv4Addr::new(192, 168, 0, 4), mask: Ipv4Addr::new(255, 255, 254, 0) };
        for (last, good) in [([192, 168, 1, 9], true), ([192, 168, 0, 4], false), ([192, 168, 0, 0], false), ([192, 168, 1, 255], false), ([192, 168, 2, 9], false)] {
            assert_eq!(fits(last.into(), &here), good, "{last:?}");
        }
    }

    #[test]
    fn another_machine_is_noticed() {
        let (me, other, at) = ([2; 6], [4; 6], Ipv4Addr::new(10, 0, 0, 9));
        assert!(is_theirs(&question(other, at, Ipv4Addr::new(10, 0, 0, 1)), me, at), "it has the address");
        assert!(is_theirs(&question(other, Ipv4Addr::UNSPECIFIED, at), me, at), "it asks for it too");
        assert!(!is_theirs(&question(me, Ipv4Addr::UNSPECIFIED, at), me, at), "that is us");
        assert!(!is_theirs(&question(other, Ipv4Addr::new(10, 0, 0, 1), at), me, at), "it only wants to talk to it");
        assert!(!is_theirs(&[0; 10], me, at));
    }
}
