package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mpegts"
	tscodecs "github.com/bluenviron/mediacommon/v2/pkg/formats/mpegts/codecs"
)

// asCamera writes a recording the way bv-camera does. With phone set, the sound is a silent telephone line.
func asCamera(t *testing.T, video []byte, phone string) []byte {
	t.Helper()
	in := &mpegts.Reader{R: bytes.NewReader(video)}
	if err := in.Initialize(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	put := func(kind byte, at int64, data []byte) {
		out.WriteByte(kind)
		binary.Write(&out, binary.BigEndian, at)
		binary.Write(&out, binary.BigEndian, uint32(len(data)))
		out.Write(data)
	}
	kind, config := "", ""
	for _, track := range in.Tracks() {
		switch codec := track.Codec.(type) {
		case *tscodecs.H264:
			kind = "h264"
		case *tscodecs.H265:
			kind = "h265"
		case *tscodecs.MPEG4Audio:
			raw, _ := codec.Config.Marshal()
			config = hex.EncodeToString(raw)
			if phone == "" {
				in.OnDataMPEG4Audio(track, func(pts int64, frames [][]byte) error {
					for i, f := range frames {
						put('A', pts+int64(i)*1024*videoRate/int64(codec.Config.SampleRate), f)
					}
					return nil
				})
			}
			continue
		}
		show := func(pts, _ int64, frame [][]byte) error {
			data, err := h264.AVCC(frame).Marshal()
			put('V', pts, data)
			if phone != "" {
				put('A', pts, bytes.Repeat([]byte{0xd5}, 8000/15))
			}
			return err
		}
		if kind == "h264" {
			in.OnDataH264(track, show)
		} else {
			in.OnDataH265(track, show)
		}
	}
	for in.Read() == nil {
	}
	about := fmt.Sprintf(`{"video":"%s","audio":"aac","rate":44100,"channels":1,"config":"%s"}`+"\n", kind, config)
	if phone != "" {
		about = fmt.Sprintf(`{"video":"%s","audio":"%s","rate":8000,"channels":1,"config":""}`+"\n", kind, phone)
	}
	return append([]byte(about), out.Bytes()...)
}

func TestServeCamera(t *testing.T) {
	for name, c := range map[string]struct {
		phone string
		codec []string
	}{
		"H.264":          {"", []string{"-c:v", "libx264", "-g", "15", "-pix_fmt", "yuv420p"}}, // with B-frames
		"H.265":          {"", []string{"-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-x265-params", "keyint=15:log-level=none"}},
		"telephone line": {"pcma", []string{"-c:v", "libx264", "-g", "15", "-pix_fmt", "yuv420p"}},
	} {
		sent := asCamera(t, ffmpegVideo(t, c.codec...), c.phone)
		s := &stream{ready: make(chan struct{})}
		s.heard.Store(time.Now().Unix())
		in, feed := newPipe(sent)
		ended := make(chan error, 1)
		go func() { ended <- s.serveCamera(t.Context(), bufio.NewReader(in)) }()
		var pictures, sounds int
		for start := time.Now(); (pictures == 0 || sounds == 0) && time.Since(start) < 10*time.Second; time.Sleep(20 * time.Millisecond) {
			s.now.mu.Lock()
			pictures, sounds = 0, 0
			for _, p := range s.now.group {
				if p.sound {
					sounds++
				} else {
					pictures++
				}
			}
			s.now.mu.Unlock()
		}
		if pictures == 0 || sounds == 0 {
			t.Errorf("%s: %d pictures and %d sounds", name, pictures, sounds)
		}
		if picture, err := decode(t.Context(), s.now.keyframe()); err != nil || len(picture) == 0 {
			t.Errorf("%s: no picture: %v", name, err)
		}
		close(feed)
		if err := <-ended; err == nil {
			t.Errorf("%s: ended without a reason", name)
		}
	}
}

// Nobody listens: the pictures come without a converter. HLS, asked for late, starts with the pictures that are there.
func TestOnlyWhatIsAskedFor(t *testing.T) {
	sent := asCamera(t, ffmpegVideo(t, "-c:v", "libx264", "-g", "45", "-pix_fmt", "yuv420p"), "pcma")
	s := &stream{ready: make(chan struct{})}
	in, feed := newPipe(sent)
	ended := make(chan error, 1)
	go func() { ended <- s.serveCamera(t.Context(), bufio.NewReader(in)) }()
	defer func() { close(feed); <-ended }()
	<-s.ready
	group := func() (pictures, sounds int) {
		s.now.mu.Lock()
		defer s.now.mu.Unlock()
		for _, p := range s.now.group {
			if p.sound {
				sounds++
			} else {
				pictures++
			}
		}
		return pictures, sounds
	}
	time.Sleep(500 * time.Millisecond) // six seconds of video, whole pictures at 0 and 3
	if pictures, sounds := group(); pictures < 2 || sounds > 0 {
		t.Errorf("%d pictures, %d sounds that nobody asked for", pictures, sounds)
	}
	s.out.mu.Lock()
	if s.out.hls != nil {
		t.Error("HLS runs for nobody")
	}
	s.out.mu.Unlock()
	hls, err := s.out.forHLS()
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	hls.Handle(rec, httptest.NewRequestWithContext(ctx, "GET", "/video1_stream.m3u8", nil))
	if !strings.Contains(rec.Body.String(), "video1_part0.mp4") {
		t.Errorf("HLS waits for the next whole picture: %s", rec.Body)
	}
	s.out.mu.Lock()
	s.out.asked = time.Now().Add(-2 * streamIdle)
	s.out.mu.Unlock()
	if err := s.out.picture(videoRate*100, videoRate*100, testDelta); err != nil || s.out.hls != nil {
		t.Errorf("HLS goes on for nobody: %v", err)
	}
}

// newPipe gives the data and then nothing, until the channel is closed.
func newPipe(data []byte) (*endless, chan struct{}) {
	c := make(chan struct{})
	return &endless{bytes.NewReader(data), c}, c
}

type endless struct {
	*bytes.Reader
	ended chan struct{}
}

func (e *endless) Read(p []byte) (int, error) {
	n, err := e.Reader.Read(p)
	if err != nil {
		<-e.ended
	}
	return n, err
}

func TestReaderFitsTheCamera(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	log := filepath.Join(bin, "log")
	script := func(name, text string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\necho "+name+" \"$@\" >> "+log+"\n"+text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	script("ffmpeg", "exit 1")
	pull := func(m *liveManager, from source) (string, error) {
		os.Remove(log)
		s := &stream{ready: make(chan struct{})}
		s.tally = &tally{}
		err := m.pull(t.Context(), "cam/main", s, from)
		said, _ := os.ReadFile(log)
		return string(said), err
	}
	from := source{address: func(context.Context) (string, error) { return "rtsp://admin:s3cret@127.0.0.1/x", nil }}
	for code, want := range map[int]error{2: errCameraAuth, 3: errCameraUnreachable} {
		script("bv-camera", fmt.Sprintf("read address; echo no >&2; exit %d", code))
		said, err := pull(newLiveManager(), from)
		if !errors.Is(err, want) || strings.Contains(said, "ffmpeg") { // a second try with a wrong password locks the camera
			t.Errorf("code %d: %v, ran %q", code, err, said)
		}
		if strings.Contains(said, "s3cret") {
			t.Error("the password is among the arguments")
		}
	}
	script("bv-camera", "exit 4")
	m := newLiveManager()
	if said, _ := pull(m, from); !strings.Contains(said, "bv-camera") || !strings.Contains(said, "ffmpeg") {
		t.Errorf("ran %q, want both", said)
	}
	if said, _ := pull(m, from); strings.Contains(said, "bv-camera") {
		t.Error("tries the wrong reader every time")
	}
	from.recorded = time.Now()
	if said, _ := pull(newLiveManager(), from); strings.Contains(said, "bv-camera") {
		t.Error("bv-camera cannot ask for a time in a recording")
	}
}
