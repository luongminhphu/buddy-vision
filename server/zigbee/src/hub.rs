//! The devices of the network: who they are, what they said, and what they are asked to do.

use std::collections::{BTreeMap, VecDeque};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use serde_json::{Map, Value as Json, json};

use crate::radio::{Event, Fail, Message, Radio, Reader, unicast};
use crate::zcl::{self, Value};

const MAX_DEVICES: usize = 250;
const MAX_POINTS: usize = 32;
const MAX_ORDERS: usize = 32;
const PROFILE: u16 = 0x0104;
/// A sleeping device picks a frame up from its parent within 7.68 s.
const PATIENCE: Duration = Duration::from_secs(8);
const TRIES: u8 = 3;
/// A mains device whose interview stopped is asked again this often.
const RETRY: Duration = Duration::from_secs(300);
/// Silence after which a mains device is asked, and a battery one is taken to be gone (as Zigbee2MQTT).
const QUIET_MAINS: Duration = Duration::from_secs(600);
const QUIET_BATTERY: Duration = Duration::from_secs(25 * 3600);
/// Motion sensors that only ever say yes: what Aqara names for theirs.
const OCCUPIED: Duration = Duration::from_secs(90);
/// Questions nobody is waiting for go out one by one, this far apart: a whole home at once drowns the air.
const SPACING: Duration = Duration::from_millis(200);
/// As Zigbee2MQTT polls the plugs that never report their power.
const POLL: Duration = Duration::from_secs(60);
/// 2026-01-01: a clock before it was never set, such as that of a Pi without a battery.
const BUILT: u64 = 1_767_225_600;
const SIREN: Duration = Duration::from_secs(300);
/// The address of a device that we don't know where to find.
const NOWHERE: u16 = 0xFFFE;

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
    asking: bool, // an interview is under way, and its end is to be told
    version: u8,  // of its application
    polled: Option<Instant>,
    told_zone: bool,
    endpoints: Vec<(u8, Vec<u16>)>, // with their server clusters
    covering: Option<u8>,           // the type a window covering names
    zone: u16,
    scales: Vec<(u16, u16, f64)>,
    points: Vec<Point>,
    steps: VecDeque<Step>,
    waiting: Option<Waiting>,
    asked: Option<Instant>, // when the interview last began
    bound: u64,             // the coordinator it reports to
    percent: bool,          // it tells its battery as a percentage
    heard: Option<Instant>,
    offline: bool,
    pings: u8,
    ping: Option<Instant>, // when to ask next whether it is there
    ends: Vec<(String, Instant)>, // points that go back to 0 by themselves
    held: Vec<(u8, u16, u16)>,    // endpoint, cluster, value: said before we knew what it means
}

impl Device {
    fn idle(&self) -> bool {
        self.waiting.is_none() && !self.steps.is_empty() && unicast(self.nwk)
    }

    /// A lock is listed and never touched.
    fn lock(&self) -> bool {
        self.has(zcl::DOOR_LOCK)
    }

    fn has(&self, cluster: u16) -> bool {
        self.endpoints.iter().any(|(_, c)| c.contains(&cluster))
    }

    /// TS011F plugs that only say their power when asked: zigbee-herdsman-converters (MIT), TS011F_plug_3.
    fn polls(&self) -> bool {
        let known = matches!(self.version, 64 | 65 | 68 | 69 | 100 | 160) || (self.version == 67 && self.maker == "_TZ3000_9ni6xxld") || (self.version == 192 && self.maker == "_TZ3000_2uollq9d");
        let reports = ["_TZ3008_tary5dvv", "_TZ3210_iooniers", "_TZ3008_iooniers", "_TZ3008_xvfd3nkp", "_TZ3008_qziabvzj"].contains(&self.maker.as_str());
        known && !reports && self.model == "TS011F" && self.has(zcl::ELECTRICAL)
    }

    fn poll_at(&self) -> Option<Instant> {
        let heard = self.heard.filter(|_| self.done && !self.offline && unicast(self.nwk) && self.polls())?;
        Some(self.polled.unwrap_or(heard) + POLL)
    }

    /// Worth writing down: interviewed, or it has told something.
    fn kept(&self) -> bool {
        self.done || !self.points.is_empty()
    }

    /// When to see whether it is still there; None when there is nothing to wait for.
    fn check(&self) -> Option<Instant> {
        let heard = self.heard.filter(|_| self.done)?;
        if self.mains { unicast(self.nwk).then(|| self.ping.unwrap_or(heard + QUIET_MAINS)) } else { (!self.offline).then(|| heard + QUIET_BATTERY) }
    }

    /// When to ask an unfinished interview again.
    fn retry(&self, now: Instant) -> Option<Instant> {
        (self.mains && !self.done && self.steps.is_empty() && unicast(self.nwk)).then(|| self.asked.map_or(now, |t| t + RETRY))
    }
}

struct Order {
    n: u64,
    ieee: u64,
    point: String,
    endpoint: u8,
    cluster: u16,
    attribute: u16,
    want: f64,
    sequence: u8,
    tag: u8,
    until: Instant,
    again: Option<Instant>, // ask once more how it is
    reads: u8,
    reported: bool, // a Tuya dimmer told its level since the order
    // of a level: what it was, and whether the light was off then
    before: Option<f64>,
    dark: bool,
}

#[derive(Default)]
pub struct Hub {
    pub ieee: u64,
    devices: BTreeMap<u64, Device>,
    /// Removed without their word: told to leave when they turn up.
    forgotten: VecDeque<u64>,
    orders: Vec<Order>,
    leaving: Vec<(u64, u64, u8, Instant)>, // order, device, sequence
    strangers: VecDeque<(u16, Instant)>,
    sequence: u8,
    tag: u8,
    paced: Option<Instant>, // no unasked question before this
    full: bool, // said that no more devices fit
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
    Message { nwk, profile, cluster, source, destination: endpoint, data, broadcast: false }
}

fn unix() -> u64 {
    SystemTime::now().duration_since(UNIX_EPOCH).map_or(0, |t| t.as_secs())
}

/// Reads the machine's time zone, with its rules for summer time, while its file can still be opened.
pub fn load_zone() {
    clock(BUILT);
}

/// Seconds since 2000, UTC, and what local time adds to it; None while the clock was never set.
fn clock(unix: u64) -> Option<(u32, i32)> {
    if unix < BUILT {
        return None;
    }
    let now = unix as libc::time_t;
    let mut local: libc::tm = unsafe { std::mem::zeroed() };
    unsafe { libc::localtime_r(&now, &mut local) };
    Some(((unix - 946_684_800) as u32, local.tm_gmtoff as i32))
}

/// A command that all clusters share, or with `own` one of the cluster's.
fn zcl_frame(own: bool, sequence: u8, command: u8, rest: &[u8]) -> Vec<u8> {
    let mut data = vec![u8::from(own), sequence, command];
    data.extend_from_slice(rest);
    data
}

impl Hub {
    /// For ZCL and ZDO: the upper half of the numbers belongs to the stick's own requests.
    fn next(&mut self) -> u8 {
        self.sequence = self.sequence % 127 + 1;
        self.sequence
    }

