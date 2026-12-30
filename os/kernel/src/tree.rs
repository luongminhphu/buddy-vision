//! The device tree: how the machine describes itself. This is the one place that differs from board to board: everything
//! else asks the Machine for an address. It touches nothing but the bytes it is given, so it is tried on any computer
//! with the trees of real boards (os/try/boards).
use core::ops::Range;

/// How the machine's own software is asked to switch off, start again, or start a processor.
#[derive(Clone, Copy, PartialEq, Debug)]
pub enum Ask {
    Nobody,
    Hvc,
    Smc,
}

#[derive(Clone, Copy, PartialEq, Debug)]
pub enum Port {
    Pl011(usize),
    Mini(usize), // the small one of a Raspberry Pi 4
}

#[derive(Clone, Copy, PartialEq, Debug)]
pub struct Cpu {
    pub number: usize, // as the machine counts
    pub waits_at: Option<usize>, // it looks there for the address where it shall go on; else the machine's software starts it
}

/// The controller of the slot for the memory card (or of the memory that is soldered in its place).
#[derive(Clone, PartialEq, Debug)]
pub struct Card {
    pub at: usize,
    pub more: Option<usize>, // registers of a Raspberry Pi 5's own
    pub line: usize,         // its interrupt, as the controller counts
    pub clock: Option<usize>, // in Hz, when the tree says it
    pub reach: Range<usize>, // the memory it can read and write by itself
    pub shift: usize,        // it finds that memory at an address larger by this
}

/// The network card of a Raspberry Pi 4.
#[derive(Clone, PartialEq, Debug)]
pub struct Cable {
    pub at: usize,
    pub line: usize,
    pub me: [u8; 6], // its address, when the tree says it
}

/// The controller of the PCI Express slot of a Raspberry Pi 5 or a Compute Module 4. On a Pi 4 it is for the USB chip.
#[derive(Clone, PartialEq, Debug)]
pub struct Bridge {
    pub at: usize,
    pub line: usize,          // its interrupt for the calls of a card
    pub window: Range<usize>, // what it passes on to the card,
    pub there: usize,         // and where that begins to the card
    pub reach: Range<usize>,  // the memory that a card may be shown
    pub speed: u32,           // which generation of the standard, 0 when the tree does not say
    pub lanes: u32,           // how many it has, 0 when that is what the controller says
    pub five: Option<Five>,
}

/// What it takes more on a Raspberry Pi 5.
#[derive(Clone, PartialEq, Debug)]
pub struct Five {
    pub reset: (usize, u32), // where this bit switches the controller off; 4 bytes on it switches it on
    pub settle: usize,       // where the lines of all slots are measured
}

/// A card in the PCI Express slot that a program may drive.
#[derive(Clone, PartialEq, Debug)]
pub struct Slot {
    pub settings: usize, // where the kernel sees them
    pub line: usize,          // the interrupt that it causes when it writes
    pub bell: (usize, usize), // where, and what
    pub reach: Range<usize>,  // the memory it can read and write by itself
    pub shift: usize,         // it finds that memory at an address larger by this
    pub together: bool,       // it sees what is in the caches
    pub rung: Option<usize>,  // the interrupt lasts until a 1 is written there; else each one counts by itself
}

/// A list of a few things, as there is no memory to give yet.
#[derive(Clone, Debug)]
pub struct Few<T, const N: usize>([Option<T>; N]);

impl<T, const N: usize> Few<T, N> {
    pub const fn new() -> Self {
        Few([const { None }; N])
    }

    pub fn push(&mut self, x: T) {
        *self.0.iter_mut().find(|e| e.is_none()).expect("the machine has too many parts") = Some(x);
    }

    pub fn pop(&mut self) -> Option<T> {
        self.0.iter_mut().rev().find(|e| e.is_some())?.take()
    }

    pub fn iter(&self) -> impl Iterator<Item = &T> {
        self.0.iter().flatten()
    }

    pub fn iter_mut(&mut self) -> impl Iterator<Item = &mut T> {
        self.0.iter_mut().flatten()
    }
}

