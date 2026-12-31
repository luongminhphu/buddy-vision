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
pub const TIME: u16 = 0x000A;
pub const OTA: u16 = 0x0019;
const PRESSURE: u16 = 0x0403;
const PM25: u16 = 0x042A;
pub const IAS_WD: u16 = 0x0502;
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

/// What a point can be, with its unit; the names are those of gateway.go, which lacks voltage and current.
pub const MEASURES: [(&str, &str); 21] = [
    ("onOff", ""), ("level", "%"), ("colorTemp", "mired"), ("cover", "%"), ("contact", ""), ("occupancy", ""), ("leak", ""), ("smoke", ""), ("gas", ""),
    ("vibration", ""), ("temperature", "°C"), ("humidity", "%"), ("illuminance", "lx"), ("battery", "%"), ("power", "W"), ("energy", "kWh"), ("co2", "ppm"),
    ("pressure", "hPa"), ("pm25", "µg/m³"), ("voltage", "V"), ("current", "A"),
];

pub fn measure(name: &str) -> Option<(&'static str, &'static str)> {
    MEASURES.iter().find(|m| m.0 == name).copied()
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
                Some(_) => {
                    list.push((id, Value::Nothing)); // it has none
                    continue;
                }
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
        // the percentage, or for those without it the voltage
        POWER => &[(0x21, 0x20, 3600, 43200, &[2]), (0x20, 0x20, 3600, 43200, &[1])],
        PRESSURE => &[(0, 0x29, 30, 3600, &[1, 0])],
        PM25 => &[(0, 0x39, 30, 3600, &[0, 0, 0x80, 0x3F])],
        METERING => &[(0, 0x25, 300, 3600, &[1, 0, 0, 0, 0, 0]), (0x0400, 0x2A, 10, 600, &[1, 0, 0])],
        ELECTRICAL => &[(0x050B, 0x29, 10, 600, &[5, 0]), (0x0505, 0x21, 60, 3600, &[5, 0]), (0x0508, 0x21, 10, 600, &[10, 0])],
        _ => &[],
    }
}

/// The attributes to read; what scales or names the others comes first, so that it is there when they are.
pub fn to_read(cluster: u16) -> Vec<u16> {
    let scales: &[u16] = match cluster {
        COVER => &[0], // what kind of covering it is, see curtain
        METERING => &[0x0301, 0x0302],
        ELECTRICAL => &[0x0600, 0x0601, 0x0602, 0x0603, 0x0604, 0x0605],
        _ => &[],
    };
    scales.iter().copied().chain(reporting(cluster).iter().map(|r| r.0)).collect()
}

pub fn is_scale(cluster: u16, attribute: u16) -> bool {
    matches!((cluster, attribute), (METERING, 0x0301 | 0x0302) | (ELECTRICAL, 0x0600..=0x0605))
}

/// Whether a covering of this type (ZCL 7.4.2.1.1) is a curtain or blind. A shutter, an awning or a screen may close a
/// way in, and so may one that names no type: those are only shown.
pub fn curtain(kind: u8) -> bool {
    matches!(kind, 0..=4 | 8)
}

/// Tuya's plugs name no scale or a wrong one; these are theirs. From zigbee-herdsman-converters (MIT),
/// src/devices/tuya.ts.
pub fn fixed_scale(model: &str, maker: &str, cluster: u16, attribute: u16) -> Option<f64> {
    if !matches!(model, "TS011F" | "TS0121") || !["_TZ3000_", "_TZ3008_", "_TZ3210_"].iter().any(|p| maker.starts_with(p)) {
        return None;
    }
    // these tell their own for energy and current
    let tells = ["_TZ3008_tary5dvv", "_TZ3210_iooniers", "_TZ3008_iooniers", "_TZ3008_xvfd3nkp", "_TZ3008_qziabvzj"].contains(&maker);
    match (cluster, attribute) {
        (METERING, 0x0301 | 0x0302) | (ELECTRICAL, 0x0602 | 0x0603) if tells => None,
        (ELECTRICAL, 0x0603) if maker == "_TZ3000_typdpbpg" => Some(2000.0),
        (ELECTRICAL, 0x0603) => Some(1000.0),
        (ELECTRICAL, 0x0600..=0x0605) | (METERING, 0x0301) => Some(1.0),
        (METERING, 0x0302) => Some(100.0),
        _ => None,
    }
}

