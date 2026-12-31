package spoke

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"
)

// Many cameras only tell that something moved. While the spoke is alone it then looks itself whether a person is in the
// picture, with bv-look (face/src/look.rs): one signed program with the model inside, which the hub hands to homes where an
// admin turned on working alone. It only finds people: no faces, no names.

// Finding is how a spoke does at that.
type Finding struct {
	State   string  `json:"state"`             // ready | fetching | unsupported | failed
	Seconds float64 `json:"seconds,omitempty"` // for one picture, lately
	Why     string  `json:"why,omitempty"`     // of failed: refused | fetch | run | slow
	Error   string  `json:"error,omitempty"`   // in the program's own words
}

// Fetch gets a file from the hub and checks its sum.
type Fetch func(ctx context.Context, what, to, sum, ticket string) error

const (
	finderFile  = "bv-look"
	finderNote  = "bv-look.json" // what is there, and how new the newest was
	maxSearches = 4              // one looks, the others wait their turn
	lookTries   = 3
	fetchTakes  = 10 * time.Minute
)

// Tests replace these.
var (
	lookGap     = 1500 * time.Millisecond
	lookTimeout = time.Minute
	lookIdle    = 2 * time.Minute // the helper ends when nothing moved for so long
	lookAgain   = time.Minute     // the first wait after a failure; it doubles up to an hour
	canLook     = runtime.GOOS == "linux" && (runtime.GOARCH == "arm64" || runtime.GOARCH == "amd64")
)

var errSlow = errors.New("no answer in time")

type finderNoted struct {
	Sum     string  `json:"sum"`
	Built   int64   `json:"built"`
	Seconds float64 `json:"seconds"`
}

type wanted struct {
	sum, ticket string
	built       int64
	fetch       Fetch
}

// finder is the part of a Station that looks. All but run and what that guards is under the station's mu.
type finder struct {
	noted     finderNoted
	ready     bool // the file is there and whole
	want      wanted
	stop      context.CancelFunc // of the work of getting it; nil while there is none
	poke      chan struct{}
	fetching  bool
	why, err  string
	searching map[string]bool // by camera

	run      sync.Mutex // one picture at a time; guards the helper
	proc     *helper
	failures int
	after    time.Time // not started again before
}

type helper struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  *bufio.Reader
	idle *time.Timer
}

func (s *Station) finderPath() string { return filepath.Join(filepath.Dir(s.Path), finderFile) }

// Finding tells the hub how looking goes, or nil when there is nothing to tell.
func (s *Station) Finding() *Finding {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := &s.finder
	switch {
	case !canLook:
		return &Finding{State: "unsupported"}
	case k.fetching:
		return &Finding{State: "fetching"}
	case k.why != "":
		return &Finding{State: "failed", Why: k.why, Error: k.err}
	case k.ready:
		return &Finding{State: "ready", Seconds: k.noted.Seconds}
	}
	return nil
}

// loadFinder takes up the helper that was kept. A power cut may have damaged it: then it is fetched again.
func (s *Station) loadFinder() {
	var n finderNoted
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(s.Path), finderNote))
	if err != nil || json.Unmarshal(raw, &n) != nil {
		os.Remove(s.finderPath()) // nothing says what it is
		return
	}
	got, _ := Sum(s.finderPath())
	whole := n.Sum != "" && got == n.Sum
	if !whole {
		os.Remove(s.finderPath())
		n.Sum = ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finder.noted, s.finder.ready = n, whole
}

// keepNoted writes down what is there. The caller holds mu.
func (s *Station) keepNoted() {
	raw, err := json.Marshal(s.finder.noted)
	if err == nil {
		err = replaceFile(filepath.Join(filepath.Dir(s.Path), finderNote), raw)
	}
	if err != nil {
		slog.Error("not remembered", "err", err)
	}
}

// SetFinder is the hub's word on the helper: get the one with this sum and try it, or, without a sum, have none. It answers
// at once, and the work goes on by itself.
func (s *Station) SetFinder(call Call, fetch Fetch) error {
	if s.Path == "" {
		return nil
	}
	if call.Sum == "" {
		s.dropFinder()
		return nil
	}
	if !canLook {
		return errors.New("not possible on this machine")
	}
	var built int64
	if official != "" || call.Release != nil {
		r, err := call.Release.Read()
		switch {
		case err != nil:
		case r.Look.Programs[runtime.GOOS+"-"+runtime.GOARCH] != call.Sum:
			err = errors.New("this program is not part of its release")
		default:
			built = r.Look.Built
		}
		s.mu.Lock()
		if err == nil && built < s.finder.noted.Built { // an old one may have a hole that is known by now
			err = errors.New("this version is older than the one that was here")
		}
		if err != nil {
			s.finder.why, s.finder.err = "refused", err.Error()
		}
		s.mu.Unlock()
		if err != nil {
			return err
		}
	}
	s.finder.run.Lock()
	s.finder.failures, s.finder.after = 0, time.Time{} // somebody asks for another try
	s.finder.run.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	k := &s.finder
	k.want = wanted{call.Sum, call.Ticket, built, fetch}
	if k.stop == nil {
		ctx, stop := context.WithCancel(context.Background())
		k.stop, k.poke = stop, make(chan struct{}, 1)
		go s.getFinder(ctx, k.poke)
	}
	select {
	case k.poke <- struct{}{}:
	default:
	}
	return nil
}

