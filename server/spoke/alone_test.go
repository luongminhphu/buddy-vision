package spoke

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestHours(t *testing.T) {
	at := func(day int, clock string) time.Time { // 7 December 2026 is a Monday
		return Clock(clock, time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC))
	}
	night := Hours{From: "22:00", To: "06:00", Days: []int{1}}
	for _, x := range []struct {
		h    Hours
		at   time.Time
		want bool
	}{{night, at(7, "23:00"), true}, {night, at(8, "05:59"), true}, {night, at(8, "06:00"), false}, {night, at(7, "05:00"), false}, {night, at(8, "23:00"), false},
		{Hours{}, at(7, "12:00"), true}, {Hours{Days: []int{0}}, at(7, "12:00"), false}, {Hours{From: "08:00", To: "09:00"}, at(7, "09:00"), false}} {
		if x.h.Hold(x.at) != x.want {
			t.Error(x.h, x.at)
		}
	}
	f := Flow{Hours: []Hours{{From: "00:00", To: "23:59"}}, Skips: []Span{{From: at(8, "00:00").Unix(), Until: at(9, "00:00").Unix()}}}
	if !f.fits(at(7, "10:00"), false) || f.fits(at(8, "10:00"), false) || f.fits(at(7, "10:00"), true) {
		t.Error("skips or an unknown time are not respected")
	}
}

// After a power cut without internet the time comes from a camera, whose own clock is wrong by a known amount. Until then
// nothing starts by the clock, and afterwards what was due a moment ago does, once.
func TestTimeWithoutInternet(t *testing.T) {
	onLoopback(t)
	old := AloneAfter
	AloneAfter = 0
	t.Cleanup(func() { AloneAfter = old })
	camera := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		now := time.Now().UTC().Add(50 * time.Hour)
		fmt.Fprintf(w, `<e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope" xmlns:t="http://www.onvif.org/ver10/schema"><e:Body><GetSystemDateAndTimeResponse><SystemDateAndTime><t:UTCDateTime><t:Time><t:Hour>%d</t:Hour><t:Minute>%d</t:Minute><t:Second>%d</t:Second></t:Time><t:Date><t:Year>%d</t:Year><t:Month>%d</t:Month><t:Day>%d</t:Day></t:Date></t:UTCDateTime></SystemDateAndTime></GetSystemDateAndTimeResponse></e:Body></e:Envelope>`,
			now.Hour(), now.Minute(), now.Second(), now.Year(), now.Month(), now.Day())
	}))
	defer camera.Close()
	dir := t.TempDir()
	s := &Station{Path: filepath.Join(dir, "setup.json"), Secret: "k"}
	now := time.Now().UTC()
	due := now.Add(-2 * time.Minute)
	setup, _ := json.Marshal(Setup{Cameras: []Camera{{ID: "c", URL: camera.URL}}, Flows: []Flow{{ID: 7, At: due.Format("15:04")}}})
	if err := s.Set(setup); err != nil {
		t.Fatal(err)
	}
	s.link(true)
	s.learnClocks(t.Context(), s.cameras)
	s.link(false)
	s.alone.memory.Linked = now.Add(-time.Hour).Unix()
	s.remember()

	again := &Station{Path: s.Path, Secret: "k"}
	var clock time.Time
	again.SetClock = func(to time.Time) error { clock = to; return nil }
	again.Load(true)
	again.cameras = nil // only the clock matters here
	again.step(t.Context(), now, false)
	if len(again.alone.memory.Ran) != 0 {
		t.Error("a flow ran at a time nobody knows")
	}
	again.askClocks(t.Context(), s.cameras)
	if d := time.Until(clock).Abs(); d > 3*time.Second || again.alone.unsure {
		t.Fatal("the time is wrong by", d)
	}
	if due.Day() != now.Day() {
		t.Skip("just after midnight")
	}
	again.step(t.Context(), now, false)
	ran := again.alone.memory.Ran[7]
	again.step(t.Context(), now.Add(time.Second), false)
	if ran == 0 || again.alone.memory.Ran[7] != ran {
		t.Error("ran", ran, again.alone.memory.Ran)
	}
	for start := time.Now(); ; time.Sleep(10 * time.Millisecond) { // its run is on the way to the disk
		if files, _ := again.box().waiting(); len(files) == 1 {
			break
		} else if time.Since(start) > 5*time.Second {
			t.Fatal("the run was not written down")
		}
	}
	if raw, _ := os.ReadFile(s.Path); slices.Equal(raw, setup) {
		t.Error("not encrypted")
	}
	again.Forget()
	third := &Station{Path: s.Path, Secret: "k"}
	if third.Load(false); len(third.flows) != 0 {
		t.Error("not forgotten")
	}
	if at, ok := LastClock(dir); !ok || time.Since(at) > time.Minute {
		t.Error(at, ok)
	}
}

// The cameras check the time in every question, so an old connection is no good once the clock was set.
func TestListenersStartAgainWithTheClock(t *testing.T) {
	old := AloneAfter
	AloneAfter = 0
	t.Cleanup(func() { AloneAfter = old })
	c, stopped := Camera{ID: "c", URL: "http://192.0.2.1/"}, false
	s := &Station{cameras: []Camera{c}}
	s.alone.running = map[Camera]context.CancelFunc{c: func() { stopped = true }}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if s.step(ctx, time.Now(), false); stopped {
		t.Error("stopped for nothing")
	}
	if s.step(ctx, time.Now(), true); !stopped || s.alone.running[c] == nil {
		t.Error("still listens with the old time")
	}
}

func TestReadingsOutliveAPowerCut(t *testing.T) {
	s := &Station{Path: filepath.Join(t.TempDir(), "setup.json")}
	s.fresh = []Reading{{Sensor: 1, At: 1, State: "ok"}}
	s.write(time.Now())
	s.fresh = []Reading{{Sensor: 1, At: 2, State: "high"}}
	s.write(time.Now())
	f, _ := os.OpenFile(filepath.Join(filepath.Dir(s.Path), readingsFile), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"sensor":1,"at":`) // the power went here
	f.Close()
	again := &Station{Path: s.Path}
	if again.Load(false); len(again.kept) != 2 || again.kept[1].State != "high" {
		t.Error(again.kept)
	}
}
