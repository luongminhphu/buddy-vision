//! A stand-in Silicon Labs stick on a pty, with a small radio and a few devices behind it. It speaks ASH and EZSP
//! from the stick's side and shares no code with the program, so that the two are not wrong in the same way.

use std::collections::{BTreeMap, VecDeque};
use std::fs::File;
use std::io::{BufRead, BufReader, Read, Write};
use std::os::fd::{AsRawFd, FromRawFd};
use std::process::{Child, ChildStdin, Command, Stdio};
use std::sync::mpsc::{Receiver, channel};
use std::sync::{Arc, Mutex, MutexGuard};
use std::time::{Duration, Instant};

use serde_json::Value as Json;

pub const STICK: u64 = 0x00124B00AAAA0001;
const WELL_KNOWN: &[u8; 16] = b"ZigBeeAlliance09";

pub fn id(ieee: u64) -> String {
    format!("0x{ieee:016x}")
}

/* ---------- ASH, the stick's side ---------- */

/// CRC-CCITT the way UG101's appendix writes it.
fn crc(data: &[u8]) -> u16 {
    data.iter().fold(0xFFFF, |mut c: u16, &b| {
        c = c.rotate_left(8) ^ u16::from(b);
        c ^= (c & 0xFF) >> 4;
        c ^= c << 12;
        c ^ ((c & 0xFF) << 5)
    })
}

fn scramble(data: &mut [u8]) {
    let mut r: u8 = 0x42;
    for b in data {
        *b ^= r;
        r = (r >> 1) ^ (0xB8 * (r & 1));
    }
}

fn framed(mut whole: Vec<u8>) -> Vec<u8> {
    let c = crc(&whole);
    whole.extend([(c >> 8) as u8, c as u8]);
    let mut out = Vec::new();
    for b in whole {
        match b {
            0x7E | 0x7D | 0x11 | 0x13 | 0x18 | 0x1A => out.extend([0x7D, b ^ 0x20]),
            _ => out.push(b),
        }
    }
    out.push(0x7E);
    out
}

/* ---------- the devices ---------- */

#[derive(Clone)]
pub struct Device {
    pub ieee: u64,
    pub nwk: u16,
    pub mains: bool,
    pub awake: bool,
    pub joined: bool,
    pub endpoints: Vec<(u8, Vec<u16>)>,
    /// (cluster, attribute) to type and bytes.
    pub attributes: BTreeMap<(u16, u16), (u8, Vec<u8>)>,
    pub told_home: Option<u64>,
    pub enrolled: bool,
    pub bound: Vec<u16>,
    /// Takes commands and does not carry them out.
    pub stubborn: bool,
    /// Refuses to be bound and to report.
    pub refuses: bool,
    pub commands: Vec<(u16, u8)>,
    pub floor: u8, // the lowest its lamp goes
}

impl Device {
    pub fn new(ieee: u64, nwk: u16, mains: bool, maker: &str, model: &str, clusters: &[u16]) -> Device {
        let mut d = Device {
            ieee, nwk, mains, awake: true, joined: false, endpoints: vec![(1, clusters.to_vec())], attributes: BTreeMap::new(),
            told_home: None, enrolled: false, bound: vec![], stubborn: false, refuses: false, commands: vec![], floor: 0,
        };
        d.set(0, 4, 0x42, &[&[maker.len() as u8], maker.as_bytes()].concat());
        d.set(0, 5, 0x42, &[&[model.len() as u8], model.as_bytes()].concat());
        d
    }
    pub fn set(&mut self, cluster: u16, attribute: u16, kind: u8, bytes: &[u8]) {
        self.attributes.insert((cluster, attribute), (kind, bytes.to_vec()));
    }
}

pub fn lamp() -> Device {
    let mut d = Device::new(0x0017880100000001, 0x1001, true, "Buddy", "lamp", &[0, 6, 8, 0x300]);
    d.set(6, 0, 0x10, &[0]);
    d.set(8, 0, 0x20, &[254]);
    d.set(0x300, 7, 0x21, &370u16.to_le_bytes());
    d
}

pub fn plug() -> Device {
    let mut d = Device::new(0x0017880100000002, 0x1002, true, "Buddy", "plug", &[0, 6, 0x702, 0x0B04]);
    d.set(6, 0, 0x10, &[1]);
    d.set(0x702, 0x301, 0x22, &[1, 0, 0]);
    d.set(0x702, 0x302, 0x22, &[0xE8, 3, 0]); // divisor 1000
    d.set(0x702, 0, 0x25, &[0xD2, 0x04, 0, 0, 0, 0]); // 1234 -> 1.234 kWh
    d.set(0x0B04, 0x604, 0x21, &[1, 0]);
    d.set(0x0B04, 0x605, 0x21, &[10, 0]);
    d.set(0x0B04, 0x050B, 0x29, &425i16.to_le_bytes()); // 42.5 W
    d.set(0x0B04, 0x0505, 0x21, &230u16.to_le_bytes());
    d
}