// getFinder gets the helper that is wanted and tries it, again and again with growing waits until that works.
func (s *Station) getFinder(ctx context.Context, poke chan struct{}) {
	defer Caught()
	var again <-chan time.Time
	wait := lookAgain
	for {
		select {
		case <-ctx.Done():
			return
		case <-poke:
			wait = lookAgain
		case <-again:
			wait = min(wait*2, time.Hour)
		}
		again = nil
		if why, err := s.installFinder(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("cannot look for people", "err", err)
			s.mu.Lock()
			s.finder.why, s.finder.err = why, err.Error()
			s.mu.Unlock()
			again = time.After(wait)
		}
	}
}

func (s *Station) installFinder(ctx context.Context) (why string, err error) {
	s.mu.Lock()
	want, have := s.finder.want, s.finder.ready && s.finder.noted.Sum == s.finder.want.sum
	s.finder.fetching = !have
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.finder.fetching = false
		s.mu.Unlock()
	}()
	if !have {
		next := s.finderPath() + ".new"
		defer os.Remove(next)
		fetching, cancel := context.WithTimeout(ctx, fetchTakes)
		defer cancel()
		if err := want.fetch(fetching, "look-"+runtime.GOOS+"-"+runtime.GOARCH, next, want.sum, want.ticket); err != nil {
			return "fetch", err
		}
		f, err := os.OpenFile(next, os.O_RDWR, 0)
		if err == nil {
			err = errors.Join(f.Sync(), f.Close())
		}
		if err != nil {
			return "fetch", err
		}
		s.mu.Lock()
		if ctx.Err() == nil { // else it was taken away meanwhile
			if err = os.Rename(next, s.finderPath()); err == nil {
				s.finder.noted, s.finder.ready = finderNoted{Sum: want.sum, Built: want.built}, true
				s.keepNoted()
			}
		}
		s.mu.Unlock()
		if err != nil || ctx.Err() != nil {
			return "fetch", cmp.Or(err, ctx.Err())
		}
		s.stopHelper() // the next picture goes to the new one
	}
	// Tried with a picture as large as a camera's. The first one also waits for the model to load, so the second is timed.
	var picture bytes.Buffer
	if err := jpeg.Encode(&picture, image.NewGray(image.Rect(0, 0, 1920, 1080)), nil); err != nil {
		return "run", err
	}
	var took time.Duration
	for range 2 {
		if _, took, err = s.look(picture.Bytes()); err != nil {
			return whyNot(err), err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finder.noted.Seconds, s.finder.why, s.finder.err = took.Seconds(), "", ""
	s.keepNoted()
	return "", nil
}

func whyNot(err error) string {
	if errors.Is(err, errSlow) {
		return "slow"
	}
	return "run"
}

// dropFinder is for a home where working alone was turned off. What it knows of the age stays, so no older one comes back.
func (s *Station) dropFinder() {
	s.mu.Lock()
	k := &s.finder
	if k.stop != nil {
		k.stop()
		k.stop = nil
	}
	had := k.noted.Sum != ""
	k.ready, k.noted.Sum, k.noted.Seconds, k.why, k.err = false, "", 0, "", ""
	os.Remove(s.finderPath())
	if had {
		s.keepNoted()
	}
	s.mu.Unlock()
	go s.stopHelper()
}

/* ---------- the helper ---------- */

// look gives one picture to bv-look, which it starts when needed and leaves running for the next.
func (s *Station) look(picture []byte) (people int, took time.Duration, err error) {
	k := &s.finder
	k.run.Lock()
	defer k.run.Unlock()
	if time.Now().Before(k.after) {
		return 0, 0, errors.New("it failed a moment ago")
	}
	started := time.Now()
	defer func() {
		if err != nil {
			s.endHelper()
			k.after = time.Now().Add(min(lookAgain<<min(k.failures, 10), time.Hour))
			k.failures++
		}
	}()
	if k.proc == nil {
		if k.proc, err = startHelper(s.finderPath()); err != nil {
			return 0, 0, err
		}
	} else {
		k.proc.idle.Stop()
	}
	p := k.proc
	stuck := time.AfterFunc(lookTimeout, func() { p.cmd.Process.Kill() }) // ends the read below
	var got struct {
		People []json.RawMessage `json:"people"`
	}
	_, err = p.in.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(picture))), picture...))
	var line []byte
	if err == nil {
		line, err = p.out.ReadSlice('\n') // a line longer than the buffer is an error, too
	}
	if err == nil {
		err = json.Unmarshal(line, &got)
	}
	if !stuck.Stop() {
		err = errSlow
	}
	if err != nil {
		return 0, 0, fmt.Errorf("bv-look: %w", err)
	}
	k.failures = 0
	var idle *time.Timer
	idle = time.AfterFunc(lookIdle, func() {
		k.run.Lock()
		defer k.run.Unlock()
		if k.proc == p && p.idle == idle { // else it was used again meanwhile
			s.endHelper()
		}
	})
	p.idle = idle
	return len(got.People), time.Since(started), nil
}

