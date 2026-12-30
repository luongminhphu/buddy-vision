# Buddy OS

The system under Buddy Vision on a machine that does nothing else: a trimmed Linux, and above it only what is ours, in Rust. No
Docker, systemd, shell, SSH or package manager. What the app does not need is not there.

**It is not ready.** It starts, keeps a program going, recovers and updates itself on emulated machines with an ARM and with an Intel
chip. The app, the database and the video tools are not on it yet, and it has never run on a real machine. Docker stays the way to
install Buddy Vision.

## How it starts

1. The firmware. A Raspberry Pi's reads `config.txt`. A machine with UEFI starts [`loader`](loader/src/main.rs), which reads which
   system is next.
2. The kernel, from [`kernel/`](kernel): one source for all machines, with every option written down and the reason beside it.
3. [`init`](init/src), process 1. It lies in memory, wakes the watchdog, finds the disk, mounts the system and the data, keeps the
   network, the time and the programs going, and takes new systems in.

## The disk

| | |
|---|---|
| Partition 1, FAT | a folder `s<number>` for each system: `kernel`, `init`, `system` (all the rest, packed and read only) and what the firmware wants to know |
| Partition 2, ext4 | the data. The first start makes it as large as the disk |

`buddy/default` names the system that starts (on a Raspberry Pi: `config.txt`). `buddy/next` (`tryboot.txt`) names one that is
started once, on trial. It becomes the usual one only when the app says `keep`. After a crash, a hang, a power cut, or ten minutes
without that word the old one starts again.

## How the app speaks with it

At the socket `/run/buddy/init`, one line each time, answered with `ok ...` or `error ...`:

- `state`: which system runs, whether it is on trial, and which one has not worked
- `install <file>`: puts a new system beside the running one. The app has checked before who made it
- `restart`
- `keep`: this system works

## Trying it

```sh
os/try/prepare.sh x86_64 /tmp/pc                          # builds everything, 10 minutes the first time
unshare -rn python3 os/try/try.py x86_64 /tmp/pc          # lists the trials
unshare -rn python3 os/try/try.py x86_64 /tmp/pc power update
```

The same with `arm64`. It needs clang, lld, llvm, flex, bison, bc, zstd, cpio, erofs-utils, fdisk, dosfstools, mtools, QEMU and its
UEFI firmware, a C compiler for the chip, and Rust with the targets `<chip>-unknown-linux-musl` and `<chip>-unknown-uefi`.

[`disk.py`](try/disk.py) plays a disk that loses what was not flushed when the power fails, as real ones do. Each line of
[`try.py`](try/try.py) begins with the `SEED` that repeats it.
