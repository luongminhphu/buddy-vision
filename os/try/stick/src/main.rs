//! A Zigbee stick that is not there, with a few devices: it prints the name of its serial port, then does what a line on
//! its input says, and tells of each order that reaches it. See server/zigbee/tests/sim.
//!
//! join|alarm|state <door|leak|plug|lamp|shade> [0|1], pull

#[allow(dead_code)]
#[path = "../../../../server/zigbee/tests/sim/mod.rs"]
mod sim;

use std::io::{BufRead, Write};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

fn micros(at: SystemTime) -> u128 {
    at.duration_since(UNIX_EPOCH).map_or(0, |d| d.as_micros())
}

/// Each line ends with when it happened at the port: the frame written or received there, not when this noticed.
fn say(line: String) {
    said(line, SystemTime::now());
}

fn said(line: String, at: SystemTime) {
    let mut out = std::io::stdout().lock();
    let _ = writeln!(out, "{line} {}", micros(at));
    let _ = out.flush();
}

fn device(name: &str) -> Option<sim::Device> {
    match name {
        "door" => Some(sim::door()),
        "leak" => Some(sim::leak()),
        "plug" => Some(sim::plug()),
        "lamp" => Some(sim::lamp()),
        "shade" => {
            let mut d = sim::Device::new(0x0017880100000009, 0x1009, true, "Buddy", "cover", &[0, 0x102]);
            d.set(0x102, 0, 0x30, &[0]); // a roller shade
            d.set(0x102, 8, 0x20, &[100]); // closed
            Some(d)
        }
        _ => None,
    }
}

fn main() {
    let stick = sim::Stick::new(13);
    say(format!("port {}", stick.path));
    std::thread::scope(|scope| {
        scope.spawn(|| {
            let mut seen = 0;
            loop {
                let world = stick.lock();
                // what a socket, a lamp or a curtain is told; reading and setting up are of no interest
                let orders: Vec<_> = world.sent[seen.min(world.sent.len())..].iter().filter(|s| [6, 8, 0x102].contains(&s.cluster) && s.data.first().is_some_and(|c| c & 3 == 1)).map(|s| (s.to, s.data.clone(), s.at)).collect();
                seen = world.sent.len();
                drop(world); // before saying: the other thread holds the output while it looks at the world
                for (to, data, at) in orders {
                    let data: String = data.iter().map(|b| format!("{b:02x}")).collect();
                    said(format!("order {to:04x} {data}"), at);
                }
                std::thread::sleep(Duration::from_micros(200));
            }
        });
        for line in std::io::stdin().lock().lines().map_while(Result::ok) {
            let words: Vec<&str> = line.split_whitespace().collect();
            // what a line leads to is told only after its "done"
            let _first = std::io::stdout().lock();
            let mut at = None;
            let done = match words.as_slice() {
                ["pull"] => {
                    stick.pull();
                    true
                }
                ["join", name] => device(name).is_some_and(|d| stick.lock().join(d)),
                ["alarm", name, on] => device(name).is_some_and(|d| {
                    let before = stick.lock().wrote;
                    stick.lock().alarm(d.ieee, *on == "1");
                    // the stand-in writes it within a few ms: the time told is that of the first writing after
                    while at.is_none() {
                        std::thread::sleep(Duration::from_micros(50));
                        at = Some(stick.lock().wrote).filter(|&t| t != before);
                    }
                    true
                }),
                _ => false,
            };
            said(format!("done {done}"), at.unwrap_or_else(SystemTime::now));
        }
        std::process::exit(0);
    });
}