func startHelper(path string) (*helper, error) {
	cmd := exec.Command(path)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	lower(cmd.Process.Pid) // cameras, switches and the line to the hub go first
	return &helper{cmd: cmd, in: in, out: bufio.NewReaderSize(out, 64<<10)}, nil
}

// endHelper ends it, if it runs. The caller holds run.
func (s *Station) endHelper() {
	p := s.finder.proc
	if p == nil {
		return
	}
	s.finder.proc = nil
	if p.idle != nil {
		p.idle.Stop()
	}
	p.in.Close()
	p.cmd.Process.Kill()
	p.cmd.Wait()
}

func (s *Station) stopHelper() {
	s.finder.run.Lock()
	defer s.finder.run.Unlock()
	s.endHelper()
}

/* ---------- looking ---------- */

// wantLook starts looking for a person at a camera that saw something else. The caller holds mu.
func (s *Station) wantLook(ctx context.Context, c Camera, now time.Time) {
	k := &s.finder
	wanted := slices.Contains(s.rules.Kinds, "person") || slices.ContainsFunc(s.flows, func(f Flow) bool {
		return slices.Contains(f.Cameras, c.ID) && slices.Contains(f.Sees, "person")
	})
	if !wanted || !c.People || !k.ready || k.searching[c.ID] || len(k.searching) >= maxSearches || s.sawPerson(c.ID, now) {
		return
	}
	if k.searching == nil {
		k.searching = map[string]bool{}
	}
	k.searching[c.ID] = true
	go s.search(ctx, c)
}

// sawPerson: the camera has just said so itself. The caller holds mu.
func (s *Station) sawPerson(camera string, now time.Time) bool {
	return now.Sub(s.alone.seen[[2]string{camera, "person"}]) < sameEvent || now.Sub(s.alone.seen[[2]string{camera, "face"}]) < sameEvent
}

// stillLooking says whether it is still of any use.
func (s *Station) stillLooking(ctx context.Context, c Camera) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	return ctx.Err() == nil && s.finder.ready && s.cut(now) && slices.Contains(s.cameras, c) && !s.sawPerson(c.ID, now)
}

// search looks at a few pictures and, at the first with a person, acts as if the camera had said "person".
func (s *Station) search(ctx context.Context, c Camera) {
	defer Caught()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.finder.searching, c.ID)
	}()
	opening, cancel := context.WithTimeout(ctx, 20*time.Second)
	take, err := s.snapshots(opening, c)
	cancel()
	var next <-chan time.Time
	for i := 0; err == nil && i < lookTries; i++ {
		if i > 0 {
			select {
			case <-next:
			case <-ctx.Done():
				return
			}
		}
		if !s.stillLooking(ctx, c) {
			return
		}
		next = time.After(lookGap)
		taking, cancel := context.WithTimeout(ctx, 20*time.Second)
		var picture []byte
		picture, err = take(taking)
		cancel()
		if err != nil {
			break
		}
		people, took, lookErr := s.look(picture)
		s.mu.Lock()
		k := &s.finder
		if !k.ready { // taken away meanwhile
		} else if lookErr != nil {
			k.why, k.err = whyNot(lookErr), lookErr.Error()
		} else {
			k.why, k.err = "", ""
			k.noted.Seconds += (took.Seconds() - k.noted.Seconds) / 8
		}
		s.mu.Unlock()
		if err = lookErr; err == nil && people > 0 {
			if s.stillLooking(ctx, c) {
				s.noticed(ctx, c, "person", picture)
			}
			return
		}
	}
	if err != nil {
		slog.Info("not looked for a person", "camera", c.ID, "err", err)
	}
}
