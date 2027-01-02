package spoke

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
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
	State   string  `json:"state"`             // ready | fetching (getting or trying it) | unsupported | failed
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
	lookTake    = 10 * time.Second // for one picture, others wait meanwhile; old cameras with rare key frames need this long
	lookGap     = 1500 * time.Millisecond
	lookTimeout = time.Minute
	lookIdle    = 2 * time.Minute // the helper ends when nothing moved for so long
	lookAgain   = time.Minute     // the first wait after a failure; it doubles up to an hour
	canLook     = runtime.GOOS == "linux" && (runtime.GOARCH == "arm64" || runtime.GOARCH == "amd64")
)

var (
	errSlow    = errors.New("no answer in time")
	errResting = errors.New("it failed a moment ago") // never told: the failure itself says more
)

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
	again     bool // the hub spoke: try at once, whatever failed before
	busy      bool // getting or trying it
	why, err  string
	live      *os.Process     // the helper last started, so that StopFinder needn't wait for a look to end
	ending    bool            // this program is on its way out: nothing is started any more
	searching map[string]bool // by camera
	events    int             // searched so far

	run      sync.Mutex // one picture at a time; guards the helper
	proc     *helper
	failures int
	after    time.Time // not started again before
}

type helper struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	out   *bufio.Reader
	idle  *time.Timer
	slots bool // it knows events apart, see face/src/frame.rs
}

type seen struct {
	People []json.RawMessage `json:"people"`
	Slots  bool              `json:"slots"`
}

// ask gives it one picture. tag says which event it belongs to, 0 none, with 0x80 on the first of an event.
func (p *helper) ask(tag byte, picture []byte) (got seen, err error) {
	_, err = p.in.Write(append(binary.BigEndian.AppendUint32(nil, uint32(tag)<<24|uint32(len(picture))), picture...))
	var line []byte
	if err == nil {
		line, err = p.out.ReadSlice('\n') // a line longer than the buffer is an error, too
	}
	if err == nil {
		err = json.Unmarshal(line, &got)
	}
	return got, err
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
	case k.busy:
		return &Finding{State: "fetching"}
	case k.why != "":
		return &Finding{State: "failed", Why: k.why, Error: k.err}
	case k.ready:
		return &Finding{State: "ready", Seconds: k.noted.Seconds}
	}
	return nil
}

// dropDownloads removes what tries that were cut off left behind.
func (s *Station) dropDownloads() {
	left, _ := filepath.Glob(s.finderPath() + ".new*")
	for _, path := range left {
		os.Remove(path)
	}
}

