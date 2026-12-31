//! The devices of the network: who they are, what they said, and what they are asked to do.

use std::collections::{BTreeMap, VecDeque};
use std::time::{Duration, Instant};

use serde_json::{Map, Value as Json, json};

use crate::radio::{Event, Fail, Message, Radio, Reader};
use crate::zcl::{self, Value};

const MAX_DEVICES: usize = 250;
const MAX_POINTS: usize = 32;
const MAX_ORDERS: usize = 32;
const PROFILE: u16 = 0x0104;
/// A sleeping device picks a frame up from its parent within 7.68 s.
const PATIENCE: Duration = Duration::from_secs(8);
const TRIES: u8 = 3;

#[derive(Clone, Copy, PartialEq)]
enum Step {
    Node,
    Endpoints,
    Simple(u8),
    Basic(u8),
    Home(u8), // tells an alarm sensor whom to tell
    Enroll(u8),
    Zone(u8),
    Bind(u8, u16),
    Report(u8, u16),
    Read(u8, u16),
}

struct Waiting {
    sequence: u8,
    zdo: bool,
    until: Instant,
    tries: u8,
}

struct Point {
    id: String,
    measures: &'static str,
    value: Option<f64>,
}

#[derive(Default)]
struct Device {
    nwk: u16,
    model: String,
    maker: String,
    mains: bool,
    done: bool,
    endpoints: Vec<(u8, Vec<u16>)>, // with their server clusters
    zone: u16,
    scales: Vec<(u16, u16, f64)>,
    points: Vec<Point>,
    steps: VecDeque<Step>,
    waiting: Option<Waiting>,
    asked: Option<Instant>, // when the interview last began
    bound: u64,             // the coordinator it reports to
}

impl Device {
    /// A lock is listed and never touched.
    fn lock(&self) -> bool {
        self.endpoints.iter().any(|(_, c)| c.contains(&zcl::DOOR_LOCK))
    }
}

struct Order {
    n: u64,
    ieee: u64,
    endpoint: u8,
    cluster: u16,
    attribute: u16,
    want: f64,
    sequence: u8,
    until: Instant,
    again: Option<Instant>, // ask once more how it is
}

#[derive(Default)]
pub struct Hub {
    pub ieee: u64,
    devices: BTreeMap<u64, Device>,
    /// Removed without their word: told to leave when they turn up.
    forgotten: VecDeque<u64>,
    orders: Vec<Order>,
    leaving: Vec<(u64, u64, u8, bool, Instant)>, // order, device, sequence, forced
    strangers: VecDeque<(u16, Instant)>,
    sequence: u8,
    pub lines: Vec<Json>,
    pub changed: bool,
}

pub fn id(ieee: u64) -> String {
    format!("0x{ieee:016x}")
}

pub fn parse_id(text: &str) -> Option<u64> {
    u64::from_str_radix(text.strip_prefix("0x").unwrap_or(text), 16).ok().filter(|_| text.len() <= 18)
}

fn settable(measures: &str) -> bool {
    matches!(measures, "onOff" | "level" | "colorTemp" | "cover")
}

fn frame(nwk: u16, profile: u16, cluster: u16, endpoint: u8, data: Vec<u8>) -> Message {
    let source = u8::from(profile != 0);
    Message { nwk, profile, cluster, source, destination: endpoint, data }
}

/// A command that all clusters share, or with `own` one of the cluster's.
fn zcl_frame(own: bool, sequence: u8, command: u8, rest: &[u8]) -> Vec<u8> {
    let mut data = vec![u8::from(own), sequence, command];
    data.extend_from_slice(rest);
    data
}

impl Hub {
    fn next(&mut self) -> u8 {
        self.sequence = self.sequence.wrapping_add(1);
        self.sequence
    }

    fn say(&mut self, line: Json) {
        self.lines.push(line);
    }

    fn done(&mut self, n: u64, ok: bool, why: &str) {
        self.say(json!({"e": "done", "n": n, "ok": ok, "why": why}));
    }

    pub fn describe(&mut self, ieee: u64) {
        let Some(d) = self.devices.get(&ieee) else { return };
        let lock = d.lock();
        let points: Vec<Json> = d.points.iter().map(|p| {
            let unit = zcl::measure(p.measures).map_or("", |m| m.1);
            json!({"id": p.id, "measures": p.measures, "unit": unit, "switch": p.measures == "onOff" && !lock, "set": settable(p.measures) && !lock, "value": p.value})
        }).collect();
        let line = json!({"e": "device", "id": id(ieee), "model": d.model, "maker": d.maker, "mains": d.mains, "lock": lock, "interviewed": d.done, "points": points});
        self.say(line);
    }

