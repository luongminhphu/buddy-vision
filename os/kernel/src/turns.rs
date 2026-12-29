//! Who runs when. Programs have threads, threads take turns on the processors, and a thread that waits costs nothing.
//!
//! The kernel keeps no stack for a thread. What a thread had in its registers is copied out when it stops running, and a
//! call that has to wait is simply made again once something changed.
use crate::memory::{self, PAGE, READ, RUN, Space, WRITE};
use crate::program::{Cell, RETURN, WORDS, load};
use crate::{calls, cpu, files, power_off, read_reg, say, since_start, things};
use core::arch::asm;

pub const THREADS: usize = 512;
pub const PROGRAMS: usize = 32;
pub const HOLDS: usize = 256;
const TURN: u64 = 10_000_000; // ns
const SHORT: u64 = 1_000_000; // the turn of a thread that others wait for; shorter, and threads that wake one another only take turns
const SPARE: usize = 16 << 20;
const NEVER: u64 = u64::MAX;
const PORT_AGAIN: u64 = 250_000; // ns: a serial port sends three bytes in this time

/// What a thread has in its registers.
#[repr(C)]
#[derive(Clone, Copy)]
pub struct Frame {
    pub x: [usize; 31],
    pub sp: usize,
    pub at: usize,
    pub state: usize,
}

#[repr(C, align(16))]
#[derive(Clone, Copy)]
pub struct Floats {
    v: [u128; 32],
    control: [u64; 2],
}

unsafe extern "C" {
    pub fn keep_floats(to: *mut Floats);
    pub fn load_floats(from: *const Floats);
}

#[derive(Clone, Copy, PartialEq, Debug)]
pub enum State {
    Free,
    Ready,
    Running,
    /// For a word in memory (its physical address, and which wakers count), for time to pass, for the program it started
    /// to stand on its own, or for something it wants to change, after which it makes its call again.
    Word(usize, u32),
    Time,
    Child(usize),
    Change,
    Dead, // still in the queue
}

pub struct Thread {
    pub frame: Frame,
    pub floats: Floats,
    pub own: usize, // its own variables: tpidr_el0
    pub state: State,
    pub until: u64, // when it stops waiting; 0 is never
    pub wants: u128, // what it waits for in State::Change, see things.rs
    pub done: usize, // how much of its call is done, when that goes on later
    pub place: usize, // where that call puts what it moves or maps
    pub again: bool, // it waited, and has yet to make its call again
    asked: u64,     // the order in which threads began to wait
    queued: u64,    // when it joined the queue
    pub program: usize,
    pub id: usize,
    pub blocked: u64, // signals, one bit each
    pub waiting: u64,
    fault: (usize, usize), // the kind and place of its last mistake
    pub other_stack: (usize, usize),
    pub clear: usize, // a word to set to 0 at its end
}

#[derive(Clone, Copy, PartialEq)]
pub enum Life {
    Free,
    Alive,
    Dying(usize),
    Ended(usize), // until its parent asks how
}

#[derive(Clone, Copy)]
pub struct Held {
    pub thing: usize,
    pub leave: bool, // closed when another program takes over
}

/// What to do on a signal, as Linux has it: address, flags, return address, signals to hold back.
pub type Answer = [usize; 4];

pub struct Program {
    pub life: Life,
    pub id: usize,
    pub parent: usize,
    pub space: usize,
    pub held: [Option<Held>; HOLDS],
    pub answers: [Answer; 65],
    pub threads: usize,
    pub starter: usize, // the thread that waits until this program stands on its own, plus 1
    service: Option<usize>,
    pub family: usize, // the service that it, or the one that started it, belongs to
    name: [u8; 24],
    started: u64,
    pub calls: usize,
    touched: usize,
    unknown: [u64; 8], // the numbers of calls it asked for in vain, one bit each
}

/// A program that the system keeps running.
#[derive(Clone, Copy)]
struct Service {
    command: &'static str,
    start_at: u64, // NEVER while it runs, or when it is done
    done: bool,
    failures: u32,
}

#[derive(Clone, Copy)]
struct Cpu {
    thread: Option<usize>,
    idle: bool,
    turn_ends: u64,
    short: bool, // its turn was already made short for one that woke
    space: usize, // plus 1
}

