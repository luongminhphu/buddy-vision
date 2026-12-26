package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bluenviron/gohlslib/v2"
	"github.com/bluenviron/gohlslib/v2/pkg/codecs"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h265"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mpegts"
	tscodecs "github.com/bluenviron/mediacommon/v2/pkg/formats/mpegts/codecs"
)

const (
	streamIdle   = 30 * time.Second // no viewer asked for this long: stop pulling from the camera
	ticketIdle   = 10 * time.Minute // a paused player can resume within this
	streamWarmup = 20 * time.Second
	restartAfter = 3 * time.Second
	warmStreams  = 8 // cameras that send video before anyone opens them
)

// liveManager turns a camera's RTSP into Low-Latency HLS. However many people watch a profile,
// the camera sends it once: one ffmpeg reads it, and every viewer is served from the same memory.
// A player cannot send our bearer token, so it gets a random address tied to the viewer's session.
type liveManager struct {
	mu      sync.Mutex
	streams map[string]*stream
	tickets map[string]*ticket
	encode  map[string]bool // streams in a format that players do not know
	tallies map[string]*tally
}

// tally is what a camera has sent since the server started, for the admins' monitor.
type tally struct {
	bytes  atomic.Int64
	failed time.Time // when live video last broke off by itself
}

func (t *tally) Write(p []byte) (int, error) { t.bytes.Add(int64(len(p))); return len(p), nil }

// tally finds the one of a stream. The caller holds the lock.
func (m *liveManager) tally(key string) *tally {
	camera, _, _ := strings.Cut(key, "/")
	if m.tallies[camera] == nil {
		m.tallies[camera] = &tally{}
	}
	return m.tallies[camera]
}

func (m *liveManager) traffic(cameraID string) (bytes int64, failed time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tally(cameraID)
	return t.bytes.Load(), t.failed
}

type ticket struct {
	key, session string
	lastUsed     time.Time
	once         bool    // a recording: ends for good, for this viewer alone
	played       *stream // of a recording
	source       source
}

// source is where a stream comes from.
type source struct {
	address  func(context.Context) (string, error)
	keyframe func(context.Context) // asks the camera for a whole picture now; nil when it cannot
}

type stream struct {
	cancel   context.CancelFunc
	ready    chan struct{} // closed once muxer is set
	muxer    *gohlslib.Muxer
	now      nowFeed
	keyframe func() // nil when the camera cannot be asked
	done     chan struct{}
	ended    time.Time // set before done is closed
	lastUsed time.Time
	tally    *tally
}

func newLiveManager() *liveManager {
	m := &liveManager{streams: map[string]*stream{}, tickets: map[string]*ticket{}, encode: map[string]bool{}, tallies: map[string]*tally{}}
	go func() {
		for range time.Tick(5 * time.Second) {
			m.reap(time.Now())
		}
	}()
	return m
}

func (m *liveManager) issue(session, cameraID, profileToken string, once bool, from source) string {
	id := rand.Text()
	t := &ticket{key: cameraID + "/" + profileToken, session: session, lastUsed: time.Now(), once: once, source: from}
	m.mu.Lock()
	if once {
		t.key += "/" + id
		// A viewer who seeks leaves the old place, and a memory card can play only one or two at a time.
		for old, x := range m.tickets {
			if x.once && x.session == session && strings.HasPrefix(x.key, cameraID+"/") {
				m.end(old, x)
			}
		}
	}
	m.tickets[id] = t
	m.mu.Unlock()
	m.touch(t) // the camera starts sending while the player still loads
	return id
}

// end stops a recording being played. The caller holds the lock.
func (m *liveManager) end(id string, t *ticket) {
	if s := m.streams[t.key]; s != nil {
		s.cancel()
	}
	delete(m.streams, t.key)
	delete(m.encode, t.key)
	delete(m.tickets, id)
}

