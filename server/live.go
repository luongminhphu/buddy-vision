package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	streamIdle   = 30 * time.Second // no viewer asked for this long: stop pulling from the camera
	ticketIdle   = 10 * time.Minute // a paused player can resume within this
	streamWarmup = 20 * time.Second
)

// liveManager turns a camera's RTSP into HLS with one ffmpeg per watched profile. A player
// cannot send our bearer token, so it gets a random address tied to the viewer's session.
type liveManager struct {
	dir     string
	mu      sync.Mutex
	streams map[string]*stream
	tickets map[string]*ticket
}

type ticket struct {
	key, session string
	lastUsed     time.Time
	source       func(context.Context) (string, error)
}

type stream struct {
	dir      string
	cancel   context.CancelFunc
	done     chan struct{}
	lastUsed time.Time
}

func newLiveManager(dir string) *liveManager {
	m := &liveManager{dir: dir, streams: map[string]*stream{}, tickets: map[string]*ticket{}}
	go func() {
		for range time.Tick(5 * time.Second) {
			m.reap(time.Now())
		}
	}()
	return m
}

func (m *liveManager) issue(session, cameraID, profileToken string, source func(context.Context) (string, error)) string {
	id := rand.Text()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tickets[id] = &ticket{key: cameraID + "/" + profileToken, session: session, lastUsed: time.Now(), source: source}
	return id
}

func (m *liveManager) reap(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, t := range m.tickets {
		if now.Sub(t.lastUsed) > ticketIdle {
			delete(m.tickets, id)
		}
	}
	for key, s := range m.streams {
		if now.Sub(s.lastUsed) > streamIdle {
			s.cancel()
			delete(m.streams, key)
		}
	}
}

// drop forgets a camera that was changed or removed.
func (m *liveManager) drop(cameraID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, t := range m.tickets {
		if strings.HasPrefix(t.key, cameraID+"/") {
			delete(m.tickets, id)
		}
	}
	for key, s := range m.streams {
		if strings.HasPrefix(key, cameraID+"/") {
			s.cancel()
			delete(m.streams, key)
		}
	}
}

func (m *liveManager) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.streams {
		s.cancel()
		<-s.done
	}
}

// touch returns the running stream of a ticket, starting it if needed.
func (m *liveManager) touch(t *ticket) (*stream, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t.lastUsed = time.Now()
	s := m.streams[t.key]
	if s != nil {
		select {
		case <-s.done: // ffmpeg exited, for example because the camera restarted
		default:
			s.lastUsed = time.Now()
			return s, nil
		}
	}
	dir, err := os.MkdirTemp(m.dir, "live-")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s = &stream{dir: dir, cancel: cancel, done: make(chan struct{}), lastUsed: time.Now()}
	m.streams[t.key] = s
	go func() {
		defer close(s.done)
		defer os.RemoveAll(dir)
		defer cancel()
		if err := transcode(ctx, dir, t.source); err != nil && ctx.Err() == nil {
			slog.Warn("live stream ended", "stream", t.key, "err", err)
		}
	}()
	return s, nil
}

var urlPassword = regexp.MustCompile(`(rtsps?://)[^@\s]*@`)

func run(cmd *exec.Cmd) (string, error) {
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err := cmd.Run()
	if err != nil {
		text := stderr.String()
		err = errors.New(err.Error() + ": " + urlPassword.ReplaceAllString(text[max(0, len(text)-500):], "$1"))
	}
	return strings.TrimSpace(out.String()), err
}

func transcode(ctx context.Context, dir string, source func(context.Context) (string, error)) error {
	addr, err := source(ctx)
	if err != nil {
		return err
	}
	if u, err := url.Parse(addr); err != nil || (u.Scheme != "rtsp" && u.Scheme != "rtsps") {
		return errUnsupported
	}
	input := []string{"-rtsp_transport", "tcp", "-timeout", "10000000", "-i", addr}
	codec, err := run(exec.CommandContext(ctx, "ffprobe", append([]string{"-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=codec_name", "-of", "default=nw=1:nk=1"}, input...)...))
	if err != nil {
		return err
	}
	video := []string{"-c:v", "libx264", "-preset", "veryfast", "-tune", "zerolatency", "-pix_fmt", "yuv420p", "-g", "30"}
	switch strings.Fields(codec + " ?")[0] {
	case "h264":
		video = []string{"-c:v", "copy"}
	case "hevc":
		video = []string{"-c:v", "copy", "-tag:v", "hvc1"} // the only HEVC tag Apple players accept
	}
	args := append([]string{"-v", "error", "-nostdin"}, input...)
	args = append(args, "-map", "0:v:0", "-map", "0:a:0?")
	args = append(args, video...)
	args = append(args, "-c:a", "aac", "-ac", "1", "-ar", "44100",
		"-f", "hls", "-hls_time", "1", "-hls_list_size", "6", "-hls_segment_type", "fmp4",
		"-hls_flags", "delete_segments+omit_endlist", "-hls_start_number_source", "epoch", "index.m3u8")
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.Dir = dir
	_, err = run(cmd)
	return err
}

var liveFile = regexp.MustCompile(`^(index\.m3u8|init\.mp4|index\d+\.m4s)$`)

func (a *app) serveLive(w http.ResponseWriter, r *http.Request) {
	m, name := a.live, r.PathValue("file")
	m.mu.Lock()
	t := m.tickets[r.PathValue("ticket")]
	m.mu.Unlock()
	if t == nil || !liveFile.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	// Signing out or removing a person also ends what they are watching.
	if _, err := a.store.sessionUser(t.session); err != nil {
		http.NotFound(w, r)
		return
	}
	s, err := m.touch(t)
	if err != nil {
		fail(w, r, err)
		return
	}
	file := filepath.Join(s.dir, name)
	if name == "index.m3u8" {
		for deadline := time.Now().Add(streamWarmup); ; {
			if _, err := os.Stat(file); err == nil {
				break
			}
			select {
			case <-r.Context().Done():
				return
			case <-s.done:
				http.Error(w, "stream failed", http.StatusBadGateway)
				return
			case <-time.After(100 * time.Millisecond):
			}
			if time.Now().After(deadline) {
				http.Error(w, "stream did not start", http.StatusGatewayTimeout)
				return
			}
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	} else {
		w.Header().Set("Content-Type", "video/mp4")
	}
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, file)
}
