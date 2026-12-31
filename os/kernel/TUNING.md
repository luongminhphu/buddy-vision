# Tuning the kernel

Each option of the plan, tried one at a time against today's kernel. An option is kept only when its gain is larger than the noise
and no other number gets clearly worse. Until then Linux's default stays.

**Changed by this:** `TCP_CONG_BBR` is built in (cubic stays the usual one) and the app asks for it on a connection with live video
once that one loses packets, `BQL` and `ARM64_RAS_EXTN` are on as Linux has them by default, and `init` no longer leaves the
system file in memory after checking it. All other options stay at Linux's default.

## Where each number comes from

| Numbers | Measured on | State |
|---|---|---|
| Size of the kernel, memory in use, that a hub starts and answers | emulated x86_64 and arm64 (each instruction played), 31 December 2026 | below |
| Times and rates on x86_64 | GitHub's runners with KVM: `.github/workflows/tuning.yml`, 13 variants, 5 rounds each, 31 December 2026 | below. A runner is not a real machine |
| Times and rates on arm64 | a real Pi 5: no KVM for ARM is within reach | not measured on a real machine |

A difference smaller than 1 to 2 % is not one: where the code happens to lie moves that much. x86_64 does not speak for ARM where
their kernels work differently: with `PREEMPT` and `HZ` above all. On x86 a time slice ends by a timer of its own (`HRTICK`, on
there because it has `HRTIMER_REARM_DEFERRED`), on arm64 on the tick. Decide those two for ARM on a Pi.

[`../try/tune.sh`](../try/tune.sh) builds a hub with one variant and [`../try/measure.py`](../try/measure.py) measures it, turn
by turn with today's. It calls a difference BETTER or WORSE only when all 5 rounds of one lie beyond all 5 of the other. With about
19 numbers for each of thirteen options about two such calls can still be chance, so a gain that is to be kept is measured again.

It measures: kernel and system file; time from power to the first good answer; memory in use; processor share when idle; API p50 and
p99 over HTTPS with 8 clients, counted from when each ask was due, alone and while ffmpeg works; small durable commits of PostgreSQL per second and their p99; 8 cameras'
video (1080p H.264) to small pictures at once; bv-face finding people in one picture; and for BBR a line with 40 ms there
and back and 20 Mbit/s towards the phone, once with 0.1 % lost, once with 1 %, once with a queue of 20 packets, with bulk and
video-like sending and the segments sent once more. It waits with all but the start until `init` has checked the system, which
the run below did not yet do.

The disk of these trials is a plain file in the runner's memory: the runner's own disk would be louder than the kernel. So commit
rates compare kernels and say nothing about a real disk, and it can't judge packing: what a smaller file saves is time to read it
from a disk, and `directio` pays for its memory by reading again.

## On KVM (x86_64 runners, never a real machine)

Median of 5 rounds. Each variant against today's kernel of its own job: kernel 4929 KB, system 232448 KB, from power to the first
good answer 2.2 to 2.9 s, memory 147 to 152 MB, files held 142 MB after start and 488 MB after load. Only what left the noise:

| Variant | Better | Worse |
|---|---|---|
| `lto` | | kernel +1.4 % |
| `size` | kernel -7.5 %, system -0.4 % | |
| `preempt` | kernel -0.2 % | |
| `hz1000` | from the loader to the first answer 1.35 to 1.31 s, uptime then 1.27 to 1.22 s | idle CPU 1.20 to 1.80 % (+50 %), 8 decodes 2.52 to 2.58 s (+2.4 %), first ffmpeg run |
| `cluster` | | |
| `thp` | | memory 148 to 195 MB (+32 %), after load 288 to 390 MB (+35 %), kernel +1.1 % |
| `lrugen` | | kernel +0.4 % |
| `pack16k` | files held 143 to 127 MB, after load 488 to 470 MB | system +1.8 % |
| `pack128k` | system -0.4 % | files held 142 to 148 MB, after load 488 to 492 MB, first ffmpeg run +8 % |
| `lz4` | | kernel +44.6 %, system +0.9 %; the start is not faster beyond noise |
| `directio` | files held after start 142 to 112 MB | |
| `zstd` | system 232448 to 218112 KB (-14 MB, -6.2 %), files held 142 to 127 MB, after load 488 to 464 MB | first ffmpeg run 0.01 to 0.02 s (at the edge of what the clock tells) |

