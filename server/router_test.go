package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeConsole answers like a UniFi console that knows one camera and one phone.
type fakeConsole struct {
	*httptest.Server
	mu       sync.Mutex
	client   string // what it says about the camera
	sessions int
	expired  bool
	keyWorks bool
}

func newFakeConsole(t *testing.T) *fakeConsole {
	f := &fakeConsole{}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "POST /api/auth/login":
			var in struct{ Username, Password string }
			json.NewDecoder(r.Body).Decode(&in)
			switch {
			case in.Username == "cloud":
				w.WriteHeader(499)
			case in.Password != "s3cret":
				w.WriteHeader(http.StatusForbidden)
			default:
				f.sessions++
				f.expired = false
				http.SetCookie(w, &http.Cookie{Name: "TOKEN", Value: "yes", Path: "/"})
				w.Write([]byte(`{}`))
			}
		case "GET /proxy/network/api/s/default/stat/sta":
			cookie, _ := r.Cookie("TOKEN")
			if !(cookie != nil && !f.expired) && !(f.keyWorks && r.Header.Get("X-API-KEY") == "s3cret-key") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprintf(w, `{"meta":{"rc":"ok"},"data":[%s,{"mac":"02:00:00:00:00:99","ip":"192.168.0.99","is_wired":false,"tx_bytes":5}]}`, f.client)
		default:
			t.Errorf("the console was asked for %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeConsole) says(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.client = fmt.Sprintf(format, args...)
}

func TestRouter(t *testing.T) {
	a, f, console := testApp(t), newFakeCamera(t, "Generic"), newFakeConsole(t)
	cam := f.camera()
	a.store.saveCamera(cam)
	a.store.db.Exec(`UPDATE cameras SET mac = '02:00:00:00:00:01'`)
	cam, _ = a.store.camera(cam.ID)
	tokens := map[role]string{}
	for _, r := range []role{admin, operator} {
		email := string(r) + "@gmail.com"
		a.store.putUser("google", email, r)
		u, err := a.store.signIn("google", email, email, email)
		if err != nil {
			t.Fatal(err)
		}
		tokens[r], _ = a.store.createSession(u.ID)
	}
	p, address := newPhone(t, a), strings.TrimPrefix(console.URL, "https://")
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		if status, _ := p.api(method, "/api/router", tokens[operator], map[string]any{}); status != 403 {
			t.Errorf("%s as operator: %d", method, status)
		}
	}
	put := func(address, key, username, password string) (int, string) {
		return p.api("PUT", "/api/router", tokens[admin], map[string]any{"kind": "unifi", "address": address, "key": key, "username": username, "password": password})
	}
	wired := `{"mac":"02:00:00:00:00:01","ip":"192.168.0.20","is_wired":true,"last_seen":%d,"wired-rx_bytes":%d,"wired-tx_bytes":%d}`
	console.says(wired, 1000, 0, 0)

	for name, x := range map[string]struct{ address, key, username, password, says string }{
		"wrong password":  {address, "", "look", "wrong", "từ chối tài khoản"},
		"second factor":   {address, "", "cloud", "s3cret", "hai lớp"},
		"key not allowed": {address, "s3cret-key", "", "", "API key này"},
		"nothing typed":   {address, "", "", "", "Hãy nhập"},
		"not at home":     {"203.0.113.5", "k", "", "", "mạng nhà"},
		"not encrypted":   {"http://192.168.0.1", "k", "", "", "UniFi"},
	} {
		if status, body := put(x.address, x.key, x.username, x.password); status != 400 || !strings.Contains(body, x.says) {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}
	if status, body := put(console.URL, "", "look", "s3cret"); status != 204 {
		t.Fatalf("%d %s", status, body)
	}
	if status, body := put(address, "", "look", ""); status != 204 {
		t.Errorf("the saved password was not kept: %d %s", status, body)
	}
	other := newFakeConsole(t)
	if status, _ := put(strings.TrimPrefix(other.URL, "https://"), "", "look", ""); status != 400 || other.sessions != 0 {
		t.Error("the saved password was tried at another address")
	}

	now := time.Now()
	get := func() monitored {
		t.Helper()
		if err := a.readRouter(t.Context(), now); err != nil {
			t.Fatal(err)
		}
		a.store.keepSamples(a.measure(t.Context(), cam, true, time.Millisecond, now))
		now = now.Add(30 * time.Second)
		status, body := p.api("GET", "/api/monitor", tokens[admin], nil)
		if strings.Contains(body, "s3cret") {
			t.Errorf("a secret got out: %s", body)
		}
		var got struct{ Cameras []monitored }
		if err := json.Unmarshal([]byte(body), &got); status != 200 || err != nil || len(got.Cameras) != 1 {
			t.Fatalf("%d %s", status, body)
		}
		return got.Cameras[0]
	}
	if m := get(); m.Source != "unifi" || m.Sent != nil {
		t.Errorf("with one reading there is no rate yet: %+v", m)
	}
	console.says(wired, 1060, 30_000_000, 600_000)
	sees := func(m monitored) {
		t.Helper()
		if m.Sent == nil || *m.Sent != 4_000_000 || m.Received == nil || *m.Received != 80_000 {
			t.Errorf("sent %v, received %v", m.Sent, m.Received)
		}
	}
	sees(get())
	sees(get()) // the console has not counted again, which is no silence
	console.mu.Lock()
	console.expired = true
	console.mu.Unlock()
	console.says(`{"mac":"02:00:00:00:00:01","is_wired":false,"signal":-80,"last_seen":1120,"rx_bytes":60000000,"tx_bytes":1200000}`)
	m := get()
	sees(m)
	if m.Signal == nil || *m.Signal != -80 || len(m.Reasons) != 1 || m.Reasons[0] != "Sóng Wi-Fi yếu" {
		t.Errorf("%+v", m)
	}
	if len(m.Points) == 0 || m.Points[len(m.Points)-1].Sent == nil {
		t.Error("not kept for the chart")
	}
	console.says(wired, 1180, 5, 5)
	if m := get(); m.Sent != nil {
		t.Errorf("counters that started again gave %d", *m.Sent)
	}
	if mac := a.monitor.macAt("192.168.0.99"); mac != "02:00:00:00:00:99" {
		t.Errorf("the console's own list was not used: %q", mac)
	}

	// Another device takes the console's address: the password must not go there.
	set, _ := a.store.router()
	set.Pin = strings.Repeat("0", 64)
	plain, _ := json.Marshal(set)
	a.store.db.Exec(`UPDATE router SET settings_enc = $1`, a.store.seal(plain))
	before := console.sessions
	if m := get(); console.sessions != before || m.Source != "" || m.Sent != nil {
		t.Errorf("trusted another certificate: %+v", m)
	}
	if _, body := p.api("GET", "/api/router", tokens[admin], nil); !strings.Contains(body, "Chứng chỉ") {
		t.Error(body)
	}
	if status, _ := p.api("POST", "/api/router/test", tokens[admin], nil); status != 204 || console.sessions != before {
		t.Errorf("asking again trusted another certificate: %d", status)
	}
	console.mu.Lock()
	console.keyWorks = true
	console.mu.Unlock()
	if status, body := put(address, "s3cret-key", "", ""); status != 204 {
		t.Errorf("API key: %d %s", status, body)
	}
	if status, _ := p.api("DELETE", "/api/router", tokens[admin], nil); status != 204 {
		t.Error("not removed")
	}
	if m := get(); m.Source != "" {
		t.Errorf("%+v", m)
	}
}