/// Addresses are physical.
#[derive(Debug)]
pub struct Machine {
    pub memory: Few<Range<usize>, 16>,
    pub reserved: Few<Range<usize>, 32>, // in use by the machine's software
    pub hidden: Few<Range<usize>, 32>,   // may not even be mapped
    pub files: Range<usize>,
    pub tree: Range<usize>,
    pub command: &'static str,
    pub seed: &'static [u8],
    pub port: Option<Port>,
    pub interrupts: [usize; 2], // the controller's shared part and each processor's own (GIC version 2)
    pub clock: Option<usize>,   // PL031
    pub watchdog: Option<usize>, // of a Raspberry Pi
    pub random: Option<usize>, // its source of random numbers
    pub card: Option<Card>,
    pub net: Option<Cable>,
    pub bridge: Option<Bridge>,
    pub south: Option<(Bridge, [u8; 6])>, // of a Raspberry Pi 5: the way to the chip with the network, and that one's address
    pub heat: Option<Heat>,
    pub fan: bool, // the chip with the network drives one
    pub slot: Option<Slot>, // what is different about it in an emulator
    pub ask: Ask,
    pub cpus: Few<Cpu, 16>,
}

fn number(at: &[u8]) -> usize {
    at.iter().fold(0, |n, &b| n << 8 | b as usize)
}

fn text(b: &[u8]) -> &[u8] {
    b.split(|&c| c == 0).next().unwrap()
}

#[derive(Clone, Copy)]
struct Node<'a> {
    name: &'a [u8],
    values: &'a [u8], // from its first value to the end of the tree
    names: &'a [u8],
}

const START: usize = 1;
const END: usize = 2;
const VALUE: usize = 3;
const NOTHING: usize = 4;

impl<'a> Node<'a> {
    fn each(&self) -> impl Iterator<Item = (&'a [u8], &'a [u8])> + use<'a> {
        let (values, names) = (self.values, self.names);
        let mut i = 0;
        core::iter::from_fn(move || {
            while number(&values[i..i + 4]) == NOTHING {
                i += 4;
            }
            if number(&values[i..i + 4]) != VALUE {
                return None;
            }
            let size = number(&values[i + 4..i + 8]);
            let value = &values[i + 12..i + 12 + size];
            let name = text(&names[number(&values[i + 8..i + 12])..]);
            i = (i + 12 + size + 3) & !3;
            Some((name, value))
        })
    }

    fn get(&self, name: &str) -> Option<&'a [u8]> {
        self.each().find(|v| v.0 == name.as_bytes()).map(|v| v.1)
    }

    fn cells(&self, name: &str, default: usize) -> usize {
        self.get(name).map_or(default, number) * 4
    }

    fn is(&self, what: &str) -> bool {
        self.get("compatible").is_some_and(|c| c.split(|&c| c == 0).any(|c| c == what.as_bytes()))
    }

    fn works(&self) -> bool {
        self.get("status").is_none_or(|s| matches!(text(s), b"okay" | b"ok"))
    }
}

/// An interrupt of a device, as the controller counts.
fn line(node: &Node, which: usize) -> Option<usize> {
    let i = node.get("interrupts")?.chunks_exact(12).nth(which)?;
    Some(32 * (number(&i[..4]) == 0) as usize + number(&i[4..8]))
}

/// Of a network card, which the machine's software writes there. Zeros when it did not.
fn address(node: &Node) -> [u8; 6] {
    ["mac-address", "local-mac-address"].into_iter().find_map(|n| node.get(n)?.try_into().ok()).unwrap_or([0; 6])
}

