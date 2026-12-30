//! The stand-in for the chip as a card in QEMU's machine: it speaks QEMU's own language for a card that another program
//! plays (vfio-user) over a socket. So the kernel, the driver and whatever goes wrong between them are tried together.
//!
//!   stand_in <socket> [<fault>@<picture>]...     each fault comes at that picture, and goes when the card is let go.
//!                                                It serves one machine after another until it is stopped.
//!   qemu ... -object memory-backend-memfd,id=m,size=2G,share=on -machine memory-backend=m \
//!            -device '{"driver":"vfio-user-pci","socket":{"type":"unix","path":"<socket>"}}'

use hailo::bench::answer;
use hailo::fake::{Bus, Fake, Fault};
use std::ffi::{c_int, c_long, c_void};
use std::fs::File;
use std::io::{Read, Write};
use std::os::fd::{AsRawFd, FromRawFd};
use std::os::unix::net::{UnixListener, UnixStream};

unsafe extern "C" {
    fn recvmsg(fd: c_int, to: *mut Message, how: c_int) -> isize;
    fn mmap(at: *mut c_void, size: usize, may: c_int, how: c_int, fd: c_int, from: c_long) -> *mut c_void;
    fn munmap(at: *mut c_void, size: usize) -> c_int;
}

#[repr(C)]
struct Message {
    name: usize,
    name_size: u32,
    parts: *mut [usize; 2],
    count: usize,
    more: *mut u8,
    more_size: usize,
    flags: c_int,
}

/// What the card sees of the machine.
#[derive(Default)]
struct Machine {
    memory: Vec<(u64, u64, *mut u8)>,
    ring: Option<File>,
    may: bool, // reach memory by itself
    stray: usize,
}

impl Machine {
    fn find(&mut self, at: u64, size: usize) -> Option<*mut u8> {
        let there = self.memory.iter().find(|m| at >= m.0 && at + size as u64 <= m.0 + m.1);
        // Safety: inside what is mapped.
        let there = there.map(|m| unsafe { m.2.add((at - m.0) as usize) });
        self.stray += (!self.may || there.is_none()) as usize;
        there.filter(|_| self.may)
    }
}

impl Bus for Machine {
    fn get(&mut self, at: u64, to: &mut [u8]) -> bool {
        // Safety: `find` says that all of it is there. The machine may write there meanwhile, as beside a real card.
        self.find(at, to.len()).map(|from| unsafe { from.copy_to(to.as_mut_ptr(), to.len()) }).is_some()
    }

    fn put(&mut self, at: u64, from: &[u8]) -> bool {
        // Safety: as above.
        self.find(at, from.len()).map(|to| unsafe { to.copy_from(from.as_ptr(), from.len()) }).is_some()
    }

    fn ring(&mut self) {
        if let Some(r) = &mut self.ring {
            r.write_all(&1u64.to_ne_bytes()).unwrap();
        }
    }
}

const SIZES: [u64; 9] = [0x4000, 0, 0x1000, 0, 0x4000, 0, 0, 0x1000, 0];

fn settings() -> Vec<u8> {
    let mut c = vec![0u8; 0x1000];
    let mut put = |at: usize, x: u32| c[at..at + 4].copy_from_slice(&x.to_le_bytes());
    put(0, 0x2864_1e60);
    put(4, 0x0010_0000); // it has a list of abilities
    put(8, 0x1200_0001); // it computes
    for at in [0x10, 0x18, 0x20] {
        put(at, 0xc); // a window of 64 bits
    }
    put(0x34, 0x50);
    put(0x50, 0x0080_7005); // calls by a message, with an address of 64 bits
    put(0x70, 0x0002_0010); // PCI Express
    put(0x78, 0x2010); // 512 bytes at once
    put(0x80, 1); // its side of the line may doze (L0s), which a real one does badly
    c
}

fn main() {
    let mut arguments = std::env::args().skip(1);
    let socket = arguments.next().expect("a socket");
    let faults: Vec<(usize, Fault)> = arguments
        .map(|a| {
            let (name, at) = a.split_once('@').expect("<fault>@<picture>");
            let all = [Fault::Gone, Fault::Hangs, Fault::HangsLate, Fault::Breaks, Fault::Hot, Fault::Warns, Fault::Mute, Fault::Stillborn, Fault::Closed, Fault::Refuses(33), Fault::Silent(33)];
            (at.parse().unwrap(), *all.iter().find(|f| format!("{f:?}").eq_ignore_ascii_case(name)).expect("a fault"))
        })
        .collect();
    let _ = std::fs::remove_file(&socket);
    for line in UnixListener::bind(&socket).unwrap().incoming() {
        serve(line.unwrap(), faults.clone());
    }
}