pub fn door() -> Device {
    let mut d = Device::new(0x00124B0000000003, 0x1003, false, "Buddy", "door", &[0, 1, 0x500]);
    d.set(1, 0x21, 0x20, &[180]); // 90 %
    d.set(0x500, 1, 0x31, &[0x15, 0]);
    d.set(0x500, 2, 0x19, &[0, 0]);
    d
}

pub fn leak() -> Device {
    let mut d = Device::new(0x00124B0000000004, 0x1004, false, "Buddy", "leak", &[0, 1, 0x500]);
    d.set(1, 0x21, 0x20, &[200]);
    d.set(0x500, 1, 0x31, &[0x2A, 0]);
    d.set(0x500, 2, 0x19, &[0, 0]);
    d
}

pub fn tuya() -> Device {
    Device::new(0xA4C1380000000005, 0x1005, false, "_TZE200_bjawzodf", "TS0601", &[0, 0xEF00])
}

/// An Aqara weather sensor: it says most things by itself.
pub fn aqara() -> Device {
    Device::new(0x00158D0000000006, 0x1006, false, "LUMI", "lumi.weather", &[0, 0x402, 0x405])
}

pub fn lock() -> Device {
    let mut d = Device::new(0x000D6F0000000007, 0x1007, true, "Buddy", "lock", &[0, 6, 0x101]);
    d.set(6, 0, 0x10, &[0]);
    d
}

/* ---------- the stick ---------- */

/// What the host asked to have sent.
#[derive(Clone)]
pub struct Sent {
    pub to: u16,
    pub broadcast: bool,
    pub profile: u16,
    pub cluster: u16,
    pub tag: u8,
    pub data: Vec<u8>,
    /// When it reached the port.
    pub at: std::time::SystemTime,
}

/// Ways in which a stick can be awkward.
#[derive(Default)]
pub struct Quirks {
    /// A power-on RSTACK before the one that answers the reset, once.
    pub two_rstacks: bool,
    /// The next commands are answered "invalid command" with this reason.
    pub invalid: Vec<u8>,
    /// The stick is in somebody's network as a router.
    pub router: bool,
    pub ignores_the_counter: bool,
    pub will_not_close: bool,
    pub refuses_broadcasts: bool,
    /// Restarts instead of carrying out the next on/off command.
    pub restart_on_switching: bool,
}

#[derive(Clone)]
pub struct Network {
    pub extended_pan: [u8; 8],
    pub pan: u16,
    pub channel: u8,
    pub key: [u8; 16],
    pub sequence: u8,
    pub counter: u32,
    pub link_key: [u8; 16],
}

#[derive(Default, Clone, Copy)]
pub struct Faults {
    /// Of a thousand frames, in both directions.
    pub lose: u32,
    pub damage: u32,
    pub repeat: u32,
    pub delay_ms: u64,
}

pub struct World {
    pub version: u8,
    pub ieee: u64,
    /// What survives a power cut in the stick.
    pub stored: Option<Network>,
    up: bool,
    security: Option<Network>,
    pending_counter: u32,
    pub devices: Vec<Device>,
    pub joining: u8,
    pub policy: u8,
    pub transient: Vec<(u64, [u8; 16])>,
    pub faults: Faults,
    pub quirks: Quirks,
    pub sent: Vec<Sent>,
    pub tc_well_known: u8,
    pub bad_alias: u32,
    pub forms: u32,
    pub leaves: u32,
    pub resets: u32,
    pub noise: VecDeque<Vec<u8>>,
    seed: u64,
    // ASH
    expect: u8,
    send: u8,
    waiting: VecDeque<Vec<u8>>,
    unacked: Option<(u8, Vec<u8>, Instant)>,
    raw: VecDeque<Vec<u8>>,
    pub last_written: Instant,
    /// The same by the clock, for timing from outside.
    pub wrote: std::time::SystemTime,
    restart_now: bool,
    pub gone: bool,
}

impl World {
    pub fn random(&mut self, below: u32) -> u32 {
        self.seed ^= self.seed << 13;
        self.seed ^= self.seed >> 7;
        self.seed ^= self.seed << 17;
        (self.seed % u64::from(below.max(1))) as u32
    }

    fn put(&mut self, bytes: Vec<u8>) {
        self.raw.push_back(bytes);
    }

    fn ezsp(&mut self, data: Vec<u8>) {
        self.waiting.push_back(data);
    }

    pub fn callback(&mut self, id: u16, params: &[u8]) {
        let mut f = vec![0, 0x90, 0x01];
        f.extend(id.to_le_bytes());
        f.extend_from_slice(params);
        // a stick that is flooded drops what devices say, never an answer
        if self.waiting.len() < 200 {
            self.ezsp(f);
        }
    }

