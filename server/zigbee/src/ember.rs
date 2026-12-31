//! EZSP, the commands of a Silicon Labs stick (UG100), versions 13 to 19. Numbers and field orders are those of
//! Silicon Labs' own headers (simplicity_sdk, ezsp-enum.h) and of zigbee-herdsman's src/adapter/ember (MIT).

use std::collections::VecDeque;
use std::os::fd::RawFd;
use std::time::{Duration, Instant};

use crate::ash::{Ash, Trouble};
use crate::radio::{Event, Fail, Message, Network, Radio, Reader, Started, random, unicast};
use crate::serial::{Port, wait};

const VERSIONS: std::ops::RangeInclusive<u8> = 13..=19; // 19 changes none of the commands used here
const ANSWER: Duration = Duration::from_secs(8);
/// The answer to a command, or why the stick would not have it.
type Answer = Result<Vec<u8>, u8>;
/// Extended PAN id, PAN id, channel, update id.
type Parameters = ([u8; 8], u16, u8, u8);
/// Frames that the stick may have used since the counter was last written down.
pub const COUNTER_JUMP: u32 = 100_000;
/// The key every Zigbee device knows, "ZigBeeAlliance09": used only while joining is open.
const WELL_KNOWN: [u8; 16] = *b"ZigBeeAlliance09";

const ADD_ENDPOINT: u16 = 0x0002;
const SET_CONCENTRATOR: u16 = 0x0010;
const NETWORK_INIT: u16 = 0x0017;
const STACK_STATUS: u16 = 0x0019;
const START_SCAN: u16 = 0x001A;
const SCAN_COMPLETE: u16 = 0x001C;
const FORM_NETWORK: u16 = 0x001E;
const LEAVE_NETWORK: u16 = 0x0020;
const PERMIT_JOINING: u16 = 0x0022;
const TRUST_CENTER_JOIN: u16 = 0x0024;
const GET_EUI64: u16 = 0x0026;
const GET_NETWORK_PARAMETERS: u16 = 0x0028;
const SEND_UNICAST: u16 = 0x0034;
const SEND_BROADCAST: u16 = 0x0036;
const MESSAGE_SENT: u16 = 0x003F;
const INCOMING_MESSAGE: u16 = 0x0045;
const ENERGY_RESULT: u16 = 0x0048;
const SET_CONFIGURATION: u16 = 0x0053;
const SET_POLICY: u16 = 0x0055;
const INVALID_COMMAND: u16 = 0x0058;
const SET_SECURITY_STATE: u16 = 0x0068;
const CLEAR_TRANSIENT_KEYS: u16 = 0x006B;
const SET_VALUE: u16 = 0x00AB;
const CLEAR_KEY_TABLE: u16 = 0x00B1;
const IMPORT_TRANSIENT_KEY: u16 = 0x0111;
const EXPORT_KEY: u16 = 0x0114;
const NETWORK_KEY_INFO: u16 = 0x0116;

fn short() -> Fail {
    Fail::Gone("the stick answered with a frame that is too short".into())
}

pub struct Ember {
    port: Port,
    ash: Ash,
    version: u8,
    sequence: u8,
    callbacks: VecDeque<(u16, Vec<u8>)>,
}

impl Ember {
    pub fn new(port: Port) -> Ember {
        Ember { port, ash: Ash::new(Instant::now()), version: 0, sequence: 0, callbacks: VecDeque::new() }
    }

    /// Moves bytes both ways, waiting at most `ms` for the first.
    fn pump(&mut self, ms: i32) -> Result<(), Fail> {
        let gone = |e: std::io::Error| Fail::Gone(format!("the stick is gone: {e}"));
        let trouble = |t| match t {
            Trouble::Restarted => Fail::Restarted,
            Trouble::Silent => Fail::Gone("the stick does not answer".into()),
            Trouble::Gave(code) => Fail::Gone(format!("the stick gave up with code {code:#04x}")),
        };
        self.port.write_all(&std::mem::take(&mut self.ash.out)).map_err(gone)?;
        wait(&[self.port.fd()], ms);
        let mut buffer = [0; 512];
        for _ in 0..16 {
            let n = self.port.read(&mut buffer).map_err(gone)?;
            if n == 0 {
                break;
            }
            self.ash.input(&buffer[..n], Instant::now()).map_err(trouble)?;
        }
        self.ash.tick(Instant::now()).map_err(trouble)?;
        self.port.write_all(&std::mem::take(&mut self.ash.out)).map_err(gone)
    }

