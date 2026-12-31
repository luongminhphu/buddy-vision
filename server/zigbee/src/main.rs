//! bv-zigbee <port> <baud> <flow 0|1> <state file>: the coordinator of a Zigbee network, on a USB stick.
//! flow 1 is RTS/CTS, 0 is XON/XOFF. The server starts it and speaks to it in lines of JSON.
//!
//! Out: {"e":"ready"}, "device", "value", "join", "left", "permit", "done" (the answer to order n), "restarting",
//! "fatal". In: {"n":1,"do":"permit","seconds":254,"install":{"id":"0x..","code":".."}},
//! {"n":2,"do":"set","id":"0x..","point":"1/onOff","value":1}, {"n":3,"do":"remove","id":"0x..","force":false},
//! {"do":"list"}. It ends when stdin does. Exit: 2 usage, 3 the stick is gone, 4 the stick is not supported,
//! 5 the state file.

mod ash;
mod ember;
mod hub;
mod radio;
mod serial;
mod state;
mod zcl;

use std::io::Write;
use std::os::fd::RawFd;
use std::path::{Path, PathBuf};
use std::process::ExitCode;
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use serde_json::{Value as Json, json};

use crate::radio::{Fail, Message, Network, Radio};

const LONGEST_ORDER: usize = 4096;
const COUNTER_LOOK: Duration = Duration::from_secs(60);

struct Run {
    radio: Box<dyn Radio>,
    hub: hub::Hub,
    path: PathBuf,
    doc: Json,
    network: Option<Network>,
    version: u8,
    permit_until: Option<Instant>,
    restarts: Vec<Instant>,
}

enum End {
    Radio(Fail),
    State(String),
}

impl From<Fail> for End {
    fn from(fail: Fail) -> End {
        End::Radio(fail)
    }
}

fn say(line: &Json) {
    let mut out = std::io::stdout().lock();
    // nobody listens any more: the server is gone, and stdin will tell
    let _ = writeln!(out, "{line}").and_then(|()| out.flush());
}

impl Run {
    fn flush(&mut self) {
        for line in self.hub.lines.drain(..) {
            say(&line);
        }
    }

    fn save(&mut self) -> Result<(), End> {
        let Some(network) = &self.network else { return Ok(()) };
        state::update(&mut self.doc, network, self.hub.ieee, self.version, &self.hub.members(), self.hub.save());
        self.hub.changed = false;
        state::save(&self.path, &self.doc).map_err(|e| End::State(format!("the state file can't be written: {e}")))
    }

    fn start(&mut self) -> Result<(), End> {
        let started = self.radio.start(self.network.as_ref())?;
        self.version = self.radio.version();
        self.hub.ieee = started.ieee;
        let n = &started.network;
        let ready = json!({"e": "ready", "ieee": hub::id(started.ieee), "pan": n.pan, "channel": n.channel, "formed": started.formed});
        self.network = Some(started.network);
        // the key is on disk before anything is allowed to join
        self.save()?;
        say(&ready);
        self.hub.restarted();
        self.hub.list();
        self.permit_until = None;
        Ok(())
    }

    fn restart(&mut self) -> Result<(), End> {
        self.restarts.retain(|t| t.elapsed() < Duration::from_secs(600));
        if self.restarts.len() >= 5 {
            return Err(Fail::Gone("the stick keeps restarting".into()).into());
        }
        self.restarts.push(Instant::now());
        say(&json!({"e": "restarting"}));
        self.hub.restarted();
        self.flush();
        self.start()
    }

    /// Opens or closes the network, here and on all the routers in it.
    fn permit(&mut self, seconds: u8, only: Option<(u64, [u8; 16])>) -> Result<(), Fail> {
        self.radio.permit(seconds, only)?;
        self.radio.send(&Message { nwk: 0xFFFC, profile: 0, cluster: 0x0036, source: 0, destination: 0, data: vec![0, seconds, 1] }, 0)?;
        self.permit_until = (seconds > 0).then(|| Instant::now() + Duration::from_secs(seconds.into()));
        let until = if seconds > 0 { SystemTime::now().duration_since(UNIX_EPOCH).map_or(0, |t| t.as_secs() + u64::from(seconds)) } else { 0 };
        say(&json!({"e": "permit", "until": until}));
        Ok(())
    }