BBR for every connection (`bbr`), with 40 ms there and back and 20 Mbit/s towards the phone. "Late" is the p99 of how late video
arrives, "resent" the segments sent once more:

| Line | cubic: bulk, late, resent | BBR: bulk, late, resent |
|---|---|---|
| 0.1 % lost | 14.8 Mbit/s, 27 ms, 15 | 17.9 (noise), **62 ms**, 15 |
| 1 % lost | 3.1 Mbit/s, **5356 ms**, 141 | **17.8**, **83 ms**, 162 (noise) |
| queue of 20 packets | 17.4 Mbit/s, 6 ms, 21 | 17.8, **60 ms** (6 to 62), **324** |

What these numbers can't tell:

- The 5.4 s is a backlog, which grows as long as one watches: at 1 % lost and 40 ms cubic does not carry the 4 Mbit/s of the video.
- BBR is the kernel's, which is BBR version 1.
- The API's p99 while ffmpeg works lies between 75 and 200 ms from one round to the next, so it can't show a change smaller than
  about three times. `preempt`, `hz1000`, `cluster` and `lrugen` keep the default because nothing was shown, not because nothing is
  there.

## Size and memory

The kernel as a whole, with all changes, was measured emulated only.

What is changed, against the kernel before it (3 starts each in turns, emulated): the kernel file grows from 4933 to 4937 KB on
x86_64 and from 9328 to 9330 KB on arm64; memory in use (147 and 146 MB, 141 and 141) and files held stay within noise. Two builds
give the same file on both chips.

The options one at a time, against the kernel before the changes:

Kernel file in KB; memory in use after the start of a hub with 2048 MB, in MB. Measured before `HARDENED_USERCOPY` was switched
on, which only sets a switch. The runners' compiler makes a kernel 4 KB smaller than the one here (4929 KB against 4933). Today's kernel was started 4 times on x86_64 (144
to 152 MB) and 3 times on arm64 (140 to 143 MB): less than about 8 MB is noise. An option was started once, `thp` twice.

| Variant | x86_64 kernel | x86_64 memory | arm64 kernel | arm64 memory |
|---|---|---|---|---|
| today | 4933 | 144 to 152 | 9328 | 140 to 143 |
| `lto` (`LTO_CLANG_THIN`) | 5001 (+1.4 %) | 144 | 9776 (+4.8 %) | 145 |
| `size` (`CC_OPTIMIZE_FOR_SIZE`) | 4565 (-7.5 %) | 144 | 8680 (-6.9 %) | 144 |
| `preempt` (`PREEMPT`) | 4921 | 148 | 9328 | 141 |
| `hz1000` (`HZ_1000`) | 4933 | 144 | 9328 | 148 |
| `cluster` (`SCHED_CLUSTER`) | 4933 | 149 | 9328 | 141 |
| `thp` (`TRANSPARENT_HUGEPAGE_MADVISE`, on arm64 with `ARM64_CONTPTE`) | 4981 | **193, 198** | 9468 | **183, 187** |
| `lrugen` (`LRU_GEN`) | 4949 | 149 | 9394 | 140 |
| `pack16k` (erofs in 16 KB pieces, not 64) | system +4 MB (+1.8 %) | 148 | system +4 MB | 141 |
| `pack128k` (in 128 KB pieces) | system -1 MB | 148 | system -1 MB | 147 |
| `bbr` (`TCP_CONG_BBR`) | 4937 | 144 | 9328 | 140 |
| `lz4` (`KERNEL_LZ4`, not `ZSTD`) | 7125 (+44 %) | 145 | cannot be | |

### The system file

Read and unpacked by the kernel. One start each, emulated, with a `mkfs.erofs` that knows zstd (1.8.10) for all three. "After
load" is after videos were converted and bv-face read its models, and before `init` had checked the system (see below).

| | today (lz4hc) | `directio` | `zstd` (level 19) |
|---|---|---|---|
| system, MB, x86_64 and arm64 | 226, 226 | 226, 226 | 212, 213 (-14, -13) |
| memory in use after start | 147, 141 | 147, 140 | 149, 143 |
| files held in memory after start | 141, 132 | 111, 104 | 127, 116 |
| memory in use after load | 204, 205 | 185, 168 | 208, 162 |
| files held in memory after load | 413, 451 | 255, 329 | 397, 380 |

