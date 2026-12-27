package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Cameras that offer video but no ONVIF: many Ezviz and Yoosee models, and Xiaomi through go2rtc.
// They can be watched, photographed and asked about, but they report no events and have no settings.

// rtspPaths is where makers put the main and the light picture when the person gave only an address.
var rtspPaths = [][2]string{
	{"/h264/ch1/main/av_stream", "/h264/ch1/sub/av_stream"},                          // Ezviz, Hikvision
	{"/cam/realmonitor?channel=1&subtype=0", "/cam/realmonitor?channel=1&subtype=1"}, // Imou, Dahua
	{"/onvif1", "/onvif2"},   // Yoosee
	{"/stream1", "/stream2"}, // Tapo
}

var errNoVideo = fmt.Errorf("%w: no video at the usual RTSP addresses", errUnsupported)

func isRTSP(addr string) bool {
	return strings.HasPrefix(addr, "rtsp://") || strings.HasPrefix(addr, "rtsps://")
}

// speaksRTSP reports whether a host answers RTSP on its usual port. It sends no password.
func speaksRTSP(ctx context.Context, host string) bool {
	conn, err := dialCamera(ctx, time.Second, net.JoinHostPort(host, "554"))
	if err != nil {
		return false
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	io.WriteString(conn, "OPTIONS * RTSP/1.0\r\nCSeq: 1\r\n\r\n")
	line, _ := bufio.NewReader(io.LimitReader(conn, 200)).ReadString('\n')
	return strings.HasPrefix(line, "RTSP/")
}

// rtspInput prefers TCP, which loses no picture on Wi-Fi. Some Yoosee cameras only have UDP.
var rtspInput = []string{"-rtsp_flags", "prefer_tcp", "-timeout", "10000000"}

// inputFor also knows the relay behind which a camera plays in Dahua's own format.
func inputFor(addr string) []string {
	if strings.HasPrefix(addr, "tcp://") {
		return []string{"-f", "dhav"}
	}
	return rtspInput
}

func withLogin(addr string, cam camera) string {
	u, err := url.Parse(addr)
	if err != nil {
		return addr
	}
	if cam.Username != "" {
		u.User = url.UserPassword(cam.Username, cam.Password)
	}
	return u.String()
}

// pictureSize opens a stream and returns its size, or why it would not open.
func pictureSize(ctx context.Context, addr string) (w, h int, err error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if addr, err = forPlayer(ctx, addr); err != nil {
		return 0, 0, err
	}
	cmd := exec.CommandContext(ctx, "ffprobe", append(append([]string{"-v", "error"}, rtspInput...),
		"-select_streams", "v:0", "-show_entries", "stream=width,height", "-of", "csv=p=0:s=x", addr)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, runErr := cmd.Output()
	fmt.Sscanf(string(out), "%dx%d", &w, &h)
	switch said := stderr.String(); {
	case w > 0:
		return w, h, nil
	case strings.Contains(said, "401") || strings.Contains(said, "403"):
		return 0, 0, errCameraAuth
	case strings.Contains(said, "refused") || strings.Contains(said, "timed out") || strings.Contains(said, "No route") || ctx.Err() != nil:
		return 0, 0, errCameraUnreachable
	case runErr != nil || stderr.Len() > 0:
		return 0, 0, errNoVideo
	}
	return 0, 0, errNoVideo
}

// findVideo completes an RTSP address without a path. It stops at the first refused password: cameras lock.
func findVideo(ctx context.Context, cam camera) (string, error) {
	u, err := url.Parse(cam.URL)
	if err != nil || u.Path != "" && u.Path != "/" {
		return cam.URL, err
	}
	base := u.Scheme + "://" + u.Host
	for _, p := range rtspPaths {
		if _, _, err = pictureSize(ctx, withLogin(base+p[0], cam)); !errors.Is(err, errNoVideo) {
			return base + p[0], err
		}
	}
	return "", errNoVideo
}

var rtspSizes sync.Map // address with login -> []profile: asking again would delay every start by seconds

func openRTSP(ctx context.Context, cam camera) (*onvifConn, error) {
	c := &onvifConn{cam: cam, rtsp: true}
	key := withLogin(cam.URL, cam)
	if known, ok := rtspSizes.Load(key); ok {
		c.profiles = known.([]profile)
		return c, nil
	}
	w, h, err := pictureSize(ctx, key) // errNoVideo for a path that does not exist
	if err != nil {
		return nil, err
	}
	c.profiles = []profile{{Token: "main", Name: "Hình chính", Width: w, Height: h, address: key}}
	for _, p := range rtspPaths {
		if base, ok := strings.CutSuffix(cam.URL, p[0]); ok {
			light := withLogin(base+p[1], cam)
			if w, h, err := pictureSize(ctx, light); err == nil {
				c.profiles = append(c.profiles, profile{Token: "light", Name: "Hình nhẹ", Width: w, Height: h, address: light})
			}
		}
	}
	rtspSizes.Store(key, c.profiles)
	return c, nil
}

// frame takes one picture from a stream.
func frame(ctx context.Context, addr string) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	addr, err := forPlayer(ctx, addr)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", append(append([]string{"-v", "error", "-nostdin", "-analyzeduration", "500000"}, rtspInput...),
		"-i", addr, "-map", "0:v:0", "-frames:v", "1", "-q:v", "3", "-f", "mjpeg", "pipe:1")...)
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return nil, errCameraUnreachable
	}
	return out, nil
}

// decode turns the newest whole picture of a running stream into a JPEG.
func decode(ctx context.Context, mp4 []byte) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "mp4", "-i", "pipe:0", "-frames:v", "1", "-q:v", "3", "-f", "mjpeg", "pipe:1")
	cmd.Stdin = bytes.NewReader(mp4)
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return nil, errCameraUnreachable
	}
	return out, nil
}
