//! What an ordinary home has besides lamps and sensors, against the stand-in stick.

#[allow(dead_code)]
mod sim;

use serde_json::{Value as Json, json};
use sim::*;

fn home(name: &str) -> (Stick, Bv) {
    let stick = Stick::new(13);
    let mut bv = Bv::start(&stick.path, &folder(name).join("zigbee.json"));
    bv.event("ready");
    bv.open();
    (stick, bv)
}

/// The data that was sent on a cluster, once something has been.
fn sent(stick: &Stick, cluster: u16, fits: impl Fn(&[u8]) -> bool) -> Vec<u8> {
    for _ in 0..500 {
        if let Some(s) = stick.lock().sent.iter().find(|s| s.cluster == cluster && fits(&s.data)) {
            return s.data.clone();
        }
        std::thread::sleep(std::time::Duration::from_millis(10));
    }
    panic!("nothing was sent on cluster {cluster:#06x}");
}

fn tuya_report(stick: &Stick, nwk: u16, point: u8, kind: u8, value: &[u8]) {
    let mut f = vec![0x09, 0x10, 0x02, 0, 1, point, kind, 0, value.len() as u8];
    f.extend_from_slice(value);
    stick.lock().incoming(nwk, 0x0104, 0xEF00, 1, &f);
}

#[test]
fn devices_are_told_the_time_and_that_there_is_no_new_firmware() {
    let (stick, mut bv) = home("asks");
    bv.joined(&stick, lamp());
    let nwk = lamp().nwk;
    // the Time cluster: time, local time, and something we don't have
    stick.lock().incoming(nwk, 0x0104, 0x000A, 1, &[0x00, 0x21, 0x00, 0x00, 0x00, 0x07, 0x00, 0x09, 0x00]);
    let answer = sent(&stick, 0x000A, |d| d[1] == 0x21);
    assert_eq!((answer[0], answer[2], &answer[3..7]), (0x18, 0x01, &[0, 0, 0, 0xE2][..]));
    let since_2000 = u32::from_le_bytes(answer[7..11].try_into().unwrap());
    let now = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap().as_secs() - 946_684_800;
    assert!(now.abs_diff(since_2000.into()) < 30);
    assert_eq!(answer[answer.len() - 3..], [0x09, 0x00, 0x86]);
    // local time, asked long after the driver locked itself in: the sim starts it at UTC+7
    assert_eq!(u32::from_le_bytes(answer[15..19].try_into().unwrap()) - since_2000, 7 * 3600);
    stick.lock().incoming(nwk, 0x0104, 0x0019, 1, &[0x01, 0x22, 0x01, 0, 0, 0, 0, 0, 0, 0, 0, 0]);
    assert_eq!(sent(&stick, 0x0019, |d| d[1] == 0x22), [0x19, 0x22, 0x02, 0x98]);
    stick.lock().incoming(nwk, 0x0104, 0xEF00, 1, &[0x11, 0x23, 0x24, 0x08, 0x00]);
    let answer = sent(&stick, 0xEF00, |d| d[1] == 0x23);
    assert_eq!((answer.len(), &answer[2..5]), (13, &[0x24, 8, 0][..]));
    let unix = u32::from_be_bytes(answer[5..9].try_into().unwrap());
    assert!((now + 946_684_800).abs_diff(unix.into()) < 30);
}

#[test]
fn a_tuya_plug_that_names_no_scale_is_read_right() {
    let (stick, mut bv) = home("tuyaplug");
    let mut d = Device::new(0xA4C138000000000A, 0x100A, true, "_TZ3000_g5xawfcq", "TS011F", &[0, 6, 0x702, 0x0B04]);
    d.set(6, 0, 0x10, &[1]);
    d.set(0x702, 0, 0x25, &[0xD2, 0x04, 0, 0, 0, 0]);
    d.set(0x0B04, 0x050B, 0x29, &42i16.to_le_bytes());
    d.set(0x0B04, 0x0505, 0x21, &230u16.to_le_bytes());
    d.set(0x0B04, 0x0508, 0x21, &500u16.to_le_bytes());
    let ieee = d.ieee;
    bv.joined(&stick, d);
    for (point, value) in [("1/energy", 12.34), ("1/power", 42.0), ("1/voltage", 230.0), ("1/current", 0.5)] {
        assert_eq!(bv.last(ieee, point), Some(value), "{point}");
    }
}

