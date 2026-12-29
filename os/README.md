# Buddy OS

An operating system only for Buddy Vision, with a kernel of its own in Rust.

**State: second milestone.** The kernel starts in an emulator (QEMU `virt`, four Cortex-A72, 2 GB) and runs several programs side by side: `bv-face`, the program that finds people and faces, exactly as the server ships it for ARM, and a Go program that asks it over pipes the way the server does. It has never run on real hardware and serves no home yet; the app goes on in Docker.

What there is: programs and threads on four processors, memory given on first touch, rights on every page (nothing can be both written and run), pipes and waiting for several things, signals, clock, random numbers, and about 60 of Linux's calls for ARM. A program that fails is ended with all it started, and starts again. When memory runs out, the program that holds the most ends and the others go on.

What there is not: disk, network, USB, users or rights for each program, copies of a whole program (`fork`), and so no camera, database or web app yet.

    os/try/try.sh    builds the kernel, starts it with programs that behave and that do not, and checks the outcome

GitHub runs the same after each change. Among other things it counts how long one visit to the kernel takes at most, as only one processor may be in there at a time.

- `kernel/src/boot.s` first instructions, traps, and the page where programs read the clock
- `kernel/src/cpu.rs` the processors, their lock, the timer
- `kernel/src/memory.rs` pages, and what a program sees
- `kernel/src/turns.rs` programs, threads, services, signals, and who runs when
- `kernel/src/things.rs` what programs hold by number: files, pipes, counters, lists of things to watch
- `kernel/src/calls.rs` what programs ask for
- `kernel/src/program.rs` loading a program
- `kernel/src/files.rs` files, from the archive that `try/pack.py` makes

One rule for everything here: the app never needs a call that only Buddy OS has. The same programs run in Docker, so Linux shows what the right answer is.