    fn status(&self, code: u32) -> Vec<u8> {
        if self.version < 14 { vec![code as u8] } else { code.to_le_bytes().to_vec() }
    }

    pub fn stack_status(&mut self, up: bool) {
        let code = match (self.version < 14, up) {
            (true, true) => 0x90,
            (true, false) => 0x91,
            (false, true) => 0x15,
            (false, false) => 0x16,
        };
        let p = self.status(code);
        self.callback(0x0019, &p);
    }

    /// The stick starts anew by itself.
    pub fn restart(&mut self) {
        self.restart_now = true;
    }

    fn reset(&mut self, code: u8) {
        (self.expect, self.send, self.up, self.joining, self.policy) = (0, 0, false, 0, 0);
        self.waiting.clear();
        self.unacked = None;
        self.security = None;
        self.transient.clear();
        self.resets += 1;
        let mut out = vec![0x1A];
        if std::mem::take(&mut self.quirks.two_rstacks) {
            out.extend(framed(vec![0xC1, 0x02, 0x02]));
        }
        out.extend(framed(vec![0xC1, 0x02, code]));
        self.put(out);
    }

    fn receive(&mut self, whole: &[u8]) {
        if whole.len() < 3 || crc(&whole[..whole.len() - 2]) != u16::from_be_bytes([whole[whole.len() - 2], whole[whole.len() - 1]]) {
            let nak = framed(vec![0xA0 | self.expect]);
            return self.put(nak);
        }
        let (control, data) = (whole[0], &whole[1..whole.len() - 2]);
        if control == 0xC0 {
            return self.reset(0x0B);
        }
        let ack = control & 7;
        if (control & 0x80 == 0 || control & 0xC0 == 0x80) && self.unacked.as_ref().is_some_and(|u| ack == (u.0 + 1) & 7) {
            self.unacked = None;
        }
        if control & 0xE0 == 0xA0 {
            if let Some(u) = &mut self.unacked {
                u.2 -= Duration::from_secs(1);
            }
        } else if control & 0x80 == 0 {
            if (control >> 4) & 7 == self.expect {
                self.expect = (self.expect + 1) & 7;
                let mut data = data.to_vec();
                scramble(&mut data);
                let ack = framed(vec![0x80 | self.expect]);
                self.put(ack);
                self.command(&data);
            } else {
                let answer = framed(vec![if control & 8 != 0 { 0x80 } else { 0xA0 } | self.expect]);
                self.put(answer);
            }
        }
    }

    /// Sends the next EZSP frame, or the one that was not acknowledged.
    fn pump(&mut self) {
        if let Some((number, data, since)) = self.unacked.clone() {
            if since.elapsed() > Duration::from_millis(300) {
                let mut f = vec![(number << 4) | 8 | self.expect];
                f.extend(&data);
                self.put(framed(f));
                self.unacked = Some((number, data, Instant::now()));
            }
        } else if let Some(mut data) = self.waiting.pop_front() {
            scramble(&mut data);
            let number = self.send;
            self.send = (self.send + 1) & 7;
            let mut f = vec![(number << 4) | self.expect];
            f.extend(&data);
            self.put(framed(f));
            self.unacked = Some((number, data, Instant::now()));
        }
    }

