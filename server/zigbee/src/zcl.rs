//! Zigbee Cluster Library and device object frames, and what the clusters, Tuya and Xiaomi mean. Everything read
//! here comes from the radio and may be nonsense: nothing may panic, and nothing grows with what a device claims.

use crate::radio::Reader;

pub const BASIC: u16 = 0x0000;
pub const POWER: u16 = 0x0001;
pub const ON_OFF: u16 = 0x0006;
pub const LEVEL: u16 = 0x0008;
pub const DOOR_LOCK: u16 = 0x0101;
pub const COVER: u16 = 0x0102;
pub const COLOR: u16 = 0x0300;
pub const ILLUMINANCE: u16 = 0x0400;
pub const TEMPERATURE: u16 = 0x0402;
pub const HUMIDITY: u16 = 0x0405;
pub const OCCUPANCY: u16 = 0x0406;
pub const IAS_ZONE: u16 = 0x0500;
pub const METERING: u16 = 0x0702;
pub const ELECTRICAL: u16 = 0x0B04;
pub const TUYA: u16 = 0xEF00;
const XIAOMI: u16 = 0xFCC0;

// commands that all clusters share
pub const READ: u8 = 0x00;
pub const READ_ANSWER: u8 = 0x01;
pub const WRITE: u8 = 0x02;
pub const CONFIGURE_REPORTING: u8 = 0x06;
pub const REPORT: u8 = 0x0A;
pub const DEFAULT_ANSWER: u8 = 0x0B;

/// What a point can be, with its unit; the names are those of gateway.go.
pub const MEASURES: [(&str, &str); 17] = [
    ("onOff", ""), ("level", "%"), ("colorTemp", "mired"), ("cover", "%"), ("contact", ""), ("occupancy", ""), ("leak", ""), ("smoke", ""), ("gas", ""),
    ("vibration", ""), ("temperature", "°C"), ("humidity", "%"), ("illuminance", "lx"), ("battery", "%"), ("power", "W"), ("energy", "kWh"), ("co2", "ppm"),
];
/// Not in gateway.go yet.
pub const ELECTRIC: [(&str, &str); 2] = [("voltage", "V"), ("current", "A")];

pub fn measure(name: &str) -> Option<(&'static str, &'static str)> {
    MEASURES.iter().chain(&ELECTRIC).find(|m| m.0 == name).copied()
}

pub struct Header {
    pub own: bool, // a command of the cluster, not one that all share
    pub quiet: bool,
    pub sequence: u8,
    pub command: u8,
}

pub fn header(data: &[u8]) -> Option<(Header, &[u8])> {
    let mut r = Reader(data);
    let control = r.u8()?;
    if control & 0x04 != 0 {
        r.u16()?; // the maker's code
    }
    let (sequence, command) = (r.u8()?, r.u8()?);
    Some((Header { own: control & 3 == 1, quiet: control & 0x10 != 0, sequence, command }, r.0))
}

pub enum Value<'a> {
    Number(f64),
    Bytes(&'a [u8]),
    /// A valid field that says nothing we use, or "unknown".
    Nothing,
}

/// None: a type we don't know or a field that is cut short, after which nothing can be read.
pub fn value<'a>(kind: u8, r: &mut Reader<'a>, depth: u8) -> Option<Value<'a>> {
    let unsigned = |r: &mut Reader, n: usize| {
        let v = r.uint(n)?;
        Some(if v == u64::MAX >> (64 - 8 * n) { Value::Nothing } else { Value::Number(v as f64) })
    };
    match kind {
        0x10 => unsigned(r, 1),
        0x08..=0x0F => r.uint(usize::from(kind - 0x07)).map(|v| Value::Number(v as f64)),
        0x18..=0x1F => r.uint(usize::from(kind - 0x17)).map(|v| Value::Number(v as f64)),
        0x20..=0x27 => unsigned(r, usize::from(kind - 0x1F)),
        0x28..=0x2F => {
            let n = usize::from(kind - 0x27);
            let v = (r.uint(n)? << (64 - 8 * n)) as i64 >> (64 - 8 * n);
            Some(if v == i64::MIN >> (64 - 8 * n) { Value::Nothing } else { Value::Number(v as f64) })
        }
        0x30 => unsigned(r, 1),
        0x31 => unsigned(r, 2),
        0x39 => r.array().map(|b| Value::Number(f32::from_le_bytes(b).into())),
        0x3A => r.array().map(|b| Value::Number(f64::from_le_bytes(b))),
        0x41 | 0x42 => {
            let n = r.u8()?;
            if n == 0xFF { Some(Value::Nothing) } else { r.bytes(n.into()).map(Value::Bytes) }
        }
        0x43 | 0x44 => {
            let n = r.u16()?;
            if n == 0xFFFF { Some(Value::Nothing) } else { r.bytes(n.into()).map(Value::Bytes) }
        }
        0x48 | 0x4C | 0x50 | 0x51 if depth < 2 => {
            let of = if kind == 0x4C { None } else { Some(r.u8()?) };
            let n = r.u16()?;
            for _ in 0..if n == 0xFFFF { 0 } else { n } {
                let kind = match of {
                    Some(k) => k,
                    None => r.u8()?,
                };
                value(kind, r, depth + 1)?;
            }
            Some(Value::Nothing)
        }
        0xE0..=0xE2 | 0xEA => r.bytes(4).map(|_| Value::Nothing),
        0xE8 | 0xE9 => r.bytes(2).map(|_| Value::Nothing),
        0xF0 => r.bytes(8).map(|_| Value::Nothing),
        0xF1 => r.bytes(16).map(|_| Value::Nothing),
        _ => None,
    }
}