    /// Orders have numbers of their own, so that "it arrived" is never taken for something else's.
    fn next_tag(&mut self) -> u8 {
        self.tag = 128 + self.tag.wrapping_add(1) % 128;
        self.tag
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
            // whether a covering is a curtain is the app's to decide, from the type it names
            let cover = p.measures == "cover";
            json!({"id": p.id, "measures": p.measures, "unit": unit, "switch": p.measures == "onOff" && !lock, "set": settable(p.measures) && !lock, "stop": cover, "covering": d.covering.filter(|_| cover), "value": p.value})
        }).collect();
        let line = json!({"e": "device", "id": id(ieee), "model": d.model, "maker": d.maker, "mains": d.mains, "lock": lock, "interviewed": d.done, "online": !d.offline, "points": points});
        self.say(line);
    }

    pub fn list(&mut self) {
        for ieee in self.devices.keys().copied().collect::<Vec<_>>() {
            self.describe(ieee);
        }
    }

    fn by_nwk(&self, nwk: u16) -> Option<u64> {
        self.devices.iter().find(|(_, d)| unicast(nwk) && d.nwk == nwk).map(|(&ieee, _)| ieee)
    }

    /// A device under its address; None when there are too many.
    fn known(&mut self, ieee: u64, nwk: u16) -> Option<&mut Device> {
        if !self.devices.contains_key(&ieee) {
            if ieee == 0 || ieee == u64::MAX || ieee == self.ieee {
                return None;
            }
            if self.devices.len() >= MAX_DEVICES {
                // one that never said anything makes room
                let idle = self.devices.iter().find(|(_, d)| !d.kept()).map(|(&i, _)| i);
                let Some(idle) = idle else {
                    if !std::mem::replace(&mut self.full, true) {
                        self.say(json!({"e": "full", "devices": MAX_DEVICES}));
                    }
                    return None;
                };
                self.devices.remove(&idle);
            }
        }
        // an address belongs to one device; who had it is found again by its next message
        for (_, other) in self.devices.iter_mut().filter(|(i, d)| **i != ieee && d.nwk == nwk) {
            other.nwk = NOWHERE;
        }
        let d = self.devices.entry(ieee).or_default();
        self.changed |= d.nwk != nwk && d.kept();
        d.nwk = nwk;
        Some(d)
    }

    /// `fresh`: it joined anew or has another coordinator, so what it was told before is gone.
    fn interview(&mut self, radio: &mut dyn Radio, ieee: u64, fresh: bool) -> Result<(), Fail> {
        let Some(d) = self.devices.get_mut(&ieee) else { return Ok(()) };
        if !unicast(d.nwk) {
            return Ok(());
        }
        d.done &= !fresh;
        d.asking = true;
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
            let Some(d) = self.devices.get(&ieee) else { return Ok(()) };
            let Some(&step) = d.steps.front() else { return Ok(()) };
            if d.waiting.is_some() || !unicast(d.nwk) {
                return Ok(());
            }
            let sequence = self.next();
            let Some(d) = self.devices.get(&ieee) else { return Ok(()) };
            let (message, answered) = self.request(ieee, d, step, sequence);
            // not sent is not asked: tick() comes back to it
            if !radio.send(&message, sequence)? {
                return Ok(());
            }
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
        if d.steps.is_empty() && (!d.done || d.asking) {
            (d.done, d.asking) = (true, false);
            d.bound = self.ieee;
            d.heard = Some(Instant::now());
            self.changed = true;
            self.say(json!({"e": "join", "id": id(ieee), "state": "interviewed"}));
            self.describe(ieee);
            self.replay(ieee);
        }
    }

    /// What was said before we knew what it means.
    fn replay(&mut self, ieee: u64) {
        let Some(d) = self.devices.get_mut(&ieee) else { return };
        for (endpoint, cluster, value) in std::mem::take(&mut d.held) {
            if cluster == zcl::IAS_ZONE {
                self.alarm(ieee, endpoint, value);
            } else {
                self.attributes(ieee, endpoint, cluster, vec![(0, Value::Number(value.into()))]);
            }
        }
    }

    fn hold(d: &mut Device, endpoint: u8, cluster: u16, value: u16) {
        d.held.retain(|h| (h.0, h.1) != (endpoint, cluster));
        if d.held.len() < 8 {
            d.held.push((endpoint, cluster, value));
        }
    }

    fn problem(&mut self, ieee: u64, what: &str, cluster: u16) {
        self.say(json!({"e": "problem", "id": id(ieee), "what": what, "cluster": cluster}));
    }

    /// What follows from a simple descriptor.
    fn plan(d: &mut Device, endpoint: u8, clusters: &[u16]) {
        if clusters.contains(&zcl::BASIC) && !d.steps.iter().any(|s| matches!(s, Step::Basic(_))) {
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
                // a siren says nothing by itself: its switch is there from the start
                if clusters.contains(&zcl::IAS_WD) && !d.lock() {
                    self.tell(ieee, format!("{ep}/alarm"), "onOff", 0.0);
                }

            }
            // status after the sequence
            Step::Bind(_, cluster) => {
                if r.u8() != Some(0) {
                    self.problem(ieee, "binding", cluster);
                }
            }
            Step::Report(_, cluster) => {
                // one status for all, or a record of status, direction and attribute for each that failed
                let failed = if zcl::header(&m.data).is_some_and(|(h, _)| h.command == zcl::DEFAULT_ANSWER) {
                    body.get(1) != Some(&0)
                } else if body.len() < 4 {
                    body.first() != Some(&0)
                } else {
                    // one of two refused is the usual: a battery told as a percentage or as a voltage
                    body.chunks(4).filter(|r| r[0] != 0).count() >= zcl::reporting(cluster).len()
                };
                if failed {
                    self.problem(ieee, "reporting", cluster);
                }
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
            d.asking = false;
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
            Some(i) => {
                self.changed |= d.points[i].measures != measures;
                (d.points[i].measures, d.points[i].value) = (measures, Some(value));
            }
            None if d.points.len() < MAX_POINTS => d.points.push(Point { id: point.clone(), measures, value: Some(value) }),
            None => return,
        }
        if measures == "occupancy" && d.model.starts_with("lumi.") {
            d.ends.retain(|e| e.0 != point);
            if value != 0.0 {
                d.ends.push((point.clone(), Instant::now() + OCCUPIED));
            }
        }
        if new {
            self.changed = true;
            self.describe(ieee);
        }
        self.say(json!({"e": "value", "id": id(ieee), "point": point, "value": value}));
        for o in self.orders.iter_mut().filter(|o| o.ieee == ieee && o.point == point) {
            o.reported = true;
        }
        let lit = self.devices.get(&ieee).is_some_and(|d| d.points.iter().any(|p| p.id == "tuya1/onOff" && p.value == Some(1.0)));
        // A lamp may stop short of the level asked for: what it says once asked again is where it stands, if it was off
        // or has moved. It has to be on. A Tuya dimmer has done it when it has told a level and that it is on, whichever
        // comes last.
        let d = self.devices.get(&ieee);
        let read = |p: &str| d.and_then(|d| d.points.iter().find(|x| x.id == p)).and_then(|p| p.value);
        let fits = |o: &Order| {
            if o.ieee != ieee {
                false
            } else if o.cluster == zcl::TUYA && o.point.ends_with("/level") {
                o.reported && lit
            } else if o.cluster == zcl::LEVEL {
                let switch = format!("{}/onOff", o.endpoint);
                let level = read(&o.point);
                (point == o.point || point == switch)
                    && read(&switch) != Some(0.0)
                    && (level.is_some_and(|v| (o.want - v).abs() <= 1.0) || o.reads >= 2 && (o.dark || level != o.before))
            } else {
                o.point == point && (o.want - value).abs() <= 1.0 && (measures != "onOff" || o.want == value)
            }
        };
        for o in self.orders.extract_if(.., |o| fits(o)).collect::<Vec<_>>() {
            self.done(o.n, true, "state");
        }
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
                        self.changed |= d.kept();
                        self.describe(ieee);
                    }
                }
                Value::Bytes(b) => {
                    for (measures, v) in zcl::xiaomi(cluster, attribute, &d.model.clone(), b) {
                        self.tell(ieee, format!("{endpoint}/{measures}"), measures, v);
                    }
                }
                Value::Number(v) if cluster == zcl::IAS_ZONE && attribute == 1 => {
                    self.zone_is(ieee, v as u16);
                }
                Value::Number(v) if cluster == zcl::IAS_ZONE && attribute == 2 => self.alarm(ieee, endpoint, v as u16),
                Value::Number(v) if cluster == zcl::COVER && attribute == 0 => {
                    let kind = Some(v as u8);
                    if d.covering != kind {
                        d.covering = kind;
                        self.changed |= d.kept();
                        self.describe(ieee);
                    }
                }
                Value::Number(v) if zcl::is_scale(cluster, attribute) => self.scale(ieee, cluster, attribute, v),
                // it has no such scale: its numbers are as they are
                Value::Nothing if zcl::is_scale(cluster, attribute) => {
                    if zcl::fixed_scale(&d.model, &d.maker, cluster, attribute).is_none() {
                        self.scale(ieee, cluster, attribute, 1.0);
                    }
                }
                Value::Number(v) if cluster == zcl::BASIC && attribute == 1 => {
                    let version = v as u8;
                    self.changed |= d.version != version && d.kept();
                    d.version = version;
                }
                Value::Number(v) => {
                    // whether this is a switch or a magnet is not known before the model is
                    if cluster == zcl::ON_OFF && attribute == 0 && !d.done && d.model.is_empty() && !d.mains {
                        Self::hold(d, endpoint, cluster, v as u16);
                        continue;
                    }
                    let scale = |a| {
                        let told = || d.scales.iter().find(|s| (s.0, s.1) == (cluster, a)).map(|s| s.2);
                        told().or_else(|| zcl::fixed_scale(&d.model, &d.maker, cluster, a))
                    };
                    let Some((mut measures, v)) = zcl::meaning(cluster, attribute, v, scale) else { continue };
                    // a plug that measures power twice says it through one of them
                    if cluster == zcl::METERING && measures == "power" && d.has(zcl::ELECTRICAL) {
                        continue;
                    }
                    // the voltage says it only for those that have no percentage
                    if cluster == zcl::POWER {
                        if attribute == 0x21 {
                            d.percent = true;
                        } else if d.percent || d.mains {
                            continue;
                        }
                    }
                    if measures == "onOff" && d.model.starts_with("lumi.sensor_magnet") {
                        measures = "contact";
                    }
                    self.tell(ieee, format!("{endpoint}/{measures}"), measures, v);
                }
                Value::Nothing => {}
            }
        }
    }

    fn scale(&mut self, ieee: u64, cluster: u16, attribute: u16, v: f64) {
        let Some(d) = self.devices.get_mut(&ieee) else { return };
        let found = d.scales.iter().find(|s| (s.0, s.1) == (cluster, attribute));
        if found.is_none_or(|s| s.2 != v) {
            d.scales.retain(|s| (s.0, s.1) != (cluster, attribute));
            d.scales.push((cluster, attribute, v));
            self.changed |= d.kept();
        }
    }

    fn zone_is(&mut self, ieee: u64, kind: u16) {
        let Some(d) = self.devices.get_mut(&ieee) else { return };
        if d.zone != kind {
            d.zone = kind;
            self.changed |= d.kept();
        }
        if zcl::zone(kind).is_some() {
            let held: Vec<_> = d.held.extract_if(.., |h| h.1 == zcl::IAS_ZONE).collect();
            for (endpoint, _, status) in held {
                self.alarm(ieee, endpoint, status);
            }
        }
    }

    fn alarm(&mut self, ieee: u64, endpoint: u8, status: u16) {
        let Some(d) = self.devices.get_mut(&ieee) else { return };
        let guess = match d.model.as_str() {
            m if m.starts_with("lumi.sensor_wleak") => Some("leak"),
            _ => zcl::zone(d.zone),
        };
        let Some(measures) = guess else {
            if d.zone != 0 && d.zone != 0xFFFF {
                // it has said what it is about, and that is nothing we know
                if !std::mem::replace(&mut d.told_zone, true) {
                    self.problem(ieee, "zone", zcl::IAS_ZONE);
                }
                return;
            }
            // kept until the sensor has said what it is about
            Self::hold(d, endpoint, zcl::IAS_ZONE, status);
            if d.done && d.steps.is_empty() {
                d.steps.push_back(Step::Zone(endpoint));
            }
            return;
        };
        self.tell(ieee, format!("{endpoint}/{measures}"), measures, f64::from(status & 3 != 0));
    }

    /// Anything from a device says that it is there.
    fn heard(&mut self, ieee: u64) {
        let Some(d) = self.devices.get_mut(&ieee) else { return };
        (d.heard, d.pings, d.ping) = (Some(Instant::now()), 0, None);
        if std::mem::take(&mut d.offline) {
            self.say(json!({"e": "online", "id": id(ieee), "online": true}));
        }
    }

    fn gone_quiet(&mut self, ieee: u64) {
        let Some(d) = self.devices.get_mut(&ieee) else { return };
        if !std::mem::replace(&mut d.offline, true) {
            self.say(json!({"e": "online", "id": id(ieee), "online": false}));
        }
    }

    /// The questions devices have for their coordinator: the time, and whether there is new firmware.
    fn serve(&mut self, radio: &mut dyn Radio, m: &Message, h: &zcl::Header, body: &[u8]) -> Result<bool, Fail> {
        let answer = match (h.own, m.cluster, h.command) {
            (false, zcl::TIME, zcl::READ) => {
                let Some((utc, offset)) = clock(unix()) else { return Ok(true) };
                let mut data = vec![0x18, h.sequence, zcl::READ_ANSWER];
                for attribute in body.as_chunks::<2>().0.iter().take(8).map(|&a| u16::from_le_bytes(a)) {
                    data.extend(attribute.to_le_bytes());
                    let (kind, value) = match attribute {
                        0x0000 => (0xE2, utc.to_le_bytes()),
                        0x0001 => (0x18, [3, 0, 0, 0]), // master clock, synchronised
                        0x0002 => (0x2B, offset.to_le_bytes()),
                        0x0007 => (0x23, utc.wrapping_add_signed(offset).to_le_bytes()),
                        _ => {
                            data.push(0x86);
                            continue;
                        }
                    };
                    data.extend([0, kind]);
                    data.extend_from_slice(&value[..if kind == 0x18 { 1 } else { 4 }]);
                }
                data
            }
            // Tuya's own way to ask: UTC and local time, both since 1970 and big-endian
            (true, zcl::TUYA, 0x24) => {
                let Some((utc, offset)) = clock(unix()) else { return Ok(true) };
                let unix = utc.wrapping_add(946_684_800);
                let mut data = vec![0x11, h.sequence, 0x24, 8, 0];
                data.extend(unix.to_be_bytes());
                data.extend(unix.wrapping_add_signed(offset).to_be_bytes());
                data
            }
            // whether there is a way to the internet; the request's own number goes back, or it asks on and on
            (true, zcl::TUYA, 0x25) if body.len() >= 2 => vec![0x11, h.sequence, 0x25, body[0], body[1], 1],
            // "no new image"
            (true, zcl::OTA, 0x01) => vec![0x19, h.sequence, 0x02, 0x98],
            _ => return Ok(false),
        };
        radio.send(&frame(m.nwk, PROFILE, m.cluster, m.source, answer), h.sequence & 0x7F)?;
        Ok(true)
    }

    fn message(&mut self, radio: &mut dyn Radio, m: Message) -> Result<(), Fail> {
        if m.profile == 0 {
            return self.device_object(radio, m);
        }
        let Some(ieee) = self.by_nwk(m.nwk) else { return self.stranger(radio, m.nwk) };
        self.heard(ieee);
        let Some((h, body)) = zcl::header(&m.data) else { return Ok(()) };
        if self.serve(radio, &m, &h, body)? {
            return self.advance(radio, ieee);
        }
        match (h.own, h.command) {
            (false, zcl::REPORT | zcl::READ_ANSWER) => self.attributes(ieee, m.source, m.cluster, zcl::attributes(body, h.command == zcl::READ_ANSWER)),
            (false, zcl::DEFAULT_ANSWER) if body.get(1).is_some_and(|&s| s != 0) => {
                for o in self.orders.extract_if(.., |o| o.ieee == ieee && o.sequence == h.sequence).collect::<Vec<_>>() {
                    self.done(o.n, false, "the device refused");
                }
            }
            (false, zcl::DEFAULT_ANSWER) => {
                // a cover moves for a while and its position follows; a siren has nothing to read back
                let taken = |o: &Order| o.ieee == ieee && o.sequence == h.sequence && matches!(o.cluster, zcl::COVER | zcl::IAS_WD);
                for o in self.orders.extract_if(.., |o| taken(o)).collect::<Vec<_>>() {
                    if o.cluster == zcl::IAS_WD {
                        self.tell(ieee, o.point.clone(), "onOff", o.want);
                        if let Some(d) = self.devices.get_mut(&ieee) {
                            d.ends.retain(|e| e.0 != o.point);
                            if o.want != 0.0 {
                                d.ends.push((o.point, Instant::now() + SIREN));
                            }
                        }
                    }
                    self.done(o.n, true, "accepted");
                }
            }
            (true, 0x00) if m.cluster == zcl::IAS_ZONE => {
                if let Some(status) = Reader(body).u16() {
                    self.alarm(ieee, m.source, status);
                }
            }
            (true, 0x01) if m.cluster == zcl::IAS_ZONE => {
                if let Some(kind) = Reader(body).u16() {
                    self.zone_is(ieee, kind);
                    let sequence = h.sequence & 0x7F;
                    radio.send(&frame(m.nwk, PROFILE, zcl::IAS_ZONE, m.source, zcl_frame(true, h.sequence, 0x00, &[0, 1])), sequence)?;
                }
            }
            (true, 0x01 | 0x02 | 0x06) if m.cluster == zcl::TUYA => {
                let maker = self.devices.get(&ieee).map_or_else(String::new, |d| d.maker.clone());
                for (measures, v) in zcl::tuya(&maker, body) {
                    self.tell(ieee, format!("tuya/{measures}"), measures, v);
                }
                for (point, measures, v) in zcl::tuya_controls(&maker, body) {
                    self.tell(ieee, format!("tuya{point}/{measures}"), measures, v);
                }
            }
            _ => {}
        }
        // after what it says is noted: the interview may be complete with this
        let answer = self.answered(ieee, &m);
        // some devices repeat themselves until they are told that they were heard
        if !h.quiet && !answer && (h.own || h.command == zcl::REPORT) {
            let data = vec![0x10, h.sequence, zcl::DEFAULT_ANSWER, h.command, 0];
            let sequence = self.next();
            radio.send(&frame(m.nwk, PROFILE, m.cluster, m.source, data), sequence)?;
        }
        // awake now: the chance to finish an interview that did not
        let due = self.devices.get(&ieee).is_some_and(|d| !d.done && d.steps.is_empty() && d.asked.is_none_or(|t| t.elapsed() > Duration::from_secs(30)));
        if due { self.interview(radio, ieee, false) } else { self.advance(radio, ieee) }
    }

    /// Someone who has our key but that we don't know, such as after a move from other software.
    fn stranger(&mut self, radio: &mut dyn Radio, nwk: u16) -> Result<(), Fail> {
        if !unicast(nwk) || self.strangers.iter().any(|s| s.0 == nwk && s.1.elapsed() < Duration::from_secs(10)) {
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
        self.heard(ieee);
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
        // no device has such an address: believing it would turn an order into one for everybody
        if !unicast(nwk) {
            return Ok(());
        }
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
        self.heard(ieee);
        // once more after a fresh join, after a change of coordinator, or when it never finished
        if joined || moved || !done && !busy {
            self.interview(radio, ieee, joined || moved)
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
                let Some(i) = self.orders.iter().position(|o| o.tag == tag) else { return Ok(()) };
                if !ok {
                    let o = self.orders.remove(i);
                    self.done(o.n, false, "it did not reach the device");
                } else if self.orders[i].cluster == zcl::TUYA && self.orders[i].want < 0.0 {
                    let o = self.orders.remove(i); // a stop has nothing to report back
                    self.done(o.n, true, "sent");
                } else if !matches!(self.orders[i].cluster, zcl::COVER | zcl::TUYA | zcl::IAS_WD) {
                    self.ask_back(radio, i)?;
                }
            }
            Event::Down => return Err(Fail::Restarted),
            Event::Changed => {}
        }
        Ok(())
    }

    fn ask_back(&mut self, radio: &mut dyn Radio, i: usize) -> Result<(), Fail> {
        let o = &mut self.orders[i];
        o.again = None;
        if o.reads >= 2 {
            return Ok(());
        }
        o.reads += 1;
        if o.reads < 2 {
            o.again = Some(Instant::now() + Duration::from_millis(700));
        }
        let (ieee, cluster, attribute, endpoint) = (o.ieee, o.cluster, o.attribute, o.endpoint);
        let Some(nwk) = self.devices.get(&ieee).map(|d| d.nwk).filter(|&n| unicast(n)) else { return Ok(()) };
        let sequence = self.next();
        let data = zcl_frame(false, sequence, zcl::READ, &attribute.to_le_bytes());
        radio.send(&frame(nwk, PROFILE, cluster, endpoint, data), sequence)?;
        if cluster == zcl::LEVEL && self.devices[&ieee].endpoints.iter().any(|e| e.0 == endpoint && e.1.contains(&zcl::ON_OFF)) {
            let sequence = self.next();
            let data = zcl_frame(false, sequence, zcl::READ, &[0, 0]);
            radio.send(&frame(nwk, PROFILE, zcl::ON_OFF, endpoint, data), sequence)?;
        }
        Ok(())
    }

    /// One order to switch or set something; "done" tells later how it went.
    pub fn set(&mut self, radio: &mut dyn Radio, n: u64, ieee: u64, point: &str, value: f64) -> Result<(), Fail> {
        let found = self.devices.get(&ieee).and_then(|d| {
            let p = d.points.iter().find(|p| p.id == point)?;
            let (name, what) = p.id.split_once('/')?;
            let (endpoint, tuya) = match name.strip_prefix("tuya") {
                Some(dp) => (d.endpoints.iter().find(|e| e.1.contains(&zcl::TUYA))?.0, Some(dp.parse::<u8>().ok()?)),
                None => (name.parse().ok()?, None),
            };
            (!d.lock() && settable(p.measures)).then_some((d.nwk, endpoint, p.measures, what == "alarm", tuya))
        });
        let Some((nwk, endpoint, measures, siren, tuya)) = found else {
            self.done(n, false, "there is nothing to set there");
            return Ok(());
        };
        if !unicast(nwk) {
            self.done(n, false, "its address is not known");
            return Ok(());
        }
        if !value.is_finite() || self.orders.len() >= MAX_ORDERS {
            self.done(n, false, "not now");
            return Ok(());
        }
        let percent = value.clamp(0.0, 100.0);
        let mireds = value.clamp(100.0, 1000.0) as u16;
        let stop = measures == "cover" && value == -1.0;
        let want = match measures {
            _ if stop => -1.0,
            "onOff" => f64::from(value != 0.0),
            "colorTemp" => f64::from(mireds),
            _ => percent.round(),
        };
        // a newer order for the same thing replaces the older one
        for o in self.orders.extract_if(.., |o| o.ieee == ieee && o.point == point).collect::<Vec<_>>() {
            self.done(o.n, false, "another order came after it");
        }
        // a Tuya dimmer keeps its light off when only the level is set
        if tuya.is_some() && measures == "level" {
            let (sequence, tag) = (self.next(), self.next_tag());
            let mut data = vec![0x11, sequence, 0x00];
            data.extend(zcl::tuya_order(sequence, 1, "onOff", 1.0));
            if !radio.send(&frame(nwk, PROFILE, zcl::TUYA, endpoint, data), tag)? {
                self.done(n, false, "the stick is too busy");
                return Ok(());
            }
        }
        let points = self.devices.get(&ieee).map_or(&[][..], |d| &d.points[..]);
        let before = points.iter().find(|p| p.id == point).and_then(|p| p.value);
        let dark = !points.iter().any(|p| p.id == format!("{endpoint}/onOff") && p.value == Some(1.0));
        let (sequence, tag) = (self.next(), self.next_tag());
        let (cluster, attribute, data) = if let Some(dp) = tuya {
            let mut data = vec![0x11, sequence, 0x00];
            if stop {
                data.extend([0, sequence, 1, 4, 0, 1, 1]); // a curtain motor's data point 1: stop
            } else {
                data.extend(zcl::tuya_order(sequence, dp, measures, want));
            }
            (zcl::TUYA, 0, data)
        } else {
            let (cluster, attribute, command, rest) = match measures {
                // burglar tone and light, for as long as it may ring; or quiet
                _ if siren => {
                    let [low, high] = (SIREN.as_secs() as u16).to_le_bytes();
                    (zcl::IAS_WD, 0, 0x00, if want != 0.0 { vec![0x16, low, high, 50, 1] } else { vec![0; 5] })
                }
                "onOff" => (zcl::ON_OFF, 0, u8::from(value != 0.0), vec![]),
                "level" => (zcl::LEVEL, 0, 0x04, vec![(percent * 2.54).round() as u8, 3, 0]),
                "colorTemp" => (zcl::COLOR, 7, 0x0A, [mireds.to_le_bytes(), [3, 0]].concat()),
                _ if stop => (zcl::COVER, 8, 0x02, vec![]),
                _ => (zcl::COVER, 8, 0x05, vec![100 - percent.round() as u8]),
            };
            (cluster, attribute, zcl_frame(true, sequence, command, &rest))
        };
        let until = Instant::now() + PATIENCE + Duration::from_secs(2);
        self.orders.push(Order { n, ieee, point: point.to_string(), endpoint, cluster, attribute, want, sequence, tag, until, again: None, reads: 0, reported: false, before, dark });
        if !radio.send(&frame(nwk, PROFILE, cluster, endpoint, data), tag)? {
            self.orders.pop();
            self.done(n, false, "the stick is too busy");
        }
        Ok(())
    }

    /// Asks a device everything once more.
    pub fn again(&mut self, radio: &mut dyn Radio, n: u64, ieee: u64) -> Result<(), Fail> {
        if !self.devices.get(&ieee).is_some_and(|d| unicast(d.nwk)) {
            self.done(n, false, "no such device, or its address is not known");
            return Ok(());
        }
        self.done(n, true, "asking");
        self.interview(radio, ieee, false)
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
        if !unicast(nwk) {
            if force {
                self.forget(ieee);
                self.done(n, true, "forgotten without its word");
            } else {
                self.done(n, false, "its address is not known");
            }
            return Ok(());
        }
        let sent = self.send_leave(radio, ieee, nwk);
        if sent.is_err() {
            self.done(n, false, "the stick failed, not confirmed");
        }
        let sequence = sent?;
        if force {
            self.forget(ieee);
            self.done(n, true, "forgotten without its word");
        } else if self.leaving.len() < MAX_ORDERS {
            self.leaving.push((n, ieee, sequence, Instant::now() + PATIENCE));
        } else {
            self.done(n, false, "not now");
        }
        Ok(())
    }

    fn forget(&mut self, ieee: u64) {
        self.devices.remove(&ieee);
        self.full = false;
        self.forgotten.retain(|&i| i != ieee);
        if self.forgotten.len() >= 64 {
            self.forgotten.pop_front();
        }
        self.forgotten.push_back(ieee);
        self.changed = true;
        self.say(json!({"e": "left", "id": id(ieee)}));
    }

    /// Time passes: questions are repeated or dropped, silences noticed.
    pub fn tick(&mut self, radio: &mut dyn Radio, now: Instant) -> Result<(), Fail> {
        for o in self.orders.extract_if(.., |o| now >= o.until).collect::<Vec<_>>() {
            self.done(o.n, false, "the device did not confirm it");
        }
        for l in self.leaving.extract_if(.., |l| now >= l.3).collect::<Vec<_>>() {
            self.done(l.0, false, "the device does not answer");
        }
        for i in 0..self.orders.len() {
            if self.orders[i].again.is_some_and(|t| now >= t) {
                self.ask_back(radio, i)?;
            }
        }
        let late: Vec<u64> = self.devices.iter().filter(|(_, d)| d.waiting.as_ref().is_some_and(|w| now >= w.until)).map(|(&i, _)| i).collect();
        for ieee in late {
            let Some(d) = self.devices.get(&ieee) else { continue };
            let (Some(w), Some(&step)) = (&d.waiting, d.steps.front()) else { continue };
            let tries = w.tries;
            if tries < TRIES && unicast(d.nwk) {
                let sequence = self.next();
                let Some(d) = self.devices.get(&ieee) else { continue };
                let (message, _) = self.request(ieee, d, step, sequence);
                let sent = radio.send(&message, sequence)?;
                if let Some(w) = self.devices.get_mut(&ieee).and_then(|d| d.waiting.as_mut()) {
                    if sent {
                        *w = Waiting { sequence, zdo: message.profile == 0, until: now + PATIENCE, tries: tries + 1 };
                    } else {
                        w.until = now + PATIENCE;
                    }
                }
            } else if matches!(step, Step::Node | Step::Endpoints | Step::Simple(_)) {
                self.gave_up(ieee);
            } else {
                match step {
                    Step::Bind(_, cluster) => self.problem(ieee, "binding", cluster),
                    Step::Report(_, cluster) => self.problem(ieee, "reporting", cluster),
                    _ => {}
                }
                self.step_done(ieee);
                self.advance(radio, ieee)?;
            }
        }
        // what goes back by itself
        let mut over = Vec::new();
        for (&ieee, d) in &mut self.devices {
            over.extend(d.ends.extract_if(.., |e| now >= e.1).map(|e| (ieee, e.0)));
        }
        for (ieee, point) in over {
            let Some(measures) = self.devices.get(&ieee).and_then(|d| d.points.iter().find(|p| p.id == point)).map(|p| p.measures) else { continue };
            self.tell(ieee, point, measures, 0.0);
        }
        // who has been silent too long
        let due: Vec<u64> = self.devices.iter().filter(|(_, d)| d.check().is_some_and(|t| now >= t)).map(|(&i, _)| i).collect();
        for ieee in due {
            let free = self.paced.is_none_or(|t| now >= t);
            let sequence = self.next();
            let Some(d) = self.devices.get_mut(&ieee) else { continue };
            if !d.mains {
                self.gone_quiet(ieee);
                continue;
            }
            let Some(endpoint) = d.endpoints.first().map(|e| e.0) else {
                d.heard = Some(now);
                continue;
            };
            if !free {
                continue;
            }
            let (nwk, gone) = (d.nwk, d.offline || d.pings >= 3);
            let data = zcl_frame(false, sequence, zcl::READ, &[0, 0]);
            let sent = radio.send(&frame(nwk, PROFILE, zcl::BASIC, endpoint, data), sequence)?;
            self.paced = Some(now + SPACING);
            if !sent {
                d.ping = Some(now + PATIENCE);
                continue;
            }
            d.ping = Some(now + if gone { QUIET_MAINS } else { PATIENCE });
            d.pings = d.pings.saturating_add(1);
            if gone {
                self.gone_quiet(ieee);
            }
        }
        self.poll_plugs(radio, now)?;
        if self.paced.is_some_and(|t| now < t) {
            return Ok(());
        }
        // one unfinished interview, or else one device that has questions left and none under way
        let unfinished = self.devices.iter().find(|(_, d)| d.retry(now).is_some_and(|t| now >= t)).map(|(&i, _)| i);
        if let Some(ieee) = unfinished {
            self.paced = Some(now + SPACING);
            return self.interview(radio, ieee, false);
        }
        let Some(ieee) = self.devices.iter().find(|(_, d)| d.idle()).map(|(&i, _)| i) else { return Ok(()) };
        self.paced = Some(now + SPACING);
        self.advance(radio, ieee)
    }

    fn poll_plugs(&mut self, radio: &mut dyn Radio, now: Instant) -> Result<(), Fail> {
        if self.paced.is_some_and(|t| now < t) {
            return Ok(());
        }
        let Some(ieee) = self.devices.iter().find(|(_, d)| d.poll_at().is_some_and(|t| now >= t)).map(|(&i, _)| i) else { return Ok(()) };
        let sequence = self.next();
        let Some(d) = self.devices.get_mut(&ieee) else { return Ok(()) };
        (d.polled, self.paced) = (Some(now), Some(now + SPACING));
        let (nwk, version) = (d.nwk, d.version);
        let Some(endpoint) = d.endpoints.iter().find(|e| e.1.contains(&zcl::ELECTRICAL)).map(|e| e.0) else { return Ok(()) };
        let read = |cluster, attributes: &[u16]| frame(nwk, PROFILE, cluster, endpoint, zcl_frame(false, sequence, zcl::READ, &attributes.iter().flat_map(|a| a.to_le_bytes()).collect::<Vec<_>>()));
        radio.send(&read(zcl::ELECTRICAL, &[0x0505, 0x0508, 0x050B]), sequence)?;
        // these do not report the energy either
        if matches!(version, 100 | 160 | 192) {
            radio.send(&read(zcl::METERING, &[0]), sequence)?;
        }
        Ok(())
    }

    /// When tick() next has something to do.
    pub fn due(&self, now: Instant) -> Option<Instant> {
        let orders = self.orders.iter().flat_map(|o| [Some(o.until), o.again]).flatten();
        let free = self.paced.map_or(now, |t| t.max(now));
        let devices = self.devices.values().flat_map(|d| {
            let waiting = d.waiting.as_ref().map(|w| w.until);
            let ends = d.ends.iter().map(|e| e.1).min();
            let check = d.check().map(|t| if d.mains { t.max(free) } else { t });
            [waiting, d.idle().then_some(free), ends, check, d.poll_at().map(|t| t.max(free)), d.retry(now).map(|t| t.max(free))].into_iter().flatten()
        });
        orders.chain(self.leaving.iter().map(|l| l.3)).chain(devices).min()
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
            (d.waiting, d.asking) = (None, false);
            d.steps.clear();
            (d.asked, d.pings, d.ping) = (None, 0, None); // an unfinished interview starts over now
            if d.done && d.mains {
                for (ep, clusters) in &d.endpoints {
                    let reads = clusters.iter().filter(|c| !zcl::reporting(**c).is_empty());
                    d.steps.extend(reads.map(|&c| if d.bound == self.ieee { Step::Read(*ep, c) } else { Step::Bind(*ep, c) }));
                }
            }
        }
    }

    pub fn save(&self) -> Json {
        let devices: Map<String, Json> = self.devices.iter().filter(|(_, d)| d.kept()).map(|(&ieee, d)| {
            let points: Vec<Json> = d.points.iter().map(|p| json!([p.id, p.measures])).collect();
            (id(ieee), json!({"nwk": d.nwk, "model": d.model, "maker": d.maker, "mains": d.mains, "done": d.done, "zone": d.zone, "version": d.version,
                "percent": d.percent, "bound": id(d.bound), "covering": d.covering, "endpoints": d.endpoints, "scales": d.scales, "points": points}))
        }).collect();
        json!({"devices": devices, "forgotten": self.forgotten.iter().map(|&i| id(i)).collect::<Vec<_>>()})
    }

    pub fn load(&mut self, saved: &Json) {
        let text = |v: &Json| zcl::text(v.as_str().unwrap_or_default().as_bytes());
        let number = |v: &Json| v.as_u64().unwrap_or_default();
        let list = |v: &Json| v.as_array().cloned().unwrap_or_default();
        for (key, v) in saved["devices"].as_object().into_iter().flatten().take(MAX_DEVICES) {
            let Some(ieee) = parse_id(key) else { continue };
            let mut d = Device {
                nwk: u16::try_from(number(&v["nwk"])).ok().filter(|&n| unicast(n)).unwrap_or(NOWHERE),
                model: text(&v["model"]),
                maker: text(&v["maker"]),
                mains: v["mains"] == true,
                done: v["done"] == true,
                percent: v["percent"] == true,
                covering: v["covering"].as_u64().map(|k| k as u8),
                version: number(&v["version"]) as u8,
                heard: Some(Instant::now()),
                zone: number(&v["zone"]) as u16,
                bound: v["bound"].as_str().and_then(parse_id).unwrap_or(0),
                endpoints: list(&v["endpoints"]).iter().take(8).map(|e| (number(&e[0]) as u8, list(&e[1]).iter().take(32).map(|c| number(c) as u16).collect())).collect(),
                scales: list(&v["scales"]).iter().take(16).map(|s| (number(&s[0]) as u16, number(&s[1]) as u16, s[2].as_f64().unwrap_or(1.0))).collect(),
                points: list(&v["points"]).iter().take(MAX_POINTS).filter_map(|p| Some(Point { id: p[0].as_str()?.to_string(), measures: zcl::measure(p[1].as_str()?)?.0, value: None })).collect(),
                ..Device::default()
            };
            // saved before the type of a covering was asked for: it is interviewed again
            d.done &= v.get("covering").is_some() || !d.has(zcl::COVER);
            self.devices.insert(ieee, d);
        }
        self.forgotten = list(&saved["forgotten"]).iter().filter_map(|v| v.as_str().and_then(parse_id)).take(64).collect();
    }
}