// loadFinder takes up the helper that was kept. A power cut may have damaged it: then it is fetched again.
func (s *Station) loadFinder() {
	s.dropDownloads()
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
func (s *Station) keepNoted() error {
	raw, err := json.Marshal(s.finder.noted)
	if err == nil {
		err = replaceFile(filepath.Join(filepath.Dir(s.Path), finderNote), raw)
	}
	if err != nil {
		slog.Error("not remembered", "err", err)
	}
	return err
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
	if s.haveFinder(call, fetch) {
		return nil
	}
	var built int64
	if official != "" || call.Release != nil {
		r, err := call.Release.Read()
		switch {
		case err != nil:
		case r.Built < Built(): // as for the program itself
			err = errors.New("this version is older than the program here")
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
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finder.want = wanted{call.Sum, call.Ticket, built, fetch}
	s.tryFinder()
	return nil
}

// haveFinder: the hub names the very helper that is here and whole, as with each connection. Nothing new is taken, so no
// release needs checking. When that one failed, it is tried again.
func (s *Station) haveFinder(call Call, fetch Fetch) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := &s.finder
	if !k.ready || k.noted.Sum != call.Sum {
		return false
	}
	if k.want.sum != call.Sum && k.stop != nil { // a try for another one is still on: it is not wanted any more
		k.stop()
		k.stop, k.busy, k.again = nil, false, false
	}
	k.want = wanted{call.Sum, call.Ticket, k.noted.Built, fetch}
	if k.why == "fetch" || k.why == "refused" { // said of another one
		k.why, k.err = "", ""
	}
	if k.why != "" { // this one doesn't work: once more
		s.tryFinder()
	}
	return true
}

// tryFinder sets getFinder to work on what is wanted. The caller holds mu.
func (s *Station) tryFinder() {
	k := &s.finder
	k.busy, k.again, k.why, k.err = true, true, "", ""
	if k.stop == nil {
		ctx, stop := context.WithCancel(context.Background())
		k.stop, k.poke = stop, make(chan struct{}, 1)
		go s.getFinder(ctx, k.poke)
	}
	select {
	case k.poke <- struct{}{}:
	default:
	}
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
		case <-again:
			wait = min(wait*2, time.Hour)
		}
		again = nil
		s.mu.Lock()
		if ctx.Err() != nil { // taken away; the flags now belong to whoever came after
			s.mu.Unlock()
			return
		}
		asked := s.finder.again
		s.finder.again, s.finder.busy = false, true
		s.mu.Unlock()
		if asked {
			wait = lookAgain
		}
		// The waits here set the pace of these tries, not the one that holds searches back.
		s.finder.run.Lock()
		s.finder.after = time.Time{}
		if asked {
			s.finder.failures = 0
		}
		s.finder.run.Unlock()
		why, err := s.installFinder(ctx)
		s.mu.Lock()
		if ctx.Err() == nil { // else it was taken away, and what there is now is a later word
			s.finder.busy = s.finder.again
			if err == nil {
				s.finder.why, s.finder.err = "", ""
			} else {
				slog.Warn("cannot look for people", "err", err)
				if !errors.Is(err, errResting) {
					s.finder.why, s.finder.err = why, err.Error()
				}
				again = time.After(wait)
			}
		}
		s.mu.Unlock()
	}
}

