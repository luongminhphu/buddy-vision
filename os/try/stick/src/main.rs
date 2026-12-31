//! A Zigbee stick that is not there, with a few devices: it prints the name of its serial port, then does what a line on
//! its input says, and tells of each order that reaches it. See server/zigbee/tests/sim.
//!
//! join|alarm|state <door|leak|plug|lamp> [0|1], pull

#[allow(dead_code)]
#[path = "../../../../server/zigbee/tests/sim/mod.rs"]
mod sim;

use std::io::{BufRead, Write};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

fn now() -> u128 {
    SystemTime::now().duration_since(UNIX_EPOCH).map_or(0, |d| d.as_micros())
}

fn say(line: String) {
    let mut out = std::io::stdout().lock();
    let _ = writeln!(out, "{line} {}", now());
    let _ = out.flush();
}

fn device(name: &str) -> Option<sim::Device> {
    match name {
        "door" => Some(sim::door()),
        "leak" => Some(sim::leak()),
        "plug" => Some(sim::plug()),
        "lamp" => Some(sim::lamp()),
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
                for sent in &world.sent[seen.min(world.sent.len())..] {
                    // on or off of a socket or a lamp; reading and setting up are of no interest
                    if sent.cluster == 6 && sent.data.first().is_some_and(|c| c & 3 == 1) {
                        let data: String = sent.data.iter().map(|b| format!("{b:02x}")).collect();
                        say(format!("order {:04x} {data}", sent.to));
                    }
                }
                seen = world.sent.len();
                drop(world);
                std::thread::sleep(Duration::from_micros(200));
            }
        });
        for line in std::io::stdin().lock().lines().map_while(Result::ok) {
            let words: Vec<&str> = line.split_whitespace().collect();
            let done = match words.as_slice() {
                ["pull"] => {
                    stick.pull();
                    true
                }
                ["join", name] => device(name).is_some_and(|d| stick.lock().join(d)),
                ["alarm", name, on] => device(name).is_some_and(|d| {
                    stick.lock().alarm(d.ieee, *on == "1");
                    true
                }),
                _ => false,
            };
            say(format!("done {done}"));
        }
        std::process::exit(0);
    });
}