fn id_bytes(ieee: u64) -> Vec<u8> {
    ieee.to_le_bytes().to_vec()
}

/// What takes minutes or hours, with a radio that only notes what is sent and a clock that is moved.
#[cfg(test)]
mod tests {
    use super::*;
    use crate::radio::{Network, Started};

    /// The second: it takes nothing.
    #[derive(Default)]
    struct Air(Vec<Message>, bool);

    impl Radio for Air {
        fn fd(&self) -> std::os::fd::RawFd {
            -1
        }
        fn start(&mut self, _: Option<&Network>, _: bool, _: Option<&str>) -> Result<Started, Fail> {
            Err(Fail::Restarted)
        }
        fn permit(&mut self, _: u8) -> Result<(), Fail> {
            Ok(())
        }
        fn send(&mut self, m: &Message, _: u8) -> Result<bool, Fail> {
            self.0.push(frame(m.nwk, m.profile, m.cluster, m.destination, m.data.clone()));
            Ok(!self.1)
        }
        fn poll(&mut self) -> Result<Vec<Event>, Fail> {
            Ok(Vec::new())
        }
        fn waiting(&self) -> bool {
            false
        }
        fn look(&mut self) -> Result<(u16, u8, u8, u32), Fail> {
            Err(Fail::Restarted)
        }
        fn version(&self) -> u8 {
            0
        }
    }

