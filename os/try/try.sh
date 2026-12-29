#!/bin/bash
# Starts the kernel in an emulator with programs that misbehave, and checks that each is stopped and the kernel goes on.
# Needs: qemu-system-aarch64, aarch64-linux-gnu-gcc, and Rust with the target aarch64-unknown-none-softfloat and llvm-tools.
#   try.sh                          the checks
#   try.sh "<program> <arguments> <<input>" <name>=<file>...   one program of your own, with the files it needs
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
(cd "$here/../kernel" && cargo build --release --quiet)
"$(find "$(rustc --print sysroot)" -name llvm-objcopy | head -1)" -O binary "$here/../kernel/target/aarch64-unknown-none-softfloat/release/buddy-kernel" "$out/kernel"
start() {
  timeout 120 qemu-system-aarch64 -M virt,gic-version=2 -cpu cortex-a72 -smp 4 -m 2048 -nographic -no-reboot -kernel "$out/kernel" -initrd "$out/files" -append "$1" < /dev/null
}
if [ $# -gt 0 ]; then
  command=$1
  shift
  python3 "$here/pack.py" "$out/files" "$@"
  start "$command"
  exit
fi
aarch64-linux-gnu-gcc -static -O1 -w -o "$out/bad" "$here/bad.c"
python3 "$here/pack.py" "$out/files" bad="$out/bad" input="$here/bad.c"
failed=0
check() { # <arguments> <what it must say>
  said=$(start "once bad $1 <input" | tr -d '\r')
  if grep -q "$2" <<< "$said" && ! grep -qE 'STILL HERE|panic' <<< "$said"; then echo "ok   $1"; else echo "FAIL $1"; echo "$said"; failed=1; fi
}
check 1 'nothing at 0x0'          # follows a null pointer
check 2 'no right at'                # writes to the kernel
check 3 'ended: with 0'              # hands the kernel its own addresses
check 4 'no right at'                # runs its stack
check 5 'no right at'                # writes to its code
check 6 'memory runs out'             # takes all memory
check 7 'a bad instruction'                # switches interrupts off
check 8 'a bad instruction'                # reads a register of the kernel
check 9 'nothing at'              # never stops calling itself
check 11 'shared pages writable: -1 -1' # makes a file's page writable
for seed in 1 2 3; do check "10 $seed" '60000 fine'; done # memory comes, moves and goes at random
exit $failed
