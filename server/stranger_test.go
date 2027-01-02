package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"strings"
	"testing"
	"time"
)

func TestStayed(t *testing.T) {
	const minute = 60
	at := func(minutes, group int64) unknownSeen {
		return unknownSeen{"cam", minutes * minute, group, minutes}
	}
	for name, c := range map[string]struct {
		seen []unknownSeen // from new to old
		want int           // minutes
	}{
		"just came":                     {[]unknownSeen{at(100, 1)}, 0},
		"went away and came back":       {[]unknownSeen{at(100, 1), at(88, 1), at(75, 1)}, 25},
		"was here earlier in the night": {[]unknownSeen{at(100, 1), at(60, 1)}, 0},
		"others passed by":              {[]unknownSeen{at(100, 1), at(90, 2), at(80, 3)}, 0},
		"others passed in between":      {[]unknownSeen{at(100, 1), at(94, 2), at(88, 1)}, 12},
		"not told apart, always there":  {[]unknownSeen{at(100, 1), at(96, 2), at(92, 3), at(88, 4)}, 12},
		"later ones don't count":        {[]unknownSeen{at(104, 1), at(100, 1), at(95, 1)}, 5},
		"at another camera":             {[]unknownSeen{at(100, 1), {"yard", 97 * minute, 1, 97}}, 0},
	} {
		if got := stayed(c.seen, "cam", 100, 100*minute); got != time.Duration(c.want)*time.Minute {
			t.Errorf("%s: %v, want %d minutes", name, got, c.want)
		}
	}
}

func TestStrangersAround(t *testing.T) {
	a, f, call := flowHouse(t) // "cam" is at the gate, "phong" is a room
	var picture bytes.Buffer
	jpeg.Encode(&picture, image.NewGray(image.Rect(0, 0, 640, 480)), nil)
	f.snapshot = picture.Bytes()
	var scene sceneSeen
	var broken error
	a.people.prepare()
	a.people.open = func(context.Context) (sceneReader, func(), error) {
		return func([]byte, byte, byte) (sceneSeen, error) { return scene, broken }, func() {}, nil
	}
	gap := peopleGap
	peopleGap = 0
	t.Cleanup(func() { peopleGap = gap })
	if err := a.store.setEnvironments(map[string]string{"cam": outdoor, "phong": indoor}); err != nil {
		t.Fatal(err)
	}
	notify := action{Kind: "screen", Text: "{camera}", Minutes: 5}
	inside, outside := flowOf(trigger{Kind: "stranger", Around: indoor}, []condition{{Kind: "gap", Minutes: 1}}, notify), flowOf(trigger{Kind: "stranger", Around: outdoor, Stays: 20}, nil, notify)
	inside.Name, outside.Name = "trong", "ngoài"
	if status, body := call(admin, "POST", "/api/automations", inside); status != 400 || !strings.Contains(body, "khuôn mặt") {
		t.Error("a flow for strangers without a face to compare with:", status, body)
	}
	lan, err := a.store.saveSubject(subject{Kind: "person", Name: "Lan"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.db.Exec(`INSERT INTO subject_faces (subject_id, numbers_enc, at) VALUES ($1, $2, 0)`, lan, a.store.seal([]byte(`[1,0]`))); err != nil {
		t.Fatal(err)
	}
	a.store.db.Exec(`UPDATE subjects SET face_agreed_at = 1 WHERE id = $1`, lan)
	for _, x := range []automation{inside, outside} {
		if status, body := call(admin, "POST", "/api/automations", x); status != 200 {
			t.Fatal(status, body)
		}
	}
	// see waits for the flows, which start on their own.
	see := func(camera, kind string) {
		t.Helper()
		id, err := a.store.addEvent(camera, kind, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		a.seekPeople(t.Context(), event{ID: id, CameraID: camera, Kind: kind, At: time.Now().Unix()}, f.snapshot)
		time.Sleep(300 * time.Millisecond)
	}
	runs := func(name string) (n int) {
		t.Helper()
		if err := a.store.db.QueryRow(`SELECT count(*) FROM automation_runs r JOIN automations x ON x.id = r.automation_id WHERE x.name = $1`, name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		a.store.db.Exec(`DELETE FROM automation_runs`)
		return n
	}
	who := func(height float64, look ...float32) {
		scene.People = []personSeen{{X: 10, Y: 10, Width: 80, Height: height, Look: look}}
	}

	if see("phong", "motion"); runs("trong") != 0 {
		t.Error("an empty room had a stranger")
	}
	who(200, 1, 0)
	if see("phong", "motion"); runs("trong") != 1 {
		t.Error("nobody was told of a stranger in the room")
	}
	who(40, 1, 0)
	if see("phong", "motion"); runs("trong") != 1 {
		t.Error("somebody too far away to tell was passed over in silence")
	}
	scene.People, broken = nil, errors.New("broken")
	if see("phong", "motion"); runs("trong") != 0 {
		t.Error("a movement alone became a stranger")
	}
	if see("phong", "person"); runs("trong") != 1 {
		t.Error("the camera saw a person, nobody could look, and that was not told")
	}
	broken = nil
	who(200, 1, 0)
	scene.Faces = []face{{X: 20, Y: 12, Width: 62, Height: 70, Numbers: []float64{1, 0}}}
	if see("phong", "person"); runs("trong") != 0 {
		t.Error("Lan is a stranger")
	}

	// Around the house
	scene.Faces = nil
	who(200, 0, 1)
	if see("cam", "person"); runs("trong") != 0 || runs("ngoài") != 0 {
		t.Error("a passer-by at the gate was told")
	}
	for range 2 {
		a.store.db.Exec(`UPDATE people SET at = at - 600 WHERE camera_id = 'cam'`)
		see("cam", "person")
	}
	if n := runs("ngoài"); n != 1 {
		t.Error("somebody was around for 20 minutes:", n)
	}
	if !a.lingers("cam", time.Now()) || a.lingers("phong", time.Now()) {
		t.Error("the wrong camera is looked at again")
	}

	// Somebody who stands still is no movement: the server looks by itself.
	a.people.lingering.Clear()
	a.lastSeen.Clear()
	a.store.db.Exec(`UPDATE people SET at = at - 120 WHERE camera_id = 'cam'`)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { a.keepLooking(ctx, "cam", 10*time.Millisecond); close(done) }()
	seen := false
	for range 200 {
		_, busy := a.people.cameras.Load("cam")
		if list, _ := a.store.unknowns("cam", time.Now().Add(-time.Minute)); len(list) > 0 && !busy {
			seen = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if !seen {
		t.Error("nobody looked whether they are still there")
	}
}
