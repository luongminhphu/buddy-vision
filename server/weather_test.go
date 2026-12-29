package main

import (
	"encoding/json"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSunTurns(t *testing.T) {
	day := time.Date(2026, 6, 1, 6, 0, 0, 0, time.Local)
	var frames []sunFrame
	states := []string{"", light, light, "", light, shade, light, shade, "", shade, shade}
	for i := range states {
		frames = append(frames, sunFrame{at: day.Add(time.Duration(i) * sunEvery)})
	}
	frames, states = append(frames, sunFrame{at: day.AddDate(0, 0, 1)}, sunFrame{at: day.AddDate(0, 0, 1).Add(sunEvery)}), append(states, light, light)
	got := sunTurns(frames, states)
	want := []sunTurn{{frames[2].at, light}, {frames[9].at, shade}, {frames[12].at, light}}
	if !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
}

// The yard has sun on the washing line from 9:00 to 13:00, see yard.
func TestFlowWaitsForWeather(t *testing.T) {
	a, _, call := flowHouse(t)
	line := []sunArea{{Name: "Dây phơi", X: 0.05, Y: 0.05, W: 0.2, H: 0.35}}
	if err := a.store.setSunAreas("cam", line); err != nil {
		t.Fatal(err)
	}
	a.store.saveWatch(watch{Kind: "laundry", Name: "Sân thượng", CameraID: "phong", From: "08:00", To: "18:00", Enabled: true})
	_, body := call(viewer, "GET", "/api/weather", nil)
	var spots []weatherSpot
	if json.Unmarshal([]byte(body), &spots); len(spots) != 2 || spots[0].Kind != rainComes || spots[1].ID != "sun/cam/Dây phơi" {
		t.Fatalf("spots: %s", body)
	}
	sun, rain := spots[1].ID, spots[0].ID
	for _, bad := range []trigger{{Kind: "weather", Becomes: light}, {Kind: "weather", Becomes: light, Spots: []string{rain}}, {Kind: "weather", Becomes: rainComes, Spots: []string{sun}}, {Kind: "weather", Becomes: "snow", Spots: []string{sun}}, {Kind: "weather", Becomes: light, Spots: []string{"sun/cam/x"}}} {
		if status, _ := call(admin, "POST", "/api/automations", flowOf(bad, nil, action{Kind: "notify", Text: "x"})); status != 400 {
			t.Errorf("%+v: %d", bad, status)
		}
	}
	comes := flowOf(trigger{Kind: "weather", Becomes: light, Spots: []string{sun}}, nil, action{Kind: "notify", Text: "{name}"})
	if status, body := call(admin, "POST", "/api/automations", comes); status != 200 {
		t.Fatal(status, body)
	}
	call(admin, "POST", "/api/automations", flowOf(trigger{Kind: "weather", Becomes: rainComes, Spots: []string{rain}}, nil, action{Kind: "notify", Text: "{name}"}))

	// Six clear days, then the morning of today until just after the sun came.
	now, rnd := time.Now(), rand.New(rand.NewPCG(1, 2))
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	told := map[string]time.Time{}
	tx, err := a.store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for d := -6; d <= 0; d++ {
		for minute := sunMinute; minute < sunLastMinute && (d < 0 || minute <= 9*60+5); minute += 5 {
			at := today.AddDate(0, 0, d).Add(time.Duration(minute) * time.Minute)
			if _, err := tx.Exec(`INSERT INTO sun_frames (camera_id, taken_at, grey) VALUES ('cam', $1, $2)`, at.Unix(), yard(at, false, rnd).grey); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	at := today.Add(9*time.Hour + 5*time.Minute)
	for range 2 { // the second time is no news
		a.tellSun(t.Context(), "cam", at, told)
	}
	for wait := time.Now().Add(5 * time.Second); ran(t, a) == 0 && time.Now().Before(wait); {
		time.Sleep(10 * time.Millisecond)
	}
	if n := ran(t, a); n != 1 {
		t.Errorf("the sun came and %d flows ran", n)
	}
	a.automate(occurrence{kind: "weather", cameraID: "phong", spot: rain, becomes: rainComes, name: "Sân thượng", at: at})
	if n := ran(t, a); n != 2 {
		t.Errorf("rain: %d runs in all", n)
	}
	past, err := a.pastWeather(t.Context(), comes.When, at.Add(-tryBack), at)
	if err != nil || len(past) != 13 { // seven mornings, and the shade of six afternoons
		t.Errorf("%d times in a week, %v", len(past), err)
	}
	if status, body := call(admin, "POST", "/api/automations/try", comes); status != 200 || !strings.Contains(body, "Dây phơi") {
		t.Errorf("try: %d %s", status, body)
	}
	problem := func() string {
		_, body := call(admin, "GET", "/api/automations", nil)
		var out struct{ Automations []automation }
		json.Unmarshal([]byte(body), &out)
		for _, x := range out.Automations {
			if x.When.Becomes == light {
				return x.Problem
			}
		}
		return "gone"
	}
	if why := problem(); why != "" {
		t.Errorf("problem: %s", why)
	}
	line[0].Name = "Khác"
	a.store.setSunAreas("cam", line)
	if why := problem(); !strings.Contains(why, "đổi tên") {
		t.Errorf("after a new name: %q", why)
	}
}