    fn with(mains: bool, model: &str) -> Hub {
        let mut hub = Hub { ieee: 1, ..Hub::default() };
        hub.load(&json!({"devices": {id(2): {"nwk": 2, "mains": mains, "done": true, "model": model, "endpoints": [[1, [0, 0x406]]], "points": [["1/occupancy", "occupancy"]]}}}));
        hub
    }

    fn said(hub: &mut Hub, fits: impl Fn(&Json) -> bool) -> bool {
        hub.lines.drain(..).filter(|l| fits(l)).count() > 0
    }

    fn report(hub: &mut Hub, air: &mut Air) {
        let m = frame(2, PROFILE, zcl::OCCUPANCY, 1, vec![0x18, 1, zcl::REPORT, 0, 0, 0x18, 1]);
        hub.event(air, Event::Message(m)).unwrap();
    }

    #[test]
    fn occupancy_that_only_says_yes_ends() {
        let (mut hub, mut air) = (with(false, "lumi.sensor_motion.aq2"), Air::default());
        report(&mut hub, &mut air);
        let off = |l: &Json| l["e"] == "value" && l["value"] == 0.0;
        let start = Instant::now();
        hub.tick(&mut air, start + Duration::from_secs(89)).unwrap();
        assert!(!said(&mut hub, off));
        assert!(hub.due(start).is_some_and(|t| t <= start + OCCUPIED));
        hub.tick(&mut air, start + Duration::from_secs(91)).unwrap();
        assert!(said(&mut hub, off));
        // others say "no" themselves
        let mut hub = with(false, "other");
        report(&mut hub, &mut air);
        hub.lines.clear();
        hub.tick(&mut air, start + Duration::from_secs(600)).unwrap();
        assert!(!said(&mut hub, off));
    }

