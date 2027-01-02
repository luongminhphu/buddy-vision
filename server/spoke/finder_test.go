package spoke

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// bv-look in the tests is this program again. What is in a "picture" says what it does with it. With $BV_FAKE_OLD it is
// one from before events were told apart, and $BV_FAKE_TAGS is where it notes what it was told of each picture.
func TestFakeLook(t *testing.T) {
	if os.Getenv("BV_FAKE_LOOK") == "" {
		t.Skip("only as bv-look of another test")
	}
	var length [4]byte
	for {
		if _, err := io.ReadFull(os.Stdin, length[:]); err != nil {
			os.Exit(0)
		}
		n, old := binary.BigEndian.Uint32(length[:]), os.Getenv("BV_FAKE_OLD") != ""
		if !old {
			n &= 0xffffff
		}
		if n > 8<<20 {
			os.Exit(2) // "the picture is too large"
		}
		picture := make([]byte, n)
		io.ReadFull(os.Stdin, picture)
		if notes := os.Getenv("BV_FAKE_TAGS"); notes != "" && n > 0 {
			f, _ := os.OpenFile(notes, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			fmt.Fprintln(f, length[0])
			f.Close()
		}
		switch {
		case n == 0 && !old:
			fmt.Println(`{"people":[],"slots":true}`)
		case bytes.Contains(picture, []byte("crash")):
			os.Exit(2)
		case bytes.Contains(picture, []byte("slow")):
			time.Sleep(300 * time.Millisecond)
			fmt.Println(`{"people":[{"score":0.9}]}`)
		case bytes.Contains(picture, []byte("hang")):
			time.Sleep(time.Hour)
		case bytes.Contains(picture, []byte("person")):
			fmt.Println(`{"people":[{"x":1,"y":2,"width":3,"height":4,"score":0.9}]}`)
		default:
			fmt.Println(`{"people":[]}`)
		}
	}
}

func fakeProgram(t *testing.T) []byte {
	me, err := os.Executable()
	if err != nil || runtime.GOOS != "linux" {
		t.Skip("needs a shell", err)
	}
	return []byte("#!/bin/sh\nBV_FAKE_LOOK=1 exec '" + me + "' -test.run='^TestFakeLook$'\n")
}

// gets fetches as the link does, from memory, and counts.
func gets(program []byte, times *atomic.Int32) Fetch {
	return func(_ context.Context, what, to, sum, _ string) error {
		times.Add(1)
		if !strings.HasPrefix(what, "look-linux-") {
			return errors.New("asked for " + what)
		}
		return os.WriteFile(to, program, 0o755)
	}
}

func sumOf(t *testing.T, data []byte) string {
	path := filepath.Join(t.TempDir(), "x")
	os.WriteFile(path, data, 0o600)
	sum, err := Sum(path)
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

func waitFor(t *testing.T, what string, ready func() bool) {
	t.Helper()
	for start := time.Now(); !ready(); time.Sleep(5 * time.Millisecond) {
		if time.Since(start) > 20*time.Second {
			t.Fatal("waited in vain for", what)
		}
	}
}

func state(s *Station) string {
	if f := s.Finding(); f != nil {
		return f.State
	}
	return ""
}

func quickly(t *testing.T) {
	onLoopback(t)
	gap, timeout, away, can := lookGap, lookTimeout, AloneAfter, canLook
	lookGap, lookTimeout, AloneAfter, canLook = 20*time.Millisecond, 5*time.Second, 0, true
	t.Cleanup(func() { lookGap, lookTimeout, AloneAfter, canLook = gap, timeout, away, can })
}

// eyes is a camera whose pictures are what the test says, one after the other; the last one stays.
type eyes struct {
	*httptest.Server
	mu    sync.Mutex
	shows []string
	taken int
	on    func(n int)
	large string // what a large profile shows, where there is one
}

func newEyes(t *testing.T) *eyes {
	e := &eyes{}
	e.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/large" {
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.large == "404" {
				w.WriteHeader(http.StatusNotFound)
			}
			io.WriteString(w, e.large)
			return
		}
		if r.URL.Path == "/picture" {
			e.mu.Lock()
			show := e.shows[min(e.taken, len(e.shows)-1)]
			e.taken++
			n, on := e.taken, e.on
			e.mu.Unlock()
			if on != nil {
				on(n)
			}
			w.Write([]byte("\xff\xd8\xff" + show))
			return
		}
		body, _ := io.ReadAll(r.Body)
		asked, answer := "", ""
		switch {
		case bytes.Contains(body, []byte("GetSystemDateAndTime")):
			asked = "GetSystemDateAndTime"
			now := time.Now().UTC()
			answer = fmt.Sprintf(`<SystemDateAndTime><UTCDateTime><Time><Hour>%d</Hour><Minute>%d</Minute><Second>%d</Second></Time><Date><Year>%d</Year><Month>%d</Month><Day>%d</Day></Date></UTCDateTime></SystemDateAndTime>`, now.Hour(), now.Minute(), now.Second(), now.Year(), now.Month(), now.Day())
		case bytes.Contains(body, []byte("GetCapabilities")):
			asked = "GetCapabilities"
			answer = `<Capabilities><Media><XAddr>` + e.URL + `/media</XAddr></Media></Capabilities>`
		case bytes.Contains(body, []byte("GetProfiles")):
			asked = "GetProfiles"
			answer = `<Profiles token="a"><VideoEncoderConfiguration><Resolution><Width>1920</Width></Resolution></VideoEncoderConfiguration></Profiles>`
			e.mu.Lock()
			if e.large != "" { // a small one besides, which is the usual one then
				answer = strings.Replace(answer, "1920", "640", 1) + `<Profiles token="big"><VideoEncoderConfiguration><Resolution><Width>1920</Width></Resolution></VideoEncoderConfiguration></Profiles>`
			}
			e.mu.Unlock()
		case bytes.Contains(body, []byte("GetSnapshotUri")):
			asked = "GetSnapshotUri"
			path := "/picture"
			if bytes.Contains(body, []byte(">big<")) {
				path = "/large"
			}
			answer = `<MediaUri><Uri>` + e.URL + path + `</Uri></MediaUri>`
		}
		fmt.Fprintf(w, `<Envelope><Body><%sResponse>%s</%[1]sResponse></Body></Envelope>`, asked, answer)
	}))
	t.Cleanup(e.Close)
	return e
}