func (m *liveManager) reap(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, t := range m.tickets {
		if t.once && now.Sub(t.lastUsed) > streamIdle {
			m.end(id, t) // resuming would start it over from its beginning
		} else if now.Sub(t.lastUsed) > ticketIdle {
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
	for key := range m.encode {
		if strings.HasPrefix(key, cameraID+"/") {
			delete(m.encode, key)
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
	running := slices.Collect(maps.Values(m.streams))
	m.mu.Unlock()
	for _, s := range running {
		s.cancel()
	}
	for _, s := range running {
		<-s.done // it needs the lock to end
	}
}

// touch returns the running stream of a ticket, starting it if needed.
func (m *liveManager) touch(t *ticket) *stream {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	t.lastUsed = now
	if t.played != nil {
		t.played.lastUsed = now
		return t.played // over or not, a late request must not start it again
	}
	s := m.streams[t.key]
	if s != nil {
		s.lastUsed = now
		select {
		case <-s.done: // ffmpeg exited, for example because the camera restarted
			if now.Sub(s.ended) < restartAfter {
				return s // many waiting viewers must not hammer a camera in trouble
			}
		default:
			return s
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s = &stream{cancel: cancel, ready: make(chan struct{}), done: make(chan struct{}), lastUsed: now, tally: m.tally(t.key)}
	m.streams[t.key] = s
	if t.once {
		t.played = s
	}
	go func() {
		defer close(s.done)
		defer cancel()
		err := m.pull(ctx, t.key, s, t.source)
		m.mu.Lock()
		s.ended = time.Now()
		if err != nil && ctx.Err() == nil && !t.once {
			s.tally.failed = s.ended
		}
		m.mu.Unlock()
		if err != nil && ctx.Err() == nil {
			slog.Warn("live stream ended", "stream", t.key, "err", err)
		}
	}()
	return s
}

// used keeps a stream alive for a viewer who asks for nothing more. Unlike touch it never starts one.
func (m *liveManager) used(t *ticket) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t.lastUsed = time.Now()
	if s := m.streams[t.key]; s != nil {
		s.lastUsed = t.lastUsed
	}
}

// lastKeyframe returns the newest whole picture of a running stream as a small MP4, or nil.
func (m *liveManager) lastKeyframe(key string) []byte {
	m.mu.Lock()
	s := m.streams[key]
	m.mu.Unlock()
	if s == nil {
		return nil
	}
	return s.now.keyframe()
}

// warm starts or keeps a stream that someone is likely to open next.
func (m *liveManager) warm(cameraID, profileToken string, from source) {
	key := cameraID + "/" + profileToken
	m.mu.Lock()
	full := m.streams[key] == nil && len(m.streams) >= warmStreams
	m.mu.Unlock()
	if !full {
		m.touch(&ticket{key: key, source: from})
	}
}

var errOldFormat = errors.New("no H.264 or H.265 video")

var urlPassword = regexp.MustCompile(`(rtsps?://)[^@\s]*@`)

// pull reads one camera profile until ctx ends. Video passes through untouched unless players do not know
// its format, which shows only once it arrives; asking the camera first would double the wait.
func (m *liveManager) pull(ctx context.Context, key string, s *stream, from source) error {
	m.mu.Lock()
	encode := m.encode[key]
	m.mu.Unlock()
	if from.keyframe != nil {
		s.keyframe = func() { go from.keyframe(ctx) }
	}
	err := s.read(ctx, encode, from.address)
	if errors.Is(err, errOldFormat) && !encode {
		m.mu.Lock()
		m.encode[key] = true
		m.mu.Unlock()
		err = s.read(ctx, true, from.address)
	}
	return err
}

func (s *stream) read(ctx context.Context, encode bool, address func(context.Context) (string, error)) error {
	addr, err := address(ctx)
	if err != nil {
		return err
	}
	if u, err := url.Parse(addr); err != nil || (u.Scheme != "rtsp" && u.Scheme != "rtsps") {
		return errUnsupported
	}
	video := []string{"-c:v", "copy", "-copyinkf"} // or it hides that the first frames are not whole pictures
	if encode {
		video = []string{"-c:v", "libx264", "-preset", "veryfast", "-tune", "zerolatency", "-pix_fmt", "yuv420p", "-g", "30"}
	}
	args := append([]string{"-v", "error", "-nostdin", "-fflags", "nobuffer", "-analyzeduration", "500000"}, rtspInput...)
	args = append(args, "-i", addr, "-map", "0:v:0", "-map", "0:a:0?")
	args = append(args, video...)
	args = append(args, "-c:a", "aac", "-ac", "1", "-ar", "44100",
		"-f", "mpegts", "-muxdelay", "0", "-muxpreload", "0", "-flush_packets", "1", "pipe:1")
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	err = s.serve(io.TeeReader(out, s.tally))
	cmd.Process.Kill()
	cmd.Wait()
	return fmt.Errorf("%w: %s", err, lastWords(stderr.String(), 500))
}

// serve cuts the video that ffmpeg writes into the parts that players ask for. It returns when the video ends.
func (s *stream) serve(video io.Reader) error {
	in := &mpegts.Reader{R: video}
	if err := in.Initialize(); err != nil {
		return err
	}
	// Half-second parts put a player about 1.5 s behind the camera, enough to ride out an uneven mobile network.
	out := &gohlslib.Muxer{PartMinDuration: 500 * time.Millisecond, OnEncodeError: func(err error) { slog.Debug("live stream", "err", err) }}
	defer s.now.end()
	// Most cameras send a whole picture only every few seconds, and nothing can be shown before one.
	first := true
	early := func(whole bool) {
		if first && !whole && s.keyframe != nil {
			s.keyframe()
		}
		first = false
	}
	var clock mpegts.TimeDecoder
	clock.Initialize()
	for _, t := range in.Tracks() {
		switch codec := t.Codec.(type) {
		case *tscodecs.H264:
			track := &gohlslib.Track{Codec: &codecs.H264{}, ClockRate: 90000}
			out.Tracks = append(out.Tracks, track)
			in.OnDataH264(t, func(pts, dts int64, frame [][]byte) error {
				early(h264.IsRandomAccess(frame))
				at := clock.Decode(pts)
				s.now.writeH264(at, at-(pts-dts), frame)
				return out.WriteH264(track, time.Now(), at, frame)
			})
		case *tscodecs.H265:
			track := &gohlslib.Track{Codec: &codecs.H265{}, ClockRate: 90000}
			out.Tracks = append(out.Tracks, track)
			in.OnDataH265(t, func(pts, dts int64, frame [][]byte) error {
				early(h265.IsRandomAccess(frame))
				at := clock.Decode(pts)
				s.now.writeH265(at, at-(pts-dts), frame)
				return out.WriteH265(track, time.Now(), at, frame)
			})
		case *tscodecs.MPEG4Audio:
			track := &gohlslib.Track{Codec: &codecs.MPEG4Audio{Config: codec.Config}, ClockRate: codec.Config.SampleRate}
			out.Tracks = append(out.Tracks, track)
			s.now.setSound(codec.Config)
			in.OnDataMPEG4Audio(t, func(pts int64, frames [][]byte) error {
				at := clock.Decode(pts)
				s.now.writeSound(at, frames)
				return out.WriteMPEG4Audio(track, time.Now(), at*int64(track.ClockRate)/90000, frames)
			})
		}
	}
	if !slices.ContainsFunc(out.Tracks, func(t *gohlslib.Track) bool { return t.Codec.IsVideo() }) {
		return errOldFormat
	}
	if err := out.Start(); err != nil {
		return err
	}
	defer out.Close() // answers everyone who still waits
	s.muxer = out
	close(s.ready)
	for {
		if err := in.Read(); err != nil {
			return err
		}
	}
}

var liveFile = regexp.MustCompile(`^\w+\.(m3u8|mp4)$`)

func (a *app) serveLive(w http.ResponseWriter, r *http.Request) {
	m, name := a.live, r.PathValue("file")
	m.mu.Lock()
	t := m.tickets[r.PathValue("ticket")]
	m.mu.Unlock()
	if t == nil || !liveFile.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	if !a.mayWatch(t) {
		http.NotFound(w, r)
		return
	}
	s := m.touch(t)
	if t.once && closed(s.ready) && closed(s.done) {
		http.Error(w, "end of the recording", http.StatusGone)
		return
	}
	select {
	case <-s.ready:
	case <-r.Context().Done():
		return
	case <-s.done:
		http.Error(w, "stream failed", http.StatusBadGateway)
		return
	case <-time.After(streamWarmup):
		http.Error(w, "stream did not start", http.StatusGatewayTimeout)
		return
	}
	if name == "now.mp4" && !t.once {
		a.serveNow(w, r, t, s)
		return
	}
	answer := &answerWriter{ResponseWriter: w}
	s.muxer.Handle(answer, r)
	if !answer.started { // a file of an earlier run
		http.NotFound(w, r)
	}
}

// mayWatch is asked again and again: signing out or losing access also ends what they are watching.
func (a *app) mayWatch(t *ticket) bool {
	u, err := a.store.sessionUser(t.session)
	if err != nil {
		return false
	}
	sees, err := a.store.scopeOf(u)
	camera, _, _ := strings.Cut(t.key, "/")
	return err == nil && sees.sees(camera)
}

func closed(c chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// answerWriter tells whether anything was answered: the muxer stays silent about files it does not know.
type answerWriter struct {
	http.ResponseWriter
	started bool
}

func (w *answerWriter) WriteHeader(status int) {
	w.started = true
	w.ResponseWriter.WriteHeader(status)
}

// lastWords is the end of what ffmpeg said. Passwords go first: a cut inside an address would hide it from the pattern.
func lastWords(said string, n int) string {
	said = urlPassword.ReplaceAllString(said, "$1")
	return said[max(0, len(said)-n):]
}

// watcher is one player at work now.
type watcher struct {
	session, camera string
	recording       bool // looking back, not live
}

const watchingFor = 15 * time.Second // a playing page asks every second or so

func (m *liveManager) watching(now time.Time) []watcher {
	m.mu.Lock()
	defer m.mu.Unlock()
	var list []watcher
	for _, t := range m.tickets {
		if now.Sub(t.lastUsed) < watchingFor {
			camera, _, _ := strings.Cut(t.key, "/")
			list = append(list, watcher{t.session, camera, t.once})
		}
	}
	return list
}