    pub fn list(&mut self) {
        for ieee in self.devices.keys().copied().collect::<Vec<_>>() {
            self.describe(ieee);
        }
    }

    fn by_nwk(&self, nwk: u16) -> Option<u64> {
        self.devices.iter().find(|(_, d)| d.nwk == nwk).map(|(&ieee, _)| ieee)
    }

    /// A device under its address; None when there are too many.
    fn known(&mut self, ieee: u64, nwk: u16) -> Option<&mut Device> {
        if !self.devices.contains_key(&ieee) && (self.devices.len() >= MAX_DEVICES || ieee == 0 || ieee == u64::MAX || ieee == self.ieee) {
            return None;
        }
        // an address belongs to one device; who had it is found again by its next message
        for (_, other) in self.devices.iter_mut().filter(|(i, d)| **i != ieee && d.nwk == nwk) {
            other.nwk = 0xFFFE;
        }
        let d = self.devices.entry(ieee).or_default();
        self.changed |= d.nwk != nwk;
        d.nwk = nwk;
        Some(d)
    }

    fn interview(&mut self, radio: &mut dyn Radio, ieee: u64) -> Result<(), Fail> {
        let Some(d) = self.devices.get_mut(&ieee) else { return Ok(()) };
        d.done = false;
        d.asked = Some(Instant::now());
        d.waiting = None;
        d.steps = [Step::Node, Step::Endpoints].into();
        self.advance(radio, ieee)
    }

    fn request(&self, ieee: u64, d: &Device, step: Step, sequence: u8) -> (Message, bool) {
        let [low, high] = d.nwk.to_le_bytes();
        let zdo = |cluster, rest: &[u8]| {
            let mut data = vec![sequence];
            data.extend_from_slice(rest);
            (frame(d.nwk, 0, cluster, 0, data), true)
        };
        let ask = |endpoint, cluster, own, command, rest: &[u8]| (frame(d.nwk, PROFILE, cluster, endpoint, zcl_frame(own, sequence, command, rest)), true);
        let attributes = |list: &[u16]| list.iter().flat_map(|a| a.to_le_bytes()).collect::<Vec<u8>>();
        match step {
            Step::Node => zdo(0x0002, &[low, high]),
            Step::Endpoints => zdo(0x0005, &[low, high]),
            Step::Simple(ep) => zdo(0x0004, &[low, high, ep]),
            // Tuya devices start reporting only after somebody has read these, 0xFFFE among them
            Step::Basic(ep) => ask(ep, zcl::BASIC, false, zcl::READ, &attributes(&[4, 0, 1, 5, 7, 0xFFFE])),
            Step::Home(ep) => {
                let mut rest = vec![0x10, 0x00, 0xF0];
                rest.extend_from_slice(&self.ieee.to_le_bytes());
                ask(ep, zcl::IAS_ZONE, false, zcl::WRITE, &rest)
            }
            Step::Enroll(ep) => (ask(ep, zcl::IAS_ZONE, true, 0x00, &[0, 1]).0, false),
            Step::Zone(ep) => ask(ep, zcl::IAS_ZONE, false, zcl::READ, &attributes(&[1, 2])),
            Step::Bind(ep, cluster) => {
                let mut rest = id_bytes(ieee);
                rest.push(ep);
                rest.extend_from_slice(&cluster.to_le_bytes());
                rest.push(3); // to a device and endpoint
                rest.extend(id_bytes(self.ieee));
                rest.push(1);
                zdo(0x0021, &rest)
            }
            Step::Report(ep, cluster) => {
                let mut rest = Vec::new();
                for &(attribute, kind, least, most, change) in zcl::reporting(cluster) {
                    rest.push(0);
                    rest.extend_from_slice(&attribute.to_le_bytes());
                    rest.push(kind);
                    rest.extend_from_slice(&least.to_le_bytes());
                    rest.extend_from_slice(&most.to_le_bytes());
                    rest.extend_from_slice(change);
                }
                ask(ep, cluster, false, zcl::CONFIGURE_REPORTING, &rest)
            }
            Step::Read(ep, cluster) => ask(ep, cluster, false, zcl::READ, &attributes(&zcl::to_read(cluster))),
        }
    }