    #[test]
    fn a_silent_mains_device_is_asked_and_then_told_gone() {
        let (mut hub, mut air) = (with(true, "plug"), Air::default());
        let start = Instant::now();
        let online = |want: bool| move |l: &Json| l["e"] == "online" && l["online"] == want;
        hub.tick(&mut air, start + Duration::from_secs(590)).unwrap();
        assert!(air.0.is_empty());
        for seconds in [601, 610, 619] {
            hub.tick(&mut air, start + Duration::from_secs(seconds)).unwrap();
        }
        assert_eq!(air.0.len(), 3);
        assert!(!said(&mut hub, online(false)));
        hub.tick(&mut air, start + Duration::from_secs(628)).unwrap();
        assert!(said(&mut hub, online(false)));
        report(&mut hub, &mut air);
        assert!(said(&mut hub, online(true)));
    }

    #[test]
    fn a_battery_device_is_gone_after_a_day_of_silence() {
        let (mut hub, mut air) = (with(false, "door"), Air::default());
        let start = Instant::now();
        let gone = |l: &Json| l["e"] == "online" && l["online"] == false;
        hub.tick(&mut air, start + Duration::from_secs(24 * 3600)).unwrap();
        assert!(!said(&mut hub, gone));
        hub.tick(&mut air, start + Duration::from_secs(25 * 3600 + 1)).unwrap();
        assert!(said(&mut hub, gone));
        assert!(air.0.is_empty());
        assert_eq!(hub.due(start), None, "nothing left to wake for");
    }

