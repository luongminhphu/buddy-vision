package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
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
	if a.push, err = testPusher(); err != nil {
		t.Fatal(err)
	}
	a.push.apple.hosts = map[bool]string{false: apple.URL}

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
	a.onEvent(context.Background(), "c1", "person", time.Now(), false)
	a.onEvent(context.Background(), "c1", "person", time.Now(), false) // still the same news
	next := func() string {
		select {
		case s := <-sent:
			return s
		case <-time.After(5 * time.Second):
			t.Fatal("nothing sent")
			return ""
		}
	}
	if both := next() + next(); !strings.Contains(both, "Có người ở Sân") || strings.Count(both, `"category":"alert"`) != 2 || strings.Count(both, `"alert":1,`) != 2 {
		t.Errorf("push: %s", both)
	}

	a.push.apple.deliver(device{token: strings.Repeat("a", 64)}, message{title: "Bé về nhà", flow: 7})
	if got := next(); !strings.Contains(got, `"category":"flow"`) || !strings.Contains(got, `"flow":7`) {
		t.Errorf("a flow has no button to skip today: %s", got)
	}

	if _, body := p.api("GET", "/api/session", tokens["an"], nil); !strings.Contains(body, `"push":true`) {
		t.Errorf("the phone is not told that push works: %s", body)
	}
	if status, body := p.api("POST", "/api/alerts/1/take", tokens["ba"], nil); status != 200 || !strings.Contains(body, `"takenBy":"ba"`) {
		t.Errorf("take: %d %s", status, body)
	}
	if got := next(); !strings.HasPrefix(got, "a") || !strings.Contains(got, "ba đang lo việc này") || strings.Contains(got, "category") {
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

func TestReleaseAlert(t *testing.T) {
	a := testApp(t)
	a.store.saveCamera(camera{ID: "c1", Name: "Sân", URL: "http://x/", Username: "u"})
	a.store.saveWatch(watch{Kind: "person", Name: "Sân", CameraID: "c1", Enabled: true})
	a.onEvent(context.Background(), "c1", "person", time.Now(), false)
	p := newPhone(t, a)
	tokens := []string{}
	for _, name := range []string{"an", "ba"} {
		a.store.putUser("google", name+"@gmail.com", viewer)
		u, _ := a.store.signIn("google", name+"@gmail.com", name, name)
		token, _ := a.store.createSession(u.ID)
		tokens = append(tokens, token)
	}
	p.api("POST", "/api/alerts/1/take", tokens[0], nil)
	if status, _ := p.api("DELETE", "/api/alerts/1/take", tokens[1], nil); status != 404 {
		t.Errorf("gave back an alert that is not theirs: %d", status)
	}
	if _, body := p.api("GET", "/api/alerts", tokens[0], nil); !strings.Contains(body, `"takenBy":"an","mine":true`) {
		t.Errorf("someone else gave the alert back: %s", body)
	}
	p.api("DELETE", "/api/alerts/1/take", tokens[0], nil)
	if status, body := p.api("POST", "/api/alerts/1/take", tokens[1], nil); status != 200 || !strings.Contains(body, `"takenBy":"ba"`) {
		t.Errorf("a released alert could not be taken: %d %s", status, body)
	}
}

func TestEventFilterAndPictures(t *testing.T) {
	a := testApp(t)
	for _, id := range []string{"c1", "c2"} {
		a.store.saveCamera(camera{ID: id, Name: id, URL: "http://" + id + "/", Username: "u"})
	}
	start := time.Now().Add(-time.Hour)
	for i := range 6 {
		a.store.addEvent([]string{"c1", "c2"}[i%2], []string{"person", "person", "vehicle"}[i%3], start.Add(time.Duration(i)*time.Minute))
	}
	if err := a.store.addEventPicture(3, []byte("jpg")); err != nil {
		t.Fatal(err)
	}
	p := newPhone(t, a)
	a.store.putUser("google", "an@gmail.com", viewer)
	u, _ := a.store.signIn("google", "an@gmail.com", "an", "an")
	token, _ := a.store.createSession(u.ID)
	for query, want := range map[string]string{
		"camera=c1":              "5,3,1",
		"camera=c1&kind=vehicle": "3",
		"kind=person&before=5":   "4,2,1",
		"until=" + strconv.FormatInt(start.Add(150*time.Second).Unix(), 10): "3,2,1",
	} {
		_, body := p.api("GET", "/api/events?"+query, token, nil)
		var list []event
		if err := json.Unmarshal([]byte(body), &list); err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, e := range list {
			got = append(got, strconv.FormatInt(e.ID, 10))
			if e.Picture != (e.ID == 3) {
				t.Errorf("event %d: picture %v", e.ID, e.Picture)
			}
		}
		if strings.Join(got, ",") != want {
			t.Errorf("%s: got %v, want %s", query, got, want)
		}
	}
	if status, body := p.api("GET", "/api/events/3/picture", token, nil); status != 200 || body != "jpg" {
		t.Errorf("picture: %d %s", status, body)
	}
	if status, _ := p.api("GET", "/api/events/4/picture", token, nil); status != 404 {
		t.Errorf("missing picture: %d", status)
	}
}

func TestCameraHealth(t *testing.T) {
	a := testApp(t)
	up := httptest.NewServer(http.NotFoundHandler())
	c := camera{ID: "c1", URL: up.URL + "/onvif/device_service"}
	a.checkHealth(t.Context(), c)
	if off, _ := a.health("c1"); off {
		t.Error("a reachable camera is reported offline")
	}
	up.Close()
	a.checkHealth(t.Context(), c)
	if off, _ := a.health("c1"); off {
		t.Error("offline after a single miss")
	}
	a.checkHealth(t.Context(), c)
	if off, _ := a.health("c1"); !off {
		t.Error("an unreachable camera is not reported")
	}
}

func TestLossNews(t *testing.T) {
	l := lossNews{out: map[string]bool{}, told: map[string]time.Time{}}
	list := []camera{{ID: "a", Name: "Cổng"}, {ID: "b", Name: "Sân"}}
	now := time.Now()
	step := func(name string, a, b int, after time.Duration, want ...string) {
		t.Helper()
		now = now.Add(after)
		var got []string
		for _, n := range l.next(list, map[string]int{"a": a, "b": b}, now) {
			title := n.text(scope{all: true}).title
			got = append(got, title)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
	step("a restart", 3, 0, 0)
	step("one lost", 4, 0, time.Minute, "Cổng mất kết nối")
	step("still lost", 5, 0, time.Minute)
	step("back", 0, 0, time.Minute, "Cổng đã kết nối lại")
	step("weak Wi-Fi", 4, 0, time.Minute)
	step("weak Wi-Fi, back unannounced", 0, 0, time.Minute)
	step("lost again and still gone after an hour", 90, 4, time.Hour, "2 camera mất kết nối")
	step("both back", 0, 0, time.Minute, "2 camera đã kết nối lại")
}

func TestSilentCamera(t *testing.T) {
	a := testApp(t)
	locked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer locked.Close()
	a.store.saveCamera(camera{ID: "c1", Name: "Sân", URL: locked.URL + "/onvif/device_service", Username: "u"})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go a.watchCamera(ctx, "c1")
	for range 100 {
		if _, events := a.health("c1"); events == "failed" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("a camera that refuses the password counts as watching")
}

func TestRouteAlert(t *testing.T) {
	a := testApp(t)
	for _, c := range []string{"gate", "yard"} {
		a.store.saveCamera(camera{ID: c, Name: map[string]string{"gate": "Cổng", "yard": "Sân"}[c], URL: "http://" + c + "/", Username: "u"})
	}
	a.store.saveWatch(watch{Kind: "route", Name: "Lối vào", FromCameraID: "gate", CameraID: "yard", Minutes: 5, Enabled: true})
	now := time.Now()
	see := func(camera, kind string, at time.Time) int {
		a.store.addEvent(camera, kind, at)
		a.onEvent(context.Background(), camera, kind, at, false)
		list, _ := a.store.alerts()
		return len(list)
	}
	if see("yard", "person", now) != 0 || see("gate", "person", now.Add(time.Minute)) != 0 {
		t.Error("alert for the wrong direction")
	}
	if see("yard", "person", now.Add(10*time.Minute)) != 0 {
		t.Error("alert although too much time passed")
	}
	if see("gate", "motion", now.Add(20*time.Minute)) != 0 || see("yard", "motion", now.Add(21*time.Minute)) != 0 {
		t.Error("movement alone taken for a person")
	}
	if see("gate", "person", now.Add(30*time.Minute)) != 0 || see("yard", "person", now.Add(32*time.Minute)) != 1 {
		t.Fatal("no alert for a walk")
	}
	list, _ := a.store.alerts()
	if list[0].Text != "Có người đi từ Cổng tới Sân, sau khoảng 2 phút" || list[0].FromCameraID != "gate" || list[0].CameraID != "yard" {
		t.Errorf("alert: %+v", list[0])
	}
}