    /// Sends the next question of a device's interview, when none is under way.
    fn advance(&mut self, radio: &mut dyn Radio, ieee: u64) -> Result<(), Fail> {
        loop {
            let sequence = self.next();
            let Some(d) = self.devices.get(&ieee) else { return Ok(()) };
            let Some(&step) = d.steps.front() else { return Ok(()) };
            if d.waiting.is_some() {
                return Ok(());
            }
            let (message, answered) = self.request(ieee, d, step, sequence);
            radio.send(&message, sequence)?;
            let Some(d) = self.devices.get_mut(&ieee) else { return Ok(()) };
            if answered {
                d.waiting = Some(Waiting { sequence, zdo: message.profile == 0, until: Instant::now() + PATIENCE, tries: 1 });
                return Ok(());
            }
            self.step_done(ieee);
        }
    }

    fn step_done(&mut self, ieee: u64) {
        let Some(d) = self.devices.get_mut(&ieee) else { return };
        d.waiting = None;
        d.steps.pop_front();
        if d.steps.is_empty() && !d.done {
            d.done = true;
            d.bound = self.ieee;
            self.changed = true;
            self.say(json!({"e": "join", "id": id(ieee), "state": "interviewed"}));
            self.describe(ieee);
        }
    }

    /// What follows from a simple descriptor.
    fn plan(d: &mut Device, endpoint: u8, clusters: &[u16]) {
        if clusters.contains(&zcl::BASIC) && !d.steps.iter().any(|s| matches!(s, Step::Basic(_))) && d.model.is_empty() {
            d.steps.push_back(Step::Basic(endpoint));
        }
        if clusters.contains(&zcl::IAS_ZONE) {
            d.steps.extend([Step::Home(endpoint), Step::Enroll(endpoint), Step::Zone(endpoint)]);
        }
        for &c in clusters {
            if !zcl::reporting(c).is_empty() {
                d.steps.extend([Step::Bind(endpoint, c), Step::Report(endpoint, c), Step::Read(endpoint, c)]);
            }
        }
    }

    /// Takes the answer to the interview's question; false when it was about something else.
    fn answered(&mut self, ieee: u64, m: &Message) -> bool {
        let Some(d) = self.devices.get_mut(&ieee) else { return false };
        let zdo = m.profile == 0;
        let (sequence, body) = if zdo {
            match m.data.split_first() {
                Some((&s, rest)) => (s, rest),
                None => return false,
            }
        } else {
            match zcl::header(&m.data) {
                // a report has the device's own numbering and answers nothing
                Some((h, rest)) if h.command != zcl::REPORT && !h.own => (h.sequence, rest),
                _ => return false,
            }
        };
        if !d.waiting.as_ref().is_some_and(|w| w.sequence == sequence && w.zdo == zdo) {
            return false;
        }
        let Some(&step) = d.steps.front() else { return false };
        let mut r = Reader(body);
        match step {
            Step::Endpoints => {
                let (status, _, n) = (r.u8(), r.u16(), r.u8());
                if status != Some(0) {
                    return self.gave_up(ieee);
                }
                for &ep in r.bytes(n.unwrap_or(0).into()).unwrap_or_default().iter().take(8) {
                    // 242 is Green Power's
                    if ep > 0 && ep < 241 {
                        d.steps.push_back(Step::Simple(ep));
                    }
                }
            }
            Step::Simple(ep) => {
                let parsed = (|| {
                    let (status, _, _, _) = (r.u8()?, r.u16()?, r.u8()?, r.u8()?);
                    let (_profile, _device, _version, n) = (r.u16()?, r.u16()?, r.u8()?, r.u8()?);
                    let clusters: Vec<u16> = (0..n.min(32)).map_while(|_| r.u16()).collect();
                    (status == 0).then_some(clusters)
                })();
                let Some(clusters) = parsed else { return self.gave_up(ieee) };
                d.endpoints.retain(|e| e.0 != ep);
                d.endpoints.push((ep, clusters.clone()));
                Self::plan(d, ep, &clusters);
            }
            _ => {}
        }
        self.step_done(ieee);
        true
    }

    /// The interview can't go on. What the device reports by itself still counts.
    fn gave_up(&mut self, ieee: u64) -> bool {
        if let Some(d) = self.devices.get_mut(&ieee) {
            d.steps.clear();
            d.waiting = None;
            self.say(json!({"e": "join", "id": id(ieee), "state": "failed"}));
            self.describe(ieee);
        }
        true
    }