    #[test]
    fn an_interview_that_stopped_is_tried_again_after_a_while() {
        let (mut hub, mut air) = (Hub { ieee: 1, ..Hub::default() }, Air::default());
        hub.event(&mut air, Event::Joined { nwk: 2, ieee: 2, new: true }).unwrap();
        hub.devices.get_mut(&2).unwrap().mains = true;
        hub.gave_up(2);
        air.0.clear();
        let start = Instant::now();
        hub.tick(&mut air, start + Duration::from_secs(200)).unwrap();
        assert!(air.0.is_empty());
        hub.tick(&mut air, start + RETRY + Duration::from_secs(1)).unwrap();
        assert_eq!(air.0.first().map(|m| m.cluster), Some(0x0002));
    }

    #[test]
    fn a_full_table_drops_the_unfinished_first_and_says_when_it_is_full() {
        let (mut hub, mut air) = (Hub { ieee: 1, ..Hub::default() }, Air::default());
        for n in 0..MAX_DEVICES as u16 + 5 {
            hub.event(&mut air, Event::Joined { nwk: n + 2, ieee: u64::from(n) + 2, new: true }).unwrap();
        }
        assert_eq!(hub.devices.len(), MAX_DEVICES);
        assert!(!said(&mut hub, |l| l["e"] == "full"));
        for d in hub.devices.values_mut() {
            d.done = true;
        }
        for n in 0..3 {
            hub.event(&mut air, Event::Joined { nwk: 1000 + n, ieee: 1000 + u64::from(n), new: true }).unwrap();
        }
        assert_eq!(hub.lines.iter().filter(|l| l["e"] == "full").count(), 1);
        assert_eq!(hub.devices.len(), MAX_DEVICES);
    }

