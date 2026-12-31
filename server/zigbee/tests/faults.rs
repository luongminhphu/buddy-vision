//! Each of these failed before what it is about was put right.

#[allow(dead_code)]
mod sim;

use std::os::fd::{AsRawFd, FromRawFd, OwnedFd};
use std::time::Duration;

use serde_json::{Value as Json, json};
use sim::*;

fn home(name: &str, version: u8) -> (Stick, Bv, std::path::PathBuf) {
    let dir = folder(name);
    let stick = Stick::new(version);
    let mut bv = Bv::start(&stick.path, &dir.join("zigbee.json"));
    bv.event("ready");
    (stick, bv, dir)
}

fn saved(dir: &std::path::Path) -> Json {
    serde_json::from_slice(&std::fs::read(dir.join("zigbee.json")).unwrap()).unwrap()
}

fn set(bv: &mut Bv, ieee: u64, value: f64) -> Json {
    bv.order(json!({"do": "set", "id": id(ieee), "point": "1/onOff", "value": value}))
}

fn pause(ms: u64) {
    std::thread::sleep(Duration::from_millis(ms));
}

/// Takes all that comes for a while.
fn drain(bv: &mut Bv, ms: u64) {
    let end = std::time::Instant::now() + Duration::from_millis(ms);
    while bv.next(end.saturating_duration_since(std::time::Instant::now())).is_some() {}
}

#[test]
fn broadcasts_carry_no_alias() {
    let (stick, mut bv, _) = home("alias", 14);
    bv.open();
    let w = stick.lock();
    assert_eq!(w.bad_alias, 0);
    assert!(w.sent.iter().any(|s| s.broadcast && s.cluster == 0x36));
}

#[test]
fn a_pan_id_changed_by_the_stack_is_kept() {
    let (stick, mut bv, dir) = home("panid", 13);
    // while running
    {
        let mut w = stick.lock();
        let n = w.stored.as_mut().unwrap();
        (n.pan, n.channel) = (0x4242, 25);
        w.stack_status(true);
    }
    drain(&mut bv, 1000);
    assert_eq!((saved(&dir)["pan_id"].as_str(), saved(&dir)["channel"].as_u64()), (Some("4242"), Some(25)));
    bv.end();
    // while not running
    stick.lock().stored.as_mut().unwrap().pan = 0x1717;
    let mut bv = Bv::start(&stick.path, &dir.join("zigbee.json"));
    let ready = bv.event("ready");
    assert_eq!((ready["formed"].as_bool(), ready["pan"].as_u64()), (Some(false), Some(0x1717)));
    let w = stick.lock();
    assert_eq!((w.leaves, w.forms), (0, 1));
}

#[test]
fn an_address_that_is_none_never_becomes_everybody() {
    let (stick, mut bv, _) = home("everybody", 13);
    bv.open();
    bv.joined(&stick, lamp());
    for wrong in [0xFFFD_u16, 0xFFFF, 0] {
        stick.lock().announce(lamp().ieee, true, wrong);
    }
    // somebody else takes the lamp's address: then nobody knows where the lamp is
    stick.lock().announce(plug().ieee, true, lamp().nwk);
    drain(&mut bv, 500);
    assert_eq!(set(&mut bv, lamp().ieee, 1.0)["ok"], false);
    let w = stick.lock();
    assert!(!w.sent.iter().any(|s| s.cluster == 6 && (s.broadcast || s.to == 0 || s.to >= 0xFFF8)), "an order to everybody");
}

/// How often the state file was put in place.
fn replaced(watch: &OwnedFd) -> usize {
    let mut buffer = [0u8; 65536];
    let (mut count, mut at) = (0, 0);
    let got = unsafe { libc::read(watch.as_raw_fd(), buffer.as_mut_ptr().cast(), buffer.len()) };
    while at + 16 <= got.max(0) as usize {
        let length = u32::from_ne_bytes(buffer[at + 12..at + 16].try_into().unwrap()) as usize;
        count += usize::from(buffer[at + 16..at + 16 + length].starts_with(b"zigbee.json\0"));
        at += 16 + length;
    }
    count
}

#[test]
fn the_same_news_again_writes_nothing() {
    let (stick, mut bv, dir) = home("writes", 13);
    bv.open();
    bv.joined(&stick, plug());
    pause(6000); // what is waiting to be written
    let watch = unsafe {
        let fd = OwnedFd::from_raw_fd(libc::inotify_init1(libc::IN_NONBLOCK));
        let path = std::ffi::CString::new(dir.to_str().unwrap()).unwrap();
        assert!(libc::inotify_add_watch(fd.as_raw_fd(), path.as_ptr(), libc::IN_MOVED_TO | libc::IN_CREATE) >= 0); // alike events in a row would be merged
        fd
    };
    for _ in 0..200 {
        stick.lock().report(plug().ieee, 0x702, 0x302);
        pause(2);
    }
    drain(&mut bv, 1000);
    let times = replaced(&watch);
    assert!(times <= 1, "{times} times");
}

