#!/bin/sh
# Packs one system: system.sh <arch> <id> <kernel folder> <tools folder> <folder with the rest> <folder for the result>
# The rest is what goes into the system as it is: the programs in bin, and what they read.
# The result is one file, "s<id>": a line that says what it is (../init/src/boot.rs reads it), then a FAT file system that is laid
# down as it is, on a new disk or beside a running system. SIGN names the key to sign it with. It needs Rust, OpenSSL, erofs-utils, cpio, zstd, dosfstools and mtools.
set -eu
arch=$1 id=s$2 kernel=$3 tools=$4 more=$5 out=$(mkdir -p "$6" && cd "$6" && pwd)
here=$(cd "$(dirname "$0")" && pwd)
case $arch in arm64) chip=aarch64 ;; x86_64) chip=x86_64 ;; esac
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
new=$work/new
mkdir "$new"

# What starts from memory: only our init, and the names that it mounts things at.
if [ -z "${INIT:-}" ]; then
	[ -n "${BUDDY_KEYS:-}${BUDDY_TRIAL_KEY:-}" ] || cat >&2 <<-LOUD
		##########################################################################################
		# WARNING: BUDDY_KEYS is empty. This system will take NO new system, ever: only writing  #
		# the disk anew helps a machine that has it. Do not give it to anybody.                  #
		##########################################################################################
	LOUD
	# The public keys for new systems come with BUDDY_KEYS, see ../README.md. Trials name their own, which only a trial init takes.
	(cd "$here/../init" && cargo build -q --release --locked --target $chip-unknown-linux-musl ${BUDDY_TRIAL_KEY:+--features trial})
	INIT=$here/../init/target/$chip-unknown-linux-musl/release/init
fi
mkdir -p "$work/first/dev" "$work/first/proc" "$work/first/sys" "$work/first/boot" "$work/first/ours" "$work/first/system"
cp "$INIT" "$work/first/init"
mknod -m 600 "$work/first/dev/console" c 5 1
mknod -m 666 "$work/first/dev/null" c 1 3 # where the words of init go when there is no console, or it could not start
find "$work/first" -exec touch -h -d @0 {} +
(cd "$work/first" && find . | LC_ALL=C sort | cpio -o -H newc --reproducible -R 0:0 2> /dev/null) | zstd -q -19 > "$new/init"