    fn many(count: u64) -> Hub {
        let mut hub = Hub { ieee: 1, ..Hub::default() };
        let devices: Map<String, Json> = (0..count).map(|n| (id(n + 2), json!({"nwk": n + 2, "mains": true, "done": true, "bound": id(1), "endpoints": [[1, [0, 6]]], "points": [["1/onOff", "onOff"]]}))).collect();
        hub.load(&json!({"devices": devices}));
        hub
    }

    #[test]
    fn many_devices_are_asked_a_few_at_a_time() {
        let (mut hub, mut air) = (many(100), Air::default());
        let start = Instant::now();
        for _ in 0..5 {
            hub.tick(&mut air, start + Duration::from_secs(601)).unwrap();
        }
        assert!(air.0.len() <= 1, "{} in one moment", air.0.len());
        // and the same when the stick has started anew
        hub.restarted();
        air.0.clear();
        for _ in 0..5 {
            hub.tick(&mut air, start + Duration::from_secs(700)).unwrap();
        }
        assert!(air.0.len() <= 1, "{} in one moment after a restart", air.0.len());
    }

    #[test]
    fn what_was_never_sent_is_not_unanswered() {
        let (mut hub, mut air) = (many(3), Air(Vec::new(), true));
        let start = Instant::now();
        for tenth in 6000..9000 {
            hub.tick(&mut air, start + Duration::from_millis(tenth * 100)).unwrap();
        }
        assert!(!said(&mut hub, |l| l["e"] == "online"), "told gone without ever being asked");
    }

