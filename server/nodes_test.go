package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

func TestUpdatesGoOneHomeFirst(t *testing.T) {
	now := time.Now()
	old := func(id int64, online bool) nodeProgram {
		return nodeProgram{id: id, online: online, since: now.Add(-time.Hour), sum: "old", want: "new"}
	}
	fresh := func(id int64, since time.Duration) nodeProgram {
		return nodeProgram{id: id, online: true, since: now.Add(-since), sum: "new", want: "new"}
	}
	tried := func(p nodeProgram, ago time.Duration, failure string, tries int) nodeProgram {
		p.try = spokeUpdateTry{"new", now.Add(-ago).Unix(), failure, tries}
		return p
	}
	newer := func(id int64, before string) nodeProgram { // than the hub, which went back
		p := old(id, true)
		p.newer, p.before = true, before
		return p
	}
	other := old(9, true)
	other.want = "other machine"
	for name, c := range map[string]struct {
		list []nodeProgram
		want []int64
	}{
		"only the first":               {[]nodeProgram{old(1, false), old(2, true), old(3, true)}, []int64{2}},
		"wait while it changes":        {[]nodeProgram{tried(old(1, false), time.Minute, "", 1), old(2, true)}, nil},
		"wait until it is proven":      {[]nodeProgram{fresh(1, time.Minute), old(2, true)}, nil},
		"then three at once":           {[]nodeProgram{fresh(1, time.Hour), old(2, true), old(3, true), old(4, true), old(5, true)}, []int64{2, 3, 4}},
		"never came back":              {[]nodeProgram{tried(old(1, false), time.Hour/2, "", 1), old(2, true)}, nil},
		"refused, and still there":     {[]nodeProgram{tried(old(1, true), time.Minute, "no network", 1), old(2, true)}, []int64{2}},
		"again after an hour":          {[]nodeProgram{tried(old(1, true), 2*time.Hour, "no network", 1)}, []int64{1}},
		"not for ever":                 {[]nodeProgram{tried(old(1, true), 2*time.Hour, "no network", 3)}, nil},
		"every kind of machine for it": {[]nodeProgram{old(1, true), old(2, true), other}, []int64{1, 9}},
		"led back, so nobody else":     {[]nodeProgram{tried(old(1, true), 2*time.Hour, ledBack, 1), old(2, true)}, nil},
		"unless it works elsewhere":    {[]nodeProgram{tried(old(1, true), 2*time.Hour, ledBack, 1), fresh(2, time.Hour), old(3, true)}, []int64{3}},
		"down with the hub":            {[]nodeProgram{newer(1, "new"), newer(2, "new")}, []int64{1}},
		"no way down":                  {[]nodeProgram{newer(1, "another"), newer(2, "")}, nil},
		"all done":                     {[]nodeProgram{fresh(1, time.Hour)}, nil},
	} {
		for i := range c.list {
			c.list[i] = c.list[i].judged(now)
		}
		if got := nextUpdates(c.list, now); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestNodesTellWhatIsWrong(t *testing.T) {
	v := func(x float64) *float64 { return &x }
	if got := (nodeVitals{}).wrong(); len(got) != 0 {
		t.Error(got)
	}
	got := nodeVitals{health: &spoke.Health{Disk: v(95), Temperature: v(85), Memory: v(20)}, delay: v(900), off: -time.Hour}.wrong()
	if len(got) != 4 {
		t.Error(got)
	}
	var n nodes
	now := time.Now()
	told := 0
	for i := range 60 {
		if m := n.sick(3, "Kho", got, now.Add(time.Duration(i)*time.Minute)); m.title != "" {
			told++
		}
	}
	if m := n.sick(3, "Kho", nil, now); told != 1 || m.title != "" || len(n.ill) != 0 {
		t.Error(told, m)
	}
}

// A sensor goes from the admin's page to the program in the other home, and what it reads comes back.
func TestNodesFromEndToEnd(t *testing.T) {
	station := &spoke.Station{}
	keep, connected := spoke.Keep, spoke.Connected
	spoke.Keep, spoke.Connected = station.Set, station.Send
	t.Cleanup(func() { spoke.Keep, spoke.Connected = keep, connected })
	a, p, token, home, _ := otherHome(t)
	call := func(method, path string, in any, want int) string {
		t.Helper()
		status, body := p.api(method, path, token, in)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, body)
		}
		return body
	}
	var page struct {
		Nodes    []nodeView
		Sensors  []sensor
		ByItself bool
	}
	until := func(what string, ready func() bool) {
		t.Helper()
		for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
			page.Nodes, page.Sensors = nil, nil
			if err := json.Unmarshal([]byte(call("GET", "/api/nodes", nil, 200)), &page); err != nil {
				t.Fatal(err)
			}
			if ready() {
				return
			}
			if time.Since(start) > 10*time.Second {
				t.Fatalf("%s: %+v", what, page)
			}
		}
	}
	a.measureHub()
	until("health and setup", func() bool {
		return len(page.Nodes) == 2 && page.Nodes[1].Setup == "given" && page.Nodes[1].Health != nil && page.Nodes[1].Delay != nil
	})
	if !page.ByItself || page.Nodes[0].ID != 0 || page.Nodes[0].Health == nil || page.Nodes[1].Name != "Nhà ba mẹ" || page.Nodes[1].State == "lost" {
		t.Errorf("%+v", page)
	}

	number := map[string]any{"node": home.ID, "name": "Kho lạnh", "kind": "number", "address": "127.0.0.2:81", "path": "/x", "field": "t", "unit": "°C", "high": 8}
	for key, wrong := range map[string]any{"address": "8.8.8.8", "path": "x", "field": "", "name": " ", "kind": "x", "low": 9, "mac": "x"} {
		bad := map[string]any{}
		for k, v := range number {
			bad[k] = v
		}
		bad[key] = wrong
		if status, body := p.api("POST", "/api/sensors", token, bad); status/100 != 4 {
			t.Errorf("%s: %d %s", key, status, body)
		}
	}
	call("POST", "/api/sensors", number, 204)
	call("POST", "/api/sensors", map[string]any{"node": 0, "name": "Máy in", "kind": "online", "address": "192.168.1.9"}, 204)
	until("two sensors", func() bool { return len(page.Sensors) == 2 })
	id := page.Sensors[0].ID
	raw, _ := json.Marshal(spoke.Setup{Sensors: []spoke.Sensor{page.Sensors[0].Sensor}})
	if s, err := a.setupFor(home.ID, false); err != nil || len(s.Sensors) != 1 || !strings.Contains(string(raw), fmt.Sprintf(`"id":%d,"kind":"number"`, id)) || len(s.Rules) == 0 {
		t.Errorf("%+v %v", s, err)
	}

	// Sent twice is saved once, and only about its own sensors.
	now, value := time.Now(), 9.25
	reading := []spoke.Reading{{Sensor: id, At: now.Add(-time.Hour).Unix(), Value: &value, State: "ok"}, {Sensor: id, At: now.Unix(), Value: &value, State: "high"}, {Sensor: page.Sensors[1].ID, At: now.Unix(), State: "ok"}, {Sensor: id, At: now.Add(time.Hour).Unix(), State: "ok"}}
	for range 2 {
		if err := a.saveReadings(home.ID, reading, now); err != nil {
			t.Fatal(err)
		}
	}
	until("the last reading", func() bool { return page.Sensors[0].State == "high" })
	if x := page.Sensors[0]; *x.Value != 9.25 || x.Since != now.Unix() || page.Sensors[1].State != "" {
		t.Errorf("%+v", page.Sensors)
	}
	if m := page.Sensors[0].news(); m.title != "Kho lạnh lên cao" || english(m.body) != "Now 9,3 °C, above the limit of 8 °C." {
		t.Errorf("%+v %s", m, english(m.body))
	}
	if err := a.keepNodeSamples(time.Now()); err != nil {
		t.Fatal(err)
	}
	var past struct {
		Points  []nodePoint
		Sensors map[int64][]sensorPoint
	}
	if json.Unmarshal([]byte(call("GET", "/api/nodes/"+jsonOf(home.ID)+"/history", nil, 200)), &past); len(past.Points) != 1 || len(past.Sensors[id]) != 2 {
		t.Errorf("%+v", past)
	}
	if json.Unmarshal([]byte(call("GET", "/api/nodes/0/history?days=7", nil, 200)), &past); len(past.Points) != 1 {
		t.Errorf("%+v", past)
	}

	call("DELETE", "/api/sensors/"+jsonOf(id), nil, 204)
	call("DELETE", "/api/sensors/"+jsonOf(id), nil, 404)
	call("POST", "/api/nodes/"+jsonOf(home.ID)+"/setup", nil, 204)
	call("POST", "/api/nodes/77/setup", nil, 502)

	// The program in a test was not installed, so it refuses, and that is told.
	target := "linux-amd64"
	os.WriteFile(filepath.Join(spokeDir, target), []byte("new"), 0o600)
	t.Cleanup(func() { os.Remove(filepath.Join(spokeDir, target)); spokeSums.Clear() })
	a.store.db.Exec(`UPDATE spokes SET about = '{"os":"linux","arch":"amd64","sum":"old"}'`)
	call("PUT", "/api/nodes/updates", map[string]bool{"byItself": false}, 204)
	if err := a.rollOut(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	until("waits for an admin", func() bool { return !page.ByItself && page.Nodes[1].Version == "waiting" })
	call("POST", "/api/nodes/"+jsonOf(home.ID)+"/update", nil, 202)
	until("the refusal", func() bool { return page.Nodes[1].Version == "failed" && page.Nodes[1].Failure != "" })

	// It tried the version and returned to the one before. Another version that failed long ago is not this one.
	want := spokeProgram(target)
	a.store.db.Exec(`UPDATE spokes SET update = jsonb_build_object('sum', $1::TEXT, 'at', $2::BIGINT, 'error', '', 'tries', 1)`, want, time.Now().Unix())
	if err := a.noteLost(home.ID, "long ago"); err != nil {
		t.Fatal(err)
	}
	until("on its way", func() bool { return page.Nodes[1].Version == "updating" })
	if err := a.noteLost(home.ID, want); err != nil {
		t.Fatal(err)
	}
	until("back to the version before", func() bool { return page.Nodes[1].Version == "failed" && page.Nodes[1].Failure == ledBack })

	// The system on a memory card, too. Only the ticket of a connected spoke opens the download.
	call("POST", "/api/nodes/"+jsonOf(home.ID)+"/system", nil, 400) // there is none
	system := filepath.Join(spokeDir, "raspberry-pi.system")
	os.WriteFile(system, []byte("system"), 0o600)
	sum, _ := spoke.Sum(system)
	manifest := filepath.Join(spokeDir, "release.json")
	os.WriteFile(manifest, fmt.Appendf(nil, `{"built":5,"programs":{},"system":{"built":200,"sum":%q}}`, sum), 0o600)
	t.Cleanup(func() { os.Remove(system); os.Remove(manifest) })
	a.store.db.Exec(`UPDATE spokes SET about = '{"os":"linux","arch":"arm64","sum":"old","built":6,"system":100}'`)
	until("an older system", func() bool {
		return page.Nodes[1].System != nil && page.Nodes[1].System.Version == "waiting" && page.Nodes[1].System.Built == 100
	})
	call("POST", "/api/nodes/"+jsonOf(home.ID)+"/system", nil, 202)
	until("the refusal", func() bool { return page.Nodes[1].System.Version == "failed" && page.Nodes[1].System.Failure != "" })
	a.store.db.Exec(`UPDATE spokes SET about = '{"system":100,"failed":200}', system_update = '{"sum":"200","at":1,"tries":2}'`)
	until("back to the old one", func() bool { return page.Nodes[1].System.Failure == wentBack })
	for ticket, want := range map[string]int{hub.get(home.ID).ticket: 200, "x": 404, "": 404} {
		req, _ := http.NewRequest("GET", p.srv.URL+"/spoke-program/raspberry-pi.system", nil)
		req.Header.Set("Authorization", "Bearer "+ticket)
		if resp, err := p.srv.Client().Do(req); err != nil || resp.StatusCode != want {
			t.Errorf("ticket %q: %v %v", ticket, resp.StatusCode, err)
		}
	}
	if status, _ := p.api("GET", "/api/nodes", "", nil); status != 401 {
		t.Errorf("anybody may look: %d", status)
	}
}