#[test]
fn tuya_switches_and_covers_are_ordered_and_confirm_for_themselves() {
    let (stick, mut bv) = home("tuyaorders");
    for (ieee, nwk, maker, point, kind, before, value, wire, after) in [
        (0xA4C138000000000B_u64, 0x100B_u16, "_TZE204_atpwqgml", 1u8, 1u8, &[0u8][..], 1.0, &[1u8, 1, 0, 1, 1][..], (1u8, &[1u8][..])),
        (0xA4C138000000000C, 0x100C, "_TZE200_zuq5xxib", 2, 2, &[0, 0, 0, 100], 40.0, &[2, 2, 0, 4, 0, 0, 0, 40], (3, &[0, 0, 0, 40])),
    ] {
        bv.joined(&stick, Device::new(ieee, nwk, true, maker, "TS0601", &[0, 0xEF00]));
        tuya_report(&stick, nwk, point, kind, before);
        let name = format!("tuya{point}/{}", if kind == 1 { "onOff" } else { "cover" });
        bv.until("the point", |l| l["e"] == "value" && l["id"] == id(ieee) && l["point"] == name.as_str());
        stick.lock().sent.clear();
        bv.say(&json!({"n": 50 + point, "do": "set", "id": id(ieee), "point": name, "value": value}).to_string());
        let order = sent(&stick, 0xEF00, |d| d[2] == 0);
        assert_eq!((order[0], &order[5..]), (0x11, wire));
        tuya_report(&stick, nwk, after.0, kind, after.1);
        let done = bv.until("done", |l| l["e"] == "done" && l["n"] == 50 + point);
        assert_eq!((&done["ok"], &done["why"]), (&json!(true), &json!("state")), "{name}");
    }
}

#[test]
fn a_covering_tells_its_type_and_is_moved_and_stopped() {
    let (stick, mut bv) = home("curtains");
    // every type the app tells apart, and one that names none
    for (i, kind) in [Some(0u8), Some(5), Some(6), Some(7), Some(9), None].into_iter().enumerate() {
        let (ieee, nwk) = (0x00124B0000000020 + i as u64, 0x1020 + i as u16);
        let mut d = Device::new(ieee, nwk, true, "Buddy", "cover", &[0, 0x102]);
        if let Some(kind) = kind {
            d.set(0x102, 0, 0x30, &[kind]);
        }
        d.set(0x102, 8, 0x20, &[100]);
        bv.joined(&stick, d);
        let told = bv.until("described", |l| l["e"] == "device" && l["id"] == id(ieee) && l["interviewed"] == true);
        let point = told["points"].as_array().unwrap().iter().find(|p| p["id"] == "1/cover").unwrap();
        assert_eq!((&point["set"], &point["stop"], &point["covering"]), (&json!(true), &json!(true), &json!(kind)));
    }
    let ieee = 0x00124B0000000020;
    stick.lock().sent.clear();
    assert_eq!(bv.order(json!({"do": "set", "id": id(ieee), "point": "1/cover", "value": 30}))["ok"], true);
    assert_eq!(sent(&stick, 0x0102, |d| d[2] == 5)[3..], [70]);
    assert_eq!(bv.order(json!({"do": "set", "id": id(ieee), "point": "1/cover", "value": -1}))["ok"], true);
    assert_eq!(stick.lock().get(ieee).commands.iter().filter(|c| c.0 == 0x102).count(), 2);
    // a Tuya curtain motor stops through its first data point
    let ieee = 0xA4C1380000000013;
    bv.joined(&stick, Device::new(ieee, 0x1013, true, "_TZE200_zuq5xxib", "TS0601", &[0, 0xEF00]));
    tuya_report(&stick, 0x1013, 2, 2, &[0, 0, 0, 50]);
    bv.until("the point", |l| l["e"] == "value" && l["id"] == id(ieee));
    stick.lock().sent.clear();
    let done = bv.order(json!({"do": "set", "id": id(ieee), "point": "tuya2/cover", "value": -1}));
    assert_eq!(done["ok"], true, "{done}");
    assert_eq!(sent(&stick, 0xEF00, |d| d[2] == 0)[5..], [1, 4, 0, 1, 1]);
}

