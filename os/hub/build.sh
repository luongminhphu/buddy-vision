#!/bin/sh
# Puts together all that a hub has beside the kernel and init: build.sh arm64|x86_64 <folder for the result>. The result goes into
# ../image/system.sh. WORK keeps sources and objects between runs. It needs Go, and what the scripts beside it need.
set -eu
arch=$1 out=$(mkdir -p "$2" && cd "$2" && pwd)
hub=$(cd "$(dirname "$0")" && pwd)
server=$hub/../../server
export WORK="${WORK:-$hub/work}"
work=$WORK
mkdir -p "$work"
. "$hub/get.sh"
case $arch in arm64) chip=aarch64 go=arm64 ;; x86_64) chip=x86_64 go=amd64 ;; esac
[ -f "$work/made-$arch/ffmpeg/bin/ffmpeg" ] || sh "$hub/ffmpeg.sh" "$arch" "$work/made-$arch/ffmpeg"
[ -f "$work/made-$arch/postgres/new.tar" ] || sh "$hub/postgres.sh" "$arch" "$work/made-$arch/postgres"
rm -rf "$out"/*
mkdir -p "$out/bin" "$out/usr/local/share/buddy-face" "$out/usr/share"
cp -r "$work/made-$arch/postgres/bin" "$work/made-$arch/postgres/lib" "$work/made-$arch/postgres/share" "$out/"
cp "$work/made-$arch/ffmpeg/bin/"* "$out/bin/"
cp "$work/made-$arch/ffmpeg/lib/"* "$out/lib/"
for lib in $(readelf -d "$out"/bin/* "$out"/lib/*.so* "$out"/lib/postgresql/* 2> /dev/null | sed -n 's/.*(NEEDED).*\[\(.*\)\]/\1/p' | sort -u); do
	[ -f "$out/lib/$lib" ] || { echo "$lib is missing on board" >&2; exit 1; }
done
[ "$arch" = arm64 ] || ln -s lib "$out/lib64"
mkdir "$out/share/postgresql/new"
tar x -C "$out/share/postgresql/new" --no-same-owner -f "$work/made-$arch/postgres/new.tar"
chmod -R a+rX "$out/share/postgresql/new" # it is only copied, and by a program without rights
(cd "$server" && CGO_ENABLED=0 GOOS=linux GOARCH=$go go build -trimpath -ldflags="-s -w" -o "$out/bin/buddy-vision" .)
# As in server/Dockerfile: the linker that comes with Rust knows both chips.
export CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER=rust-lld CC_aarch64_unknown_linux_musl=aarch64-linux-gnu-gcc CC_x86_64_unknown_linux_musl=x86_64-linux-gnu-gcc
for one in "$hub/db buddy-db" "$server/camera bv-camera" "$server/face bv-face" "$server/zigbee bv-zigbee"; do
	(cd "${one% *}" && CARGO_TARGET_DIR="$work/cargo-$arch" cargo build -q --release --locked --target $chip-unknown-linux-musl)
	cp "$work/cargo-$arch/$chip-unknown-linux-musl/release/${one#* }" "$out/bin/"
done
# The models. Their sums and addresses stand in server/Dockerfile, the only place that names them.
cp "$server"/face/models/* "$out/usr/local/share/buddy-face/"
mkdir -p "$work/models"
zoo=$(sed -n 's/^ *zoo=\([^;]*\);.*/\1/p' "$server/Dockerfile")
sed -n 's/^ *get \([a-z]*\.onnx\) \([0-9a-f]*\) \([^;]*\);.*/\1 \2 \3/p' "$server/Dockerfile" | while read -r name sum from; do
	[ -f "$work/models/$name" ] || curl -sSfL --retry 4 -o "$work/models/$name" "$(echo "$from" | sed "s|\$zoo|$zoo|")"
	echo "$sum  $work/models/$name" | sha256sum -c >&2
	cp "$work/models/$name" "$out/usr/local/share/buddy-face/"
done
# The time zones and the authorities that HTTPS trusts come from pinned sources, not from the machine that builds. zic is
# built from the same source as the zones. Newer ones: change the commit and the sum.
tz=a6cb1a1cebcc96269a02b25323c1a9424e3349a8 # 2026f
get tz eggert/tz $tz 2fa687a968f2a68f92d22ac2e5226f70bd177738e1a27dd88cc7b1f29ab51511
certifi=bf6a4859116b0cba96673893e394298bbe529b1f # 2026.11.20, Mozilla's list
get certifi certifi/python-certifi $certifi fc1553e790ab2d2b7eb1f6c469f4446b1f0bf9c832483225f3a56a222bd72e79
rm -rf "$work/zic"
cp -r "$work/tz-$tz" "$work/zic"
echo 2026f > "$work/zic/version" # or make asks git for it
make -s -C "$work/zic" zic >&2
(cd "$work/zic" && ./zic -d "$out/usr/share/zoneinfo" africa antarctica asia australasia europe northamerica southamerica etcetera backward)
mkdir -p "$out/usr/share/licenses/certifi" "$out/usr/share/licenses/tz"
cp "$work/certifi-$certifi/LICENSE" "$out/usr/share/licenses/certifi/"
cp "$work/tz-$tz/LICENSE" "$out/usr/share/licenses/tz/"
mkdir -p "$out/etc/ssl/certs"
cp "$work/certifi-$certifi/certifi/cacert.pem" "$out/etc/ssl/certs/ca-certificates.crt"
# Where the server looks, and what can be written there. See ../init/src/main.rs.
ln -s /data/hub "$out/hub"
ln -s /data/backups "$out/backups"
chmod -R a+rX "$out"
du -sh "$out"/* "$out"/bin/* >&2
