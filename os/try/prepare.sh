#!/bin/sh
# Builds all that try.py needs: prepare.sh <arch> <folder>. In it are a disk with a good system, s100, and new ones: s200 is good
# too, s210 brings new keys, s220 has a stand-in for the database too, s201 has a damaged kernel, s202 an init that ends at once, s203 one that hangs, and s204 never shows that it works.
set -eu
arch=$1 out=$(mkdir -p "$2" && cd "$2" && pwd)
os=$(cd "$(dirname "$0")/.." && pwd)
case $arch in arm64) chip=aarch64 ;; x86_64) chip=x86_64 ;; esac
. "$os/try/keys.sh"
[ -f "$out/kernel/kernel" ] || sh "$os/kernel/build.sh" "$arch" "$out/kernel"
[ -f "$out/tools/mke2fs" ] || sh "$os/image/tools.sh" "$arch" "$out/tools"
(cd "$os/try/program" && cargo build -q --release --locked --target $chip-unknown-linux-musl)
stand_in=$os/try/program/target/$chip-unknown-linux-musl/release/program
rm -rf "$out/programs-db"
mkdir -p "$out/programs/bin"
cp "$stand_in" "$out/programs/bin/buddy-spoke"
# Real machines have a clock in the processor that Linux trusts. It does not trust the emulator's, compares it all the time, and in
# that can stand still for ever (watchdog_check_skew in Linux 7.3, while the clock that it asks is being changed).
[ "$arch" != x86_64 ] || export WORDS="tsc=reliable ${WORDS:-}"
one() { sh "$os/image/system.sh" "$arch" "$1" "$out/kernel" "$out/tools" "$out/programs" "$out"; }
one 100
# The same sources make the same system, byte for byte, also a while later.
sleep 3
sh "$os/image/system.sh" "$arch" 100 "$out/kernel" "$out/tools" "$out/programs" "$out/again" 2> /dev/null
cmp "$out/s100" "$out/again/s100" || { echo "s100 is not the same when built again" >&2; exit 1; }
WORDS="${WORDS:-} console=ttyNONE0" one 200 # many boards have no such port at all
one 300 2> /dev/null
mkdir -p "$out/broken"
cp "$out"/kernel/* "$out/broken/"
dd if=/dev/urandom of="$out/broken/kernel" bs=64k seek=1 count=20 conv=notrunc status=none
SEALED=$out/kernel/kernel sh "$os/image/system.sh" "$arch" 201 "$out/broken" "$out/tools" "$out/programs" "$out" 2> /dev/null
INIT=/bin/true one 202 2> /dev/null
INIT=$stand_in one 203 2> /dev/null
WORDS="trial=20 ${WORDS:-}" one 204 2> /dev/null
# For the trial of new keys: built with the next key alone, and signed with the spare.
# For the trial of programs that stand still: with a stand-in for the database too.
cp -a "$out/programs/." "$out/programs-db"
cp "$stand_in" "$out/programs-db/bin/buddy-db"
sh "$os/image/system.sh" "$arch" 220 "$out/kernel" "$out/tools" "$out/programs-db" "$out" 2> /dev/null
(export BUDDY_TRIAL_KEY="$(public next)" SIGN="$out/spare.pem" && one 210 2> /dev/null)
PLACE=${PLACE:-48} sh "$os/image/disk.sh" "$arch" "$out/s100" "$out/disk.img"
case $arch in
arm64) cp /usr/share/AAVMF/AAVMF_CODE.no-secboot.fd "$out/code" && cp /usr/share/AAVMF/AAVMF_VARS.fd "$out/vars" ;;
x86_64) cp /usr/share/OVMF/OVMF_CODE_4M.fd "$out/code" && cp /usr/share/OVMF/OVMF_VARS_4M.fd "$out/vars" ;;
esac
