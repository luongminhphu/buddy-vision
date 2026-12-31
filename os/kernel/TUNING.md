# Tuning the kernel

Each option of the plan, tried one at a time against today's kernel. An option is kept only when its gain is larger than the noise
and no other number gets clearly worse. Until then Linux's default stays. **Nothing is changed so far.**

## Where each number comes from

| Numbers | Measured on | State |
|---|---|---|
| Size of the kernel, memory in use, that a hub starts and answers | emulated x86_64 and arm64 (each instruction played), 31 December 2026 | below |
| Times and rates on x86_64 | GitHub's runners with KVM: `.github/workflows/tuning.yml` | not measured yet |
| Times and rates on arm64 | a real Pi 5: no KVM for ARM is within reach | not measured on a real machine |

A difference smaller than 1 to 2 % is not one: where the code happens to lie moves that much. x86_64 does not speak for ARM where
their kernels work differently: with `PREEMPT` and `HZ` above all. On x86 a time slice ends by a timer of its own (`HRTICK`, on
there because it has `HRTIMER_REARM_DEFERRED`), on arm64 on the tick. Decide those two for ARM on a Pi.

[`../try/tune.sh`](../try/tune.sh) builds a hub with one variant and [`../try/measure.py`](../try/measure.py) measures it, turn
by turn with today's. It calls a difference BETTER or WORSE only when all 5 rounds of one lie beyond all 5 of the other. With ten
numbers for each of thirteen options about one such call can still be chance, so a gain that is to be kept is measured again.

It measures: kernel and system file; time from power to the first good answer; memory in use; processor share when idle; API p50 and
p99 over HTTPS with 8 clients, counted from when each ask was due, alone and while ffmpeg works; small durable commits of PostgreSQL per second and their p99; 8 cameras'
video (1080p H.264) to small pictures at once; bv-face finding people in one picture; and for BBR a line with 40 ms there
and back and 20 Mbit/s towards the phone, once with 0.1 % lost, once with 1 %, once with a queue of 20 packets, with bulk and
video-like sending and the segments sent once more.

The disk of these trials is a plain file in the runner's memory: the runner's own disk would be louder than the kernel. So commit
rates compare kernels and say nothing about a real disk, and it can't judge packing: what a smaller file saves is time to read it
from a disk, and `directio` pays for its memory by reading again.

## Size and memory