/// What a number of an attribute measures. `scale` gives the multiplier or divisor a device told before; power and
/// energy are nothing until it has.
pub fn meaning(cluster: u16, attribute: u16, v: f64, scale: impl Fn(u16) -> Option<f64>) -> Option<(&'static str, f64)> {
    let ratio = |mult: u16, div: u16| Some(scale(mult)?.max(1.0) / scale(div)?.max(1.0));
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
        // two cells or a button cell: 2.5 V is empty, 3.0 V full
        (POWER, 0x20) if v > 0.0 && v < 40.0 => ("battery", ((v - 25.0) * 20.0).clamp(0.0, 100.0)),
        (PRESSURE, 0) => ("pressure", v),
        (PM25, 0) if v >= 0.0 => ("pm25", v),
        (METERING, 0) => ("energy", v * ratio(0x0301, 0x0302)?),
        (METERING, 0x0400) => ("power", v * ratio(0x0301, 0x0302)? * 1000.0),
        (ELECTRICAL, 0x050B) => ("power", v * ratio(0x0604, 0x0605)?),
        (ELECTRICAL, 0x0505) => ("voltage", v * ratio(0x0600, 0x0601)?),
        (ELECTRICAL, 0x0508) => ("current", v * ratio(0x0602, 0x0603)?),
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

/// Tuya devices put everything into numbered "data points" of their own cluster, and each model numbers its own.
/// Numbers from Tuya's serial protocol and zigbee-herdsman-converters (MIT), src/devices/tuya.ts and lib/legacy.ts.
fn tuya_points(data: &[u8]) -> impl Iterator<Item = (u8, f64)> + '_ {
    let mut r = Reader(data);
    if r.u16().is_none() {
        r = Reader(&[]);
    }
    std::iter::from_fn(move || {
        while let (Some(point), Some(kind), Some(n)) = (r.u8(), r.u8(), r.array().map(u16::from_be_bytes)) {
            let bytes = r.bytes(n.into())?;
            if !(1..=5).contains(&kind) || bytes.is_empty() || bytes.len() > 4 {
                continue;
            }
            let v = bytes.iter().fold(0u32, |v, &b| v << 8 | u32::from(b));
            return Some((point, if kind == 2 { f64::from(v as i32) } else { f64::from(v) }));
        }
        None
    })
}

fn tuya_maker(maker: &str) -> &str {
    ["_TZE200_", "_TZE204_", "_TZE284_"].iter().find_map(|p| maker.strip_prefix(p)).unwrap_or(maker)
}

/// What a Tuya sensor says.
pub fn tuya(maker: &str, data: &[u8]) -> Vec<(&'static str, f64)> {
    let maker = tuya_maker(maker);
    tuya_points(data)
        .filter_map(|(point, v)| {
            // some send 16 bits below zero without the sign
            let degrees = if v > 8192.0 && v <= 65535.0 { v - 65536.0 } else { v } / 10.0;
            Some(match (maker, point) {
                // temperature and humidity; some count humidity in tenths
                ("bq5c8xfe" | "bjawzodf" | "qyflbnbj" | "44af8vyi" | "zl1kmjqx", 1) => ("temperature", degrees),
                ("bjawzodf" | "zl1kmjqx", 2) => ("humidity", v / 10.0),
                ("bq5c8xfe" | "qyflbnbj" | "44af8vyi", 2) => ("humidity", v),
                ("bq5c8xfe" | "bjawzodf" | "qyflbnbj" | "44af8vyi" | "zl1kmjqx", 4) => ("battery", v),
                // presence radar
                ("ztc6ggyl" | "ikvncluo" | "lyetpprm" | "wukb7rhc", 1) => ("occupancy", v.min(1.0)),
                // air box
                ("yvx5lh6k", 2) => ("co2", v),
                ("yvx5lh6k", 18) => ("temperature", degrees),
                ("yvx5lh6k", 19) => ("humidity", v / 10.0),
                // smoke and water: 0 means alarm
                ("ntcy3xu1", 1) => ("smoke", f64::from(v == 0.0)),
                ("jthf7vb6", 1) => ("leak", f64::from(v == 0.0)),
                ("jthf7vb6", 4) => ("battery", v),
                _ => return None,
            })
        })
        .collect()
}

#[derive(Clone, Copy)]
enum Control {
    Switches(u8),
    Dimmer,
    Cover,
}

/// Switches and how many gangs each has.
const SWITCHES: [(&str, u8); 10] = [("7deq70b8", 4), ("ptaqh9tk", 4), ("oisqyl4o", 4), ("kyfqmmyl", 3), ("2hf7x9n3", 3), ("bynnczcb", 3), ("atpwqgml", 3), ("nh9m9emk", 2), ("ojtqawav", 1), ("gbagoilo", 1)];