/// The attributes of a report (no status) or of an answer to a read.
pub fn attributes(data: &[u8], with_status: bool) -> Vec<(u16, Value<'_>)> {
    let mut r = Reader(data);
    let mut list = Vec::new();
    while let Some(id) = r.u16() {
        if with_status {
            match r.u8() {
                Some(0) => {}
                Some(_) => continue,
                None => break,
            }
        }
        let Some(v) = r.u8().and_then(|kind| value(kind, &mut r, 0)) else { break };
        list.push((id, v));
    }
    list
}

/// Text from a device, fit to show.
pub fn text(bytes: &[u8]) -> String {
    String::from_utf8_lossy(bytes).chars().filter(|c| !c.is_control()).take(32).collect::<String>().trim().to_string()
}

/// What to ask for, and what to ask to be told of: attribute, type, least and most seconds, smallest change.
pub fn reporting(cluster: u16) -> &'static [(u16, u8, u16, u16, &'static [u8])] {
    match cluster {
        ON_OFF => &[(0, 0x10, 0, 3600, &[])],
        LEVEL => &[(0, 0x20, 1, 3600, &[1])],
        COVER => &[(8, 0x20, 1, 3600, &[1])],
        COLOR => &[(7, 0x21, 1, 3600, &[1, 0])],
        TEMPERATURE => &[(0, 0x29, 30, 3600, &[20, 0])],
        HUMIDITY => &[(0, 0x21, 30, 3600, &[100, 0])],
        ILLUMINANCE => &[(0, 0x21, 30, 3600, &[0xF4, 1])],
        OCCUPANCY => &[(0, 0x18, 0, 3600, &[])],
        POWER => &[(0x21, 0x20, 3600, 43200, &[2])],
        METERING => &[(0, 0x25, 300, 3600, &[1, 0, 0, 0, 0, 0]), (0x0400, 0x2A, 10, 600, &[1, 0, 0])],
        ELECTRICAL => &[(0x050B, 0x29, 10, 600, &[5, 0]), (0x0505, 0x21, 60, 3600, &[5, 0]), (0x0508, 0x21, 10, 600, &[10, 0])],
        _ => &[],
    }
}

/// The attributes to read; what scales the others comes first, so that it is there when they are.
pub fn to_read(cluster: u16) -> Vec<u16> {
    let scales: &[u16] = match cluster {
        METERING => &[0x0301, 0x0302],
        ELECTRICAL => &[0x0600, 0x0601, 0x0602, 0x0603, 0x0604, 0x0605],
        _ => &[],
    };
    scales.iter().copied().chain(reporting(cluster).iter().map(|r| r.0)).collect()
}

pub fn is_scale(cluster: u16, attribute: u16) -> bool {
    matches!((cluster, attribute), (METERING, 0x0301 | 0x0302) | (ELECTRICAL, 0x0600..=0x0605))
}

/// What a number of an attribute measures. `scale` gives the multiplier or divisor a device told before.
pub fn meaning(cluster: u16, attribute: u16, v: f64, scale: impl Fn(u16) -> f64) -> Option<(&'static str, f64)> {
    let ratio = |mult: u16, div: u16| scale(mult) / scale(div);
    Some(match (cluster, attribute) {
        (ON_OFF, 0) => ("onOff", v.min(1.0)),
        (LEVEL, 0) => ("level", (v * 100.0 / 254.0).round()),
        (COVER, 8) if v <= 100.0 => ("cover", 100.0 - v), // ZCL counts how far it is closed
        (COLOR, 7) if v > 0.0 => ("colorTemp", v),
        (TEMPERATURE, 0) => ("temperature", v / 100.0),
        (HUMIDITY, 0) if v <= 10000.0 => ("humidity", v / 100.0),
        (ILLUMINANCE, 0) => ("illuminance", if v == 0.0 { 0.0 } else { 10f64.powf((v - 1.0) / 10000.0).round() }),
        (OCCUPANCY, 0) => ("occupancy", f64::from(v as u64 & 1 == 1)),
        (POWER, 0x21) if v <= 200.0 => ("battery", v / 2.0),
        (METERING, 0) => ("energy", v * ratio(0x0301, 0x0302)),
        (METERING, 0x0400) => ("power", v * ratio(0x0301, 0x0302) * 1000.0),
        (ELECTRICAL, 0x050B) => ("power", v * ratio(0x0604, 0x0605)),
        (ELECTRICAL, 0x0505) => ("voltage", v * ratio(0x0600, 0x0601)),
        (ELECTRICAL, 0x0508) => ("current", v * ratio(0x0602, 0x0603)),
        _ => return None,
    })
}

