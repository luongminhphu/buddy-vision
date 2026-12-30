package spoke

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTables(t *testing.T) {
	windows := "\r\nInterface: 192.168.1.10 --- 0x7\r\n  Internet Address      Physical Address      Type\r\n  192.168.1.20          aa-bb-cc-dd-ee-0f     dynamic\r\n  192.168.1.255         ff-ff-ff-ff-ff-ff     static\r\n  224.0.0.22            01-00-5e-00-00-16     static\r\n"
	if got := parseWindowsARP(windows); len(got) != 1 || got["192.168.1.20"] != "aa:bb:cc:dd:ee:0f" {
		t.Error(got)
	}
	linux := "IP address       HW type     Flags       HW address            Mask     Device\n192.168.1.20     0x1         0x2         AA:bb:cc:dd:ee:0f     *        eth0\n192.168.1.21     0x1         0x0         00:00:00:00:00:00     *        eth0\n"
	if got := parseARP(linux); len(got) != 1 || got["192.168.1.20"] != "aa:bb:cc:dd:ee:0f" {
		t.Error(got)
	}
	if got := last(netip.MustParsePrefix("192.168.0.7/23")).String(); got != "192.168.1.255" {
		t.Error(got)
	}
}

func TestReplaceAndConfig(t *testing.T) {
	dir := t.TempDir()
	path, next := filepath.Join(dir, "a"), filepath.Join(dir, "a.new")
	os.WriteFile(next, []byte("1"), 0o700)
	if err := Replace(next, path); err != nil { // nothing there yet
		t.Fatal(err)
	}
	os.WriteFile(next, []byte("2"), 0o700)
	if err := Replace(next, path); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "2" {
		t.Errorf("%s", got)
	}
	c := Config{Hub: "https://a", Token: "t"}
	file := filepath.Join(dir, "spoke.json")
	if err := c.Save(file); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(file); err != nil || got != c {
		t.Error(got, err)
	}
	if info, _ := os.Stat(file); info.Mode().Perm()&0o077 != 0 {
		t.Error("others can read the key")
	}
}

func onLoopback(t *testing.T) {
	old := Networks
	Networks = func() []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix("127.0.0.9/28")} }
	t.Cleanup(func() { Networks = old })
}

func TestSensorsJudgeForThemselves(t *testing.T) {
	onLoopback(t)
	var body atomic.Value
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rpc/Shelly.GetStatus" || body.Load() == "" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, body.Load().(string))
	}))
	defer device.Close()
	at := strings.TrimPrefix(device.URL, "http://")
	body.Store(`{"temperature:0":{"id":0,"tC":4.5},"input:0":{"state":true},"name":"x"}`)
	found, err := Numbers(t.Context(), at, "")
	if err != nil || len(found) != 3 || found[2] != (Number{Path: "/rpc/Shelly.GetStatus", Field: "temperature:0/tC", Value: 4.5}) || found[1].Value != 0 || found[0].Value != 1 {
		t.Fatal(found, err)
	}
	for _, far := range []string{"8.8.8.8", "127.0.0.9", "10.0.0.1:80", "example.com", "127.0.0.1@8.8.8.8"} {
		if _, err := Numbers(t.Context(), far, "/"); err == nil {
			t.Error("asked", far)
		}
	}

	high, cards := 8.0, map[string]string{"127.0.0.2": "aa:aa:aa:aa:aa:aa"}
	setup, _ := json.Marshal(Setup{Sensors: []Sensor{{ID: 1, Kind: "number", Address: at, Path: "/rpc/Shelly.GetStatus", Field: "temperature:0/tC", High: &high}, {ID: 2, Kind: "online", MAC: "aa:aa:aa:aa:aa:aa", Address: "127.0.0.2"}}})
	path, now := filepath.Join(t.TempDir(), "setup.json"), time.Now()
	s := &Station{Path: path, Table: func() map[string]string { return cards }}
	if err := s.Set(setup); err != nil {
		t.Fatal(err)
	}
	look := func(want string) {
		t.Helper()
		now = now.Add(senseEvery)
		s.Look(t.Context(), now)
		got := ""
		for _, r := range s.kept {
			got += strconv.FormatInt(r.Sensor, 10) + r.State + " "
		}
		if s.kept = nil; got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	look("1ok ") // the other was only asked
	look("2ok ")
	body.Store(`{"temperature:0":{"tC":9}}`)
	look("") // once is no news
	look("1high ")
	if err := s.Set(setup); err != nil { // the same again starts nothing over
		t.Fatal(err)
	}
	look("")
	cards = map[string]string{"127.0.0.3": "aa:aa:aa:aa:aa:aa"} // a new address
	look("")
	body.Store("")
	cards = nil
	look("")
	look("")
	look("1silent ")
	look("")
	look("")
	look("2silent ")

	again := &Station{Path: path}
	if again.Load(false); len(again.list) != 2 {
		t.Error("the setup was not kept")
	}
	// What could not be sent stays, and goes once.
	s.kept = []Reading{{Sensor: 1, At: 1}, {Sensor: 1, At: 2}}
	ctx, stop := context.WithCancel(t.Context())
	sent := 0
	s.Send(ctx, func(_ context.Context, do string, data any) (json.RawMessage, error) {
		if stop(); do != "readings" {
			t.Error(do)
		}
		sent += len(data.([]Reading))
		return nil, nil
	})
	if sent != 2 || len(s.kept) != 0 {
		t.Error(sent, s.kept)
	}
}

func TestHealth(t *testing.T) {
	busy, all, ok := parseCPU("cpu  10 0 20 60 10 0 0 0 5 0\ncpu0 1\n")
	if !ok || busy != 30 || all != 100 {
		t.Error(busy, all, ok)
	}
	if got := parseMemory("MemTotal: 1000 kB\nMemFree: 1 kB\nMemAvailable: 250 kB\n"); got == nil || *got != 75 {
		t.Error(got)
	}
	if parseMemory("") != nil {
		t.Error("made up")
	}
}