/// The switches, dimmers and curtain motors of the commonest makers.
fn tuya_control(maker: &str) -> Option<Control> {
    let maker = tuya_maker(maker);
    if let Some(&(_, gangs)) = SWITCHES.iter().find(|s| s.0 == maker) {
        return Some(Control::Switches(gangs));
    }
    Some(match maker {
        "3p5ydos3" | "swaamsoy" | "dfxkcots" | "9cxuhakf" | "a0syesf5" | "ojzhk75b" | "w4cryh2i" | "9i9dt8is" | "ctq0k47x" | "ebwgzdqq" | "68utemio" => Control::Dimmer,
        "rsj5pu8y" | "yrugsphv" | "nladmfvf" | "2odrmqwq" | "lh3arisb" | "7shyddj3" | "a2jcoyuk" | "ic7jtutb" | "odlldrxx" | "wzre8hu2" | "m6lwazh9" | "zuq5xxib" | "swlgvdlh" | "2jwrgrro" | "cowvfni3" => Control::Cover,
        _ => return None,
    })
}

/// What such a device says about itself: data point, what it is, value.
pub fn tuya_controls(maker: &str, data: &[u8]) -> Vec<(u8, &'static str, f64)> {
    let Some(control) = tuya_control(maker) else { return Vec::new() };
    tuya_points(data)
        .filter_map(|(point, v)| match (control, point) {
            (Control::Switches(n), _) if (1..=n).contains(&point) => Some((point, "onOff", v.min(1.0))),
            (Control::Dimmer, 1) => Some((1, "onOff", v.min(1.0))),
            (Control::Dimmer, 2) => Some((2, "level", (v / 10.0).clamp(0.0, 100.0).round())),
            // 2 is where it was sent to, 3 where it arrived; told as the one point that is ordered
            (Control::Cover, 2 | 3) => Some((2, "cover", v.clamp(0.0, 100.0))),
            _ => None,
        })
        .collect()
}

/// The order that sets one data point, after the ZCL header.
pub fn tuya_order(sequence: u8, point: u8, measures: &str, value: f64) -> Vec<u8> {
    let mut data = vec![0, sequence, point];
    match measures {
        "onOff" => data.extend([1, 0, 1, u8::from(value != 0.0)]),
        _ => {
            data.extend([2, 0, 4]);
            data.extend((if measures == "level" { value * 10.0 } else { value } as u32).to_be_bytes());
        }
    }
    data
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
            _ => None,
        });
    }
    list
}

#[cfg(test)]
mod tests {
    use super::*;

    /// One Tuya data point of the "value" kind.
    fn point(dp: u8, value: u32) -> Vec<u8> {
        let mut data = vec![0, 1, dp, 2, 0, 4];
        data.extend(value.to_be_bytes());
        data
    }

    #[test]
    fn tuya_readings_that_were_told_wrong() {
        let maker = "_TZE200_bjawzodf";
        // below zero, as 16 bits or as 32
        assert_eq!(tuya(maker, &point(1, 0xFFF6)), [("temperature", -1.0)]);
        assert_eq!(tuya(maker, &point(1, 0xFFFF_FFF6)), [("temperature", -1.0)]);
        assert_eq!(tuya("_TZE204_yvx5lh6k", &point(19, 455)), [("humidity", 45.5)]);
        assert_eq!(tuya("_TZE284_bjawzodf", &point(1, 215)), [("temperature", 21.5)]);
    }

    #[test]
    fn switches_and_scales_as_their_makers_have_them() {
        let second = [0, 1, 2, 1, 0, 1, 1];
        assert_eq!(tuya_controls("_TZE200_nh9m9emk", &second), [(2, "onOff", 1.0)]);
        assert_eq!(tuya_controls("_TZE200_nh9m9emk", &[0, 1, 3, 1, 0, 1, 1]), [], "it has two");
        for maker in ["_TZ3008_tary5dvv", "_TZ3210_iooniers", "_TZ3008_iooniers", "_TZ3008_xvfd3nkp", "_TZ3008_qziabvzj"] {
            for (cluster, attribute) in [(METERING, 0x0301), (METERING, 0x0302), (ELECTRICAL, 0x0602), (ELECTRICAL, 0x0603)] {
                assert_eq!(fixed_scale("TS011F", maker, cluster, attribute), None, "{maker}");
            }
            assert_eq!(fixed_scale("TS011F", maker, ELECTRICAL, 0x0605), Some(1.0));
        }
    }

    #[test]
    fn xiaomi_tag_100_is_not_about_motion_or_water() {
        let data = [0x64, 0x10, 0x01];
        assert_eq!(xiaomi(BASIC, 0xFF01, "lumi.sensor_motion.aq2", &data), []);
        assert_eq!(xiaomi(BASIC, 0xFF01, "lumi.sensor_wleak.aq1", &data), []);
        assert_eq!(xiaomi(BASIC, 0xFF01, "lumi.sensor_magnet.aq2", &data), [("contact", 1.0)]);
    }
}