    fn tell(&mut self, ieee: u64, point: String, measures: &'static str, value: f64) {
        let Some(d) = self.devices.get_mut(&ieee) else { return };
        if !value.is_finite() {
            return;
        }
        let at = d.points.iter().position(|p| p.id == point);
        let new = at.is_none();
        match at {
            Some(i) => (d.points[i].measures, d.points[i].value) = (measures, Some(value)),
            None if d.points.len() < MAX_POINTS => d.points.push(Point { id: point.clone(), measures, value: Some(value) }),
            None => return,
        }
        if new {
            self.changed = true;
            self.describe(ieee);
        }
        self.say(json!({"e": "value", "id": id(ieee), "point": point, "value": value}));
    }

    fn attributes(&mut self, ieee: u64, endpoint: u8, cluster: u16, list: Vec<(u16, Value)>) {
        for (attribute, v) in list {
            let Some(d) = self.devices.get_mut(&ieee) else { return };
            match v {
                Value::Bytes(b) if cluster == zcl::BASIC && matches!(attribute, 4 | 5) => {
                    let name = zcl::text(b);
                    let field = if attribute == 4 { &mut d.maker } else { &mut d.model };
                    if *field != name {
                        *field = name;
                        self.changed = true;
                        self.describe(ieee);
                    }
                }
                Value::Bytes(b) => {
                    for (measures, v) in zcl::xiaomi(cluster, attribute, &d.model.clone(), b) {
                        self.tell(ieee, format!("{endpoint}/{measures}"), measures, v);
                    }
                }
                Value::Number(v) if cluster == zcl::IAS_ZONE && attribute == 1 => {
                    d.zone = v as u16;
                    self.changed = true;
                }
                Value::Number(v) if cluster == zcl::IAS_ZONE && attribute == 2 => self.alarm(ieee, endpoint, v as u16),
                Value::Number(v) if zcl::is_scale(cluster, attribute) => {
                    d.scales.retain(|s| (s.0, s.1) != (cluster, attribute));
                    d.scales.push((cluster, attribute, v));
                    self.changed = true;
                }
                Value::Number(v) => {
                    let scale = |a| d.scales.iter().find(|s| (s.0, s.1) == (cluster, a)).map_or(1.0, |s| s.2).max(1.0);
                    let Some((mut measures, v)) = zcl::meaning(cluster, attribute, v, scale) else { continue };
                    // a plug that measures power twice says it through one of them
                    if cluster == zcl::METERING && measures == "power" && d.endpoints.iter().any(|e| e.1.contains(&zcl::ELECTRICAL)) {
                        continue;
                    }
                    if measures == "onOff" && d.model.starts_with("lumi.sensor_magnet") {
                        measures = "contact";
                    }
                    self.tell(ieee, format!("{endpoint}/{measures}"), measures, v);
                    self.confirm(ieee, endpoint, cluster, attribute, v);
                }
                Value::Nothing => {}
            }
        }
    }

    fn alarm(&mut self, ieee: u64, endpoint: u8, status: u16) {
        let Some(d) = self.devices.get(&ieee) else { return };
        let guess = match d.model.as_str() {
            m if m.starts_with("lumi.sensor_wleak") => Some("leak"),
            _ => zcl::zone(d.zone),
        };
        if let Some(measures) = guess {
            self.tell(ieee, format!("{endpoint}/{measures}"), measures, f64::from(status & 3 != 0));
        }
    }

    fn confirm(&mut self, ieee: u64, endpoint: u8, cluster: u16, attribute: u16, value: f64) {
        let fits = |o: &Order| (o.ieee, o.endpoint, o.cluster, o.attribute) == (ieee, endpoint, cluster, attribute) && (o.want - value).abs() <= 1.0 && (cluster != zcl::ON_OFF || o.want == value);
        for o in self.orders.extract_if(.., |o| fits(o)).collect::<Vec<_>>() {
            self.done(o.n, true, "state");
        }
    }

