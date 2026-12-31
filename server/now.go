package main

import (
	"bytes"
	"context"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/bluenviron/gohlslib/v2/pkg/codecparams"
	"github.com/bluenviron/gohlslib/v2/pkg/codecs"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h265"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4/seekablebuffer"
	mp4codecs "github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"
)

// HLS hands out half seconds and keeps a player 1.5 s behind the camera. This is the fast way: one answer
// that never ends, an MP4 header and then every frame the moment it arrives. It uses the same address and
// port as the rest, so it works wherever the app does. HLS stays for players and networks that cannot keep up.

const (
	videoTrack, soundTrack = 1, 2
	videoRate              = 90000
	timeShift              = 10 * videoRate // MP4 has no negative times, and sound may start before the picture
	groupLimit             = 16 << 20       // a camera that rarely sends whole pictures must not fill the memory
	viewerQueue            = 256            // messages, about ten seconds
	accessCheck            = 5 * time.Second
	soundWait              = time.Second
)

// nowFeed copies the frames of one stream to its viewers. A new viewer first gets everything since the last
// whole picture, so there is something to see at once.
type nowFeed struct {
	mu       sync.Mutex
	picture  mp4codecs.Codec
	sound    *mpeg4audio.AudioSpecificConfig
	kind     string // of the picture, as in RFC 6381; empty until the first whole picture
	soundOf  string
	group    []nowPart
	size     int
	viewers  map[*nowViewer]bool
	first    int64 // where the first frame belongs, shown or not
	last     int64 // where the previous frame was put, and for how long
	length   int64
	soundEnd int64
	number   uint32
}

type nowPart struct {
	data  []byte
	sound bool
}

type nowViewer struct {
	sound bool
	parts chan []byte // closed when this viewer has to start over
}

// format is how the pictures are compressed, empty until the first whole one.
func (f *nowFeed) format() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.kind
}

func (f *nowFeed) setSound(c mpeg4audio.AudioSpecificConfig) {
	f.sound, f.soundOf = &c, codecparams.Marshal(&codecs.MPEG4Audio{Config: c})
}

func (f *nowFeed) writeH264(pts, dts int64, frame [][]byte) {
	whole := h264.IsRandomAccess(frame)
	next := mp4codecs.H264{}
	if old, ok := f.picture.(*mp4codecs.H264); ok {
		next = *old
	}
	var sample fmp4.Sample
	frame = slices.DeleteFunc(slices.Clone(frame), func(nal []byte) bool {
		if len(nal) == 0 {
			return true
		}
		switch h264.NALUType(nal[0] & 0x1f) {
		case h264.NALUTypeSPS:
			next.SPS = bytes.Clone(nal)
		case h264.NALUTypePPS:
			next.PPS = bytes.Clone(nal)
		case h264.NALUTypeAccessUnitDelimiter:
		default:
			return false
		}
		return true
	})
	if len(frame) == 0 || len(next.SPS) < 4 || next.PPS == nil || sample.FillH264(int32(pts-dts), frame) != nil {
		return
	}
	old, _ := f.picture.(*mp4codecs.H264)
	f.write(&sample, dts, whole, &next, old == nil || !bytes.Equal(old.SPS, next.SPS) || !bytes.Equal(old.PPS, next.PPS), &codecs.H264{SPS: next.SPS, PPS: next.PPS})
}