    fn command(&mut self, f: &[u8]) {
        if f.len() < 3 {
            return;
        }
        let sequence = f[0];
        if f.len() == 4 && f[2] == 0 {
            // the first question, in the old form
            let v = self.version;
            return self.ezsp(vec![sequence, 0x80, 0x00, v, 2, 0x40, 0x74]);
        }
        if f.len() < 5 {
            return;
        }
        let id = u16::from_le_bytes([f[3], f[4]]);
        let p = &f[5..];
        let ok = self.status(0);
        if !self.quirks.invalid.is_empty() && id != 0 {
            let reason = self.quirks.invalid.remove(0);
            return self.ezsp(vec![sequence, 0x80, 0x01, 0x58, 0x00, reason]);
        }
        let mut after: Vec<(u16, Vec<u8>)> = vec![];
        let (mut up_after, mut down_after) = (false, false);
        let answer: Vec<u8> = match id {
            0x0000 => vec![self.version, 2, 0x40, 0x74],
            0x0053 => ok,
            0x0055 => {
                if p[0] == 0 {
                    self.policy = p[1];
                }
                if p[0] == 9 {
                    self.tc_well_known = p[1];
                }
                ok
            }
            0x0002 | 0x00B1 | 0x0010 => ok,
            0x00AB => {
                if p[0] == 0x23 {
                    assert!(!self.up, "the frame counter is set while the network is up");
                    self.pending_counter = if self.quirks.ignores_the_counter { 0 } else { u32::from_le_bytes(p[2..6].try_into().unwrap()) };
                }
                ok
            }
            0x0017 => {
                if self.stored.is_some() {
                    (self.up, up_after) = (true, true);
                    ok
                } else {
                    self.status(if self.version < 14 { 0x93 } else { 0x17 })
                }
            }
            0x0028 => match &self.stored {
                Some(n) => [ok, vec![if self.quirks.router { 2 } else { 1 }], n.extended_pan.to_vec(), n.pan.to_le_bytes().to_vec(), vec![8, n.channel, 0, 0, 0, 0], 0x07FF_F800u32.to_le_bytes().to_vec()].concat(),
                None => [self.status(1), vec![0; 21]].concat(),
            },
            0x0116 => match &self.stored {
                Some(n) => [vec![0, 0, 0, 0, 1, 0, n.sequence, 0], n.counter.to_le_bytes().to_vec()].concat(),
                None => vec![1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0],
            },
            0x0114 => {
                let key = self.stored.as_ref().map_or([0; 16], |n| if p[0] == 1 { n.key } else { n.link_key });
                if self.version < 14 { [key.to_vec(), vec![0; 4]].concat() } else { [vec![0; 4], key.to_vec(), p.to_vec()].concat() }
            }
            0x0020 => {
                (self.stored, self.up, down_after) = (None, false, true);
                self.quirks.router = false;
                self.leaves += 1;
                ok
            }
            0x0068 => {
                let bits = u16::from_le_bytes([p[0], p[1]]);
                let counter = if bits & 0x1000 != 0 { self.pending_counter } else { 0 };
                self.security = Some(Network { extended_pan: [0; 8], pan: 0, channel: 0, link_key: p[2..18].try_into().unwrap(), key: p[18..34].try_into().unwrap(), sequence: p[34], counter });
                ok
            }
            0x001E => match self.security.clone() {
                Some(mut n) => {
                    n.extended_pan = p[0..8].try_into().unwrap();
                    n.pan = u16::from_le_bytes([p[8], p[9]]);
                    n.channel = p[11];
                    (self.stored, self.up, up_after) = (Some(n), true, true);
                    self.forms += 1;
                    ok
                }
                None => self.status(1),
            },
            0x001A => {
                for (channel, rssi) in [(11u8, -40i8), (15, -55), (20, -90), (25, -70)] {
                    after.push((0x0048, vec![channel, rssi as u8]));
                }
                after.push((0x001C, [vec![26], self.status(0)].concat()));
                vec![0; 4]
            }
            0x0111 => {
                self.transient.push((u64::from_le_bytes(p[0..8].try_into().unwrap()), p[8..24].try_into().unwrap()));
                vec![0; 4]
            }
            0x006B => {
                self.transient.clear();
                vec![]
            }
            0x0022 => {
                if p[0] == 0 && self.quirks.will_not_close {
                    self.status(1)
                } else {
                    self.joining = p[0];
                    ok
                }
            }
            0x0026 => self.ieee.to_le_bytes().to_vec(),
            0x0034 | 0x0036 => {
                let version14 = self.version >= 14;
                let (nwk, at) = if id == 0x0034 { (u16::from_le_bytes([p[1], p[2]]), 3) } else { let a = if version14 { 2 } else { 0 }; (u16::from_le_bytes([p[a], p[a + 1]]), a + 2 + usize::from(version14)) };
                let aps = &p[at..at + 11];
                let mut at = at + 11 + usize::from(id == 0x0036);
                let tag = p[at];
                at += if version14 { 2 } else { 1 };
                let data = p[at + 1..at + 1 + usize::from(p[at])].to_vec();
                if let Some(n) = &mut self.stored {
                    n.counter += 1;
                }
                let (profile, cluster, endpoint) = (u16::from_le_bytes([aps[0], aps[1]]), u16::from_le_bytes([aps[2], aps[3]]), aps[5]);
                let answer = [self.status(0), vec![7]].concat();
                if self.quirks.restart_on_switching && cluster == 6 && data[0] & 3 == 1 {
                    self.quirks.restart_on_switching = false;
                    return self.restart();
                }
                self.sent.push(Sent { to: nwk, broadcast: id == 0x0036, profile, cluster, tag, data: data.clone(), at: std::time::SystemTime::now() });
                if id == 0x0036 && (self.quirks.refuses_broadcasts || version14 && p[0..2] != [0xFF, 0xFF]) {
                    self.bad_alias += u32::from(!self.quirks.refuses_broadcasts);
                    let refused = [self.status(2), vec![0]].concat();
                    let reply = self.response(sequence, id, &refused);
                    return self.ezsp(reply);
                }
                if id == 0x0034 {
                    let reached = self.devices.iter().position(|d| d.nwk == nwk && d.joined && d.awake);
                    let mut sent = vec![];
                    let status = self.status(u32::from(reached.is_none()));
                    if version14 {
                        sent.extend(&status);
                    }
                    sent.push(0);
                    sent.extend(nwk.to_le_bytes());
                    sent.extend(aps);
                    sent.push(tag);
                    if version14 {
                        sent.push(0);
                    } else {
                        sent.extend(&status);
                    }
                    after.push((0x003F, sent));
                    let mut reply = self.response(sequence, id, &answer);
                    self.ezsp(std::mem::take(&mut reply));
                    for (id, p) in after {
                        self.callback(id, &p);
                    }
                    if let Some(i) = reached {
                        self.device(i, profile, cluster, endpoint, &data);
                    }
                    return;
                }
                answer
            }
            _ => {
                let mut r = vec![sequence, 0x80, 0x01, 0x58, 0x00];
                r.push(0x30);
                return self.ezsp(r);
            }
        };
        let reply = self.response(sequence, id, &answer);
        self.ezsp(reply);
        for (id, p) in after {
            self.callback(id, &p);
        }
        if up_after || down_after {
            self.stack_status(up_after);
        }
    }

