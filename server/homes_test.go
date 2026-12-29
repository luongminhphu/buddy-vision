package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

type teller = func(ctx context.Context, do string, data any) (json.RawMessage, error)

// What a cut-off home kept reaches the server once, in its right place in time, and only about its own cameras.
func TestLateEvents(t *testing.T) {
	told := make(chan teller, 1)
	old := spoke.Connected
	spoke.Connected = func(_ context.Context, tell teller) { told <- tell }
	t.Cleanup(func() { spoke.Connected = old })
	a, p, token, home, _ := otherHome(t)
	a.store.saveCamera(camera{ID: "here", Name: "Cổng", URL: "http://192.168.1.2/", Username: "u"})
	a.store.saveCamera(camera{ID: "far", Name: "Sân ba mẹ", URL: "http://" + spokeHost("192.168.1.2", home.ID) + "/", Username: "u"})
	now := time.Now()
	recent, _ := a.store.addEvent("here", "person", now.Add(-time.Minute))

	box := spoke.Outbox{Dir: t.TempDir(), Keep: 24 * time.Hour, MaxBytes: 1 << 20}
	for _, e := range []spoke.Event{
		{Camera: "far", Kind: "person", At: now.Add(-2 * time.Hour).Unix(), Picture: []byte("\xff\xd8\xff\xe0 picture")},
		{Camera: "far", Kind: "vehicle", At: now.Add(-time.Hour).Unix(), Picture: []byte("<script>")},
		{Camera: "here", Kind: "person", At: now.Add(-time.Hour).Unix()},     // a camera of another home
		{Camera: "far", Kind: "person", At: now.Add(time.Hour).Unix()},       // from the future
		{Camera: "far", Kind: "person", At: now.Add(-48 * time.Hour).Unix()}, // too old for this outbox
	} {
		if _, err := box.Put(e); err != nil {
			t.Fatal(err)
		}
	}
	tell := <-told
	lost := errors.New("cut off")
	twice := func(ctx context.Context, do string, data any) (json.RawMessage, error) {
		if _, err := tell(ctx, do, data); err != nil {
			return nil, err
		}
		return nil, lost // the server saved them, but the answer never came
	}
	if err := box.Send(t.Context(), twice); !errors.Is(err, lost) {
		t.Fatal(err)
	}
	if err := box.Send(t.Context(), tell); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(box.Dir); len(left) != 0 {
		t.Errorf("%d events left behind", len(left))
	}
	var list []event
	_, body := p.api("GET", "/api/events", token, nil)
	json.Unmarshal([]byte(body), &list)
	if len(list) != 3 || list[0].ID != recent || list[0].Late || list[1].Kind != "vehicle" || !list[1].Late || list[1].Picture || !list[2].Picture {
		t.Fatalf("%s", body)
	}
	_, body = p.api("GET", "/api/events?before="+jsonOf(list[1].ID), token, nil)
	var older []event
	if json.Unmarshal([]byte(body), &older); len(older) != 1 || older[0].ID != list[2].ID {
		t.Errorf("the page after the second: %s", body)
	}
}

func TestOutboxStaysSmall(t *testing.T) {
	box := spoke.Outbox{Dir: t.TempDir(), Keep: time.Hour, MaxBytes: 1000}
	for i := range 20 {
		if _, err := box.Put(spoke.Event{Camera: "c", Kind: "person", At: time.Now().Add(time.Duration(i-20) * time.Minute).Unix(), Picture: make([]byte, 150)}); err != nil {
			t.Fatal(err)
		}
	}
	var kept []spoke.Event
	box.Send(t.Context(), func(_ context.Context, _ string, data any) (json.RawMessage, error) {
		kept = data.([]spoke.Event)
		return nil, errors.New("stop")
	})
	if n := len(kept); n == 0 || n > 3 || kept[n-1].At < time.Now().Add(-2*time.Minute).Unix() {
		t.Errorf("%d kept", n)
	}
}

