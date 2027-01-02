# Buddy OS

The system under Buddy Vision on a machine that does nothing else: a trimmed Linux, and above it only what is ours, in Rust. No
Docker, systemd, shell, SSH or package manager. What the app does not need is not there.

**It is not ready.** It starts, keeps a program going, recovers and updates itself on emulated machines with an ARM and with an Intel
chip, and so does a whole hub: the app, its database and the video tools. It has never run on a real machine. Docker stays the way
to install Buddy Vision.

## How it starts

1. The firmware. A Raspberry Pi's reads `autoboot.txt` and `config.txt`. A machine with UEFI starts
   [`loader`](loader/src/main.rs). Both then know which of two places holds the system to start.
2. The kernel, from [`kernel/`](kernel): one source for all machines, with every option written down and the reason beside it.
   The machine's watchdog is awake from here on.
3. [`init`](init/src), process 1. It lies in memory, finds the disk, mounts the system and the data, keeps the network, the time
   and the programs going, and takes new systems in.

## The disk

| | |
|---|---|
| Partition 1, 64 MB | which place starts: `buddy/default` and `buddy/next` (on a Raspberry Pi `autoboot.txt`), and the loader |
| Partitions 2 and 3, 1 GB each | the places, each for one whole system: a FAT file system made when it was built, laid down as it is |
| Partition 4, all the rest | the data, ext4. The first start makes it as large as the disk |

A new system goes to the place that is not in use, and only when it is signed with one of the keys that init was built with
([`verify.rs`](init/src/verify.rs)). init works from a copy of its own, which the app cannot change, checks that before anything
is touched, and reads it back from the disk before anything says that it is there: what the disk did not keep gets no label. The
copy needs the system's size and 256 MB for the database's log free on the data, or nothing is done. A new system is started once, on
trial, and becomes the usual one only when the app says `keep`. After a crash, a hang, a power cut, or ten minutes without that word
the old one starts again. What decides is always one sector, written over in one go; no file there is ever made, moved or grown. When
the usual system is damaged, the other one starts: the loader looks at the kernel and init, and init, a minute after the start, at the
rest. A Raspberry Pi sees that only from init on: its firmware does not check the kernel.

## How the app speaks with it

At the socket `/run/buddy/init`, one line each time, answered with `ok ...` or `error ...`:

- `state`: which system runs, whether it is on trial, which one waits for a restart, which one has not worked, and `damaged=true` when one
  was left for its damage: the disk is wearing out, and a new system should come soon
- `install <file>`: lays a new system down, if it is signed by us and newer than the running one
- `restart`: also what starts the new one
- `keep`: this system works
- `again <program>`: that one ends as it should and is started again. A second hub needs it: its database takes the leader's copy when it starts
- `repair`: puts the data right at any price. What cannot be read is lost by that, so a person has to have said yes. It
  answers at once. `state` then ends with `repair=<percent>`, `repair=done` or `repair=failed why=<text to the end of the line>`,
  and until it is over every other line is refused

A program finds `BUDDY_DATA_LOST` in its environment when the data cannot be read: it runs with an empty `/data` in memory, so that it
can say so, and ask before it calls `repair`. It must not take the machine for a new one then, or whoever comes first owns it. Init
looks for the data again each minute, and starts the machine again once it is there. `BUDDY_OLD_CLOCK` says that nobody has told the time yet.

## A program that stands still

One that ends is started again. One that hangs is ended after three minutes of silence, and so started again. The app shows
that it is there by writing to the file in `BUDDY_ALIVE` each time a page of its own answers it, whatever the answer. init
asks PostgreSQL's socket the question for TLS, which is answered during a recovery too. A program counts only once it has
shown that it is alive, so a long recovery or a copy of a database is left alone; one that hangs before that is not noticed
(a new system is then not kept, and the old one comes back). The app ends `bv-face` itself when it is a minute over one picture.

## The hub

[`hub/build.sh`](hub/build.sh) puts together what a hub has beside the kernel and init, all from source at fixed versions:

