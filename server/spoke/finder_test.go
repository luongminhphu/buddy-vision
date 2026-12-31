package spoke

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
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

// bv-look in the tests is this program again. What is in a "picture" says what it does with it.
func TestFakeLook(t *testing.T) {
	if os.Getenv("BV_FAKE_LOOK") == "" {
		t.Skip("only as bv-look of another test")
	}
	var length [4]byte
	for {
		if _, err := io.ReadFull(os.Stdin, length[:]); err != nil {
			os.Exit(0)
		}
		picture := make([]byte, binary.BigEndian.Uint32(length[:]))
		io.ReadFull(os.Stdin, picture)
		switch {
		case bytes.Contains(picture, []byte("crash")):
			os.Exit(2)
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
}

func newEyes(t *testing.T) *eyes {
	e := &eyes{}
	e.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		case bytes.Contains(body, []byte("GetSnapshotUri")):
			asked = "GetSnapshotUri"
			answer = `<MediaUri><Uri>` + e.URL + `/picture</Uri></MediaUri>`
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
		if _, _, err := s.look([]byte("a person")); err == nil {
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
