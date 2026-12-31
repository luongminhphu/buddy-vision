//! The serial port of the stick: raw, ours alone, with the flow control its firmware was built for.

use std::fs::{File, OpenOptions};
use std::io::{self, Read, Write};
use std::os::fd::{AsRawFd, RawFd};
use std::os::unix::fs::OpenOptionsExt;

pub struct Port(File);

fn check(result: libc::c_int) -> io::Result<()> {
    if result < 0 { Err(io::Error::last_os_error()) } else { Ok(()) }
}

/// Waits until one of them can be read, or the time is over.
pub fn wait(fds: &[RawFd], ms: i32) -> Vec<bool> {
    let mut list: Vec<libc::pollfd> = fds.iter().map(|&fd| libc::pollfd { fd, events: libc::POLLIN, revents: 0 }).collect();
    unsafe { libc::poll(list.as_mut_ptr(), list.len() as _, ms) };
    list.iter().map(|p| p.revents != 0).collect()
}

impl Port {
    pub fn open(path: &str, baud: u32, hardware_flow: bool) -> io::Result<Port> {
        let speed = match baud {
            57600 => libc::B57600,
            115200 => libc::B115200,
            230400 => libc::B230400,
            460800 => libc::B460800,
            921600 => libc::B921600,
            _ => return Err(io::Error::other("this speed is not supported")),
        };
        let file = OpenOptions::new().read(true).write(true).custom_flags(libc::O_NOCTTY | libc::O_NONBLOCK).open(path)?;
        let fd = file.as_raw_fd();
        unsafe {
            if libc::flock(fd, libc::LOCK_EX | libc::LOCK_NB) != 0 {
                return Err(io::Error::other("another program is using the stick"));
            }
            check(libc::ioctl(fd, libc::TIOCEXCL as _))?;
            let mut t: libc::termios = std::mem::zeroed();
            check(libc::tcgetattr(fd, &mut t))?;
            libc::cfmakeraw(&mut t);
            t.c_cflag |= libc::CLOCAL | libc::CREAD;
            // HUPCL off: closing must not toggle the lines that put some sticks into their bootloader
            t.c_cflag &= !(libc::HUPCL | libc::CSTOPB | libc::CRTSCTS);
            t.c_iflag &= !(libc::IXON | libc::IXOFF | libc::IXANY);
            if hardware_flow {
                t.c_cflag |= libc::CRTSCTS;
            } else {
                t.c_iflag |= libc::IXON | libc::IXOFF;
            }
            check(libc::cfsetispeed(&mut t, speed))?;
            check(libc::cfsetospeed(&mut t, speed))?;
            check(libc::tcsetattr(fd, libc::TCSANOW, &t))?;
            check(libc::tcflush(fd, libc::TCIOFLUSH))?;
        }
        Ok(Port(file))
    }

    pub fn fd(&self) -> RawFd {
        self.0.as_raw_fd()
    }

    /// What has arrived; 0 when nothing has. An error means that the stick is gone.
    pub fn read(&mut self, buffer: &mut [u8]) -> io::Result<usize> {
        match self.0.read(buffer) {
            Ok(0) => Err(io::Error::other("the port was closed")),
            Ok(n) => Ok(n),
            Err(e) if e.kind() == io::ErrorKind::WouldBlock => Ok(0),
            Err(e) => Err(e),
        }
    }

    pub fn write_all(&mut self, mut data: &[u8]) -> io::Result<()> {
        let mut patience = 40;
        while !data.is_empty() {
            match self.0.write(data) {
                Ok(n) => data = &data[n..],
                Err(e) if e.kind() == io::ErrorKind::WouldBlock && patience > 0 => {
                    patience -= 1;
                    // an XOFF made up by noise, with no XON to follow, would hold our output for ever
                    if patience % 10 == 0 {
                        // Linux resumes only what was stopped by TCOOFF, so stop first
                        unsafe { libc::tcflow(self.fd(), libc::TCOOFF) };
                        unsafe { libc::tcflow(self.fd(), libc::TCOON) };
                    }
                    let mut p = libc::pollfd { fd: self.fd(), events: libc::POLLOUT, revents: 0 };
                    unsafe { libc::poll(&mut p, 1, 50) };
                }
                Err(e) => return Err(e),
            }
        }
        Ok(())
    }
}