func (f *nowFeed) writeH265(pts, dts int64, frame [][]byte) {
	whole := h265.IsRandomAccess(frame)
	next := mp4codecs.H265{}
	if old, ok := f.picture.(*mp4codecs.H265); ok {
		next = *old
	}
	var sample fmp4.Sample
	frame = slices.DeleteFunc(slices.Clone(frame), func(nal []byte) bool {
		if len(nal) < 2 {
			return true
		}
		switch h265.NALUType(nal[0] >> 1 & 0x3f) {
		case h265.NALUType_VPS_NUT:
			next.VPS = bytes.Clone(nal)
		case h265.NALUType_SPS_NUT:
			next.SPS = bytes.Clone(nal)
		case h265.NALUType_PPS_NUT:
			next.PPS = bytes.Clone(nal)
		case h265.NALUType_AUD_NUT:
		default:
			return false
		}
		return true
	})
	if len(frame) == 0 || next.VPS == nil || next.SPS == nil || next.PPS == nil || sample.FillH265(int32(pts-dts), frame) != nil {
		return
	}
	old, _ := f.picture.(*mp4codecs.H265)
	f.write(&sample, dts, whole, &next, old == nil || !bytes.Equal(old.VPS, next.VPS) || !bytes.Equal(old.SPS, next.SPS) || !bytes.Equal(old.PPS, next.PPS), &codecs.H265{VPS: next.VPS, SPS: next.SPS, PPS: next.PPS})
}

func (f *nowFeed) write(sample *fmp4.Sample, dts int64, whole bool, codec mp4codecs.Codec, changed bool, named codecs.Codec) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if whole && changed {
		// The camera got another picture size: everyone starts over with the new header.
		f.picture, f.kind = codec, codecparams.Marshal(named)
		f.closeAll()
	}
	if f.kind == "" {
		return // nothing can be shown before the first whole picture
	}
	// How long a frame lasts shows only when the next one comes, and waiting for that would add a frame of delay.
	// So it lasts as long as the one before. After missing frames the time catches up in steps: a browser
	// treats a jump of more than two frames as a break, and shows nothing until the next whole picture.
	dts += timeShift
	step := int64(videoRate / 25)
	if f.last != 0 {
		step = max(1, min(dts-f.last, f.length*19/10))
		dts = f.last + step
	}
	f.last, f.length = dts, max(step, videoRate/120)
	sample.Duration, sample.IsNonSyncSample = uint32(f.length), !whole
	if whole || f.size > groupLimit {
		f.group, f.size = nil, 0
	}
	f.send(videoTrack, dts, []*fmp4.Sample{sample}, whole || len(f.group) > 0)
}

// writeSound takes pts in the clock of the picture.
func (f *nowFeed) writeSound(pts int64, frames [][]byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.kind == "" {
		return
	}
	rate := int64(f.sound.SampleRate)
	at := (pts + timeShift) * rate / videoRate
	if gap := at - f.soundEnd; gap > -rate/10 && gap < rate/10 {
		at = f.soundEnd // rounding must not leave holes
	}
	samples := make([]*fmp4.Sample, len(frames))
	for i, frame := range frames {
		samples[i] = &fmp4.Sample{Duration: mpeg4audio.SamplesPerAccessUnit, Payload: frame}
	}
	f.soundEnd = at + int64(len(frames))*mpeg4audio.SamplesPerAccessUnit
	f.send(soundTrack, at, samples, len(f.group) > 0)
}

// send hands one piece to every viewer. keep: a later viewer needs it too. The caller holds the lock.
func (f *nowFeed) send(track int, at int64, samples []*fmp4.Sample, keep bool) {
	f.number++
	var out seekablebuffer.Buffer
	part := fmp4.Part{SequenceNumber: f.number, Tracks: []*fmp4.PartTrack{{ID: track, BaseTime: uint64(at), Samples: samples}}}
	if part.Marshal(&out) != nil {
		return
	}
	p := nowPart{out.Bytes(), track == soundTrack}
	if keep {
		f.group = append(f.group, p)
		f.size += len(p.data)
	}
	for v := range f.viewers {
		if p.sound && !v.sound {
			continue
		}
		select {
		case v.parts <- p.data:
		default: // too slow; it would only fall further behind
			delete(f.viewers, v)
			close(v.parts)
		}
	}
}