Kernel file in KB; memory in use after the start of a hub with 2048 MB, in MB. Measured before `HARDENED_USERCOPY` was switched
on, which only sets a switch (today's x86_64 kernel is now 4929 KB, the arm64 one 9328). Today's kernel was started 4 times on x86_64 (144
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
load" is after videos were converted and bv-face read its models.

| | today (lz4hc) | `directio` | `zstd` (level 19) |
|---|---|---|---|
| system, MB, x86_64 and arm64 | 226, 226 | 226, 226 | 212, 213 (-14, -13) |
| memory in use after start | 147, 141 | 147, 140 | 149, 143 |
| files held in memory after start | 141, 132 | 111, 104 | 127, 116 |
| memory in use after load | 204, 205 | 185, 168 | 208, 162 |
| files held in memory after load | 413, 451 | 255, 329 | 397, 380 |

`directio` does what was expected: the packed file no longer lies in memory beside what was unpacked from it, 120 to 160 MB less
after load. It is not in [`init`](../init/src/main.rs): what reading again then costs has to show on KVM and on a real disk. `zstd`
makes the file 6 % smaller (the models in it do not pack); what unpacking it costs is likewise open. Times of these emulated starts
are left out: they mean nothing.

## Decisions

| Option | Decision | Why |
|---|---|---|
| `TRANSPARENT_HUGEPAGE`, `ARM64_CONTPTE` | **leave out**, both chips | takes 40 to 50 MB more: the reserve that `set_recommended_min_free_kbytes()` then holds free is 44 MB of it, and hardly a program asks for the large pages |
| `CC_OPTIMIZE_FOR_SIZE` | keep the default | 0.4 to 0.7 MB of a file in a place of 1 GB, no memory gained, speed not known |
| `LTO_CLANG_THIN` | keep the default | larger; a gain in speed would have to show on KVM |
| `PREEMPT`, `HZ_1000` | keep the default; ARM is decided on a Pi | only times can tell, and x86 does not speak for ARM. `PREEMPT` also changes the kind of RCU (`PREEMPT_RCU`) |
| erofs pieces, `directio`, `zstd`, `TCP_CONG_BBR` | keep today's until the run on KVM | only times can tell. Likely for BBR: built in, cubic stays the usual one, BBR asked for by each connection with live video |
| `KERNEL_LZ4` | keep `ZSTD` until the run on KVM | 2 MB larger; it can only pay in the time to start |
| `SCHED_CLUSTER` | leave out | Linux has it on by default, but a Pi 5 and an N100 have one cluster of processors only, and so has the emulated machine; look again with a chip that has several |
| `LRU_GEN` | keep the default | it only works when memory runs short, which no trial here does yet |

Who asks for large pages with `madvise`: Go (the app) only for a little of its own bookkeeping of the memory; PostgreSQL 19, ffmpeg
and bv-face (with tract) not at all. PostgreSQL's `huge_pages` is another thing (`HUGETLBFS`), which is not built. Only bv-face is
ours to change: should it ever ask for its models' memory, `thp` is worth another measuring. Pages of 64 KB for such memory need
`thp_anon=` on the kernel's line as well and were not tried; a Pi decides that.

`ARM64_CONTPTE` is on by Linux's default, but a kernel built from `allnoconfig` leaves it off unless it is named.

## `EROFS_FS_PCPU_KTHREAD`

Not measured: it only takes over when a read ends where the kernel may not wait (`z_erofs_decompress_kickoff` in
`fs/erofs/zdata.c`), and the reads of a system that lies in a file end in the program that asked (`fs/erofs/fileio.c`). With
`directio` that changes, as such reads end in an interrupt: should `directio` stay, this is worth a trial with it.

## Network card

`RPS` and `BQL` are on by Linux's default, and off in a kernel built from nothing. **`BQL` should be on**, not yet changed: all of
our cards' drivers report to it (`r8169`, `igc`, `igb`, `e1000e`, `macb`, `bcmgenet`), and without it the one queue of a card fills
to the last place of its ring under a large upload, so that a command to a device or an answer of the API waits behind it, above all
on a 100 Mbit switch. It does nothing for the way to a phone far away, whose narrow place is the router. Measure it on a real card:
the emulated ones do not tell. `RPS` only pays when one processor can't keep up with the card, which a home's traffic is far from.

## Safety switches

`HARDENED_USERCOPY` was built and off at start; it is on now. Nothing else that is built waits for a word on the kernel's line.
Linux has these on by default too, and a kernel from nothing leaves them out: `ARM64_PTR_AUTH_KERNEL` (and with it the kernel's
`BTI`), `ARM64_E0PD`, `ARM64_GCS`, `ARM64_POE`, `ARM64_RAS_EXTN`, `X86_BUS_LOCK_DETECT`, `INTEL_IOMMU_SCALABLE_MODE_DEFAULT_ON`,
and on arm64 the `IOMMU_SUPPORT` itself. A Pi 5's chip is too old for pointer signing and `GCS`. x86 keeps the `IOMMU`'s lazy way
of taking memory back from a device, which is Linux's default; `IOMMU_DEFAULT_DMA_STRICT` would be stricter.

## Not tried

- `LD_DEAD_CODE_DATA_ELIMINATION`: neither chip has it in 7.3.
- Another packing of the arm64 kernel: the Pi's firmware takes the file as it is (or gzip). Boards with UEFI could have `EFI_ZBOOT`.
- `ARM64_16K_PAGES`: to try on a Pi 5.
- `AUTOFDO_CLANG` and the chips' own instructions: after there are real machines.
- `DMABUF_HEAPS`, `DRM_ACCEL`, the video decoders: nothing above the kernel uses them yet.
