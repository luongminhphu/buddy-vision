package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"errors"
	"github.com/luongminhphu/buddy-vision/server/spoke"
	"runtime"
	"sync"
	"sync/atomic"
)

// A home that is cut off and then loses its power goes on: the siren rings, it stops by itself, and the server gets all of it.
func TestHomeWorksAlone(t *testing.T) {
	told := make(chan teller, 1)
	oldConnected, oldAfter := spoke.Connected, spoke.AloneAfter
	spoke.Connected = func(_ context.Context, tell teller) { told <- tell }
	spoke.AloneAfter = 0
	t.Cleanup(func() { spoke.Connected, spoke.AloneAfter = oldConnected, oldAfter })
	a, p, token, home, _ := otherHome(t)
	f := cameraAt(t, "127.0.0.2", "0")
	_, port, _ := strings.Cut(strings.TrimPrefix(f.URL, "http://"), ":")
	far := f.camera()
	far.ID, far.URL = "far", "http://"+spokeHost("127.0.0.2", home.ID)+":"+port+"/onvif/device_service"
	a.store.saveCamera(far)
	a.store.saveCamera(camera{ID: "here", Name: "Cổng", URL: "http://192.168.1.2/", Username: "u", Password: "other"})
	var siren int64
	add := `INSERT INTO gadgets (name, kind, camera_id, option_id, on_value, off_value) VALUES ($1, $2, 'far', $3, 'active', 'inactive') RETURNING id`
	a.store.db.QueryRow(add, "Còi", "siren", "relay/door").Scan(&siren)
	a.store.db.Exec(add, "Khoá", "lock", "relay/2")
	seen := trigger{Kind: "seen", Cameras: []string{"far", "here"}, Sees: []string{"person"}}
	ring := action{Kind: "switch", Gadget: siren, Seconds: 5}
	flow := map[string]int64{}
	for name, x := range map[string]automation{
		"rings":  {When: seen, Ifs: []condition{{Kind: "gap", Minutes: 10}}, Thens: []action{{Kind: "notify", Text: "Có người"}, ring}},
		"asks":   {When: seen, Ifs: []condition{{Kind: "who", Minutes: 5, Subjects: []int64{}, Not: true}}, Thens: []action{ring}},
		"tells":  {When: seen, Thens: []action{{Kind: "notify", Text: "Có người"}}},
		"evenly": {When: trigger{Kind: "time", At: "18:00"}, Thens: []action{ring}},
	} {
		x.Name, x.Enabled = name, true
		if status, body := p.api("POST", "/api/automations", token, x); status != 200 {
			t.Fatal(name, status, body)
		}
	}
	list, _ := a.store.automations()
	for _, x := range list {
		flow[x.Name] = x.ID
	}

	// Without the admin's word, or to a program that can't do it, no password leaves this server.
	if s, err := a.setupFor(home.ID, true); err != nil || len(s.Cameras)+len(s.Flows)+len(s.Gadgets) != 0 {
		t.Fatal(s, err)
	}
	if err := a.store.saveRules(0, homeRules{TellLost: true, LostMinutes: 5, Keep: true, Kinds: []string{"person"}, Days: 7}); err != nil {
		t.Fatal(err)
	}
	setPolicy(t, func(json.RawMessage) error { return nil })
	a.giveRules(t.Context(), hub.get(home.ID))
	if s, err := a.setupFor(home.ID, false); err != nil || len(s.Cameras) != 0 {
		t.Fatal(s, err)
	}
	setup, err := a.setupFor(home.ID, true)
	if err != nil || len(setup.Cameras) != 1 || !setup.Cameras[0].People || setup.Cameras[0].Password != "s3cret&" || strings.Contains(setup.Cameras[0].URL, "spoke") || len(setup.Gadgets) != 1 || len(setup.Flows) != 2 {
		t.Fatalf("%+v %v", setup, err)
	}
	// Cameras for which the household switched finding people off are not looked at there either.
	for what, x := range map[string]peopleSetup{"this camera": {On: true, Off: []string{setup.Cameras[0].ID}}, "all of them": {}} {
		if err := a.store.putPeopleSetup(x); err != nil {
			t.Fatal(err)
		}
		if s, err := a.setupFor(home.ID, true); err != nil || len(s.Cameras) != 1 || s.Cameras[0].People {
			t.Error(what, s.Cameras, err)
		}
	}
	if err := a.store.putPeopleSetup(peopleSetup{On: true}); err != nil {
		t.Fatal(err)
	}
	if status, body := p.api("GET", "/api/automations", token, nil); status != 200 || strings.Count(body, `"alone":true`) != 2 {
		t.Error(status, strings.Count(body, `"alone":true`))
	}

	path := filepath.Join(t.TempDir(), "setup.json")
	raw, _ := json.Marshal(setup)
	first := &spoke.Station{Path: path, Secret: "key"}
	if err := first.Set(raw); err != nil {
		t.Fatal(err)
	}
	if kept, _ := os.ReadFile(path); len(kept) == 0 || bytes.Contains(kept, []byte("s3cret")) {
		t.Error("the password lies open on the card")
	}
	switched := func(state string) {
		t.Helper()
		for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
			f.mu.Lock()
			last := f.bodies["SetRelayOutputState"]
			f.mu.Unlock()
			if strings.Contains(last, ">"+state+"<") {
				return
			}
			if time.Since(start) > 15*time.Second {
				t.Fatalf("the siren is not %s: %q", state, last)
			}
		}
	}
	ctx, cut := context.WithCancel(t.Context())
	go first.Alone(ctx)
	switched("active")
	for start := time.Now(); time.Since(start) < 5*time.Second; time.Sleep(20 * time.Millisecond) {
		if files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "outbox", "*.json")); len(files) == 2 {
			break
		}
	}
	cut()
	second := &spoke.Station{Path: path, Secret: "key"}
	second.Load(true)
	ctx, cut = context.WithCancel(t.Context())
	defer cut()
	go second.Alone(ctx)
	switched("inactive")
	cut()

	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	second.Serve(ctx, <-told)
	var events []event
	_, body := p.api("GET", "/api/events", token, nil)
	if json.Unmarshal([]byte(body), &events); len(events) != 1 || !events[0].Late || !events[0].Picture || events[0].CameraID != "far" {
		t.Error(body)
	}
	if _, body = p.api("GET", "/api/automations/"+jsonOf(flow["rings"])+"/runs", token, nil); strings.Count(body, `"late":true`) != 1 {
		t.Error(body)
	}
	// Whatever the home did, the server switches the siren off once more.
	g, _ := a.store.gadget(siren)
	if !g.IsOn || g.OffAt == 0 || g.OffAt > time.Now().Add(6*time.Second).Unix() {
		t.Errorf("%+v", g)
	}
	// Another home's lights are none of its business.
	if done, err := a.saveLate(home.ID+1, []lateEvent{{Key: "x", Kind: "run", At: time.Now().Unix(), Run: &spoke.Run{Flow: -1, Switched: []spoke.Switched{{Gadget: siren, OffAt: 1}}}}}, time.Now()); err != nil || !slices.Equal(done, []string{"x"}) {
		t.Error(done, err)
	}
	if again, _ := a.store.gadget(siren); again != g {
		t.Errorf("%+v", again)
	}
}

