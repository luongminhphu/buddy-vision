FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go en.json ./
COPY makers.txt ./
COPY web ./web
COPY spoke ./spoke
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /buddy-vision . \
 && for t in linux-amd64 linux-arm64 linux-arm windows-amd64; do \
      flags="-s -w"; case $t in windows-*) flags="$flags -H=windowsgui";; esac; \
      CGO_ENABLED=0 GOOS=${t%-*} GOARCH=${t#*-} go build -trimpath -ldflags="$flags" -o /spokes/$t ./spoke/app || exit 1; \
    done

# The memory card for a Raspberry Pi in another home. The server writes that home's link into it while it is downloaded.
FROM golang:1.27-alpine AS card
WORKDIR /src
COPY spoke/pi/go.mod spoke/pi/go.sum ./spoke/pi/
COPY go.mod go.sum ./
RUN cd spoke/pi && go mod download
COPY spoke ./spoke
# The card's tools want the clock of the computer they run on, and this image has none.
RUN unzip -p "$(go env GOROOT)/lib/time/zoneinfo.zip" Etc/UTC > /etc/localtime && cd spoke/pi && sh build.sh /card

FROM rust:1-alpine AS camera
WORKDIR /src
COPY camera/Cargo.toml camera/Cargo.lock ./
COPY camera/src ./src
RUN cargo build --release --locked

# Speaks with Xiaomi cameras. It runs only while there is one. The version matches go.mod.
FROM alexxit/go2rtc:1.11.0 AS bridge

FROM alpine:3.23
# tini reaps ffmpeg children; tzdata lets TZ set the clock that "Trợ lý nhà" reasons with.
RUN apk add --no-cache ffmpeg ca-certificates tini tzdata \
 && adduser -D -u 10001 app \
 && install -d -o 10001 -g 10001 -m 700 /backups # a new volume takes over whose it is
COPY --from=build /buddy-vision /usr/local/bin/buddy-vision
COPY --from=build /spokes /usr/local/share/buddy-spoke
COPY --from=card /card /usr/local/share/buddy-spoke
COPY --from=camera /src/target/release/bv-camera /usr/local/bin/bv-camera
COPY --from=bridge /usr/local/bin/go2rtc /usr/local/bin/go2rtc
USER 10001
EXPOSE 8080
HEALTHCHECK CMD wget -qO /dev/null http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["tini", "--", "buddy-vision"]
