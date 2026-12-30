#!/bin/sh
# Makes the image of a disk with one system on it: disk.sh <arch> <system folder> <file>. BOOT is the size of the first
# partition in MB; two systems have to fit. The first start makes the second partition as large as the disk.
# It needs sfdisk, dosfstools and mtools.
set -eu
arch=$1 system=$2 file=$3 boot=${BOOT:-1024} id=$(basename "$2")
here=$(cd "$(dirname "$0")" && pwd)
case $arch in arm64) chip=aarch64 name=BOOTAA64 ;; x86_64) chip=x86_64 name=BOOTX64 ;; esac
(cd "$here/../loader" && cargo build -q --release --locked --target $chip-unknown-uefi)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
rm -f "$file"
truncate -s $((4 + boot + 4))M "$file"
# The first 4 MB stay free: a hub writes the link of a home there. See ../../server/spoke/app/appliance_linux.go.
sfdisk -q "$file" <<-PARTS
	label: gpt
	start=4MiB, size=${boot}MiB, type=U, name=buddy-boot
	start=$((4 + boot))MiB, size=2MiB, type=L, name=buddy-new
PARTS
truncate -s "${boot}M" "$work/fat"
mkfs.fat -F 32 -n BUDDY -i 42554459 "$work/fat" > /dev/null
export MTOOLS_SKIP_CHECK=1
mmd -i "$work/fat" ::/EFI ::/EFI/BOOT ::/buddy
mcopy -i "$work/fat" "$here/../loader/target/$chip-unknown-uefi/release/loader.efi" ::/EFI/BOOT/$name.EFI
echo "$id" > "$work/default"
mcopy -i "$work/fat" "$work/default" ::/buddy/default
if [ -n "${PI_FIRMWARE:-}" ]; then # a Raspberry Pi 4 reads these; a 5 has them in its own memory
	mcopy -i "$work/fat" "$PI_FIRMWARE"/* ::/
	{ cat "$system/config.txt"; echo "os_prefix=$id/"; } > "$work/config.txt"
	mcopy -i "$work/fat" "$work/config.txt" ::/
fi
mcopy -s -i "$work/fat" "$system" ::/
dd if="$work/fat" of="$file" bs=1M seek=4 conv=notrunc,sparse status=none
