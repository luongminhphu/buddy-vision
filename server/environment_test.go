package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestGuessEnvironment(t *testing.T) {
	for name, want := range map[string]string{"Sân sau": outdoor, "SAN2": outdoor, "Cổng": outdoor, "Ban công tầng 2": outdoor, "Backyard": outdoor, "Phòng khách": indoor, "cam bep": indoor,
		"Phòng khách nhìn ra sân": "", "Camera 192.168.1.20": "", "DS-2CD2143": "", "Sáng": "", "Room": indoor} {
		if got := environmentOf(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	places := []place{{ID: 1, Kind: "building", Name: "Nhà chính"}, {ID: 2, ParentID: 1, Kind: "room", Name: "Ban công"}, {ID: 3, ParentID: 1, Kind: "room", Name: "Chỗ ba"}, {ID: 4, ParentID: 1, Kind: "open", Name: "Khu B"}}
	for id, want := range map[int64]string{0: "", 1: "", 2: outdoor, 3: indoor, 4: outdoor, 9: ""} {
		if got := guessEnvironment(camera{Name: "Cam", PlaceID: id}, places); got != want {
			t.Errorf("place %d: %q, want %q", id, got, want)
		}
	}
}

func TestIndoorCamerasHaveNoWeather(t *testing.T) {
	a := testApp(t)
	for id, name := range map[string]string{"c1": "Cam 1", "c2": "Cam 2", "c3": "Phòng khách"} {
		if err := a.store.saveCamera(camera{ID: id, Name: name, URL: "http://" + id + "/", Username: "u"}); err != nil {
			t.Fatal(err)
		}
	}
	token := func(name string, r role) string {
		a.store.putUser("google", name, r)
		u, _ := a.store.signIn("google", name, name, name)
		s, _ := a.store.createSession(u.ID)
		return s
	}
	p, boss, helper := newPhone(t, a), token("boss@x.vn", admin), token("op@x.vn", operator)
	put := func(who string, confirmed bool, cameras map[string]string) (int, string) {
		return p.api("PUT", "/api/cameras/environments", who, map[string]any{"cameras": cameras, "confirmed": confirmed})
	}
	kinds := func() string {
		_, body := p.api("GET", "/api/cameras", boss, nil)
		var list []camera
		json.Unmarshal([]byte(body), &list)
		out := []string{}
		for _, c := range list {
			out = append(out, c.ID+"="+c.Environment)
		}
		slices.Sort(out)
		return strings.Join(out, " ")
	}
	if got := kinds(); got != "c1= c2= c3=indoor" {
		t.Errorf("new cameras: %s", got)
	}
	a.store.saveCamera(camera{ID: "c1", Name: "Phòng ngủ", URL: "http://c1/", Username: "u"})
	if got := kinds(); got != "c1= c2= c3=indoor" {
		t.Errorf("a new name sorted a known camera: %s", got)
	}
	area := []sunArea{{Name: "Dây phơi", X: 0.1, Y: 0.1, W: 0.3, H: 0.2}}
	a.store.setSunAreas("c1", area)
	for _, w := range []watch{{Kind: "laundry", Name: "Dây phơi", CameraID: "c2", FromCameraID: "c1", Enabled: true}, {Kind: "person", Name: "Có người", CameraID: "c1", Enabled: true}} {
		if err := a.store.saveWatch(w); err != nil {
			t.Fatal(err)
		}
	}
	enabled := func() string {
		list, _ := a.store.watches()
		out := []string{}
		for _, w := range list {
			out = append(out, fmt.Sprint(w.Kind, "=", w.Enabled))
		}
		slices.Sort(out)
		return strings.Join(out, " ")
	}

	if status, _ := put(helper, true, map[string]string{"c1": indoor}); status != 403 {
		t.Errorf("an operator sorted cameras: %d", status)
	}
	if status, _ := put(boss, true, map[string]string{"c1": "moon"}); status != 400 {
		t.Errorf("unknown kind: %d", status)
	}
	if status, _ := put(boss, true, map[string]string{"c1": indoor, "nope": indoor}); status != 404 {
		t.Errorf("unknown camera: %d", status)
	}
	status, body := put(boss, false, map[string]string{"c1": indoor, "c2": outdoor})
	if status != 409 || !strings.Contains(body, `"stops"`) || !strings.Contains(body, "Lời nhắc mưa sẽ tắt: Dây phơi.") || !strings.Contains(body, "Phòng ngủ") {
		t.Errorf("not told what stops: %d %s", status, body)
	}
	if got := kinds() + " " + enabled(); got != "c1= c2= c3=indoor laundry=true person=true" {
		t.Errorf("changed before it was confirmed: %s", got)
	}
	if status, body := put(boss, true, map[string]string{"c1": indoor, "c2": outdoor}); status != 204 {
		t.Fatalf("confirmed: %d %s", status, body)
	}
	if got := kinds() + " " + enabled(); got != "c1=indoor c2=outdoor c3=indoor laundry=false person=true" {
		t.Errorf("after confirming: %s", got)
	}
	if list, _ := a.store.sunCameras(); len(list) != 0 {
		t.Errorf("still following the sun on %v", list)
	}

	rain := map[string]any{"kind": "laundry", "name": "x", "cameraId": "c2", "fromCameraId": "c1", "enabled": true}
	if status, body := p.api("POST", "/api/watches", boss, rain); status != 400 || !strings.Contains(body, "Phòng ngủ là camera trong nhà") {
		t.Errorf("a rain reminder on an indoor camera: %d %s", status, body)
	}
	if status, _ := p.api("PUT", "/api/cameras/c1/sun", boss, map[string]any{"areas": area}); status != 400 {
		t.Errorf("a sun area on an indoor camera: %d", status)
	}
	if status, _ := put(boss, false, map[string]string{"c1": outdoor}); status != 204 {
		t.Errorf("back outside: %d", status)
	}
	if list, _ := a.store.sunCameras(); len(list) != 1 {
		t.Error("the drawn areas were lost")
	}
}
