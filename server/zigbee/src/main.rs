//! bv-zigbee <port> <baud> <flow 0|1> <state file>: the coordinator of a Zigbee network, on a USB stick.
//! flow 1 is RTS/CTS, 0 is XON/XOFF. The server starts it and speaks to it in lines of JSON.
//!
//! Out: {"e":"ready"}, "device", "value", "join", "left", "online", "permit", "done" (the answer to order n),
//! "problem" (binding, reporting, counter, zone), "full", "restarting", "fatal". In: {"n":1,"do":"permit","seconds":254},
//! {"n":2,"do":"set","id":"0x..","point":"1/onOff","value":1}, {"n":3,"do":"remove","id":"0x..","force":false},
//! {"n":4,"do":"again","id":"0x.."}, {"do":"list"}, {"do":"ping"} (answered "pong"). An order with "by" (Unix time in ms) is
//! refused after it. It ends when stdin does. Exit: 2 usage, 3 the stick is gone, 4 the stick is not supported,
//! 5 the state file.

mod ash;
mod ember;
mod hub;
mod lock;
mod radio;
mod serial;
mod state;
mod zcl;

use std::collections::VecDeque;
use std::io::Write;
use std::os::fd::RawFd;
use std::path::{Path, PathBuf};
use std::process::ExitCode;
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use serde_json::{Value as Json, json};

use crate::radio::{Event, Fail, Message, Network, Radio};

const LONGEST_ORDER: usize = 4096;
const COUNTER_LOOK: Duration = Duration::from_secs(60);
/// Details of devices are written at most this often; the network and its key at once.
const SAVE_EVERY: Duration = Duration::from_secs(5);

/// Does the work on a thread of its own, and calls `tick` for as long as it takes.
fn meanwhile<T: Send>(every: Duration, mut tick: impl FnMut(), work: impl FnOnce() -> T + Send) -> T {
    std::thread::scope(|scope| {
        let (done, wait) = std::sync::mpsc::channel::<()>();
        let working = scope.spawn(move || {
            let result = work();
            drop(done);
            result
        });
        while wait.recv_timeout(every) == Err(std::sync::mpsc::RecvTimeoutError::Timeout) {
            tick();
        }
        working.join().unwrap_or_else(|panic| std::panic::resume_unwind(panic))
    })
}

