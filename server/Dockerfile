FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY web ./web
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /buddy-vision .

FROM alpine:3.23
# tini reaps ffmpeg children; tzdata lets TZ set the clock that "Trợ lý Nhà" reasons with.
RUN apk add --no-cache ffmpeg ca-certificates tini tzdata \
 && adduser -D -u 10001 app && install -d -o app /data
COPY --from=build /buddy-vision /usr/local/bin/buddy-vision
USER 10001
VOLUME /data
EXPOSE 8080
HEALTHCHECK CMD wget -qO /dev/null http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["tini", "--", "buddy-vision"]
