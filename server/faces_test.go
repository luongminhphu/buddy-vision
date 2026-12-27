package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

func TestWhose(t *testing.T) {
	lan, mai := named{ID: 1, Name: "Lan"}, named{ID: 2, Name: "Mai"}
	known := []knownFace{{lan, []float64{1, 0, 0}, taken}, {mai, []float64{0, 1, 0}, taken}, {mai, []float64{0, .8, .6}, taken}}
	for _, x := range []struct {
		numbers []float64
		want    string
	}{{[]float64{.9, .1, .4}, "Lan"}, {[]float64{0, .6, .8}, "Mai"}, {[]float64{.3, .3, .1}, ""}, {[]float64{.7, .68, 0}, ""}, {nil, ""}} {
		got := ""
		if c := whose(face{Numbers: x.numbers}, known); c != nil {
			got = c.Name
		}
		if got != x.want {
			t.Errorf("%v is %q, want %q", x.numbers, got, x.want)
		}
	}
}

func TestFaces(t *testing.T) {
	a, f, call := flowHouse(t)
	var standing []face // before the camera
	a.openFaces = func(context.Context) (func([]byte) ([]face, error), func(), error) {
		return func(picture []byte) (list []face, err error) {
			if bytes.Equal(picture, f.snapshot) {
				return standing, nil
			}
			return list, json.Unmarshal(picture, &list) // the pictures sent in are lists of faces
		}, func() {}, nil
	}
	draw := func(faces ...face) []face { return faces }
	front := func(numbers ...float64) face { return face{Width: 200, Height: 240, Numbers: numbers} }
	var c, other customer
	for _, x := range []struct {
		name string
		into *customer
	}{{"Chị Lan", &c}, {"Anh Nam", &other}} {
		_, body := call(operator, "POST", "/api/customers", map[string]any{"name": x.name, "note": "trà", "agreed": true})
		json.Unmarshal([]byte(body), x.into)
	}
	path := fmt.Sprintf("/api/customers/%d/faces", c.ID)
	if status, body := call(operator, "POST", path, draw(front(1, 0))); status != 400 || !strings.Contains(body, "đồng ý riêng") {
		t.Fatal("a face was kept without a word of its own:", status, body)
	}
	if status, _ := call(viewer, "POST", path+"?agreed=1", draw(front(1, 0))); status != 403 {
		t.Error("a viewer added a face:", status)
	}
	small, side := front(1, 0), front(1, 0)
	small.Width, side.Turned = 40, .9
	for want, faces := range map[string][]face{"Chưa thấy khuôn mặt": {}, "nhiều người": draw(front(1, 0), front(0, 1)), "đứng gần": draw(small), "nhìn thẳng": draw(side)} {
		if status, body := call(operator, "POST", path+"?agreed=1", faces); status != 400 || !strings.Contains(body, want) {
			t.Error(want, status, body)
		}
	}
	if status, body := call(operator, "POST", path+"?agreed=1", draw(front(1, 0))); status != 200 || !strings.Contains(body, `"faces":1`) {
		t.Fatal(status, body)
	}
	if status, body := call(operator, "POST", path, draw(front(0, 1))); status != 400 || !strings.Contains(body, "không giống ảnh đã đăng ký") {
		t.Error("somebody else's face was added:", status, body)
	}
	if status, body := call(operator, "POST", fmt.Sprintf("/api/customers/%d/faces?agreed=1", other.ID), draw(front(1, 0))); status != 409 || !strings.Contains(body, "Chị Lan") {
		t.Error("one face for two customers:", status, body)
	}
	for range 7 {
		call(operator, "POST", path, draw(front(1, 0)))
	}
	if known, err := a.store.knownFaces(regulars); err != nil || len(known) != facesKept {
		t.Error(len(known), err)
	}
	var sealed []byte
	a.store.db.QueryRow(`SELECT numbers_enc FROM customer_faces LIMIT 1`).Scan(&sealed)
	if bytes.Contains(sealed, []byte("[1,0]")) {
		t.Error("the numbers are readable in the database")
	}

	f.snapshot, standing = greyPicture(200), draw(front(1, 0))
	list, _ := a.store.cameras()
	var gate, room string
	for _, c := range list {
		if c.ID == "phong" {
			room = c.ID
		} else {
			gate = c.ID
		}
	}
	a.seekRegulars(t.Context(), gate, "person")
	if ran(t, a) != 0 {
		t.Error("looked for faces though no flow asked for it")
	}
	flow := flowOf(trigger{Kind: "checkin", Cameras: []string{gate}}, nil, action{Kind: "screen", Text: "{name}: {note}", Minutes: 5})
	if status, body := call(admin, "POST", "/api/automations", flow); status != 200 {
		t.Fatal(status, body)
	}
	a.seekRegulars(t.Context(), room, "person")
	a.seekRegulars(t.Context(), gate, "vehicle")
	if ran(t, a) != 0 {
		t.Error("looked where nobody asked for it")
	}
	a.seekRegulars(t.Context(), gate, "person")
	if _, body := call(operator, "GET", "/api/counter", nil); strings.Count(body, `"text":"Chị Lan: trà","guess":true`) != 1 || !strings.Contains(body, `"faces":true`) || !strings.Contains(body, `"faces":5`) {
		t.Error(body)
	}
	a.greet(named{c.ID, c.Name, c.Note}, gate)
	if n := ran(t, a); n != 1 {
		t.Error("told again at once:", n)
	}

	if status, _ := call(operator, "DELETE", path, nil); status != 204 {
		t.Error(status)
	}
	if known, _ := a.store.knownFaces(regulars); len(known) != 0 {
		t.Error("a face is left")
	}
	if status, _ := call(operator, "POST", path, draw(front(1, 0))); status != 400 {
		t.Error("what was agreed to still holds after it was taken back")
	}
}

func TestFaceReader(t *testing.T) {
	if _, err := exec.LookPath(faceReader); err == nil {
		t.Skip("the real one is installed")
	}
	if _, _, err := openFaces(t.Context()); err == nil || !strings.Contains(err.Error(), "Cập nhật") {
		t.Error("nothing says what to do:", err)
	}
}
