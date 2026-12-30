//! How fast a connection may send. It measures what the way takes (the most that arrived in a second, of late) and how
//! long it is (the shortest time there and back, of late), sends just as fast as that, and keeps twice as much on its way
//! as fits on it. So a packet that is lost by bad radio does not slow it down, and it does not fill the router's queue,
//! where the packets of everyone else in the house would wait. (The idea is BBR's, Cardwell and others, 2016.)
//!
//! shortcut: where the router's queue is short, it leaves little to somebody else's ordinary long transfer, as it does not
//! mind their losses; answer to many losses when a home complains that others get too little
use crate::SECOND;

const FIRST: u32 = 10 * 1460; // before anything is known (RFC 6928)
/// Per 256: to find out what the way takes, to empty the queue that this made, and to try for more now and then.
const HURRY: u64 = 739;
const DRAIN: u64 = 88;
const TRY: [u64; 8] = [320, 192, 256, 256, 256, 256, 256, 256];
/// The shortest time counts for so long. Then little is sent for a moment, to see it again behind an empty queue.
const LASTS: u64 = 10 * SECOND;
const REST: u64 = SECOND / 5;
/// When all takes much longer than that for so many rounds, the way has changed, or others fill its queue.
const LONGER: u8 = 8;
const ROUNDS: u32 = 10; // and the most that arrived for so many times there and back

#[derive(Clone, Copy, PartialEq, Debug)]
enum Step {
    Hurry,
    Drain, // without it three long transfers of ours on a slow way stand in the queue for good
    Go,
    Rest,
}

/// What an answer tells of the way.
pub struct Sample {
    pub arrived: u32,    // bytes, with this answer
    pub speed: u64,      // bytes a second since the newest of them was sent, or 0 when that cannot be told
    pub idle: bool,      // there was not enough to send, so it says only that the way takes at least so much
    pub before: u64,     // so many had arrived when that one was sent
    pub total: u64,      // and so many now
    pub back: Option<u64>, // how long one took there and back
    pub lost: bool,      // some were found to be lost now
    pub flying: u32,     // bytes on their way, after this answer
    pub was_flying: u32, // and before it
}

#[derive(Debug)]
pub struct Pace {
    step: Step,
    pub most: u32, // bytes on their way at once
    kept: u32,     // what `most` was before a loss
    mends: Option<u32>, // the round in which that was
    speeds: [(u32, u64); 3], // the best of late, the best after that one, and the best after that: round and speed
    round: u32,
    busy: u32, // rounds in which there was enough to send: silence does not make what was measured old
    round_ends: u64, // when what was sent now has arrived
    full: (u64, u8), // what it was when it last grew by a quarter, and for how many rounds it did not
    filled: bool,
    pub shortest: u64, // there and back; u64::MAX when not known
    shortest_at: u64,
    rests: u64, // until then
    phase: usize,
    phase_at: u64,
    longer: (u8, u64), // for so many rounds all took longer than what is ours on the way explains, and the least of those
    rate: u64, // bytes a second; 0 is as fast as it goes
    pub next: u64, // when the next may go
}

impl Pace {
    pub fn new() -> Self {
        Pace {
            step: Step::Hurry, most: FIRST, kept: 0, mends: None, speeds: [(0, 0); 3], round: 0, busy: 0, round_ends: 0, full: (0, 0), filled: false,
            shortest: u64::MAX, shortest_at: 0, rests: 0, phase: 0, phase_at: 0, longer: (0, u64::MAX), rate: 0, next: 0,
        }
    }

    pub fn speed(&self) -> u64 {
        self.speeds[0].1
    }

    /// So much fits on the way, times a part of 256.
    fn fits(&self, part: u64) -> u32 {
        if self.shortest == u64::MAX || self.speed() == 0 {
            return FIRST;
        }
        let whole = self.speed() as u128 * self.shortest as u128 / SECOND as u128;
        (whole * part as u128 / 256).min(1 << 30) as u32
    }

    /// Keeps the highest of the last rounds, and what comes after it when that one is too old.
    fn faster(&mut self, speed: u64) {
        let (now, s) = ((self.busy, speed), &mut self.speeds);
        if speed >= s[0].1 || self.busy.wrapping_sub(s[2].0) > ROUNDS {
            *s = [now; 3];
            return;
        }
        if speed >= s[1].1 {
            (s[1], s[2]) = (now, now);
        } else if speed >= s[2].1 {
            s[2] = now;
        }
        let old = self.busy.wrapping_sub(s[0].0);
        if old > ROUNDS {
            *s = [s[1], s[2], now];
            if self.busy.wrapping_sub(s[0].0) > ROUNDS {
                *s = [s[1], s[2], now];
            }
        } else if s[1].0 == s[0].0 && old > ROUNDS / 4 {
            (s[1], s[2]) = (now, now);
        } else if s[2].0 == s[1].0 && old > ROUNDS / 2 {
            s[2] = now;
        }
    }

