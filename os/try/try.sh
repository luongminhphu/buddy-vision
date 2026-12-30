#!/bin/bash
# Starts the kernel in an emulator with programs that misbehave, and checks that each is stopped and the kernel goes on.
# Its network is a wire to a small house that wire.py plays, apart from this computer's own: that takes root, or sudo.
# Needs: qemu-system-aarch64 (or another in $QEMU; it plays a Raspberry Pi 4 from version 9 on), aarch64-linux-gnu-gcc,
# Go, python3, the device tree compiler, the Internet, and rustup, which gets the right Rust by itself.
#   try.sh                          the checks; only=<words> takes those that have them in their name or command
#   try.sh "<program> <arguments> <<input>" <name>=<file>...   one program of your own, with the files it needs
set -euo pipefail
export LC_ALL=C # programs say random bytes, and a search must not stop at them
here=$(cd "$(dirname "$0")" && pwd)
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
build() { # <name> <more for cargo>...
  name=$1
  shift
  (cd "$here/../kernel" && cargo build --release --quiet --target-dir "target/$name" "$@")
  "$(find "$(cd "$here/../kernel" && rustc --print sysroot)" -name llvm-objcopy | head -1)" -O binary "$here/../kernel/target/$name/aarch64-unknown-none-softfloat/release/buddy-kernel" "$out/$name"
}
build kernel
start() { # <command line of the kernel> <more for the emulator>...
  command=$1
  shift
  if [ "${board:-}" = pi4 ]; then
    machine=(-M raspi4b -dtb "$out/pi4.dtb" ${most:+-monitor none} -serial null -serial stdio)
  else
    machine=(-M "virt,gic-version=2,highmem-ecam=off${extra:-}" -cpu "${cpu:-cortex-a72}" -smp 4 -m 2048)
    [ -n "${wire+wire}" ] || machine+=(-nic none)
  fi
  # Where an instruction counts as a nanosecond, QEMU's threads hand the work to one another all the time. On GitHub's
  # machines one in ten such runs then stood still, all threads asleep, at any place. On one processor none did.
  case "$*" in *icount*) pin="taskset -c $((RANDOM % $(nproc)))" ;; *) pin= ;; esac
  house=
  if [ -n "${wire+wire}" ]; then # what goes wrong on it, and what the house does; or nothing
    if [ "${board:-}" = pi4 ]; then machine+=(-net nic,netdev=n); else machine+=(-global virtio-mmio.force-legacy=false -device virtio-net-device,netdev=n); fi
    house="$apart python3 $here/wire.py $wire --"
  fi
  local how=0 asks= door=$out/door$BASHPID
  if [ -z "${most:-}" ]; then # it should end by itself
    machine+=(-monitor "unix:$door,server=on,wait=off")
    python3 "$here/still.py" "$door" "${asks_after:-190}" "$here/../kernel/target/${kernel:-kernel}/aarch64-unknown-none-softfloat/release/buddy-kernel" &
    asks=$!
  fi
  timeout -k 5 ${signal:+-s $signal} "${most:-200}" $house $pin "${QEMU:-qemu-system-aarch64}" "${machine[@]}" -nographic ${again--no-reboot} -kernel "$out/${kernel:-kernel}" -initrd "$out/${files:-files}" -append "$command" "$@" < /dev/null || how=$?
  [ -z "$asks" ] || kill "$asks" 2> /dev/null
  return $how
}
apart="unshare -n"
[ "$(id -u)" = 0 ] || apart="sudo env PATH=$PATH unshare -n"
if [ $# -gt 0 ]; then
  command=$1
  shift
  python3 "$here/pack.py" "$out/files" "$@"
  start "$command"
  exit
fi
build trying --features try --config profile.release.overflow-checks=true --config profile.release.debug-assertions=true # the same kernel, with ways to break it and a check of its own lists on every visit
build emulated --features emulated # the same kernel as the first, which also finds the memory card of the emulator
for c in files crowd bad waits fuzz space long undone words broken killed turns ahead copies random net race card; do aarch64-linux-gnu-gcc -static -O1 -w -o "$out/$c" "$here/$c.c"; done
mv "$out/files" "$out/files_c" # "files" is what the machine gets
for c in together web; do (cd "$here/$c" && GOARCH=arm64 CGO_ENABLED=0 go build -o "$out/$c" .); done
# How a Spoke asks how its machine is doing, in its own lines, and a program around them.
mkdir "$out/ask"
cp "$here"/health/* "$out/ask"
sed 's/^package spoke/package main/' "$here/../../server/spoke/health.go" > "$out/ask/health.go"
{ printf 'package main\nimport "syscall"\n'; sed -n '/^func diskUsed/,/^}/p' "$here/../../server/spoke/system_unix.go"; } > "$out/ask/disk.go"
(cd "$out/ask" && GOARCH=arm64 CGO_ENABLED=0 go build -o "$out/health" .)
# What the maker of the Raspberry Pi says about its boards, with what the board's own software adds at the start.
trees=https://raw.githubusercontent.com/raspberrypi/firmware/9e4cd2592a1012a79b70e1abe6ed71953c4a0c37/boot
for b in bcm2711-rpi-{4-b,400,cm4} bcm2712-rpi-{5-b,500,cm5-cm5io}; do
  curl -sSfL --retry 5 -o "$out/$b.dtb" "$trees/$b.dtb"
  fdtput -t bx "$out/$b.dtb" /chosen rng-seed $(od -An -tx1 -N32 /dev/urandom)
done
cp "$out/bcm2711-rpi-4-b.dtb" "$out/pi4.dtb"
# There the processor's own source must do, if the emulator plays that too: version 10 does not.
if grep -qa bcm2838-rng200 "$(command -v "${QEMU:-qemu-system-aarch64}")"; then fdtput -d "$out/pi4.dtb" /chosen rng-seed; fi
for b in "$out"/bcm*; do
  fdtput -t x "$b" /chosen linux,initrd-start 20000000
  fdtput -t x "$b" /chosen linux,initrd-end 21000000
  case $b in # 8 and 16 GB
    *bcm2711*) fdtput -t x "$b" /memory@0 reg 0 0 3b400000 0 40000000 bc000000 1 0 80000000 1 80000000 80000000 ;;
    *) fdtput -t x "$b" /memory@0 reg 0 0 0 3fc00000 0 40000000 3 c0000000 ;;
  esac
done
rustc=$(cd "$here/../kernel" && rustup which rustc)
"$rustc" --edition 2024 -o "$out/boards" "$here/boards.rs"
"$rustc" --edition 2024 -O -o "$out/slot" "$here/slot.rs"
"$rustc" --edition 2024 -O --crate-type rlib --crate-name net -o "$out/libnet.rlib" "$here/../net/src/lib.rs"
"$rustc" --edition 2024 -O -C debug-assertions --extern "net=$out/libnet.rlib" -o "$out/rp1" "$here/rp1.rs"
# The driver of the AI chip, and what stands in for the chip.
hailo=$here/../../server/face/hailo
(cd "$hailo" && cargo build --release --quiet --locked --features stand-in --example stand_in
  CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER=rust-lld cargo build --release --quiet --locked --features stand-in --example drive --target aarch64-unknown-linux-musl)
python3 "$here/pack.py" "$out/files_chip" card="$out/card" fuzz="$out/fuzz" drive="$hailo/target/aarch64-unknown-linux-musl/release/examples/drive"
python3 -c 'import sys; [sys.stdout.buffer.write(bytes([i % 251]) * 4096) for i in range(16384)]' > "$out/many"
python3 "$here/pack.py" "$out/files" files="$out/files_c" crowd="$out/crowd" many="$out/many" bad="$out/bad" waits="$out/waits" fuzz="$out/fuzz" space="$out/space" long="$out/long" undone="$out/undone" words="$out/words" broken="$out/broken" killed="$out/killed" turns="$out/turns" ahead="$out/ahead" copies="$out/copies" random="$out/random" together="$out/together" net="$out/net" race="$out/race" web="$out/web" health="$out/health" input="$here/bad.c"
# The same kernel, for a machine that puts it elsewhere: not on a border of 2 MB, and across one.
python3 -c 'import struct, sys; b = bytearray(open(sys.argv[1], "rb").read()); b[8:16] = struct.pack("<Q", 0x3ff000); open(sys.argv[2], "wb").write(b)' "$out/kernel" "$out/moved"
count=0
store() { if said=$("$here/../store/try.sh" 2>&1); then echo 'ok   files outlive thousands of cuts of the power'; else echo 'FAIL the store'; echo "$said"; fi; }
library() { if said=$("$here/../net/try.sh" 2>&1); then echo 'ok   connections get through a wire that loses, doubles and delays'; else echo 'FAIL the network library'; echo "$said"; fi; }
chip() { # <what the stand-in does wrong, and when> <a check, or a look at how long a visit takes> <its words>...
  # The stand-in is a program beside the emulator, which it shows the memory of the machine.
  local door=$out/chip$BASHPID log=$out/chip_said$BASHPID
  "$hailo/target/release/examples/stand_in" "$door" $1 > "$log" 2>&1 &
  local there=$!
  while [ ! -S "$door" ] && kill -0 $there; do sleep 0.1; done
  files=files_chip extra=${extra:-},memory-backend=m "${@:2}" -object memory-backend-memfd,id=m,size=2G,share=on -device "{\"driver\":\"vfio-user-pci\",\"socket\":{\"type\":\"unix\",\"path\":\"$door\"}}" 2> >(grep -v 'enable error recovery' >&2)
  for wait in {1..50}; do ! grep -q '^stand-in' "$log" || break; sleep 0.1; done
  kill $there 2> /dev/null || true
  if ! grep -q ' 0 strays, wrong: None' "$log"; then echo 'FAIL the stand-in for the AI chip'; cat "$log"; fi
}
network() { # on the machine of $board
  local on=${board:+Raspberry Pi 4: } bad='lose=30 double=30 late=30'
  export never='WRONG|a mistake'
  kernel=trying wire= check "${on}connections, datagrams and what a program asks about the network, as Linux has it" 'once /net inside; once /net outside' 'net inside: fine.*net outside: fine|net outside: fine.*net inside: fine'
  for i in 1 2; do kernel=trying wire=$bad check "${on}and over a bad wire, $i" 'once /net outside' 'net outside: fine'; done
  kernel=trying wire='crowd short back_and_forth large flood finish' check "${on}200 at once, 1000 one after another, and beside a flood" 'once /net serves' '(house: [^|]*fine\|.*){5}(house: [^|]*fine\|.*net serves: fine|net serves: fine.*house: [^|]*fine)'
  kernel=emulated wire='crowd short large finish' check "${on}and when it is told only of changes" 'once /net serves edge' '(house: [^|]*fine\|.*){3}(house: [^|]*fine\|.*net serves: fine|net serves: fine.*house: [^|]*fine)'
  kernel=trying wire=finish check "${on}threads that share sockets, ended at any moment" 'once /race 25' 'race: 25 children'
  kernel=trying wire=pull=6 check "${on}the cable is out for three seconds" 'once /net slow' 'net slow: fine'
  kernel=emulated wire= check "${on}a program in Go: names, HTTPS, 100 at once" 'once /web' 'web: all fine'
  kernel=emulated wire= check "${on}as much as goes through" 'once /net fast 20' 'net fast: fine'
  kernel=trying wire=$bad check "${on}random calls beside connections" 'once /fuzz 8; once /fuzz 8 0 3; once /fuzz 8' 'all programs are done'
  export never=
}
card_once() {
  card once 32
  kernel=trying check_now 'files do what Linux promises' 'once /files' 'files: all fine.*all programs are done' $(slot once)
  kernel=emulated cpu=cortex-a76 check_now 'and do so again on the same card, on the processor of a Pi 5' 'once /files; once /together' 'files: all fine.*all programs are done' $(slot once)
}
card_fails() {
  card fails 64
  kernel=trying check_now 'a card that fails now and then, and then for good' 'once /files fail' 'failing: all fine.*all programs are done' $(slot fails) -m 1024
  kernel=trying check_now 'what it had before is there afterwards' 'once /files failed' 'failed: all fine' $(slot fails)
}
slow=2147483648040 # 500 us for a request and 40 us for a page: a card that takes time, which the emulator's does not
card_crowd() { # more in use than the memory for files holds
  card crowd 256
  part() { kernel=trying check_now "$1" "once /crowd $2" "crowd: fine" $(slot crowd) -m 512 "${@:3}"; }
  part 'files fill the memory for them' 'make 4095'
  part 'a write keeps the rest of a page that went from memory meanwhile' rest
  part 'and so has the card' look
  part 'a write that fails shows nobody what was in that memory' 'stale' -smp 1 -icount shift=0
  part 'one fsync is soon done beside readers that never stop' "beside $slow" -smp 1 -icount shift=0
  kernel=trying never='it went on' check_now 'all of 600 files are kept when sync is back: the kernel is broken then' "once /crowd many $slow" 'starts again after a mistake: on purpose' $(slot crowd) -m 512 -smp 1 -icount shift=0
  part 'and they are there' 'counted'
  part 'sync comes back while 600 files change all the time' "always $slow" -smp 1 -icount shift=0
  part 'sync waits for a page that changed again on its way' "late 42949672960000" -smp 1 -icount shift=0
  part 'no room is said beside one who goes on to write' pieces
  part 'readers go on when the card takes nothing more' 'refused'
  for command in 'long' 'folder' 'pieces'; do kernel=emulated visit_now "once /crowd $command" $(slot crowd); done
}
card_partition() { # one that belongs to others is never written to
  card part 32 'something else'
  python3 - "$out/part" <<< 'import sys, struct
f = open(sys.argv[1], "r+b")
f.seek(20 << 20); f.write(b"others" * 100000)
f.seek(446); f.write(struct.pack("<8sII8sII", bytes(8), 2048, 1000, bytes(8), 8192, 32768) + bytes(32) + b"\x55\xaa")'
  before=$(cksum < "$out/part")
  kernel=trying check_now 'a card without a place for files' 'once /files look' 'no files are kept: there is no place.*all programs are done' $(slot part)
  if [ "$before" = "$(cksum < "$out/part")" ]; then echo 'ok   and nothing was written to it'; else echo 'FAIL the card of others was written to'; fi
  printf BUDDYNEW | dd of="$out/part" bs=1M seek=4 conv=notrunc status=none
  rest() { cat <(head -c 4M "$out/part") <(tail -c +$(((20 << 20) + 1)) "$out/part") | cksum; }
  before=$(rest)
  kernel=trying check_now 'a part of a card' 'once /files' 'of 1[45] MB are free.*files: all fine.*all programs are done' $(slot part)
  if [ "$before" = "$(rest)" ]; then echo 'ok   and nothing beside it was written to'; else echo 'FAIL something beside that part was written to'; fi
  printf xx | dd of="$out/part" bs=1 seek=$((4 * 1048576 + 10)) conv=notrunc status=none
  before=$(cksum < "$out/part")
  kernel=trying check_now 'a damaged card is told of, and left as it is' 'once /files look' 'what is on the memory card is damaged.*all programs are done' $(slot part)
  [ "$before" = "$(cksum < "$out/part")" ] || echo 'FAIL the damaged card was written to'
}
card_cut() {
  card cut 32
  last=0
  for round in 1 2 3 4 5 6 7 8; do
    said=$(signal=KILL most=$((2 + RANDOM % 3)).$((RANDOM % 1000)) kernel=trying start "once /files torture $RANDOM" $(slot cut) 2>&1 | tr -d '\0\r' || true)
    said_kept=$(grep -a '^kept [0-9]*$' <<< "$said" | tail -1 | cut -d' ' -f2)
    last=${said_kept:-$last}
    said=$said$(kernel=trying start 'once /files look' $(slot cut) | tr -d '\0\r' || true)
    found=$(sed -n 's/^found \([0-9]*\),.*/\1/p' <<< "$said")
    if [ "${found:-0}" -lt "$last" ] || grep -q 'wrong\|NOT AS\|a mistake' <<< "$said"; then echo "FAIL a cut of the power: $last were kept, ${found:-none} are there"; echo "$said"; return; fi
  done
  if [ "$last" -gt 0 ]; then echo "ok   the power goes in the middle of writing, 8 times: all $last that were kept are there"; else echo 'FAIL nothing was written before the power went'; echo "$said"; fi
}
most_jobs=$((($(nproc) + 1) / 2)) # each has four processors: more at once take turns on the real ones and only wait
# Several emulators at once. What each has to say comes at the end, in order.
beside() {
  [[ $* =~ ${only:-} ]] || return 0
  while [ "$(jobs -rp | wc -l)" -ge "$most_jobs" ]; do wait -n || true; done
  count=$((count + 1))
  "$@" > "$out/said$(printf %03d $count)" 2>&1 &
}
check() { beside check_now "$@"; }
check_now() { # <what is tried> <command line> <what it must say> <more for the emulator>...
  name=$1 command=$2 must=$3
  shift 3
  said=$(start "$command" "$@" | tr -d '\0\r' || true)
  if tr '\n' '|' <<< "$said" | grep -qaE "$must" && ! grep -qaE "STILL HERE|LOST|${never:-a mistake}" <<< "$said"; then echo "ok   $name"; else echo "FAIL $name"; echo "$said"; fi
}
# Programs that do what they may not. Each is stopped, and the kernel goes on until all are done.
stopped() { check "$1" "once bad $2 <input" "$3"; }
stopped 'follows a null pointer' 1 'nothing at 0x0'
stopped 'writes to the kernel' 2 'no right at'
stopped 'hands the kernel its own addresses' 3 'ended: with 0'
stopped 'runs its stack' 4 'no right at'
stopped 'writes to its code' 5 'no right at'
stopped 'takes all memory' 6 'memory runs out'
stopped 'switches interrupts off' 7 'a bad instruction'
stopped 'reads a register of the kernel' 8 'a bad instruction'
stopped 'never stops calling itself' 9 'nothing at'
stopped 'makes a page writable that all programs share' 11 'shared pages writable: -1 -1'
# Programs that do what they should.
for seed in 1 2 3; do check "memory comes, moves and goes at random, $seed" "once bad 10 $seed" '60000 fine'; done
most_jobs=1 # these look at the time, so nothing may run beside them
check 'programs and threads wait for one another' 'once waits' '\|right'
check 'who sleeps is back soon beside threads that only compute' 'once turns' '\|soon'
for look in 1 2 3; do check "on one processor a sleeper comes back beside eight busy threads, $look" 'once waits' '\|right' -smp 1; done
# How it is doing. The emulator has no sensor for the heat, so its tree says that one is where it has other memory.
check 'a Spoke sees how busy, how full and how old the machine is' 'once /health none 2048' 'health: all fine'
kernel=trying check 'and so with a kernel that looks after itself' 'once /health none 2048' 'health: all fine'
"${QEMU:-qemu-system-aarch64}" -M "virt,gic-version=2,highmem-ecam=off,dumpdtb=$out/hot.dtb" -cpu cortex-a72 -smp 4 -m 2048 -nic none 2> /dev/null
fdtput -pt s "$out/hot.dtb" /avs-monitor@4000000/thermal compatible brcm,bcm2711-thermal
fdtput -t x "$out/hot.dtb" /avs-monitor@4000000 reg 0 4000000 0 f00
fdtput -pt x "$out/hot.dtb" /thermal-zones/cpu-thermal coefficients fffffdda 6ddd0
hot() {
  python3 -c 'import sys; open(sys.argv[1], "wb").write(int(sys.argv[2], 16).to_bytes(4, "little"))' "$out/says$3" "$3"
  check "$1" "once /health $2 2048" 'health: all fine' -dtb "$out/hot.dtb" -device "loader,file=$out/says$3,addr=0x4000200,force-raw=on"
}
hot 'and how hot it is' 61.7 0x102c2
hot 'a sensor that does not know makes no number' broken 0x2c2
hot 'nor does one that says what cannot be' broken 0x10000
if "${QEMU:-qemu-system-aarch64}" -M help | grep -q raspi4b; then
  # Its sensor came to the emulator after version 10, which says in the tree that it has none.
  if grep -qa bcm2838-thermal "$(command -v "${QEMU:-qemu-system-aarch64}")"; then there='25.3 1984'; else there='none 960'; fi
  board=pi4 check 'Raspberry Pi 4: how it is doing' "once /health $there" 'health: all fine'
