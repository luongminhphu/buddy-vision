#!/bin/sh
# Builds the memory card for a Raspberry Pi into $1: "raspberry-pi.start" is the first 4 MB, into which the server writes
# the link of one home, and "raspberry-pi.rest.gz" is everything after it. "raspberry-pi.system" has the same system for
# cards that are in use; see ../card_linux.go. SYSTEM says when it was made: a card takes only a newer one, and none at
# all if it was built without. Run it in this folder; it needs Go, gzip and mtools.
set -eu
out=$(mkdir -p "$1" && cd "$1" && pwd)
here=$(pwd)
card=7499999744 # an 8 GB card, in whole sectors; larger ones work too
work=$(mktemp -d)
mkdir -p "$work/spoke/builddir"
# Nobody is meant to sign in to the Pi itself, so its password is thrown away.
password=$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')
sed "s/@PASSWORD@/$password/; s/@SYSTEM@/${SYSTEM:-0}/" "${CONFIG:-config.json}" > "$work/spoke/config.json"
sed "s#=> ../..#=> $(cd ../.. && pwd)#" go.mod > "$work/spoke/builddir/go.mod"
cp go.sum "$work/spoke/builddir/"
export CGO_ENABLED=0
go build -o "$work/gok" github.com/gokrazy/tools/cmd/gok
cd "$work"
./gok --parent_dir "$work" -i spoke overwrite --full "$work/card.img" --target_storage_bytes $card
# The tool makes the first file system just as large as what is in it. A second kernel has to fit.
mkdir boot
mcopy -s -i card.img@@4M '::/*' boot/
mformat -i card.img@@4M -T $((100 * 2048)) -H 8192 -c 4 -v BUDDY ::
mcopy -s -i card.img@@4M boot/* ::/
# The rest of the card is empty. The system on it takes the first 600 MB at most, and tar-like tools need no more.
size=$(( (4 + 600) * 1024 * 1024 ))
head -c $((4 * 1024 * 1024)) card.img > "$out/raspberry-pi.start"
tail -c +$((4 * 1024 * 1024 + 1)) card.img | head -c $((size - 4 * 1024 * 1024)) | gzip -6 > "$out/raspberry-pi.rest.gz"
if [ "${SYSTEM:-0}" != 0 ]; then
	mkdir system
	mcopy -i card.img@@4M ::/vmlinuz ::/config.txt ::/cmdline.txt '::/*.dtb' system/
	gzip -9 -n system/vmlinuz && mv system/vmlinuz.gz system/vmlinuz # the Pi's firmware unpacks it, and two must fit
	root=$((104 * 1024 * 1024))
	used=$(od -An -t u8 -j $((root + 40)) -N 8 card.img | tr -d ' ') # as the squashfs says itself
	tail -c +$((root + 1)) card.img | head -c $(((used + 4095) / 4096 * 4096)) > system/root.squashfs
	tar -C system -cf "$out/raspberry-pi.system" $(ls system)
fi
cd "$here"
rm -rf "$work"