    /// Takes the frames apart that have come: callbacks are kept, the answer to `sequence` is returned.
    fn sort(&mut self, asked: Option<(u8, u16)>) -> Result<Option<Answer>, Fail> {
        while let Some(f) = self.ash.got.pop_front() {
            // until the version is agreed the stick answers in the old short form
            let extended = f.len() >= 5 && f[2] & 0x03 == 0x01;
            let (control, id, at) = if extended {
                (f[1], u16::from_le_bytes([f[3], f[4]]), 5)
            } else if f.len() >= 3 {
                (f[1], u16::from(f[2]), 3)
            } else {
                continue;
            };
            if control & 0x80 == 0 {
                continue;
            }
            if control & 0x10 != 0 {
                if self.callbacks.len() >= 256 {
                    self.callbacks.pop_front();
                }
                self.callbacks.push_back((id, f[at..].to_vec()));
            } else if let Some((sequence, wanted)) = asked && f[0] == sequence {
                if id == INVALID_COMMAND {
                    return Ok(Some(Err(f.get(at).copied().unwrap_or(0))));
                }
                if id == wanted && control & 0x02 == 0 {
                    return Ok(Some(Ok(f[at..].to_vec())));
                }
            }
        }
        Ok(None)
    }

    fn command(&mut self, id: u16, params: &[u8]) -> Result<Vec<u8>, Fail> {
        let mut shortage = 0;
        for attempt in 1..=5 {
            match self.once(id, params)? {
                Ok(answer) => return Ok(answer),
                // no version agreed, or a command it does not have: only these say that the stick is the wrong one
                Err(0x30 | 0x31) => return Err(Fail::Unsupported(format!("the stick does not know command {id:#06x}"))),
                // no room to send, out of memory, queue full
                Err(reason @ (0x35 | 0x41)) => shortage = reason,
                Err(reason) => return Err(Fail::Refused(format!("the stick would not take command {id:#06x} (reason {reason:#04x})"))),
            }
            std::thread::sleep(Duration::from_millis(100 * attempt));
        }
        Err(Fail::Refused(format!("the stick has no room for command {id:#06x} (reason {shortage:#04x})")))
    }

    fn once(&mut self, id: u16, params: &[u8]) -> Result<Answer, Fail> {
        let sequence = self.sequence;
        self.sequence = sequence.wrapping_add(1);
        let [low, high] = id.to_le_bytes();
        let mut f = if self.version == 0 { vec![sequence, 0, low] } else { vec![sequence, 0, 1, low, high] };
        f.extend_from_slice(params);
        self.ash.send(&f, Instant::now());
        let end = Instant::now() + ANSWER;
        while Instant::now() < end {
            self.pump(50)?;
            if let Some(answer) = self.sort(Some((sequence, id)))? {
                return Ok(answer);
            }
        }
        Err(Fail::Gone(format!("the stick did not answer command {id:#06x}")))
    }

    /// The width of a status changed with version 14.
    fn status(&self, r: &mut Reader) -> Result<u32, Fail> {
        if self.version < 14 { r.u8().map(u32::from) } else { r.u32() }.ok_or_else(short)
    }

    /// A command whose answer is a status that has to be good.
    fn must(&mut self, id: u16, params: &[u8], what: &str) -> Result<(), Fail> {
        let answer = self.command(id, params)?;
        match self.status(&mut Reader(&answer))? {
            0 => Ok(()),
            code => Err(Fail::Refused(format!("the stick would not {what} (code {code:#x})"))),
        }
    }

    /// Waits for a callback; others stay where they are.
    fn callback(&mut self, ids: &[u16], patience: Duration) -> Result<Option<(u16, Vec<u8>)>, Fail> {
        let end = Instant::now() + patience;
        loop {
            if let Some(i) = self.callbacks.iter().position(|(id, _)| ids.contains(id)) {
                return Ok(self.callbacks.remove(i));
            }
            if Instant::now() >= end {
                return Ok(None);
            }
            self.pump(50)?;
            self.sort(None)?;
        }
    }