fi
wait
most_jobs=$((($(nproc) + 1) / 2))
# Other machines. The kernel is the same file, but for the one that starts elsewhere.
board() { if "$out/boards" "$@"; then echo "ok   reads the device trees of Raspberry Pi $1"; else echo "FAIL the device trees of Raspberry Pi $1"; fi; }
beside board 4 "$out"/bcm2711*
beside board 5 "$out"/bcm2712*
slot_starts() { if said=$("$out/slot" 2>&1); then echo 'ok   the slot of a Raspberry Pi 5 and a CM4 starts, stops and says what is in it'; else echo 'FAIL the slot of a Raspberry Pi'; echo "$said"; fi; }
beside slot_starts
rp1_works() { if said=$("$out/rp1" 2>&1); then echo 'ok   the network card of a Raspberry Pi 5 sends and receives, and comes back after every fault'; else echo 'FAIL the network card of a Raspberry Pi 5'; echo "$said"; fi; }
beside rp1_works
ready='4 processors are ready.*all programs are done'
kernel=moved extra=,virtualization=on check 'another address, and started as a Raspberry Pi 5 does it' 'once /together' "$ready"
# What starts the kernel may leave more switched on above it than Linux's rules promise: here, that a look at the
# debugging registers goes up there, where nobody answers.
aarch64-linux-gnu-gcc -c -x assembler -o "$out/before.o" - <<< $'mov x1, #0x200\nmsr mdcr_el2, x1\nisb\nadr x1, . + 4084\nbr x1\n.balign 4096'
aarch64-linux-gnu-objcopy -O binary "$out/before.o" "$out/before"
cat "$out/before" "$out/kernel" > "$out/trapped"
kernel=trapped extra=,virtualization=on check 'started above the kernel with traps left on' 'once /together' "$ready"
# Or an interrupt that no driver here answers: the other timer, switched on and asking.
aarch64-linux-gnu-gcc -c -x assembler -o "$out/on.o" - <<< $'mov x1, #0x08000000\nmov w2, #0x40000000\nstr w2, [x1, #0x100]\nmsr cntp_cval_el0, xzr\nmov x2, #1\nmsr cntp_ctl_el0, x2\nisb\nadr x1, 1f\nbr x1\n.balign 4096\n1:'
aarch64-linux-gnu-objcopy -O binary "$out/on.o" "$out/on"
cat "$out/on" "$out/kernel" > "$out/left_on"
kernel=left_on extra=,virtualization=on check 'started with an interrupt left on that has no driver' 'once /together' "$ready"
extra=,memory-backend=m check '16 GB of memory, most of it above 4 GB' 'once bad 10 1; once /together' ' MB of memory, 1[56][0-9]* MB free.*'"$ready" -m 16G -object memory-backend-ram,id=m,size=16G,reserve=off
check 'memory in two pieces, and little of it' 'once bad 6; once bad 10 1' "$ready" -m 384 -object memory-backend-ram,id=a,size=256M -object memory-backend-ram,id=b,size=128M -numa node,memdev=a -numa node,memdev=b
python3 "$here/pack.py" "$out/few" bad="$out/bad"
files=few never='STILL' check 'too little memory for its lists: it says so and writes over nothing' 'once bad 3' "no piece of memory is large enough for the kernel's lists" -m 8
if "${QEMU:-qemu-system-aarch64}" -M help | grep -q raspi4b; then
  export board=pi4
  check 'Raspberry Pi 4: programs, threads and timers' 'once /together; once waits' "$ready"
  kernel=trying check 'Raspberry Pi 4: random calls' 'once /fuzz 8; once /fuzz 8' "$ready"
  kernel=trying again= never='it went on' most=6 check 'Raspberry Pi 4: starts again by itself after a mistake' 'once broken 3' 'last start ended in a mistake, 2 in a row: .*on purpose'
  other_numbers() {
    for i in 1 2; do start 'once random' | tr -d '\0\r' | grep -a '^random: ' || echo "none $i"; done > "$out/numbers"
    if [ "$(grep -a '^random: ' "$out/numbers" | sort -u | wc -l)" = 2 ]; then echo 'ok   Raspberry Pi 4: other random numbers at every start'; else echo 'FAIL random numbers'; cat "$out/numbers"; fi
  }
  beside other_numbers
  # Its network card came to the emulator with version 11.
  if grep -qa bcm2838-genet "$(command -v "${QEMU:-qemu-system-aarch64}")"; then network; else echo 'skip the network card of a Raspberry Pi 4: this emulator does not play it'; fi
  export board=
