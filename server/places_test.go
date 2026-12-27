package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Someone limited to one floor and one extra camera must find no trace of the others on any route.
func TestLimitedPersonSeesOnlyTheirCameras(t *testing.T) {
	a := testApp(t)
	p := newPhone(t, a)
	token := func(name string, r role) string {
		a.store.putUser("google", name, r)
		u, _ := a.store.signIn("google", name, name, name)
		s, _ := a.store.createSession(u.ID)
		return s
	}
	boss, guest := token("boss@x.vn", admin), token("guest@x.vn", operator)
	place := func(parent int64, kind, name string) int64 {
		t.Helper()
		status, body := p.api("POST", "/api/places", boss, map[string]any{"parentId": parent, "kind": kind, "name": name})
		var got struct{ ID int64 }
		json.Unmarshal([]byte(body), &got)
		if status != 200 {
			t.Fatalf("place %s: %d %s", name, status, body)
		}
		return got.ID
	}
	site := place(0, "site", "Nhà Bè")
	house := place(site, "building", "Nhà chính")
	floor := place(house, "floor", "Tầng 1")
	room := place(floor, "room", "Bếp")
	other := place(house, "floor", "Tầng 2")
	for _, bad := range []map[string]any{{"parentId": room, "kind": "floor", "name": "x"}, {"parentId": 99, "kind": "room", "name": "x"}, {"kind": "planet", "name": "x"}} {
		if status, _ := p.api("POST", "/api/places", boss, bad); status != 400 {
			t.Errorf("accepted %v", bad)
		}
	}
	if status, _ := p.api("PUT", fmt.Sprintf("/api/places/%d", floor), boss, map[string]any{"kind": "room", "name": "x"}); status != 400 {
		t.Error("a floor with a room inside became a room")
	}

	for id, where := range map[string]int64{"kitchen": room, "bedroom": other, "gate": 0, "yard": site} {
		a.store.saveCamera(camera{ID: id, Name: "cam-" + id, URL: "http://" + id + "/", Username: "u"})
		if status, body := p.api("PUT", "/api/cameras/"+id+"/place", boss, map[string]any{"placeId": where}); status != 204 {
			t.Fatalf("place of %s: %d %s", id, status, body)
		}
		event, _ := a.store.addEvent(id, "person", time.Now())
		a.store.addEventPicture(event, []byte("\xff\xd8\xff"))
		a.store.addQuestion(question{Text: "about-" + id, CameraID: id})
		a.store.saveWatch(watch{Kind: "person", Name: "watch-" + id, CameraID: id, Enabled: true})
		a.onEvent(context.Background(), id, "person", time.Now(), false)
	}
	a.store.addQuestion(question{Text: "about-everything"})
	a.store.saveWatch(watch{Kind: "route", Name: "walk-bedroom", FromCameraID: "bedroom", CameraID: "kitchen", Minutes: 5, Enabled: true})
	raw, _ := json.Marshal(houseMap{Pins: []pin{{CameraID: "bedroom", View: 90, Range: 5}, {CameraID: "kitchen", View: 90, Range: 5}}})
	a.store.saveHouseMap(raw)

	if status, _ := p.api("PUT", "/api/users/2/access", guest, access{}); status != 403 {
		t.Error("an operator changed access")
	}
	if _, body := p.api("GET", "/api/cameras", guest, nil); !strings.Contains(body, "bedroom") {
		t.Error("someone without a limit does not see every camera")
	}
	if status, body := p.api("PUT", "/api/users/2/access", boss, access{Limited: true, Places: []int64{floor}, Cameras: []string{"gate"}}); status != 204 {
		t.Fatalf("access: %d %s", status, body)
	}

	events, _ := a.store.events(eventFilter{before: 1 << 60, until: 1 << 60, scope: scope{all: true}})
	alerts, _ := a.store.alerts()
	for _, path := range []string{"/api/cameras", "/api/events", "/api/map", "/api/questions", "/api/watches", "/api/alerts", "/api/places"} {
		_, body := p.api("GET", path, guest, nil)
		if strings.Contains(body, "bedroom") || strings.Contains(body, "yard") || strings.Contains(body, "everything") || strings.Contains(body, "Tầng 2") {
			t.Errorf("%s shows too much: %s", path, body)
		}
		if !strings.Contains(body, "kitchen") && !strings.Contains(body, "Bếp") {
			t.Errorf("%s shows too little: %s", path, body)
		}
	}
	if _, body := p.api("GET", "/api/cameras", guest, nil); !strings.Contains(body, "cam-gate") {
		t.Error("the camera given by itself is missing")
	}
	subject, _ := a.store.saveSubject(subject{Kind: "person", Name: "Ba"})
	for _, e := range events {
		want := 404
		if e.CameraID == "kitchen" || e.CameraID == "gate" {
			want = 200
		}
		if status, _ := p.api("GET", fmt.Sprintf("/api/events/%d/picture", e.ID), guest, nil); status != want {
			t.Errorf("picture from %s: %d", e.CameraID, status)
		}
		if status, _ := p.api("PUT", fmt.Sprintf("/api/events/%d/labels/%d", e.ID, subject), guest, nil); (status == 404) != (want == 404) {
			t.Errorf("label on %s: %d", e.CameraID, status)
		}
	}
	for _, x := range alerts {
		if status, _ := p.api("POST", fmt.Sprintf("/api/alerts/%d/take", x.ID), guest, nil); (status == 404) != (x.CameraID == "bedroom" || x.CameraID == "yard") {
			t.Errorf("alert from %s: %d", x.CameraID, status)
		}
	}
	for _, route := range [][2]string{{"GET", ""}, {"GET", "/snapshot"}, {"POST", "/live"}, {"POST", "/warm"}, {"POST", "/move"}, {"GET", "/presets"}, {"GET", "/options"}} {
		if status, _ := p.api(route[0], "/api/cameras/bedroom"+route[1], guest, map[string]any{}); status != 404 {
			t.Errorf("%s %s of a hidden camera: %d", route[0], route[1], status)
		}
	}

	u, _ := a.store.userByID(2)
	sees, _ := a.store.scopeOf(u)
	lost := news{true, []camera{{ID: "bedroom", Name: "Ngủ"}, {ID: "gate", Name: "Cổng"}}}
	if m := lost.text(sees); m.title != "Cổng mất kết nối" || m.camera != "gate" || strings.Contains(m.body, "Ngủ") {
		t.Errorf("push tells too much: %s, %s", m.title, m.body)
	}
	if m := about("x", "y", "gate", "bedroom")(sees); m.title != "" {
		t.Error("push about a walk that starts at a hidden camera")
	}

	// Removing a floor hands its room and cameras to the building, which this person has no access to.
	if status, _ := p.api("DELETE", fmt.Sprintf("/api/places/%d", floor), boss, nil); status != 204 {
		t.Fatal("floor not removed")
	}
	if _, body := p.api("GET", "/api/cameras", guest, nil); strings.Contains(body, "kitchen") {
		t.Error("access outlived its floor")
	}
	if _, body := p.api("GET", "/api/cameras", boss, nil); !strings.Contains(body, fmt.Sprintf(`"placeId":%d`, room)) {
		t.Errorf("room lost its camera: %s", body)
	}
}

