#!/bin/sh
# Builds all that try.py needs: prepare.sh <arch> <folder>. In it are a disk with a good system, s100, and new ones: s200 is good
# too, s201 has a damaged kernel, s202 an init that ends at once, s203 one that hangs, and s204 never shows that it works.
set -eu
arch=$1 out=$(mkdir -p "$2" && cd "$2" && pwd)
os=$(cd "$(dirname "$0")/.." && pwd)
case $arch in arm64) chip=aarch64 ;; x86_64) chip=x86_64 ;; esac
[ -f "$out/kernel/kernel" ] || sh "$os/kernel/build.sh" "$arch" "$out/kernel"
[ -f "$out/tools/mke2fs" ] || sh "$os/image/tools.sh" "$arch" "$out/tools"
(cd "$os/try/program" && cargo build -q --release --locked --target $chip-unknown-linux-musl)
stand_in=$os/try/program/target/$chip-unknown-linux-musl/release/program
mkdir -p "$out/programs"
cp "$stand_in" "$out/programs/buddy-spoke"
one() { sh "$os/image/system.sh" "$arch" "$1" "$out/kernel" "$out/tools" "$out/programs" "$out"; }
one 100
one 200
one 300 2> /dev/null
again() { tar --format=ustar --owner=0 --group=0 -cf "$out/$1.tar" -C "$out" id -C "$out/$1" $(ls "$out/$1"); }
echo s201 > "$out/id" && cp -r "$out/s200" "$out/s201"
dd if=/dev/urandom of="$out/s201/kernel" bs=64k seek=1 count=20 conv=notrunc status=none
again s201
INIT=/bin/true one 202 2> /dev/null
INIT=$stand_in one 203 2> /dev/null
WORDS=trial=20 one 204 2> /dev/null
BOOT=${BOOT:-96} sh "$os/image/disk.sh" "$arch" "$out/s100" "$out/disk.img"
case $arch in
arm64) cp /usr/share/AAVMF/AAVMF_CODE.no-secboot.fd "$out/code" && cp /usr/share/AAVMF/AAVMF_VARS.fd "$out/vars" ;;
x86_64) cp /usr/share/OVMF/OVMF_CODE_4M.fd "$out/code" && cp /usr/share/OVMF/OVMF_VARS_4M.fd "$out/vars" ;;
esac
rm -rf "$out"/s[0-9]*[0-9]