#[test]
fn a_lamp_that_goes_no_lower_has_done_what_it_can() {
    let (stick, mut bv) = home("floor");
    let mut d = lamp();
    d.floor = 77;
    d.set(6, 0, 0x10, &[1]);
    bv.joined(&stick, d);
    let done = bv.order(json!({"do": "set", "id": id(lamp().ieee), "point": "1/level", "value": 1}));
    assert_eq!(done["ok"], true, "{done}");
    assert_eq!(bv.last(lamp().ieee, "1/level"), Some(30.0));
}

#[test]
fn a_lamp_has_taken_a_level_only_when_it_is_on() {
    let order = |bv: &mut Bv, value: u32| bv.order(json!({"do": "set", "id": id(lamp().ieee), "point": "1/level", "value": value}));
    // one that stays off, though its level already is the one asked for
    let (stick, mut bv) = home("stayoff");
    let mut d = lamp();
    d.stubborn = true;
    bv.joined(&stick, d);
    assert_eq!(order(&mut bv, 100)["ok"], false);
    // one that comes on and says no new level: fine from off, not from on
    let (stick, mut bv) = home("onlyon");
    let mut d = lamp();
    d.floor = 254;
    bv.joined(&stick, d);
    let done = order(&mut bv, 1);
    assert_eq!(done["ok"], true, "{done}");
    assert_eq!(bv.last(lamp().ieee, "1/onOff"), Some(1.0));
    assert_eq!(order(&mut bv, 1)["ok"], false);
}

#[test]
fn a_tuya_dimmer_is_switched_on_and_set() {
    let (stick, mut bv) = home("tuyadim");
    let (ieee, nwk) = (0xA4C1380000000014_u64, 0x1014);
    bv.joined(&stick, Device::new(ieee, nwk, true, "_TZE200_3p5ydos3", "TS0601", &[0, 0xEF00]));
    tuya_report(&stick, nwk, 1, 1, &[0]);
    tuya_report(&stick, nwk, 2, 2, &[0, 0, 1, 0xF4]);
    bv.until("the dimmer", |l| l["e"] == "value" && l["point"] == "tuya2/level");
    stick.lock().sent.clear();
    bv.say(&json!({"n": 90, "do": "set", "id": id(ieee), "point": "tuya2/level", "value": 40}).to_string());
    assert_eq!(sent(&stick, 0xEF00, |d| d[2] == 0 && d[5] == 1)[5..], [1, 1, 0, 1, 1]);
    assert_eq!(sent(&stick, 0xEF00, |d| d[2] == 0 && d[5] == 2)[5..], [2, 2, 0, 4, 0, 0, 1, 0x90]);
    // the level alone is not enough: it must say that it is on
    tuya_report(&stick, nwk, 2, 2, &[0, 0, 1, 0x90]);
    std::thread::sleep(std::time::Duration::from_millis(300));
    assert!(!bv.seen.iter().any(|l| l["e"] == "done" && l["n"] == 90));
    while let Some((l, _)) = bv.next(std::time::Duration::ZERO) {
        assert!(l["e"] != "done", "{l}");
    }
    tuya_report(&stick, nwk, 1, 1, &[1]);
    let done = bv.until("done", |l| l["e"] == "done" && l["n"] == 90);
    assert_eq!(done["ok"], true, "{done}");
}