    fn wait_for_network(&mut self, up: bool) -> Result<(), Fail> {
        let wanted = match (self.version < 14, up) {
            (true, true) => 0x90,
            (true, false) => 0x91,
            (false, true) => 0x15,
            (false, false) => 0x16,
        };
        while let Some((_, p)) = self.callback(&[STACK_STATUS], Duration::from_secs(10))? {
            if self.status(&mut Reader(&p))? == wanted {
                return Ok(());
            }
        }
        Err(Fail::Refused(if up { "the network did not come up" } else { "the stick did not leave its network" }.into()))
    }

    fn set_value(&mut self, id: u8, value: &[u8]) -> Result<u32, Fail> {
        let mut p = vec![id, value.len() as u8];
        p.extend_from_slice(value);
        let answer = self.command(SET_VALUE, &p)?;
        self.status(&mut Reader(&answer))
    }

    fn policy(&mut self, id: u8, decision: u8) -> Result<(), Fail> {
        self.command(SET_POLICY, &[id, decision]).map(drop)
    }

    /// Who the trust center lets in: joiners while open. A device that lost the network key may always come back
    /// with a key of its own, never with the one everyone knows (policy 0x09 in configure).
    fn joining(&mut self, open: bool) -> Result<(), Fail> {
        self.policy(0x00, if open { 0x03 } else { 0x02 })
    }

    fn configure(&mut self) -> Result<(), Fail> {
        let offered = self.command(0x0000, &[*VERSIONS.start()])?;
        let version = *offered.first().ok_or_else(short)?;
        if !VERSIONS.contains(&version) {
            let advice = if version > *VERSIONS.end() { "update the app" } else { "update the stick's firmware" };
            return Err(Fail::Unsupported(format!("this stick speaks EZSP {version}; {} to {} are known here, {advice}", VERSIONS.start(), VERSIONS.end())));
        }
        self.version = version;
        if version != *VERSIONS.start() {
            self.command(0x0000, &[version])?;
        }
        // stack profile Zigbee PRO, security level 5, 32 sleeping children, what the firmware won't take stays as it is
        for (id, value) in [(0x0C, 2u16), (0x0D, 5), (0x11, 32), (0x12, 7680), (0x13, 8), (0x36, 300), (0x10, 30), (0x2D, 1), (0x19, 2)] {
            let [low, high] = value.to_le_bytes();
            self.command(SET_CONFIGURATION, &[id, low, high])?;
        }
        self.policy(0x04, 0x40)?; // of sent messages only the tag comes back
        self.policy(0x05, 0x51)?; // a joiner gets its own link key
        self.policy(0x06, 0x60)?; // no keys between devices
        self.policy(0x09, 0x00)?; // no way back with the well known key
        self.joining(false)?;
        // endpoint 1, home automation: what we serve and what we ask of others
        let servers: [u16; 3] = [0x0000, 0x000A, 0x0019];
        let clients: [u16; 17] = [0x0000, 0x0001, 0x0003, 0x0006, 0x0008, 0x0102, 0x0300, 0x0400, 0x0402, 0x0403, 0x0405, 0x0406, 0x042A, 0x0500, 0x0502, 0x0702, 0x0B04];
        let mut p = vec![1, 0x04, 0x01, 0x05, 0x00, 1, servers.len() as u8, clients.len() as u8];
        p.extend(servers.iter().chain(&clients).flat_map(|c| c.to_le_bytes()));
        self.command(ADD_ENDPOINT, &p)?;
        Ok(())
    }

    /// The network the stick leads, without its keys; None when it is somebody else's.
    fn parameters(&mut self) -> Result<Option<Parameters>, Fail> {
        let answer = self.command(GET_NETWORK_PARAMETERS, &[])?;
        let mut r = Reader(&answer);
        let status = self.status(&mut r)?;
        let kind = r.u8().ok_or_else(short)?;
        if status != 0 {
            return Err(Fail::Refused(format!("the stick does not tell about its network (code {status:#x})")));
        }
        if kind != 1 {
            return Ok(None);
        }
        let extended_pan = r.array().ok_or_else(short)?;
        let pan = r.u16().ok_or_else(short)?;
        r.u8(); // power
        let channel = r.u8().ok_or_else(short)?;
        r.bytes(3).ok_or_else(short)?; // join method, manager
        let update_id = r.u8().ok_or_else(short)?;
        Ok(Some((extended_pan, pan, channel, update_id)))
    }