func (e *eyes) show(pictures ...string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.shows, e.taken, e.on = pictures, 0, nil
}

func (e *eyes) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.taken
}

// watching is a spoke that is cut off, with one camera, a flow that waits for a person there, and a ready helper.
func watching(t *testing.T) (*Station, Camera, *eyes) {
	quickly(t)
	program := fakeProgram(t)
	e := newEyes(t)
	c := Camera{ID: "c", URL: e.URL + "/onvif", People: true}
	s := &Station{Path: filepath.Join(t.TempDir(), "setup.json"), cameras: []Camera{c}, flows: []Flow{{ID: 7, Cameras: []string{"c"}, Sees: []string{"person"}}}, rules: Rules{Kinds: []string{"motion", "person"}}}
	var times atomic.Int32
	if err := s.SetFinder(Call{Sum: sumOf(t, program)}, gets(program, &times)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.dropFinder(); s.stopHelper() })
	waitFor(t, "the helper", func() bool { return state(s) == "ready" })
	return s, c, e
}

// events are those kept, by kind.
func events(s *Station) map[string][]Event {
	kept := map[string][]Event{}
	files, _ := s.box().waiting()
	for _, path := range files {
		var e Event
		raw, _ := os.ReadFile(path)
		if json.Unmarshal(raw, &e) == nil {
			kept[e.Kind] = append(kept[e.Kind], e)
		}
	}
	return kept
}

// moves is the camera telling of movement again, and waits until nothing is searched for.
func moves(t *testing.T, s *Station, c Camera) {
	s.mu.Lock()
	clear(s.alone.seen)
	clear(s.alone.memory.Ran)
	s.mu.Unlock()
	s.noticed(t.Context(), c, "motion", nil)
	waitFor(t, "the end of the search", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.finder.searching) == 0
	})
}

