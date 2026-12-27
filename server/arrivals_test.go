package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"strings"
	"testing"
	"time"
)

func TestWayHome(t *testing.T) {
	a, _, call := flowHouse(t)
	a.store.db.Exec(`UPDATE users SET ai_allowed = TRUE`)
	a.asker.Store(&asker{})
	monday := func(clock string) time.Time {
		at, _ := time.ParseInLocation("2006-01-02 15:04", "2026-12-28 "+clock, time.Local)
		return at
	}
	if err := a.store.saveChild(child{Name: "Bin", Enabled: true, Cameras: map[string]string{"cam": roleAvoid, "phong": roleInside}}, "test", monday("00:00").AddDate(0, 0, -30)); err != nil {
		t.Fatal(err)
	}
	kids, _ := a.store.children()
	bin := kids[0]
	teacher, _ := a.store.saveSubject(subject{Kind: "person", Name: "Cô Mẫu"})
	x := flowOf(trigger{Kind: "arrival", Cameras: []string{"cam"}, Subjects: []int64{teacher}, From: "15:00", To: "16:00", Days: []int{1}}, nil, action{Kind: "screen", Text: "{note}", Minutes: 60})
	bad := x
	bad.When.To = "14:00"
	if status, _ := call(admin, "POST", "/api/automations", bad); status != 400 {
		t.Error("hours that end before they begin were saved")
	}
	if status, body := call(admin, "POST", "/api/automations", x); status != 200 {
		t.Fatal(status, body)
	}
	var id int64
	a.store.db.QueryRow(`SELECT id FROM automations`).Scan(&id)
	// told gives the news since the last time, and clears the day.
	told := func() string {
		t.Helper()
		time.Sleep(150 * time.Millisecond)
		var all string
		a.store.db.QueryRow(`SELECT COALESCE(string_agg(about, ' | ' ORDER BY id), '') FROM automation_runs`).Scan(&all)
		return all
	}
	again := func() {
		a.store.db.Exec(`DELETE FROM automation_runs`)
		a.store.db.Exec(`DELETE FROM child_sightings`)
		a.store.db.Exec(`DELETE FROM covers`)
		a.store.db.Exec(`UPDATE automations SET timed_at = 0, skips = '[]'`)
	}
	see := func(clock, camera string, sure bool, with string, adult int64) {
		x := sighting{childID: bin.ID, CameraID: camera, CameraName: "Cổng", Sure: sure, With: with, adultID: adult, Adult: "Cô Mẫu"}
		if _, err := a.store.addSighting(x, nil, monday(clock)); err != nil {
			t.Fatal(err)
		}
		if sure {
			a.arrived(bin, x, monday(clock))
		}
	}
	watched := func(lost int) {
		a.store.db.Exec(`DELETE FROM camera_samples`)
		for i := range 120 {
			var ms any = 5
			if i < lost {
				ms = nil
			}
			if _, err := a.store.db.Exec(`INSERT INTO camera_samples (camera_id, at, ms) VALUES ('cam', $1, $2)`, monday("15:00").Unix()+int64(i*30), ms); err != nil {
				t.Fatal(err)
			}
		}
	}
	watched(0)
	for _, c := range []struct {
		name string
		do   func()
		want string
	}{
		{"with the usual one, told once", func() {
			see("14:50", "cam", true, "", 0)
			see("15:20", "phong", true, "", 0)
			see("15:30", "cam", true, "known", teacher)
			see("15:31", "cam", true, "", 0)
		}, "Bin đã về, cùng Cô Mẫu: Cổng lúc 15:30"},
		{"with a stranger", func() { see("15:30", "cam", true, "stranger", 0) }, "Bin đã về cùng người app chưa nhận ra: Cổng lúc 15:30"},
		{"with another one", func() { see("15:30", "cam", true, "known", bin.ID) }, "Bin đã về cùng Cô Mẫu, không phải người đưa thường ngày: Cổng lúc 15:30"},
		{"nobody came", func() {}, "Chưa thấy Bin về. Đã hết khung giờ 15:00 đến 16:00"},
		{"perhaps", func() { see("15:40", "cam", false, "", 0) }, "Chưa chắc Bin đã về: có thấy một bé giống ở Cổng lúc 15:40"},
		{"the camera was out", func() { watched(10) }, "Không biết Bin đã về chưa: camera Cổng bị mất tín hiệu"},
		{"the camera was covered", func() {
			a.store.db.Exec(`INSERT INTO covers (camera_id, since, until, ended_at, by_name) VALUES ('cam', $1, 0, $2, 'Bà')`, monday("15:10").Unix(), monday("15:12").Unix())
		}, "Không biết Bin đã về chưa: camera Cổng đã che riêng tư trong khung giờ này"},
		{"the server was off", func() { a.store.db.Exec(`DELETE FROM camera_samples`) }, "Không biết Bin đã về chưa: app không theo dõi được đủ khung giờ"},
	} {
		again()
		watched(0)
		c.do()
		a.startDue(monday("16:00").Add(5 * time.Second))
		if got := told(); got != c.want {
			t.Errorf("%s: %q", c.name, got)
		}
		if got := english(c.want); strings.ContainsAny(got, "ảđệềưếậ") && !strings.Contains(got, "Mẫu") {
			t.Errorf("not in English: %q", got)
		}
	}

	again()
	watched(0)
	a.startDue(monday("16:00").Add(5 * time.Second))
	told()
	see("16:25", "cam", true, "", 0)
	see("16:40", "cam", true, "", 0)
	if got := told(); got != "Chưa thấy Bin về. Đã hết khung giờ 15:00 đến 16:00 | Bin đã về, app không thấy ai đi cùng: Cổng lúc 16:25" {
		t.Errorf("late but home: %q", got)
	}

	// Left out for these hours, the end of them included, and back the week after.
	again()
	skips, _ := json.Marshal([]skip{{From: monday("15:00").Unix(), Until: monday("16:00").Unix(), Why: "Cô nghỉ"}})
	a.store.db.Exec(`UPDATE automations SET skips = $1`, string(skips))
	see("15:30", "cam", true, "", 0)
	a.startDue(monday("16:00").Add(5 * time.Second))
	if got := told(); got != "" {
		t.Errorf("not left out: %q", got)
	}
	flow, _ := a.store.automation(id)
	if flow.skipped(occurrence{alert: homeLate, at: monday("16:00").AddDate(0, 0, 7)}) || flow.skipped(occurrence{at: monday("16:01")}) {
		t.Error("left out for too long")
	}

	path, now := fmt.Sprintf("/api/automations/%d/skips", id), time.Now().Unix()
	today := []skip{{From: now, Until: now + 3600, Why: "Ba tự đón", By: "ai đó"}, {From: now - 200, Until: now - 100}}
	if status, _ := call(viewer, "PUT", path, today); status != 403 {
		t.Error("a viewer may leave it out:", status)
	}
	status, body := call(operator, "PUT", path, today)
	if status != 200 || !strings.Contains(body, "Ba tự đón") || strings.Contains(body, "ai đó") || strings.Count(body, "from") != 1 {
		t.Error(status, body)
	}
	if _, body := call(viewer, "GET", "/api/children", nil); !strings.Contains(body, "Ba tự đón") {
		t.Error("the page of the child doesn't tell:", body)
	}
	if status, _ := call(operator, "PUT", path, []skip{{From: now + 100, Until: now + 50}}); status != 400 {
		t.Error("an empty time was taken")
	}
	a.store.db.Exec(`UPDATE automations SET menu = TRUE`)
	if _, body := call(viewer, "GET", "/api/menu", nil); !strings.Contains(body, "Ba tự đón") || !strings.Contains(body, `"maySkip":false`) {
		t.Error("the menu lacks the way home:", body)
	}
	a.store.db.Exec(`UPDATE automations SET menu = FALSE`)
	x.When = trigger{Kind: "seen", Sees: []string{"person"}, Cameras: []string{"cam"}}
	x.Thens[0].Text = "x"
	_, body = call(admin, "POST", "/api/automations", x)
	var alarm struct{ ID int64 }
	json.Unmarshal([]byte(body), &alarm)
	path = fmt.Sprintf("/api/automations/%d/skips", alarm.ID)
	if status, _ := call(operator, "PUT", path, today); status != 404 {
		t.Error("an operator may silence another flow:", status)
	}
	if status, _ := call(admin, "PUT", path, today); status != 200 {
		t.Error("an admin may not:", status)
	}
	a.automate(occurrence{kind: "seen", sees: "person", cameraID: "cam", at: time.Now()})
	if got := told(); got != "" {
		t.Errorf("a flow ran while left out: %q", got)
	}
}