func (s *Station) installFinder(ctx context.Context) (why string, err error) {
	s.mu.Lock()
	want, have := s.finder.want, s.finder.ready && s.finder.noted.Sum == s.finder.want.sum
	s.mu.Unlock()
	if !have {
		next := s.finderPath() + ".new-" + rand.Text() // its own, so that an older try can't remove it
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
		if err = ctx.Err(); err == nil { // else it was taken away meanwhile
			if err = os.Rename(next, s.finderPath()); err == nil {
				was := s.finder.noted
				s.finder.noted = finderNoted{Sum: want.sum, Built: want.built}
				err = s.keepNoted()
				if s.finder.ready = err == nil; err != nil { // after a restart nothing would say what it is, nor how old
					s.finder.noted = finderNoted{Built: was.Built}
					os.Remove(s.finderPath())
				}
			}
		}
		s.mu.Unlock()
		if err != nil {
			return "fetch", err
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
		if _, took, err = s.look(0, picture.Bytes); err != nil {
			return whyNot(err), err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() == nil && took > 0 {
		s.finder.noted.Seconds = took.Seconds()
		s.keepNoted()
	}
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
	k.ready, k.noted.Sum, k.noted.Seconds, k.why, k.err, k.busy, k.again = false, "", 0, "", "", false, false
	os.Remove(s.finderPath())
	s.dropDownloads()
	if had {
		s.keepNoted()
	}
	s.mu.Unlock()
	go s.stopHelper()
}

/* ---------- the helper ---------- */

// look waits for its turn, asks for a picture only then, so that it is a fresh one, and gives it to bv-look, which it
// starts when needed and leaves running for the next. No picture, nothing to do. took is 0 when bv-look had to start: that
// says nothing about how long a picture takes.
func (s *Station) look(tag byte, take func() []byte) (people int, took time.Duration, err error) {
	k := &s.finder
	k.run.Lock()
	defer k.run.Unlock()
	if time.Now().Before(k.after) {
		return 0, 0, errResting
	}
	defer func() {
		if err != nil {
			s.endHelper()
			k.after = time.Now().Add(min(lookAgain<<min(k.failures, 10), time.Hour))
			k.failures++
		}
	}()
	picture := take()
	if picture == nil {
		return 0, 0, nil
	}
	fresh := k.proc == nil
	if fresh {
		if k.proc, err = s.startFinder(); err != nil {
			return 0, 0, err
		}
	} else {
		k.proc.idle.Stop()
	}
	p, started := k.proc, time.Now()
	stuck := time.AfterFunc(lookTimeout, func() { p.cmd.Process.Kill() }) // ends the reads below
	var got seen
	if fresh { // an empty picture costs no look, and the answer says whether an older one is here
		got, err = p.ask(0, nil)
		p.slots = got.Slots
	}
	if !p.slots {
		tag = 0
	}
	if err == nil {
		got, err = p.ask(tag, picture)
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
	if !fresh {
		took = time.Since(started)
	}
	return len(got.People), took, nil
}

// startFinder starts bv-look, unless the program is ending. Under mu, so that StopFinder can't miss it.
func (s *Station) startFinder() (*helper, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finder.ending {
		return nil, errors.New("the program is ending")
	}
	h, err := startHelper(s.finderPath())
	if err == nil {
		s.finder.live = h.cmd.Process
	}
	return h, err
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

// StopFinder is for the end of this program: what it leaves running across an exec would never be collected. It doesn't
// wait for a look that runs, which may take a minute, but ends the helper under it.
func (s *Station) StopFinder() {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := &s.finder
	k.ending = true
	if k.stop != nil {
		k.stop()
		k.stop = nil
	}
	if k.live != nil { // both do nothing when it has ended already
		k.live.Kill()
		k.live.Wait()
	}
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

// search looks at a few pictures and, at the first with a person, acts as if the camera had said "person". The helper
// is told that they are of one event, so that it looks closer where something moved.
func (s *Station) search(ctx context.Context, c Camera) {
	defer Caught()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.finder.searching, c.ID)
	}()
	s.mu.Lock()
	s.finder.events++
	slot := byte(s.finder.events%127 + 1) // no two of those that run at once share one
	s.mu.Unlock()
	opening, cancel := context.WithTimeout(ctx, 20*time.Second)
	take, err := s.closeUps(opening, c)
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
		var picture []byte
		tag := slot
		if i == 0 {
			tag |= 0x80
		}
		people, took, lookErr := s.look(tag, func() []byte {
			if !s.stillLooking(ctx, c) { // the wait for the turn may have been long
				return nil
			}
			next = time.After(lookGap)
			taking, cancel := context.WithTimeout(ctx, lookTake)
			defer cancel()
			picture, err = take(taking)
			return picture
		})
		if err != nil || picture == nil && lookErr == nil {
			break
		}
		s.mu.Lock()
		k := &s.finder
		switch {
		case !k.ready || errors.Is(lookErr, errResting): // taken away meanwhile, or nothing new to tell
		case lookErr != nil:
			k.why, k.err = whyNot(lookErr), lookErr.Error()
		default:
			k.why, k.err = "", ""
			if took > 0 {
				k.noted.Seconds += (took.Seconds() - k.noted.Seconds) / 8
			}
		}
		s.mu.Unlock()
		if err = lookErr; err == nil && people > 0 {
			if s.stillLooking(ctx, c) {
				s.noticed(ctx, c, "person", kept(picture))
			}
			return
		}
	}
	if err != nil {
		slog.Info("not looked for a person", "camera", c.ID, "err", err)
	}
}

// kept is the picture for the event: one from the camera's largest profile is made as small as the hub keeps its own. Nil
// where that fails, and then the camera is asked for its usual one.
func kept(picture []byte) []byte {
	size, err := jpeg.DecodeConfig(bytes.NewReader(picture))
	if err != nil || size.Width <= 960 {
		return picture
	}
	return ShrinkHere(picture, 960, 8)
}