func TestLabels(t *testing.T) {
	a := testApp(t)
	a.store.saveCamera(camera{ID: "gate", Name: "Cổng", URL: "http://x/", Username: "u"})
	now := time.Now()
	id, _ := a.store.addEvent("gate", "vehicle", now)
	a.store.addEventPicture(id, []byte("car"))
	car, _ := a.store.saveSubject(subject{Kind: "vehicle", Name: "Xe nhà", Auto: true})
	e, _ := a.store.event(id)
	list := func() []label {
		got, err := a.store.events(eventFilter{before: 1 << 60, until: 1 << 60, scope: scope{all: true}, subject: car})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 {
			return nil
		}
		return got[0].Labels
	}
	a.store.addLabel(e, car, true)
	if got := list(); len(got) != 1 || !got[0].Guess {
		t.Fatalf("guess: %+v", got)
	}
	if c, _ := a.store.candidates(labelKinds("vehicle"), now); len(c) != 0 {
		t.Error("a guess became a sample")
	}
	a.store.addLabel(e, car, false)
	a.store.addLabel(e, car, true) // a late guess must not undo what a person said
	if got := list(); len(got) != 1 || got[0].Guess {
		t.Fatalf("confirmed: %+v", got)
	}
	if c, _ := a.store.candidates(labelKinds("vehicle"), now); len(c) != 1 || string(c[0].picture) != "car" {
		t.Errorf("sample missing: %+v", c)
	}
	if c, _ := a.store.candidates(labelKinds("person"), now); len(c) != 0 {
		t.Error("a car offered as a person")
	}
	a.store.removeLabel(id, car)
	if s, _ := a.store.subjects(scope{all: true}); len(list()) != 0 || s[0].Samples != 0 {
		t.Error("wrong label left its sample behind")
	}
	person, _ := a.store.saveSubject(subject{Kind: "person", Name: "Ba", Auto: true})
	old, _ := a.store.addEvent("gate", "person", now.Add(-24*time.Hour))
	a.store.addEventPicture(old, []byte("ba"))
	e, _ = a.store.event(old)
	a.store.addLabel(e, person, false)
	if c, _ := a.store.candidates(labelKinds("person"), now); len(c) != 0 {
		t.Error("yesterday's clothes used to name a person")
	}
}

