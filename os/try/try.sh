#!/bin/bash
# Starts the kernel in an emulator with programs that misbehave, and checks that each is stopped and the kernel goes on.
# Needs: qemu-system-aarch64, aarch64-linux-gnu-gcc, Go, python3 and rustup, which gets the right Rust by itself.
#   try.sh                          the checks
#   try.sh "<program> <arguments> <<input>" <name>=<file>...   one program of your own, with the files it needs
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
(cd "$here/../kernel" && cargo build --release --quiet)
"$(find "$(cd "$here/../kernel" && rustc --print sysroot)" -name llvm-objcopy | head -1)" -O binary "$here/../kernel/target/aarch64-unknown-none-softfloat/release/buddy-kernel" "$out/kernel"
start() { # <command line of the kernel> <more for the emulator>...
  command=$1
  shift
  timeout "${most:-120}" qemu-system-aarch64 -M virt,gic-version=2 -cpu cortex-a72 -smp 4 -m 2048 -nic none -nographic -no-reboot -kernel "$out/kernel" -initrd "$out/files" -append "$command" "$@" < /dev/null
}
if [ $# -gt 0 ]; then
  command=$1
  shift
  python3 "$here/pack.py" "$out/files" "$@"
  start "$command"
  exit
fi
for c in bad waits fuzz space long undone words; do aarch64-linux-gnu-gcc -static -O1 -w -o "$out/$c" "$here/$c.c"; done
(cd "$here/together" && GOARCH=arm64 CGO_ENABLED=0 go build -o "$out/together" .)
python3 -c 'import sys; [sys.stdout.buffer.write(bytes([i % 251]) * 4096) for i in range(16384)]' > "$out/many"
python3 "$here/pack.py" "$out/files" many="$out/many" bad="$out/bad" waits="$out/waits" fuzz="$out/fuzz" space="$out/space" long="$out/long" undone="$out/undone" words="$out/words" together="$out/together" input="$here/bad.c"
failed=0
check() { # <what is tried> <command line> <what it must say> <more for the emulator>...
  name=$1 command=$2 must=$3
  shift 3
  said=$(start "$command" "$@" | tr -d '\0\r' || true)
  if grep -qa "$must" <<< "$said" && ! grep -qaE 'STILL HERE|after a mistake' <<< "$said"; then echo "ok   $name"; else echo "FAIL $name"; echo "$said"; failed=1; fi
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
check 'programs and threads wait for one another' 'once waits' '^right'
check 'a program ends while another processor still gives back memory' 'once space all 100000 600000' 'STILL RUNNING'
check 'a wake-up is not taken by another program' 'once words' 'all woke'
check 'a mistake in the middle of a call reaches the handler' 'once undone' 'handled'
for how in 1 2 3 4 5 6; do check "much memory at once, $how" "once long $how" '^fine'; done
check 'a program in Go, with children, threads and timers' 'once /together' 'all fine'
check 'all of them side by side, while one takes all memory' 'once /together; once /together; once waits; once bad 10 4; once bad 6' 'all programs are done'
most=300 check 'random calls' 'once /fuzz 40' '40 children'
most=5 check 'a program that fails starts again, later each time' 'bad 1' 'starts again in 400 ms'
# One instruction is one nanosecond here, so the number is the same on every computer.
visit() {
  said=$(start "$1" -smp 1 -icount shift=0 | tr -d "\0\r" || true)
  took=$(sed -n 's/.*visit to the kernel took \([0-9]*\) us.*/\1/p' <<< "$said")
  if [ "${took:-9999}" -le 250 ]; then echo "ok   nobody waits longer than $took us for the kernel: $1"; else echo "FAIL the kernel was busy for $took us: $1"; echo "$said"; failed=1; fi
}
for command in 'once waits' 'once /together' 'once bad 10 1' 'once bad 6' 'once long 1' 'once long 2' 'once long 3' 'once long 4' 'once long 5' 'once long 6'; do visit "$command"; done
exit $failed
