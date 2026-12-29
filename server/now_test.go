package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
)

// Some browsers do not know H.265. What ffmpeg makes of it for them must be H.264, and not a 4K picture.
func TestPlainPicture(t *testing.T) {
	video := ffmpegVideo(t, "-vf", "scale=2560:1440", "-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-x265-params", "keyint=15:log-level=none")
	cmd := exec.Command("ffmpeg", append(append([]string{"-v", "error", "-i", "pipe:0"}, encoded(true)...), "-c:a", "copy", "-f", "mpegts", "pipe:1")...)
	cmd.Stdin = bytes.NewReader(video)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	s := &stream{ready: make(chan struct{})}
	s.serve(bytes.NewReader(out))
	if kind := s.now.format(); !strings.HasPrefix(kind, "avc1.") {
		t.Errorf("format %q", kind)
	}
	probe := exec.Command("ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "stream=width,height", "-of", "csv=p=0", "pipe:0")
	probe.Stdin = bytes.NewReader(out)
	if size, err := probe.Output(); err != nil || !strings.HasPrefix(strings.TrimSpace(string(size)), "1280,720") {
		t.Errorf("size %s, %v", size, err)
	}
}

// Converting is hard work, so only a few pictures at a time get it; more people at one of them cost nothing.
func TestPlainPicturesAreFew(t *testing.T) {
	m := newLiveManager()
	defer m.close()
	from := source{plain: true, address: func(ctx context.Context) (string, error) { <-ctx.Done(); return "", ctx.Err() }}
	for _, camera := range []string{"a", "b"} {
		if m.plainFull(camera + "/main/h264") {
			t.Fatalf("%s: no room", camera)
		}
		m.issue("s", camera, plainKey("main"), false, from)
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(what)
			}
		}
	}
	until("two pictures do not fill it", func() bool { return m.plainFull("c/main/h264") })
	if m.plainFull("a/main/h264") {
		t.Error("nobody can join a picture that is converted already")
	}
	m.drop("a")
	until("a picture that ended still counts", func() bool { return !m.plainFull("c/main/h264") })
}

// The first message to a new viewer must play by itself, for both ways to compress and with or without sound.
func TestNowStreamPlays(t *testing.T) {
	for name, codec := range map[string][]string{
		"avc1": {"-c:v", "libx264", "-g", "15", "-pix_fmt", "yuv420p"},
		"hvc1": {"-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-x265-params", "keyint=15:log-level=none"},
	} {
		video := ffmpegVideo(t, codec...)
		r, w := io.Pipe()
		s := &stream{ready: make(chan struct{})}
		go s.serve(r)
		w.Write(video) // stays open, so the stream is still running
		quiet, kind := s.now.join(false)
		loud, both := s.now.join(true)
		if quiet == nil || loud == nil {
			t.Fatal("no whole picture")
		}
		if !strings.Contains(kind, name+".") || strings.Contains(kind, "mp4a") || !strings.Contains(both, "mp4a.40.2") {
			t.Errorf("types %s and %s", kind, both)
		}
		for v, want := range map[*nowViewer]string{quiet: "video", loud: "video,audio"} {
			cmd := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type", "-of", "csv=p=0", "-f", "mp4", "pipe:0")
			cmd.Stdin = bytes.NewReader(<-v.parts)
			out, err := cmd.CombinedOutput()
			if got := strings.Join(strings.Fields(string(out)), ","); err != nil || got != want {
				t.Errorf("%s: got %q, want %q, %v", name, got, want, err)
			}
		}
		if picture, err := decode(t.Context(), s.now.keyframe()); err != nil || !bytes.HasPrefix(picture, []byte("\xff\xd8")) {
			t.Errorf("%s: no picture from the stream: %v", name, err)
		}
		w.Close()
	}
}

var (
	testSPS   = []byte{0x67, 0x42, 0xc0, 0x1f, 0xd9, 0x00, 0x78, 0x02, 0x27, 0xe5, 0x84, 0x00, 0x00, 0x03, 0x00, 0x04, 0x00, 0x00, 0x03, 0x00, 0xf0, 0x3c, 0x60, 0xc9, 0x20}
	testPPS   = []byte{0x68, 0x01}
	testWhole = [][]byte{testSPS, testPPS, {0x65, 1}}
	testDelta = [][]byte{{0x41, 1}}
)

