//! The whole program against a stand-in stick: each trial starts it as the server would.

#[allow(dead_code)]
mod sim;

use std::time::{Duration, Instant};

use serde_json::{Value as Json, json};
use sim::*;

fn points(line: &Json) -> Vec<String> {
    line["points"].as_array().into_iter().flatten().map(|p| p["id"].as_str().unwrap_or_default().to_string()).collect()
}

fn saved(dir: &std::path::Path) -> Json {
    serde_json::from_slice(&std::fs::read(dir.join("zigbee.json")).unwrap()).unwrap()
}

/// Forms a network, lets six devices in, hears them and orders them about; then a restart with the state file.
fn a_home(version: u8) {
    let dir = folder(&format!("home{version}"));
    let file = dir.join("zigbee.json");
    let stick = Stick::new(version);
    let mut bv = Bv::start(&stick.path, &file);
    let ready = bv.event("ready");
    assert_eq!((ready["formed"].as_bool(), ready["channel"].as_u64()), (Some(true), Some(20)), "the quietest channel");
    assert_eq!(stick.lock().policy, 0x02, "no joiner gets in; who has a key of its own may come back");
    use std::os::unix::fs::PermissionsExt;
    assert_eq!(std::fs::metadata(&file).unwrap().permissions().mode() & 0o777, 0o600);
    let network = stick.lock().stored.clone().unwrap();
    assert!(network.key != [0; 16] && network.pan != 0);

    assert!(!stick.lock().join(lamp()), "closed");
    bv.open();
    assert_eq!(stick.lock().policy, 0x03, "open: joins, and rejoins");

    bv.joined(&stick, lamp());
    assert_eq!(bv.last(lamp().ieee, "1/onOff"), Some(0.0));
    bv.joined(&stick, plug());
    bv.say(r#"{"do":"list"}"#);
    let line = bv.until("plug", |l| l["e"] == "device" && l["id"] == id(plug().ieee) && l["interviewed"] == true);
    let value = |point: &str| line["points"].as_array().unwrap().iter().find(|p| p["id"] == point).map(|p| p["value"].as_f64().unwrap());
    assert_eq!((value("1/power"), value("1/energy"), value("1/voltage")), (Some(42.5), Some(1.234), Some(230.0)), "{line}");
    assert!(stick.lock().get(plug().ieee).bound.contains(&0x0B04));

    bv.joined(&stick, door());
    {
        let mut w = stick.lock();
        let d = w.get(door().ieee);
        assert_eq!((d.told_home, d.enrolled), (Some(STICK), true), "the alarm sensor is enrolled");
        d.awake = false;
    }
    stick.lock().alarm(door().ieee, true);
    bv.value(door().ieee, "1/contact", 1.0);
    stick.lock().alarm(door().ieee, false);
    bv.value(door().ieee, "1/contact", 0.0);

    bv.joined(&stick, leak());
    stick.lock().alarm(leak().ieee, true);
    bv.value(leak().ieee, "1/leak", 1.0);

    // Tuya: temperature 21.5, humidity 55.0, battery 80 in its own numbering
    bv.joined(&stick, tuya());
    let report = [0x09, 0x10, 0x02, 0x00, 0x01, 1, 2, 0, 4, 0, 0, 0, 215, 2, 2, 0, 4, 0, 0, 0x02, 0x26, 4, 2, 0, 4, 0, 0, 0, 80];
    stick.lock().incoming(tuya().nwk, 0x0104, 0xEF00, 1, &report);
    bv.value(tuya().ieee, "tuya/temperature", 21.5);
    bv.value(tuya().ieee, "tuya/humidity", 55.0);
    bv.value(tuya().ieee, "tuya/battery", 80.0);

    // Aqara: its own struct in the Basic cluster: 2925 mV, 23.45 °C, 41 %
    bv.joined(&stick, aqara());
    let mut own = vec![0x01, 0x21, 0x6D, 0x0B, 0x64, 0x29, 0x29, 0x09, 0x65, 0x21, 0x04, 0x10];
    let mut report = vec![0x1C, 0x5F, 0x11, 0x01, 0x0A, 0x01, 0xFF, 0x42, own.len() as u8];
    report.append(&mut own);
    stick.lock().incoming(aqara().nwk, 0x0104, 0x0000, 1, &report);
    bv.value(aqara().ieee, "1/battery", 50.0);
    bv.value(aqara().ieee, "1/temperature", 23.45);
    bv.value(aqara().ieee, "1/humidity", 41.0);

    // a lock is listed and never touched
    bv.joined(&stick, lock());
    let line = bv.seen.iter().rev().find(|l| l["e"] == "device" && l["id"] == id(lock().ieee)).unwrap().clone();
    assert_eq!(line["lock"], true);
    assert!(line["points"].as_array().unwrap().iter().all(|p| p["set"] == false && p["switch"] == false), "{line}");
    assert_eq!(bv.order(json!({"do": "set", "id": id(lock().ieee), "point": "1/onOff", "value": 1}))["ok"], false);
    assert!(stick.lock().get(lock().ieee).commands.is_empty());

    // orders: confirmed by the device's own state, or not confirmed
    let set = |bv: &mut Bv, ieee: u64, point: &str, value: f64| bv.order(json!({"do": "set", "id": id(ieee), "point": point, "value": value}));
    let done = set(&mut bv, lamp().ieee, "1/onOff", 1.0);
    assert_eq!((&done["ok"], &done["why"]), (&json!(true), &json!("state")));
    assert_eq!(set(&mut bv, lamp().ieee, "1/level", 40.0)["ok"], true);
    assert_eq!(set(&mut bv, lamp().ieee, "1/colorTemp", 250.0)["ok"], true);
    stick.lock().get(plug().ieee).stubborn = true;
    let done = set(&mut bv, plug().ieee, "1/onOff", 0.0);
    assert_eq!((&done["ok"], &done["why"]), (&json!(false), &json!("the device did not confirm it")));
    stick.lock().get(plug().ieee).awake = false;
    assert_eq!(set(&mut bv, plug().ieee, "1/onOff", 0.0)["why"], "it did not reach the device");
    assert_eq!(set(&mut bv, door().ieee, "1/contact", 1.0)["ok"], false);
    assert_eq!(set(&mut bv, 42, "1/onOff", 1.0)["ok"], false);

    // the same device under a new address
    stick.lock().get(plug().ieee).awake = true;
    stick.lock().get(plug().ieee).nwk = 0x2222;
    stick.lock().announce(plug().ieee, true, 0x2222);
    stick.lock().report(plug().ieee, 6, 0);
    bv.value(plug().ieee, "1/onOff", 1.0);
    // and one that changed it silently is found by asking
    stick.lock().get(lamp().ieee).nwk = 0x3333;
    stick.lock().report(lamp().ieee, 6, 0);
    std::thread::sleep(Duration::from_millis(500));
    stick.lock().report(lamp().ieee, 8, 0);
    bv.value(lamp().ieee, "1/level", 40.0);

    // the stick starts anew by itself: taken up again, no order sent again
    let commands = stick.lock().get(lamp().ieee).commands.len();
    stick.lock().restart();
    bv.event("restarting");
    let ready = bv.event("ready");
    assert_eq!(ready["formed"], false);
    bv.value(lamp().ieee, "1/onOff", 1.0); // asked, not remembered
    assert_eq!(stick.lock().get(lamp().ieee).commands.len(), commands);
    assert_eq!(bv.end(), 0);
    assert!(!bv.seen.iter().any(|l| l.to_string().contains(&network.key.iter().map(|b| format!("{b:02x}")).collect::<String>())), "a key was printed");

    // the program starts again with the state file
    let mut bv = Bv::start(&stick.path, &file);
    assert_eq!(bv.event("ready")["formed"], false);
    let line = bv.until("plug", |l| l["e"] == "device" && l["id"] == id(plug().ieee));
    assert!(points(&line).contains(&"1/power".to_string()));
    bv.value(plug().ieee, "1/power", 42.5);
    assert_eq!(set(&mut bv, lamp().ieee, "1/onOff", 0.0)["ok"], true);

    // removal: a sleeping one doesn't answer until it is forced
    let remove = |bv: &mut Bv, ieee: u64, force: bool| bv.order(json!({"do": "remove", "id": id(ieee), "force": force}));
    assert_eq!(remove(&mut bv, lamp().ieee, false)["ok"], true);
    assert!(!stick.lock().get(lamp().ieee).joined);
    stick.lock().get(door().ieee).awake = false;
    assert_eq!(remove(&mut bv, door().ieee, false)["ok"], false);
    assert_eq!(remove(&mut bv, door().ieee, true)["ok"], true);
    // what was forgotten and turns up again is told to leave, not taken back
    stick.lock().get(door().ieee).awake = true;
    stick.lock().announce(door().ieee, false, door().nwk);
    std::thread::sleep(Duration::from_millis(500));
    assert!(!stick.lock().get(door().ieee).joined);
    assert_eq!(bv.end(), 0);
    let doc = saved(&dir);
    assert!(doc["buddy"]["devices"][id(door().ieee)].is_null());
    assert_eq!(doc["metadata"]["format"], "zigpy/open-coordinator-backup");
}

#[test]
fn a_home_on_ezsp_13() {
    a_home(13);
}

#[test]
fn a_home_on_ezsp_14() {
    a_home(14);
}

#[test]
fn a_home_on_ezsp_18() {
    a_home(18);
}

#[test]
fn an_unsupported_stick_is_refused_clearly() {
    for version in [8, 20] {
        let stick = Stick::new(version);
        let mut bv = Bv::start(&stick.path, &folder(&format!("old{version}")).join("zigbee.json"));
        let fatal = bv.event("fatal");
        assert!(fatal["why"].as_str().unwrap().contains(&format!("EZSP {version}")), "{fatal}");
        assert_eq!(bv.exit(), 4);
    }
}

#[test]
fn an_install_code_lets_in_only_its_device() {
    let stick = Stick::new(14);
    let mut bv = Bv::start(&stick.path, &folder("code").join("zigbee.json"));
    bv.event("ready");
    let mut special = lamp();
    special.install_key = Some([0x66, 0xB6, 0x90, 0x09, 0x81, 0xE1, 0xEE, 0x3C, 0xA4, 0x20, 0x6B, 0x6B, 0x86, 0x1C, 0x02, 0xBB]);
    let order = json!({"do": "permit", "seconds": 60, "install": {"id": id(special.ieee), "code": "83FED3407A939723A5C639B26916D505C3B5"}});
    assert_eq!(bv.order(order)["ok"], true);
    assert!(!stick.lock().join(plug()), "another device gets in with the well known key");
    bv.joined(&stick, special);
    let wrong = json!({"do": "permit", "seconds": 60, "install": {"id": id(plug().ieee), "code": "00"}});
    assert_eq!(bv.order(wrong)["ok"], false);
    assert_eq!(bv.order(json!({"do": "permit", "seconds": 0}))["ok"], true);
    let w = stick.lock();
    assert_eq!((w.joining, w.transient.len()), (0, 0));
}

#[test]
fn a_sleeping_device_finishes_its_interview_when_it_wakes() {
    let stick = Stick::new(13);
    let mut bv = Bv::start(&stick.path, &folder("sleep").join("zigbee.json"));
    bv.event("ready");
    bv.open();
    let mut sensor = door();
    sensor.awake = false;
    assert!(stick.lock().join(sensor));
    bv.until("failed", |l| l["e"] == "join" && l["state"] == "failed"); // three tries of 8 s
    std::thread::sleep(Duration::from_secs(7));
    stick.lock().get(door().ieee).awake = true;
    stick.lock().alarm(door().ieee, true);
    bv.until("interviewed", |l| l["e"] == "join" && l["state"] == "interviewed");
}

#[test]
fn another_stick_takes_over_from_the_state_file() {
    let dir = folder("restore");
    let file = dir.join("zigbee.json");
    let first = Stick::new(13);
    let mut bv = Bv::start(&first.path, &file);
    bv.event("ready");
    bv.open();
    bv.joined(&first, plug());
    bv.end();
    let old = first.lock().stored.clone().unwrap();
    let counter = saved(&dir)["network_key"]["frame_counter"].as_u64().unwrap() as u32;

    let second = Stick::new(14);
    second.lock().ieee = 0x00124B00BBBB0002;
    second.lock().devices = first.lock().devices.clone();
    let mut bv = Bv::start(&second.path, &file);
    assert_eq!(bv.event("ready")["formed"], true);
    let new = second.lock().stored.clone().unwrap();
    assert_eq!((new.key, new.pan, new.extended_pan, new.channel, new.link_key), (old.key, old.pan, old.extended_pan, old.channel, old.link_key));
    assert!(new.counter >= counter + 100_000, "{} after {counter}", new.counter);
    // the plug is told the new coordinator
    second.lock().get(plug().ieee).bound.clear();
    second.lock().announce(plug().ieee, true, plug().nwk);
    bv.until("interviewed again", |l| l["e"] == "join" && l["state"] == "interviewed");
    assert!(!second.lock().get(plug().ieee).bound.is_empty());
    bv.end();

    // back to the first stick: its counter is behind, so it starts over from the file
    let mut bv = Bv::start(&first.path, &file);
    assert_eq!(bv.event("ready")["formed"], true);
    assert_eq!(first.lock().leaves, 1);
    assert!(first.lock().stored.as_ref().unwrap().counter > new.counter);
    bv.end();
}

#[test]
fn a_backup_of_zigbee2mqtt_moves_the_home_here() {
    let dir = folder("moved");
    let file = dir.join("zigbee.json");
    std::fs::write(&file, r#"{"metadata":{"format":"zigpy/open-coordinator-backup","version":1,"source":"zigbee-herdsman@3","internal":{"ezspVersion":13}},
        "stack_specific":{"ezsp":{"hashed_tclk":"000102030405060708090a0b0c0d0e0f"}},"coordinator_ieee":"0102030405060708","pan_id":"1a62",
        "extended_pan_id":"0011223344556677","security_level":5,"nwk_update_id":0,"channel":11,"channel_mask":[11],
        "network_key":{"key":"0102030405060708090a0b0c0d0e0f10","sequence_number":0,"frame_counter":4321},"devices":[]}"#).unwrap();
    let stick = Stick::new(13);
    let mut known = plug();
    known.joined = true;
    stick.lock().devices.push(known);
    let mut bv = Bv::start(&stick.path, &file);
    let ready = bv.event("ready");
    assert_eq!((ready["pan"].as_u64(), ready["channel"].as_u64()), (Some(0x1a62), Some(11)));
    assert_eq!(stick.lock().stored.as_ref().unwrap().counter, 104_321);
    // the plug only reports: who it is gets asked, and it is interviewed
    stick.lock().report(plug().ieee, 6, 0);
    bv.until("interviewed", |l| l["e"] == "join" && l["state"] == "interviewed");
}

#[test]
fn a_stick_with_a_network_and_no_file_is_taken_up() {
    let dir = folder("adopt");
    let stick = Stick::new(13);
    let mut bv = Bv::start(&stick.path, &dir.join("zigbee.json"));
    bv.event("ready");
    bv.end();
    std::fs::remove_file(dir.join("zigbee.json")).unwrap();
    let mut bv = Bv::start(&stick.path, &dir.join("zigbee.json"));
    assert_eq!(bv.event("ready")["formed"], false);
    bv.end();
    let w = stick.lock();
    assert_eq!((w.forms, w.leaves), (1, 0));
}

#[test]
fn a_damaged_state_file_is_never_formed_over() {
    let dir = folder("damaged");
    let file = dir.join("zigbee.json");
    let stick = Stick::new(13);
    let mut bv = Bv::start(&stick.path, &file);
    bv.event("ready");
    bv.end();
    let whole = std::fs::read(&file).unwrap();
    let kept = stick.lock().stored.clone().unwrap();
    stick.lock().stored = None;
    for broken in [&whole[..whole.len() / 2], b"", b"{}"] {
        std::fs::write(&file, broken).unwrap();
        let mut bv = Bv::start(&stick.path, &file);
        bv.event("fatal");
        assert_eq!(bv.exit(), 5);
        assert_eq!(std::fs::read(&file).unwrap(), broken, "left as it was");
    }
    // what a power cut in the middle of writing leaves: the old file and a part of the new one
    std::fs::write(&file, &whole).unwrap();
    std::fs::write(dir.join("zigbee.new"), &whole[..100]).unwrap();
    stick.lock().stored = Some(kept);
    let mut bv = Bv::start(&stick.path, &file);
    assert_eq!(bv.event("ready")["formed"], false);
    bv.end();
    assert_eq!(stick.lock().forms, 1);
}

/// Killed at any moment while it writes, the file stays whole. (A real power cut also tests the disk; this can't.)
#[test]
fn killed_while_writing() {
    let dir = folder("killed");
    let file = dir.join("zigbee.json");
    let stick = Stick::new(13);
    let mut bv = Bv::start(&stick.path, &file);
    bv.event("ready");
    bv.open();
    bv.joined(&stick, plug());
    bv.kill();
    let key = saved(&dir)["network_key"]["key"].clone();
    for turn in 0..30 {
        let mut bv = Bv::start(&stick.path, &file);
        // a start writes the file; kill at a different moment each time
        let mut wait = 200 + turn * 700;
        if turn % 3 == 0 {
            bv.event("ready");
            stick.lock().announce(plug().ieee, true, 0x4000 + turn as u16);
            stick.lock().get(plug().ieee).nwk = 0x4000 + turn as u16;
            wait = turn * 150;
        }
        std::thread::sleep(Duration::from_micros(wait));
        bv.kill();
        assert_eq!(saved(&dir)["network_key"]["key"], key, "turn {turn}");
    }
    assert_eq!(stick.lock().forms, 1);
}

#[test]
fn a_bad_line_loses_nothing() {
    let stick = Stick::new(13);
    let mut bv = Bv::start(&stick.path, &folder("badline").join("zigbee.json"));
    bv.event("ready");
    bv.open();
    bv.joined(&stick, lamp());
    // a stray XOFF with no XON after it, as noise on the line makes one
    stick.lock().noise.push_back(vec![0x13]);
    stick.lock().faults = Faults { lose: 60, damage: 60, repeat: 60, delay_ms: 3 };
    for turn in 0..40 {
        let on = f64::from(turn % 2 == 0);
        let done = bv.order(json!({"do": "set", "id": id(lamp().ieee), "point": "1/onOff", "value": on}));
        assert_eq!(done["ok"], true, "turn {turn}: {done}");
    }
    stick.lock().faults = Faults::default();
}

#[test]
fn a_stick_pulled_out_ends_it_with_a_reason() {
    let stick = Stick::new(13);
    let mut bv = Bv::start(&stick.path, &folder("pulled").join("zigbee.json"));
    bv.event("ready");
    stick.pull();
    assert!(bv.event("fatal")["why"].as_str().unwrap().starts_with("the stick is gone"));
    assert_eq!(bv.exit(), 3);
}

#[test]
fn a_port_in_use_or_silent_is_told() {
    let stick = Stick::new(13);
    let mut bv = Bv::start(&stick.path, &folder("twice").join("zigbee.json"));
    bv.event("ready");
    let mut second = Bv::start(&stick.path, &folder("twice2").join("zigbee.json"));
    assert!(second.event("fatal")["why"].as_str().unwrap().contains("can't be opened"));
    assert_eq!(second.exit(), 3);
    bv.end();
    stick.lock().faults.lose = 1000;
    let mut bv = Bv::start(&stick.path, &folder("silent").join("zigbee.json"));
    assert_eq!(bv.event("fatal")["why"], "the stick does not answer");
    assert_eq!(bv.exit(), 3);
}

/// Ten minutes of a busy, hostile network, compressed: random and half-right frames and messages. No panic, and
/// memory and the number of devices stay bounded.
#[test]
fn hostile_input() {
    let stick = Stick::new(14);
    let dir = folder("hostile");
    let mut bv = Bv::start(&stick.path, &dir.join("zigbee.json"));
    bv.event("ready");
    bv.open();
    let switch = Device::new(0xA4C138000000000E, 0x100E, true, "_TZE204_atpwqgml", "TS0601", &[0, 0xEF00]);
    let siren = Device::new(0x00124B000000000F, 0x100F, true, "Buddy", "siren", &[0, 0x502]);
    for device in [lamp(), plug(), door(), switch, siren] {
        bv.joined(&stick, device);
    }
    let before = bv.memory();
    let mut peak = before;
    let started = Instant::now();
    let mut sent = 0u32;
    while sent < 30_000 {
        {
            let mut w = stick.lock();
            for _ in 0..50 {
                let n = w.random(90) as usize;
                let mut data: Vec<u8> = (0..n).map(|_| w.random(256) as u8).collect();
                let nwk = [lamp().nwk, plug().nwk, door().nwk, 0x100E, 0x100F, w.random(65536) as u16][w.random(6) as usize];
                let cluster = [0, 1, 6, 8, 0x0A, 0x13, 0x19, 0x300, 0x402, 0x403, 0x42A, 0x500, 0x502, 0x702, 0x0B04, 0xEF00, 0xFCC0, 0x8001, 0x8004, 0x8005, 0x8021][w.random(21) as usize];
                let profile = if w.random(3) == 0 { 0 } else { 0x0104 };
                // half of them start as something real would
                if n > 3 && w.random(2) == 0 {
                    data[0] = [0x18, 0x08, 0x19, 0x1C][w.random(4) as usize];
                    data[2] = [0x0A, 0x01, 0x00, 0x02, 0x07, 0x0B, 0x24][w.random(7) as usize];
                }
                match w.random(10) {
                    0 => {
                        let id = [0x24, 0x3F, 0x45, 0x19, 0x999][w.random(5) as usize];
                        // not a stack status that takes the network down
                        if id != 0x19 {
                            w.callback(id, &data);
                        }
                    }
                    1 => w.noise.push_back(data),
                    _ => w.incoming(nwk, profile, cluster, 1, &data),
                }
                sent += 1;
            }
        }
        while bv.next(Duration::from_millis(1)).is_some() {}
        bv.seen.clear();
        peak = peak.max(bv.memory());
        std::thread::sleep(Duration::from_millis(5));
        assert!(started.elapsed() < Duration::from_secs(240));
    }
    // it still works; random trust center and announce frames may have added and dropped devices
    stick.lock().noise.clear();
    std::thread::sleep(Duration::from_secs(3));
    while bv.next(Duration::from_millis(100)).is_some() {}
    stick.lock().announce(plug().ieee, true, plug().nwk);
    stick.lock().get(plug().ieee).set(6, 0, 0x10, &[0]);
    stick.lock().report(plug().ieee, 6, 0);
    bv.value(plug().ieee, "1/onOff", 0.0);
    assert_eq!(bv.end(), 0);
    let devices = saved(&dir)["buddy"]["devices"].as_object().unwrap().len();
    println!("hostile: {sent} frames in {:?}, memory {before} -> peak {peak} kB, {devices} devices", started.elapsed());
    assert!(devices <= 250 && peak < 32_000);
}

/// From the last byte at the port to the line on stdout.
#[test]
fn how_fast() {
    let stick = Stick::new(13);
    let mut bv = Bv::start(&stick.path, &folder("fast").join("zigbee.json"));
    bv.event("ready");
    bv.open();
    bv.joined(&stick, door());
    std::thread::sleep(Duration::from_secs(1));
    while bv.next(Duration::from_millis(100)).is_some() {}
    let mut times: Vec<Duration> = (0..2000).map(|turn| {
        stick.lock().alarm(door().ieee, turn % 2 == 0);
        let (line, at) = bv.next(Duration::from_secs(2)).expect("a line");
        assert_eq!(line["point"], "1/contact");
        let written = stick.lock().last_written;
        // let the answers to it go by before the next one
        std::thread::sleep(Duration::from_millis(2));
        at - written
    }).collect();
    times.sort();
    println!("port to line: median {:?}, p99 {:?}, worst {:?}", times[times.len() / 2], times[times.len() * 99 / 100], times[times.len() - 1]);
    assert!(times[times.len() / 2] < Duration::from_millis(1));
}