func ran(s *Station) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alone.memory.Ran[7] != 0
}

func TestPeopleFoundWhileAlone(t *testing.T) {
	s, c, e := watching(t)
	// No picture for the motion event, so that the counting is the same every time.
	s.rules.Kinds = []string{"person"}
	e.show("a tree", "a person")
	moves(t, s, c)
	waitFor(t, "the run", func() bool { return len(events(s)["run"]) == 1 })
	kept := events(s)["person"]
	if !ran(s) || len(kept) != 1 || !strings.Contains(string(kept[0].Picture), "a person") || kept[0].Camera != "c" || e.count() != 2 {
		t.Error(ran(s), kept, e.count())
	}
	if f := s.Finding(); f.State != "ready" || f.Seconds <= 0 {
		t.Error(f)
	}

	// Nobody there: three pictures, and only the movement.
	s.box().clear()
	s.rules.Kinds = []string{"motion"}
	e.show("a tree")
	moves(t, s, c)
	waitFor(t, "the motion event's picture", func() bool { x := events(s)["motion"]; return len(x) == 1 && x[0].Picture != nil })
	if ran(s) || len(events(s)["person"]) != 0 || e.count() != lookTries+1 {
		t.Error(ran(s), events(s), e.count())
	}
	s.rules.Kinds = []string{"person"}

	for what, change := range map[string]func() func(){
		"finding people is off for the camera": func() func() {
			c.People = false
			s.cameras = []Camera{c}
			return func() { c.People = true; s.cameras = []Camera{c} }
		},
		"nothing waits for a person": func() func() {
			flows, kinds := s.flows, s.rules.Kinds
			s.flows, s.rules.Kinds = nil, []string{"vehicle"}
			return func() { s.flows, s.rules.Kinds = flows, kinds }
		},
		"the hub is there": func() func() { s.alone.linked = true; return func() { s.alone.linked = false } },
	} {
		undo := change()
		e.show("a person")
		moves(t, s, c)
		if ran(s) || e.count() != 0 {
			t.Error(what, ran(s), e.count())
		}
		undo()
	}

	// The camera said so itself a moment ago.
	s.noticed(t.Context(), c, "person", []byte("x"))
	e.show("a person")
	s.noticed(t.Context(), c, "motion", nil)
	time.Sleep(50 * time.Millisecond)
	if e.count() != 0 {
		t.Error("looked although the camera had told")
	}

	// The hub comes back while it looks: no more pictures, and nothing is made of them.
	s.box().clear()
	e.show("a tree")
	e.on = func(int) { s.link(true) }
	moves(t, s, c)
	if ran(s) || e.count() != 1 {
		t.Error("went on with the hub there", ran(s), e.count())
	}
}

func (o Outbox) clear() {
	files, _ := o.waiting()
	for _, f := range files {
		os.Remove(f)
	}
}