On KVM both today's and `directio` held 488 MB after the load. The cause is not the mount and not a memory limit of a program's
group (those are 60 to 90 % of the machine): one minute after start `init` reads the whole system file once to check that it is not
damaged (`boot::whole`), through the ordinary cache of its partition, and what it read stays held. On KVM the load was measured after
that, emulated it was taken before. Seen on an emulated x86_64 hub with nothing to do:

| Files held, MB | today | `directio` |
|---|---|---|
| at the first answer | 245 | 203 |
| 2 minutes later | 426 | 426 |

So now `init` lets go of each piece once it has read it (`posix_fadvise`, `DONTNEED`), and a damaged file is still found. Files
held by an emulated hub with nothing to do, two minutes after the first answer:

| Files held, MB | x86_64 | arm64 |
|---|---|---|
| before | 426 | 413 |
| now | 214 | 206 |

`directio` stays out: it keeps some 30 MB less of what was unpacked from beside the file, which can be taken back at any time, and
what reading again costs on a real disk is not measured. Look again on a Pi.

## Decisions

The numbers are those of the run on KVM above.

| Option | Decision | Why |
|---|---|---|
| `TCP_CONG_BBR` | **build in**, cubic stays the usual one, a connection with live video asks for BBR once it loses packets | see below |
| `TRANSPARENT_HUGEPAGE`, `ARM64_CONTPTE` | leave out | no program here asks for large pages. It costs a fixed reserve (`min_free_kbytes`), about 44 MB |
| `HZ_1000` | keep `HZ_250`; ARM is looked at again on a Pi | idle CPU +50 %, decoding 2.4 % slower, for 40 to 50 ms sooner up; on answering under load nothing was shown |
| `PREEMPT` | keep `PREEMPT_LAZY`; ARM is looked at again on a Pi | nothing shown, see above. It also changes the kind of RCU (`PREEMPT_RCU`) |
| `LTO_CLANG_THIN` | keep the default | 1.4 % larger, no speed gained |
| `CC_OPTIMIZE_FOR_SIZE` | keep the default | 0.4 MB of a file in a place of 1 GB, nothing else beyond noise |
| `LRU_GEN` | keep the default | nothing shown; it only works when memory runs short, which no trial does |
| `SCHED_CLUSTER` | leave out | nothing shown; our machines have one cluster of processors |
| erofs in 16 KB or 128 KB pieces | keep 64 KB | 16 KB: 4 MB larger for 16 MB less held, which can be taken back anyway. 128 KB: no clear gain, more held |
| `KERNEL_LZ4` | keep `ZSTD` | 2.2 MB larger, the start not faster beyond noise |
| `directio` | not adopted; look again on a Pi | 30 MB fewer files held after start, nothing else beyond noise, see above |
| erofs `zstd` | not adopted until unpacking is timed on a Pi | system 14 MB smaller, on x86 nothing worse beyond the first ffmpeg run's 10 ms |

### When a connection gets BBR

BBR for every connection is worse on two of the three lines, so only one that loses packets gets it
([`bbr_linux.go`](../../server/bbr_linux.go)): the app looks at `TCP_INFO` while the connection carries live video, and changes it
once more than 0.5 % of the last 2,000 segments or more were sent once more. It does not judge the first 2,000, where every
connection loses some while it looks for how fast the line is. Then it stays. Recordings don't ask.

- **The share.** Each line sent about 14,000 segments in a round (10 MB at once and 10 MB as video). Cubic sent once more 15 of them
  with 0.1 % lost (0.11 %), 21 behind the short queue (0.15 %) and 141 with 1 % lost (0.99 %). 0.5 % lies between.
- **The stretch.** With chance alone, a line that loses 0.1 % would pass 0.5 % in 1,000 segments often enough to change about one in
  ten views of ten minutes; in 2,000, about one in a thousand. A line that loses 1 % passes it in 99 of 100 stretches.
- **The price.** A lossy line changes after 4,000 segments at the soonest, 15 to 20 s of 4 Mbit/s video with cubic's speed there, and the backlog that has
  grown by then has to drain first.
- The decision is tested with these numbers in Go. That the three lines behave so with the app's own video is not measured: the
  run above knows totals, not when in a round the loss came.