# All the rest: the programs and what they read. Nothing else is in it, no shell either.
root=$work/root
mkdir -p "$root/bin" "$root/etc" "$root/usr/share"
cp -a "$more/." "$root/"
for d in proc sys dev run tmp data; do mkdir "$root/$d"; done
# The licences of what is built into init go where the system goes.
(cd "$here/../init" && cargo tree -q --locked --target $chip-unknown-linux-musl -e normal,no-proc-macro --prefix none --format '{p}') | sort -u |
	while read -r name version _; do
		[ "$name" != init ] || continue
		mkdir -p "$root/usr/share/licenses/$name"
		cp "${CARGO_HOME:-$HOME/.cargo}"/registry/src/*/"$name-${version#v}"/LICEN[CS]E* "$root/usr/share/licenses/$name/"
	done
cp "$tools/mke2fs" "$tools/e2fsck" "$root/bin/"
chmod 755 "$root"/bin/*
echo "root:x:0:0::/:
db:x:70:70::/data/db:
app:x:10001:10001::/data:" > "$root/etc/passwd"
echo "root:x:0:
db:x:70:
app:x:10001:" > "$root/etc/group"
echo "127.0.0.1 localhost buddy" > "$root/etc/hosts"
ln -s /run/resolv.conf "$root/etc/resolv.conf"
# The models are numbers that do not pack.
echo '0 .*\.onnx$' > "$work/hints"
mkfs.erofs --compress-hints="$work/hints" ${EROFS:--zlz4hc,12 -C65536} -T0 -U 00000000-0000-0000-0000-000000000000 --all-root "$new/system" "$root" > /dev/null

# What a mini computer's loader and a Raspberry Pi's firmware tell the kernel. "quiet" keeps the slow serial port to what is grave.
cp "$kernel/kernel" "$new/kernel"
# gzip ends with the CRC32 of what went in and its size. Our loader starts nothing that differs.
seal() { gzip -1c "$1" | tail -c 8 | od -An -tu4 | awk '{print $1 ":" $2}'; }
# The rest is looked at by init, once it runs.
words="quiet system=$(seal "$new/system") number=$2 ${WORDS:-}"
seal=sealed=$(seal "${SEALED:-$new/kernel}"):$(seal "$new/init")
case $arch in
arm64)
	cp "$kernel"/*.dtb "$new/"
	echo "$seal console=ttyAMA0 $words" > "$new/cmdline"
	echo "console=ttyAMA10,115200 $words" > "$new/cmdline.txt"
	cat > "$new/config.txt" <<-CONFIG
	arm_64bit=1
	kernel=kernel
	initramfs init followkernel
	cmdline=cmdline.txt
	disable_splash=1
	boot_delay=0
	auto_initramfs=0
	camera_auto_detect=0
	display_auto_detect=0
	# From here to our init the machine's own watchdog is awake, and starts the old system again when this one stands still.
	kernel_watchdog_timeout=60
	[pi5]
	dtparam=pciex1
	[cm4]
	otg_mode=1
	CONFIG
	;;
x86_64) echo "$seal console=ttyS0,115200 $words" > "$new/cmdline" ;;
esac
# A Raspberry Pi 4 reads its maker's firmware from each system; a 5 has it in its own memory. One version of it, with sums, and
# the licence that has to go with it. Newer: change the commit and the sums.
if [ "$arch" = arm64 ]; then
	version=6f0881cba8bea8ec24956a5718714730e9936ec5 # raspberrypi/firmware 1.20260915
	kept=${WORK:-$here/work}/pi-$version
	mkdir -p "$kept"
	while read -r name sum; do
		[ -f "$kept/$name" ] || { curl -sSfL --retry 4 -o "$work/$name" "https://raw.githubusercontent.com/raspberrypi/firmware/$version/boot/$name" && mv "$work/$name" "$kept/$name"; }
		echo "$sum  $kept/$name" | sha256sum -c >&2
		cp "$kept/$name" "$new/"
	done <<-FIRMWARE
	start4.elf 560ead37044d849325755d3684ac1f74654b3ce6450604a42df6dd832cda9ede
	fixup4.dat d181d5055daebac22513d6904fa9ce21d1e99b852cc391af095ade6f0b45c400
	LICENCE.broadcom c7283ff51f863d93a275c66e3b4cb08021a5dd4d8c1e7acc47d872fbe52d3d6b
	FIRMWARE
fi

# Room for the tables of FAT32, which has 65525 clusters at the least, and one more MB for each 50.
size=$(du -sm --apparent-size "$new" | cut -f1)
size=$((size + size / 50 + 4))
[ "$size" -ge 40 ] || size=40
truncate -s "${size}M" "$work/fat"
mkfs.fat --invariant -F 32 -n BUDDY -i 42554459 "$work/fat" > /dev/null
export MTOOLS_SKIP_CHECK=1 SOURCE_DATE_EPOCH=0
find "$new" -exec touch -d @315532800 {} +
mcopy -m -i "$work/fat" "$new"/* ::/
{ printf 'buddy-system %s %s %s %s\n' "$chip" "$id" "$((size << 20))" "$(gzip -1c "$work/fat" | tail -c 8 | od -An -tu4 | awk '{print $1}')"; head -c 512 /dev/zero; } | head -c 512 > "$out/$id"
cat "$work/fat" >> "$out/$id"
[ -z "${SIGN:-}" ] || sh "$here/sign.sh" "$SIGN" "$out/$id"
du -k "$new"/* >&2
