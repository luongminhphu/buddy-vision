#!/bin/sh
# Builds PostgreSQL for the hub: postgres.sh arm64|x86_64 <folder for the result>. In it are bin, lib and share as they go into
# a system, and "new.tar", an empty database that is only copied at the first start. So no tool that makes one is on board, nor
# the shell that it needs.
# PostgreSQL stays borrowed: whole data and a second hub depend on its format and its replication, which are not touched here.
# It needs gcc and g++ for the chip, python3, perl, flex, bison and localedef.
set -eu
arch=$1 out=$(mkdir -p "$2" && cd "$2" && pwd)
work=${WORK:-$(cd "$(dirname "$0")" && pwd)/work}
mkdir -p "$work"
. "$(dirname "$0")/get.sh"
pg=5c839a2a08b9b87a349be97371fac6c5a2873b10 # 19.0
icu=21d1eb0f306e1141c10931e914dfc038c06121da # 78.3
get postgres postgres/postgres $pg 7b31aad7c9c2b4b1c51dd1e50b421eb0db4e0a7b598122eabd3dad1e85c266cf
lz4=ebb370ca83af193212df4dcbadcc5d87bc0de2f0 # 1.10.0
get lz4 lz4/lz4 $lz4 eb1a93e934d4fd29df6e2061ba0bf447568561764d758f4a5662c0e29370ffa9
get icu unicode-org/icu $icu f06bcab72736ee9d55689033b8198a178562354128cf38edb2afc2e67e3fd931

# Names sort the Vietnamese way, which is all that ICU is for. Of its 30 MB of data that needs under one.
cat > "$work/icu.json" <<-'JSON'
	{"localeFilter": {"filterType": "language", "includelist": ["root", "vi", "en"]},
	 "featureFilters": {"brkitr_dictionaries": "exclude", "brkitr_rules": "exclude", "brkitr_tree": "exclude", "brkitr_lstm": "exclude", "brkitr_adaboost": "exclude",
	  "confusables": "exclude", "conversion_mappings": "exclude", "curr_tree": "exclude", "lang_tree": "exclude", "rbnf_tree": "exclude", "region_tree": "exclude",
	  "stringprep": "exclude", "translit": "exclude", "unames": "exclude", "unit_tree": "exclude", "zone_tree": "exclude", "cnvalias": "exclude"}}