#[test]
fn a_stick_that_says_twice_that_it_started() {
    let stick = Stick::new(13);
    stick.lock().quirks.two_rstacks = true;
    let mut bv = Bv::start(&stick.path, &folder("rstack").join("zigbee.json"));
    bv.until("ready", |l| l["e"] == "ready" || l["e"] == "fatal");
    assert_eq!(bv.seen.last().unwrap()["e"], "ready");
}

#[test]
fn device_object_sequences_stay_below_128_and_orders_have_their_own_tags() {
    let (stick, mut bv, _) = home("numbers", 13);
    bv.open();
    bv.joined(&stick, lamp());
    for turn in 0..80 {
        assert_eq!(set(&mut bv, lamp().ieee, f64::from(turn % 2))["ok"], true);
    }
    assert_eq!(bv.order(json!({"do": "remove", "id": id(lamp().ieee)}))["ok"], true);
    let w = stick.lock();
    let high: Vec<u8> = w.sent.iter().filter(|s| s.profile == 0 && s.data[0] > 127).map(|s| s.data[0]).collect();
    assert!(high.is_empty(), "{high:?}");
    // an order's tag is none that another message has
    let orders: Vec<u8> = w.sent.iter().filter(|s| s.cluster == 6 && s.data[0] & 3 == 1).map(|s| s.tag).collect();
    assert_eq!(orders.len(), 80);
    assert!(w.sent.iter().all(|s| (s.cluster == 6 && s.data[0] & 3 == 1) || !orders.contains(&s.tag)));
}

#[test]
fn an_order_that_is_not_carried_out_is_asked_about_twice_at_most() {
    let (stick, mut bv, _) = home("readbacks", 13);
    bv.open();
    bv.joined(&stick, lamp());
    drain(&mut bv, 500);
    stick.lock().get(lamp().ieee).stubborn = true;
    stick.lock().sent.clear();
    assert_eq!(set(&mut bv, lamp().ieee, 1.0)["ok"], false);
    let reads = stick.lock().sent.iter().filter(|s| s.cluster == 6 && s.data[0] & 3 == 0 && s.data[2] == 0).count();
    assert!((1..=2).contains(&reads), "{reads} reads");
}

#[test]
fn who_has_a_key_of_its_own_may_come_back() {
    let (stick, mut bv, _) = home("rejoin", 13);
    bv.open();
    bv.joined(&stick, lamp());
    bv.order(json!({"do": "permit", "seconds": 0}));
    let mut w = stick.lock();
    assert!(w.rejoin(lamp().ieee, true), "not let back");
    assert!(!w.rejoin(lamp().ieee, false), "back with the key that everyone knows");
}

#[test]
fn a_mains_device_is_asked_again_after_a_restart() {
    let (stick, mut bv, _) = home("again", 13);
    bv.open();
    let mut silent = lamp();
    silent.awake = false;
    assert!(stick.lock().join(silent));
    bv.until("failed", |l| l["e"] == "join" && l["state"] == "failed");
    stick.lock().get(lamp().ieee).awake = true;
    stick.lock().restart();
    bv.until("interviewed", |l| l["e"] == "join" && l["state"] == "interviewed");
}

#[test]
fn an_install_code_shuts_out_the_key_that_everyone_knows() {
    let (stick, mut bv, _) = home("codeafter", 13);
    bv.open();
    let order = json!({"do": "permit", "seconds": 60, "install": {"id": id(lamp().ieee), "code": "83FED3407A939723A5C639B26916D505C3B5"}});
    assert_eq!(bv.order(order)["ok"], true);
    assert!(!stick.lock().join(plug()));
}

#[test]
fn an_invalid_command_is_judged_by_its_reason() {
    for (reasons, outcome) in [(vec![0x35, 0x41], None), (vec![0x31], Some(4)), (vec![0x36], Some(3))] {
        let stick = Stick::new(13);
        stick.lock().quirks.invalid = reasons.clone();
        let mut bv = Bv::start(&stick.path, &folder(&format!("invalid{}", reasons[0])).join("zigbee.json"));
        let line = bv.until("an end", |l| l["e"] == "ready" || l["e"] == "fatal");
        match outcome {
            None => assert_eq!(line["e"], "ready", "{reasons:?}: {line}"),
            Some(code) => assert_eq!(bv.exit(), code, "{reasons:?}: {line}"),
        }
    }
}