    fn message(&mut self, radio: &mut dyn Radio, m: Message) -> Result<(), Fail> {
        if m.profile == 0 {
            return self.device_object(radio, m);
        }
        let Some(ieee) = self.by_nwk(m.nwk) else { return self.stranger(radio, m.nwk) };
        let Some((h, body)) = zcl::header(&m.data) else { return Ok(()) };
        match (h.own, h.command) {
            (false, zcl::REPORT | zcl::READ_ANSWER) => self.attributes(ieee, m.source, m.cluster, zcl::attributes(body, h.command == zcl::READ_ANSWER)),
            (false, zcl::DEFAULT_ANSWER) if body.get(1).is_some_and(|&s| s != 0) => {
                for o in self.orders.extract_if(.., |o| o.ieee == ieee && o.sequence == h.sequence).collect::<Vec<_>>() {
                    self.done(o.n, false, "the device refused");
                }
            }
            (false, zcl::DEFAULT_ANSWER) => {
                for o in self.orders.extract_if(.., |o| o.ieee == ieee && o.sequence == h.sequence && o.cluster == zcl::COVER).collect::<Vec<_>>() {
                    self.done(o.n, true, "accepted"); // it moves for a while; its position follows
                }
            }
            (true, 0x00) if m.cluster == zcl::IAS_ZONE => {
                if let Some(status) = Reader(body).u16() {
                    self.alarm(ieee, m.source, status);
                }
            }
            (true, 0x01) if m.cluster == zcl::IAS_ZONE => {
                if let Some(kind) = Reader(body).u16() {
                    if let Some(d) = self.devices.get_mut(&ieee) {
                        d.zone = kind;
                    }
                    let sequence = h.sequence;
                    radio.send(&frame(m.nwk, PROFILE, zcl::IAS_ZONE, m.source, zcl_frame(true, sequence, 0x00, &[0, 1])), sequence)?;
                }
            }
            (true, 0x01 | 0x02 | 0x06) if m.cluster == zcl::TUYA => {
                let maker = self.devices.get(&ieee).map_or_else(String::new, |d| d.maker.clone());
                for (measures, v) in zcl::tuya(&maker, body) {
                    self.tell(ieee, format!("tuya/{measures}"), measures, v);
                }
            }
            _ => {}
        }
        // after what it says is noted: the interview may be complete with this
        let answer = self.answered(ieee, &m);
        // some devices repeat themselves until they are told that they were heard
        if !h.quiet && !answer && (h.own || h.command == zcl::REPORT) {
            let data = vec![0x10, h.sequence, zcl::DEFAULT_ANSWER, h.command, 0];
            radio.send(&frame(m.nwk, PROFILE, m.cluster, m.source, data), self.next())?;
        }
        // awake now: the chance to finish an interview that did not
        let due = self.devices.get(&ieee).is_some_and(|d| !d.done && d.steps.is_empty() && d.asked.is_none_or(|t| t.elapsed() > Duration::from_secs(30)));
        if due { self.interview(radio, ieee) } else { self.advance(radio, ieee) }
    }

    /// Someone who has our key but that we don't know, such as after a move from other software.
    fn stranger(&mut self, radio: &mut dyn Radio, nwk: u16) -> Result<(), Fail> {
        if nwk == 0 || nwk >= 0xFFF8 || self.strangers.iter().any(|s| s.0 == nwk && s.1.elapsed() < Duration::from_secs(10)) {
            return Ok(());
        }
        self.strangers.retain(|s| s.0 != nwk);
        if self.strangers.len() >= 16 {
            self.strangers.pop_front();
        }
        self.strangers.push_back((nwk, Instant::now()));
        let sequence = self.next();
        let [low, high] = nwk.to_le_bytes();
        radio.send(&frame(nwk, 0, 0x0001, 0, vec![sequence, low, high, 0, 0]), sequence)?;
        Ok(())
    }

