#!/bin/sh
# Builds the kernel: build.sh arm64|x86_64 <folder for the result>. WORK keeps the source and objects between runs.
# It needs clang, lld, llvm, flex, bison, bc, and headers of libelf and libssl.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
arch=$1 out=$(mkdir -p "$2" && cd "$2" && pwd)
. "$here/source"
work=${WORK:-$here/work}
mkdir -p "$work"
src=$work/$commit
if [ ! -d "$src" ]; then
	curl -sSfL --retry 4 -o "$work/linux.tar.gz" "https://codeload.github.com/raspberrypi/linux/tar.gz/$commit"
	echo "$sha256  $work/linux.tar.gz" | sha256sum -c >&2
	mkdir -p "$src.new"
	tar xzf "$work/linux.tar.gz" -C "$src.new" --strip-components=1
	for p in "$here"/patches/*.patch; do patch -s -d "$src.new" -p1 < "$p"; done
	mv "$src.new" "$src"
	rm "$work/linux.tar.gz"
fi
obj=$work/$arch
mkdir -p "$obj"
make="make -C $src O=$obj ARCH=$arch LLVM=1 -j$(nproc)"
# The same source gives the same file, wherever and whenever it is built. Without a number here, each new link counts one up.
export KBUILD_BUILD_TIMESTAMP=@0 KBUILD_BUILD_USER=buddy KBUILD_BUILD_HOST=buddy KBUILD_BUILD_VERSION=1
# The last line about an option counts, so that a trial's EXTRA can turn around what is written here.
cat "$here/common.config" "$here/$arch.config" ${EXTRA:-} > "$obj/all" # alone, so that a file that can't be read ends it
grep -E '^(CONFIG_|# CONFIG_.* is not set)' "$obj/all" |
	tac | awk '{k = $0; sub(/^# /, "", k); sub(/[= ].*/, "", k)} !seen[k]++' | tac > "$obj/mine"
mine=$obj/mine
# Starting from nothing would also leave out what works around faults and leaks of the processors, which Linux has on by
# default. All of that is taken, but for chips of makers whose machines we don't run on.
mkdir -p "$obj/default"
cp "$mine" "$obj/default/wanted"
$make O="$obj/default" KCONFIG_ALLCONFIG="$obj/default/wanted" alldefconfig > "$obj/config.log" 2>&1 || { tail -20 "$obj/config.log" >&2; exit 1; }
{
	cat "$mine"
	grep -E '^CONFIG_(CPU_MITIGATIONS|[A-Z0-9_]*(ERRATUM|WORKAROUND|MITIGAT)[A-Z0-9_]*)=y' "$obj/default/.config" |
		grep -vE '^CONFIG_(AMPERE|CAVIUM|FSL|FUJITSU|HISILICON|NVIDIA|QCOM|RENESAS|SOCIONEXT)_'
} > "$obj/wanted"
$make KCONFIG_ALLCONFIG="$obj/wanted" allnoconfig > "$obj/config.log" 2>&1 || { tail -20 "$obj/config.log" >&2; exit 1; }
# Linux leaves out, without a word, what lacks something else. That must not stay unseen, of the workarounds neither. Those for
# the counters (AMU) and the matrix unit (SME) have nothing to work around, as we build neither; DISABLE_CNP is asked for only by
# chips of makers that we left out, and CNP is not built.
missing=$(grep -vxFf "$obj/.config" "$obj/wanted" |
	grep -vxE 'CONFIG_ARM64_(WORKAROUND_(BROKEN_AMU_(CONSTCNT|CORECNT)|DISABLE_CNP)|ERRATUM_(2457168|2738461|3821522|4193714))=y' || true)
if [ -n "$missing" ]; then
	echo "asked for, but not in the kernel:" >&2
	echo "$missing" >&2
	exit 1
fi
[ -z "${ONLY_CONFIG:-}" ] || exit 0
case $arch in
arm64)
	$make Image broadcom/bcm2711-rpi-4-b.dtb broadcom/bcm2711-rpi-400.dtb broadcom/bcm2711-rpi-cm4.dtb broadcom/bcm2712-rpi-5-b.dtb \
		broadcom/bcm2712d0-rpi-5-b.dtb broadcom/bcm2712-rpi-500.dtb broadcom/bcm2712-rpi-cm5-cm5io.dtb broadcom/bcm2712-d-rpi-5-b.dtb >&2
	cp "$obj/arch/arm64/boot/Image" "$out/kernel"
	cp "$obj"/arch/arm64/boot/dts/broadcom/*.dtb "$out/"
	;;
x86_64)
	$make bzImage >&2
	cp "$obj/arch/x86/boot/bzImage" "$out/kernel"
	;;
esac
cp "$obj/.config" "$out/kernel.config"
ls -l "$out" >&2