// join returns a viewer and the type of what it will get, or nil while there is no whole picture yet.
func (f *nowFeed) join(sound bool) (*nowViewer, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.group) == 0 {
		return nil, ""
	}
	sound = sound && f.sound != nil
	kind := f.kind
	if sound {
		kind += "," + f.soundOf
	}
	first := f.header(sound)
	if first == nil {
		return nil, ""
	}
	for _, p := range f.group {
		if sound || !p.sound {
			first = append(first, p.data...)
		}
	}
	v := &nowViewer{sound: sound, parts: make(chan []byte, viewerQueue)}
	v.parts <- first
	if f.viewers == nil {
		f.viewers = map[*nowViewer]bool{}
	}
	f.viewers[v] = true
	return v, `video/mp4; codecs="` + kind + `"`
}

// sounding tells whether the newest pictures have sound with them, or never will.
func (f *nowFeed) sounding() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.kind != "" && f.sound == nil || slices.ContainsFunc(f.group, func(p nowPart) bool { return p.sound })
}

func (f *nowFeed) keyframe() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.group) == 0 {
		return nil
	}
	return append(f.header(false), f.group[0].data...)
}

// header is the start of an MP4. The caller holds the lock.
func (f *nowFeed) header(sound bool) []byte {
	start := fmp4.Init{Tracks: []*fmp4.InitTrack{{ID: videoTrack, TimeScale: videoRate, Codec: f.picture}}}
	if sound {
		start.Tracks = append(start.Tracks, &fmp4.InitTrack{ID: soundTrack, TimeScale: uint32(f.sound.SampleRate), Codec: &mp4codecs.MPEG4Audio{Config: *f.sound}})
	}
	var out seekablebuffer.Buffer
	if start.Marshal(&out) != nil {
		return nil
	}
	return out.Bytes()
}

func (f *nowFeed) begin(dts int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.first = dts + timeShift
}

func (f *nowFeed) begins() float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return float64(f.first) / videoRate
}

func (f *nowFeed) leave(v *nowViewer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.viewers, v)
}

func (f *nowFeed) closeAll() {
	for v := range f.viewers {
		close(v.parts)
	}
	clear(f.viewers)
}

func (f *nowFeed) end() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.group = nil
	f.closeAll()
}

// serveNow answers with the stream until the viewer leaves, loses access or cannot keep up.
func (a *app) serveNow(w http.ResponseWriter, r *http.Request, t *ticket, s *stream) {
	wait, cancel := context.WithTimeout(r.Context(), streamWarmup)
	defer cancel()
	var v *nowViewer
	var kind string
	sound := r.URL.Query().Has("sound")
	if sound {
		s.heard.Store(time.Now().Unix())
	}
	for began := time.Now(); v == nil; {
		// A browser shows nothing before it has both, and the sound of a quiet camera begins only now.
		if !sound || s.now.sounding() || time.Since(began) > soundWait {
			if v, kind = s.now.join(sound); v != nil {
				break
			}
		}
		select {
		case <-time.After(10 * time.Millisecond): // only until the camera's first whole picture
		case <-s.done:
			http.Error(w, "stream failed", http.StatusBadGateway)
			return
		case <-wait.Done():
			http.Error(w, "stream did not start", http.StatusGatewayTimeout)
			return
		}
	}
	defer s.now.leave(v)
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Begins-At", strconv.FormatFloat(s.now.begins(), 'f', 3, 64)) // where in the MP4 a recording starts
	w.Header().Set("X-Accel-Buffering", "no")                                      // an nginx in front would hold frames back
	out, check := http.NewResponseController(w), time.NewTicker(accessCheck)
	defer check.Stop()
	for {
		select {
		case part, ok := <-v.parts:
			if !ok {
				return
			}
			out.SetWriteDeadline(time.Now().Add(viewerPatience))
			if _, err := w.Write(part); err != nil || out.Flush() != nil {
				return
			}
		case <-check.C:
			if !a.mayWatch(t) {
				return
			}
			a.live.used(t)
			if !t.once {
				forLiveVideo(r.Context()) // one answer that never ends: the line may turn bad on the way
			}
			if v.sound {
				s.heard.Store(time.Now().Unix())
			}
		case <-r.Context().Done():
			return
		}
	}
}

const viewerPatience = 10 * time.Second // how long one frame may take to leave
