package main

import (
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

func ownHubDir(t *testing.T) {
	old := hubDir
	hubDir = t.TempDir()
	t.Cleanup(func() { hubDir = old })
}

// The second joins with the code, which works once, proves its key, hears the leader's term, and obeys only newer ones.
func TestSecondHub(t *testing.T) {
	ownHubDir(t)
	oldUpdates := updateDir
	updateDir = t.TempDir()
	t.Cleanup(func() { updateDir = oldUpdates })
	a := testApp(t)
	p := newPhone(t, a)
	a.public = p.srv.URL
	oldRoots := spoke.Roots
	spoke.Roots = x509.NewCertPool()
	spoke.Roots.AddCert(p.srv.Certificate())
	t.Cleanup(func() { spoke.Roots = oldRoots })
	a.pair.state = pairState{Code: codeHash("good"), Until: time.Now().Add(time.Hour).Unix(), Address: "192.168.1.250"}

	at := strings.TrimPrefix(p.srv.URL, "https://")
	s := &second{app: &app{store: a.store, pair: &pair{}, public: a.public}}
	t.Setenv("BV_FOLLOW_AT", at)
	t.Setenv("BV_FOLLOW", "bad")
	if !s.pair.follows() {
		t.Error("a new second starts as a leader")
	}
	if err := s.join(t.Context()); err != spoke.ErrCode {
		t.Fatalf("a wrong code: %v", err)
	}
	s.pair.state.Code = "good"
	if err := s.join(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := s.pair.now(); got.Term != 1 || got.Address != "192.168.1.250" || !spoke.ValidKey(got.PeerKey) || !got.Second {
		t.Errorf("after joining: %+v", got)
	}
	if a.pair.pairedWith(s) != true || a.pairCode("good") {
		t.Error("the leader keeps no key, or keeps the code")
	}

	s.pair.state.PeerAt = at // the leader named port 443
	go s.once(t.Context(), at)
	for start := time.Now(); ; time.Sleep(10 * time.Millisecond) {
		a.pair.mu.Lock()
		session := a.pair.session
		a.pair.mu.Unlock()
		if session != nil {
			a.pair.state.Term = 5
			if err := a.askSecond(t.Context(), session); err != nil {
				t.Fatal(err)
			}
			if _, err := spoke.Tell(t.Context(), session, "update", nil); err == nil {
				t.Error("it updates without a helper")
			}
			for _, folder := range []string{"ask", "state"} {
				os.MkdirAll(filepath.Join(updateDir, folder), 0o755)
			}
			os.WriteFile(filepath.Join(updateDir, "state", "versions"), []byte("checked=1\n"), 0o644)
			os.WriteFile(filepath.Join(updateDir, "state", "status"), []byte("phase=failed\nreason=back\n"), 0o644)
			if _, err := spoke.Tell(t.Context(), session, "update", nil); err != nil {
				t.Error(err)
			}
			if err := os.Remove(filepath.Join(updateDir, "ask", "update")); err != nil { // as the helper does
				t.Error(err)
			}
			a.followUpdate(t.Context())
			if u := a.updateNow(); u.Phase != "failed" || u.Reason != updateFailures["kept"] || u.detail != updateFailures["back"] {
				t.Errorf("the leader does not say why: %+v", u)
			}
			if _, err := spoke.Tell(t.Context(), session, "lead", leadOrder{Term: 5, LSN: "0/0"}); err == nil {
				t.Error("an old order was obeyed")
			}
			if _, err := spoke.Tell(t.Context(), session, "lead", leadOrder{Term: 6, LSN: "0/0"}); err == nil {
				t.Error("it leads without a copy")
			}
			break
		}
		if time.Since(start) > 10*time.Second {
			t.Fatal("no connection")
		}
	}
	if s.pair.now().Term != 5 || a.pair.told.Version != appVersion {
		t.Error("they do not know about each other")
	}

	s.pair.state.PeerAt = at
	if s.outranked(t.Context()) {
		t.Error("gave way to the same term")
	}
	a.pair.state.Term = 6
	if !s.outranked(t.Context()) {
		t.Error("does not give way to a newer term")
	}

	a.pair.state.PeerKey = ""
	if err := s.once(t.Context(), at); err != spoke.ErrRemoved {
		t.Errorf("removed: %v", err)
	}
	read, err := openPair()
	if err != nil || read.state.Key == "" {
		t.Errorf("nothing on the disk: %+v %v", read.state, err)
	}
}

func (p *pair) pairedWith(s *second) bool { return p.now().PeerKey == s.pair.config("").Public() }

func TestTakeOverNeedsTheTicket(t *testing.T) {
	ownHubDir(t)
	s := &second{app: &app{pair: &pair{state: pairState{Second: true}}}, ticket: "right"}
	pages := s.routes()
	for path, want := range map[string]int{"GET /hub/take/right": 200, "GET /hub/take/wrong": 404, "POST /hub/take/wrong": 303, "GET /healthz": 200, "GET /api/cameras": 503, "GET /": 200} {
		method, address, _ := strings.Cut(path, " ")
		w := httptest.NewRecorder()
		pages.ServeHTTP(w, httptest.NewRequest(method, address, nil))
		if w.Code != want {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	s.ticket = ""
	w := httptest.NewRecorder()
	pages.ServeHTTP(w, httptest.NewRequest("GET", "/hub/take/", nil))
	if strings.Contains(w.Body.String(), "<form") {
		t.Error("an empty ticket opens the button")
	}
}

func TestSecondInstallation(t *testing.T) {
	t.Setenv("BV_BIND", "192.168.1.3")
	t.Setenv("BV_SMTP_PASSWORD", `a'b $c`)
	t.Setenv("BV_OTHER", "not named")
	a := &app{pair: &pair{state: pairState{Code: codeHash("good"), Until: time.Now().Add(time.Minute).Unix()}}}
	ask := func(code string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("code", code)
		a.secondScript(w, r)
		return w
	}
	if w := ask("bad"); w.Code != http.StatusNotFound {
		t.Errorf("wrong code: %d", w.Code)
	}
	script := ask("good").Body.String()
	for _, want := range []string{`BV_SMTP_PASSWORD='a\'b $c'`, "BV_FOLLOW=good\n", "BV_FOLLOW_AT=192.168.1.3:443\n"} {
		if !strings.Contains(script, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(script, "BV_OTHER") || strings.Contains(script, "BV_BIND='") {
		t.Error("more than the second needs")
	}
	file := filepath.Join(t.TempDir(), "install.sh")
	os.WriteFile(file, []byte(script), 0o600)
	if out, err := exec.Command("sh", "-n", file).CombinedOutput(); err != nil {
		t.Errorf("%s", out)
	}
	a.pair.state.Until = 1
	if w := ask("good"); w.Code != http.StatusNotFound {
		t.Errorf("late: %d", w.Code)
	}
}

func TestAddressWish(t *testing.T) {
	ownHubDir(t)
	hold("192.168.1.250", "hold")
	raw, _ := os.ReadFile(filepath.Join(hubDir, "address"))
	var wish addressWish
	if json.Unmarshal(raw, &wish) != nil || wish.Mode != "hold" || time.Since(time.Unix(wish.At, 0)) > wishLasts {
		t.Errorf("%s", raw)
	}
	mine := hostOnly(ownAddress())
	for _, bad := range []string{"", "x", mine, "8.8.8.8", "127.0.0.1", "10.99.98.97", "fe80::1"} {
		if sharable(bad, mine) {
			t.Errorf("%q can be shared", bad)
		}
	}
}

func TestAlive(t *testing.T) {
	for _, at := range routerDoors() {
		if host := hostOnly(at); host == "" || strings.HasPrefix(host, "0.") {
			t.Errorf("no router: %q", at)
		}
	}
	if holds("192.0.2.1") || !holds("127.0.0.1") {
		t.Error("does not know its own addresses")
	}
}
