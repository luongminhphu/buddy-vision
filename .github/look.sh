#!/bin/sh
# Tries bv-look, which finds people for a spoke that is cut off.
#   look.sh starts <folder>    both kinds of chip find the one person in a photo and nobody in a test pattern, the ARM one
#                              in an emulator
#   look.sh times <program>    how long it takes and how much memory, on this chip, with a picture as large as a camera's
set -eu
t=$(mktemp -d)
trap 'rm -rf "$t"' EXIT
ffmpeg -v error -f lavfi -i testsrc=size=1920x1080 -frames:v 1 "$t/p.jpg"
framed() { # each picture goes in after its length, see server/face/src/frame.rs
  python3 -c 'import struct, sys; [sys.stdout.buffer.write(struct.pack(">I", len(d)) + d) for d in (open(p, "rb").read() for p in sys.argv[1:])]' "$@"
}
framed "$t/p.jpg" > "$t/1"
framed "$(dirname "$0")/../server/face/testdata/astronaut.jpg" "$t/p.jpg" > "$t/2"
for _ in 1 2 3 4 5 6 7 8 9 10 11; do cat "$t/1"; done > "$t/11"

answers() { # pictures, then the command
  n=$1; shift
  "$@" < "$t/$n" > "$t/out"
  cat "$t/out"
  test "$(grep -c '^{"people":\[' "$t/out")" = "$n"
}

case $1 in
starts)
  chmod +x "$2"/look-linux-*
  for run in "timeout 60 $2/look-linux-amd64" "timeout 300 qemu-aarch64 $2/look-linux-arm64"; do
    answers 2 $run # the photo, then the pattern
    test "$(sed -n 1p "$t/out" | grep -o '"score"' | grep -c .)" = 1
    test "$(sed -n 2p "$t/out")" = '{"people":[]}'
  done ;;
times)
  chmod +x "$2"
  # The first picture also waits for the model to load, so each further one takes (eleven - one) / 10.
  for n in 1 11; do
    echo "$n pictures, one core:"; answers $n /usr/bin/time -f '%e s, %M KB at most' taskset -c 0 "$2" > /dev/null
    echo "$n pictures, $(nproc) cores:"; answers $n /usr/bin/time -f '%e s, %M KB at most' "$2" > /dev/null
  done ;;
*) echo "usage: look.sh starts <folder> | times <program>" >&2; exit 2 ;;
esac
