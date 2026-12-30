#!/bin/sh
# Builds ffmpeg and ffprobe for the hub: ffmpeg.sh arm64|x86_64 <folder for the result>. It stays borrowed, as cameras have too
# many formats of their own, but only what the server asks of it is in: see server/live.go, camera.go, rtsp.go, shrink.go and
# lookback.go. It needs nasm for x86_64.
set -eu
arch=$1 out=$(mkdir -p "$2" && cd "$2" && pwd)
work=${WORK:-$(cd "$(dirname "$0")" && pwd)/work}
mkdir -p "$work"
. "$(dirname "$0")/get.sh"
ff=74e4393595cf2b5857f0da925c4e0dd74ea306e5 # 9.1
x264=31e19f92f00c7003fa115047ce50978bc98c3a0d # stable
get ffmpeg FFmpeg/FFmpeg $ff 4ae3618b0d38a14bb8f86a6b90de63c4b6b55d4de8e812a4900d07d2188b54de
get x264 mirror/x264 $x264 d053c9d86988d6bc78237ca5205865c5ddf99c98ef4cd9927eec8f6d388f6dd9
if [ ! -d "$work/mbedtls-3.6.8" ]; then # not from the repository, where files that it generates are not in
	curl -sSfL --retry 4 -o "$work/mbedtls.tar" https://github.com/Mbed-TLS/mbedtls/releases/download/mbedtls-3.6.8/mbedtls-3.6.8.tar.bz2
	echo "bc54b818e87f49c0b3281dd85d24adaede0e63b4e822e3fbd49c005a38b9595b  $work/mbedtls.tar" | sha256sum -c >&2
	tar xjf "$work/mbedtls.tar" -C "$work"
fi
case $arch in arm64) chip=aarch64 cpu=cortex-a72 ;; x86_64) chip=x86_64 cpu=x86-64-v2 ;; esac
cross=$chip-linux-gnu-
# x264 encodes for players that don't know a camera's format. Nothing else as good is free.
dir=$work/x264-$chip
if [ ! -f "$dir/done" ]; then
	rm -rf "$dir" && cp -r "$work/x264-$x264" "$dir" && cd "$dir"
	[ "$arch" = arm64 ] && as="$cross"gcc || as=nasm
	CC=${cross}gcc AS=$as run x264 ./configure --prefix="$dir/to" --host=$chip-linux-gnu --cross-prefix=$cross --enable-static --enable-pic --disable-cli --disable-opencl --disable-avs \
		--disable-swscale --disable-lavf --disable-ffms --disable-gpac --disable-lsmash --disable-interlaced --bit-depth=8 --chroma-format=420 --enable-strip
	run x264 make -j"$(nproc)" install
	touch done
fi
# For cameras whose video is encrypted on its way (rtsps).
dir=$work/mbedtls-$chip
if [ ! -f "$dir/done" ]; then
	rm -rf "$dir" && cp -r "$work/mbedtls-3.6.8" "$dir" && cd "$dir"
	run mbedtls make -j"$(nproc)" no_test CC=${cross}gcc AR=${cross}ar CFLAGS="-O2 -fPIC -ffunction-sections -fdata-sections"
	run mbedtls make install DESTDIR="$dir/to"
	touch done
fi
# A camera signs its certificate itself, so ffmpeg must not ask for a better one. Until 9 it did not, and on Docker it does not.
sed -i '/"Verify the peer certificate"/s/{ \.i64 = 1 }, 0, 1/{ .i64 = 0 }, 0, 1/' "$work/ffmpeg-$ff/libavformat/tls.h"
[ "$(grep -c '"Verify the peer certificate".*i64 = 0 }' "$work/ffmpeg-$ff/libavformat/tls.h")" = 2 ]
dir=$work/ffmpeg-$chip
rm -rf "$dir" && mkdir "$dir" && cd "$dir"
run ffmpeg env PKG_CONFIG_LIBDIR="$work/x264-$chip/to/lib/pkgconfig" sh "$work/ffmpeg-$ff/configure" --prefix=/usr --arch=$chip --cpu=$cpu --target-os=linux --enable-cross-compile \
	--cross-prefix=$cross --pkg-config=pkg-config --pkg-config-flags=--static --extra-cflags="-I$work/mbedtls-$chip/to/include" --extra-ldflags="-L$work/mbedtls-$chip/to/lib" --enable-gpl --enable-version3 --enable-libx264 --enable-mbedtls \
	--disable-everything --disable-autodetect --disable-doc --disable-debug --disable-avdevice --disable-ffplay --disable-iconv --enable-shared --disable-static --disable-symver \
	--enable-protocol=pipe,file,rtp,tcp,udp,tls \
	--enable-demuxer=rtsp,sdp,rtp,mov,mpegts,h264,hevc,mjpeg,aac,pcm_alaw,pcm_mulaw,pcm_s16le,pcm_s16be,g726,g726le,image_jpeg_pipe,image_webp_pipe,image_bmp_pipe,image2pipe \
	--enable-muxer=mpegts,adts,mjpeg \
	--enable-decoder=h264,hevc,mpeg4,mjpeg,h263,aac,aac_latm,pcm_alaw,pcm_mulaw,pcm_s16le,pcm_s16be,adpcm_g722,adpcm_g726,adpcm_g726le,opus,mp2,mp3,webp,bmp \
	--enable-encoder=libx264,aac,mjpeg \
	--enable-parser=h264,hevc,mpeg4video,mjpeg,aac,aac_latm,h263,opus,mpegaudio,webp,bmp \
	--enable-bsf=h264_mp4toannexb,hevc_mp4toannexb,aac_adtstoasc,extract_extradata \
	--enable-filter=scale,format,aformat,aresample,null,anull,copy,trim,atrim,buffer,buffersink,abuffer,abuffersink,fps,setpts,asetpts
run ffmpeg make -j"$(nproc)"
run ffmpeg make install DESTDIR="$dir/to"
# Shared, so that both tools use the same parts, and the C library of PostgreSQL, which also knows how to ask for names.
rm -rf "$out"/* && mkdir "$out/bin" "$out/lib"
for tool in ffmpeg ffprobe; do ${cross}strip -o "$out/bin/$tool" "$dir/to/usr/bin/$tool"; done
for lib in "$dir"/to/usr/lib/lib*.so.*.*.*; do
	${cross}strip --strip-unneeded -o "$out/lib/$(${cross}readelf -d "$lib" | sed -n 's/.*(SONAME).*\[\(.*\)\]/\1/p')" "$lib"
done
du -sh "$out"/*/* >&2
