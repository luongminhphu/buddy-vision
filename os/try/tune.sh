#!/bin/sh
# Builds one hub to measure: tune.sh <arch> <variant> <folder that prepare-hub.sh made, of which only tools and hub are read> <out>
# A variant is today's kernel with a few lines on top (EXTRA), or today's kernel with the system packed another way. See
# measure.py and ../kernel/TUNING.md. "tune.sh list <arch>" names them.
set -eu
[ "$1" != list ] || {
	all="base lto size preempt hz1000 cluster thp lrugen pcpu pack16k pack128k bbr"
	[ "$2" != x86_64 ] || all="$all lz4" # an ARM kernel is not packed: the Pi's firmware takes it as it is
	echo $all
	exit
}
arch=$1 variant=$2 made=$(cd "$3" && pwd) out=$(mkdir -p "$4" && cd "$4" && pwd)
os=$(cd "$(dirname "$0")/.." && pwd)
case $arch in arm64) chip=aarch64 ;; x86_64) chip=x86_64 ;; esac
yes() { for o; do echo "CONFIG_$o=y"; done; }
no() { for o; do echo "# CONFIG_$o is not set"; done; }
erofs=
case $variant in
base | pack16k | pack128k) : ;;
lto) yes LTO_CLANG_THIN ;;
size) yes CC_OPTIMIZE_FOR_SIZE && no CC_OPTIMIZE_FOR_PERFORMANCE ;;
preempt) yes PREEMPT && no PREEMPT_LAZY ;;
hz1000) yes HZ_1000 && no HZ_250 ;;
cluster) yes SCHED_CLUSTER ;;
thp)
	yes TRANSPARENT_HUGEPAGE TRANSPARENT_HUGEPAGE_MADVISE
	[ "$arch" != arm64 ] || yes ARM64_CONTPTE # on by Linux's default, but not where one starts from nothing
	;;
lrugen) yes LRU_GEN LRU_GEN_ENABLED ;;
pcpu) yes EROFS_FS_PCPU_KTHREAD ;;
bbr) yes TCP_CONG_ADVANCED TCP_CONG_CUBIC TCP_CONG_BBR DEFAULT_BBR ;;
lz4) yes KERNEL_LZ4 && no KERNEL_ZSTD ;;
*) echo "no such variant: $variant" >&2 && exit 1 ;;
esac > "$out/extra.config"
case $variant in
pack16k) erofs="-zlz4hc,12 -C16384" ;;
pack128k) erofs="-zlz4hc,12 -C131072" ;;
esac
[ -f "$out/kernel/kernel" ] && [ -z "${ONLY_CONFIG:-}" ] || EXTRA=$out/extra.config sh "$os/kernel/build.sh" "$arch" "$out/kernel"
[ -z "${ONLY_CONFIG:-}" ] || exit 0
[ "$arch" != x86_64 ] || export WORDS="tsc=reliable ${WORDS:-}" # see prepare.sh
(cd "$os/try/program" && cargo build -q --release --locked --target $chip-unknown-linux-musl)
work=$(mktemp -d "$out/work.XXXX")
trap 'rm -rf "$work"' EXIT
cp -a "$made/hub/." "$work/"
cp "$os/try/program/target/$chip-unknown-linux-musl/release/program" "$work/bin/buddy-spoke"
EROFS=$erofs sh "$os/image/system.sh" "$arch" 100 "$out/kernel" "$made/tools" "$work" "$out"
PLACE=400 sh "$os/image/disk.sh" "$arch" "$out/s100" "$out/disk.img"
case $arch in
arm64) cp /usr/share/AAVMF/AAVMF_CODE.no-secboot.fd "$out/code" && cp /usr/share/AAVMF/AAVMF_VARS.fd "$out/vars" ;;
x86_64) cp /usr/share/OVMF/OVMF_CODE_4M.fd "$out/code" && cp /usr/share/OVMF/OVMF_VARS_4M.fd "$out/vars" ;;
esac