else
  echo 'skip Raspberry Pi 4: this emulator does not play one'
fi
network
beside library
check 'a program ends while another processor still gives back memory' 'once space all 100000 600000' 'STILL RUNNING'
check 'a wake-up is not taken by another program' 'once words' 'all woke'
for cpu in cortex-a72 cortex-a76; do cpu=$cpu check "programs are ended while their threads begin to wait, $cpu" 'once killed 60; once killed 60' 'all killed'; done
cpu=cortex-a76 check 'programs run as fast as under Linux on the processor of a Pi 5' 'once ahead' 'ahead: 1000 1000 1000 1000'
check 'what goes through a pipe comes out as it went in' 'once copies' 'copies: [0-9]{4} tried, 0 wrong'
check 'a mistake in the middle of a call reaches the handler' 'once undone' 'handled'
for how in 1 2 3 4 5 6; do check "much memory at once, $how" "once long $how" '\|fine'; done
check 'a program in Go, with children, threads and timers' 'once /together' 'all fine'
check 'all of them side by side, while one takes all memory' 'once /together; once /together; once waits; once bad 10 4; once bad 6' 'all programs are done'
check 'random calls' 'once /fuzz 40' '40 children'
most=5 check 'a program that fails starts again, later each time' 'bad 1' 'starts again in 400 ms'
# One instruction is one nanosecond here, so the number is the same on every computer. Only when the computer is busy may
# the clock jump in the middle of a visit: then a second look decides.
visit() { beside visit_now "$1"; }
visit_now() { # <command line> <more for the emulator>...
  for look in 1 2; do
    said=$(start "$@" -smp 1 -icount shift=0 | tr -d "\0\r" || true)
    took=$(sed -n 's/.*visit to the kernel took \([0-9]*\) us.*/\1/p' <<< "$said")
    [ "${took:-9999}" -gt 250 ] || break
  done
  if [ "${took:-9999}" -le 250 ] && ! grep -q "wrong at\|NOT AS\|^WRONG" <<< "$said"; then echo "ok   nobody waits longer than $took us for the kernel: $1"; else echo "FAIL the kernel was busy for $took us: $1"; echo "$said"; fi
}
wait
most_jobs=$(nproc)
for command in 'once waits' 'once /together' 'once bad 10 1' 'once bad 6' 'once long 1' 'once long 2' 'once long 3' 'once long 4' 'once long 5' 'once long 6' 'once /health none 2048 1'; do visit "$command"; done
export kernel=emulated
wire= visit 'once /net fast 50'
visit 'once /net heavy'
wire='crowd short large flood finish' visit 'once /net serves'
export kernel=
wait
most_jobs=$((($(nproc) + 1) / 2))
# The AI chip, driven by a program. The kernel that is there to be broken also keeps its memory out of the caches.
if "${QEMU:-qemu-system-aarch64}" -device help 2>&1 | grep -q '"vfio-user-pci"'; then
  faults='Hangs@3 Breaks@6 Hot@9 HangsLate@12 Gone@15 Warns@20'
  for cpu in cortex-a72 cortex-a76; do
    export cpu
    kernel=trying beside chip "$faults" check_now "the AI chip: each of its faults is seen and mended, $cpu" 'once /drive 30 5' 'drive: 30 pictures.*drive: fine'
    kernel=trying beside chip '' check_now "the AI chip: programs that ask wrongly, or are ended at any moment, $cpu" 'once /card 80; once /fuzz 8' 'card: as it should be.*all programs are done'
  done
  export cpu=
  kernel=trying beside chip '' check_now 'the AI chip: when it does not answer, only its own program ends' 'once /card silent' 'fine after it was silent.*all programs are done'
  kernel=trying extra=,virtualization=on beside chip '' check_now 'the AI chip: it is pulled out and put back' 'once /card pulled' 'fine after it was pulled.*all programs are done'
  kernel=trying extra=,virtualization=on beside chip '' check_now 'the AI chip: its silence is heard only after its program has ended' 'once /card sleeps; once /card late' 'out, and late.*the other one lives on.*all programs are done'
  kernel=emulated beside chip '' check_now 'the AI chip: one program after another has it' 'once /drive 100 0; once /fuzz 3' 'drive: fine.*all programs are done'
  for one in 20 300; do kernel=trying beside chip '' check_now "the AI chip, one page in $one refused" "once /fuzz 3 $one; once /card 40; once /card 40; once /drive 50 0" 'all programs are done'; done
  for command in 'once /card' 'once /drive 20 0'; do kernel=emulated beside chip '' visit_now "$command"; done
  wait