    #[test]
    fn a_reporting_answer_is_judged_by_each_record() {
        let (mut hub, mut air) = (many(1), Air::default());
        for (body, bad) in [(vec![0, 0, 0, 0, 0, 0, 0, 0], false), (vec![0], false), (vec![0x8C], true), (vec![0x86, 0, 0, 0, 0x86, 0, 0, 4], true), (vec![0, 0, 0, 0, 0x86, 0, 0, 4], false)] {
            let d = hub.devices.get_mut(&2).unwrap();
            d.steps = [Step::Report(1, zcl::METERING)].into();
            d.waiting = Some(Waiting { sequence: 9, zdo: false, until: Instant::now() + PATIENCE, tries: 1 });
            let data = [vec![0x18, 9, 0x07], body.clone()].concat();
            hub.event(&mut air, Event::Message(frame(2, PROFILE, zcl::METERING, 1, data))).unwrap();
            assert_eq!(said(&mut hub, |l| l["e"] == "problem"), bad, "{body:?}");
        }
    }

    #[test]
    fn asking_again_keeps_what_was_known() {
        let (mut hub, mut air) = (with(false, "door"), Air::default());
        hub.again(&mut air, 1, 2).unwrap();
        assert_eq!(hub.save()["devices"][id(2)]["done"], true);
    }

    #[test]
    fn no_time_is_told_by_a_clock_that_was_never_set() {
        assert!(clock(1000).is_none());
        assert_eq!(clock(1_800_000_000).map(|c| c.0), Some(1_800_000_000 - 946_684_800));
    }

    #[test]
    fn tags_wrap_and_tuya_is_told_that_the_gateway_is_there() {
        let (mut hub, mut air) = (with(true, "plug"), Air::default());
        hub.tag = 255;
        assert!(hub.next_tag() >= 128);
        hub.event(&mut air, Event::Message(frame(2, PROFILE, zcl::TUYA, 1, vec![0x11, 7, 0x25, 0x34, 0x12]))).unwrap();
        assert!(air.0.iter().any(|m| m.cluster == zcl::TUYA && m.data == [0x11, 7, 0x25, 0x34, 0x12, 1]), "not answered");
    }

    #[test]
    fn an_alarm_of_a_kind_we_do_not_know_is_told_once() {
        let (mut hub, mut air) = (with(false, "key fob"), Air::default());
        hub.devices.get_mut(&2).unwrap().zone = 0x010F;
        for _ in 0..3 {
            hub.event(&mut air, Event::Message(frame(2, PROFILE, zcl::IAS_ZONE, 1, vec![0x19, 3, 0, 1, 0, 0, 1, 0, 0]))).unwrap();
        }
        assert_eq!(hub.lines.iter().filter(|l| l["e"] == "problem" && l["what"] == "zone").count(), 1);
        assert!(hub.devices[&2].held.is_empty());
    }

    #[test]
    fn a_plug_that_reports_no_power_is_polled_and_no_other() {
        let plug = |maker: &str, version: u64| {
            let mut hub = Hub { ieee: 1, ..Hub::default() };
            hub.load(&json!({"devices": {id(2): {"nwk": 2, "mains": true, "done": true, "bound": id(1), "model": "TS011F", "maker": maker, "version": version, "endpoints": [[1, [0, 6, 0x702, 0x0B04]]]}}}));
            let (mut air, start) = (Air::default(), Instant::now());
            for second in 1..200 {
                hub.tick(&mut air, start + Duration::from_secs(second)).unwrap();
            }
            air.0.iter().filter(|m| m.cluster == zcl::ELECTRICAL).count()
        };
        assert!((2..=4).contains(&plug("_TZ3000_g5xawfcq", 64)), "{}", plug("_TZ3000_g5xawfcq", 64));
        assert_eq!(plug("_TZ3000_g5xawfcq", 70), 0);
        assert_eq!(plug("_TZ3008_tary5dvv", 100), 0);
    }
}
