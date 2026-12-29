package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// fakeRecorder plays a recording over RTSP the way a device does. Each case is one habit of real devices.
type fakeRecorder struct {
	h265     bool
	extraSDP string // more tracks in the description
	burst    bool   // sends faster than it was recorded
	silent   bool   // keeps the connection open after the video
	from     int    // first frame
	gop      int    // frames from one whole picture to the next, 30 when 0
	// clip tells which frames an address plays; the device then ends the connection.
	clip    func(address string) (from, to int)
	sdpSets string
	asked   chan string
}

func (f *fakeRecorder) start(t *testing.T, seconds int) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	gop := cmp.Or(f.gop, 30)
	args := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=15", "-t", fmt.Sprint(seconds), "-pix_fmt", "yuv420p"}
	if f.h265 {
		args = append(args, "-c:v", "libx265", "-x265-params", "keyint="+fmt.Sprint(gop)+":min-keyint="+fmt.Sprint(gop)+":repeat-headers=1:bframes=0:log-level=none:aud=1", "-f", "hevc", "pipe:1")
	} else {
		args = append(args, "-c:v", "libx264", "-bf", "0", "-g", fmt.Sprint(gop), "-x264-params", "repeat-headers=1:aud=1:slices=1", "-f", "h264", "pipe:1")
	}
	raw, err := exec.Command("ffmpeg", args...).Output()
	if err != nil {
		t.Fatal(err)
	}
	var frames [][][]byte
	for _, n := range bytes.Split(raw, []byte{0, 0, 1}) {
		n = bytes.TrimRight(n, "\x00")
		if len(n) == 0 {
			continue
		}
		if !f.h265 && n[0]&31 == 9 || f.h265 && n[0]>>1&63 == 35 {
			frames = append(frames, nil)
			continue
		}
		frames[len(frames)-1] = append(frames[len(frames)-1], n)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go f.talk(c, frames[f.from:])
		}
	}()
	return "rtsp://" + l.Addr().String() + "/rec"
}

func (f *fakeRecorder) talk(c net.Conn, frames [][][]byte) {
	defer c.Close()
	in := bufio.NewReader(c)
	for {
		first, err := in.ReadString('\n')
		if err != nil {
			return
		}
		seq := ""
		for {
			line, err := in.ReadString('\n')
			if err != nil {
				return
			}
			if v, ok := strings.CutPrefix(line, "CSeq: "); ok {
				seq = strings.TrimSpace(v)
			}
			if strings.TrimSpace(line) == "" {
				break
			}
			if v, ok := strings.CutPrefix(line, "Transport: "); ok {
				first += strings.TrimSpace(v)
			}
		}
		method, rest, _ := strings.Cut(first, " ")
		extra, body := "", ""
		switch method {
		case "OPTIONS":
			extra = "Public: OPTIONS, DESCRIBE, SETUP, PLAY, TEARDOWN\r\n"
		case "DESCRIBE":
			if f.clip != nil {
				address, _, _ := strings.Cut(rest, " ")
				from, to := f.clip(address)
				frames = frames[from:to]
			}
			codec := "H264"
			if f.h265 {
				codec = "H265"
			}
			body = "v=0\r\no=- 1 1 IN IP4 0.0.0.0\r\ns=x\r\nt=0 0\r\nm=video 0 RTP/AVP 96\r\na=control:trackID=1\r\na=rtpmap:96 " + codec + "/90000\r\n" + f.extraSDP
			extra = fmt.Sprintf("Content-Type: application/sdp\r\nContent-Length: %d\r\n", len(body))
		case "SETUP":
			_, how, _ := strings.Cut(rest, "RTSP/1.0")
			extra = "Session: 1\r\nTransport: " + strings.TrimSpace(how) + "\r\n"
		case "PLAY":
			extra = "Session: 1\r\n"
		}
		fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n%s\r\n%s", seq, extra, body)
		if method == "PLAY" {
			go io.Copy(io.Discard, in)
			f.send(c, frames)
			return
		}
	}
}

