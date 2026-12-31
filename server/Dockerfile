FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go en.json ./
COPY makers.txt ./
COPY web ./web
COPY releases ./releases
COPY onvif ./onvif
COPY spoke ./spoke
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /buddy-vision .

# YOLOX-Tiny, which finds people. Too large for the repository, and GitHub is sometimes away for a moment.
FROM alpine:3.23 AS yolox
RUN set -e; for wait in 5 15 45 90 0; do wget -q -O /yolox.onnx https://github.com/Megvii-BaseDetection/YOLOX/releases/download/0.1.1rc0/yolox_tiny.onnx && break; sleep $wait; done; \
    echo "427cc366d34e27ff7a03e2899b5e3671425c262ea2291f88bb942bc1cc70b0f7  /yolox.onnx" | sha256sum -c

# bv-look finds people for a spoke that is cut off, see spoke/finder.go. A static program with the model inside, for both
# kinds of chip, built on whatever builds: clang assembles tract's routines for the other one.
# A full version, so that the same source gives the same program and homes don't fetch it anew for nothing.
FROM --platform=$BUILDPLATFORM rust:1.100.1-alpine3.23 AS look
WORKDIR /src
RUN apk add --no-cache clang llvm && rustup target add x86_64-unknown-linux-musl aarch64-unknown-linux-musl
ENV BV_YOLOX=/yolox.onnx AR_x86_64_unknown_linux_musl=llvm-ar AR_aarch64_unknown_linux_musl=llvm-ar \
    CC_x86_64_unknown_linux_musl=clang CFLAGS_x86_64_unknown_linux_musl=--target=x86_64-linux-musl \
    CC_aarch64_unknown_linux_musl=clang CFLAGS_aarch64_unknown_linux_musl=--target=aarch64-linux-musl
COPY --from=yolox /yolox.onnx /yolox.onnx
COPY face/Cargo.toml face/Cargo.lock ./
COPY face/hailo ./hailo
# The builder's own chip links as usual, the other one with the linker that comes with Rust.
RUN printf '%s\n' 'set -e' 'host=$(rustc -vV | sed -n "s/^host: //p")' 'for arch in x86_64 aarch64; do' \
      '  t=$arch-unknown-linux-musl' \
      '  [ $t = $host ] || export CARGO_TARGET_$(echo $t | tr a-z- A-Z_)_LINKER=rust-lld' \
      '  cargo build --release --locked --features look --bin bv-look --target $t' 'done' > /build.sh
# The libraries first, with an empty program, as in "face" below.
RUN mkdir src && echo 'fn main() {}' | tee src/main.rs > src/look.rs && sh /build.sh && rm -r src
COPY face/src ./src
RUN touch src/look.rs && sh /build.sh && mv target/x86_64-unknown-linux-musl/release/bv-look /look-linux-amd64 \
    && mv target/aarch64-unknown-linux-musl/release/bv-look /look-linux-arm64 && rm -rf target "$CARGO_HOME/registry"