func TestHelperThatFails(t *testing.T) {
	s, c, e := watching(t)
	lookTimeout = 300 * time.Millisecond
	s.rules.Kinds = []string{"motion"}
	for picture, why := range map[string]string{"crash": "run", "hang": "slow"} {
		s.finder.after, s.finder.failures = time.Time{}, 0
		s.stopHelper()
		s.box().clear()
		e.show(picture)
		moves(t, s, c)
		if f := s.Finding(); f.State != "failed" || f.Why != why || f.Error == "" {
			t.Error(picture, f)
		}
		waitFor(t, "the rest to go on", func() bool { return len(events(s)["motion"]) == 1 })
		if s.finder.proc != nil {
			t.Error("still running")
		}
		// Not again at once.
		if _, _, err := s.look(0, func() []byte { return []byte("a person") }); err == nil {
			t.Error("started again without a pause")
		}
	}
	// The hub asks again: another try, at once, and it works.
	program := fakeProgram(t)
	var times atomic.Int32
	if err := s.SetFinder(Call{Sum: s.finder.noted.Sum}, gets(program, &times)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the next try", func() bool { return state(s) == "ready" })
	if times.Load() != 0 {
		t.Error("fetched what was there")
	}
}

func TestHelperIsKeptWhole(t *testing.T) {
	quickly(t)
	lookAgain = time.Millisecond
	defer func() { lookAgain = time.Minute }()
	program := fakeProgram(t)
	sum := sumOf(t, program)
	s := &Station{Path: filepath.Join(t.TempDir(), "setup.json")}
	defer func() { s.dropFinder(); s.stopHelper() }()

	// A download that fails is tried again.
	var tries, times atomic.Int32
	good := gets(program, &times)
	if err := s.SetFinder(Call{Sum: sum}, func(ctx context.Context, what, to, sum, ticket string) error {
		if tries.Add(1) < 3 {
			return errors.New("the line broke")
		}
		return good(ctx, what, to, sum, ticket)
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the helper", func() bool { return state(s) == "ready" })

	// After a start it is checked, and there.
	again := &Station{Path: s.Path}
	if again.Load(false); state(again) != "ready" || again.Finding().Seconds <= 0 {
		t.Error(again.Finding())
	}
	// Damaged by a power cut: gone, and fetched once more.
	os.WriteFile(s.finderPath(), program[:10], 0o755)
	again = &Station{Path: s.Path}
	if again.Load(false); state(again) != "" {
		t.Error(again.Finding())
	}
	if _, err := os.Stat(s.finderPath()); !os.IsNotExist(err) {
		t.Error("a damaged one stayed")
	}
	defer func() { again.dropFinder(); again.stopHelper() }()
	if err := again.SetFinder(Call{Sum: sum}, good); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "it to be back", func() bool { return state(again) == "ready" })
	if times.Load() != 2 {
		t.Error("fetched", times.Load())
	}

	// Working alone turned off: no file.
	if err := again.SetFinder(Call{}, nil); err != nil || state(again) != "" {
		t.Error(err, again.Finding())
	}
	if _, err := os.Stat(s.finderPath()); !os.IsNotExist(err) {
		t.Error("it stayed")
	}
}

func TestHelperMustBeSignedAndNewer(t *testing.T) {
	quickly(t)
	s := &Station{Path: filepath.Join(t.TempDir(), "setup.json")}
	s.finder.noted.Built = 100
	target := runtime.GOOS + "-" + runtime.GOARCH
	release := func(built int, sum string) *Signed {
		return &Signed{Release: fmt.Appendf(nil, `{"look":{"built":%d,"programs":{%q:%q}}}`, built, target, sum)}
	}
	never := func(context.Context, string, string, string, string) error { t.Error("fetched"); return nil }
	for why, x := range map[string]*Signed{"older": release(99, "x"), "not part of its release": release(101, "y")} {
		if err := s.SetFinder(Call{Sum: "x", Release: x}, never); err == nil || !strings.Contains(err.Error(), why) || s.Finding().Why != "refused" {
			t.Error(why, err)
		}
	}
	official = "1" // as built in GitHub Actions
	defer func() { official = "" }()
	for _, x := range []*Signed{nil, release(101, "x")} {
		if err := s.SetFinder(Call{Sum: "x", Release: x}, never); err == nil {
			t.Error("took what is not signed")
		}
	}
	canLook = false
	if err := s.SetFinder(Call{Sum: "x"}, never); err == nil || s.Finding().State != "unsupported" {
		t.Error(err, s.Finding())
	}
	// A release with what a program from before doesn't know reads as before.
	var old struct{ Programs map[string]string }
	if json.Unmarshal([]byte(`{"built":1,"programs":{"a":"b"},"look":{"built":2,"programs":{}}}`), &old) != nil || !slices.Equal([]string{old.Programs["a"]}, []string{"b"}) {
		t.Error(old)
	}
}

// releaseOf is a release as the hub of a program built at home passes it on; only the ages and the sum count there.
func releaseOf(program, look int64, sum string) *Signed {
	return &Signed{Release: fmt.Appendf(nil, `{"built":%d,"look":{"built":%d,"programs":{%q:%q}}}`, program, look, runtime.GOOS+"-"+runtime.GOARCH, sum)}
}

func noted(t *testing.T, s *Station) (n finderNoted) {
	raw, _ := os.ReadFile(filepath.Join(filepath.Dir(s.Path), finderNote))
	if err := json.Unmarshal(raw, &n); err != nil {
		t.Error(err)
	}
	return n
}

func running(s *Station) bool {
	s.finder.run.Lock()
	defer s.finder.run.Unlock()
	return s.finder.proc != nil
}

func idle(s *Station) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.finder.searching) == 0 && !s.finder.busy
}