func (f *fakeRecorder) send(c net.Conn, frames [][][]byte) {
	n := uint16(0)
	packet := func(ts uint32, last bool, parts ...[]byte) error {
		p := []byte{'$', 0, 0, 0, 0x80, 96, 0, 0, 0, 0, 0, 0, 0, 0, 0, 7}
		if last {
			p[5] |= 0x80
		}
		n++
		binary.BigEndian.PutUint16(p[6:], n)
		binary.BigEndian.PutUint32(p[8:], ts)
		for _, x := range parts {
			p = append(p, x...)
		}
		binary.BigEndian.PutUint16(p[2:], uint16(len(p)-4))
		_, err := c.Write(p)
		return err
	}
	began := time.Now()
	for i, nals := range frames {
		if !f.burst {
			time.Sleep(time.Until(began.Add(time.Duration(i) * time.Second / 15)))
		}
		ts := uint32(1000 + i*6000)
		for j, nal := range nals {
			end := j == len(nals)-1
			if len(nal) <= 1200 {
				if packet(ts, end, nal) != nil {
					return
				}
				continue
			}
			head, rest := 1, nal[1:]
			if f.h265 {
				head, rest = 2, nal[2:]
			}
			for start := true; len(rest) > 0; start = false {
				k := min(1200, len(rest))
				var mark byte
				if start {
					mark |= 0x80
				}
				if k == len(rest) {
					mark |= 0x40
				}
				fu := []byte{nal[0]&0xE0 | 28, mark | nal[0]&31}
				if head == 2 {
					fu = []byte{nal[0]&0x81 | 49<<1, nal[1], mark | nal[0]>>1&63}
				}
				if packet(ts, end && k == len(rest), fu, rest[:k]) != nil {
					return
				}
				rest = rest[k:]
			}
		}
	}
	if f.clip != nil {
		return
	}
	time.Sleep(time.Minute) // a device keeps the connection
}

const silentSound = "m=audio 0 RTP/AVP 0\r\na=control:trackID=2\r\na=rtpmap:0 PCMU/8000\r\n"

// TestRecordingPlays checks that the picture comes soon, and from the moment that was asked for.
func TestRecordingPlays(t *testing.T) {
	for name, f := range map[string]*fakeRecorder{
		"H.264":                         {},
		"H.265":                         {h265: true},
		"sound announced, none sent":    {extraSDP: silentSound},
		"H.265 and no sound sent":       {h265: true, extraSDP: silentSound},
		"begins between whole pictures": {from: 10},
		"faster than it happened":       {burst: true},
		"whole pictures 10 s apart":     {gop: 150},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			addr := f.start(t, 20)
			s := &stream{ready: make(chan struct{}), tally: &tally{}, began: time.Now().Add(-time.Hour)}
			ended := make(chan error, 1)
			go func() { ended <- s.read(t.Context(), false, addr) }()
			select {
			case <-s.ready:
			case err := <-ended:
				t.Fatalf("ended: %v", err)
			case <-time.After(15 * time.Second):
				t.Fatal("no picture")
			}
			time.Sleep(4 * time.Second)
			if s.now.keyframe() == nil {
				t.Error("no picture to show at once")
			}
			if f.gop > 0 {
				return // HLS needs the next whole picture before it can start
			}
			rec := httptest.NewRecorder()
			if s.out.hls == nil {
				t.Fatal("a recording has to be kept from its beginning")
			}
			s.out.hls.Handle(rec, httptest.NewRequest("GET", "/video1_stream.m3u8", nil))
			if !strings.Contains(rec.Body.String(), "video1_part0.mp4") {
				t.Errorf("the first pictures are gone: %s", rec.Body)
			}
			select {
			case err := <-ended:
				t.Errorf("20 s of video were over after 4: %v", err)
			default:
			}
		})
	}
}