#[test]
fn a_siren_is_a_switch_called_alarm() {
    let (stick, mut bv) = home("siren");
    let siren = Device::new(0x00124B000000000D, 0x100D, true, "Buddy", "siren", &[0, 0x502]);
    let ieee = siren.ieee;
    bv.joined(&stick, siren);
    assert_eq!(bv.last(ieee, "1/alarm"), Some(0.0));
    for (value, payload) in [(1.0, [0x16, 0x2C, 0x01, 50, 1]), (0.0, [0; 5])] {
        stick.lock().sent.clear();
        let done = bv.order(json!({"do": "set", "id": id(ieee), "point": "1/alarm", "value": value}));
        assert_eq!(done["ok"], true, "{done}");
        assert_eq!(sent(&stick, 0x0502, |d| d[2] == 0)[3..], payload);
        assert_eq!(bv.last(ieee, "1/alarm"), Some(value));
    }
}

#[test]
fn battery_voltage_pressure_and_dust() {
    let (stick, mut bv) = home("measures");
    let mut d = Device::new(0x00124B000000000E, 0x100E, false, "Buddy", "air", &[0, 1, 0x403, 0x42A]);
    d.set(1, 0x20, 0x20, &[27]);
    d.set(0x403, 0, 0x29, &1013i16.to_le_bytes());
    d.set(0x42A, 0, 0x39, &12.5f32.to_le_bytes());
    let ieee = d.ieee;
    bv.joined(&stick, d);
    for (point, value) in [("1/battery", 40.0), ("1/pressure", 1013.0), ("1/pm25", 12.5)] {
        assert_eq!(bv.last(ieee, point), Some(value), "{point}");
    }
}

#[test]
fn again_asks_everything_and_a_refusal_is_told() {
    let (stick, mut bv) = home("askagain");
    let mut d = lamp();
    d.refuses = true;
    bv.joined(&stick, d);
    for what in ["binding", "reporting"] {
        assert!(bv.seen.iter().any(|l: &Json| l["e"] == "problem" && l["what"] == what && l["cluster"] == 6), "{what}");
    }
    stick.lock().get(lamp().ieee).refuses = false;
    bv.seen.clear();
    assert_eq!(bv.order(json!({"do": "again", "id": id(lamp().ieee)}))["ok"], true);
    bv.until("interviewed", |l| l["e"] == "join" && l["state"] == "interviewed");
    assert!(!bv.seen.iter().any(|l| l["e"] == "problem"));
}

/// cargo test --release --test home -- --ignored --nocapture
#[test]
#[ignore = "takes minutes: what it costs to run"]
fn what_it_costs_to_run() {
    let (stick, mut bv) = home("cost");
    let minute = |bv: &mut Bv, what: &str, mut each: Box<dyn FnMut(u32)>| {
        let (ticks, woke) = bv.used();
        for tenth in 0..600 {
            each(tenth);
            while bv.next(std::time::Duration::ZERO).is_some() {}
            std::thread::sleep(std::time::Duration::from_millis(100));
        }
        let (after, woke_after) = bv.used();
        println!("{what}: {} ms of CPU and {} wakes a minute, {} kB", (after - ticks) * 10, woke_after - woke, bv.memory());
    };
    bv.order(json!({"do": "permit", "seconds": 0}));
    minute(&mut bv, "idle", Box::new(|_| {}));
    bv.open();
    for n in 0..100u16 {
        let mut d = Device::new(0x0017880100001000 + u64::from(n), 0x2000 + n, true, "Buddy", "sensor", &[0, 0x402]);
        d.set(0x402, 0, 0x29, &(2000 + n as i16).to_le_bytes());
        bv.joined(&stick, d);
    }
    bv.order(json!({"do": "permit", "seconds": 0}));
    std::thread::sleep(std::time::Duration::from_secs(6));
    // one report each tenth of a second: each of the hundred every 10 s
    let world = stick.world.clone();
    minute(&mut bv, "100 devices each 10 s", Box::new(move |tenth| {
        world.lock().unwrap().report(0x0017880100001000 + u64::from(tenth % 100), 0x402, 0);
    }));
}
