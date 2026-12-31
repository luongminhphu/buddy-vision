//! What the driver keeps for itself once its port is open: the folder of its state file, and no way to reach the network,
//! run a program or look into another one. A fault in what reads the radio then stays in here.

use std::fs::File;
use std::io::Error;
use std::os::fd::AsRawFd;
use std::path::Path;

// uapi/linux/landlock.h: the file rights that each version of it knows
const RIGHTS: [u32; 5] = [13, 14, 15, 15, 16];
const WRITE_FILE: u64 = 1 << 1;
const READ_FILE: u64 = 1 << 2;
const READ_DIR: u64 = 1 << 3; // the folder is opened to be written to disk
const REMOVE_FILE: u64 = 1 << 5;
const MAKE_REG: u64 = 1 << 8;
const TRUNCATE: u64 = 1 << 14;
// from version 6: no abstract socket and no signal to anything outside
const SCOPED: u64 = 1 | 2;

#[repr(C)]
struct Ruleset {
    handled: u64,
    net: u64,
    scoped: u64,
}

#[repr(C, packed)]
struct PathBeneath {
    allowed: u64,
    parent: i32,
}

fn check(result: libc::c_long) -> std::io::Result<libc::c_long> {
    if result < 0 { Err(Error::last_os_error()) } else { Ok(result) }
}

/// No file but those in `folder`; what is open stays open.
fn files(folder: &Path) -> std::io::Result<()> {
    let version = check(unsafe { libc::syscall(libc::SYS_landlock_create_ruleset, std::ptr::null::<Ruleset>(), 0usize, 1u32) })?;
    let handled = (1u64 << RIGHTS[(version.clamp(1, 5) - 1) as usize]) - 1;
    let ruleset = Ruleset { handled, net: 0, scoped: SCOPED };
    // an older kernel takes only the part that it knows
    let size = if version >= 6 { size_of::<Ruleset>() } else { size_of::<u64>() };
    let set = check(unsafe { libc::syscall(libc::SYS_landlock_create_ruleset, &ruleset, size, 0u32) })? as i32;
    let folder = File::open(folder)?;
    let rule = PathBeneath { allowed: (WRITE_FILE | READ_FILE | READ_DIR | REMOVE_FILE | MAKE_REG | TRUNCATE) & handled, parent: folder.as_raw_fd() };
    let result = check(unsafe { libc::syscall(libc::SYS_landlock_add_rule, set, 1u32, &rule, 0u32) }).and_then(|_| check(unsafe { libc::syscall(libc::SYS_landlock_restrict_self, set, 0u32) }));
    unsafe { libc::close(set) };
    result.map(drop)
}

/// Refuses the calls that reach outside, or another process of the same user. io_uring could open a socket without the call
/// for it. abort() still ends the driver, by a fault where it may not signal itself.
#[cfg(any(target_arch = "x86_64", target_arch = "aarch64"))]
fn calls() -> std::io::Result<()> {
    // uapi/linux/audit.h
    const ARCH: u32 = if cfg!(target_arch = "x86_64") { 0xC000_003E } else { 0xC000_00B7 };
    #[rustfmt::skip]
    const DENIED: [libc::c_long; 21] = [
        libc::SYS_socket, libc::SYS_connect, libc::SYS_execve, libc::SYS_execveat, libc::SYS_io_uring_setup,
        libc::SYS_ptrace, libc::SYS_process_vm_readv, libc::SYS_process_vm_writev, libc::SYS_process_madvise, libc::SYS_process_mrelease, libc::SYS_kcmp,
        libc::SYS_kill, libc::SYS_tkill, libc::SYS_tgkill, libc::SYS_rt_sigqueueinfo, libc::SYS_rt_tgsigqueueinfo,
        libc::SYS_pidfd_open, libc::SYS_pidfd_getfd, libc::SYS_pidfd_send_signal, libc::SYS_move_pages, libc::SYS_migrate_pages,
    ];
    let step = |code: u32, k: u32, jt: u8, jf: u8| libc::sock_filter { code: code as u16, jt, jf, k };
    let load = |offset| step(libc::BPF_LD | libc::BPF_W | libc::BPF_ABS, offset, 0, 0);
    let ret = |what| step(libc::BPF_RET | libc::BPF_K, what, 0, 0);
    let jump = |how: u32, k, jt, jf| step(libc::BPF_JMP | how | libc::BPF_K, k, jt, jf);
    let n = DENIED.len() as u8;
    // the calls of another architecture have other numbers; on x86_64, those of x32 too
    let mut filter = vec![load(4), jump(libc::BPF_JEQ, ARCH, 1, 0), ret(libc::SECCOMP_RET_KILL_PROCESS), load(0), jump(libc::BPF_JGE, 0x4000_0000, n + 4, 0)];
    filter.extend(DENIED.iter().zip((1..=n).rev()).map(|(&call, left)| jump(libc::BPF_JEQ, call as u32, left + 3, 0)));
    // the limits of this process may be read, another's not touched: its first argument is 0 for this one
    filter.extend([jump(libc::BPF_JEQ, libc::SYS_prlimit64 as u32, 0, 2), load(16), jump(libc::BPF_JEQ, 0, 0, 1)]);
    filter.push(ret(libc::SECCOMP_RET_ALLOW));
    filter.push(ret(libc::SECCOMP_RET_ERRNO | libc::EPERM as u32));
    let program = libc::sock_fprog { len: filter.len() as u16, filter: filter.as_mut_ptr() };
    check(unsafe { libc::prctl(libc::PR_SET_SECCOMP, libc::SECCOMP_MODE_FILTER, &program) }.into()).map(drop)
}

