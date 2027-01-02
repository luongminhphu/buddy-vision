#!/bin/sh
# Tries bv-look, which finds people for a spoke that is cut off.
#   look.sh starts <folder>    both kinds of chip find the one person in a photo and nobody in a test pattern, the ARM one
#                              in an emulator
#   look.sh times <program>    how long it takes and how much memory, on this chip, with a picture as large as a camera's
set -eu
t=$(mktemp -d)
trap 'rm -rf "$t"' EXIT
ffmpeg -v error -f lavfi -i testsrc=size=1920x1080 -frames:v 1 "$t/p.jpg"
ffmpeg -v error -i "$t/p.jpg" -vf drawbox=x=600:y=300:w=200:h=500:color=white:t=fill "$t/q.jpg" # something moved
framed() { # each picture as event:file goes in after its length, see server/face/src/frame.rs
  python3 -c '
import struct, sys
for a in sys.argv[1:]:
    tag, path = a.split(":", 1)
    data = open(path, "rb").read()
    sys.stdout.buffer.write(struct.pack(">I", int(tag) << 24 | len(data)) + data)' "$@"
}
man="$(dirname "$0")/../server/face/testdata/astronaut.jpg"
framed "0:$t/p.jpg" > "$t/1"
framed "0:$man" "0:$t/p.jpg" "129:$man" "1:$man" > "$t/4" # the last two: one event, 128 on its first
for _ in 1 2 3 4 5 6 7 8 9 10 11; do cat "$t/1"; done > "$t/11"
framed "129:$t/p.jpg" "1:$t/q.jpg" "1:$t/p.jpg" "1:$t/q.jpg" "1:$t/p.jpg" "1:$t/q.jpg" "1:$t/p.jpg" "1:$t/q.jpg" "1:$t/p.jpg" "1:$t/q.jpg" "1:$t/p.jpg" > "$t/moving"

answers() { # which series, then the command
  in=$1; shift
  "$@" < "$t/$in" > "$t/out"
  cat "$t/out"
  case $in in moving) pictures=11 ;; *) pictures=$in ;; esac
  test "$(grep -c '^{"people":\[' "$t/out")" = "$pictures"
}

case $1 in
starts)
  chmod +x "$2"/look-linux-*
  for run in "timeout 60 $2/look-linux-amd64" "timeout 300 qemu-aarch64 $2/look-linux-arm64"; do
    answers 4 $run # the photo, the pattern, and the photo twice in one event
    for line in 1 3 4; do
      test "$(sed -n ${line}p "$t/out" | grep -o '"score"' | grep -c .)" = 1
    done
    test "$(sed -n 2p "$t/out")" = '{"people":[],"slots":true}'
  done ;;
times)
  chmod +x "$2"
  # The first picture also waits for the model to load, so each further one takes (eleven - one) / 10. Moving: eleven
  # pictures of one event where something moved, each looked at whole and close up.
  for n in 1 11 moving; do
    echo "series $n, one core:"; answers $n /usr/bin/time -f '%e s, %M KB at most' taskset -c 0 "$2" > /dev/null
    echo "series $n, $(nproc) cores:"; answers $n /usr/bin/time -f '%e s, %M KB at most' "$2" > /dev/null
  done ;;
*) echo "usage: look.sh starts <folder> | times <program>" >&2; exit 2 ;;
esac
