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

# Recognises the faces of customers who agreed to it, on this machine. The models may be sold with a product: MIT and Apache 2.0.
FROM rust:1-alpine AS face
WORKDIR /src
COPY face/Cargo.toml face/Cargo.lock ./
COPY face/src ./src
RUN cargo build --release --locked
ARG ZOO=opencv/opencv_zoo/48b10fa505aeb51fbd127fc60a5c660040e823b7/models
ADD --checksum=sha256:8f2383e4dd3cfbb4553ea8718107fc0423210dc964f9f4280604804ed2552fa4 https://media.githubusercontent.com/media/$ZOO/face_detection_yunet/face_detection_yunet_2023mar.onnx /models/yunet.onnx
ADD --checksum=sha256:0ba9fbfa01b5270c96627c4ef784da859931e02f04419c829e83484087c34e79 https://media.githubusercontent.com/media/$ZOO/face_recognition_sface/face_recognition_sface_2021dec.onnx /models/sface.onnx
ADD https://raw.githubusercontent.com/$ZOO/face_detection_yunet/LICENSE /models/yunet.LICENSE
ADD https://raw.githubusercontent.com/$ZOO/face_recognition_sface/LICENSE /models/sface.LICENSE
RUN chmod -R a+rX /models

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
COPY --from=face /src/target/release/bv-face /usr/local/bin/bv-face
COPY --from=face /models /usr/local/share/buddy-face
COPY --from=bridge /usr/local/bin/go2rtc /usr/local/bin/go2rtc
USER 10001
EXPOSE 8080
HEALTHCHECK CMD wget -qO /dev/null http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["tini", "--", "buddy-vision"]