    fn device_object(&mut self, radio: &mut dyn Radio, m: Message) -> Result<(), Fail> {
        let mut r = Reader(&m.data);
        let Some(sequence) = r.u8() else { return Ok(()) };
        match m.cluster {
            // a device says it is here, under a new address perhaps
            0x0013 => {
                let (Some(nwk), Some(ieee), Some(capability)) = (r.u16(), r.u64(), r.u8()) else { return Ok(()) };
                return self.arrived(radio, ieee, nwk, Some(capability & 0x04 != 0), false);
            }
            0x8001 => {
                let (Some(0), Some(ieee), Some(nwk)) = (r.u8(), r.u64(), r.u16()) else { return Ok(()) };
                return self.arrived(radio, ieee, nwk, None, false);
            }
            0x8034 => {
                let status = r.u8();
                if let Some(i) = self.leaving.iter().position(|l| l.2 == sequence && self.devices.get(&l.1).is_some_and(|d| d.nwk == m.nwk)) {
                    let (n, ieee, ..) = self.leaving.remove(i);
                    if status == Some(0) {
                        self.forget(ieee);
                        self.done(n, true, "left");
                    } else {
                        self.done(n, false, "the device would not leave");
                    }
                }
                return Ok(());
            }
            _ => {}
        }
        let Some(ieee) = self.by_nwk(m.nwk) else { return Ok(()) };
        if m.cluster == 0x8002 && self.devices.get(&ieee).is_some_and(|d| d.waiting.as_ref().is_some_and(|w| w.sequence == sequence)) {
            // node descriptor: bit 2 of the MAC flags says mains
            let (status, capability) = (m.data.get(1), m.data.get(6));
            if let (Some(0), Some(&c), Some(d)) = (status, capability, self.devices.get_mut(&ieee)) {
                d.mains = c & 0x04 != 0;
            }
        }
        if matches!(m.cluster, 0x8002 | 0x8004 | 0x8005 | 0x8021) {
            self.answered(ieee, &m);
        }
        self.advance(radio, ieee)
    }

    fn arrived(&mut self, radio: &mut dyn Radio, ieee: u64, nwk: u16, mains: Option<bool>, joined: bool) -> Result<(), Fail> {
        if self.forgotten.contains(&ieee) {
            if !joined {
                return self.send_leave(radio, ieee, nwk).map(drop);
            }
            self.forgotten.retain(|&i| i != ieee);
        }
        let new = !self.devices.contains_key(&ieee);
        let Some(d) = self.known(ieee, nwk) else { return Ok(()) };
        d.mains = mains.unwrap_or(d.mains);
        let done = d.done && d.bound != 0;
        let busy = !d.steps.is_empty();
        let moved = d.done && d.bound != self.ieee;
        if new || joined {
            self.say(json!({"e": "join", "id": id(ieee), "state": "joined"}));
        }
        // once more after a fresh join, after a change of coordinator, or when it never finished
        if joined || moved || !done && !busy {
            self.interview(radio, ieee)
        } else {
            self.advance(radio, ieee)
        }
    }

    pub fn event(&mut self, radio: &mut dyn Radio, event: Event) -> Result<(), Fail> {
        match event {
            Event::Message(m) => self.message(radio, m)?,
            Event::Joined { nwk, ieee, new } => self.arrived(radio, ieee, nwk, None, new)?,
            Event::Left { ieee } => {
                // the stick may say this before the device's own answer to our order
                for l in self.leaving.extract_if(.., |l| l.1 == ieee).collect::<Vec<_>>() {
                    self.done(l.0, true, "left");
                }
                if self.devices.contains_key(&ieee) {
                    self.forget(ieee);
                    self.forgotten.retain(|&i| i != ieee);
                }
            }
            Event::Sent { tag, ok } => {
                let Some(i) = self.orders.iter().position(|o| o.sequence == tag) else { return Ok(()) };
                if !ok {
                    let o = self.orders.remove(i);
                    self.done(o.n, false, "it did not reach the device");
                } else if self.orders[i].cluster != zcl::COVER {
                    self.ask_back(radio, i)?;
                }
            }
            Event::Down => return Err(Fail::Restarted),
        }
        Ok(())
    }

    fn ask_back(&mut self, radio: &mut dyn Radio, i: usize) -> Result<(), Fail> {
        let sequence = self.next();
        let o = &mut self.orders[i];
        o.again = Some(Instant::now() + Duration::from_millis(700));
        let Some(d) = self.devices.get(&o.ieee) else { return Ok(()) };
        let data = zcl_frame(false, sequence, zcl::READ, &o.attribute.to_le_bytes());
        radio.send(&frame(d.nwk, PROFILE, o.cluster, o.endpoint, data), sequence)?;
        Ok(())
    }