else
  echo 'skip the AI chip: this emulator does not take a card that another program plays'
fi
# Files on a memory card. QEMU's Raspberry Pi has none that works, so it is on the bus of the other machine: the same
# standard, the same driver.
card() { # <name> <megabytes, a power of two> [<what stands at its start>]
  truncate -s 0 "$out/$1" && truncate -s "$2M" "$out/$1" && printf %s "${3-BUDDYNEW}" | dd of="$out/$1" conv=notrunc status=none
}
slot() { echo "-device sdhci-pci,sd-spec-version=3,capareg=0x157834b4 -drive id=card,if=none,format=raw,file=$out/$1 -device sd-card,drive=card"; }
beside store
beside card_once
beside card_fails
beside card_crowd
beside card_partition
beside card_cut
for one in 0 300; do card "random$one" 32; kernel=trying check "random calls with files, one page in $one refused" "once /fuzz 3 $one 5; once /fuzz 3 $one 5" 'MB are free, .*all programs are done' $(slot "random$one"); done
wait
card quick 32
kernel=emulated visit_now 'once /files' $(slot quick) > "$out/said998"
# Mistakes of the kernel itself: it starts again and says why, whatever state it was in.
broken() { kernel=trying again= never='it went on' most=${4:-4} check "the kernel $1" "once broken $2" "last start ended in a mistake, 2 in a row: .*$3"; }
broken 'never comes back from a call: another processor notices' 1 'in call 9001 for 5.*kernel is stuck' 15
broken 'runs out of stack' 2 'the stack is too short'
broken 'gives up' 3 'in call 9003.*on purpose'
broken 'writes to its own code' 4 'address 0xffffffffc00'
broken 'makes a second mistake while it tells of the first' 6 'in call 9006'
cpu=cortex-a76 broken 'follows the address of a program by mistake, on the processor of a Pi 5' 5 'in call 9005.*trap 4'
# The kernel looks through its own lists on every visit: nothing is lost, and nobody waits unseen.
for cpu in cortex-a72 cortex-a76; do
  export cpu
  kernel=trying check "its lists stay right, $cpu" 'once waits; once /together; once words; once killed 40' 'all programs are done'
  kernel=trying check "random calls from four programs at once, $cpu" 'once /fuzz 8; once /fuzz 8; once /fuzz 8; once /fuzz 8' 'all programs are done'
  for one in 20 300 5000; do kernel=trying check "one page in $one is refused, $cpu" "once /fuzz 8 $one; once /fuzz 8 $one; once /together; once waits" 'all programs are done'; done
done
wait
cat "$out"/said*
! grep -qa '^FAIL' "$out"/said*