func bare(t *testing.T) *Station {
	s := &Station{Path: filepath.Join(t.TempDir(), "setup.json")}
	t.Cleanup(func() { s.dropFinder(); s.stopHelper() })
	return s
}

func TestHelperAge(t *testing.T) {
	quickly(t)
	program := fakeProgram(t)
	sum := sumOf(t, program)
	var times atomic.Int32
	s := bare(t)
	// From a release older than this program: not even the first one.
	built = "1000"
	defer func() { built = "" }()
	if err := s.SetFinder(Call{Sum: sum, Release: releaseOf(999, 2000, sum)}, gets(program, &times)); err == nil || s.Finding().Why != "refused" || times.Load() != 0 {
		t.Error("took a helper of an old release", err)
	}
	if err := s.SetFinder(Call{Sum: sum, Release: releaseOf(1000, 500, sum)}, gets(program, &times)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the helper", func() bool { return state(s) == "ready" })
	if n := noted(t, s); n.Built != 500 || n.Sum != sum {
		t.Error("the age was not written at install", n)
	}
	s.SetFinder(Call{}, nil)
	again := &Station{Path: s.Path}
	again.Load(false)
	if n := noted(t, s); n.Built != 500 || again.SetFinder(Call{Sum: sum, Release: releaseOf(1000, 499, sum)}, gets(program, &times)) == nil {
		t.Error("an older one came back after it was off", n)
	}
}

func TestHelperNotNoted(t *testing.T) {
	quickly(t)
	lookAgain = 20 * time.Millisecond
	defer func() { lookAgain = time.Minute }()
	program := fakeProgram(t)
	s := bare(t)
	note := filepath.Join(filepath.Dir(s.Path), finderNote)
	os.Mkdir(note, 0o700) // a rename onto it fails, as a write on a full disk does
	var times atomic.Int32
	if err := s.SetFinder(Call{Sum: sumOf(t, program)}, gets(program, &times)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "another try", func() bool { return times.Load() > 1 })
	waitFor(t, "the failure", func() bool { f := s.Finding(); return f != nil && f.Why == "fetch" })
	s.mu.Lock()
	ready := s.finder.ready
	s.mu.Unlock()
	if ready {
		t.Error("ready although nothing says what it is")
	}
	os.Remove(note)
	waitFor(t, "it to work", func() bool { return state(s) == "ready" })
}

func TestWordFromTheHub(t *testing.T) {
	s, _, _ := watching(t)
	lookTimeout = 3 * time.Second
	sum := noted(t, s).Sum
	program := fakeProgram(t)
	var times atomic.Int32
	again := func() {
		if err := s.SetFinder(Call{Sum: sum}, gets(program, &times)); err != nil {
			t.Fatal(err)
		}
	}
	// The same again, as with each connection: no try, no writing.
	s.stopHelper()
	before, _ := os.Stat(filepath.Join(filepath.Dir(s.Path), finderNote))
	again()
	time.Sleep(200 * time.Millisecond)
	after, _ := os.Stat(filepath.Join(filepath.Dir(s.Path), finderNote))
	if !idle(s) || running(s) || !os.SameFile(before, after) {
		t.Error("worked again for the same word")
	}

	// A failure stays as it was told while searches are held back.
	if _, _, err := s.look(0, func() []byte { return []byte("crash") }); err == nil {
		t.Fatal("no failure")
	}
	s.mu.Lock()
	s.finder.why, s.finder.err = "run", "the real one"
	s.mu.Unlock()
	took := false
	if _, _, err := s.look(0, func() []byte { took = true; return []byte("a person") }); !errors.Is(err, errResting) || took {
		t.Error("asked for a picture while resting", err)
	}
	s.mu.Lock()
	s.wantLook(t.Context(), s.cameras[0], time.Now())
	s.mu.Unlock()
	waitFor(t, "the search", func() bool { return idle(s) })
	if f := s.Finding(); f.Why != "run" || f.Error != "the real one" {
		t.Error(f)
	}

	// Asked again: it shows that something is being done, and answers at once although a look hangs.
	s.stopHelper()
	s.finder.after = time.Time{}
	held := make(chan struct{})
	go s.look(0, func() []byte { close(held); return []byte("hang") })
	<-held
	start := time.Now()
	again()
	if d := time.Since(start); d > time.Second {
		t.Error("waited for the look", d)
	}
	if f := s.Finding(); f.State != "fetching" || f.Why != "" {
		t.Error(f)
	}
	waitFor(t, "the try", func() bool { return state(s) == "ready" })
}

func TestStartIsNotTimed(t *testing.T) {
	s, _, _ := watching(t)
	s.stopHelper()
	picture := func() []byte { return []byte("slow person") }
	if _, took, err := s.look(0, picture); err != nil || took != 0 {
		t.Error("timed with the start", took, err)
	}
	if _, took, err := s.look(0, picture); err != nil || took < 300*time.Millisecond {
		t.Error("not timed", took, err)
	}
}

func TestPicturesAreFresh(t *testing.T) {
	s, c, e := watching(t)
	s.rules.Kinds, s.flows = []string{"person"}, nil
	var cameras []Camera
	for i := range maxSearches + 2 {
		x := c
		x.ID = fmt.Sprint("c", i)
		cameras = append(cameras, x)
	}
	s.cameras = cameras
	e.show("slow person")
	var mu sync.Mutex
	var taken []time.Time
	e.on = func(int) {
		mu.Lock()
		defer mu.Unlock()
		taken = append(taken, time.Now())
	}
	for _, x := range cameras {
		s.noticed(t.Context(), x, "motion", nil)
	}
	s.mu.Lock()
	n := len(s.finder.searching)
	s.mu.Unlock()
	if n != maxSearches {
		t.Error("searches at once:", n)
	}
	waitFor(t, "all", func() bool { return idle(s) })
	waitFor(t, "their events", func() bool { return len(events(s)["person"]) == maxSearches })
	if len(taken) != maxSearches {
		t.Fatal(len(taken))
	}
	for i := 1; i < len(taken); i++ {
		if d := taken[i].Sub(taken[i-1]); d < 250*time.Millisecond {
			t.Error("taken before its turn", d)
		}
	}
}

func TestSlowCameraGivesUpTheTurn(t *testing.T) {
	old := lookTake
	lookTake = 100 * time.Millisecond
	defer func() { lookTake = old }()
	s, c, e := watching(t)
	s.rules.Kinds = []string{"person"}
	e.show("a person")
	e.on = func(int) { time.Sleep(time.Second) }
	start := time.Now()
	moves(t, s, c)
	if d := time.Since(start); d > 700*time.Millisecond || len(events(s)["person"]) != 0 {
		t.Error("held the turn", d)
	}
}

// What changes while the picture with a person is being looked at.
func TestChangedMeanwhile(t *testing.T) {
	s, c, e := watching(t)
	s.rules.Kinds = []string{"person"}
	for what, change := range map[string]func(){
		"the hub came back": func() { s.link(true) },
		"the camera is gone": func() {
			s.mu.Lock()
			s.cameras = nil
			s.mu.Unlock()
		},
	} {
		s.alone.linked, s.cameras = false, []Camera{c}
		e.show("slow person")
		e.on = func(int) { time.AfterFunc(100*time.Millisecond, change) }
		moves(t, s, c)
		time.Sleep(50 * time.Millisecond)
		if ran(s) || len(events(s)["person"]) != 0 || e.count() != 1 {
			t.Error(what, ran(s), e.count())
		}
	}
}

func TestKindsLookedAfter(t *testing.T) {
	s, c, e := watching(t)
	s.rules.Kinds = []string{"person"}
	for kind, want := range map[string]bool{"motion": true, "intrusion": true, "line": true, "vehicle": false, "animal": false, "face": false} {
		e.show("a tree")
		s.mu.Lock()
		clear(s.alone.seen)
		s.mu.Unlock()
		s.noticed(t.Context(), c, kind, []byte("x"))
		waitFor(t, "the search", func() bool { return idle(s) })
		if (e.count() > 0) != want {
			t.Error(kind, e.count())
		}
	}
}

func TestLeftovers(t *testing.T) {
	quickly(t)
	program := fakeProgram(t)
	sum := sumOf(t, program)
	s := bare(t)
	left := []string{s.finderPath() + ".new", s.finderPath() + ".new-ABC"}
	gone := func(when string) {
		t.Helper()
		for _, path := range left {
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Error("left", when, path)
			}
			os.WriteFile(path, program, 0o755)
		}
	}
	for _, path := range left {
		os.WriteFile(path, program, 0o755)
	}
	s.Load(false)
	gone("after a start")
	s.SetFinder(Call{}, nil)
	gone("when it is off")

	// Off and on within moments: the old try ends while the new one has its download.
	first, second, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
	s.SetFinder(Call{Sum: sum}, func(_ context.Context, _, to, _, _ string) error {
		os.WriteFile(to, program, 0o755)
		close(first)
		<-second
		defer close(ended)
		return errors.New("cancelled")
	})
	<-first
	s.SetFinder(Call{}, nil)
	if err := s.SetFinder(Call{Sum: sum}, func(_ context.Context, _, to, _, _ string) error {
		err := os.WriteFile(to, program, 0o755)
		close(second)
		<-ended
		time.Sleep(100 * time.Millisecond) // the old one cleans up
		return err
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the new try", func() bool { return state(s) != "fetching" })
	if state(s) != "ready" {
		t.Error(s.Finding())
	}
}

func TestHelperEnds(t *testing.T) {
	old := lookIdle
	lookIdle = 100 * time.Millisecond
	defer func() { lookIdle = old }()
	s, _, _ := watching(t)
	waitFor(t, "the idle end", func() bool { return !running(s) })

	lookIdle = time.Minute
	if _, _, err := s.look(0, func() []byte { return []byte("a tree") }); err != nil || !running(s) {
		t.Fatal(err)
	}
	s.StopFinder() // before the program replaces itself
	if _, _, err := s.look(0, func() []byte { return []byte("a tree") }); err == nil || running(s) {
		t.Error("started again")
	}

	s.finder.after = time.Time{}
	s.Forget()
	if _, err := os.Stat(s.finderPath()); !os.IsNotExist(err) || state(s) != "" {
		t.Error("a removed spoke kept it", s.Finding())
	}
}

// A hub that went back to an older release names the helper that is here: it stays as it is.
func TestSameHelperFromOlderHub(t *testing.T) {
	s, _, _ := watching(t)
	sum := noted(t, s).Sum
	s.mu.Lock()
	s.finder.noted.Built = 500
	s.mu.Unlock()
	built = "1000"
	defer func() { built = "" }()
	var times atomic.Int32
	err := s.SetFinder(Call{Sum: sum, Release: releaseOf(1, 1, sum)}, gets(nil, &times))
	if f := s.Finding(); err != nil || f.State != "ready" || times.Load() != 0 {
		t.Error(err, f)
	}
}

func TestBackToWhatIsThere(t *testing.T) {
	old := lookAgain
	lookAgain = 20 * time.Millisecond
	defer func() { lookAgain = old }()
	s, c, e := watching(t)
	sum := noted(t, s).Sum
	var tries atomic.Int32
	broken := func(context.Context, string, string, string, string) error {
		tries.Add(1)
		return errors.New("the line broke")
	}
	if err := s.SetFinder(Call{Sum: "another"}, broken); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a failure", func() bool { return state(s) == "failed" })
	s.rules.Kinds = []string{"motion"}
	e.show("a tree")
	s.noticed(t.Context(), c, "motion", nil) // a look with the old one clears what was said
	waitFor(t, "the look", func() bool { return e.count() > 0 })
	if err := s.SetFinder(Call{Sum: sum}, broken); err != nil {
		t.Fatal(err)
	}
	n := tries.Load()
	time.Sleep(2 * time.Second)                    // the waits double: two or more would fall in here
	if tries.Load() > n+1 || state(s) != "ready" { // one that was on its way may still end
		t.Error("went on for the one that isn't wanted", tries.Load()-n, s.Finding())
	}

	// nor may one that is half way here when the hub goes back take its place
	started, gone := make(chan struct{}), make(chan struct{})
	slow := func(ctx context.Context, _, _, _, _ string) error {
		close(started)
		<-ctx.Done()
		close(gone)
		return ctx.Err()
	}
	if err := s.SetFinder(Call{Sum: "a third"}, slow); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := s.SetFinder(Call{Sum: sum}, broken); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gone:
	case <-time.After(2 * time.Second):
		t.Error("still fetching the one that isn't wanted")
	}
	if f := s.Finding(); f.State != "ready" {
		t.Error(f)
	}
}

func TestStopDoesNotWait(t *testing.T) {
	s, _, _ := watching(t)
	s.stopHelper()
	held, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		s.look(0, func() []byte { close(held); return []byte("hang") })
	}()
	<-held
	time.Sleep(200 * time.Millisecond) // it is started, and reads
	start := time.Now()
	s.StopFinder()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Error("the helper was not ended")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Error("waited", d)
	}
	s.finder.after = time.Time{}
	if _, _, err := s.look(0, func() []byte { return []byte("a tree") }); err == nil || running(s) {
		t.Error("another one was started")
	}
}