// Only a home that works alone is told which bv-look to fetch, and it can, with its ticket.
func TestWhoGetsTheFinder(t *testing.T) {
	var mu sync.Mutex
	var calls []spoke.Call
	var fetched []error
	var old, deaf atomic.Bool
	var seconds atomic.Int64
	seconds.Store(9)
	got := filepath.Join(t.TempDir(), "bv-look")
	finder, how := spoke.Finder, spoke.HowFinding
	t.Cleanup(func() { spoke.Finder, spoke.HowFinding = finder, how })
	spoke.Finder = func(call spoke.Call, fetch spoke.Fetch) error {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, call)
		if deaf.Load() {
			return errors.New("the disk is read-only")
		}
		if old.Load() {
			return errors.New("unknown call")
		}
		if call.Sum != "" {
			fetched = append(fetched, fetch(context.Background(), "look-linux-"+runtime.GOARCH, got, call.Sum, call.Ticket))
		}
		return nil
	}
	spoke.HowFinding = func() *spoke.Finding {
		return &spoke.Finding{State: "ready", Seconds: float64(seconds.Load()) / 10}
	}
	setPolicy(t, func(json.RawMessage) error { return nil })
	program := filepath.Join(spokeDir, "look-"+runtime.GOOS+"-"+runtime.GOARCH)
	os.WriteFile(program, []byte("bv-look"), 0o600)
	t.Cleanup(func() { os.Remove(program); spokeSums.Clear() })
	a, p, token, home, _ := otherHome(t)
	l := hub.get(home.ID)
	a.giveRules(t.Context(), l)
	told := func() (n int, last spoke.Call) {
		mu.Lock()
		defer mu.Unlock()
		if n = len(calls); n > 0 {
			last = calls[n-1]
		}
		return n, last
	}
	give := func() {
		t.Helper()
		if err := a.giveFinder(t.Context(), l, false); err != nil && !old.Load() {
			t.Fatal(err)
		}
	}
	finding := func() *spoke.Finding {
		t.Helper()
		a.measureSpoke(t.Context(), l)
		var page struct{ Nodes []nodeView }
		status, body := p.api("GET", "/api/nodes", token, nil)
		if status != 200 || json.Unmarshal([]byte(body), &page) != nil || len(page.Nodes) != 2 {
			t.Fatal(status, body)
		}
		return page.Nodes[1].Finder
	}
	retry := "/api/nodes/" + jsonOf(home.ID) + "/finder"

	give()
	give()
	if _, last := told(); last.Sum != "" {
		t.Error("told to fetch while working alone is off", last)
	}
	if status, _ := p.api("POST", retry, token, nil); status != 400 || finding() != nil {
		t.Error("tried or shown while off", status)
	}
	before, _ := told()

	// Turned on in the app: the spoke hears of it at once, and again when it calls anew.
	rules := homeRules{TellLost: true, LostMinutes: 5, Keep: true, Kinds: []string{"person"}, Days: 7}
	heard := func(what string, past int) {
		t.Helper()
		for start := time.Now(); ; time.Sleep(10 * time.Millisecond) {
			if n, last := told(); n > past && last.Sum != "" {
				return
			}
			if time.Since(start) > 10*time.Second {
				t.Fatal("not told", what)
			}
		}
	}
	if status, body := p.api("PUT", "/api/homes/rules", token, rules); status/100 != 2 {
		t.Fatal(status, body)
	}
	heard("when the rules changed", before)
	past, _ := told()
	was := l
	hub.drop(home.ID)
	heard("when it connected", past)
	for start := time.Now(); ; time.Sleep(10 * time.Millisecond) {
		if l = hub.get(home.ID); l != nil && l != was {
			hub.mu.Lock()
			done := l.finder != nil
			hub.mu.Unlock()
			if done {
				break
			}
		}
		if time.Since(start) > 10*time.Second {
			t.Fatal("not connected again")
		}
	}
	mu.Lock()
	calls, fetched, before = calls[:0], fetched[:0], 0
	mu.Unlock()
	hub.mu.Lock()
	l.finder = nil
	hub.mu.Unlock()
	os.Remove(got)
	give()
	give() // once is enough
	n, last := told()
	sum, _ := spoke.Sum(program)
	if raw, _ := os.ReadFile(got); n != before+1 || last.Sum != sum || last.Ticket != l.ticket || len(fetched) != 1 || fetched[0] != nil || string(raw) != "bv-look" {
		t.Error(n, last, fetched)
	}
	if f := finding(); f == nil || f.State != "ready" || f.Seconds != 0.9 {
		t.Error(f)
	}
	seconds.Store(4)
	if status, body := p.api("POST", retry, token, nil); status != 202 {
		t.Error(status, body)
	}
	var page struct{ Nodes []nodeView } // measured before the answer, so the page shows it at once
	if _, body := p.api("GET", "/api/nodes", token, nil); json.Unmarshal([]byte(body), &page) != nil || page.Nodes[1].Finder == nil || page.Nodes[1].Finder.Seconds != 0.4 {
		t.Error("the old state is shown", page.Nodes)
	}
	// Only a spoke that doesn't know the call is told to be updated.
	old.Store(true)
	if status, body := p.api("POST", retry, token, nil); status != 502 || !strings.Contains(body, "cập nhật") {
		t.Error(status, body)
	}
	old.Store(false)
	deaf.Store(true)
	if status, body := p.api("POST", retry, token, nil); status != 202 {
		t.Error("a refusal that shows with the state", status, body)
	}
	deaf.Store(false)
	a.store.putUser("google", "helper@gmail.com", operator)
	u, _ := a.store.signIn("google", "helper@gmail.com", "o", "Helper")
	other, _ := a.store.createSession(u.ID)
	if status, _ := p.api("POST", retry, other, nil); status != 403 {
		t.Error("not only admins", status)
	}

	// A program from before doesn't know the call: asked once.
	old.Store(true)
	rules.Keep = false
	a.store.saveRules(0, rules)
	n, _ = told()
	give()
	give()
	if m, last := told(); m != n+1 || last.Sum != "" {
		t.Error("asked again and again", m-n, last)
	}
}
