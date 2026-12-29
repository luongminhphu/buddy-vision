# Buddy OS

An operating system only for Buddy Vision, with a kernel of its own in Rust.

**State: first milestone.** The kernel starts in an emulator (QEMU `virt`, Cortex-A72, 2 GB) and runs `bv-face`, the program that finds people and faces, exactly as the server ships it for ARM: same file, same answer to the last digit. It has never run on real hardware and serves no home yet; the app goes on in Docker.

What there is: memory given on first touch and taken back, rights on every page (nothing can be both written and run), files read straight from memory without copying, clock, random numbers, 30 or so of Linux's calls for ARM.

What there is not: more than one program, threads, processors 2 to 4, interrupts, disk, network, USB, and so no camera, database or web app yet.

    os/try/try.sh    builds the kernel, starts it with misbehaving programs and checks each is stopped

- `kernel/src/boot.s` first instructions, page tables, traps
- `kernel/src/memory.rs` pages, and what a program sees
- `kernel/src/program.rs` loading a program, and its calls
- `kernel/src/files.rs` files, from the archive that `try/pack.py` makes