#[test]
fn ezsp_19_is_served_and_a_newer_one_asks_for_a_newer_app() {
    let (_, _bv, _) = home("v19", 19);
    let stick = Stick::new(20);
    let mut bv = Bv::start(&stick.path, &folder("v20").join("zigbee.json"));
    let why = bv.event("fatal")["why"].as_str().unwrap().to_string();
    assert!(why.contains("app") && !why.contains("firmware"), "{why}");
}

#[test]
fn every_order_beside_a_restart_is_answered() {
    let (stick, mut bv, _) = home("chunk", 13);
    bv.open();
    bv.joined(&stick, lamp());
    stick.lock().quirks.restart_on_switching = true;
    let order = |n: u32| json!({"n": n, "do": "set", "id": id(lamp().ieee), "point": "1/onOff", "value": 1}).to_string();
    bv.say(&format!("{}\n{}\n{}", order(101), order(102), order(103)));
    let mut got = vec![];
    while got.len() < 3 {
        let line = bv.until("done", |l| l["e"] == "done" && l["n"].as_u64() > Some(100));
        got.push(line["n"].as_u64().unwrap());
    }
    got.sort();
    assert_eq!(got, [101, 102, 103]);
}

#[test]
fn what_never_finished_is_not_written_down() {
    let (stick, mut bv, dir) = home("unfinished", 13);
    bv.open();
    let mut silent = door();
    silent.awake = false;
    assert!(stick.lock().join(silent));
    drain(&mut bv, 500);
    bv.end();
    assert!(saved(&dir)["buddy"]["devices"][id(door().ieee)].is_null());
}

#[test]
fn an_alarm_from_a_zone_of_unknown_kind_is_not_lost() {
    let (stick, mut bv, _) = home("earlyalarm", 13);
    bv.open();
    {
        let mut w = stick.lock();
        assert!(w.join(door()));
        w.alarm(door().ieee, true);
    }
    bv.value(door().ieee, "1/contact", 1.0);
}

#[test]
fn a_magnet_is_never_a_switch() {
    let (stick, mut bv, _) = home("magnet", 13);
    bv.open();
    let mut magnet = Device::new(0x00158D0000000008, 0x1008, false, "LUMI", "lumi.sensor_magnet.aq2", &[0, 6]);
    magnet.set(6, 0, 0x10, &[1]);
    let ieee = magnet.ieee;
    {
        let mut w = stick.lock();
        assert!(w.join(magnet));
        w.report(ieee, 6, 0);
    }
    bv.until("interviewed", |l| l["e"] == "join" && l["state"] == "interviewed");
    bv.value(ieee, "1/contact", 1.0);
    assert!(!bv.seen.iter().any(|l| l.to_string().contains("\"onOff\"")));
}

#[test]
fn a_stick_that_is_somebody_elses_router_leaves() {
    let stick = Stick::new(13);
    stick.lock().stored = Some(Network { extended_pan: [9; 8], pan: 9, channel: 11, key: [9; 16], sequence: 0, counter: 5, link_key: [9; 16] });
    stick.lock().quirks.router = true;
    let mut bv = Bv::start(&stick.path, &folder("router").join("zigbee.json"));
    let line = bv.until("an end", |l| l["e"] == "ready" || l["e"] == "fatal");
    assert_eq!((line["e"].as_str(), line["formed"].as_bool()), (Some("ready"), Some(true)), "{line}");
    assert_eq!(stick.lock().leaves, 1);
}

#[test]
fn a_damaged_file_is_replaced_from_the_stick_that_still_knows() {
    let (stick, mut bv, dir) = home("recover", 13);
    bv.end();
    let key = saved(&dir)["network_key"]["key"].clone();
    std::fs::write(dir.join("zigbee.json"), b"{\"half").unwrap();
    let mut bv = Bv::start(&stick.path, &dir.join("zigbee.json"));
    let line = bv.until("an end", |l| l["e"] == "ready" || l["e"] == "fatal");
    assert_eq!(line["e"], "ready", "{line}");
    assert_eq!(saved(&dir)["network_key"]["key"], key);
    assert_eq!(std::fs::read(dir.join("zigbee.bad")).unwrap(), b"{\"half");
    assert_eq!(stick.lock().forms, 1);
}

#[test]
fn a_counter_is_never_written_lower_than_it_was() {
    let (_, mut bv, dir) = home("lower", 13);
    bv.end();
    let before = saved(&dir)["network_key"]["frame_counter"].as_u64().unwrap();
    let other = Stick::new(13);
    other.lock().quirks.ignores_the_counter = true;
    let mut bv = Bv::start(&other.path, &dir.join("zigbee.json"));
    bv.event("fatal");
    bv.exit();
    assert_eq!(saved(&dir)["network_key"]["frame_counter"].as_u64(), Some(before));
}