    pub fn heard(&mut self, now: u64, s: &Sample, packet: u32) {
        let new_round = s.before >= self.round_ends && s.arrived > 0;
        if new_round {
            self.round = self.round.wrapping_add(1);
            self.round_ends = s.total;
            self.busy = self.busy.wrapping_add(!s.idle as u32);
        }
        if s.speed > 0 && (!s.idle || s.speed >= self.speed()) {
            self.faster(s.speed);
        }
        if new_round && !self.filled && !s.idle {
            if self.speed() >= self.full.0 + self.full.0 / 4 {
                self.full = (self.speed(), 0);
            } else {
                self.full.1 += 1;
                self.filled = self.full.1 >= 3;
            }
        }
        // Half as long again as all that may be on the way would take, even one behind the other: waiting for the old time to
        // wear off would starve us.
        if let Some(back) = s.back.filter(|_| !s.idle && self.filled && self.speed() > 0) {
            let ours = self.most as u64 * SECOND / self.speed();
            self.longer = if back > ours + ours / 2 { (self.longer.0, self.longer.1.min(back)) } else { (0, u64::MAX) };
        }
        if new_round && self.longer.1 != u64::MAX {
            self.longer.0 += 1;
            if self.longer.0 >= LONGER {
                (self.shortest, self.shortest_at, self.longer) = (self.longer.1, now, (0, u64::MAX));
            }
        }
        let old = self.shortest != u64::MAX && now > self.shortest_at + LASTS;
        if let Some(back) = s.back
            && (back <= self.shortest || old)
        {
            (self.shortest, self.shortest_at) = (back.max(1000), now);
        }
        match self.step {
            Step::Hurry if self.filled => self.step = Step::Drain,
            Step::Drain if s.flying <= self.fits(256).max(4 * packet) => self.go_on(now),
            Step::Go => {
                let (part, long) = (TRY[self.phase], now - self.phase_at > self.shortest);
                if match part {
                    256 => long,
                    257.. => long && (s.lost || s.was_flying >= self.fits(part)),
                    _ => long || s.was_flying <= self.fits(256),
                } {
                    (self.phase, self.phase_at) = ((self.phase + 1) % TRY.len(), now);
                }
            }
            _ => {}
        }
        if old && self.step != Step::Rest && s.flying > self.fits(128) {
            (self.step, self.rests) = (Step::Rest, 0);
            self.kept = self.kept.max(self.most);
        }
        let least = 4 * packet;
        if self.step == Step::Rest {
            if self.rests == 0 && s.flying <= self.fits(128).max(least) {
                self.rests = now + REST.max(self.shortest);
            } else if self.rests != 0 && now >= self.rests {
                self.shortest_at = now;
                self.most = self.most.max(core::mem::take(&mut self.kept));
                if self.filled { self.go_on(now) } else { self.step = Step::Hurry }
            }
        }
        self.limit(s, least, packet);
        let part = match self.step {
            Step::Hurry => HURRY,
            Step::Drain => DRAIN,
            Step::Go => TRY[self.phase],
            Step::Rest => 256,
        };
        let speed = match self.speed() {
            0 if self.shortest == u64::MAX => 0,
            0 => FIRST as u64 * SECOND / self.shortest,
            s => s,
        };
        let rate = speed * part / 256;
        if self.filled || rate > self.rate {
            self.rate = rate;
        }
    }

    fn go_on(&mut self, now: u64) {
        // Not all connections try for more at the same moment.
        (self.step, self.phase, self.phase_at) = (Step::Go, 2 + (now / 1000 % 6) as usize, now);
    }

    /// How much may be on its way.
    fn limit(&mut self, s: &Sample, least: u32, packet: u32) {
        if let Some(round) = self.mends {
            // What arrives is replaced and no more, until what was on its way at the loss is accounted for.
            self.most = self.most.max(s.flying + s.arrived.max(packet));
            if self.round == round {
                return;
            }
            self.mends = None;
            self.most = self.most.max(core::mem::take(&mut self.kept));
        }
        // Three times what a millisecond takes, more than twice what fits: answers come together, and late.
        let part = if self.step == Step::Hurry { HURRY } else { 512 };
        let goal = self.fits(part).saturating_add(3 * ((self.rate / 1000) as u32).clamp(packet, 64 << 10));
        if self.filled {
            self.most = self.most.saturating_add(s.arrived).min(goal);
        } else if self.most < goal || s.total < FIRST as u64 {
            self.most = self.most.saturating_add(s.arrived);
        }
        self.most = self.most.max(least);
        if self.step == Step::Rest {
            self.most = self.most.min(self.fits(128).max(least));
        }
    }

    /// Some were lost, for the first time since all was well.
    pub fn lost(&mut self, flying: u32, packet: u32) {
        if self.mends.is_none() {
            self.kept = self.kept.max(self.most);
            self.mends = Some(self.round);
            self.most = flying.max(4 * packet);
        }
    }

    /// Nothing was heard for so long that all on its way counts as lost.
    pub fn silent(&mut self, packet: u32) {
        self.kept = self.kept.max(self.most);
        self.mends = Some(self.round);
        self.most = packet;
        self.full = (0, 0);
    }

    /// So much goes at once, or a clock would be needed for every packet: what a thousandth of a second takes.
    fn burst(&self, packet: u32) -> u32 {
        ((self.rate / 1000) as u32).clamp(2 * packet, 64 << 10)
    }

    /// When the next may go.
    pub fn sent(&mut self, now: u64, bytes: u32) {
        if self.rate > 0 {
            self.next = self.next.max(now) + bytes as u64 * SECOND / self.rate;
        }
    }

    pub fn may(&self, now: u64, packet: u32) -> bool {
        self.rate == 0 || self.next <= now + self.ahead(packet)
    }

    fn ahead(&self, packet: u32) -> u64 {
        self.burst(packet) as u64 * SECOND / self.rate.max(1)
    }

    /// When more may go, if it may not now.
    pub fn at(&self, packet: u32) -> u64 {
        // Half a burst together, so that not each packet has a visit of its own.
        self.next.saturating_sub(self.ahead(packet) / 2)
    }

    /// It begins to send again after it had nothing to say.
    pub fn wakes(&mut self, now: u64) {
        self.next = self.next.max(now);
        if self.step == Step::Go {
            self.rate = self.speed();
        }
    }
}
