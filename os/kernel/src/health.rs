//! How the machine is doing: its processors, its memory, how long it runs and how hot it is. It says so in the files
//! where Linux has it, with those of Linux's words that somebody reads (server/spoke/health.go).
//! shortcut: what a file says is from when it was opened; who holds one open and reads it again hears the same
use crate::program::Cell;
use crate::things::Words;
use crate::tree::{Heat, Machine};
use crate::turns::All;
use crate::{KOFF, memory, since_start};
use core::fmt::Write;

const PROCESSORS: &[u8] = b"proc/stat";
const MEMORY: &[u8] = b"proc/meminfo";
const TIME: &[u8] = b"proc/uptime";
const HEAT: &[u8] = b"sys/class/thermal/thermal_zone0/temp";
const FAILED: isize = -5;

static WHOLE: Cell<usize> = Cell::new(0);
static BEGAN: Cell<u64> = Cell::new(0); // the clock runs since the power came, and nobody rested before the kernel was there
static SENSOR: Cell<Option<Heat>> = Cell::new(None);

pub fn start(m: &Machine, whole: usize) {
    (*WHOLE.get(), *SENSOR.get(), *BEGAN.get()) = (whole, m.heat, since_start());
    m.heat.inspect(|h| _ = memory::device(h.at & !0xfff, 4096));
}

pub fn is_file(path: &[u8]) -> bool {
    [PROCESSORS, MEMORY, TIME].contains(&path) || path == HEAT && SENSOR.get().is_some()
}

pub fn write_file(path: &[u8], to: &mut Words, all: &All) -> Result<(), isize> {
    let now = since_start();
    let (rested, ran) = (all.rested(now), now - *BEGAN.get());
    let count = rested.clone().count() as u64;
    // Whatever is longer than the page is cut off, and nothing here is.
    let _ = match path {
        PROCESSORS => {
            // For the programs, for those that stand back, in the kernel, and nothing to do; then waiting for the card,
            // interrupts, and what other machines or guests took. In hundredths of a second.
            // shortcut: all work counts as the programs' own; tell the kernel's apart once somebody looks at it
            let mut line = |who: Option<usize>, rested: u64, of: u64| {
                let _ = match who {
                    Some(i) => write!(to, "cpu{i}"),
                    None => write!(to, "cpu "),
                };
                // Each is rounded by itself, so that neither ever goes back.
                writeln!(to, " {} 0 0 {} 0 0 0 0 0 0", of.saturating_sub(rested) / 10_000_000, rested / 10_000_000)
            };
            let _ = line(None, rested.clone().sum(), ran * count);
            for (i, rested) in rested.enumerate() {
                let _ = line(Some(i), rested, ran);
            }
            Ok(())
        }
        MEMORY => {
            let left = memory::left() >> 10; // what the kernel holds for files is its own for good: nobody gets it back
            writeln!(to, "MemTotal: {:>15} kB\nMemFree: {left:>16} kB\nMemAvailable: {left:>11} kB", *WHOLE.get() >> 10)
        }
        TIME => {
            let [ran, rested] = [ran, rested.sum()].map(|ns| (ns / 1_000_000_000, ns / 10_000_000 % 100));
            writeln!(to, "{}.{:02} {}.{:02}", ran.0, ran.1, rested.0, rested.1)
        }
        _ => {
            let h = SENSOR.get().ok_or(FAILED)?;
            writeln!(to, "{}", h.degrees(unsafe { ((h.at + KOFF) as *const u32).read_volatile() }).ok_or(FAILED)?)
        }
    };
    Ok(())
}