    /// The network the stick is in, with its keys.
    fn current(&mut self) -> Result<Option<Network>, Fail> {
        let Some((extended_pan, pan, channel, update_id)) = self.parameters()? else { return Ok(None) };
        let (key_sequence, counter) = self.key_info()?;
        Ok(Some(Network { pan, extended_pan, channel, update_id, key: self.export_key(1)?, key_sequence, counter, link_key: self.export_key(2)? }))
    }

    fn key_info(&mut self) -> Result<(u8, u32), Fail> {
        let answer = self.command(NETWORK_KEY_INFO, &[])?;
        let mut r = Reader(&answer);
        let (status, set, _, sequence, _) = (r.u32(), r.u8(), r.u8(), r.u8(), r.u8());
        match (status, set, sequence, r.u32()) {
            (Some(0), Some(1), Some(sequence), Some(counter)) => Ok((sequence, counter)),
            _ => Err(Fail::Refused("the stick does not tell about its network key".into())),
        }
    }

    /// 1: the network key, 2: the trust center link key.
    fn export_key(&mut self, kind: u8) -> Result<[u8; 16], Fail> {
        let mut context = vec![kind, 0, 0, 0];
        context.extend_from_slice(&[0; 10]); // no device, network 0, no flags
        context.extend_from_slice(&0x0544_0100u32.to_le_bytes());
        let answer = self.command(EXPORT_KEY, &context)?;
        let mut r = Reader(&answer);
        let (status, key) = if self.version < 14 {
            let key = r.array::<16>();
            (r.u32(), key)
        } else {
            (r.u32(), r.array::<16>())
        };
        match (status, key) {
            (Some(0), Some(key)) => Ok(key),
            _ => Err(Fail::Refused("the stick does not give its keys, so they could not be kept safe".into())),
        }
    }

    fn leave(&mut self) -> Result<(), Fail> {
        let options: &[u8] = if self.version < 14 { &[] } else { &[0] };
        self.must(LEAVE_NETWORK, options, "leave its network")?;
        self.wait_for_network(false)
    }

    /// The quietest of the four channels that Wi-Fi leaves most room on.
    fn quietest(&mut self) -> Result<u8, Fail> {
        const GOOD: [u8; 4] = [15, 20, 25, 11];
        let mask = GOOD.iter().fold(0u32, |m, c| m | 1 << c);
        let mut p = vec![0];
        p.extend_from_slice(&mask.to_le_bytes());
        p.push(3);
        let answer = self.command(START_SCAN, &p)?;
        let mut heard = [0i8; 4];
        if Reader(&answer).u32() == Some(0) {
            while let Some((id, p)) = self.callback(&[ENERGY_RESULT, SCAN_COMPLETE], Duration::from_secs(10))? {
                if id == SCAN_COMPLETE {
                    break;
                }
                if let (Some(i), Some(&rssi)) = (GOOD.iter().position(|c| Some(c) == p.first()), p.get(1)) {
                    heard[i] = rssi as i8;
                }
            }
        }
        Ok(GOOD[(0..4).min_by_key(|&i| heard[i]).unwrap_or(0)])
    }

    fn form(&mut self, n: &Network, restore: bool) -> Result<(), Fail> {
        // global, hashed link key; key given, encrypted; on a restore the counter stays where we put it
        let mut bits = 0x0004 | 0x0084 | 0x0100 | 0x0200 | 0x0800u16;
        if restore {
            bits |= 0x1000;
            if self.set_value(0x23, &n.counter.to_le_bytes())? != 0 {
                return Err(Fail::Refused("the stick would not take over the frame counter".into()));
            }
        }
        let mut p = bits.to_le_bytes().to_vec();
        p.extend_from_slice(&n.link_key);
        p.extend_from_slice(&n.key);
        p.push(n.key_sequence);
        p.extend_from_slice(&[0; 8]);
        self.must(SET_SECURITY_STATE, &p, "take the network key")?;
        self.set_value(0x0A, &0x0110u16.to_le_bytes())?; // joiners use the global key; nobody can tell us to leave
        if !restore {
            self.command(CLEAR_KEY_TABLE, &[])?;
        }
        let mut p = n.extended_pan.to_vec();
        p.extend_from_slice(&n.pan.to_le_bytes());
        p.extend_from_slice(&[8, n.channel, 0, 0, 0, n.update_id]); // 8 dBm, MAC association, managed by us
        p.extend_from_slice(&0x07FF_F800u32.to_le_bytes());
        self.must(FORM_NETWORK, &p, "form the network")?;
        self.wait_for_network(true)
    }