    /// One order to switch or set something; "done" tells later how it went.
    pub fn set(&mut self, radio: &mut dyn Radio, n: u64, ieee: u64, point: &str, value: f64) -> Result<(), Fail> {
        let sequence = self.next();
        let found = self.devices.get(&ieee).and_then(|d| {
            let p = d.points.iter().find(|p| p.id == point)?;
            let endpoint: u8 = p.id.split_once('/')?.0.parse().ok()?;
            (!d.lock() && settable(p.measures)).then_some((d.nwk, endpoint, p.measures))
        });
        let Some((nwk, endpoint, measures)) = found else {
            self.done(n, false, "there is nothing to set there");
            return Ok(());
        };
        if !value.is_finite() || self.orders.len() >= MAX_ORDERS {
            self.done(n, false, "not now");
            return Ok(());
        }
        let percent = value.clamp(0.0, 100.0);
        let mireds = value.clamp(100.0, 1000.0) as u16;
        let (cluster, attribute, command, rest, want) = match measures {
            "onOff" => (zcl::ON_OFF, 0, u8::from(value != 0.0), vec![], f64::from(value != 0.0)),
            "level" => (zcl::LEVEL, 0, 0x04, vec![(percent * 2.54).round() as u8, 3, 0], percent.round()),
            "colorTemp" => (zcl::COLOR, 7, 0x0A, [mireds.to_le_bytes(), [3, 0]].concat(), f64::from(mireds)),
            _ => (zcl::COVER, 8, 0x05, vec![100 - percent.round() as u8], percent.round()),
        };
        // a newer order for the same thing replaces the older one
        for o in self.orders.extract_if(.., |o| (o.ieee, o.endpoint, o.cluster) == (ieee, endpoint, cluster)).collect::<Vec<_>>() {
            self.done(o.n, false, "another order came after it");
        }
        self.orders.push(Order { n, ieee, endpoint, cluster, attribute, want, sequence, until: Instant::now() + PATIENCE + Duration::from_secs(2), again: None });
        if !radio.send(&frame(nwk, PROFILE, cluster, endpoint, zcl_frame(true, sequence, command, &rest)), sequence)? {
            self.orders.pop();
            self.done(n, false, "the stick is too busy");
        }
        Ok(())
    }

    fn send_leave(&mut self, radio: &mut dyn Radio, ieee: u64, nwk: u16) -> Result<u8, Fail> {
        let sequence = self.next();
        let mut data = vec![sequence];
        data.extend(id_bytes(ieee));
        data.push(0); // don't rejoin, keep no children
        radio.send(&frame(nwk, 0, 0x0034, 0, data), sequence)?;
        Ok(sequence)
    }

    pub fn remove(&mut self, radio: &mut dyn Radio, n: u64, ieee: u64, force: bool) -> Result<(), Fail> {
        let Some(nwk) = self.devices.get(&ieee).map(|d| d.nwk) else {
            self.done(n, false, "no such device");
            return Ok(());
        };
        let sent = self.send_leave(radio, ieee, nwk);
        if sent.is_err() {
            self.done(n, false, "the stick failed, not confirmed");
        }
        let sequence = sent?;
        if force {
            self.forget(ieee);
            self.done(n, true, "forgotten without its word");
        } else if self.leaving.len() < MAX_ORDERS {
            self.leaving.push((n, ieee, sequence, force, Instant::now() + PATIENCE));
        } else {
            self.done(n, false, "not now");
        }
        Ok(())
    }

    fn forget(&mut self, ieee: u64) {
        self.devices.remove(&ieee);
        self.forgotten.retain(|&i| i != ieee);
        if self.forgotten.len() >= 64 {
            self.forgotten.pop_front();
        }
        self.forgotten.push_back(ieee);
        self.changed = true;
        self.say(json!({"e": "left", "id": id(ieee)}));
    }

    /// Time passes: questions are repeated or dropped.
    pub fn tick(&mut self, radio: &mut dyn Radio, now: Instant) -> Result<(), Fail> {
        for o in self.orders.extract_if(.., |o| now >= o.until).collect::<Vec<_>>() {
            self.done(o.n, false, "the device did not confirm it");
        }
        for l in self.leaving.extract_if(.., |l| now >= l.4).collect::<Vec<_>>() {
            self.done(l.0, false, "the device does not answer");
        }
        for i in 0..self.orders.len() {
            if self.orders[i].again.is_some_and(|t| now >= t) {
                self.ask_back(radio, i)?;
            }
        }
        let late: Vec<u64> = self.devices.iter().filter(|(_, d)| d.waiting.as_ref().is_some_and(|w| now >= w.until)).map(|(&i, _)| i).collect();
        for ieee in late {
            let sequence = self.next();
            let Some(d) = self.devices.get(&ieee) else { continue };
            let (Some(w), Some(&step)) = (&d.waiting, d.steps.front()) else { continue };
            let tries = w.tries;
            if tries < TRIES {
                let (message, _) = self.request(ieee, d, step, sequence);
                radio.send(&message, sequence)?;
                if let Some(d) = self.devices.get_mut(&ieee) {
                    d.waiting = Some(Waiting { sequence, zdo: message.profile == 0, until: now + PATIENCE, tries: tries + 1 });
                }
            } else if matches!(step, Step::Node | Step::Endpoints | Step::Simple(_)) {
                self.gave_up(ieee);
            } else {
                self.step_done(ieee);
                self.advance(radio, ieee)?;
            }
        }
        // one device that has questions left and none under way, per tick
        let idle = self.devices.iter().find(|(_, d)| d.waiting.is_none() && !d.steps.is_empty()).map(|(&i, _)| i);
        idle.map_or(Ok(()), |ieee| self.advance(radio, ieee))
    }

