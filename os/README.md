# Buddy OS

An operating system only for Buddy Vision, with a kernel of its own in Rust.

**State: second milestone, and the files and the network of the third.** One and the same kernel starts in an emulator as a machine of its own (QEMU `virt`, with the processor of a Raspberry Pi 4 or 5) and as a Raspberry Pi 4 (`raspi4b`), and runs several programs side by side: `bv-face`, the program that finds people and faces, exactly as the server ships it for ARM, and a Go program that asks it over pipes the way the server does. It has never run on real hardware and serves no home yet; the app goes on in Docker.

What there is: programs and threads on four processors, memory given on first touch, rights on every page (nothing can be both written and run), pipes and waiting for several things, signals, clock, random numbers, and about 80 of Linux's calls for ARM. A program that fails is ended with all it started, and starts again. When memory runs out, the program that holds the most ends and the others go on. Programs that mostly wait go before those that compute.

When the kernel itself makes a mistake, the machine starts again at once and the next start says what it was. That holds for a stack that grows too long (nothing is mapped below it) and for a processor that never comes back out of the kernel (the others notice within about five seconds). On a processor that can, which the Pi 5 has and the Pi 4 has not, the kernel cannot follow a program's address by mistake.

It learns from the device tree what the machine is: how much memory it has and where (up to 16 GB, in pieces, without what the machine keeps for itself), its serial port, interrupt controller, clock, source of random numbers, and how to start the other processors and start again: by the machine's own software (PSCI) on a Pi 5, by a place in memory and the watchdog on a Pi 4. It runs at whatever address it was loaded. The trees that the maker gives out for six boards of both generations are read correctly; no emulator plays a Pi 5, so there that is all that is known.

A real board needs from its `config.txt`: `enable_uart=1` for the serial port, and the files at a whole page (`initramfs <file> 0x20000000`). There the date is 1970 until the network has told it.

Files that programs write are on the memory card, and stay whole whenever the power goes: a change is there or it is not, and `fsync` returns when it is. The card needs no repair afterwards. Tried with a hundred thousand simulated cuts, and with the emulator stopped in the middle of writing. The kernel uses a card, or one of its first four partitions, only if it begins with `BUDDYSTO` (one it made) or `BUDDYNEW` (make one here); it never writes to anything else. QEMU's Raspberry Pi has no card slot that works, so the driver is tried with the same standard controller on another machine. Not yet: the fastest modes of a card, memory that is soldered on a board, more than 65536 files.

The network: the kernel gets an address from the router (DHCP), asks what time it is (SNTP), and gives programs connections and datagrams through Linux's own calls, up to 512 at once (248 on a machine with 2 GB). Programs in Go serve and fetch HTTPS on it as they are. All of it is our own, TCP too: it finds the pace that the way takes and keeps it when radio loses packets, instead of slowing down (`net/src/pace.rs`). There are drivers for the network cards of both generations of Raspberry Pi, and neither has run on a board. That of the Pi 4 is tried in an emulator. That of the Pi 5 sits in a second chip, RP1, behind PCI Express: the kernel starts that way itself, so `config.txt` needs no line for it. The same chip drives the fan, which the kernel lets turn as fast as the processor is hot, in the maker's own steps, and fast when it cannot tell. No emulator has that chip, so it is tried with one that is played (`try/rp1.rs`), with cables, clocks and chips that fail. Not yet: IPv6; Wi-Fi; sockets with names in the file system, which PostgreSQL can do without.

How it is doing: a Spoke reads how busy, how full, how old and how hot its machine is from the files where Linux has it (`/proc/stat`, `/proc/meminfo`, `/proc/uptime`, `/sys/class/thermal/thermal_zone0/temp`). The kernel writes them when somebody opens them, with only the words that are read, so nothing is counted for nobody. A sensor that does not know gives an error, never a number. The trials ask with the Spoke's own lines (`server/spoke/health.go`); the sensor of the Pi 4 is played by an emulator, that of the Pi 5 has not been read on a board.

An AI chip: the Hailo-8, a card for PCI Express, has a driver of our own in `../server/face/hailo`, inside the program that finds people. The kernel only lends the card to that program, in the words that Linux has for it (VFIO and iommufd), so the same driver runs on both, and when it fails the processor finds people instead. What it tells the chip is the same, byte for byte, as what the maker's own software tells it for the same model. But no real chip has ever heard it: it is tried with a stand-in that plays the chip, also when it hangs, gets too hot or is pulled out. The slots of the Raspberry Pi 5 and the Compute Module 4 have a driver too (`kernel/src/slot.rs`), which starts the card afresh for each program, also behind a switch; no emulator has such a slot, so it is tried with one that is played (`try/slot.rs`), and never ran on a board.

What there is not: USB, users or rights for each program, copies of a whole program (`fork`), and so no camera, database or web app yet.

    os/try/try.sh    builds the kernel, starts it with programs that behave and that do not, and checks the outcome

It also builds a second kernel (the feature `try`, never used elsewhere) that looks through its own lists again and again, refuses memory at random and can be told to break: so the checks see that nothing is lost and that it starts again.

GitHub runs the same after each change. Among other things it counts how long one visit to the kernel takes at most, as only one processor may be in there at a time.

- `kernel/src/boot.s` first instructions, traps, and the page where programs read the clock
- `kernel/src/cpu.rs` the processors, their lock, the timer
- `kernel/src/tree.rs` what the machine says about itself
- `kernel/src/fall.rs` what happens when the kernel itself is wrong
- `kernel/src/memory.rs` pages, and what a program sees
- `kernel/src/turns.rs` programs, threads, services, signals, and who runs when
- `kernel/src/things.rs` what programs hold by number: files, pipes, counters, lists of things to watch
- `kernel/src/calls.rs` what programs ask for
- `kernel/src/card.rs` the memory card's controller
- `kernel/src/disk.rs` pages of files in memory, and when they go to the card
- `store/` which files there are and where, on the card and in memory; it knows nothing of the kernel and is tried on any computer with `store/try.sh`
- `kernel/src/sockets.rs` Linux's calls for the network
- `kernel/src/cable.rs` where the network card, the network library and the rest of the kernel meet
- `kernel/src/genet.rs` the network card of a Raspberry Pi 4 and Compute Module 4
- `kernel/src/gem.rs` the network card of a Raspberry Pi 5, and `kernel/src/rp1.rs` the chip it is in
- `kernel/src/phy.rs` the chip that drives the cable, the same on both
- `net/` addresses, connections, datagrams, DHCP, time, and who gets which frame; it knows nothing of the kernel and is tried on any computer, over a simulated bad wire, with `net/try.sh`
- `kernel/src/lent.rs` a card that a program drives by itself
- `kernel/src/program.rs` loading a program
- `kernel/src/files.rs` the files that come with the kernel, from the archive that `try/pack.py` makes

One rule for everything here: the app never needs a call that only Buddy OS has. The same programs run in Docker, so Linux shows what the right answer is.
