#!/bin/bash
# Starts the kernel in an emulator with programs that misbehave, and checks that each is stopped and the kernel goes on.
# Needs: qemu-system-aarch64, aarch64-linux-gnu-gcc, Go, python3 and rustup, which gets the right Rust by itself.
#   try.sh                          the checks
#   try.sh "<program> <arguments> <<input>" <name>=<file>...   one program of your own, with the files it needs
set -euo pipefail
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
  timeout -k 5 "${most:-60}" qemu-system-aarch64 -M virt,gic-version=2 -cpu "${cpu:-cortex-a72}" -smp 4 -m 2048 -nic none -nographic ${again--no-reboot} -kernel "$out/${kernel:-kernel}" -initrd "$out/files" -append "$command" "$@" < /dev/null
}
if [ $# -gt 0 ]; then
  command=$1
  shift
  python3 "$here/pack.py" "$out/files" "$@"
  start "$command"
  exit
fi
build trying --features try --config profile.release.overflow-checks=true --config profile.release.debug-assertions=true # the same kernel, with ways to break it and a check of its own lists on every visit
for c in bad waits fuzz space long undone words broken killed turns; do aarch64-linux-gnu-gcc -static -O1 -w -o "$out/$c" "$here/$c.c"; done
(cd "$here/together" && GOARCH=arm64 CGO_ENABLED=0 go build -o "$out/together" .)
python3 -c 'import sys; [sys.stdout.buffer.write(bytes([i % 251]) * 4096) for i in range(16384)]' > "$out/many"
python3 "$here/pack.py" "$out/files" many="$out/many" bad="$out/bad" waits="$out/waits" fuzz="$out/fuzz" space="$out/space" long="$out/long" undone="$out/undone" words="$out/words" broken="$out/broken" killed="$out/killed" turns="$out/turns" together="$out/together" input="$here/bad.c"
count=0
most_jobs=$((($(nproc) + 1) / 2)) # each has four processors: more at once take turns on the real ones and only wait
# Several emulators at once. What each has to say comes at the end, in order.
beside() {
  while [ "$(jobs -rp | wc -l)" -ge "$most_jobs" ]; do wait -n || true; done
  count=$((count + 1))
  "$@" > "$out/said$(printf %03d $count)" 2>&1 &
}
check() { beside check_now "$@"; }
check_now() { # <what is tried> <command line> <what it must say> <more for the emulator>...
  name=$1 command=$2 must=$3
  shift 3
  said=$(start "$command" "$@" | tr -d '\0\r' || true)
  if grep -qaE "$must" <<< "$said" && ! grep -qaE "STILL HERE|LOST|${never:-a mistake}" <<< "$said"; then echo "ok   $name"; else echo "FAIL $name"; echo "$said"; fi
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
check 'programs and threads wait for one another' 'once waits' '^right'
check 'who sleeps is back soon beside threads that only compute' 'once turns' '^soon'
wait
most_jobs=$((($(nproc) + 1) / 2))
check 'a program ends while another processor still gives back memory' 'once space all 100000 600000' 'STILL RUNNING'
check 'a wake-up is not taken by another program' 'once words' 'all woke'
for cpu in cortex-a72 cortex-a76; do cpu=$cpu check "programs are ended while their threads begin to wait, $cpu" 'once killed 60; once killed 60' 'all killed'; done
check 'a mistake in the middle of a call reaches the handler' 'once undone' 'handled'
for how in 1 2 3 4 5 6; do check "much memory at once, $how" "once long $how" '^fine'; done
check 'a program in Go, with children, threads and timers' 'once /together' 'all fine'
check 'all of them side by side, while one takes all memory' 'once /together; once /together; once waits; once bad 10 4; once bad 6' 'all programs are done'
most=300 check 'random calls' 'once /fuzz 40' '40 children'
most=5 check 'a program that fails starts again, later each time' 'bad 1' 'starts again in 400 ms'
# One instruction is one nanosecond here, so the number is the same on every computer. Only when the computer is busy may
# the clock jump in the middle of a visit: then a second look decides.
visit() { beside visit_now "$1"; }
visit_now() {
  for look in 1 2; do
    said=$(start "$1" -smp 1 -icount shift=0 | tr -d "\0\r" || true)
    took=$(sed -n 's/.*visit to the kernel took \([0-9]*\) us.*/\1/p' <<< "$said")
    [ "${took:-9999}" -gt 250 ] || break
  done
  if [ "${took:-9999}" -le 250 ]; then echo "ok   nobody waits longer than $took us for the kernel: $1"; else echo "FAIL the kernel was busy for $took us: $1"; echo "$said"; fi
}
wait
most_jobs=$(nproc)
for command in 'once waits' 'once /together' 'once bad 10 1' 'once bad 6' 'once long 1' 'once long 2' 'once long 3' 'once long 4' 'once long 5' 'once long 6'; do visit "$command"; done
wait
most_jobs=$((($(nproc) + 1) / 2))
# Mistakes of the kernel itself: it starts again and says why, whatever state it was in.
broken() { kernel=trying again= never='it went on' most=${4:-4} check "the kernel $1" "once broken $2" "last start ended in a mistake, 2 in a row: .*$3"; }
broken 'never comes back from a call: another processor notices' 1 'in call 9001 for 5.*kernel is stuck' 15
broken 'runs out of stack' 2 'the stack is too short'
broken 'gives up' 3 'in call 9003.*on purpose'
broken 'writes to its own code' 4 'address 0xffffff8040200000'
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