    fn response(&self, sequence: u8, id: u16, params: &[u8]) -> Vec<u8> {
        let mut f = vec![sequence, 0x80, 0x01];
        f.extend(id.to_le_bytes());
        f.extend_from_slice(params);
        f
    }

    /// A message from a device reaches the host.
    pub fn incoming(&mut self, nwk: u16, profile: u16, cluster: u16, endpoint: u8, data: &[u8]) {
        let mut p = vec![0];
        p.extend(profile.to_le_bytes());
        p.extend(cluster.to_le_bytes());
        p.extend([endpoint, u8::from(profile != 0), 0, 0, 0, 0, 0]);
        if self.version < 14 {
            p.extend([200, 0xC4]);
            p.extend(nwk.to_le_bytes());
            p.extend([0xFF, 0xFF]);
        } else {
            p.extend(nwk.to_le_bytes());
            p.extend([0; 8]);
            p.extend([0xFF, 0xFF, 200, 0xC4, 0, 0, 0, 0]);
        }
        p.push(data.len() as u8);
        p.extend_from_slice(data);
        self.callback(0x0045, &p);
    }

    /// The device answers what the host sent to it.
    fn device(&mut self, i: usize, profile: u16, cluster: u16, endpoint: u8, data: &[u8]) {
        let d = &mut self.devices[i];
        let (nwk, ieee) = (d.nwk, d.ieee);
        if profile == 0 {
            let tsn = data[0];
            let mut out = vec![tsn, 0];
            match cluster {
                0x0001 => {
                    out.extend(ieee.to_le_bytes());
                    out.extend(nwk.to_le_bytes());
                }
                0x0002 => {
                    out.extend(nwk.to_le_bytes());
                    out.extend([u8::from(d.mains), 0x40, if d.mains { 0x8E } else { 0x80 }, 0x5F, 0x11, 82, 82, 0, 0, 0, 82, 0, 0]);
                }
                0x0005 => {
                    out.extend(nwk.to_le_bytes());
                    out.push(d.endpoints.len() as u8);
                    out.extend(d.endpoints.iter().map(|e| e.0));
                }
                0x0004 => {
                    let Some(e) = d.endpoints.iter().find(|e| e.0 == data[3]) else { return };
                    out.extend(nwk.to_le_bytes());
                    out.extend([8 + e.1.len() as u8 * 2, e.0, 4, 1, 0, 1, 1, e.1.len() as u8]);
                    out.extend(e.1.iter().flat_map(|c| c.to_le_bytes()));
                    out.push(0);
                }
                0x0021 => {
                    d.bound.push(u16::from_le_bytes([data[10], data[11]]));
                    out[1] = if d.refuses { 0x8C } else { 0 };
                }
                0x0034 => {
                    d.joined = false;
                    // the stick tells that it left, before the device's own answer
                    let mut p = nwk.to_le_bytes().to_vec();
                    p.extend(ieee.to_le_bytes());
                    p.extend([2, 3, 0, 0]);
                    self.callback(0x0024, &p);
                }
                _ => return,
            }
            return self.incoming(nwk, 0, cluster | 0x8000, 0, &out);
        }
        if data.len() < 3 {
            return;
        }
        let (control, tsn, command, rest) = (data[0], data[1], data[2], &data[3..]);
        let mut out = vec![0x18, tsn];
        if control & 3 == 1 {
            d.commands.push((cluster, command));
            if cluster == 0x500 {
                d.enrolled = command == 0;
                return;
            }
            if !d.stubborn {
                match (cluster, command) {
                    (6, 0 | 1) => d.set(6, 0, 0x10, &[command]),
                    // "with on/off": it comes on too
                    (8, 4) => {
                        d.set(8, 0, 0x20, &[rest[0].max(d.floor)]);
                        if d.attributes.contains_key(&(6, 0)) {
                            d.set(6, 0, 0x10, &[1]);
                        }
                    }
                    (0x300, 0x0A) => d.set(0x300, 7, 0x21, &rest[..2]),
                    (0x102, 5) => d.set(0x102, 8, 0x20, &[rest[0]]),
                    _ => {}
                }
            }
            out.extend([0x0B, command, 0]);
        } else {
            match command {
                0x00 => {
                    out.push(0x01);
                    for a in rest.chunks(2) {
                        let a = u16::from_le_bytes([a[0], a[1]]);
                        out.extend(a.to_le_bytes());
                        match d.attributes.get(&(cluster, a)) {
                            Some((kind, bytes)) => {
                                out.extend([0, *kind]);
                                out.extend(bytes);
                            }
                            None => out.push(0x86),
                        }
                    }
                }
                0x02 => {
                    if cluster == 0x500 && rest.len() >= 11 {
                        d.told_home = Some(u64::from_le_bytes(rest[3..11].try_into().unwrap()));
                    }
                    out.extend([0x04, 0]);
                }
                0x06 if d.refuses => out.extend([0x0B, 0x06, 0x81]),
                0x06 => out.extend([0x07, 0]),
                _ => return,
            }
        }
        self.incoming(nwk, 0x0104, cluster, endpoint, &out);
    }