/// Goes through all nodes. Each is shown at the end of the way that leads to it from the root.
fn walk<'a>(all: &'a [u8], mut f: impl FnMut(&[Node<'a>])) {
    let field = |i: usize| number(&all[i * 4..i * 4 + 4]);
    let (nodes, names) = (&all[field(2)..], &all[field(3)..]);
    let mut way = [Node { name: &[], values: &[], names }; 16];
    let (mut depth, mut i) = (0, 0);
    loop {
        let token = number(&nodes[i..i + 4]);
        i += 4;
        match token {
            START => {
                let name = text(&nodes[i..]);
                i = (i + name.len() + 4) & !3;
                way[depth] = Node { name, values: &nodes[i..], names };
                depth += 1;
                f(&way[..depth]);
            }
            END => depth -= 1,
            VALUE => i = (i + 8 + number(&nodes[i..i + 4]) + 3) & !3,
            NOTHING => {}
            _ => return,
        }
    }
}

/// Where the processor sees what has this address on the last of these buses. A bus may show its devices at other
/// addresses than the processor does; what it does not show is left out.
fn seen(buses: &[Node], mut at: usize) -> Option<usize> {
    for i in (1..buses.len()).rev() {
        let ranges = buses[i].get("ranges")?;
        if ranges.is_empty() {
            continue;
        }
        let (here, there) = (buses[i].cells("#address-cells", 2), buses[i - 1].cells("#address-cells", 2));
        let room = buses[i].cells("#size-cells", 1);
        at = ranges.chunks_exact(here + there + room).find_map(|r| {
            let within = at.checked_sub(number(&r[..here]))?;
            (within < number(&r[here + there..])).then(|| number(&r[here..here + there]) + within)
        })?;
    }
    Some(at)
}

/// Which of the machine's resets is the one of this node, the last that it names.
fn which(node: &Node) -> usize {
    node.get("resets").and_then(|r| r.chunks_exact(4).last()).map_or(0, number)
}

/// The slot for cards. Of its own addresses it says what kind they are, in 4 bytes before each.
fn bridge(way: &[Node], five: bool) -> Option<Bridge> {
    let (node, above) = way.split_last().unwrap();
    let cells = above.last()?.cells("#address-cells", 2);
    let parts = |name| node.get(name).unwrap_or(&[]).chunks_exact(20 + cells);
    let plain = |r: &&[u8]| number(&r[..4]) >> 24 & 3 == 2 && number(&r[4..12]) < 1 << 32;
    let window = parts("ranges").find(plain)?;
    let (from, size) = (seen(above, number(&window[12..12 + cells]))?, number(&window[12 + cells..]));
    // The chip with the network also finds itself there. Memory is what may be read ahead.
    let memory = parts("dma-ranges").find(|r| number(&r[..4]) >> 30 & 1 == 1).or(parts("dma-ranges").next())?;
    let reach = number(&memory[12..12 + cells]);
    Some(Bridge {
        at: places(way).next()?.start,
        line: line(node, 1)?,
        window: from..from + size,
        there: number(&window[4..12]),
        reach: reach..reach + number(&memory[12 + cells..]),
        speed: node.get("max-link-speed").map_or(0, number) as u32,
        lanes: node.get("num-lanes").map_or(0, number) as u32,
        five: five.then_some(Five { reset: (which(node), 0), settle: 0 }), // see the end of read()
    })
}

/// The pieces of the address space that belong to the last node of a way, as the processor sees them.
fn places<'a>(way: &'a [Node<'a>]) -> impl Iterator<Item = Range<usize>> + 'a {
    let (node, above) = way.split_last().unwrap();
    let (a, s) = above.last().map_or((8, 4), |p| (p.cells("#address-cells", 2), p.cells("#size-cells", 1)));
    let reg = node.get("reg").unwrap_or(&[]);
    reg.chunks_exact((a + s).max(1)).filter_map(move |r| {
        let (at, size) = (seen(above, number(&r[..a]))?, number(&r[a..]));
        (size > 0).then(|| at..at.saturating_add(size))
    })
}

/// Where a chip measures how hot its processors are, and what its number means, in thousandths of a degree.
#[derive(Clone, Copy, PartialEq, Debug)]
pub struct Heat {
    pub at: usize,
    pub step: i32, // for each one that it counts
    pub zero: i32,
}

impl Heat {
    /// How hot it is, by what is read at that place; if it knows, and that can be.
    pub fn degrees(&self, said: u32) -> Option<i32> {
        let heat = self.step.checked_mul((said & 0x3ff) as i32)?.checked_add(self.zero)?;
        (said & (1 << 16 | 1 << 10) != 0 && (-40_000..130_000).contains(&heat)).then_some(heat)
    }
}

/// Reads a tree that lies at a physical address. A machine that describes itself wrongly cannot start, so this may panic.
pub fn read(all: &'static [u8], at: usize) -> Machine {
    let mut m = Machine {
        memory: Few::new(),
        reserved: Few::new(),
        hidden: Few::new(),
        files: 0..0,
        tree: at..at + all.len(),
        command: "",
        seed: &[],
        port: None,
        interrupts: [0; 2],
        clock: None,
        watchdog: None,
        random: None,
        card: None,
        net: None,
        bridge: None,
        south: None,
        heat: None,
        fan: false,
        slot: None,
        ask: Ask::Nobody,
        cpus: Few::new(),
    };
    for r in all[number(&all[16..20])..].chunks_exact(16) {
        match (number(&r[..8]), number(&r[8..])) {
            (0, 0) => break,
            (from, size) => m.reserved.push(from..from + size),
        }
    }
    // Where the words go is said in two steps: which port, by a path or by another name; and what that name stands for.
    let mut port: &'static [u8] = &[];
    let mut other_names = None;
    walk(all, |way| {
        let node = way[way.len() - 1];
        match (way.len(), node.name) {
            (2, b"chosen") => {
                for (name, value) in node.each() {
                    match name {
                        b"linux,initrd-start" => m.files.start = number(value),
                        b"linux,initrd-end" => m.files.end = number(value),
                        b"bootargs" => m.command = core::str::from_utf8(text(value)).unwrap_or(""),
                        b"rng-seed" => m.seed = value,
                        b"stdout-path" => port = text(value),
                        _ => {}
                    }
                }
            }
            (2, b"aliases") => other_names = Some(node),
            _ => {}
        }
    });
    port = port.split(|&c| c == b':').next().unwrap(); // after it comes the speed, which is set already
    if !port.starts_with(b"/") {
        port = other_names.and_then(|n| n.each().find(|v| v.0 == port)).map_or(&[], |v| text(v.1));
    }
    let (mut reset, mut settle, mut measures, mut heat) = (None, None, None, None);
    walk(all, |way| {
        let (node, above) = way.split_last().unwrap();
        // The slot of a Pi 5 is switched off in its tree until somebody writes a line in a file, for which nobody shall
        // have to ask. Of the other two one is for the chip with the network, and one for nobody.
        if node.is("brcm,bcm2712-pcie") && node.name == b"pcie@1000110000" {
            m.bridge = bridge(way, true);
        }
        if !node.works() {
            return;
        }
        if above.len() == 1 && node.get("device_type") == Some(b"memory\0") {
            places(way).for_each(|r| m.memory.push(r));
        }
        if above.len() == 2 && above[1].name == b"reserved-memory" {
            let list = if node.get("no-map").is_some() { &mut m.hidden } else { &mut m.reserved };
            places(way).for_each(|r| list.push(r));
        }
        if above.len() == 2 && above[1].name == b"cpus" && node.get("device_type") == Some(b"cpu\0") {
            let method = node.get("enable-method").or(above[1].get("enable-method")).map_or(&b""[..], text);
            let waits_at = if method == b"spin-table" { node.get("cpu-release-addr").map(number) } else { None };
            m.cpus.push(Cpu { number: node.get("reg").map_or(0, number), waits_at });
        }
        if above.len() == 1 && node.name.starts_with(b"psci") {
            m.ask = match node.get("method").map_or(&b""[..], text) {
                b"hvc" => Ask::Hvc,
                b"smc" => Ask::Smc,
                _ => Ask::Nobody,
            };
        }
        // Whether a fan is there does not matter: the pin is for nothing else, and nobody shall have to say so in a file.
        m.fan |= node.get("gpio-line-names").is_some_and(|n| n.split(|&c| c == 0).any(|n| n == b"FAN_PWM"));
        if above.len() == 2 && above[1].name == b"thermal-zones" && heat.is_none() {
            // No Raspberry Pi has two of these.
            heat = node.get("coefficients").filter(|c| c.len() == 8).map(|c| (number(&c[..4]) as i32, number(&c[4..]) as i32));
        }
        if node.is("brcm,bcm2711-thermal") && above[above.len() - 1].works() {
            measures = places(above).next().map(|r| r.start); // it is a part of another
        }
        let Some(_) = node.get("reg") else { return };
        let first = || places(way).next().map(|r| r.start);
        if node.is("arm,gic-400") || node.is("arm,cortex-a15-gic") {
            let mut p = places(way).map(|r| r.start);
            if let (Some(shared), Some(own)) = (p.next(), p.next()) {
                m.interrupts = [shared, own];
            }
        } else if node.is("arm,pl031") {
            m.clock = first();
        } else if node.is("brcm,bcm2711-pcie") {
            m.bridge = bridge(way, false);
        } else if node.name.starts_with(b"usb@") && above.iter().any(|n| n.is("brcm,bcm2711-pcie")) {
            m.bridge = None; // no slot, but the USB chip of a Pi 4 or 400, which nobody shall switch off
        } else if node.is("brcm,brcmstb-reset") {
            reset = first();
        } else if node.is("brcm,bcm7216-pcie-sata-rescal") {
            settle = first();
        } else if node.is("brcm,bcm2835-pm-wdt") {
            m.watchdog = first();
        } else if node.is("brcm,bcm2711-rng200") {
            m.random = first();
        } else if node.is("brcm,bcm2711-genet-v5") {
            if let (Some(at), Some(line)) = (first(), line(node, 0)) {
                m.net = Some(Cable { at, line, me: address(node) });
            }
        } else if node.is("raspberrypi,rp1-gem") && let Some(i) = way.iter().position(|n| n.is("brcm,bcm2712-pcie")) {
            m.south = bridge(&way[..=i], true).map(|b| (b, address(node)));
        } else if m.card.is_none() && (node.is("brcm,bcm2711-emmc2") || node.is("brcm,bcm2712-sdhci")) {
            // The first one: the other of a Raspberry Pi 5 is for its radio.
            let mut p = places(way).map(|r| r.start);
            let (at, more) = (p.next(), p.next());
            let line = line(node, 0);
            let bus = &above[above.len() - 1];
            let cells = [bus.cells("#address-cells", 2), above[above.len() - 2].cells("#address-cells", 2), bus.cells("#size-cells", 1)];
            let (mut reach, mut shift) = (0..1 << 32, 0);
            if let Some(r) = bus.get("dma-ranges").filter(|r| r.len() >= cells.iter().sum()) {
                let (there, here) = (number(&r[..cells[0]]), number(&r[cells[0]..cells[0] + cells[1]]));
                shift = there.wrapping_sub(here);
                // It counts with 32 bits.
                let size = number(&r[cells[0] + cells[1]..cells.iter().sum()]).min((1usize << 32).saturating_sub(there));
                reach = here..here + size;
            }
            if let (Some(at), Some(line)) = (at, line) {
                m.card = Some(Card { at, more, line, clock: node.get("clocks").map(number), reach, shift });
            }
        } else if !port.is_empty() && port.split(|&c| c == b'/').eq(way.iter().map(|n| n.name)) {
            m.port = match first() {
                Some(at) if node.is("arm,pl011") => Some(Port::Pl011(at)),
                Some(at) if node.is("brcm,bcm2835-aux-uart") => Some(Port::Mini(at)),
                _ => None,
            };
        }
    });
    let ready = |b: &mut Bridge| {
        let Some(five) = &mut b.five else { return true };
        let (Some(reset), Some(settle)) = (reset, settle) else { return false };
        // 32 to a bank, and each bank has six registers.
        let which = five.reset.0;
        *five = Five { reset: (reset + which / 32 * 24, 1 << (which % 32)), settle };
        true
    };
    m.bridge = m.bridge.take_if(|b| ready(b));
    m.south = m.south.take_if(|s| ready(&mut s.0));
    m.heat = measures.zip(heat).map(|(at, (step, zero))| Heat { at: at + 0x200, step, zero });
    // The clock is another node. Only one that never changes says how fast it is.
    if let Some(card) = &mut m.card {
        let which = card.clock.take();
        walk(all, |way| {
            let node = way[way.len() - 1];
            if which.is_some() && node.is("fixed-clock") && node.get("phandle").map(number) == which {
                card.clock = node.get("clock-frequency").map(number);
            }
        });
    }
    m
}
