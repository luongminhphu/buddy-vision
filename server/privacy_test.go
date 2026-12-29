package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func signedIn(t *testing.T, a *app, r role) string {
	t.Helper()
	email := string(r) + "@gmail.com"
	a.store.putUser("google", email, r)
	u, err := a.store.signIn("google", email, email, "Bà "+string(r))
	if err != nil {
		t.Fatal(err)
	}
	token, _ := a.store.createSession(u.ID)
	return token
}

func TestPrivacy(t *testing.T) {
	a, f := testApp(t), newFakeCamera(t, "Generic")
	a.store.saveCamera(f.camera())
	p, looks, runs := newPhone(t, a), signedIn(t, a, viewer), signedIn(t, a, operator)
	const path = "/api/cameras/cam"
	ask := func(want int, method, path, token string, in any) string {
		t.Helper()
		status, body := p.api(method, path, token, in)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, body)
		}
		return body
	}
	ask(200, "GET", path+"/snapshot", looks, nil)
	ask(204, "GET", path+"/snapshot?last", looks, nil)
	ask(200, "GET", path+"/snapshot?small", looks, nil)
	ask(200, "GET", path+"/snapshot?last", looks, nil)
	var live struct{ Path, Now string }
	json.Unmarshal([]byte(ask(201, "POST", path+"/live", looks, map[string]any{})), &live)
	events, stop := context.WithCancel(t.Context())
	defer stop()

	ask(403, "PUT", path+"/privacy", looks, map[string]any{})
	ask(400, "PUT", path+"/privacy", runs, map[string]any{"minutes": -5})
	ask(200, "PUT", path+"/privacy", runs, map[string]any{})
	if body := ask(200, "GET", "/api/cameras", looks, nil); !strings.Contains(body, `"by":"Bà operator"`) {
		t.Error(body)
	}
	for _, x := range [][2]string{{"GET", "/snapshot"}, {"GET", "/snapshot?small"}, {"GET", "/snapshot?last"}, {"POST", "/live"}, {"POST", "/warm"}} {
		if body := ask(423, x[0], path+x[1], looks, map[string]any{}); !strings.Contains(body, "private") {
			t.Error(body)
		}
	}
	ask(404, "GET", live.Path, looks, nil) // who watched already is cut off
	ask(404, "GET", live.Now, looks, nil)
	if _, err := a.liveSource("cam", "main").address(t.Context()); !errors.Is(err, errCovered) {
		t.Errorf("video of a covered camera: %v", err)
	}

	go a.watchCamera(events, "cam")
	pulls := func() int { f.mu.Lock(); defer f.mu.Unlock(); return f.pulls }
	for end := time.Now().Add(10 * time.Second); pulls() < 3 && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	if body := ask(200, "GET", "/api/events", looks, nil); pulls() < 3 || strings.TrimSpace(body) != "[]" {
		t.Errorf("after %d pulls: %s", pulls(), body)
	}

	ask(403, "DELETE", path+"/privacy", looks, nil)
	ask(200, "DELETE", path+"/privacy", runs, nil)
	ask(204, "GET", path+"/snapshot?last", looks, nil) // nothing from before it was covered
	ask(200, "GET", path+"/snapshot", looks, nil)
}

func TestLastPicture(t *testing.T) {
	a := testApp(t)
	taken := func(ago time.Duration, data string, err error, last *shot) *shot {
		s := &shot{started: time.Now().Add(-ago), done: make(chan struct{}), data: []byte(data), kind: "image/jpeg", err: err, last: last}
		close(s.done)
		return s
	}
	busy := &shot{started: time.Now(), done: make(chan struct{}), last: taken(time.Hour, "before", nil, nil)}
	for _, x := range []struct {
		name string
		now  *shot
		want string
	}{
		{"none yet", nil, ""},
		{"a good one", taken(time.Hour, "good", nil, nil), "good"},
		{"one on its way", busy, "before"},
		{"the newest failed", taken(time.Minute, "", errors.New("no answer"), taken(time.Hour, "before", nil, nil)), "before"},
		{"too old", taken(13*time.Hour, "old", nil, nil), ""},
	} {
		a.shots["cam/small"] = x.now
		got := ""
		if s := a.lastShot("cam"); s != nil {
			got = string(s.data)
		}
		if got != x.want {
			t.Errorf("%s: %q, not %q", x.name, got, x.want)
		}
	}
}