    /// After a start: orders from before are never sent again; mains devices are asked how they are.
    pub fn restarted(&mut self) {
        for o in std::mem::take(&mut self.orders) {
            self.done(o.n, false, "the stick restarted, not confirmed");
        }
        for l in std::mem::take(&mut self.leaving) {
            self.done(l.0, false, "the stick restarted");
        }
        for d in self.devices.values_mut() {
            d.waiting = None;
            d.steps.clear();
            if d.done && d.mains {
                for (ep, clusters) in &d.endpoints {
                    let reads = clusters.iter().filter(|c| !zcl::reporting(**c).is_empty());
                    d.steps.extend(reads.map(|&c| if d.bound == self.ieee { Step::Read(*ep, c) } else { Step::Bind(*ep, c) }));
                }
            }
        }
    }

    pub fn save(&self) -> Json {
        let devices: Map<String, Json> = self.devices.iter().map(|(&ieee, d)| {
            let points: Vec<Json> = d.points.iter().map(|p| json!([p.id, p.measures])).collect();
            (id(ieee), json!({"nwk": d.nwk, "model": d.model, "maker": d.maker, "mains": d.mains, "done": d.done, "zone": d.zone,
                "bound": id(d.bound), "endpoints": d.endpoints, "scales": d.scales, "points": points}))
        }).collect();
        json!({"devices": devices, "forgotten": self.forgotten.iter().map(|&i| id(i)).collect::<Vec<_>>()})
    }

    pub fn load(&mut self, saved: &Json) {
        let text = |v: &Json| zcl::text(v.as_str().unwrap_or_default().as_bytes());
        let number = |v: &Json| v.as_u64().unwrap_or_default();
        let list = |v: &Json| v.as_array().cloned().unwrap_or_default();
        for (key, v) in saved["devices"].as_object().into_iter().flatten().take(MAX_DEVICES) {
            let Some(ieee) = parse_id(key) else { continue };
            let d = Device {
                nwk: number(&v["nwk"]) as u16,
                model: text(&v["model"]),
                maker: text(&v["maker"]),
                mains: v["mains"] == true,
                done: v["done"] == true,
                zone: number(&v["zone"]) as u16,
                bound: v["bound"].as_str().and_then(parse_id).unwrap_or(0),
                endpoints: list(&v["endpoints"]).iter().take(8).map(|e| (number(&e[0]) as u8, list(&e[1]).iter().take(32).map(|c| number(c) as u16).collect())).collect(),
                scales: list(&v["scales"]).iter().take(16).map(|s| (number(&s[0]) as u16, number(&s[1]) as u16, s[2].as_f64().unwrap_or(1.0))).collect(),
                points: list(&v["points"]).iter().take(MAX_POINTS).filter_map(|p| Some(Point { id: p[0].as_str()?.to_string(), measures: zcl::measure(p[1].as_str()?)?.0, value: None })).collect(),
                ..Device::default()
            };
            self.devices.insert(ieee, d);
        }
        self.forgotten = list(&saved["forgotten"]).iter().filter_map(|v| v.as_str().and_then(parse_id)).take(64).collect();
    }

    /// Address and number of each device, for the backup.
    pub fn members(&self) -> Vec<(u64, u16)> {
        self.devices.iter().map(|(&ieee, d)| (ieee, d.nwk)).collect()
    }
}

fn id_bytes(ieee: u64) -> Vec<u8> {
    ieee.to_le_bytes().to_vec()
}