/// What the zone of an alarm sensor is about.
pub fn zone(kind: u16) -> Option<&'static str> {
    Some(match kind {
        0x000D => "occupancy",
        0x0015 => "contact",
        0x0028 => "smoke",
        0x002A => "leak",
        0x002B => "gas",
        0x002D => "vibration",
        _ => return None,
    })
}

/// Tuya sensors put everything into numbered "data points" of their own cluster, and each model numbers its own.
/// Numbers from Tuya's serial protocol and zigbee-herdsman-converters (MIT), src/devices/tuya.ts and lib/legacy.ts.
pub fn tuya(maker: &str, data: &[u8]) -> Vec<(&'static str, f64)> {
    let mut r = Reader(data);
    let mut list = Vec::new();
    if r.u16().is_none() {
        return list;
    }
    while let (Some(point), Some(kind), Some(n)) = (r.u8(), r.u8(), r.array().map(u16::from_be_bytes)) {
        let Some(bytes) = r.bytes(n.into()) else { break };
        if !(1..=5).contains(&kind) || bytes.is_empty() || bytes.len() > 4 {
            continue;
        }
        let v = bytes.iter().fold(0u32, |v, &b| v << 8 | u32::from(b));
        let v = if kind == 2 { f64::from(v as i32) } else { f64::from(v) };
        let maker = maker.strip_prefix("_TZE200_").or_else(|| maker.strip_prefix("_TZE204_")).unwrap_or(maker);
        list.extend(match (maker, point) {
            // temperature and humidity; some count humidity in tenths
            ("bq5c8xfe" | "bjawzodf" | "qyflbnbj" | "44af8vyi" | "zl1kmjqx", 1) => Some(("temperature", v / 10.0)),
            ("bjawzodf" | "zl1kmjqx", 2) => Some(("humidity", v / 10.0)),
            ("bq5c8xfe" | "qyflbnbj" | "44af8vyi", 2) => Some(("humidity", v)),
            ("bq5c8xfe" | "bjawzodf" | "qyflbnbj" | "44af8vyi" | "zl1kmjqx", 4) => Some(("battery", v)),
            // presence radar
            ("ztc6ggyl" | "ikvncluo" | "lyetpprm" | "wukb7rhc", 1) => Some(("occupancy", v.min(1.0))),
            // air box
            ("yvx5lh6k", 2) => Some(("co2", v)),
            ("yvx5lh6k", 18) => Some(("temperature", v / 10.0)),
            ("yvx5lh6k", 19) => Some(("humidity", v)),
            // smoke and water: 0 means alarm
            ("ntcy3xu1", 1) => Some(("smoke", f64::from(v == 0.0))),
            ("jthf7vb6", 1) => Some(("leak", f64::from(v == 0.0))),
            ("jthf7vb6", 4) => Some(("battery", v)),
            _ => None,
        });
    }
    list
}

/// Xiaomi and Aqara send one attribute of their own that holds tag, type and value one after the other.
/// Tags from zigbee-herdsman-converters (MIT), src/lib/lumi.ts.
pub fn xiaomi(cluster: u16, attribute: u16, model: &str, data: &[u8]) -> Vec<(&'static str, f64)> {
    let mut list = Vec::new();
    if !model.starts_with("lumi.") || !matches!((cluster, attribute), (BASIC, 0xFF01) | (XIAOMI, 0x00F7)) {
        return list;
    }
    let mut r = Reader(data);
    while let Some(tag) = r.u8() {
        let Some(v) = r.u8().and_then(|kind| value(kind, &mut r, 0)) else { break };
        let Value::Number(v) = v else { continue };
        let weather = model == "lumi.weather" || model.starts_with("lumi.sensor_ht");
        list.extend(match tag {
            // the voltage of its button cell, in mV
            0x01 => Some(("battery", ((v - 2850.0) / 1.5).clamp(0.0, 100.0).round())),
            0x64 if weather => Some(("temperature", v / 100.0)),
            0x65 if weather => Some(("humidity", v / 100.0)),
            0x64 if model.contains("magnet") => Some(("contact", v.min(1.0))),
            0x64 if model.contains("motion") => Some(("occupancy", v.min(1.0))),
            0x64 if model.contains("wleak") => Some(("leak", v.min(1.0))),
            _ => None,
        });
    }
    list
}
