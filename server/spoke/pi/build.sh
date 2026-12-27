#!/bin/sh
# Builds the memory card for a Raspberry Pi into $1: "raspberry-pi.start" is the first 4 MB, into which the server writes
# the link of one home, and "raspberry-pi.rest.gz" is everything after it. Run it in this folder; it needs Go and gzip.
set -eu
out=$(mkdir -p "$1" && cd "$1" && pwd)
here=$(pwd)
card=7499999744 # an 8 GB card, in whole sectors; larger ones work too
work=$(mktemp -d)
mkdir -p "$work/spoke/builddir"
# Nobody is meant to sign in to the Pi itself, so its password is thrown away.
password=$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')
sed "s/@PASSWORD@/$password/" "${CONFIG:-config.json}" > "$work/spoke/config.json"
sed "s#=> ../..#=> $(cd ../.. && pwd)#" go.mod > "$work/spoke/builddir/go.mod"
cp go.sum "$work/spoke/builddir/"
export CGO_ENABLED=0
go build -o "$work/gok" github.com/gokrazy/tools/cmd/gok
cd "$work"
./gok --parent_dir "$work" -i spoke overwrite --full "$work/card.img" --target_storage_bytes $card
# The rest of the card is empty. The system on it takes the first 600 MB at most, and tar-like tools need no more.
size=$(( (4 + 600) * 1024 * 1024 ))
head -c $((4 * 1024 * 1024)) card.img > "$out/raspberry-pi.start"
tail -c +$((4 * 1024 * 1024 + 1)) card.img | head -c $((size - 4 * 1024 * 1024)) | gzip -6 > "$out/raspberry-pi.rest.gz"
cd "$here"
rm -rf "$work"