func TestPrivacyEndsByItself(t *testing.T) {
	a := testApp(t)
	a.store.saveCamera(camera{ID: "cam", Name: "Phòng ngủ", URL: "http://192.168.1.9/"})
	now := time.Now().Truncate(time.Second)
	at := func(minutes int) time.Time { return now.Add(time.Duration(minutes) * time.Minute) }
	covered := func(minutes int, want bool) {
		t.Helper()
		if got, err := a.store.coveredAt("cam", at(minutes)); err != nil || got != want {
			t.Errorf("after %d minutes: %v, %v", minutes, got, err)
		}
	}
	try := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	try(a.store.cover("cam", "Mẹ", at(-30).Unix(), at(-60)))
	covered(-61, false)
	covered(-45, true)
	covered(-30, false)
	if err := a.hidden("cam"); err != nil {
		t.Error(err)
	}
	try(a.store.cover("cam", "Mẹ", 0, at(-20))) // the one before is over, though nobody closed it yet
	try(a.store.cover("cam", "Bố", at(30).Unix(), at(-15)))
	covered(-25, false)
	covered(-18, true)
	covered(29, true)
	covered(31, false)
	list, _ := a.store.covers(now)
	if c := list["cam"]; c == nil || c.By != "Mẹ" || c.Until != at(30).Unix() {
		t.Errorf("%+v", c)
	}
	try(a.store.uncover("cam", at(-10)))
	covered(0, false)
	covered(-18, true)

	parts, err := a.store.coveredParts("cam", at(-50), now)
	if err != nil || len(parts) != 2 || parts[0].Start != at(-50).Unix() || parts[0].End != at(-30).Unix()+coverMargin || parts[1].Start != at(-20).Unix()-coverMargin {
		t.Errorf("%+v, %v", parts, err)
	}
	for minutes, want := range map[int]bool{35: true, 45: false} {
		if got, err := a.store.coveredLong([]string{"cam"}, at(-60), now, time.Duration(minutes)*time.Minute); got != want || err != nil {
			t.Errorf("longer than %d minutes: %v, %v", minutes, got, err)
		}
	}
}

func TestWithoutCovered(t *testing.T) {
	got := without([]span{{Start: 0, End: 100}, {Start: 150, End: 200, Event: true}}, []span{{Start: 20, End: 30}, {Start: 90, End: 160}, {Start: 190, End: 300}})
	want := []span{{Start: 0, End: 20}, {Start: 30, End: 90}, {Start: 160, End: 190, Event: true}}
	if !slices.EqualFunc(got, want, func(x, y span) bool { return x.Start == y.Start && x.End == y.End && x.Event == y.Event }) {
		t.Errorf("%+v", got)
	}
}

// A file on a memory card goes on into the time that was covered.
func TestRecordingStopsAtCoveredPart(t *testing.T) {
	t.Parallel()
	f := &fakeRecorder{burst: true}
	addr, began := f.start(t, 20), time.Now().Add(-time.Hour)
	s := &stream{ready: make(chan struct{}), tally: &tally{}, began: began, until: began.Add(3 * time.Second)}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.read(ctx, false, addr); ctx.Err() != nil || !errors.Is(err, errCoveredPart) {
		t.Errorf("ended with %v", err)
	}
	if s.pictures < 40 || s.pictures > 46 {
		t.Errorf("%d pictures in 3 seconds of 15", s.pictures)
	}
}

func TestPrivacyAndChildren(t *testing.T) {
	h, _ := newChildHome(t)
	token := signedIn(t, h.app, admin)
	if err := h.store.saveChild(child{Name: "Na", Note: "3 tuổi", Enabled: true, Cameras: map[string]string{"room": roleInside}}, "Mẹ", time.Now()); err != nil {
		t.Fatal(err)
	}
	p := newPhone(t, h.app)
	if status, body := p.api("PUT", "/api/cameras/room/privacy", token, map[string]any{}); status != 409 || !strings.Contains(body, "child_watch") || !strings.Contains(body, "Na") {
		t.Fatalf("%d %s", status, body)
	}
	if status, body := p.api("PUT", "/api/cameras/room/privacy", token, map[string]any{"sure": true}); status != 200 {
		t.Fatalf("%d %s", status, body)
	}
	if _, body := p.api("GET", "/api/children", token, nil); !strings.Contains(body, `"why":"private"`) {
		t.Error(body)
	}
	h.says(`{"answer":"Không","state":"no"}`)
	if _, err := h.answer(t.Context(), "Có ai không?", "room", scope{all: true}); !errors.Is(err, errCovered) || len(h.ai.asked) != 0 {
		t.Errorf("%v after %d questions", err, len(h.ai.asked))
	}
	if _, err := h.answer(t.Context(), "Có ai không?", "", scope{all: true}); err != nil {
		t.Fatal(err)
	}
	if asked := h.ai.asked[0]; strings.Count(asked, `"type":"image"`) != 1 || !strings.Contains(asked, "covered these cameras") {
		t.Error("the AI got the wrong pictures, or does not know that one is missing")
	}
}

