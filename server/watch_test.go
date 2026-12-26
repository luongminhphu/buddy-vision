package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWatchHours(t *testing.T) {
	at := func(s string) time.Time { v, _ := time.Parse("15:04", s); return v }
	night := watch{Enabled: true, From: "22:00", To: "06:00"}
	for s, want := range map[string]bool{"21:59": false, "22:00": true, "23:30": true, "00:10": true, "05:59": true, "06:00": false} {
		if night.active(at(s)) != want {
			t.Errorf("night watch at %s: %v", s, !want)
		}
	}
	if !(watch{Enabled: true}).active(at("12:00")) || (watch{From: "22:00", To: "06:00"}).active(at("23:00")) {
		t.Error("all-day or disabled watch wrong")
	}
}

func TestOpenDoorAlert(t *testing.T) {
	a := testApp(t)
	a.store.saveCamera(camera{ID: "c1", Name: "Sân", URL: "http://x/", Username: "u"})
	if err := a.store.saveWatch(watch{Kind: "door", Name: "Cổng", CameraID: "c1", Minutes: 10, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	see := func(after time.Duration, state string) []alert {
		t.Helper()
		list, err := a.store.watches()
		if err != nil {
			t.Fatal(err)
		}
		a.judge(list[0], state, now.Add(after))
		got, err := a.store.alerts()
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := see(0, "yes"); len(got) != 0 {
		t.Errorf("alert before the wait was over: %+v", got)
	}
	see(5*time.Minute, "unknown") // must neither reset the wait nor raise
	got := see(12*time.Minute, "yes")
	if len(got) != 1 || got[0].Text != "Cổng đang mở hơn 12 phút" || got[0].EndedAt != 0 {
		t.Fatalf("no alert: %+v", got)
	}
	if got := see(20*time.Minute, "yes"); len(got) != 1 {
		t.Errorf("the same open door raised twice: %+v", got)
	}
	if got := see(25*time.Minute, "no"); got[0].EndedAt == 0 {
		t.Error("alert still stands after the door closed")
	}
	see(26*time.Minute, "yes")
	if got := see(40*time.Minute, "yes"); len(got) != 2 {
		t.Errorf("door opened again without a new alert: %+v", got)
	}
}

func TestFamilyTakesAlertAndPhonesAreTold(t *testing.T) {
	a := testApp(t)
	sent := make(chan string, 10)
	apple := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.HasPrefix(r.Header.Get("Authorization"), "bearer ey") || r.Header.Get("Apns-Topic") == "" {
			t.Errorf("bad push headers: %v", r.Header)
		}
		sent <- r.URL.Path[len("/3/device/"):][:1] + string(body)
		if strings.Contains(r.URL.Path, "bbb") {
			w.WriteHeader(http.StatusGone)
		}
	}))
	defer apple.Close()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	t.Setenv("BV_APNS_KEY", base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})))
	t.Setenv("BV_APNS_KEY_ID", "K")
	t.Setenv("BV_APNS_TEAM_ID", "T")
	var err error
	if a.push, err = pusherFromEnv(); err != nil {
		t.Fatal(err)
	}
	a.push.hosts = map[bool]string{false: apple.URL}

	a.store.saveCamera(camera{ID: "c1", Name: "Sân", URL: "http://x/", Username: "u"})
	p := newPhone(t, a)
	tokens := map[string]string{}
	for i, name := range []string{"an", "ba"} {
		a.store.putUser("google", name+"@gmail.com", viewer)
		u, _ := a.store.signIn("google", name+"@gmail.com", name, name)
		tokens[name], _ = a.store.createSession(u.ID)
		if status, body := p.api("POST", "/api/devices", tokens[name], map[string]any{"token": strings.Repeat(string(rune('a'+i)), 64)}); status != 200 {
			t.Fatalf("register: %d %s", status, body)
		}
	}
	if status, _ := p.api("POST", "/api/watches", tokens["an"], watch{Kind: "person", Name: "x", CameraID: "c1"}); status != 403 {
		t.Errorf("a viewer added a watch: %d", status)
	}
	a.store.saveWatch(watch{Kind: "person", Name: "Sân", CameraID: "c1", Enabled: true})
	a.onEvent(context.Background(), "c1", "person", time.Now())
	a.onEvent(context.Background(), "c1", "person", time.Now()) // still the same news
	next := func() string {
		select {
		case s := <-sent:
			return s
		case <-time.After(5 * time.Second):
			t.Fatal("nothing sent")
			return ""
		}
	}
	if both := next() + next(); !strings.Contains(both, "Có người ở Sân") {
		t.Errorf("push: %s", both)
	}

	if status, body := p.api("POST", "/api/alerts/1/take", tokens["ba"], nil); status != 200 || !strings.Contains(body, `"takenBy":"ba"`) {
		t.Errorf("take: %d %s", status, body)
	}
	if got := next(); !strings.HasPrefix(got, "a") || !strings.Contains(got, "ba đang lo việc này") {
		t.Errorf("the others were not told: %s", got)
	}
	if status, body := p.api("POST", "/api/alerts/1/take", tokens["an"], nil); status != 409 || !strings.Contains(body, "ba đã nhận") {
		t.Errorf("taken twice: %d %s", status, body)
	}
	p.api("DELETE", "/api/session", tokens["an"], nil)
	if list, _ := a.store.devices(0); len(list) != 0 {
		t.Errorf("gone or signed-out phones still registered: %d", len(list))
	}
	if len(sent) != 0 {
		t.Errorf("extra push: %s", <-sent)
	}
}