JSON
flags="-O2 -ffunction-sections -fdata-sections -fPIC"
make_icu() { # <chip> <more words>
	dir=$work/icu-$1
	[ -f "$dir/done" ] && return
	rm -rf "$dir" && mkdir -p "$dir" && cd "$dir"
	export ICU_DATA_FILTER_FILE="$work/icu.json" CC="$1-linux-gnu-gcc" CXX="$1-linux-gnu-g++" CFLAGS="$flags" CXXFLAGS="$flags"
	shift
	run icu sh "$work/icu-$icu/icu4c/source/configure" --prefix="$dir/to" --disable-shared --enable-static --disable-tests --disable-samples --disable-extras \
		--disable-icuio --disable-layoutex --with-data-packaging=static "$@"
	run icu make -j"$(nproc)"
	run icu make install
	touch done
}
make_pg() { # <chip>
	dir=$work/pg-$1
	[ -f "$dir/done" ] && return
	rm -rf "$dir" && mkdir -p "$dir/lz4" && cd "$dir/lz4"
	# Long values are packed with it. Those that come from a hub on Docker are too.
	"$1-linux-gnu-gcc" $flags -O3 -c "$work/lz4-$lz4"/lib/lz4*.c "$work/lz4-$lz4/lib/xxhash.c"
	"$1-linux-gnu-ar" rcs liblz4.a ./*.o
	cd "$dir"
	# Text search in other languages, Perl, Python, JIT, XML, GSS, LDAP, SSL: nobody asks for them, as only this machine reaches it.
	# The second hub's way here is encrypted by the app.
	CC="$1-linux-gnu-gcc" CXX="$1-linux-gnu-g++" CFLAGS="-O2 -ffunction-sections -fdata-sections" LDFLAGS="-Wl,--gc-sections -static-libgcc" \
		ICU_CFLAGS="-I$work/icu-$1/to/include" ICU_LIBS="-L$work/icu-$1/to/lib -licui18n -licuuc -licudata -l:libstdc++.a -lm" LZ4_CFLAGS="-I$work/lz4-$lz4/lib" LZ4_LIBS="-L$dir/lz4 -llz4" \
		run postgres sh "$work/postgres-$pg/configure" --prefix=/usr --host="$1-linux-gnu" --build=x86_64-linux-gnu --disable-nls --without-readline --without-zlib \
		--with-icu --with-lz4 --with-system-tzdata=/usr/share/zoneinfo --disable-rpath
	run postgres make -j"$(nproc)" -C src all MAKELEVEL=0
	run postgres make -C src install DESTDIR="$dir/to" MAKELEVEL=0
	touch done
}
make_icu x86_64
[ "$arch" = x86_64 ] || make_icu aarch64 --host=aarch64-linux-gnu --build=x86_64-linux-gnu --with-cross-build="$work/icu-x86_64"
make_pg x86_64
[ "$arch" = x86_64 ] || make_pg aarch64
case $arch in arm64) chip=aarch64 libs=/usr/aarch64-linux-gnu/lib ld=ld-linux-aarch64.so.1 ;; x86_64) chip=x86_64 libs=/lib/x86_64-linux-gnu ld=ld-linux-x86-64.so.2 ;; esac
built=$work/pg-$chip/to/usr
rm -rf "$out"/* && mkdir -p "$out/bin" "$out/lib/locale" "$out/lib/postgresql" "$out/share/postgresql"
for f in postgres pg_basebackup; do $chip-linux-gnu-strip -o "$out/bin/$f" "$built/bin/$f"; done
# What takes changes in from the leading hub.
$chip-linux-gnu-strip -o "$out/lib/postgresql/libpqwalreceiver.so" "$built/lib/postgresql/libpqwalreceiver.so"
$chip-linux-gnu-strip -o "$out/lib/libpq.so.5" "$built/lib/libpq.so.5"
for f in libc.so.6 libm.so.6 $ld; do cp -L "$libs/$f" "$out/lib/$f"; done
for f in $(readelf -d "$out/bin/"* "$out/lib/libpq.so.5" "$out/lib/postgresql/"* | sed -n 's/.*(NEEDED).*\[\(.*\)\]/\1/p' | sort -u); do
	[ -f "$out/lib/$f" ] || { echo "$f is missing on board" >&2; exit 1; }
done
cp -r "$built/share/postgresql/timezonesets" "$out/share/postgresql/"
# The name that the databases of today's hubs carry. Only the kinds of letters come from it, ICU sorts.
localedef -c -i C -f UTF-8 --no-archive "$out/lib/locale/en_US.utf8"

# An empty database, the same for both chips: they agree on the size and order of everything in it. PostgreSQL refuses root.
new=$(mktemp -d)
trap 'rm -rf "$new"' EXIT
cp -r "$work/pg-x86_64/to/usr" "$new/usr"
cp -r "$out/lib/locale" "$new/locale"
mkdir "$new/db"
as=
[ "$(id -u)" != 0 ] || { as="setpriv --reuid 65534 --regid 65534 --clear-groups"; chmod 755 "$new"; chown 65534:65534 "$new/db"; }
as="$as env LOCPATH=$new/locale LD_LIBRARY_PATH=$new/usr/lib TZ=UTC"
run initdb $as "$new/usr/bin/initdb" -D "$new/db" -U buddy --auth=trust --encoding=UTF8 --locale=en_US.utf8 --locale-provider=icu --icu-locale=vi --no-instructions
echo 'CREATE DATABASE buddy;' | run createdb $as "$new/usr/bin/postgres" --single -D "$new/db" postgres
# How it is reached and what it may use is told by db/src/main.rs, also to a copy that comes from a hub on Docker.
tar c -C "$new/db" --sort=name --owner=70 --group=70 . > "$out/new.tar"
du -sh "$out"/* >&2