func TestMovingManyCamerasTellsWhoSeesThem(t *testing.T) {
	a := testApp(t)
	for _, id := range []string{"c1", "c2", "c3"} {
		a.store.saveCamera(camera{ID: id, Name: "cam-" + id, URL: "http://" + id + "/", Username: "u"})
	}
	house, _ := a.store.savePlace(place{Kind: "building", Name: "Nhà"})
	room, _ := a.store.savePlace(place{ParentID: house, Kind: "room", Name: "Bếp"})
	other, _ := a.store.savePlace(place{Kind: "building", Name: "Kho"})
	a.store.setPlace("c3", room)
	a.store.putUser("google", "boss@x.vn", admin)
	a.store.putUser("google", "guest@x.vn", viewer)
	token := map[string]string{}
	for _, name := range []string{"boss", "guest"} {
		u, _ := a.store.signIn("google", name+"@x.vn", name+"@x.vn", name)
		token[name], _ = a.store.createSession(u.ID)
		if name == "guest" {
			a.store.setAccess(u.ID, access{Limited: true, Places: []int64{house}, Cameras: []string{"c2"}})
		}
	}
	p := newPhone(t, a)
	put := func(who string, confirmed bool, cameras map[string]int64) (int, string) {
		return p.api("PUT", "/api/cameras/places", token[who], map[string]any{"cameras": cameras, "confirmed": confirmed})
	}
	if status, _ := put("guest", true, map[string]int64{"c1": other}); status != 403 {
		t.Errorf("a viewer moved cameras: %d", status)
	}
	for _, bad := range []map[string]int64{{"c1": other, "nope": other}, {"c1": other, "c2": 999}} {
		if status, _ := put("boss", true, bad); status != 404 {
			t.Errorf("accepted %v: %d", bad, status)
		}
	}
	// c1 comes into the house, c2 was given by itself, c3 leaves the house.
	mixed := map[string]int64{"c1": room, "c2": house, "c3": other}
	status, body := put("boss", false, mixed)
	if status != 409 || !strings.Contains(body, `"access"`) || !strings.Contains(body, "Sẽ xem được thêm: guest (cam-c1). Sẽ không còn xem được: guest (cam-c3).") {
		t.Errorf("not told who sees what: %d %s", status, body)
	}
	if c, _ := a.store.camera("c1"); c.PlaceID != 0 {
		t.Error("moved before it was confirmed")
	}
	if status, _ := put("boss", true, mixed); status != 204 {
		t.Errorf("confirmed: %d", status)
	}
	_, seen := p.api("GET", "/api/cameras", token["guest"], nil)
	if !strings.Contains(seen, "cam-c1") || !strings.Contains(seen, "cam-c2") || strings.Contains(seen, "cam-c3") {
		t.Errorf("the guest sees %s", seen)
	}
	if status, _ := put("boss", false, map[string]int64{"c1": house}); status != 204 {
		t.Errorf("asked although nobody's view changes: %d", status)
	}
}