    /// A device tries to join: it gets in when the trust center holds its key and lets joiners in.
    pub fn join(&mut self, device: Device) -> bool {
        let open = self.joining > 0 && self.policy & 1 != 0;
        let held = self.transient.iter().any(|(who, k)| k == WELL_KNOWN && (*who == u64::MAX || *who == device.ieee));
        let (nwk, ieee, mains) = (device.nwk, device.ieee, device.mains);
        let let_in = open && held;
        let mut p = nwk.to_le_bytes().to_vec();
        p.extend(ieee.to_le_bytes());
        p.extend([1, if let_in { 0 } else { 2 }, 0, 0]);
        self.callback(0x0024, &p);
        self.devices.retain(|d| d.ieee != ieee);
        if let_in {
            self.devices.push(Device { joined: true, ..device });
            self.announce(ieee, mains, nwk);
        }
        let_in
    }

    /// A device that lost the network key asks the trust center to let it back.
    pub fn rejoin(&mut self, ieee: u64, own_key: bool) -> bool {
        let d = self.get(ieee);
        let (nwk, mains) = (d.nwk, d.mains);
        let let_in = self.policy & 2 != 0 && (own_key || self.tc_well_known != 0);
        let mut p = nwk.to_le_bytes().to_vec();
        p.extend(ieee.to_le_bytes());
        p.extend([3, if let_in { 0 } else { 2 }, 0, 0]);
        self.callback(0x0024, &p);
        if let_in {
            self.announce(ieee, mains, nwk);
        }
        let_in
    }

    pub fn announce(&mut self, ieee: u64, mains: bool, nwk: u16) {
        let mut a = vec![0];
        a.extend(nwk.to_le_bytes());
        a.extend(ieee.to_le_bytes());
        a.push(if mains { 0x8E } else { 0x80 });
        self.incoming(nwk, 0, 0x0013, 0, &a);
    }

    pub fn get(&mut self, ieee: u64) -> &mut Device {
        self.devices.iter_mut().find(|d| d.ieee == ieee).expect("no such device")
    }

    /// A report of one attribute, as the device would send it now.
    pub fn report(&mut self, ieee: u64, cluster: u16, attribute: u16) {
        let d = self.get(ieee);
        let (nwk, (kind, bytes)) = (d.nwk, d.attributes[&(cluster, attribute)].clone());
        let mut f = vec![0x18, 0x55, 0x0A];
        f.extend(attribute.to_le_bytes());
        f.push(kind);
        f.extend(bytes);
        self.incoming(nwk, 0x0104, cluster, 1, &f);
    }

    /// An alarm sensor's notice: its zone status.
    pub fn alarm(&mut self, ieee: u64, on: bool) {
        let nwk = self.get(ieee).nwk;
        self.incoming(nwk, 0x0104, 0x500, 1, &[0x19, 0x56, 0x00, u8::from(on), 0, 0, 1, 0, 0]);
    }
}

pub struct Stick {
    pub path: String,
    pub world: Arc<Mutex<World>>,
}