// Every flow about a child works by the face alone, with An toàn cho bé off, and a day at school is quiet.
func TestChildFlowsWithoutChildSafety(t *testing.T) {
	a, f, call := flowHouse(t)
	var picture bytes.Buffer
	jpeg.Encode(&picture, image.NewGray(image.Rect(0, 0, 640, 480)), nil)
	f.snapshot = picture.Bytes()
	var scene sceneSeen
	a.people.prepare()
	a.people.open = func(context.Context) (sceneReader, func(), error) {
		return func([]byte, byte) (sceneSeen, error) { return scene, nil }, func() {}, nil
	}
	gap := peopleGap
	peopleGap = 0
	t.Cleanup(func() { peopleGap = gap })
	ids := map[string]int64{}
	for _, name := range []string{"Bin", "Cô Mẫu"} {
		id, err := a.store.saveSubject(subject{Kind: "person", Name: name})
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	bin := ids["Bin"]
	list := func() (out struct {
		Automations []automation
		Templates   []readyFlow
	}) {
		_, body := call(admin, "GET", "/api/automations", nil)
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	now, saved := time.Now(), 0
	for _, x := range list().Templates {
		if x.Group != "child" || x.Automation == nil {
			continue
		}
		flow := *x.Automation
		flow.Name, flow.Thens = x.ID, []action{{Kind: "screen", Text: "x", Minutes: 5}}
		switch flow.When.Kind {
		case "arrival":
			if status, _ := call(admin, "POST", "/api/automations", flow); status != 400 {
				t.Error("a way home without a child was saved")
			}
			flow.When.Child, flow.When.Subjects, flow.When.Cameras = bin, []int64{ids["Cô Mẫu"]}, []string{"cam"}
			flow.When.From, flow.When.To, flow.When.Days = "00:00", "23:59", nil
		case "recognised":
			flow.When.Subjects = []int64{bin}
		}
		for i := range flow.Ifs {
			switch flow.Ifs[i].Kind {
			case "who":
				flow.Ifs[i].Subjects = []int64{bin}
			case "hours": // not now
				flow.Ifs[i].From, flow.Ifs[i].To = now.Add(2*time.Hour).Format("15:04"), now.Add(3*time.Hour).Format("15:04")
			}
		}
		if status, body := call(admin, "POST", "/api/automations", flow); status != 200 {
			t.Error(x.ID, status, body)
		}
		saved++
	}
	if saved != 5 {
		t.Errorf("%d flows about a child", saved)
	}
	for _, x := range list().Automations {
		if !strings.Contains(x.Problem, "khuôn mặt") {
			t.Errorf("%s doesn't say that the face is missing: %q", x.Name, x.Problem)
		}
	}
	// ran gives the flows that ran since the last time.
	ran := func() string {
		t.Helper()
		time.Sleep(300 * time.Millisecond)
		var all string
		a.store.db.QueryRow(`SELECT COALESCE(string_agg(x.name || ': ' || r.about, ' | ' ORDER BY x.name), '') FROM automation_runs r JOIN automations x ON x.id = r.automation_id`).Scan(&all)
		a.store.db.Exec(`DELETE FROM automation_runs`)
		return all
	}
	who := condition{Kind: "who", Subjects: []int64{bin}, Minutes: 60, Not: true}
	if yes, err := a.whoHolds(who, now, ""); yes || err != nil {
		t.Error("a child nobody can recognise counts as missing:", err)
	}
	for id, numbers := range map[int64]string{bin: `[1,0,0]`, ids["Cô Mẫu"]: `[0,1,0]`} {
		if _, err := a.store.db.Exec(`INSERT INTO subject_faces (subject_id, numbers_enc, at) VALUES ($1, $2, 0)`, id, a.store.seal([]byte(numbers))); err != nil {
			t.Fatal(err)
		}
	}
	a.store.db.Exec(`UPDATE subjects SET face_agreed_at = 1`)
	for _, x := range list().Automations {
		if x.Problem != "" {
			t.Errorf("%s: %s", x.Name, x.Problem)
		}
	}
	if yes, err := a.whoHolds(who, now, ""); !yes || err != nil {
		t.Error("not seen, and that was not told:", err)
	}
	if got := ran(); got != "" {
		t.Error("a child who isn't there brought alerts:", got)
	}

	see := func(camera string, numbers ...[]float64) {
		t.Helper()
		scene = sceneSeen{}
		for i, n := range numbers {
			x, look := float64(10+i*200), []float32{0, 0, 0}
			look[i] = 1
			scene.People = append(scene.People, personSeen{X: x, Y: 10, Width: 80, Height: 200, Look: look})
			scene.Faces = append(scene.Faces, face{X: x + 10, Y: 12, Width: 62, Height: 70, Numbers: n})
		}
		id, err := a.store.addEvent(camera, "person", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		a.seekPeople(t.Context(), event{ID: id, CameraID: camera, Kind: "person", At: time.Now().Unix()}, f.snapshot)
	}
	child, teacher, other := []float64{1, 0, 0}, []float64{0, 1, 0}, []float64{0, 0, 1}
	see("cam", child, teacher)
	if got := ran(); !strings.Contains(got, "child-home: Bin đã về, cùng Cô Mẫu: ") || strings.Contains(got, "child-stranger") || strings.Contains(got, "child-bedtime") || strings.Contains(got, "child-unseen") {
		t.Error("home with the teacher:", got)
	}
	see("phong", other)
	if got := ran(); got != "" {
		t.Error("a stranger at another camera is with the child:", got)
	}
	a.store.db.Exec(`DELETE FROM people`)
	see("cam", child, other)
	if got := ran(); !strings.Contains(got, "child-home: Bin đã về cùng người app chưa nhận ra: ") || !strings.Contains(got, "child-stranger") {
		t.Error("home with a stranger:", got)
	}

	// The end of the hours: the same words as with An toàn cho bé, and never calm when nobody could look.
	flow := func() automation {
		for _, x := range list().Automations {
			if x.Name == "child-home" {
				return x
			}
		}
		t.Fatal("no way home")
		return automation{}
	}()
	late := func() string {
		a.endArrival(flow, now.AddDate(0, 0, 1))
		return ran()
	}
	if got := late(); !strings.Contains(got, "app không theo dõi được đủ khung giờ") {
		t.Error("nobody looked:", got)
	}
	a.store.putPeopleSetup(peopleSetup{On: false})
	if got := late(); !strings.Contains(got, "tự nhận ra người đang tắt") {
		t.Error("switched off:", got)
	}
	if sees, err := a.sharesArrival(flow, scope{ids: map[string]bool{"phong": true}}); sees || err != nil {
		t.Error("somebody who can't see the camera learns of the child", err)
	}
	if sees, err := a.sharesArrival(flow, scope{ids: map[string]bool{"cam": true}}); !sees || err != nil {
		t.Error("somebody who sees the camera learns nothing", err)
	}
}