func TestPrivacyClosesTheLens(t *testing.T) {
	a, f := testApp(t), newFakeCamera(t, "Dahua")
	closed, away := "false", false // guarded by the fake's lock
	f.extra = func(w http.ResponseWriter, r *http.Request, _ string) bool {
		q := r.URL.Query()
		switch {
		case away:
			w.WriteHeader(http.StatusServiceUnavailable)
		case q.Get("name") == "LeLensMask":
			io.WriteString(w, "table.LeLensMask[0].Enable="+closed+"\r\n")
		case q.Has("LeLensMask[0].Enable"):
			closed = q.Get("LeLensMask[0].Enable")
			io.WriteString(w, "OK\r\n")
		default:
			return false
		}
		return true
	}
	a.store.saveCamera(f.camera())
	later := map[string]time.Time{}
	settle := func(at time.Time, want string) {
		t.Helper()
		a.settleLenses(t.Context(), at, later)
		f.mu.Lock()
		defer f.mu.Unlock()
		if closed != want {
			t.Errorf("closed: %s", closed)
		}
	}
	now := time.Now()
	a.store.cover("cam", "Mẹ", 0, now)
	settle(now, "true")
	if list, _ := a.store.covers(now); !list["cam"].Lens {
		t.Error("nobody is told that the lens is closed")
	}
	f.mu.Lock()
	away = true
	f.mu.Unlock()
	a.store.uncover("cam", now)
	settle(now, "true")
	f.mu.Lock()
	away = false
	f.mu.Unlock()
	settle(now.Add(lensRetry/2), "true") // not hammered
	settle(now.Add(2*lensRetry), "false")
	f.mu.Lock()
	closed = "true" // by hand, later
	f.mu.Unlock()
	settle(now.Add(3*lensRetry), "true")
}

// Going back to a backup must neither open a covered camera nor show what was covered since.
func TestPrivacyOutlivesRestore(t *testing.T) {
	a, _, u := backupHome(t)
	now := time.Now()
	a.store.cover("san", "Mẹ", 0, now.Add(-time.Hour))
	var file bytes.Buffer
	if err := a.store.backup(t.Context(), &file, "một mật khẩu dài"); err != nil {
		t.Fatal(err)
	}
	a.store.uncover("san", now.Add(-time.Minute))
	a.store.cover("cong", "Mẹ", 0, now.Add(-time.Minute))
	if err := a.store.restore(t.Context(), bytes.NewReader(file.Bytes()), "một mật khẩu dài", u); err != nil {
		t.Fatal(err)
	}
	if list, err := a.store.covers(now); err != nil || len(list) != 1 || list["cong"] == nil {
		t.Errorf("%v, %v", list, err)
	}
	if on, _ := a.store.coveredAt("san", now.Add(-30*time.Minute)); !on {
		t.Error("what was covered before is forgotten")
	}
}

func TestPrivacyOfAFlow(t *testing.T) {
	_, _, call := flowHouse(t)
	x := flowOf(trigger{Kind: "seen", Sees: []string{"person"}, Cameras: []string{"cam"}}, nil, action{Kind: "notify", Text: "x"})
	if status, body := call(admin, "POST", "/api/automations", x); status != 200 {
		t.Fatal(status, body)
	}
	const told = "Có camera của luồng này đang che riêng tư"
	for _, c := range []struct {
		camera string
		want   bool
	}{{"phong", false}, {"cam", true}} {
		if status, body := call(operator, "PUT", "/api/cameras/"+c.camera+"/privacy", map[string]any{}); status != 200 {
			t.Fatal(status, body)
		}
		if _, body := call(admin, "GET", "/api/automations", nil); strings.Contains(body, told) != c.want {
			t.Error(c.camera, body)
		}
	}
}