impl Stick {
    pub fn new(version: u8) -> Stick {
        let (master, path) = unsafe {
            let fd = libc::posix_openpt(libc::O_RDWR | libc::O_NOCTTY | libc::O_CLOEXEC);
            assert!(fd >= 0 && libc::grantpt(fd) == 0 && libc::unlockpt(fd) == 0, "no pty");
            let mut name = [0; 64];
            assert_eq!(libc::ptsname_r(fd, name.as_mut_ptr(), name.len()), 0);
            (File::from_raw_fd(fd), std::ffi::CStr::from_ptr(name.as_ptr()).to_str().unwrap().to_string())
        };
        let world = Arc::new(Mutex::new(World {
            version, ieee: STICK, stored: None, up: false, security: None, pending_counter: 0, devices: vec![], joining: 0, policy: 0, transient: vec![],
            faults: Faults::default(), quirks: Quirks::default(), sent: vec![], tc_well_known: 0xFF, bad_alias: 0, forms: 0, leaves: 0, resets: 0, noise: VecDeque::new(), seed: 0x9E37_79B9_7F4A_7C15, expect: 0, send: 0,
            waiting: VecDeque::new(), unacked: None, raw: VecDeque::new(), last_written: Instant::now(), wrote: std::time::SystemTime::now(), restart_now: false, gone: false,
        }));
        let shared = world.clone();
        std::thread::spawn(move || run(master, shared));
        Stick { path, world }
    }

    pub fn lock(&self) -> MutexGuard<'_, World> {
        self.world.lock().unwrap_or_else(|e| e.into_inner())
    }

    /// Pulls the stick out.
    pub fn pull(&self) {
        self.lock().gone = true;
    }
}

/// Loses, damages or repeats a frame, as a bad line does.
fn spoil(w: &mut World, mut bytes: Vec<u8>) -> Vec<Vec<u8>> {
    let f = w.faults;
    if f.lose > 0 && w.random(1000) < f.lose {
        return vec![];
    }
    if f.damage > 0 && w.random(1000) < f.damage {
        let i = w.random(bytes.len() as u32) as usize;
        bytes[i] ^= 1 << w.random(8);
    }
    if f.repeat > 0 && w.random(1000) < f.repeat {
        return vec![bytes.clone(), bytes];
    }
    vec![bytes]
}

fn run(mut master: File, world: Arc<Mutex<World>>) {
    let mut inbox: Vec<u8> = vec![];
    let mut escaped = false;
    let mut out: VecDeque<u8> = VecDeque::new();
    unsafe { libc::fcntl(master.as_raw_fd(), libc::F_SETFL, libc::O_NONBLOCK) };
    loop {
        let mut p = libc::pollfd { fd: master.as_raw_fd(), events: libc::POLLIN, revents: 0 };
        unsafe { libc::poll(&mut p, 1, 2) };
        let mut buffer = [0u8; 512];
        let n = if p.revents & libc::POLLIN != 0 { master.read(&mut buffer).unwrap_or(0) } else { 0 };
        if n == 0 && p.revents != 0 {
            std::thread::sleep(Duration::from_millis(2)); // nobody has the other end
        }
        let mut w = world.lock().unwrap_or_else(|e| e.into_inner());
        if w.gone {
            return; // closes the pty: the stick is pulled out
        }
        for &b in &buffer[..n] {
            match b {
                0x7E => {
                    let whole = std::mem::take(&mut inbox);
                    if !whole.is_empty() {
                        for whole in spoil(&mut w, whole) {
                            w.receive(&whole);
                        }
                    }
                }
                0x1A => inbox.clear(),
                0x11 | 0x13 => {}
                0x7D => escaped = true,
                _ => inbox.push(if std::mem::take(&mut escaped) { b ^ 0x20 } else { b }),
            }
        }
        if std::mem::take(&mut w.restart_now) {
            w.reset(0x02);
        }
        w.pump();
        while let Some(bytes) = w.raw.pop_front() {
            if w.faults.delay_ms > 0 {
                let below = w.faults.delay_ms as u32;
                let ms = u64::from(w.random(below));
                std::thread::sleep(Duration::from_millis(ms));
            }
            for bytes in spoil(&mut w, bytes) {
                out.extend(bytes);
            }
        }
        if let Some(noise) = w.noise.pop_front() {
            out.extend(noise);
        }
        if !out.is_empty() {
            (w.last_written, w.wrote) = (Instant::now(), std::time::SystemTime::now()); // before the write: what is read may answer at once
            let n = master.write(out.make_contiguous()).unwrap_or(0);
            out.drain(..n);
        }
    }
}

/* ---------- the program under test ---------- */

pub struct Bv {
    child: Child,
    stdin: Option<ChildStdin>,
    lines: Receiver<(Json, Instant)>,
    pub seen: Vec<Json>,
    orders: u64,
}

pub fn folder(name: &str) -> std::path::PathBuf {
    let dir = std::path::Path::new(env!("CARGO_TARGET_TMPDIR")).join(format!("{name}-{}", std::process::id()));
    let _ = std::fs::remove_dir_all(&dir);
    std::fs::create_dir_all(&dir).unwrap();
    dir
}