    fn order(&mut self, line: &[u8]) -> Result<(), End> {
        let order: Json = serde_json::from_slice(line).unwrap_or_default();
        let n = order["n"].as_u64().unwrap_or(0);
        let ieee = order["id"].as_str().and_then(hub::parse_id).unwrap_or(0);
        let no = |why: &str| say(&json!({"e": "done", "n": n, "ok": false, "why": why}));
        match order["do"].as_str() {
            Some("permit") => {
                let seconds = order["seconds"].as_u64().unwrap_or(0).min(254) as u8;
                let install = &order["install"];
                let only = match (install["id"].as_str().and_then(hub::parse_id), install["code"].as_str().and_then(state::install_key)) {
                    _ if install.is_null() => None,
                    (Some(device), Some(key)) => Some((device, key)),
                    _ => {
                        no("the install code is not right");
                        return Ok(());
                    }
                };
                match self.permit(seconds, only) {
                    Ok(()) => say(&json!({"e": "done", "n": n, "ok": true, "why": ""})),
                    Err(Fail::Refused(why)) => no(&why),
                    Err(fail) => {
                        no("the stick failed, not confirmed");
                        return Err(fail.into());
                    }
                }
            }
            Some("set") => self.hub.set(&mut *self.radio, n, ieee, order["point"].as_str().unwrap_or_default(), order["value"].as_f64().unwrap_or(f64::NAN))?,
            Some("remove") => self.hub.remove(&mut *self.radio, n, ieee, order["force"] == true)?,
            Some("list") => self.hub.list(),
            _ => no("not understood"),
        }
        Ok(())
    }

    fn run(&mut self) -> Result<(), End> {
        self.start()?;
        let mut input = Vec::new();
        let mut skipping = false;
        let mut counter_at = Instant::now();
        loop {
            self.flush();
            if self.hub.changed {
                self.save()?;
            }
            let busy = self.radio.waiting();
            let ready = serial::wait(&[self.radio.fd(), 0 as RawFd], if busy { 0 } else { 100 });
            let step: Result<(), End> = (|| {
                for event in self.radio.poll()? {
                    self.hub.event(&mut *self.radio, event)?;
                    self.flush();
                }
                if ready[1] {
                    let mut buffer = [0u8; 1024];
                    let got = unsafe { libc::read(0, buffer.as_mut_ptr().cast(), buffer.len()) };
                    if got <= 0 {
                        return Err(End::State(String::new())); // no more orders: done
                    }
                    for &byte in &buffer[..got as usize] {
                        if byte == b'\n' {
                            if !std::mem::take(&mut skipping) {
                                let line = std::mem::take(&mut input);
                                self.order(&line)?;
                                self.flush();
                            }
                        } else if input.len() < LONGEST_ORDER && !skipping {
                            input.push(byte);
                        } else {
                            input.clear();
                            skipping = true;
                        }
                    }
                }
                let now = Instant::now();
                self.hub.tick(&mut *self.radio, now)?;
                if self.permit_until.is_some_and(|t| now >= t) {
                    self.permit(0, None)?;
                }
                if now - counter_at >= COUNTER_LOOK {
                    counter_at = now;
                    let counter = self.radio.counter()?;
                    if let Some(n) = &mut self.network && counter >= n.counter.saturating_add(1000) {
                        n.counter = counter;
                        self.hub.changed = true;
                    }
                }
                Ok(())
            })();
            match step {
                Ok(()) => {}
                Err(End::Radio(Fail::Restarted)) => self.restart()?,
                Err(End::State(why)) if why.is_empty() => {
                    self.flush();
                    if let (Ok(counter), Some(n)) = (self.radio.counter(), &mut self.network) {
                        n.counter = counter.max(n.counter);
                    }
                    return self.save();
                }
                Err(end) => return Err(end),
            }
        }
    }
}

fn fatal(code: u8, why: &str) -> ExitCode {
    say(&json!({"e": "fatal", "why": why}));
    ExitCode::from(code)
}

fn main() -> ExitCode {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let [port, baud, flow, path] = args.as_slice() else { return fatal(2, "usage: bv-zigbee <port> <baud> <flow 0|1> <state file>") };
    let Ok(baud) = baud.parse() else { return fatal(2, "the speed is not a number") };
    let path = Path::new(path).to_path_buf();
    let mut hub = hub::Hub::default();
    let (doc, network) = match state::load(&path) {
        Ok(Some((doc, network))) => {
            hub.load(&doc["buddy"]);
            (doc, Some(network))
        }
        Ok(None) => (Json::Null, None),
        Err(why) => return fatal(5, &why),
    };
    let port = match serial::Port::open(port, baud, flow == "1") {
        Ok(port) => port,
        Err(e) => return fatal(3, &format!("the stick can't be opened: {e}")),
    };
    let radio = Box::new(ember::Ember::new(port));
    let mut run = Run { radio, hub, path, doc, network, version: 0, permit_until: None, restarts: Vec::new() };
    let end = run.run();
    run.flush();
    match end {
        Ok(()) => ExitCode::SUCCESS,
        Err(End::State(why)) => fatal(5, &why),
        Err(End::Radio(fail)) => {
            // keep what we know before going
            let _ = run.save();
            match fail {
                Fail::Unsupported(why) => fatal(4, &why),
                Fail::Gone(why) | Fail::Refused(why) => fatal(3, &why),
                Fail::Restarted => fatal(3, "the stick restarted while it was being set up"),
            }
        }
    }
}