Over HTTP/2, as browsers speak it, the API and downloads share the connection with the video and change with it. That is accepted:
BBR carried bulk as fast or faster on all three lines.

**Open: a Spoke's video to the hub**, often the worst line of all, stays cubic. The kernel of a Spoke's card
(`gokrazy/kernel.rpi`, 6.18.65) has only cubic, neither built in nor as a module.

Who asks for large pages with `madvise`: Go (the app) only for a little of its own bookkeeping of the memory; PostgreSQL 19, ffmpeg
and bv-face (with tract) not at all. PostgreSQL's `huge_pages` is another thing (`HUGETLBFS`), which is not built. Only bv-face is
ours to change: should it ever ask for its models' memory, `thp` is worth another measuring. Pages of 64 KB for such memory need
`thp_anon=` on the kernel's line as well and were not tried; a Pi decides that.

`ARM64_CONTPTE` is on by Linux's default, but a kernel built from `allnoconfig` leaves it off unless it is named.

## `EROFS_FS_PCPU_KTHREAD`

Not measured: it only takes over when a read ends where the kernel may not wait (`z_erofs_decompress_kickoff` in
`fs/erofs/zdata.c`), and the reads of a system that lies in a file end in the program that asked (`fs/erofs/fileio.c`). With
`directio` that changes, as such reads end in an interrupt: should `directio` come, this is worth a trial with it.

## Network card

`RPS` and `BQL` are on by Linux's default, and off in a kernel built from nothing. `BQL` is on now, as Linux has it: all of our
cards' drivers report to it (`r8169`, `igc`, `igb`, `e1000e`, `macb`, `bcmgenet`), and it keeps a card's own queue short. No gain
is claimed: `NET_SCHED` is off, so under a large upload the wait only moves to the queue before the card (`pfifo_fast`). `fq_codel`
there is a variant to try with a real card; the emulated ones do not tell. `RPS` only pays when one processor can't keep up with the
card, which a home's traffic is far from.

## Safety switches

`HARDENED_USERCOPY` was built and off at start; it is on now. Nothing else that is built waits for a word on the kernel's line.
`ARM64_RAS_EXTN` is on now, as Linux has it. All it does here is sort the errors that a Pi 5 or an RK3588 reports: whether one can
be passed over or the machine has to stop.

Linux has these on by default too, and a kernel from nothing leaves them out:

- `ARM64_PTR_AUTH_KERNEL` (ARMv8.3), `ARM64_BTI_KERNEL` (8.5), `ARM64_E0PD` (8.5), `ARM64_GCS` (9.4), `ARM64_POE` (8.9): no chip
  that we aim at has them. A Pi 5's Cortex-A76 and the RK3588's A76 and A55 are ARMv8.2; the emulated A76 lists none of `paca`,
  `pacg`, `bti`, `gcs`, `poe`. `E0PD`'s work is done by `UNMAP_KERNEL_AT_EL0`. x86 is not concerned.
- `X86_BUS_LOCK_DETECT`: only reports programs that slow the machine by locking the bus.
- `INTEL_IOMMU_SCALABLE_MODE_DEFAULT_ON`: for handing parts of a device to programs or guests, which we don't.
- `IOMMU_SUPPORT` on arm64: a Pi 5's slot has none. To be looked at with the RK3588, which has one.

x86 keeps the `IOMMU`'s lazy way of taking memory back from a device, which is Linux's default; `IOMMU_DEFAULT_DMA_STRICT` would be
stricter.

## Next

- `TCP_NOTSENT_LOWAT` on a live connection, with skipping to the newest whole picture: what waits to be sent gets short.
- Measuring through `now.mp4` itself, the app's own video, and not a stand-in that sends like it.

## Not tried

- `LD_DEAD_CODE_DATA_ELIMINATION`: neither chip has it in 7.3.
- Another packing of the arm64 kernel: the Pi's firmware takes the file as it is (or gzip). Boards with UEFI could have `EFI_ZBOOT`.
- `ARM64_16K_PAGES`: to try on a Pi 5.
- `AUTOFDO_CLANG` and the chips' own instructions: after there are real machines.
- `DMABUF_HEAPS`, `DRM_ACCEL`, the video decoders: nothing above the kernel uses them yet.