func TestNowStreamTime(t *testing.T) {
	var f nowFeed
	f.writeH264(0, 0, testDelta)
	if v, _ := f.join(false); v != nil {
		t.Error("a viewer joined before there was a whole picture")
	}
	f.writeH264(0, 0, testWhole)
	v, _ := f.join(false)
	<-v.parts
	// 25 a second, then one second without a frame.
	for _, at := range []int64{3600, 7200, 97200, 100800, 104400, 108000, 111600, 115200, 118800} {
		f.writeH264(at, at, testDelta)
	}
	last, length := int64(timeShift), int64(3600)
	for range 9 {
		var parts fmp4.Parts
		if err := parts.Unmarshal(<-v.parts); err != nil {
			t.Fatal(err)
		}
		at := int64(parts[0].Tracks[0].BaseTime)
		if step := at - last; step < 1 || step > 2*length {
			t.Errorf("a step of %d after %d breaks the browser's stream", step, length)
		}
		last, length = at, int64(parts[0].Tracks[0].Samples[0].Duration)
	}
	if last != timeShift+118800 {
		t.Errorf("time did not catch up: %d", last-timeShift)
	}

	for range viewerQueue + 1 {
		f.writeH264(0, 0, testDelta)
	}
	if len(f.viewers) != 0 {
		t.Error("a viewer who takes nothing is still fed")
	}
	next, _ := f.join(false)
	<-next.parts
	f.writeH264(0, 0, [][]byte{testSPS, {0x68, 2}, {0x65, 1}})
	if _, ok := <-next.parts; ok {
		t.Error("a new picture size needs a new start")
	}
}

func TestNowStreamEndsWithAccess(t *testing.T) {
	a := testApp(t)
	if err := a.store.putUser("google", "a@b.co", viewer); err != nil {
		t.Fatal(err)
	}
	users, err := a.store.users()
	if err != nil {
		t.Fatal(err)
	}
	token, err := a.store.createSession(users[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	s := &stream{cancel: func() {}, ready: make(chan struct{}), done: make(chan struct{}), lastUsed: time.Now()}
	defer close(s.done)
	close(s.ready)
	s.now.writeH264(0, 0, testWhole)
	a.live.streams["cam/main"] = s
	id := a.live.issue(hashToken(token), "cam", "main", false, source{})
	srv := httptest.NewServer(a.routes())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/live/" + id + "/now.mp4")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got := make([]byte, 8)
	if _, err := io.ReadFull(resp.Body, got); err != nil || string(got[4:]) != "ftyp" { // sent at once, though the answer goes on
		t.Fatalf("start %q, %v", got, err)
	}
	if err := a.store.deleteSession(hashToken(token)); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { io.Copy(io.Discard, resp.Body); close(ended) }()
	select {
	case <-ended:
	case <-time.After(accessCheck + 5*time.Second):
		t.Error("still watching after signing out")
	}
}

func TestCloseWithRunningStream(t *testing.T) {
	m := newLiveManager()
	m.issue("s", "cam", "main", false, source{address: func(ctx context.Context) (string, error) { <-ctx.Done(); return "", ctx.Err() }})
	ended := make(chan struct{})
	go func() { m.close(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the server hangs when it stops")
	}
}

func TestOldConnectionIsRenewedMeanwhile(t *testing.T) {
	a, f := testApp(t), newFakeCamera(t, "Hikvision")
	if err := a.store.saveCamera(f.camera()); err != nil {
		t.Fatal(err)
	}
	first, err := a.conn(t.Context(), "cam")
	if err != nil {
		t.Fatal(err)
	}
	expire := func(ago time.Duration) {
		a.mu.Lock()
		defer a.mu.Unlock()
		c := a.conns["cam"]
		a.conns["cam"] = cachedConn{c.conn, time.Now().Add(-ago)}
	}
	expire(time.Second)
	if got, err := a.conn(t.Context(), "cam"); err != nil || got != first {
		t.Fatalf("had to wait for a new connection: %v", err)
	}
	for start := time.Now(); ; time.Sleep(10 * time.Millisecond) {
		if got, _ := a.conn(t.Context(), "cam"); got != first {
			break
		}
		if time.Since(start) > 5*time.Second {
			t.Fatal("never renewed")
		}
	}
	second, _ := a.conn(t.Context(), "cam")
	expire(connLife + time.Second)
	if got, err := a.conn(t.Context(), "cam"); err != nil || got == second {
		t.Errorf("used a connection that is too old: %v", err)
	}
	// What a camera is gets asked once.
	conn, _ := a.conn(t.Context(), "cam")
	for range 2 {
		if _, err := conn.describe(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths = nil
	if _, err := conn.describe(t.Context()); err != nil || len(f.paths) != 0 {
		t.Errorf("asked again: %v, %v", f.paths, err)
	}
}

func TestAsksForAWholePicture(t *testing.T) {
	video := ffmpegVideo(t, "-c:v", "libx264", "-g", "15", "-pix_fmt", "yuv420p")
	var asked atomic.Int32
	run := func(video []byte) {
		asked.Store(0)
		s := &stream{ready: make(chan struct{}), keyframe: func() { asked.Add(1) }}
		s.serve(bytes.NewReader(video))
	}
	if run(video); asked.Load() != 0 {
		t.Error("asked although the camera began with one")
	}
	cut := exec.Command("ffmpeg", "-v", "error", "-f", "mpegts", "-i", "pipe:0", "-map", "0", "-c", "copy", "-bsf:v", "noise=drop=lt(n\\,3)", "-f", "mpegts", "pipe:1")
	cut.Stdin = bytes.NewReader(video)
	out, err := cut.Output()
	if err != nil || slices.Equal(out, video) {
		t.Skip("this ffmpeg cannot drop frames")
	}
	if run(out); asked.Load() != 1 {
		t.Errorf("asked %d times, want 1", asked.Load())
	}
}
