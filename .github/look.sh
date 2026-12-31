#!/bin/sh
# Tries bv-look, which finds people for a spoke that is cut off, with a picture as large as a camera's.
#   look.sh starts <folder>    both kinds of chip answer, the ARM one in an emulator
#   look.sh times <program>    how long it takes and how much memory, on this chip
set -eu
t=$(mktemp -d)
trap 'rm -rf "$t"' EXIT
ffmpeg -v error -f lavfi -i testsrc=size=1920x1080 -frames:v 1 "$t/p.jpg"
# Each picture goes in after its length, see server/face/src/frame.rs.
python3 -c 'import struct, sys; d = open(sys.argv[1], "rb").read(); sys.stdout.buffer.write(struct.pack(">I", len(d)) + d)' "$t/p.jpg" > "$t/1"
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
  answers 1 timeout 60 "$2/look-linux-amd64"
  answers 1 timeout 300 qemu-aarch64 "$2/look-linux-arm64" ;;
times)
  chmod +x "$2"
  # The first picture also waits for the model to load, so each further one takes (eleven - one) / 10.
  for n in 1 11; do
    echo "$n pictures, one core:"; answers $n /usr/bin/time -f '%e s, %M KB at most' taskset -c 0 "$2" > /dev/null
    echo "$n pictures, $(nproc) cores:"; answers $n /usr/bin/time -f '%e s, %M KB at most' "$2" > /dev/null
  done ;;
*) echo "usage: look.sh starts <folder> | times <program>" >&2; exit 2 ;;
esac
