#!/bin/sh
# Builds all that hub.py needs: prepare-hub.sh <arch> <folder>. In it is a disk with a hub's system, s100, and new ones: s200 is
# good too, in s300 the app ends at once, and in s400 the database. Beside the app runs the stand-in of the other trials (program/), which can ask the
# database and init; nothing else differs from what a home gets.
set -eu
arch=$1 out=$(mkdir -p "$2" && cd "$2" && pwd)
os=$(cd "$(dirname "$0")/.." && pwd)
case $arch in arm64) chip=aarch64 ;; x86_64) chip=x86_64 ;; esac
. "$os/try/keys.sh"
[ -f "$out/kernel/kernel" ] || sh "$os/kernel/build.sh" "$arch" "$out/kernel"
[ -f "$out/tools/mke2fs" ] || sh "$os/image/tools.sh" "$arch" "$out/tools"
[ -d "$out/hub/bin" ] || sh "$os/hub/build.sh" "$arch" "$out/hub"
[ "$arch" != x86_64 ] || export WORDS="tsc=reliable ${WORDS:-}" # see prepare.sh
(cd "$os/try/program" && cargo build -q --release --locked --target $chip-unknown-linux-musl)
(cd "$os/try/stick" && cargo build -q --release --locked) # for the trial "zigbee": it runs here, not there
work=$(mktemp -d "$out/work.XXXX")
trap 'rm -rf "$work"' EXIT
cp -a "$out/hub/." "$work/hub"
cp "$os/try/program/target/$chip-unknown-linux-musl/release/program" "$work/hub/bin/buddy-spoke"
mkdir -p "$work/bad/bin"
cp "$work/hub/bin/buddy-spoke" "$work/hub/bin/buddy-db" "$work/bad/bin/"
cp "$work/hub/bin/buddy-db" "$work/bad/bin/buddy-vision"
cp -a "$work/hub" "$work/bad2"
cp "$work/hub/bin/pg_basebackup" "$work/bad2/bin/buddy-db"
one() { sh "$os/image/system.sh" "$arch" "$1" "$out/kernel" "$out/tools" "$2" "$out"; }
one 100 "$work/hub" &
one 200 "$work/hub" 2> /dev/null &
WORDS="trial=40 ${WORDS:-}" one 300 "$work/bad" 2> /dev/null
WORDS="trial=240 ${WORDS:-}" one 400 "$work/bad2" 2> /dev/null
wait
PLACE=${PLACE:-400} sh "$os/image/disk.sh" "$arch" "$out/s100" "$out/disk.img"
case $arch in
arm64) cp /usr/share/AAVMF/AAVMF_CODE.no-secboot.fd "$out/code" && cp /usr/share/AAVMF/AAVMF_VARS.fd "$out/vars" ;;
x86_64) cp /usr/share/OVMF/OVMF_CODE_4M.fd "$out/code" && cp /usr/share/OVMF/OVMF_VARS_4M.fd "$out/vars" ;;
esac
