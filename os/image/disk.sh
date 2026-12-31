#!/bin/sh
# Makes the image of a disk with one system on it: disk.sh <arch> <system> <file>. PLACE is how many MB each of the two places
# for a system has. The first start makes the last partition as large as the disk. It needs sfdisk, dosfstools and mtools.
set -eu
arch=$1 system=$2 file=$3 place=${PLACE:-1024} first=64
here=$(cd "$(dirname "$0")" && pwd)
case $arch in arm64) chip=aarch64 name=BOOTAA64 ;; x86_64) chip=x86_64 name=BOOTX64 ;; esac
(cd "$here/../loader" && cargo build -q --release --locked --target $chip-unknown-uefi)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
rm -f "$file"
truncate -s $((4 + first + 2 * place + 4))M "$file"
# The first 4 MB stay free: a hub writes the link of a home there. See ../../server/spoke/app/appliance_linux.go.
sfdisk -q "$file" <<-PARTS
	label: gpt
	start=4MiB, size=${first}MiB, type=U, name=buddy-boot
	start=$((4 + first))MiB, size=${place}MiB, type=EBD0A0A2-B9E5-4433-87C0-68B6B72699C7, name=buddy-a
	start=$((4 + first + place))MiB, size=${place}MiB, type=EBD0A0A2-B9E5-4433-87C0-68B6B72699C7, name=buddy-b
	start=$((4 + first + 2 * place))MiB, size=2MiB, type=L, name=buddy-new
PARTS
printf '\377\377\377\377' | dd of="$file" bs=1 seek=458 conv=notrunc status=none # the old list of partitions: right on any size

# Which place starts. These files always have one sector; see ../init/src/boot.rs.
sector() { { cat; yes ''; } | head -c 512 > "$work/$1"; mcopy -i "$work/fat" "$work/$1" "::/$2$1"; }
truncate -s "${first}M" "$work/fat"
mkfs.fat --invariant -F 32 -n BUDDYBOOT -i 42554458 "$work/fat" > /dev/null
export MTOOLS_SKIP_CHECK=1
mmd -i "$work/fat" ::/EFI ::/EFI/BOOT ::/buddy
mcopy -i "$work/fat" "$here/../loader/target/$chip-unknown-uefi/release/loader.efi" ::/EFI/BOOT/$name.EFI
# Firmware reads up to 64 KB in one go, and these two are written again and again. If one goes bad, the loader must not go with it.
apart() { truncate -s 128K "$work/$1"; mcopy -i "$work/fat" "$work/$1" "::/buddy/$1"; }
apart a
echo 2 | sector default buddy/
apart b
echo 0 | sector next buddy/
apart c
[ "$arch" != arm64 ] || printf '[all]\ntryboot_a_b=1\nboot_partition=2\n[tryboot]\nboot_partition=3\n' | sector autoboot.txt ""
dd if="$work/fat" of="$file" bs=1M seek=4 conv=notrunc,sparse status=none

# The system as it is, and its first line in the last sector of the place.
dd if="$system" of="$file" bs=1M iflag=skip_bytes oflag=seek_bytes skip=512 seek=$(((4 + first) << 20)) conv=notrunc,sparse status=none
dd if="$system" of="$file" bs=512 count=1 seek=$((((4 + first + place) << 11) - 1)) conv=notrunc status=none
