# Tuning the kernel

Each option of the plan, tried one at a time against today's kernel. An option is kept only when its gain is larger than the noise
and no other number gets clearly worse. Until then Linux's default stays. **Nothing is changed so far.**

## Where each number comes from

| Numbers | Measured on | State |
|---|---|---|
| Size of the kernel, memory in use, that a hub starts and answers | emulated x86_64 and arm64 (each instruction played), 31 December 2026 | below |
| Times and rates on x86_64 | GitHub's runners with KVM: `.github/workflows/tuning.yml` | not measured yet |
| Times and rates on arm64 | a real Pi 5: no KVM for ARM is within reach | not measured on a real machine |

[`../try/tune.sh`](../try/tune.sh) builds a hub with one variant and [`../try/measure.py`](../try/measure.py) measures it, turn
by turn with today's. It calls a difference BETTER or WORSE only when all 5 rounds of one lie beyond all 5 of the other. With ten
numbers for each of twelve options about one such call can still be chance, so a gain that is to be kept is measured again.

It measures: kernel and system file; time from power to the first good answer; memory in use; processor share when idle; API p50 and
p99 over HTTPS with 8 clients, alone and while ffmpeg works; small durable commits of PostgreSQL per second and their p99; 8 cameras'
video (1080p H.264) to small pictures at once; bv-face finding people in one picture; and for BBR a line with 20 ms each way, 20
Mbit/s and 1 % loss towards the phone, with bulk and video-like sending.

The disk of these trials is a plain file in the runner's memory: the runner's own disk would be louder than the kernel. So commit
rates compare kernels, and say nothing about a real disk.

## Size and memory

Kernel file in KB; memory in use after the start of a hub with 2048 MB, in MB. Today's kernel was started 4 times on x86_64 (144
to 152 MB) and 3 times on arm64 (140 to 143 MB): less than about 8 MB is noise. An option was started once, `thp` and `pcpu` twice.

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
| `pcpu` (`EROFS_FS_PCPU_KTHREAD`) | 4933 | 146, 149 | 9328 | 139, 153 |
| `pack16k` (erofs in 16 KB pieces, not 64) | system +4 MB (+1.8 %) | 148 | system +4 MB | 141 |
| `pack128k` (in 128 KB pieces) | system -1 MB | 148 | system -1 MB | 147 |
| `bbr` (`TCP_CONG_BBR`) | 4937 | 144 | 9328 | 140 |
| `lz4` (`KERNEL_LZ4`, not `ZSTD`) | 7125 (+44 %) | 145 | cannot be | |

## Decisions

| Option | Decision | Why |
|---|---|---|
| `TRANSPARENT_HUGEPAGE`, `ARM64_CONTPTE` | **leave out**, both chips | takes 40 to 50 MB more, most likely the larger reserve that Linux then holds free (`khugepaged`), and hardly a program asks for the large pages |
| `CC_OPTIMIZE_FOR_SIZE` | keep the default | 0.4 to 0.7 MB of a file in a place of 1 GB, no memory gained, speed not known |
| `LTO_CLANG_THIN` | keep the default | larger; a gain in speed would have to show on KVM |
| `PREEMPT`, `HZ_1000`, `EROFS_FS_PCPU_KTHREAD`, erofs pieces, `TCP_CONG_BBR` | keep the default until the run on KVM | only times can tell |
| `KERNEL_LZ4` | keep `ZSTD` until the run on KVM | 2 MB larger; it can only pay in the time to start |
| `SCHED_CLUSTER` | keep the default | the emulated machine has no clusters of processors, so no run here or on GitHub can show a gain; needs a real machine |
| `LRU_GEN` | keep the default | it only works when memory runs short, which no trial here does yet |

Who asks for large pages with `madvise`: Go (the app) only for a little of its own bookkeeping of the memory; PostgreSQL 19, ffmpeg
and bv-face (with tract) not at all. PostgreSQL's `huge_pages` is another thing (`HUGETLBFS`), which is not built. Only bv-face is
ours to change: should it ever ask for its models' memory, `thp` is worth another measuring.

`ARM64_CONTPTE` is on by Linux's default, but a kernel built from `allnoconfig` leaves it off unless it is named.

## Not tried

- `LD_DEAD_CODE_DATA_ELIMINATION`: neither chip has it in 7.3.
- Another packing of the arm64 kernel: the Pi's firmware takes the file as it is (or gzip), and ARM has no `KERNEL_LZ4` or `ZSTD`.
- `AUTOFDO_CLANG` and the chips' own instructions: after there are real machines.
- `DMABUF_HEAPS`, `DRM_ACCEL`, the video decoders: nothing above the kernel uses them yet.