func TestHomeRules(t *testing.T) {
	var got atomic.Value
	var knows atomic.Bool
	setPolicy(t, func(raw json.RawMessage) error {
		if !knows.Load() {
			return errors.New("not yet")
		}
		got.Store(string(raw))
		return nil
	})
	a, p, token, home, _ := otherHome(t)
	a.store.saveCamera(camera{ID: "far", Name: "Sân ba mẹ", URL: "http://" + spokeHost("192.168.1.2", home.ID) + "/", Username: "u"})
	if cams, _, err := a.monitored(t.Context(), nil, time.Now(), time.Hour); err != nil || len(cams) != 1 || cams[0].Node != home.ID {
		t.Fatalf("the figures of a camera must name its home: %v %v", cams, err)
	}
	list := func(token string) (out struct {
		Homes []homeInfo
		Rules *homeRules
	}) {
		t.Helper()
		status, body := p.api("GET", "/api/homes", token, nil)
		if json.Unmarshal([]byte(body), &out); status != 200 {
			t.Fatalf("%d %s", status, body)
		}
		return out
	}
	if x := list(token); len(x.Homes) != 2 || !x.Homes[1].Online || x.Homes[1].Own || x.Homes[1].Follows || !slices.Equal(x.Homes[1].Cameras, []string{"far"}) || !x.Rules.TellLost {
		t.Fatalf("before: %+v", x)
	}
	// From here on the program in the home knows rules.
	knows.Store(true)
	common, own := firstRules, firstRules
	common.Days, own.Days, own.Kinds = 14, 3, []string{"vehicle", "person", "vehicle"}
	for path, r := range map[string]homeRules{"/api/homes/rules": common, "/api/homes/" + jsonOf(home.ID) + "/rules": own} {
		if status, body := p.api("PUT", path, token, r); status != 204 {
			t.Fatalf("%s: %d %s", path, status, body)
		}
	}
	a.giveRules(t.Context(), hub.get(home.ID))
	sent, _ := got.Load().(string)
	if x := list(token).Homes[1]; !x.Own || !x.Follows || x.Rules.Days != 3 || !slices.Equal(x.Rules.Kinds, []string{"person", "vehicle"}) || !strings.Contains(sent, `"days":3`) {
		t.Errorf("own rules: %+v, sent %s", x, sent)
	}
	p.api("DELETE", "/api/homes/"+jsonOf(home.ID)+"/rules", token, nil)
	if x := list(token).Homes[1]; x.Own || x.Rules.Days != 14 {
		t.Errorf("back to the common rules: %+v", x)
	}
	bad := firstRules
	bad.Kinds = []string{"ghost"}
	for path, want := range map[string]int{"/api/homes/rules": 400, "/api/homes/0/rules": 400, "/api/homes/999/rules": 400} {
		if status, _ := p.api("PUT", path, token, bad); status != want && status != 404 {
			t.Errorf("%s: %d", path, status)
		}
	}
	for _, id := range []string{"0", "x", "999"} {
		if status, _ := p.api("PUT", "/api/homes/"+id+"/rules", token, firstRules); status != 404 {
			t.Errorf("home %s: %d", id, status)
		}
	}

	a.store.putUser("google", "kid@gmail.com", viewer)
	kid, _ := a.store.signIn("google", "kid@gmail.com", "k", "Kid")
	a.store.setAccess(kid.ID, access{Limited: true})
	theirs, _ := a.store.createSession(kid.ID)
	if x := list(theirs); len(x.Homes) != 1 || x.Rules != nil {
		t.Errorf("someone without cameras there sees %+v", x)
	}
	if status, _ := p.api("PUT", "/api/homes/rules", theirs, firstRules); status != 403 {
		t.Errorf("a viewer changed the rules: %d", status)
	}
}

func TestHomeNews(t *testing.T) {
	now := time.Now()
	n := homeNews{since: now.Add(-time.Hour), told: map[int64]bool{}}
	s := spokeInfo{ID: 1, Name: "Nhà ba mẹ", JoinedAt: 1, LastSeen: now.Add(-4 * time.Minute).Unix()}
	step := func(name string, after time.Duration, online bool, want string) {
		t.Helper()
		s.Online = online
		m, tell := n.next(s, firstRules, now.Add(after))
		if m.title != want || tell != (want != "") {
			t.Errorf("%s: %q", name, m.title)
		}
	}
	step("a short gap", 0, false, "")
	step("over five minutes", 2*time.Minute, false, "Nhà ba mẹ mất kết nối")
	step("still away", time.Hour, false, "")
	step("back", 2*time.Hour, true, "Nhà ba mẹ đã kết nối lại")
	step("nothing new", 3*time.Hour, true, "")
	s.LockedAt = 1
	step("shut out by an admin", 4*time.Hour, false, "")
	s.LockedAt = 0
	quiet := firstRules
	quiet.TellLost = false
	s.Online = false
	if _, tell := n.next(s, quiet, now.Add(9*time.Hour)); tell {
		t.Error("told although switched off")
	}
	n.since = now
	if _, tell := n.next(s, firstRules, now.Add(time.Minute)); tell {
		t.Error("told right after the server started")
	}
}

// The kinds of one home don't change those of another, nor the first ones.
func TestRulesDontMix(t *testing.T) {
	s := testApp(t).store
	first := slices.Clone(firstRules.Kinds)
	for i, kinds := range [][]string{{"pet"}, {"face", "line"}, {"tamper"}} {
		var id int64
		if err := s.db.QueryRow(`INSERT INTO spokes (name, code_until, created_at) VALUES ($1, 0, 0) RETURNING id`, kinds[0]).Scan(&id); err != nil {
			t.Fatal(err)
		}
		r := firstRules
		if i == 2 {
			id = 0
		}
		r.Kinds = kinds
		if err := s.saveRules(id, r); err != nil {
			t.Fatal(err)
		}
	}
	common, own, err := s.rules()
	got := [][]string{common.Kinds}
	for _, r := range own {
		got = append(got, r.Kinds)
	}
	slices.SortFunc(got, slices.Compare)
	if want := [][]string{{"face", "line"}, {"pet"}, {"tamper"}}; err != nil || !slices.EqualFunc(got, want, slices.Equal) || !slices.Equal(firstRules.Kinds, first) {
		t.Errorf("%v, first %v, %v", got, firstRules.Kinds, err)
	}
}