impl Bv {
    pub fn start(port: &str, state: &std::path::Path) -> Bv {
        // another build can be measured by naming it
        let program = std::env::var("BV_BIN").unwrap_or_else(|_| env!("CARGO_BIN_EXE_bv-zigbee").into());
        let mut child = Command::new(program).env("TZ", "Asia/Ho_Chi_Minh").args([port, "115200", "0"]).arg(state).stdin(Stdio::piped()).stdout(Stdio::piped()).stderr(Stdio::inherit()).spawn().unwrap();
        let out = child.stdout.take().unwrap();
        let (tx, lines) = channel();
        std::thread::spawn(move || {
            for line in BufReader::new(out).lines().map_while(Result::ok) {
                let at = Instant::now();
                let json: Json = serde_json::from_str(&line).expect("every line is JSON");
                if tx.send((json, at)).is_err() {
                    break;
                }
            }
        });
        Bv { stdin: child.stdin.take(), child, lines, seen: vec![], orders: 0 }
    }

    pub fn next(&mut self, patience: Duration) -> Option<(Json, Instant)> {
        let got = self.lines.recv_timeout(patience).ok()?;
        self.seen.push(got.0.clone());
        Some(got)
    }

    pub fn id(&self) -> u32 {
        self.child.id()
    }

    pub fn until(&mut self, what: &str, fits: impl Fn(&Json) -> bool) -> Json {
        let end = Instant::now() + Duration::from_secs(40);
        while let Some((line, _)) = self.next(end.saturating_duration_since(Instant::now())) {
            if fits(&line) {
                return line;
            }
        }
        panic!("never came: {what}; seen: {:#?}", &self.seen[self.seen.len().saturating_sub(30)..]);
    }

    pub fn event(&mut self, e: &str) -> Json {
        self.until(e, |l| l["e"] == e)
    }

    pub fn value(&mut self, ieee: u64, point: &str, value: f64) {
        self.until(&format!("{point}={value}"), |l| l["e"] == "value" && l["id"] == id(ieee) && l["point"] == point && l["value"] == value);
    }

    /// The latest value that has come.
    pub fn last(&self, ieee: u64, point: &str) -> Option<f64> {
        self.seen.iter().rev().find(|l| l["e"] == "value" && l["id"] == id(ieee) && l["point"] == point).and_then(|l| l["value"].as_f64())
    }

    pub fn say(&mut self, line: &str) {
        let stdin = self.stdin.as_mut().unwrap();
        writeln!(stdin, "{line}").unwrap();
    }

    /// Gives an order and waits for its "done".
    pub fn order(&mut self, rest: Json) -> Json {
        self.orders += 1;
        let n = self.orders;
        let mut line = rest;
        line["n"] = n.into();
        self.say(&line.to_string());
        self.until("done", |l| l["e"] == "done" && l["n"] == n)
    }

    pub fn open(&mut self) {
        assert_eq!(self.order(serde_json::json!({"do": "permit", "seconds": 254}))["ok"], true);
    }

    pub fn joined(&mut self, stick: &Stick, device: Device) {
        let ieee = device.ieee;
        assert!(stick.lock().join(device), "the device was not let in");
        self.until("interview", |l| l["e"] == "join" && l["id"] == id(ieee) && l["state"] == "interviewed");
    }

    /// Ends stdin and returns how it went.
    pub fn end(&mut self) -> i32 {
        self.stdin = None;
        self.exit()
    }

    pub fn exit(&mut self) -> i32 {
        let end = Instant::now() + Duration::from_secs(30);
        loop {
            if let Some(status) = self.child.try_wait().unwrap() {
                return status.code().unwrap_or(-1);
            }
            assert!(Instant::now() < end, "the program did not end");
            std::thread::sleep(Duration::from_millis(10));
        }
    }

    pub fn kill(&mut self) {
        let _ = self.child.kill();
        let _ = self.child.wait();
    }

    /// CPU time in ticks of 10 ms, and how often it woke.
    pub fn used(&self) -> (u64, u64) {
        let dir = format!("/proc/{}", self.child.id());
        let stat = std::fs::read_to_string(format!("{dir}/stat")).unwrap_or_default();
        let ticks = stat.rsplit(')').next().unwrap_or_default().split_whitespace().skip(11).take(2).filter_map(|v| v.parse::<u64>().ok()).sum();
        let status = std::fs::read_to_string(format!("{dir}/status")).unwrap_or_default();
        let woke = status.lines().find_map(|l| l.strip_prefix("voluntary_ctxt_switches:")?.trim().parse().ok()).unwrap_or(0);
        (ticks, woke)
    }

    /// Resident memory in kB.
    pub fn memory(&self) -> u64 {
        let status = std::fs::read_to_string(format!("/proc/{}/status", self.child.id())).unwrap_or_default();
        status.lines().find_map(|l| l.strip_prefix("VmRSS:")?.trim().strip_suffix(" kB")?.parse().ok()).unwrap_or(0)
    }
}

impl Drop for Bv {
    fn drop(&mut self) {
        self.kill();
    }
}