pub struct All {
    pub threads: &'static mut [Thread],
    pub programs: &'static mut [Program],
    pub spaces: &'static mut [Space],
    used: usize, // one more than the highest thread there ever was: nobody looks further
    queue: [usize; THREADS],
    first: usize,
    count: usize,
    cpus: [Cpu; cpu::MOST],
    pub cpu_count: usize,
    services: [Option<Service>; 8],
    next_id: usize,
    asked: u64,
    earliest: u64,
    emptying: usize, // spaces that ended and still hold memory
    port_at: u64, // when the serial port is fed again; 0 while nothing waits for it
}

static ALL: Cell<Option<All>> = Cell::new(None);

pub fn all() -> &'static mut All {
    ALL.get().as_mut().unwrap()
}

/// The command line names the programs, with a semicolon in between: "<path> <arguments> <<input>". One that fails is
/// started again, unless "once" stands before it. The machine is switched off when all are done.
pub fn start(command: &'static str) {
    let mut services = [None; 8];
    for (to, command) in services.iter_mut().zip(command.split(';').map(str::trim).filter(|c| !c.is_empty())) {
        *to = Some(Service { command, start_at: 1, done: false, failures: 0 });
    }
    let frame = Frame { x: [0; 31], sp: 0, at: 0, state: 0 };
    *ALL.get() = Some(All {
        threads: memory::list(THREADS, |_| Thread { frame, floats: Floats { v: [0; 32], control: [0; 2] }, own: 0, state: State::Free, until: 0, wants: 0, done: 0, place: 0, again: false, asked: 0, queued: 0, program: 0, id: 0, blocked: 0, waiting: 0, fault: (0, 0), other_stack: (0, 0), clear: 0 }),
        programs: memory::list(PROGRAMS, |_| Program { life: Life::Free, id: 0, parent: 0, space: 0, held: [None; HOLDS], answers: [[0; 4]; 65], threads: 0, starter: 0, service: None, family: 0, name: [0; 24], started: 0, calls: 0, touched: 0, unknown: [0; 8] }),
        spaces: memory::list(PROGRAMS, Space::new),
        used: 0,
        queue: [0; THREADS],
        first: 0,
        count: 0,
        cpus: [Cpu { thread: None, idle: false, turn_ends: 0, short: false, space: 0 }; cpu::MOST],
        cpu_count: 1,
        services,
        next_id: 1,
        asked: 0,
        earliest: 0,
        emptying: 0,
        port_at: 0,
    });
}

#[unsafe(no_mangle)]
extern "C" fn take_turns(f: &mut Frame) {
    cpu::lock();
    cpu::hear();
    all().leave(f);
    cpu::unlock();
}

#[unsafe(no_mangle)]
extern "C" fn trap(which: usize, f: &mut Frame) {
    let (why, place) = (read_reg!("esr_el1"), read_reg!("far_el1"));
    if which != 8 && which != 9 {
        panic!("trap {which} at {:#x}, address {place:#x}, reason {why:#x}", f.at);
    }
    cpu::lock();
    let all = all();
    let t = all.cpus[cpu::number()].thread.expect("a thread");
    let kind = why >> 26;
    if which == 9 {
        cpu::heard();
    } else if kind == 0x15 {
        all.program(t).calls += 1;
        calls::answer(all, t, f);
    } else {
        let space = all.space(t);
        // Nothing at this address yet.
        let may = if kind == 0x20 { RUN } else if why & 1 << 6 != 0 { WRITE } else { READ };
        let missing = matches!(kind, 0x20 | 0x24) && why & 0x3c == 4;
        if missing && space.touch(place, may) {
            all.program(t).touched += 1;
        } else if missing && space.piece(place).is_some_and(|p| p.may & may == may) {
            all.end(all.threads[t].program, 9, format_args!("no memory is left"));
        } else {
            // Its mistake, in Linux's words: bad memory (nothing there, or not allowed), or a bad instruction.
            let (signal, sort) = if matches!(kind, 0x20 | 0x24) { (11, 1 + !missing as usize) } else { (4, 1) };
            let own = &mut all.threads[t];
            (own.fault, own.waiting) = ((sort, if signal == 11 { place } else { f.at }), own.waiting | 1 << signal);
            (own.done, own.place, own.again) = (0, 0, false); // a call that was going on ends here: its signal must not wait for it
            if own.blocked & 1 << signal != 0 || all.program(t).answers[signal][0] <= 1 {
                let what = if signal == 4 { "a bad instruction" } else if missing { "nothing" } else { "no right" };
                all.end(all.threads[t].program, signal, format_args!("{what} at {place:#x}, wanted at {:#x}", f.at));
            }
        }
    }
    all.leave(f);
    cpu::unlock();
}