| | |
|---|---|
| `buddy-vision`, `bv-camera`, `bv-face` | the app, as on Docker. Here it also speaks HTTPS itself (`server/https.go`), so there is no Caddy, and fetches new systems itself (`server/buddyos.go`), so there is no updater |
| `postgres` | PostgreSQL 19 without what only one of many users needs. Of ICU's rules for sorting only the Vietnamese are there. The data and the replication are those of the image that Docker homes use, so either can be the second hub of the other |
| `buddy-db` ([`hub/db`](hub/db/src/main.rs)) | lays down the empty database or takes the copy, and becomes `postgres` |
| `bv-zigbee` | the driver of a Zigbee USB stick with a Silicon Labs chip ([`server/zigbee`](../server/zigbee)), in the place of Zigbee2MQTT. The app starts it when an admin takes a stick into use, and asks init for that one port. Once the port is open it can reach only the folder of its state file, and no socket or other program (landlock, seccomp). Tried only with the stand-in stick of [`try/stick`](try/stick) |
| `ffmpeg`, `ffprobe` | only the kinds of video and sound that the server asks for |
| `start4.elf`, `fixup4.dat` (ARM only) | a Raspberry Pi 4's firmware, from [raspberrypi/firmware](https://github.com/raspberrypi/firmware) at one commit, fetched when a system is packed and not in this repository. Broadcom's licence (`LICENCE.broadcom`, packed beside them) allows them as they are, for use with a Raspberry Pi |
| time zones, authorities for HTTPS | [tz](https://github.com/eggert/tz) (public domain) and Mozilla's list as [certifi](https://github.com/certifi/python-certifi) packs it (MPL 2.0), each at one commit. They are as old as the system, so a new edition needs a new system |

Init starts the app and the database together, and stops the app first. Each has its own user, its own part of the memory, and sees
only its own folder in `/data`. The database answers at a socket that only the app may open, and at no port. That is no wall
between the two: the app owns the database, so whoever takes over the app has it too. When memory runs out, the database goes last.

A new system stays once the app and its database have answered for two minutes without a break and the router or the internet could
be reached. One that failed is not tried again by itself, only when an admin asks for it.

What a hub has to know before it can open its database (the keys, the domain, who the admins are) comes with the image: a text
`BUDDYHUB`, then lines as in a `.env` file, then a zero, 2 MiB from the start of the disk. The next start takes it over into a file that
only init can read, and wipes it there. A machine without `BV_SECRET_KEY` makes its own. When two hubs share an address, init puts
it on the card of the one whose app says that it leads ([`init/src/shared.rs`](init/src/shared.rs)).

Not there yet, and what then does not work:

- **Zigbee sticks with other chips** than Silicon Labs, such as Texas Instruments. Zigbee has not been tried with a real stick or device.
- **A power cut in the few milliseconds between a flow's order and its record**: after the start the same sensor report
  sends the same order once more, which changes nothing. A light with a time limit stays on until that report comes again,
  and gets its limit then.
- **One Zigbee coordinator between two hubs**: if the hubs lose each other and each has a stick, both may run the network until the old leader sees the home network again, becomes the second and stops its Zigbee.
- **Xiaomi cameras**: their bridge, go2rtc, is not in.
- **The Hailo chip**: its kernel driver is not in. Faces and people are found by the processor.
- **A hub that is new and stands alone** has to get its settings with the image; there are no pages for a first start. The first one is
  meant to be the second hub of one that runs already, and that one's app has to make the image, with the settings in it. It does not yet.
- **What the programs say** is only in the kernel's memory, and gone after a restart. The app shows nothing of it.
- **Lost data** (`BUDDY_DATA_LOST`): the hub then starts nothing and is not to be reached, until the disk can be read again.
- **New systems are not published anywhere.** The app looks at the address in `osImages`, where there is nothing yet.

## Signatures

The app faces the internet and may be taken over, so init checks itself who made a new system. Signed with Ed25519
(`verify_strict`) is a text of five lines: `buddy-system-signature v1`, the chip, the system's number, its length and the SHA-256
of all that is in it, which is the whole file system with init, kernel and the rest. The signature is the second line of the
file's first sector ([`sign.sh`](image/sign.sh)). No clock is read and nothing expires: a machine that was off for years takes the
update. Only newer numbers are taken: the running system's own number is on its label and in the kernel's line. A label that
the disk loses is written again from that line, once the whole system has been found good. Our loader falls back to the other
place only when that has its label, or a label that cannot be read. A start of what is installed, and the loader, check damage as before and no signature:
only init writes the places.

Two public keys are built into init, and either is enough. New ones come with a newer init, in a system signed with an old one,
so a machine must pass through such a system before the old key is given up.

What the job that publishes will need (there is none yet, and no real key has been made):

- The private key as a secret of a GitHub environment that only `main` may use, with a person's approval. Whoever can change the
  workflow on `main` and pass that approval can sign.
- A spare key, made and kept somewhere else, never in GitHub. Its public half is pinned from the start.
- `BUDDY_KEYS=<hex>,<hex>`, the two public halves (`sign.sh <key>` prints one), for every build that is published. Without it
  init takes no new system at all, so the job must stop when it is empty. A trial build (`--features trial`, `BUDDY_TRIAL_KEY`)
  cannot be built with it.
- After signing, a check of the signature against the public half, and of the version being newer than the last one.

**One lock, not two, today.** The app checks only the size and SHA-256 that the place of the images itself names, not GitHub's
attestation. That check could be added with the publishing job, as spokes do it ([`server/spoke/release.go`](../server/spoke/release.go)):
then a stolen signing key alone would not get an image past an honest app, and a taken-over app would still not get one past init.
While only init's signature holds, whoever has the key and can make the app fetch from their place (or takes the app over) gets a
system onto the machine.

## A sensor's way while video is decoded

The owner's aim: our own part under 1 ms, median and p99, also while the machine works on video. It is not met under video, and
**nothing is changed**, as no way that was tried keeps to the rules: no new rights for the app, nothing starves when the database
or the API is busy, and a program that hangs does not take the machine.

Measured by [`try/latency.py`](try/latency.py), from a frame at the stick's port to a flow's order there, 500 rounds a run, five
runs of each in turns, beside eight 1080p decodes. p99 in ms, median of the runs and their range. The median is 0.5 to 0.9 ms
in all but `slice`. Only numbers within one series compare:

| Series | Way | p99 |
|---|---|---|
| A | as it is, no video | 1.09 (0.94 to 2.56) |
| A | as it is | 7.95 (4.58 to 16.17) |
| A | videos `SCHED_IDLE` | 4.76 (4.12 to 6.51) |
| A | videos at nice 19 | 6.03 (5.07 to 6.95) |
| A | videos `SCHED_IDLE`, app and driver with a slice of 0.1 ms | 4.12 (2.58 to 5.11) |
| A | app and driver `SCHED_FIFO` | **1.49** (1.23 to 2.17) |
| B | as it is | 5.31 (3.80 to 10.24) |
| B | videos in a cgroup of their own, weight 1024 against 1024 for all else | 3.17 (2.50 to 3.89) |
| B | the same with weight 128 | **1.99** (1.40 to 2.71) |

A third series ran the stand-in stick itself at real priority, which made the app wait more (p99 11.6 as it is), so it only says
this much: `SCHED_BATCH` (9.5) and the driver alone at `SCHED_FIFO` (9.1) gave nothing, nice 10 for the videos 4.7, the driver at
`SCHED_FIFO` with the app at nice -10 3.8, a short slice alone 6.1. The first line of series A is from it.

Seconds that eight decodes take beside four programs that never stop, as a busy database or API: 2.0 as it is, **81** with
`SCHED_IDLE`, **20** at nice 19; in another run 1.9 as it is, 3.1 with weight 1024, **13** with weight 128. Without them all take
1.5 to 1.7.

**Where the wait is:** for a processor. With the videos, each time it wakes the app waits 0.2 to 0.5 ms on average and the driver
0.07 ms (without them 0.008 and 0.02); at `SCHED_FIFO` both wait under 0.04 ms. The app waits longest.

**What does not do:**
- `SCHED_IDLE` or a high nice for the videos: they nearly stop when the database or the API is busy.
- `SCHED_FIFO` for the app: what faces the internet would get priority over the database and everything else, a flood of requests
  included, and its new threads and programs would have to be kept from inheriting it.

**Left for the first real machine:** a cgroup for the video programs with about the weight of all else. It takes about a third
off the p99 and leaves it at 2 to 3 ms. It needs `CGROUP_SCHED` in the kernel, a second group that the app may put its own programs
into, and on Docker a writable cgroup, which a container does not have by itself. To come under 1 ms, the order would have to leave
without waiting for the app: flows judged in a small program of their own, which alone gets real priority. Neither was built.

Measured on a virtual machine with 4 processors, Linux 6.18 (`PREEMPT_DYNAMIC`, grouping by session on, cgroup v1), not on
Buddy OS's kernel (7.3, `PREEMPT_LAZY`, no processor groups) and not on a Pi. Recording and recognition were not part of the load,
and programs that only count stand for the busy database and API.

## Before the first real machine

- **The real signing keys** and the job that publishes, see *Signatures*.
- **No page for lost data yet.** init tells how far a repair is, but the server does not run without its data, so nothing
  asks or shows it.
- **Limits.** Disks with sectors of 512 bytes only. Secure Boot has to be off, and a mini computer has to be told in its firmware to
  start when the power comes back: once, by hand. A PC whose new kernel hangs in its first second, before the watchdog's driver, stays
  so until the plug is pulled; then the old system starts. A Raspberry Pi has no such gap.
- **A Raspberry Pi 4 with an old boot loader in its EEPROM**, older than `tryboot_a_b`, does not try a new system: the update
  is reported as failed and the old one stays. One that is older
  still and knows no `autoboot.txt` may not start at all. Its loader is brought up to date once with Raspberry Pi Imager. From
  which dates on it knows both has not been tried here.
- **A USB stick that fails to read one sector** may answer nothing more until it is started anew (seen in the emulator only). Then
  the loader cannot start the other system either, and tries again.
- **Never tried on a real board.** The emulator has a Raspberry Pi 4 with its card, watchdog and network, and ours starts there. It has
  no Raspberry Pi 5, and in neither case the maker's firmware, which has to choose between the two places.

## Trying it

```sh
sh os/try/prepare.sh x86_64 /tmp/pc                          # builds everything, 10 minutes the first time
unshare -rn python3 os/try/try.py x86_64 /tmp/pc          # lists the trials
unshare -rn python3 os/try/try.py x86_64 /tmp/pc power update
```

A whole hub takes half an hour the first time. The trial `second` has two hubs and needs a real root:

```sh
sh os/try/prepare-hub.sh x86_64 /tmp/hub
unshare -rn python3 os/try/hub.py x86_64 /tmp/hub all
sudo unshare -nmp --fork --mount-proc python3 os/try/hub.py x86_64 /tmp/hub second
sudo sh os/try/copy.sh <the files of postgres:19-alpine> /tmp/hub/hub   # a copy from a hub on Docker
```

What each option of the kernel costs and gains, and how that is measured: [`kernel/TUNING.md`](kernel/TUNING.md).

The same with `arm64`. It needs clang, lld, llvm, flex, bison, bc, zstd, cpio, erofs-utils, fdisk, dosfstools, mtools, QEMU and its
UEFI firmware, for ARM also device-tree-compiler, a C compiler for the chip, and (for the hub also for C++, and Go, Python, Perl and localedef), Rust with the targets `<chip>-unknown-linux-musl` and `<chip>-unknown-uefi`.

[`disk.py`](try/disk.py) plays a disk that loses what was not flushed when the power fails, as real ones do. Each line of
[`try.py`](try/try.py) begins with the `SEED` that repeats it.