    fn incoming(&self, p: &[u8]) -> Option<Message> {
        let mut r = Reader(p);
        r.u8()?; // unicast or not
        let profile = r.u16()?;
        let cluster = r.u16()?;
        let (source, destination) = (r.u8()?, r.u8()?);
        r.bytes(5)?; // options, group, sequence
        let nwk = if self.version < 14 {
            r.bytes(2)?; // link quality, signal
            let nwk = r.u16()?;
            r.bytes(2)?;
            nwk
        } else {
            let nwk = r.u16()?;
            r.bytes(8 + 2 + 2 + 4)?;
            nwk
        };
        let n = r.u8()?;
        Some(Message { nwk, profile, cluster, source, destination, data: r.bytes(n.into())?.to_vec(), broadcast: false })
    }

    fn event(&self, id: u16, p: &[u8]) -> Option<Event> {
        let mut r = Reader(p);
        match id {
            INCOMING_MESSAGE => self.incoming(p).map(Event::Message),
            TRUST_CENTER_JOIN => {
                let (nwk, ieee, status, decision) = (r.u16()?, r.u64()?, r.u8()?, r.u8()?);
                match (status, decision) {
                    (2, _) => Some(Event::Left { ieee }),
                    (_, 2) => None, // refused
                    _ => Some(Event::Joined { nwk, ieee, new: status == 1 }),
                }
            }
            MESSAGE_SENT => {
                let (status, tag) = if self.version < 14 {
                    r.bytes(1 + 2 + 11)?;
                    let tag = r.u8()?;
                    (u32::from(r.u8()?), tag)
                } else {
                    let status = r.u32()?;
                    r.bytes(1 + 2 + 11)?;
                    (status, r.u16()? as u8)
                };
                Some(Event::Sent { tag, ok: status == 0 })
            }
            STACK_STATUS => {
                let status = if self.version < 14 { r.u8()?.into() } else { r.u32()? };
                Some(if status == if self.version < 14 { 0x91 } else { 0x16 } { Event::Down } else { Event::Changed })
            }
            _ => None,
        }
    }
}

impl Radio for Ember {
    fn fd(&self) -> RawFd {
        self.port.fd()
    }

    fn start(&mut self, want: Option<&Network>, may_form: bool, ignored: Option<&str>) -> Result<Started, Fail> {
        self.ash = Ash::new(Instant::now());
        (self.version, self.sequence) = (0, 0);
        self.callbacks.clear();
        while !self.ash.connected() {
            self.pump(50)?;
        }
        self.configure()?;
        let ieee = Reader(&self.command(GET_EUI64, &[])?).u64().ok_or_else(short)?;
        let mark = format!("{ieee:016x}/{}", self.version);
        let known = want.is_some() && ignored == Some(mark.as_str());

        // parent information in tokens, rejoin as before
        let answer = self.command(NETWORK_INIT, &[0x03, 0x00])?;
        let status = self.status(&mut Reader(&answer))?;
        let not_joined = if self.version < 14 { 0x93 } else { 0x17 };
        let mut have = None;
        if status == 0 {
            self.wait_for_network(true)?;
            match (self.current()?, want) {
                // somebody else's network that it is only a part of
                (None, _) if may_form => self.leave()?,
                // another network, or a counter from before another stick led it: take up what we kept. The PAN id
                // and channel are the network's to change, so they don't count.
                // A stick that was found not to take a counter over is off as soon as it is behind at all.
                (Some(now), Some(w)) if (w.extended_pan, w.key) != (now.extended_pan, now.key) || now.counter.saturating_add(COUNTER_JUMP / 2) < w.counter || known && now.counter < w.counter => {
                    self.leave()?;
                    if known {
                        return Err(Fail::Counter(mark));
                    }
                }
                (now, _) => have = now,
            }
        } else if status != not_joined {
            return Err(Fail::Refused(format!("the stick could not take up its network (code {status:#x})")));
        }
        let formed = have.is_none();
        let mut least = want.map_or(0, |w| w.counter);
        if formed {
            if !may_form {
                return Err(Fail::Refused("the stick holds no network of its own".into()));
            }
            if known {
                return Err(Fail::Counter(mark));
            }
            match want {
                Some(w) => {
                    let mut n = w.clone();
                    n.counter = n.counter.saturating_add(COUNTER_JUMP);
                    least = n.counter;
                    self.form(&n, true)?;
                }
                None => {
                    let pan = 1 + u16::from_le_bytes(random()) % 0xFFFD;
                    let channel = self.quietest()?;
                    let n = Network { pan, extended_pan: random(), channel, update_id: 0, key: random(), key_sequence: 0, counter: 0, link_key: random() };
                    self.form(&n, false)?;
                }
            }
            have = self.current()?;
        }
        let mut network = have.ok_or_else(short)?;
        // formed with what we kept and still counting from long before it: going on would lose every device's trust
        if formed && want.is_some_and(|w| network.counter < w.counter.saturating_add(COUNTER_JUMP / 2)) {
            self.leave()?; // or it takes the network up on the next start, with its counter far behind
            return Err(Fail::Counter(mark));
        }
        let behind = network.counter < least;
        network.counter = network.counter.max(least);
        if let Some(w) = want {
            // the stick holds the hashed link key; what we were told stays what we tell
            network.link_key = w.link_key;
        }
        // a many-to-one route so that devices find their way back to us
        self.command(SET_CONCENTRATOR, &[1, 0xF9, 0xFF, 5, 0, 60, 0, 3, 1, 0])?;
        Ok(Started { network, ieee, formed, behind })
    }