impl All {
    pub fn program(&mut self, t: usize) -> &mut Program {
        &mut self.programs[self.threads[t].program]
    }

    pub fn space(&mut self, t: usize) -> &'static mut Space {
        let space: *mut Space = &mut self.spaces[self.programs[self.threads[t].program].space];
        unsafe { &mut *space } // the lists stay where they are
    }

    pub fn new_id(&mut self) -> usize {
        self.next_id += 1;
        self.next_id
    }

    pub fn new_thread(&mut self, program: usize) -> Option<usize> {
        let t = self.threads.iter().position(|t| t.state == State::Free)?;
        let id = self.new_id();
        self.used = self.used.max(t + 1);
        let own = &mut self.threads[t];
        (own.program, own.id, own.until, own.done, own.blocked, own.waiting) = (program, id, 0, 0, 0, 0);
        (own.other_stack, own.clear, own.own, own.place, own.again) = ((0, 0), 0, 0, 0, false);
        own.floats = Floats { v: [0; 32], control: [0; 2] };
        self.programs[program].threads += 1;
        Some(t)
    }

    pub fn new_program(&mut self) -> Option<usize> {
        self.programs.iter().position(|p| p.life == Life::Free)
    }

    pub fn new_space(&mut self) -> Option<usize> {
        let i = self.spaces.iter().position(|s| s.is_empty())?;
        self.spaces[i].open().map(|_| i)
    }

    pub fn drop_space(&mut self, i: usize) {
        self.spaces[i].users -= 1;
        if self.spaces[i].users == 0 {
            // A processor that was here has left it: a thread of this program would count as a user.
            let me = cpu::number();
            if self.cpus[me].space == i + 1 {
                self.spaces[i].leave();
                self.cpus[me].space = 0;
            }
            self.spaces[i].close();
            self.emptying += 1;
        }
    }

    /// Gives back some of what ended programs held. A large one takes many visits, so that nobody waits for all of it.
    fn empty_some(&mut self) {
        if self.emptying > 0 && let Some(s) = self.spaces.iter_mut().find(|s| s.users == 0 && !s.is_empty()) {
            self.emptying -= s.empty() as usize;
        }
    }

    /* ---------- waiting and waking ---------- */

    /// Lets a thread run when its turn comes.
    pub fn ready(&mut self, t: usize) {
        let (woke, now) = (self.threads[t].state != State::Running, since_start());
        (self.threads[t].state, self.threads[t].queued) = (State::Ready, now);
        // One that wakes goes before those whose turn was cut short, as it mostly has little to do and someone waits for
        // it. Not when the first in the queue has waited for a whole turn already, so that nobody waits for ever.
        if woke && self.count > 0 && now - self.threads[self.queue[self.first]].queued < TURN {
            self.first = (self.first + THREADS - 1) % THREADS;
            self.queue[self.first] = t;
        } else {
            self.queue[(self.first + self.count) % THREADS] = t;
        }
        self.count += 1;
        if let Some(c) = self.cpus.iter().position(|c| c.idle) {
            self.cpus[c].idle = false;
            cpu::nudge(c);
        } else if woke {
            // Every processor is busy. The thread that has had its turn the longest makes room once it has run for a
            // short while, or one that wakes would wait for up to a whole turn. A thread whose turn was cut short asks
            // nobody, so this ends.
            let busy = |c: &usize| self.cpus[*c].thread.is_some() && !self.cpus[*c].short;
            if let Some(c) = (0..self.cpu_count).filter(busy).min_by_key(|c| self.cpus[*c].turn_ends) {
                (self.cpus[c].turn_ends, self.cpus[c].short) = (self.cpus[c].turn_ends.saturating_sub(TURN - SHORT), true);
                if c != cpu::number() {
                    cpu::nudge(c);
                }
            }
        }
    }

    /// The thread that runs here gives its turn to the others.
    pub fn ready_later(&mut self, t: usize) {
        if let Some(c) = self.cpus.iter_mut().find(|c| c.thread == Some(t)) {
            c.turn_ends = 0;
        }
    }

    /// The thread that runs here waits from now on.
    pub fn wait(&mut self, t: usize, state: State, until: u64) {
        self.asked += 1;
        let own = &mut self.threads[t];
        (own.state, own.until, own.asked) = (state, until, self.asked);
        if until != 0 {
            self.earliest = self.earliest.min(until);
        }
    }

    /// The space of the thread that asks. Only threads in it wait for the same word: the page of a word may have gone
    /// to another program while a thread still waited there, and that one must not take a stranger's wake-up.
    /// shortcut: programs share no memory yet; when they do, a word in a shared page is everybody's
    fn space_here(&self) -> usize {
        self.cpus[cpu::number()].thread.map_or(usize::MAX, |t| self.programs[self.threads[t].program].space)
    }

    /// Wakes those who wait for a word, the longest waiting first.
    /// shortcut: looks at all threads there ever were at once, a table by address when there are hundreds
    pub fn wake(&mut self, word: usize, bits: u32, most: usize) -> usize {
        let space = self.space_here();
        for n in 0..most {
            let waits = |t: &Thread| matches!(t.state, State::Word(w, b) if w == word && b & bits != 0) && self.programs[t.program].space == space;
            let Some(t) = (0..self.used).filter(|i| waits(&self.threads[*i])).min_by_key(|i| self.threads[*i].asked) else { return n };
            (self.threads[t].frame.x[0], self.threads[t].until) = (0, 0);
            self.ready(t);
        }
        most
    }

    /// Lets some of those who wait for one word wait for another.
    pub fn move_waiters(&mut self, from: usize, to: usize, most: usize) -> usize {
        let (mut n, space) = (0, self.space_here());
        for t in self.threads[..self.used].iter_mut() {
            if let State::Word(w, b) = t.state && w == from && n < most && self.programs[t.program].space == space {
                t.state = State::Word(to, b);
                n += 1;
            }
        }
        n
    }

    /// What waits for the serial port goes out a little at a time, by the clock.
    fn feed_port(&mut self, now: u64) {
        if now >= self.port_at {
            self.port_at = if crate::Console.flow() { now + PORT_AGAIN } else { 0 };
            things::all().changed |= if crate::Console.room_again() { things::CONSOLE } else { 0 };
        }
        self.earliest = self.earliest.min(self.soon(now));
    }

    /// When the kernel has to be back for its own work.
    fn soon(&self, now: u64) -> u64 {
        let port = if self.port_at > 0 { self.port_at } else { NEVER };
        if self.emptying > 0 { port.min(now + PORT_AGAIN) } else { port }
    }

    /// Looks at the clock and at what changed.
    fn news(&mut self) {
        let now = since_start();
        self.empty_some();
        self.feed_port(now);
        let changed = core::mem::take(&mut things::all().changed);
        if changed != 0 {
            for t in 0..self.used {
                if self.threads[t].state == State::Change && self.threads[t].wants & changed != 0 {
                    self.ready(t);
                }
            }
        }
        // Before memory runs out for everyone, the program that holds the most has to go.
        if memory::left() < SPARE && self.emptying == 0 && !self.programs.iter().any(|p| matches!(p.life, Life::Dying(_))) {
            let holds = |p: &usize| self.spaces[self.programs[*p].space].used;
            if let Some(p) = (0..PROGRAMS).filter(|p| self.programs[*p].life == Life::Alive).max_by_key(holds) {
                self.end(p, 9, format_args!("it holds the most and memory runs out"));
            }
        }
        if now < self.earliest {
            return;
        }
        self.earliest = self.soon(now);
        for t in 0..self.used {
            let own = &mut self.threads[t];
            let waits = matches!(own.state, State::Word(..) | State::Time | State::Change);
            if !waits || own.until == 0 {
                continue;
            }
            if own.until > now {
                self.earliest = self.earliest.min(own.until);
                continue;
            }
            if own.state != State::Change {
                own.frame.x[0] = if own.state == State::Time { 0 } else { -110isize as usize };
                own.until = 0;
            }
            self.ready(t);
        }
        for i in 0..self.services.len() {
            let Some(s) = self.services[i] else { continue };
            if s.start_at <= now {
                self.start_service(i);
            } else {
                self.earliest = self.earliest.min(s.start_at);
            }
        }
    }

    /// Chooses who runs next on this processor. Every way out of the kernel goes through here.
    fn leave(&mut self, f: &mut Frame) {
        let me = cpu::number();
        // A thread that began to wait in this call gives up its registers first: whoever wakes it, even the clock a few
        // lines on, leaves its answer in the copy, and that must not be written over afterwards.
        // (A thread of a program that is ending is not kept: it ends below.)
        let waits = |t: &Thread| matches!(t.state, State::Word(..) | State::Time | State::Change | State::Child(_));
        if let Some(t) = self.cpus[me].thread && waits(&self.threads[t]) && self.program(t).life == Life::Alive {
            self.keep(t, f);
            self.cpus[me].thread = None;
        }
        loop {
            self.news();
            if let Some(t) = self.cpus[me].thread {
                let p = self.threads[t].program;
                let dying = matches!(self.programs[p].life, Life::Dying(_));
                let state = self.threads[t].state;
                if !dying && state == State::Running && (self.count == 0 || since_start() < self.cpus[me].turn_ends) {
                    if self.signals(t, f) {
                        let turn = if self.count > 0 { self.cpus[me].turn_ends } else { NEVER };
                        cpu::timer(turn.min(self.earliest));
                        return;
                    }
                    continue;
                }
                self.cpus[me].thread = None;
                if dying || state == State::Dead {
                    self.threads[t].state = State::Free;
                    self.thread_is_gone(p);
                } else {
                    self.keep(t, f);
                    if state == State::Running {
                        self.ready(t);
                    }
                }
            }
            if self.count > 0 {
                let t = self.queue[self.first];
                (self.first, self.count) = ((self.first + 1) % THREADS, self.count - 1);
                let p = self.threads[t].program;
                if self.threads[t].state == State::Dead {
                    self.threads[t].state = State::Free;
                    self.thread_is_gone(p);
                    continue;
                }
                let own = &mut self.threads[t];
                own.state = State::Running;
                *f = own.frame;
                unsafe {
                    load_floats(&own.floats);
                    asm!("msr tpidr_el0, {}", in(reg) own.own);
                }
                self.see(self.programs[p].space);
                (self.cpus[me].thread, self.cpus[me].turn_ends, self.cpus[me].short) = (Some(t), since_start() + TURN, false);
                continue;
            }
            if self.emptying > 0 || things::all().changed != 0 {
                // There is work left, for the kernel itself or for a thread. Others may come in before it, and one of
                // them may end the program whose space this processor last saw: so it sees none while it has no thread.
                self.see_none();
                cpu::unlock();
                cpu::lock();
                continue;
            }
            if self.services.iter().flatten().all(|s| s.done) && self.programs.iter().all(|p| p.life == Life::Free) {
                let (ticks, call) = cpu::VISIT.get().longest;
                say!("the longest visit to the kernel took {} us, for call {call}", crate::ns(ticks) / 1000);
                say!("all programs are done; {} MB are free", memory::left() >> 20);
                power_off();
            }
            // Nothing to do: sleep until an interrupt. It waits at the processor's door, so none is missed.
            self.see_none();
            self.cpus[me].idle = true;
            self.feed_port(since_start()); // the kernel may have said something since the look at the clock
            cpu::timer(self.earliest);
            cpu::unlock();
            unsafe { asm!("dsb sy", "wfi") };
            cpu::lock();
            self.cpus[me].idle = false;
            cpu::heard();
        }
    }

    /// Copies out what the thread that runs here has in its registers.
    fn keep(&mut self, t: usize, f: &Frame) {
        let own = &mut self.threads[t];
        own.frame = *f;
        unsafe {
            keep_floats(&mut own.floats);
            asm!("mrs {}, tpidr_el0", out(reg) own.own);
        }
    }

    fn see_none(&mut self) {
        let me = cpu::number();
        if self.cpus[me].space > 0 {
            self.spaces[self.cpus[me].space - 1].leave();
        }
        self.cpus[me].space = 0;
    }

    pub fn see(&mut self, space: usize) {
        let me = cpu::number();
        if self.cpus[me].space != space + 1 {
            if self.cpus[me].space > 0 {
                self.spaces[self.cpus[me].space - 1].leave();
            }
            self.spaces[space].enter();
            self.cpus[me].space = space + 1;
        }
    }

    /* ---------- beginning and end ---------- */

    fn start_service(&mut self, i: usize) {
        let s = self.services[i].as_mut().unwrap();
        s.start_at = NEVER;
        let command = s.command;
        let mut words = command.split_ascii_whitespace().filter(|w| *w != "once" && !w.starts_with('<')).peekable();
        let path = words.peek().copied().unwrap_or("");
        let input = command.split_ascii_whitespace().find_map(|w| w.strip_prefix('<'));
        let list = WORDS.get();
        list.clear();
        let input = match input.map(|w| files::find(w.as_bytes())) {
            Some(None) => return self.service_ended(i, 1, "its input is missing"),
            Some(Some(data)) => things::Kind::File { data, at: 0 },
            None => things::Kind::Nothing,
        };
        if words.any(|w| list.add(w.as_bytes(), true).is_err()) {
            return self.service_ended(i, 1, "too many arguments");
        }
        let (Some(p), Some(space)) = (self.new_program(), self.new_space()) else { return self.service_ended(i, 1, "no room") };
        let (entry, sp) = match load(&mut self.spaces[space], path.trim_start_matches('/').as_bytes(), list) {
            Ok(x) => x,
            Err(_) => {
                self.drop_space(space);
                return self.service_ended(i, 1, "it cannot be started");
            }
        };
        let own = &mut self.programs[p];
        (own.life, own.parent, own.space, own.service, own.starter) = (Life::Alive, 0, space, Some(i), 0);
        (own.answers, own.family) = ([[0; 4]; 65], i);
        own.begin();
        own.held = [None; HOLDS];
        let t = self.new_thread(p).expect("a thread for each program");
        self.programs[p].id = self.threads[t].id;
        for (n, kind) in [input, things::Kind::Console, things::Kind::Console].into_iter().enumerate() {
            things::all().maker = self.programs[p].id;
            match things::all().new(kind, true) {
                Ok(thing) => self.programs[p].held[n] = Some(Held { thing, leave: false }),
                Err(_) => say!("{path} starts without its input or output"),
            }
        }
        self.programs[p].set_name(path.as_bytes());
        self.threads[t].frame = Frame { x: [0; 31], sp, at: entry, state: 0 };
        say!("starting {command}");
        self.ready(t);
    }

    /// A service that failed starts again, later each time.
    fn service_ended(&mut self, i: usize, how: usize, why: &str) {
        let s = self.services[i].as_mut().unwrap();
        if !why.is_empty() {
            say!("{} did not start: {why}", s.command);
        }
        if how == 0 || s.command.starts_with("once ") {
            s.done = true;
            return;
        }
        let wait = 100_000_000 << s.failures.min(7);
        s.failures += 1;
        s.start_at = since_start() + wait;
        self.earliest = self.earliest.min(s.start_at);
        say!("{} starts again in {} ms", s.command, wait / 1_000_000);
    }

    /// Ends a program: with a number of its own shifted left by 8, or with the signal that ended it.
    pub fn end(&mut self, p: usize, how: usize, why: core::fmt::Arguments) {
        if self.programs[p].life != Life::Alive {
            return;
        }
        let ms = (since_start() - self.programs[p].started) / 1_000_000;
        let s = &self.spaces[self.programs[p].space];
        if self.programs[p].service.is_some() || how != 0 {
            say!("{} ({}) ended: {why}; it ran {ms} ms, made {} calls, touched new memory {} times, held {} MB at most", self.programs[p].name(), self.programs[p].id, self.programs[p].calls, self.programs[p].touched, s.most >> 8);
        }
        self.programs[p].life = Life::Dying(how);
        for t in 0..self.used {
            if self.threads[t].program != p {
                continue;
            }
            match self.threads[t].state {
                State::Free | State::Dead | State::Running => {}
                State::Ready => self.threads[t].state = State::Dead,
                _ => {
                    self.threads[t].state = State::Free;
                    self.programs[p].threads -= 1; // the one that runs is still counted
                }
            }
        }
        // Those that run on other processors end as soon as they enter the kernel.
        for c in 0..self.cpu_count {
            if c != cpu::number() && self.cpus[c].thread.is_some_and(|t| self.threads[t].program == p) {
                cpu::nudge(c);
            }
        }
        if self.programs[p].threads == 0 {
            self.thread_was_last(p);
        }
    }

    fn thread_is_gone(&mut self, p: usize) {
        self.programs[p].threads -= 1;
        if self.programs[p].threads == 0 {
            self.thread_was_last(p);
        }
    }

    fn thread_was_last(&mut self, p: usize) {
        let how = if let Life::Dying(how) = self.programs[p].life { how } else { 0 };
        for h in core::mem::replace(&mut self.programs[p].held, [None; HOLDS]).into_iter().flatten() {
            things::all().close(h.thing);
        }
        self.stands_alone(p);
        self.drop_space(self.programs[p].space);
        let id = self.programs[p].id;
        for child in 0..PROGRAMS {
            if self.programs[child].life != Life::Free && self.programs[child].parent == id {
                self.programs[child].parent = 0;
                if let Life::Ended(_) = self.programs[child].life {
                    self.programs[child].life = Life::Free;
                }
            }
        }
        let parent = self.programs[p].parent;
        let parent = (0..PROGRAMS).find(|i| parent != 0 && self.programs[*i].id == parent && self.programs[*i].life == Life::Alive);
        self.programs[p].life = if parent.is_some() { Life::Ended(how) } else { Life::Free };
        if let Some(parent) = parent {
            self.signal(parent, 17);
            things::all().changed |= things::PROGRAM;
        }
        if let Some(i) = self.programs[p].service.take() {
            if since_start() - self.programs[p].started > 60_000_000_000 {
                self.services[i].as_mut().unwrap().failures = 0; // it was well until now
            }
            // What it started goes with it, or each new start would leave more behind.
            for other in 0..PROGRAMS {
                if self.programs[other].life == Life::Alive && self.programs[other].family == i {
                    self.end(other, 9, format_args!("with the service it belongs to"));
                }
            }
            self.service_ended(i, how, "");
        }
    }

    /// The program no longer borrows the memory of the one that started it, which may go on.
    pub fn stands_alone(&mut self, p: usize) {
        let t = core::mem::take(&mut self.programs[p].starter);
        if t > 0 && self.threads[t - 1].state == State::Child(p) {
            self.ready(t - 1);
        }
    }

    /* ---------- signals ---------- */

    /// Sends a signal to a program: to a thread that listens to it.
    pub fn signal(&mut self, p: usize, signal: usize) {
        let live = |t: &Thread| t.program == p && !matches!(t.state, State::Free | State::Dead);
        let listens = (0..self.used).find(|i| live(&self.threads[*i]) && self.threads[*i].blocked & 1 << signal == 0);
        if let Some(t) = listens.or_else(|| (0..self.used).find(|i| live(&self.threads[*i]))) {
            self.signal_thread(t, signal);
        }
    }

    pub fn signal_thread(&mut self, t: usize, signal: usize) {
        let p = self.threads[t].program;
        let answer = self.programs[p].answers[signal][0];
        if signal == 0 || answer == 1 || answer == 0 && matches!(signal, 17 | 18 | 23 | 28) {
            return;
        }
        let own = &mut self.threads[t];
        own.waiting |= 1 << signal;
        if own.blocked & 1 << signal != 0 {
            return;
        }
        match own.state {
            State::Running => {
                if let Some(c) = (0..self.cpu_count).find(|c| *c != cpu::number() && self.cpus[*c].thread == Some(t)) {
                    cpu::nudge(c);
                }
            }
            State::Word(..) | State::Time => {
                (own.frame.x[0], own.until) = (-4isize as usize, 0);
                self.ready(t);
            }
            State::Change => {
                own.until = 0;
                self.ready(t);
            }
            _ => {}
        }
    }

    /// Lets the running thread handle what was sent to it. False when that ended the program.
    fn signals(&mut self, t: usize, f: &mut Frame) -> bool {
        while self.threads[t].waiting & !self.threads[t].blocked != 0 {
            if self.threads[t].done > 0 && !self.threads[t].again {
                return true; // a call of several visits, which goes on at once: the signal comes after it
            }
            if !self.one_signal(t, f) {
                return false;
            }
        }
        true
    }

    fn one_signal(&mut self, t: usize, f: &mut Frame) -> bool {
        let own = &mut self.threads[t];
        let now = own.waiting & !own.blocked;
        let signal = now.trailing_zeros() as usize;
        own.waiting &= !(1 << signal);
        let (p, fault) = (own.program, own.fault);
        let [to, flags, back, hold] = self.programs[p].answers[signal];
        if to <= 1 {
            if to == 0 && !matches!(signal, 17 | 18 | 23 | 28) {
                self.end(p, signal, format_args!("by signal {signal}"));
                return false;
            }
            return true;
        }
        // A call that waited is made again after the handler, as if nothing had been. But a write says how far it came,
        // and a wait for several things ends, or its time would begin anew.
        if core::mem::take(&mut own.again) {
            let done = core::mem::take(&mut own.done);
            match f.x[8] {
                64 if done > 0 => (f.x[0], f.at) = (done, f.at + 4),
                22 | 73 => (f.x[0], f.at) = (-4isize as usize, f.at + 4),
                _ => {}
            }
        }
        // What Linux leaves on the stack: about the signal, then everything the thread had.
        let mut frame = [0u8; KEPT];
        let mut put = |at: usize, x: usize| frame[at..at + 8].copy_from_slice(&x.to_le_bytes());
        put(0, signal);
        if matches!(signal, 4 | 11) {
            put(8, fault.0);
            put(16, fault.1);
        }
        put(CONTEXT + 40, own.blocked as usize >> 1); // there the first signal has the first bit
        let (stack, size) = own.other_stack;
        put(CONTEXT + 16, stack);
        put(CONTEXT + 24, if size == 0 { 2 } else { 0 });
        put(CONTEXT + 32, size);
        put(MACHINE, fault.1);
        for i in 0..31 {
            put(MACHINE + 8 + i * 8, f.x[i]);
        }
        put(MACHINE + 256, f.sp);
        put(MACHINE + 264, f.at);
        put(MACHINE + 272, f.state);
        put(FLOATS, 0x210_4650_8001);
        unsafe { keep_floats(&mut own.floats) };
        put(FLOATS + 8, (own.floats.control[0] | own.floats.control[1] << 32) as usize);
        for i in 0..32 {
            put(FLOATS + 16 + i * 16, own.floats.v[i] as usize);
            put(FLOATS + 24 + i * 16, (own.floats.v[i] >> 64) as usize);
        }
        let on_it = f.sp > stack && f.sp <= stack + size;
        let top = if flags & 0x800_0000 != 0 && size > 0 && !on_it { stack + size } else { f.sp };
        let sp = top.wrapping_sub(WHOLE) & !15;
        if self.space(t).put(sp, &frame).is_none() {
            self.end(p, 11, format_args!("no stack for signal {signal}"));
            return false;
        }
        let own = &mut self.threads[t];
        own.blocked |= blockable(hold << 1) | if flags & 0x4000_0000 == 0 { 1 << signal } else { 0 };
        own.until = 0;
        if flags & 0x8000_0000 != 0 {
            self.programs[p].answers[signal] = [0; 4];
        }
        (f.x[0], f.x[1], f.x[2]) = (signal, sp, sp + CONTEXT);
        (f.x[29], f.x[30]) = (0, if flags & 0x400_0000 != 0 { back } else { RETURN });
        (f.sp, f.at) = (sp, to);
        true
    }

    /// Back from handling a signal: takes the registers from where signals() left them.
    pub fn signal_handled(&mut self, t: usize, f: &mut Frame) {
        let mut frame = [0u8; KEPT];
        if self.space(t).get(f.sp, &mut frame).is_none() {
            let p = self.threads[t].program;
            return self.end(p, 11, format_args!("its stack was lost in a signal"));
        }
        let get = |at: usize| usize::from_le_bytes(frame[at..at + 8].try_into().unwrap());
        let own = &mut self.threads[t];
        (own.blocked, own.until) = (blockable(get(CONTEXT + 40) << 1), 0);
        for i in 0..31 {
            f.x[i] = get(MACHINE + 8 + i * 8);
        }
        (f.sp, f.at) = (get(MACHINE + 256), get(MACHINE + 264));
        f.state = get(MACHINE + 272) & 0xf000_0000; // only the results of comparisons: never more rights
        let control = get(FLOATS + 8) as u64;
        own.floats.control = [control & 0xffff_ffff, control >> 32];
        for i in 0..32 {
            own.floats.v[i] = get(FLOATS + 16 + i * 16) as u128 | (get(FLOATS + 24 + i * 16) as u128) << 64;
        }
        unsafe { load_floats(&own.floats) };
    }
}