#[test]
fn a_window_that_would_not_close_ends_nothing() {
    let (stick, mut bv, _) = home("window", 13);
    stick.lock().quirks.will_not_close = true;
    bv.order(json!({"do": "permit", "seconds": 1}));
    pause(2500);
    bv.open();
}

#[test]
fn energy_is_told_only_with_its_scale() {
    let (stick, mut bv, _) = home("scale", 13);
    bv.open();
    {
        let mut w = stick.lock();
        assert!(w.join(plug()));
        w.report(plug().ieee, 0x702, 0);
    }
    bv.until("interviewed", |l| l["e"] == "join" && l["state"] == "interviewed");
    drain(&mut bv, 500);
    let told: Vec<f64> = bv.seen.iter().filter(|l| l["e"] == "value" && l["point"] == "1/energy").filter_map(|l| l["value"].as_f64()).collect();
    assert!(!told.is_empty() && told.iter().all(|&v| v == 1.234), "{told:?}");
}

#[test]
fn a_stick_that_ignores_the_counter_is_not_formed_again_and_again() {
    let (stick, mut bv, dir) = home("counter", 13);
    bv.end();
    let path = dir.join("zigbee.json");
    let mut doc = saved(&dir);
    doc["network_key"]["frame_counter"] = 500_000.into();
    std::fs::write(&path, doc.to_string()).unwrap();
    stick.lock().quirks.ignores_the_counter = true;
    for start in 0..4 {
        let mut bv = Bv::start(&stick.path, &path);
        let fatal = bv.event("fatal");
        assert!(fatal["why"].as_str().unwrap().contains("counter"), "{start}: {fatal}");
        assert_eq!(bv.exit(), 4);
    }
    let w = stick.lock();
    assert_eq!((w.forms, w.leaves), (2, 2), "the home's first, one try with what was kept, and off the network after it");
    assert_eq!(saved(&dir)["network_key"]["frame_counter"], 500_000);
}

#[test]
fn a_stick_that_ignores_the_counter_never_runs_the_network() {
    let (old, mut bv, dir) = home("counter_low", 13);
    bv.end();
    let path = dir.join("zigbee.json");
    let mut doc = saved(&dir);
    doc["network_key"]["frame_counter"] = 30_000.into(); // less than one jump ahead of a counter of nothing
    std::fs::write(&path, doc.to_string()).unwrap();
    let new = Stick::new(13);
    new.lock().quirks.ignores_the_counter = true;
    let fails = |stick: &Stick, start: u32| {
        let mut bv = Bv::start(&stick.path, &path);
        let line = bv.until("an end", |l| l["e"] == "ready" || l["e"] == "fatal");
        assert!(line["why"].as_str().is_some_and(|w| w.contains("counter")), "start {start}: {line}");
        assert_eq!(bv.exit(), 4);
    };
    for start in 0..3 {
        fails(&new, start);
    }
    let count = |stick: &Stick| {
        let w = stick.lock();
        (w.forms, w.leaves)
    };
    assert_eq!(count(&new), (1, 1), "one try, and off the network after it");
    // one that already holds the network, and was found out before
    fails(&old, 3);
    assert_eq!(count(&old), (1, 1), "it leaves and is not formed again");
}

#[test]
fn a_network_that_was_said_not_to_open_is_closed() {
    let (stick, mut bv, _) = home("halfopen", 13);
    stick.lock().quirks.refuses_broadcasts = true;
    let done = bv.order(json!({"do": "permit", "seconds": 254}));
    assert_eq!(done["ok"], false, "{done}");
    assert!(!stick.lock().join(lamp()), "a device got in after ok: false");
    assert!(bv.seen.iter().any(|l| l["e"] == "permit" && l["until"] == 0), "not told as closed");
}

#[test]
fn an_order_that_comes_too_late_is_not_carried_out() {
    let (stick, mut bv, _) = home("late", 13);
    let done = bv.order(json!({"do": "permit", "seconds": 254, "by": 1000}));
    assert_eq!((done["ok"].as_bool(), done["why"].as_str()), (Some(false), Some("too late")), "{done}");
    assert!(!stick.lock().join(lamp()), "the network was opened");
    let done = bv.order(json!({"do": "permit", "seconds": 254, "by": 9_999_999_999_999u64}));
    assert_eq!(done["ok"], true, "{done}");
    bv.say(r#"{"do":"ping"}"#);
    bv.event("pong");
}
