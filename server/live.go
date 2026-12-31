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
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mpegts"
	tscodecs "github.com/bluenviron/mediacommon/v2/pkg/formats/mpegts/codecs"
	"github.com/luongminhphu/buddy-vision/server/spoke"
)

const (
	streamIdle   = 30 * time.Second // no viewer asked for this long: stop pulling from the camera
	ticketIdle   = 10 * time.Minute // a paused player can resume within this
	streamWarmup = 20 * time.Second
	restartAfter = 3 * time.Second
	warmStreams  = 8               // cameras that send video before anyone opens them
	plainStreams = 2               // pictures turned into H.264 at a time: each keeps about one processor busy
	plainWait    = 5 * time.Second // a viewer who seeks leaves the old place only a moment before
)

// liveManager turns a camera's RTSP into Low-Latency HLS. However many people watch a profile,
// the camera sends it once: one ffmpeg reads it, and every viewer is served from the same memory.
// A player cannot send our bearer token, so it gets a random address tied to the viewer's session.
type liveManager struct {
	mu      sync.Mutex
	streams map[string]*stream
	tickets map[string]*ticket
	reader  map[string]reader // streams that need another one than the first
	tallies map[string]*tally
	plain   chan struct{} // holds one for every picture being turned into H.264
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
	until    time.Time             // where a recording must stop, zero for its end
	plain    bool                  // the viewer's browser only knows H.264
	recorded time.Time             // when a recording starts, zero for live. It is on the camera's card or a recorder, which only ffmpeg asks the right way
}

type stream struct {
	cancel   context.CancelFunc
	ready    chan struct{} // closed once out is set
	out      *outlet
	heard    atomic.Int64 // when somebody last asked for sound, in Unix seconds
	now      nowFeed
	began    time.Time // of a recording, zero for live
	until    time.Time // where it must stop, zero for its end
	keyframe func()    // nil when the camera cannot be asked
	plain    bool      // turned into H.264 for a browser, no larger than it needs
	done     chan struct{}
	ended    time.Time // set before done is closed
	lastUsed time.Time
	tally    *tally

	// What came of a recording, for the log. The reader writes them, and they are read once it has ended.
	pictures, whole int
	bytes           int64
	opened          time.Time
	firstAfter      time.Duration
	h265            bool
	asked           string // the device's own time, empty when asked by ONVIF
}