struct Run {
    radio: Box<dyn Radio>,
    hub: hub::Hub,
    path: PathBuf,
    doc: Json,
    network: Option<Network>,
    version: u8,
    permit_until: Option<Instant>,
    restarts: Vec<Instant>,
    saved: Instant,
    damaged: Option<&'static str>, // the state file can't be understood; only the stick may say what the network is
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
        state::update(&mut self.doc, network, self.hub.ieee, self.version, self.hub.save());
        (self.hub.changed, self.saved) = (false, Instant::now());
        // a busy memory card may take long: the server hears meanwhile that the driver is not stuck
        let (path, doc) = (&self.path, &self.doc);
        meanwhile(Duration::from_secs(1), || say(&json!({"e": "pong"})), || state::save(path, doc)).map_err(|e| End::State(format!("the state file can't be written: {e}")))
    }

    fn start(&mut self) -> Result<(), End> {
        let started = loop {
            match self.radio.start(self.network.as_ref(), self.damaged.is_none(), self.doc["buddy"]["counter_ignored"].as_str()) {
                // a stick just plugged in may say twice that it started
                Err(Fail::Restarted) => self.count_restart()?,
                other => break other?,
            }
        };
        self.version = self.radio.version();
        self.hub.ieee = started.ieee;
        self.network = Some(started.network);
        if self.damaged.take().is_some() {
            // the bad file is kept for whoever wants to look
            std::fs::rename(&self.path, self.path.with_extension("bad")).map_err(|e| End::State(format!("the damaged state file can't be set aside: {e}")))?;
        }
        // the key is on disk before anything is allowed to join
        self.save()?;
        if started.behind {
            say(&json!({"e": "problem", "what": "counter"}));
        }
        say(&json!({"e": "ready"}));
        self.hub.restarted();
        self.hub.list();
        self.permit_until = None;
        Ok(())
    }

    fn count_restart(&mut self) -> Result<(), End> {
        self.restarts.retain(|t| t.elapsed() < Duration::from_secs(600));
        if self.restarts.len() >= 5 {
            return Err(Fail::Gone("the stick keeps restarting".into()).into());
        }
        self.restarts.push(Instant::now());
        Ok(())
    }

    fn restart(&mut self) -> Result<(), End> {
        self.count_restart()?;
        say(&json!({"e": "restarting"}));
        self.hub.restarted();
        self.flush();
        self.start()
    }

    /// Opens or closes the network, here and on all the routers in it.
    fn permit(&mut self, seconds: u8) -> Result<(), Fail> {
        self.permit_until = None;
        self.radio.permit(seconds)?;
        // to all routers; sequence 0 is nobody else's
        let routers = Message { nwk: 0xFFFC, profile: 0, cluster: 0x0036, source: 0, destination: 0, data: vec![0, seconds, 1], broadcast: true };
        if !self.radio.send(&routers, 0)? {
            // open here though said not to be: closed before the answer, or else the stick starts anew
            if seconds > 0 {
                self.radio.permit(0).map_err(|_| Fail::Gone("the network could not be closed again".into()))?;
            }
            return Err(Fail::Refused("the routers were not told".into()));
        }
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
        // one that waited behind something slow is not carried out: a light must not come on long after it was asked
        if order["by"].as_u64().is_some_and(|by| SystemTime::now().duration_since(UNIX_EPOCH).is_ok_and(|t| t.as_millis() > by.into())) {
            no("too late");
            return Ok(());
        }
        match order["do"].as_str() {
            Some("ping") => say(&json!({"e": "pong"})),
            Some("permit") => {
                let seconds = order["seconds"].as_u64().unwrap_or(0).min(254) as u8;
                match self.permit(seconds) {
                    Ok(()) => say(&json!({"e": "done", "n": n, "ok": true, "why": ""})),
                    Err(Fail::Refused(why)) => {
                        say(&json!({"e": "permit", "until": 0})); // it is closed, whatever was asked
                        no(&why);
                    }
                    Err(fail) => {
                        no("the stick failed, not confirmed");
                        return Err(fail.into());
                    }
                }
            }
            Some("set") => self.hub.set(&mut *self.radio, n, ieee, order["point"].as_str().unwrap_or_default(), order["value"].as_f64().unwrap_or(f64::NAN))?,
            Some("remove") => self.hub.remove(&mut *self.radio, n, ieee, order["force"] == true)?,
            Some("again") => self.hub.again(&mut *self.radio, n, ieee)?,
            Some("list") => self.hub.list(),
            _ => no("not understood"),
        }
        Ok(())
    }

    /// Takes down what the network is now; written at once when it differs.
    fn look(&mut self) -> Result<(), End> {
        let (pan, channel, update_id, counter) = self.radio.look()?;
        let Some(n) = &mut self.network else { return Ok(()) };
        if (n.pan, n.channel, n.update_id) != (pan, channel, update_id) || counter >= n.counter.saturating_add(1000) {
            (n.pan, n.channel, n.update_id, n.counter) = (pan, channel, update_id, counter.max(n.counter));
            self.save()?;
        }
        Ok(())
    }

    /// How long nothing needs doing unless the stick or the server says something.
    fn idle_for(&self, counter_at: Instant) -> i32 {
        let now = Instant::now();
        let save = self.hub.changed.then(|| self.saved + SAVE_EVERY);
        let next = [self.hub.due(now), self.permit_until, save, Some(counter_at + COUNTER_LOOK)].into_iter().flatten().min();
        // rounded up, so that it is due when we wake
        next.map_or(-1, |t| i32::try_from(t.saturating_duration_since(now).as_micros().div_ceil(1000)).unwrap_or(i32::MAX))
    }

    fn run(&mut self) -> Result<(), End> {
        self.start()?;
        let mut input = Vec::new();
        let mut skipping = false;
        // orders that have come and not been taken up: none is lost when the stick restarts between two
        let mut lines: VecDeque<Vec<u8>> = VecDeque::new();
        let mut over = false;
        let mut counter_at = Instant::now();
        loop {
            self.flush();
            if self.hub.changed && self.saved.elapsed() >= SAVE_EVERY {
                self.save()?;
            }
            let at_once = self.radio.waiting() || !lines.is_empty() || over;
            let ready = serial::wait(&[self.radio.fd(), 0 as RawFd], if at_once { 0 } else { self.idle_for(counter_at) });
            let step: Result<(), End> = (|| {
                for event in self.radio.poll()? {
                    if matches!(event, Event::Changed) {
                        self.look()?;
                    }
                    self.hub.event(&mut *self.radio, event)?;
                    self.flush();
                }
                if ready[1] && !over {
                    let mut buffer = [0u8; 1024];
                    let got = unsafe { libc::read(0, buffer.as_mut_ptr().cast(), buffer.len()) };
                    over = got <= 0;
                    for &byte in &buffer[..got.max(0) as usize] {
                        if byte == b'\n' {
                            if !std::mem::take(&mut skipping) {
                                lines.push_back(std::mem::take(&mut input));
                            }
                        } else if input.len() < LONGEST_ORDER && !skipping {
                            input.push(byte);
                        } else {
                            input.clear();
                            skipping = true;
                        }
                    }
                }
                while let Some(line) = lines.pop_front() {
                    self.order(&line)?;
                    self.flush();
                }
                let now = Instant::now();
                self.hub.tick(&mut *self.radio, now)?;
                if self.permit_until.is_some_and(|t| now >= t) {
                    match self.permit(0) {
                        // it closes by itself when its seconds are over
                        Ok(()) | Err(Fail::Refused(_)) => {}
                        Err(fail) => return Err(fail.into()),
                    }
                }
                if now - counter_at >= COUNTER_LOOK {
                    counter_at = now;
                    self.look()?;
                }
                Ok(())
            })();
            match step {
                Ok(()) if over && lines.is_empty() => {
                    self.flush();
                    if let (Ok((.., counter)), Some(n)) = (self.radio.look(), &mut self.network) {
                        n.counter = counter.max(n.counter);
                    }
                    return self.save();
                }
                Ok(()) => {}
                Err(End::Radio(Fail::Restarted)) => self.restart()?,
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
    let (doc, network, damaged) = match state::load(&path) {
        Ok(state::Found::Backup(doc, network)) => {
            hub.load(&doc["buddy"]);
            (doc, Some(network), None)
        }
        Ok(state::Found::Nothing) => (Json::Null, None, None),
        Ok(state::Found::Damaged(why)) => (Json::Null, None, Some(why)),
        Err(e) => return fatal(5, &format!("the state file can't be read: {e}")),
    };
    let port = match serial::Port::open(port, baud, flow == "1") {
        Ok(port) => port,
        Err(e) => return fatal(3, &format!("the stick can't be opened: {e}")),
    };
    hub::load_zone();
    // the port and the folder are all it needs from here on, and the port is open already
    lock::lock(path.parent().filter(|p| !p.as_os_str().is_empty()).unwrap_or(Path::new(".")));
    let radio = Box::new(ember::Ember::new(port));
    let mut run = Run { radio, hub, path, doc, network, version: 0, permit_until: None, restarts: Vec::new(), saved: Instant::now(), damaged };
    let end = run.run();
    run.flush();
    match end {
        Ok(()) => ExitCode::SUCCESS,
        Err(End::State(why)) => fatal(5, &why),
        Err(End::Radio(Fail::Counter(stick))) => {
            // the network as the file has it stays; only which stick failed is added
            run.doc["buddy"]["counter_ignored"] = stick.as_str().into();
            if let Err(e) = state::save(&run.path, &run.doc) {
                return fatal(5, &format!("the state file can't be written: {e}"));
            }
            fatal(4, &format!("the stick does not take over the network's frame counter (stick {stick}): update its firmware or use another stick"))
        }
        Err(End::Radio(fail)) => {
            // keep what we know before going
            let _ = run.save();
            match fail {
                Fail::Refused(why) if run.damaged.is_some() => fatal(5, &format!("{}, and it can't be taken from the stick: {why}", run.damaged.unwrap_or_default())),
                Fail::Unsupported(why) => fatal(4, &why),
                Fail::Gone(why) | Fail::Refused(why) => fatal(3, &why),
                Fail::Counter(_) => fatal(4, "the stick does not take over the frame counter"),
                Fail::Restarted => fatal(3, "the stick restarted while it was being set up"),
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn long_work_is_spoken_over() {
        let mut ticks = 0;
        let slow = || {
            std::thread::sleep(Duration::from_millis(300));
            7
        };
        assert_eq!(meanwhile(Duration::from_millis(50), || ticks += 1, slow), 7);
        assert!(ticks >= 3, "{ticks}");
        assert_eq!(meanwhile(Duration::from_secs(9), || panic!("quick work needs no word"), || 1), 1);
    }
}
