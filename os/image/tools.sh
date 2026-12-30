#!/bin/sh
# Builds the two borrowed tools that make and repair ext4: tools.sh arm64|x86_64 <folder for the result>.
# They stay borrowed because only their makers' own know every way in which an ext4 can break.
set -eu
arch=$1 out=$(mkdir -p "$2" && cd "$2" && pwd)
commit=7ee1d505ef3b37831215f490411f346fe57e9053 # v1.47.4
sha256=b29a35af359c2e1122cb298206cb64673e222a2028d1087a9b02fd4df04e4786
work=${WORK:-$(cd "$(dirname "$0")" && pwd)/work}
src=$work/e2fsprogs-$commit
mkdir -p "$work"
if [ ! -d "$src" ]; then
	curl -sSfL --retry 4 -o "$work/e2fsprogs.tar.gz" "https://codeload.github.com/tytso/e2fsprogs/tar.gz/$commit"
	echo "$sha256  $work/e2fsprogs.tar.gz" | sha256sum -c >&2
	mkdir -p "$src.new"
	tar xzf "$work/e2fsprogs.tar.gz" -C "$src.new" --strip-components=1
	mv "$src.new" "$src"
	rm "$work/e2fsprogs.tar.gz"
fi
case $arch in arm64) for=aarch64-linux-gnu ;; x86_64) for=x86_64-linux-gnu ;; esac
rm -rf "$work/e2fsprogs-$arch"
mkdir "$work/e2fsprogs-$arch"
cd "$work/e2fsprogs-$arch"
{
	CC=$for-gcc CFLAGS="-Os -ffunction-sections -fdata-sections" LDFLAGS="-static -Wl,--gc-sections" "$src/configure" --host=$for --build=x86_64-linux-gnu \
		--disable-nls --disable-debugfs --disable-imager --disable-resizer --disable-defrag --disable-fuse2fs --disable-uuidd --disable-tdb \
		--disable-mmp --disable-bmap-stats --disable-testio-debug --without-libarchive --sysconfdir=/etc
	make -j"$(nproc)" libs
	make -j"$(nproc)" -C misc mke2fs
	make -j"$(nproc)" -C e2fsck e2fsck
} > build.log 2>&1 || { tail -20 build.log >&2; exit 1; }
for tool in misc/mke2fs e2fsck/e2fsck; do
	$for-strip -o "$out/${tool#*/}" $tool
done
ls -l "$out" >&2
