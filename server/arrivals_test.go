package main

import (
	"encoding/json"
	"fmt"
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