fn serve(mut line: UnixStream, mut faults: Vec<(usize, Fault)>) {
    let (mut fake, mut machine, mut settings) = (Fake::new(Box::new(answer)), Machine::default(), settings());
    while let Some((head, body, file)) = next(&mut line) {
        let command = u16::from_le_bytes([head[2], head[3]]);
        let word = |i: usize| u32::from_le_bytes(body[i * 4..i * 4 + 4].try_into().unwrap());
        let long = |i: usize| word(i) as u64 | (word(i + 1) as u64) << 32;
        let mut said = body.clone();
        match command {
            1 => said = [&body[..4], b"{\"capabilities\":{\"max_msg_fds\":8}}\0"].concat(),
            2 => {
                let f = file.expect("memory with a file");
                // Safety: a new place.
                let at = unsafe { mmap(std::ptr::null_mut(), long(6) as usize, 3, 1, f.as_raw_fd(), long(2) as c_long) };
                assert!(at as isize != -1);
                machine.memory.push((long(4), long(6), at.cast()));
            }
            3 => machine.memory.retain(|m| {
                let stays = m.0 < long(2) || m.0 + m.1 > long(2) + long(4);
                if !stays {
                    // Safety: nobody holds a pointer into it between two messages.
                    unsafe { munmap(m.2.cast(), m.1 as usize) };
                }
                stays
            }),
            4 => said = [16, 2 | 1, 9, 5].iter().flat_map(|w: &u32| w.to_le_bytes()).collect(),
            5 => {
                let size = SIZES[word(2) as usize];
                said = [32, if size > 0 { 3 } else { 0 }, word(2), 0, size as u32, 0, 0, 0].iter().flat_map(|w: &u32| w.to_le_bytes()).collect();
            }
            7 => said = [16, 1, word(2), (word(2) == 1) as u32].iter().flat_map(|w: &u32| w.to_le_bytes()).collect(),
            8 => {
                if word(2) == 1 {
                    machine.ring = file;
                }
            }
            9 => {
                let (at, region, count) = (long(0) as usize, word(2) as usize, word(3) as usize);
                said.truncate(16);
                if region == 7 {
                    said.extend(&settings[at..at + count]);
                } else {
                    assert!(at % 4 == 0 && count % 4 == 0, "a register read in parts");
                    (0..count / 4).for_each(|i| said.extend(fake.read(region, at + i * 4).to_le_bytes()));
                }
            }
            10 => {
                let (at, region, count) = (long(0) as usize, word(2) as usize, word(3) as usize);
                let data = &body[16..16 + count];
                if region == 7 {
                    settings[at..at + count].copy_from_slice(data);
                    let may = settings[4] & 4 != 0;
                    machine.stray += (may && settings[0x80] & 1 != 0) as usize;
                    if machine.may && !may {
                        fake.fault = Fault::None; // let go: it is well again
                    }
                    machine.may = may;
                } else {
                    for (i, w) in data.chunks_exact(4).enumerate() {
                        if let Some(k) = faults.iter().position(|f| f.0 <= fake.pictures + 1).filter(|_| fake.fault == Fault::None && region == 2) {
                            fake.fault = faults.remove(k).1;
                        }
                        fake.write(&mut machine, region, at + i * 4, u32::from_le_bytes(w.try_into().unwrap()));
                    }
                }
                said.truncate(16);
            }
            13 => {}
            _ => panic!("command {command}"),
        }
        if head[8] & 0x10 == 0 {
            let mut all = head.to_vec();
            all.extend(said);
            let size = all.len() as u32;
            all[4..8].copy_from_slice(&size.to_le_bytes());
            all[8] = 1;
            if line.write_all(&all).is_err() {
                break;
            }
        }
    }
    println!("stand-in: {} starts, {} pictures, {} strays, wrong: {:?}", fake.starts, fake.pictures, machine.stray, fake.wrong);
}

/// The next message, and the file that came with it.
fn next(line: &mut UnixStream) -> Option<([u8; 16], Vec<u8>, Option<File>)> {
    let mut head = [0u8; 16];
    let mut more = [0u64; 8];
    let mut part = [head.as_mut_ptr() as usize, 16];
    let mut m = Message { name: 0, name_size: 0, parts: &mut part, count: 1, more: more.as_mut_ptr().cast(), more_size: 64, flags: 0 };
    // Safety: everything that it names is above, and as large as it says.
    let n = unsafe { recvmsg(line.as_raw_fd(), &mut m, 0) };
    if n <= 0 {
        return None;
    }
    line.read_exact(&mut head[n as usize..]).ok()?;
    // Of what came beside it: its size, that it is a file, and the number.
    let file = (m.more_size >= 20 && more[1] == 1 | 1 << 32).then(|| unsafe { File::from_raw_fd(more[2] as c_int) });
    let mut body = vec![0; u32::from_le_bytes(head[4..8].try_into().unwrap()) as usize - 16];
    line.read_exact(&mut body).ok()?;
    Some((head, body, file))
}