#[cfg(not(any(target_arch = "x86_64", target_arch = "aarch64")))]
fn calls() -> std::io::Result<()> {
    Err(Error::other("not made for this processor"))
}

/// Locks this thread in, and what it starts. Where the kernel can't, one line says so and the driver runs on.
pub fn lock(folder: &Path) {
    let done = check(unsafe { libc::prctl(libc::PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) }.into()).map(drop);
    for (what, result) in [("files", done.and_then(|()| files(folder))), ("system calls", calls())] {
        if let Err(e) = result {
            eprintln!("bv-zigbee: this kernel does not limit its {what}: {e}");
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::ErrorKind;

    #[test]
    fn inside_only_the_folder_is_reached() {
        let folder = std::env::temp_dir().join(format!("bv-zigbee-lock-{}", std::process::id()));
        std::fs::create_dir_all(&folder).unwrap();
        // a thread of its own: there is no way back
        std::thread::spawn({
            let folder = folder.clone();
            move || {
                lock(&folder);
                let refused = |result: std::io::Result<()>| assert_eq!(result.map_err(|e| e.kind()), Err(ErrorKind::PermissionDenied));
                refused(std::net::UdpSocket::bind("127.0.0.1:0").map(drop));
                refused(std::os::unix::net::UnixStream::connect("/run/none").map(drop));
                refused(std::process::Command::new("/bin/true").status().map(drop));
                refused(File::open("/etc/passwd").map(drop));
                // no other process of this user is reached, such as the server
                let parent = std::os::unix::process::parent_id() as libc::pid_t;
                let call = |result: libc::c_long| check(result).map(drop);
                refused(call(unsafe { libc::kill(parent, 0) }.into()));
                refused(call(unsafe { libc::syscall(libc::SYS_tgkill, parent, parent, 0) }));
                refused(call(unsafe { libc::syscall(libc::SYS_pidfd_open, parent, 0) }));
                refused(call(unsafe { libc::syscall(libc::SYS_prlimit64, parent, libc::RLIMIT_NOFILE, 0usize, 0usize) }));
                refused(std::fs::write(folder.with_extension("outside"), b"x"));
                // what saving the state takes
                std::fs::write(folder.join("new"), b"x").unwrap();
                std::fs::rename(folder.join("new"), folder.join("state")).unwrap();
                assert_eq!(std::fs::read(folder.join("state")).unwrap(), b"x");
                File::open(&folder).unwrap().sync_all().unwrap();
                std::fs::write(folder.join("state"), b"y").unwrap();
                std::fs::remove_file(folder.join("state")).unwrap();
            }
        })
        .join()
        .unwrap();
        std::fs::remove_dir(&folder).unwrap();
    }
}