/// Nobody can refuse 9 (end) and 19 (stop).
pub fn blockable(signals: usize) -> u64 {
    signals as u64 & !(1 << 9 | 1 << 19)
}

const CONTEXT: usize = 128;
const MACHINE: usize = CONTEXT + 176;
const FLOATS: usize = MACHINE + 288;
const KEPT: usize = FLOATS + 528 + 16;
const WHOLE: usize = FLOATS + PAGE;

impl Program {
    pub fn set_name(&mut self, path: &[u8]) {
        let from = path.iter().rposition(|b| *b == b'/').map_or(0, |i| i + 1);
        self.name = core::array::from_fn(|i| path.get(from + i).copied().unwrap_or(0));
    }

    /// Its counts start now.
    pub fn begin(&mut self) {
        (self.calls, self.touched, self.started) = (0, 0, since_start());
    }

    /// True the first time, so that a program that keeps asking does not fill the console. Large numbers count as one.
    pub fn asked_unknown(&mut self, number: usize) -> bool {
        let (word, bit) = (&mut self.unknown[number.min(511) / 64], 1 << number.min(511) % 64);
        let new = *word & bit == 0;
        *word |= bit;
        new
    }

    pub fn name(&self) -> &str {
        core::str::from_utf8(self.name.split(|b| *b == 0).next().unwrap()).unwrap_or("?")
    }
}