# The helper for other homes. It has a stage of its own, so it is built again only when it changes.
FROM golang:1.27-alpine AS spokes
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY onvif ./onvif
COPY spoke ./spoke
# Set in GitHub Actions, which signs what comes out. See spoke/release.go.
ARG OFFICIAL= BUILT=
RUN package=github.com/luongminhphu/buddy-vision/server/spoke; for t in linux-amd64 linux-arm64 linux-arm windows-amd64; do \
      flags="-s -w -X $package.official=$OFFICIAL -X $package.built=$BUILT"; case $t in windows-*) flags="$flags -H=windowsgui";; esac; \
      CGO_ENABLED=0 GOOS=${t%-*} GOARCH=${t#*-} go build -trimpath -ldflags="$flags" -o /spokes/$t ./spoke/app || exit 1; \
    done && rm -rf /root/.cache
# Here, so that they go wherever the programs go, also when GitHub Actions puts the signed ones in place of this stage.
COPY --from=look /look-* /spokes/

# The memory card for a Raspberry Pi in another home. The server writes that home's link into it while it is downloaded.
FROM golang:1.27-alpine AS card
WORKDIR /src
COPY spoke/pi/go.mod spoke/pi/go.sum ./spoke/pi/
COPY go.mod go.sum ./
RUN cd spoke/pi && go mod download
COPY onvif ./onvif
COPY spoke ./spoke
ARG SYSTEM=0
RUN apk add --no-cache mtools
# The card's tools want the clock of the computer they run on, and this image has none.
RUN unzip -p "$(go env GOROOT)/lib/time/zoneinfo.zip" Etc/UTC > /etc/localtime && cd spoke/pi && SYSTEM=$SYSTEM sh build.sh /card && rm -rf /root/.cache

# Both for GitHub Actions to sign. It then builds the rest around these files, for every kind of chip.
FROM scratch AS apart
COPY --from=spokes /spokes /spokes
COPY --from=card /card /card

FROM rust:1-alpine AS camera
WORKDIR /src
COPY camera/Cargo.toml camera/Cargo.lock ./
COPY camera/src ./src
RUN cargo build --release --locked && mv target/release/bv-camera / && rm -rf target "$CARGO_HOME/registry"

# Finds people, and recognises the faces of those who agreed to it, on this machine. The models may be sold with a product: MIT and Apache 2.0.
FROM rust:1-alpine AS face
WORKDIR /src
COPY face/Cargo.toml face/Cargo.lock ./
COPY face/hailo ./hailo
# The libraries take the longest and seldom change, so they are built before our own code, with an empty program.
RUN mkdir src && echo 'fn main() {}' > src/main.rs && cargo build --release --locked && rm -r src
COPY face/src ./src
RUN touch src/main.rs && cargo build --release --locked && mv target/release/bv-face / && rm -rf target "$CARGO_HOME/registry"
COPY face/models /models
COPY --from=yolox /yolox.onnx /models/yolox.onnx
# Too large for the repository. GitHub is sometimes away for a moment, so it is asked more than once.
RUN set -e; get() { \
      for wait in 5 15 45 90 0; do wget -q -O "/models/$1" "$3" && break; sleep $wait; done; \
      echo "$2  /models/$1" | sha256sum -c; \
    }; \
    zoo=https://media.githubusercontent.com/media/opencv/opencv_zoo/48b10fa505aeb51fbd127fc60a5c660040e823b7/models; \
    get sface.onnx 0ba9fbfa01b5270c96627c4ef784da859931e02f04419c829e83484087c34e79 $zoo/face_recognition_sface/face_recognition_sface_2021dec.onnx; \
    get person.onnx 0579683334d4b9440221606dcb461656dd0dc64143b18f48faedaced9b4f580d $zoo/person_reid_youtureid/person_reid_youtu_2021nov.onnx; \
    chmod -R a+rX /models

# Speaks with Xiaomi cameras. It runs only while there is one. The version matches go.mod.
FROM alexxit/go2rtc:1.11.0 AS bridge

FROM alpine:3.23
# tini reaps ffmpeg children; tzdata lets TZ set the clock that "Trợ lý nhà" reasons with.
# CI passes the week, so that a kept layer still gets the newest security fixes.
ARG WEEK
RUN apk add --no-cache ffmpeg ca-certificates tini tzdata iptables \
 && adduser -D -u 10001 app \
 && install -d -o 10001 -g 10001 /hub /zigbee \
 && install -d -o 10001 -g 10001 -m 700 /backups # a new volume takes over whose it is
COPY --from=build /buddy-vision /usr/local/bin/buddy-vision
COPY --from=spokes /spokes /usr/local/share/buddy-spoke
COPY --from=card /card /usr/local/share/buddy-spoke
COPY --from=camera /bv-camera /usr/local/bin/bv-camera
COPY --from=face /bv-face /usr/local/bin/bv-face
COPY --from=face /models /usr/local/share/buddy-face
COPY --from=bridge /usr/local/bin/go2rtc /usr/local/bin/go2rtc
USER 10001
EXPOSE 8080
HEALTHCHECK CMD wget -qO /dev/null http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["tini", "--", "buddy-vision"]