// The pictures of one search are told to be of one event, unless an older helper is there, which would end at that.
func TestHelperIsToldOfEvents(t *testing.T) {
	for _, old := range []bool{false, true} {
		notes := filepath.Join(t.TempDir(), "tags")
		t.Setenv("BV_FAKE_TAGS", notes)
		if old {
			t.Setenv("BV_FAKE_OLD", "1")
		}
		s, c, e := watching(t)
		s.rules.Kinds = []string{"person"}
		told := func() string {
			os.Remove(notes)
			e.show("a tree")
			moves(t, s, c)
			raw, _ := os.ReadFile(notes)
			return strings.Join(strings.Fields(string(raw)), " ")
		}
		want := []string{"130 2 2", "131 3 3"} // the event, with 128 on its first picture
		if old {
			want = []string{"0 0 0", "0 0 0"}
		}
		for _, w := range want {
			if got := told(); got != w {
				t.Error(old, got, w)
			}
		}
		if f := s.Finding(); f.State != "ready" {
			t.Error(old, f)
		}
		s.stopHelper()
	}
}

// A camera with a large profile is searched in that one, and in its usual one where that fails.
func TestSearchLooksAtTheLargestPicture(t *testing.T) {
	s, c, e := watching(t)
	s.rules.Kinds = []string{"person"}
	var big bytes.Buffer
	jpeg.Encode(&big, image.NewRGBA(image.Rect(0, 0, 1920, 1080)), nil)
	full := append(big.Bytes(), "a person"...)
	for what, x := range map[string]struct {
		large string
		width int // of the picture kept, 0 where it is the usual one
	}{
		"it is good":         {string(full), 960},
		"it is too large":    {string(full) + strings.Repeat(" ", MaxPicture), 0},
		"the camera refuses": {"404", 0},
	} {
		s.box().clear()
		e.large = x.large
		e.show("a person")
		moves(t, s, c)
		kept := events(s)["person"]
		if len(kept) != 1 {
			t.Fatal(what, kept)
		}
		size, err := jpeg.DecodeConfig(bytes.NewReader(kept[0].Picture))
		if x.width == 0 && !strings.Contains(string(kept[0].Picture), "a person") || x.width != 0 && (err != nil || size.Width != x.width) {
			t.Error(what, size, err, len(kept[0].Picture))
		}
		clear(s.alone.memory.Ran)
	}
}
