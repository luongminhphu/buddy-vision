package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"testing"
	"time"
)

func TestMe(t *testing.T) {
	a, f, call := flowHouse(t)
	var picture bytes.Buffer
	jpeg.Encode(&picture, image.NewGray(image.Rect(0, 0, 640, 480)), nil)
	f.snapshot = picture.Bytes()
	var scene sceneSeen
	a.people.prepare()
	a.people.open = func(context.Context) (sceneReader, func(), error) {
		return func([]byte, byte, byte) (sceneSeen, error) { return scene, nil }, func() {}, nil
	}
	gap := peopleGap
	peopleGap = 0
	t.Cleanup(func() { peopleGap = gap })

	add := func(name string, face ...float64) int64 {
		id, err := a.store.saveSubject(subject{Kind: "person", Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.store.addFace(household, id, faceOf(face), "admin", false); err != nil {
			t.Fatal(err)
		}
		return id
	}
	phu, lan := add("Phú", 1, 0, 0), add("Lan", 0, 1, 0)
	if err := a.store.saveChild(child{Name: "Bi", Cameras: map[string]string{}}, "Lan", time.Now()); err != nil {
		t.Fatal(err)
	}
	kids, _ := a.store.children()
	path := func(id int64) string { return fmt.Sprintf("/api/subjects/%d/me", id) }
	if status, _ := call(operator, "PUT", path(phu), me{}); status != 403 {
		t.Error("an operator is an admin:", status)
	}
	if status, _ := call(admin, "PUT", path(kids[0].ID), me{}); status != 400 {
		t.Error("a child is an admin:", status)
	}
	mark := func(id int64, m me) {
		t.Helper()
		if status, body := call(admin, "PUT", path(id), m); status != 204 {
			t.Fatal(status, body)
		}
	}
	mark(lan, me{})
	mark(phu, me{}) // the other mark goes
	if mes := a.mes(); len(mes) != 1 || mes[phu].AdminID == 0 {
		t.Fatal(mes)
	}

	a.store.saveWatch(watch{Kind: "person", Name: "Cổng", CameraID: "cam", Enabled: true})
	for name, when := range map[string]string{"thường": "", "cả tôi": "run"} {
		x := flowOf(trigger{Kind: "seen", Sees: []string{"person"}, Cameras: []string{"cam"}, Me: when}, nil, action{Kind: "screen", Text: "x", Minutes: 5})
		x.Name = name
		if status, body := call(admin, "POST", "/api/automations", x); status != 200 {
			t.Fatal(status, body)
		}
	}
	count := func(query string) (n int) {
		time.Sleep(60 * time.Millisecond) // the flows start on their own
		a.store.db.QueryRow(query).Scan(&n)
		return n
	}
	who := func(x float64, height float64, look []float32, numbers ...float64) {
		scene.People = append(scene.People, personSeen{X: x, Y: 10, Width: 80, Height: height, Look: look})
		if numbers != nil {
			f := faceOf(numbers)
			f.X, f.Y = x+10, 12
			scene.Faces = append(scene.Faces, f)
		}
	}
	mine, other := []float32{1, 0, 0}, []float32{0, 1, 0}
	at := time.Now().Add(-5 * time.Hour)
	for _, c := range []struct {
		name   string
		after  time.Duration
		set    func()
		silent bool
	}{
		{"by the face", 0, func() { who(10, 200, mine, 1, 0, 0) }, true},
		{"from behind soon after", 10 * time.Minute, func() { who(10, 200, mine) }, true},
		{"from behind much later", time.Hour, func() { who(10, 200, mine) }, false},
		{"with a stranger", 0, func() { who(10, 200, mine, 1, 0, 0); who(300, 200, other, 0, 0, 1) }, false},
		{"with a named person", 0, func() { who(10, 200, mine, 1, 0, 0); who(300, 200, []float32{0, 0, 1}, 0, 1, 0) }, false},
		{"with somebody far away", 0, func() { who(10, 200, mine, 1, 0, 0); who(300, 40, other) }, false},
		{"a clear face that is not known", 0, func() { who(10, 200, mine, .4, .4, .4) }, false},
		{"only somebody far away", 0, func() { who(300, 40, other) }, false},
		{"nobody", 0, func() {}, false},
	} {
		scene = sceneSeen{}
		c.set()
		at = at.Add(c.after)
		for _, kind := range []string{"person", "motion"} {
			if kind == "motion" && c.name == "nobody" {
				continue // no person, no alert
			}
			a.store.db.Exec(`DELETE FROM alerts`)
			a.store.db.Exec(`DELETE FROM automation_runs`)
			a.lastSeen.Clear()
			id, err := a.store.addEvent("cam", kind, at)
			if err != nil {
				t.Fatal(err)
			}
			a.waitForMe(t.Context(), occurrence{kind: "seen", cameraID: "cam", sees: kind, eventID: id, at: at})
			want := 1
			if c.silent {
				want = 0
			}
			if got := count(`SELECT count(*) FROM alerts`); got != want {
				t.Errorf("%s, %s: %d alerts, want %d", c.name, kind, got, want)
			}
			if got := count(`SELECT count(*) FROM automation_runs r JOIN automations x ON x.id = r.automation_id WHERE x.name = 'thường'`); got != want {
				t.Errorf("%s, %s: %d runs, want %d", c.name, kind, got, want)
			}
			if got := count(`SELECT count(*) FROM automation_runs r JOIN automations x ON x.id = r.automation_id WHERE x.name = 'cả tôi'`); got != 1 {
				t.Errorf("%s, %s: %d runs of the flow for everybody", c.name, kind, got)
			}
			if got := count(`SELECT count(*) FROM events WHERE only_me AND id = ` + fmt.Sprint(id)); got != 1-want {
				t.Errorf("%s, %s: only me %d", c.name, kind, got)
			}
		}
	}

	// The clothes of the day, when the admin said that this is enough
	x := spotted{group: 0, subject: phu}
	a.store.db.QueryRow(`SELECT group_id FROM people WHERE subject_id = $1 AND by_face ORDER BY at DESC LIMIT 1`, phu).Scan(&x.group)
	later := at.Add(6 * time.Hour).Unix()
	if a.surelyMe(x, me{}, later) || !a.surelyMe(x, me{MeByClothes: true}, later) {
		t.Error("the clothes of the day count at the wrong time")
	}

	// Nobody else teaches the app who an admin is
	if status, _ := call(operator, "PUT", fmt.Sprintf("/api/people/%d", x.group), map[string]any{"subjectId": phu}); status != 403 {
		t.Error("an operator said who an admin is:", status)
	}
	if status, _ := call(operator, "DELETE", fmt.Sprintf("/api/subjects/%d/faces", phu), nil); status != 403 {
		t.Error("an operator changed an admin's face:", status)
	}
	a.store.db.Exec(`UPDATE users SET role = 'viewer' WHERE role = 'admin'`)
	if len(a.mes()) != 0 {
		t.Error("somebody who is no admin any more still silences alerts")
	}
}

func faceOf(numbers []float64) face { return face{Width: 62, Height: 70, Numbers: numbers} }