    fn permit(&mut self, seconds: u8, only: Option<(u64, [u8; 16])>) -> Result<(), Fail> {
        // closing, and one device's own code, both end what was let in before
        if seconds == 0 || only.is_some() {
            self.command(CLEAR_TRANSIENT_KEYS, &[])?;
        }
        if seconds > 0 {
            let (device, key) = only.unwrap_or((u64::MAX, WELL_KNOWN));
            let mut p = device.to_le_bytes().to_vec();
            p.extend_from_slice(&key);
            if self.version < 14 {
                p.push(0);
            }
            if Reader(&self.command(IMPORT_TRANSIENT_KEY, &p)?).u32() != Some(0) {
                return Err(Fail::Refused("the stick would not take the joining key".into()));
            }
        }
        self.joining(seconds > 0)?;
        self.must(PERMIT_JOINING, &[seconds], "open the network")
    }

    fn send(&mut self, m: &Message, tag: u8) -> Result<bool, Fail> {
        let broadcast = m.broadcast;
        if !broadcast && !unicast(m.nwk) {
            return Ok(false);
        }
        let mut aps = m.profile.to_le_bytes().to_vec();
        aps.extend_from_slice(&m.cluster.to_le_bytes());
        // retry and find a route; a broadcast has neither
        aps.extend_from_slice(&[m.source, m.destination]);
        aps.extend_from_slice(&if broadcast { 0u16 } else { 0x0140 }.to_le_bytes());
        aps.extend_from_slice(&[0, 0, 0]);
        let mut p = Vec::new();
        if broadcast {
            if self.version >= 14 {
                p.extend_from_slice(&[0xFF, 0xFF]); // no alias: the null node id
            }
            p.extend_from_slice(&m.nwk.to_le_bytes());
            if self.version >= 14 {
                p.push(0);
            }
            p.extend(aps);
            p.push(30); // radius
        } else {
            p.push(0); // direct
            p.extend_from_slice(&m.nwk.to_le_bytes());
            p.extend(aps);
        }
        p.push(tag);
        if self.version >= 14 {
            p.push(0);
        }
        p.push(m.data.len().min(100) as u8);
        p.extend_from_slice(&m.data[..m.data.len().min(100)]);
        let answer = self.command(if broadcast { SEND_BROADCAST } else { SEND_UNICAST }, &p)?;
        Ok(self.status(&mut Reader(&answer))? == 0)
    }

    fn poll(&mut self) -> Result<Vec<Event>, Fail> {
        self.pump(0)?;
        self.sort(None)?;
        let callbacks: Vec<_> = self.callbacks.drain(..).collect();
        Ok(callbacks.iter().filter_map(|(id, p)| self.event(*id, p)).collect())
    }

    fn waiting(&self) -> bool {
        !self.callbacks.is_empty()
    }

    fn look(&mut self) -> Result<(u16, u8, u8, u32), Fail> {
        let Some((_, pan, channel, update_id)) = self.parameters()? else { return Err(Fail::Restarted) };
        Ok((pan, channel, update_id, self.key_info()?.1))
    }

    fn version(&self) -> u8 {
        self.version
    }
}
