#!/bin/sh
# Packs one system: system.sh <arch> <id> <kernel folder> <tools folder> <folder with the programs> <folder for the result>
# The result is a folder "s<id>" for a disk, and "s<id>.tar" for machines that run already. It needs Rust, mkfs.erofs, cpio.
set -eu
arch=$1 id=s$2 kernel=$3 tools=$4 programs=$5 out=$(mkdir -p "$6" && cd "$6" && pwd)
here=$(cd "$(dirname "$0")" && pwd)
case $arch in arm64) chip=aarch64 ;; x86_64) chip=x86_64 ;; esac
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
rm -rf "${out:?}/$id" "$out/$id.tar"
mkdir "$out/$id"

# What starts from memory: only our init, and the names that it mounts things at.
if [ -z "${INIT:-}" ]; then
	(cd "$here/../init" && cargo build -q --release --locked --target $chip-unknown-linux-musl)
	INIT=$here/../init/target/$chip-unknown-linux-musl/release/init
fi
mkdir -p "$work/first/dev" "$work/first/proc" "$work/first/sys" "$work/first/boot" "$work/first/system"
cp "$INIT" "$work/first/init"
mknod -m 600 "$work/first/dev/console" c 5 1
find "$work/first" -exec touch -h -d @0 {} +
(cd "$work/first" && find . | LC_ALL=C sort | cpio -o -H newc --reproducible -R 0:0 2> /dev/null) | zstd -q -19 > "$out/$id/init"

# All the rest: the programs and what they read. Nothing else is in it, no shell either.
root=$work/root
mkdir -p "$root/bin" "$root/etc/ssl/certs" "$root/usr/share/zoneinfo/Asia"
for d in proc sys dev run tmp data boot; do mkdir "$root/$d"; done
cp "$tools/mke2fs" "$tools/e2fsck" "$programs"/* "$root/bin/"
chmod 755 "$root"/bin/*
echo "root:x:0:0::/:
app:x:10001:10001::/data:" > "$root/etc/passwd"
echo "root:x:0:
app:x:10001:" > "$root/etc/group"
echo "127.0.0.1 localhost buddy
::1 localhost" > "$root/etc/hosts"
ln -s /run/resolv.conf "$root/etc/resolv.conf"
cp /etc/ssl/certs/ca-certificates.crt "$root/etc/ssl/certs/"
mkfs.erofs -zlz4hc,12 -C65536 -T0 -U 00000000-0000-0000-0000-000000000000 --all-root "$out/$id/system" "$root" > /dev/null

# What a mini computer's loader and a Raspberry Pi's firmware tell the kernel. "quiet" keeps the slow serial port to what is grave.
cp "$kernel/kernel" "$out/$id/kernel"
words="quiet ${WORDS:-}"
# gzip ends with the CRC32 of what went in and its size. Our loader starts no kernel that differs.
seal=kernel=$(gzip -1c "$out/$id/kernel" | tail -c 8 | od -An -tu4 | awk '{print $1 ":" $2}')
case $arch in
arm64)
	cp "$kernel"/*.dtb "$out/$id/"
	echo "$seal console=ttyAMA0 $words" > "$out/$id/cmdline"
	echo "system=$id console=ttyAMA10,115200 $words" > "$out/$id/cmdline.txt"
	cat > "$out/$id/config.txt" <<-CONFIG
	arm_64bit=1
	kernel=kernel
	initramfs init followkernel
	cmdline=cmdline.txt
	disable_splash=1
	boot_delay=0
	auto_initramfs=0
	camera_auto_detect=0
	display_auto_detect=0
	CONFIG
	;;
x86_64) echo "$seal console=ttyS0,115200 $words" > "$out/$id/cmdline" ;;
esac
echo "$id" > "$work/id"
tar --format=ustar --owner=0 --group=0 --mtime=@0 -cf "$out/$id.tar" -C "$work" id -C "$out/$id" $(ls "$out/$id")
du -k "$out/$id"/* >&2