func newLiveManager() *liveManager {
	m := &liveManager{streams: map[string]*stream{}, tickets: map[string]*ticket{}, reader: map[string]reader{}, tallies: map[string]*tally{}, plain: make(chan struct{}, plainStreams)}
	go spoke.Steady(context.Background(), func(context.Context) {
		for range time.Tick(5 * time.Second) {
			m.reap(time.Now())
		}
	})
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
	delete(m.reader, t.key)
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
	for key := range m.reader {
		if strings.HasPrefix(key, cameraID+"/") {
			delete(m.reader, key)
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
	s = &stream{cancel: cancel, ready: make(chan struct{}), done: make(chan struct{}), lastUsed: now, opened: now, tally: m.tally(t.key)}
	m.streams[t.key] = s
	if t.once {
		t.played = s
	}
	go func() {
		defer spoke.Caught()
		defer close(s.done)
		defer cancel()
		err := m.pull(ctx, t.key, s, t.source)
		m.mu.Lock()
		s.ended = time.Now()
		if err != nil && ctx.Err() == nil && !t.once {
			s.tally.failed = s.ended
		}
		m.mu.Unlock()
		if t.once {
			// Devices differ most in how they play recordings, and often say nothing about what went wrong.
			level, why := slog.LevelInfo, "said" // every file ends, and noteLog takes an "err" for trouble
			if s.pictures == 0 && ctx.Err() == nil {
				level, why = slog.LevelWarn, "err"
			}
			slog.Log(ctx, level, "recording ended", "stream", t.key, why, err, "stopped", ctx.Err() != nil, "pictures", s.pictures, "whole", s.whole,
				"first", s.firstAfter.Round(time.Millisecond), "lasted", time.Since(now).Round(time.Millisecond), "bytes", s.bytes, "h265", s.h265, "asked", s.asked)
		} else if err != nil && ctx.Err() == nil {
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

var errPlainBusy = apiError{http.StatusServiceUnavailable, "busy", "Trình duyệt này cần máy chủ đổi kiểu hình, nhưng máy chủ đang đổi cho 2 camera khác. Hãy đóng bớt hình đang xem rồi thử lại sau nửa phút."}

// plainKey is the stream of a camera profile for browsers that only know H.264.
func plainKey(profileToken string) string { return profileToken + "/h264" }

// plainFull tells whether such a stream would have to wait for another one to end.
func (m *liveManager) plainFull(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.streams[key] == nil && len(m.plain) == cap(m.plain)
}

// format is how the pictures of a running stream are compressed, as in RFC 6381, or empty.
func (m *liveManager) format(key string) string {
	m.mu.Lock()
	s := m.streams[key]
	m.mu.Unlock()
	if s == nil {
		return ""
	}
	return s.now.format()
}

var errOldFormat = errors.New("no H.264 or H.265 video")

var urlPassword = regexp.MustCompile(`(rtsps?://)[^@\s]*@`)

type reader int

const (
	byCamera reader = iota // bv-camera, the fastest
	byCopy                 // ffmpeg, for cameras that it cannot read
	byEncode               // ffmpeg, which also encodes: players do not know the camera's format
)

const readerTrial = time.Minute // a reader that gives up this early does not suit the camera

// pull reads one camera profile until ctx ends. Video passes through untouched unless players do not know
// its format, which shows only once it arrives; asking the camera first would double the wait.
func (m *liveManager) pull(ctx context.Context, key string, s *stream, from source) error {
	m.mu.Lock()
	by := m.reader[key]
	m.mu.Unlock()
	s.began, s.until = from.recorded, from.until
	if !s.began.IsZero() {
		by = max(by, byCopy)
	}
	if from.plain {
		select {
		case m.plain <- struct{}{}:
			defer func() { <-m.plain }()
		case <-time.After(plainWait):
			return errPlainBusy
		case <-ctx.Done():
			return ctx.Err()
		}
		s.plain, by = true, byEncode
		m.mu.Lock()
		m.reader[key] = by
		m.mu.Unlock()
	}
	if from.keyframe != nil {
		s.keyframe = func() { go from.keyframe(ctx) }
	}
	addr, err := from.address(ctx)
	if err != nil {
		return err
	}
	if u, err := url.Parse(addr); err != nil || (u.Scheme != "rtsp" && u.Scheme != "rtsps") {
		return errUnsupported
	}
	if u, err := url.Parse(addr); err == nil {
		s.asked = u.Query().Get("starttime") // the rest may hold a password
	}
	next := func(to reader, err error) {
		slog.Info("camera needs another reader", "stream", key, "why", err)
		m.mu.Lock()
		m.reader[key], by = to, to
		m.mu.Unlock()
	}
	if by == byCamera {
		began := time.Now()
		err := s.readCamera(ctx, addr)
		if ctx.Err() != nil || !errors.Is(err, errReader) {
			return err
		}
		if closed(s.ready) && time.Since(began) > readerTrial {
			return err
		}
		if next(byCopy, err); closed(s.ready) {
			return err // its viewers start over
		}
	}
	err = s.read(ctx, by == byEncode, addr)
	if errors.Is(err, errOldFormat) && by != byEncode {
		next(byEncode, errOldFormat)
		err = s.read(ctx, true, addr)
	}
	return err
}

// read asks ffmpeg for the video, and again without sound when the device announces sound but sends none:
// ffmpeg holds back every picture until it has heard some.
func (s *stream) read(ctx context.Context, encode bool, addr string) error {
	err := s.readOnce(ctx, encode, true, addr)
	if ctx.Err() == nil && errors.Is(err, errNoSound) {
		slog.Info("no sound came, playing without it")
		err = s.readOnce(ctx, encode, false, addr)
	}
	return err
}

var errCoveredPart = errors.New("the next part was private")

var errNoSound = errors.New("the device announces sound but sends none")

// silence keeps what ffmpeg says, and stops it when it says that it waits for sound in vain: it would wait forever.
type silence struct {
	said  bytes.Buffer
	stop  func()
	heard bool
}

func (w *silence) Write(p []byte) (int, error) {
	if w.said.Write(p); !w.heard && bytes.Contains(w.said.Bytes(), []byte("Too many packets buffered")) {
		w.heard = true
		w.stop()
	}
	return len(p), nil
}

// encoded makes ffmpeg write H.264. A modern camera's picture may be 4K, too much work for a small server.
func encoded(plain bool) []string {
	video := []string{"-c:v", "libx264", "-preset", "veryfast", "-tune", "zerolatency", "-pix_fmt", "yuv420p", "-g", "30"}
	if plain {
		return append([]string{"-vf", "scale='min(1280,iw)':-2"}, video...)
	}
	return video
}

func (s *stream) readOnce(ctx context.Context, encode, sound bool, addr string) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	addr, err := forPlayer(ctx, addr)
	if err != nil {
		return err
	}
	video := []string{"-c:v", "copy", "-copyinkf"} // or it hides that the first frames are not whole pictures
	if encode {
		video = encoded(s.plain)
	}
	args := append([]string{"-v", "error", "-nostdin", "-analyzeduration", "500000"}, rtspInput...)
	if s.began.IsZero() {
		args = append(args, "-fflags", "nobuffer") // drops what ffmpeg read to know the format; a recording needs that first whole picture
	} else {
		args[1] = "warning"        // that a device sent nothing is no error to ffmpeg
		args = append(args, "-re") // some recorders send faster than it happened, and the moment asked for would be gone
	}
	args = append(args, "-i", addr, "-map", "0:v:0")
	if sound {
		// Give up after this many pictures without sound, about 2 seconds, instead of ffmpeg's 50 MB.
		args = append(args, "-map", "0:a:0?", "-max_muxing_queue_size", "50", "-muxing_queue_data_threshold", "0")
	}
	args = append(args, video...)
	args = append(args, "-c:a", "aac", "-ac", "1", "-ar", "44100",
		"-f", "mpegts", "-muxdelay", "0", "-muxpreload", "0", "-flush_packets", "1", "pipe:1")
	stderr := silence{stop: stop}
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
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
	if stderr.heard {
		return errNoSound
	}
	return fmt.Errorf("%w: %s", err, lastWords(stderr.said.String(), 500))
}

// serve cuts the video that ffmpeg writes into the parts that players ask for. It returns when the video ends.
func (s *stream) serve(video io.Reader) error {
	in := &mpegts.Reader{R: video}
	if err := in.Initialize(); err != nil {
		return err
	}
	var picture *tscodecs.H265
	var sound *mpeg4audio.AudioSpecificConfig
	var out *outlet
	var clock mpegts.TimeDecoder
	clock.Initialize()
	show := func(pts, dts int64, frame [][]byte) error {
		at := clock.Decode(pts)
		return out.picture(at, at-(pts-dts), frame)
	}
	found := false
	for _, t := range in.Tracks() {
		switch codec := t.Codec.(type) {
		case *tscodecs.H264:
			found = true
			in.OnDataH264(t, show)
		case *tscodecs.H265:
			found, picture = true, codec
			in.OnDataH265(t, show)
		case *tscodecs.MPEG4Audio:
			sound = &codec.Config
			in.OnDataMPEG4Audio(t, func(pts int64, frames [][]byte) error { return out.sound(clock.Decode(pts), frames) })
		}
	}
	if !found {
		return errOldFormat
	}
	out, err := s.outlet(picture != nil, sound)
	if err != nil {
		return err
	}
	defer out.close()
	for {
		if err := in.Read(); err != nil {
			return err
		}
	}
}

// listened tells whether anyone wants the sound. Turning a camera's sound into AAC takes more work than all its pictures.
func (s *stream) listened() bool { return time.Since(time.Unix(s.heard.Load(), 0)) < streamIdle }

// outlet is where the frames of a stream go: to HLS and to the viewers of now.mp4. Times are in 1/90000 s.
type outlet struct {
	s     *stream
	h265  bool
	first bool
	start int64 // pts of the first picture

	mu     sync.Mutex // converted sound comes by itself
	config *mpeg4audio.AudioSpecificConfig
	hls    *gohlslib.Muxer // nil while nobody asks for it
	asked  time.Time       // when somebody last did
	video  *gohlslib.Track
	audio  *gohlslib.Track
	recent []recentPicture // what a new HLS needs to answer at once: one finished segment and what came after it
	size   int
	closed bool
}

type recentPicture struct {
	at    time.Time
	pts   int64
	frame [][]byte
	whole bool
}

func (s *stream) outlet(isH265 bool, sound *mpeg4audio.AudioSpecificConfig) (*outlet, error) {
	o := &outlet{s: s, h265: isH265, first: true, config: sound}
	if sound != nil {
		s.now.setSound(*sound)
	}
	if !s.began.IsZero() { // a player of a recording needs it from its beginning
		if _, err := o.forHLS(); err != nil {
			return nil, err
		}
	}
	s.out = o
	close(s.ready)
	return o, nil
}

// forHLS returns what answers HLS players. It holds several seconds of video, so it exists only while there are such
// players: nearly everyone watches now.mp4. A new one starts with recent pictures.
func (o *outlet) forHLS() (*gohlslib.Muxer, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.asked = time.Now()
	if o.hls != nil {
		return o.hls, nil
	}
	if o.closed {
		return nil, io.EOF
	}
	o.video, o.audio = &gohlslib.Track{Codec: &codecs.H264{}, ClockRate: videoRate}, nil
	if o.h265 {
		o.video.Codec = &codecs.H265{}
	}
	// Half-second parts put a player about 1.5 s behind the camera, enough to ride out an uneven mobile network.
	hls := &gohlslib.Muxer{Tracks: []*gohlslib.Track{o.video}, PartMinDuration: 500 * time.Millisecond, OnEncodeError: func(err error) { slog.Debug("live stream", "err", err) }}
	if o.config != nil {
		o.audio = &gohlslib.Track{Codec: &codecs.MPEG4Audio{Config: *o.config}, ClockRate: o.config.SampleRate}
		hls.Tracks = append(hls.Tracks, o.audio)
	}
	if err := hls.Start(); err != nil {
		return nil, err
	}
	o.hls = hls
	for _, p := range o.recent {
		if err := o.write(p); err != nil {
			break // the next whole picture starts it
		}
	}
	return hls, nil
}

// keep remembers a picture and forgets those no longer needed. The caller holds the lock.
func (o *outlet) keep(p recentPicture) {
	if o.size > groupLimit {
		o.recent, o.size = nil, 0
	}
	if !p.whole && len(o.recent) == 0 {
		return
	}
	o.recent = append(o.recent, p)
	o.size += p.bytes()
	for p.whole {
		// A segment ends at the first whole picture after a second.
		next := 1 + slices.IndexFunc(o.recent[1:], func(x recentPicture) bool { return x.whole })
		if next == 0 || p.pts-o.recent[next].pts < videoRate {
			return
		}
		for _, x := range o.recent[:next] {
			o.size -= x.bytes()
		}
		o.recent = slices.Delete(o.recent, 0, next)
	}
}

func (p recentPicture) bytes() (n int) {
	for _, nal := range p.frame {
		n += len(nal)
	}
	return n
}

// write hands a picture to HLS. The caller holds the lock.
func (o *outlet) write(p recentPicture) error {
	if o.h265 {
		return o.hls.WriteH265(o.video, p.at, p.pts, p.frame)
	}
	return o.hls.WriteH264(o.video, p.at, p.pts, p.frame)
}

func (o *outlet) close() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.closed = true
	o.s.now.end()
	if o.hls != nil {
		o.hls.Close() // answers everyone who still waits
	}
}

// clock is when something happened. HLS players show the time of a recording by it: the muxer puts made-up
// segments in front of the first one, so a player's own position says nothing.
func (o *outlet) clock(pts int64) time.Time {
	if o.s.began.IsZero() {
		return time.Now()
	}
	return o.s.began.Add(time.Duration(pts-o.start) * time.Second / videoRate)
}

func (o *outlet) picture(pts, dts int64, frame [][]byte) error {
	if !o.s.until.IsZero() && !o.first && !o.clock(pts).Before(o.s.until) {
		return errCoveredPart
	}
	whole := !o.h265 && h264.IsRandomAccess(frame) || o.h265 && h265.IsRandomAccess(frame)
	if o.s.pictures == 0 {
		o.s.firstAfter, o.s.h265 = time.Since(o.s.opened), o.h265
	}
	if o.s.pictures++; whole {
		o.s.whole++
	}
	for _, nal := range frame {
		o.s.bytes += int64(len(nal))
	}
	// Most cameras send a whole picture only every few seconds, and nothing can be shown before one.
	if o.first {
		if !whole && o.s.keyframe != nil {
			o.s.keyframe()
		}
		o.first, o.start = false, pts
		o.s.now.begin(dts)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.h265 {
		o.s.now.writeH265(pts, dts, frame)
	} else {
		o.s.now.writeH264(pts, dts, frame)
	}
	p := recentPicture{o.clock(pts), pts, frame, whole}
	o.keep(p)
	if o.hls == nil {
		return nil
	}
	if o.s.began.IsZero() && time.Since(o.asked) > streamIdle {
		o.hls.Close()
		o.hls = nil
		return nil
	}
	return o.write(p)
}

func (o *outlet) sound(pts int64, frames [][]byte) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil
	}
	o.s.now.writeSound(pts, frames)
	if o.hls == nil {
		return nil
	}
	return o.hls.WriteMPEG4Audio(o.audio, o.clock(pts), pts*int64(o.audio.ClockRate)/videoRate, frames)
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
	if !t.once {
		forLiveVideo(r.Context())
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
	if name == "now.mp4" {
		a.serveNow(w, r, t, s)
		return
	}
	answer := &answerWriter{ResponseWriter: w}
	s.heard.Store(time.Now().Unix()) // HLS always carries the sound
	hls, err := s.out.forHLS()
	if err != nil {
		http.Error(w, "stream failed", http.StatusBadGateway)
		return
	}
	hls.Handle(answer, r)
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
