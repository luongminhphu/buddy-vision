package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	aioption "github.com/anthropics/anthropic-sdk-go/v2/option"
)

func greyPicture(shade uint8) []byte {
	img := image.NewGray(image.Rect(0, 0, 320, 180))
	for i := range img.Pix {
		img.Pix[i] = 90
	}
	for y := 100; y < 160; y++ {
		for x := 100; x < 130; x++ {
			img.SetGray(x, y, color.Gray{Y: shade})
		}
	}
	var out bytes.Buffer
	jpeg.Encode(&out, img, nil)
	return out.Bytes()
}

// childHome has two cameras that report nothing by themselves, and an AI that says what the test wants.
type childHome struct {
	*app
	ai struct {
		sync.Mutex
		answers []string // the last one repeats; "" fails
		asked   []string
	}
}

func (h *childHome) says(answers ...string) {
	h.ai.Lock()
	h.ai.answers = answers
	h.ai.Unlock()
}

func newChildHome(t *testing.T) (*childHome, *fakeCamera) {
	h, f := &childHome{app: testApp(t)}, newFakeCamera(t, "Generic")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		h.ai.Lock()
		defer h.ai.Unlock()
		h.ai.asked = append(h.ai.asked, string(body))
		got := h.ai.answers[0]
		if len(h.ai.answers) > 1 {
			h.ai.answers = h.ai.answers[1:]
		}
		if got == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		text, _ := json.Marshal(got)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"m","type":"message","role":"assistant","model":"x","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1},"content":[{"type":"text","text":%s}]}`, text)
	}))
	t.Cleanup(server.Close)
	f.snapshot = greyPicture(200)
	h.asker.Store(&asker{anthropic.NewClient(aioption.WithBaseURL(server.URL), aioption.WithAPIKey("k"), aioption.WithMaxRetries(0)), "m"})
	allowAI(t, h.app)
	c := f.camera()
	h.store.saveCamera(c)
	c.ID, c.Name, c.URL = "room", "Phòng khách", c.URL+"?room" // each address only once
	h.store.saveCamera(c)
	gaps := childGap
	childGap.inside, childGap.avoid, childGap.quiet, childGap.doubt = 0, 0, 0, 0
	t.Cleanup(func() { childGap = gaps })
	return h, f
}

func (h *childHome) child(t *testing.T, c child) child {
	t.Helper()
	c.Name, c.Note, c.Enabled = "Bi", "3 tuổi, cao ngang bàn ăn", true
	if err := h.store.saveChild(c, "Lan", time.Now()); err != nil {
		t.Fatal(err)
	}
	list, err := h.store.children()
	if err != nil {
		t.Fatal(err)
	}
	return list[0]
}

func (h *childHome) standing(t *testing.T) (texts []string) {
	t.Helper()
	list, err := h.store.alerts()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range list {
		if x.EndedAt == 0 {
			texts = append(texts, x.Text)
		}
	}
	return texts
}

// look is one look at a camera, as after a detection.
func (h *childHome) look(t *testing.T, cameraID string) bool {
	t.Helper()
	kids, err := h.store.childrenAt(cameraID)
	if err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	clear(h.shots)
	h.mu.Unlock()
	return h.lookForChildren(t.Context(), &childCamera{}, cameraID, kids, true)
}

const (
	alone     = `{"children":[{"child":1,"sure":true,"company":"alone","adult":-1}]}`
	maybe     = `{"children":[{"child":1,"sure":false,"company":"alone","adult":-1}]}`
	heldBy    = `{"children":[{"child":1,"sure":true,"company":"held","adult":%d}]}`
	nearTo    = `{"children":[{"child":1,"sure":true,"company":"near","adult":%d}]}`
	nobody    = `{"children":[]}`
	nonsense  = `{"children":[{"child":7,"sure":true,"company":"alone","adult":-1}]}`
	twoAtOnce = `{"children":[{"child":1,"sure":true,"company":"alone","adult":-1},{"child":1,"sure":true,"company":"alone","adult":-1}]}`
)

func TestChildAlerts(t *testing.T) {
	h, _ := newChildHome(t)
	c := h.child(t, child{Cameras: map[string]string{"cam": roleAvoid, "room": roleInside}})

	step := func(camera, says string, want ...string) {
		t.Helper()
		h.says(says)
		h.look(t, camera)
		if got := h.standing(t); !slices.Equal(got, want) {
			t.Errorf("%s says %s: standing %q, want %q", camera, says, got, want)
		}
	}
	away := "Bi đang ở khu vực cần tránh: Cổng"
	step("room", alone)
	step("cam", nobody)
	step("cam", nonsense)
	step("cam", maybe, "Một bé có thể là Bi đang ở khu vực cần tránh: Cổng")
	step("room", alone)
	step("cam", alone, away)
	step("cam", twoAtOnce, away) // rings once
	step("room", maybe, away)    // a doubt takes nothing back
	step("room", alone)
	step("cam", alone, away) // and rings again the next time

	// Without a picture of anyone today, a grown-up nearby is not called a stranger, but one who carries the child is told.
	step("room", fmt.Sprintf(nearTo, 0))
	carried := "Có người chưa nhận ra đang bế hoặc dắt Bi ở Phòng khách"
	step("room", fmt.Sprintf(heldBy, 0), carried)
	step("room", fmt.Sprintf(heldBy, -1), carried)

	// A person says who it is; from then on that grown-up may take the child anywhere.
	mother, err := h.store.saveSubject(subject{Kind: "person", Name: "Mẹ"})
	if err != nil {
		t.Fatal(err)
	}
	seen, err := h.store.sightings(c.ID, time.Now().Add(-time.Hour), scope{all: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.addSample(seen[0], mother, time.Now()); err != nil {
		t.Fatal(err)
	}
	step("room", fmt.Sprintf(heldBy, 1))
	step("cam", fmt.Sprintf(heldBy, 1))
	step("room", fmt.Sprintf(nearTo, 0), "Có người chưa nhận ra ở cạnh Bi tại Phòng khách")
	step("cam", fmt.Sprintf(heldBy, 0), "Có người chưa nhận ra đang bế hoặc dắt Bi ở Cổng", "Có người chưa nhận ra ở cạnh Bi tại Phòng khách")

	last := h.ai.asked[len(h.ai.asked)-1]
	if !strings.Contains(last, "adult 1 today") || !strings.Contains(last, "ngang bàn ăn") || strings.Contains(last, "Mẹ") || strings.Contains(last, `Bi\"`) {
		t.Error("the question lacks the references, or gives a name away")
	}
}

func TestDoubtAboutWhoHoldsTheChild(t *testing.T) {
	h, _ := newChildHome(t)
	h.child(t, child{Cameras: map[string]string{"room": roleInside}})
	h.says(fmt.Sprintf(heldBy, -1), alone)
	h.look(t, "room")
	if got := h.standing(t); len(got) != 0 {
		t.Errorf("a doubt that a second look settled was told: %q", got)
	}
	h.says(fmt.Sprintf(heldBy, -1))
	h.look(t, "room")
	if got := h.standing(t); len(got) != 1 || !strings.Contains(got[0], "không nhìn rõ là ai") {
		t.Errorf("a doubt that stayed: %q", got)
	}
}

func TestChildBedtime(t *testing.T) {
	c := child{Name: "Bi", Cameras: map[string]string{"bed": roleBedroom, "room": roleInside}, SleepFrom: "21:00", SleepTo: "06:00"}
	night, day := time.Date(2026, 12, 27, 23, 0, 0, 0, time.Local), time.Date(2026, 12, 27, 12, 0, 0, 0, time.Local)
	for _, x := range []struct {
		camera, with string
		at           time.Time
		want         string
	}{{"room", "", night, childBedtime}, {"room", "", day, ""}, {"bed", "", night, ""}, {"room", "known", night, ""}, {"room", "unclear", night, childBedtime}, {"bed", "stranger", night, childStranger}} {
		if got := c.worry(sighting{CameraID: x.camera, With: x.with, Sure: true}, x.at); got != x.want {
			t.Errorf("%+v: got %q", x, got)
		}
	}
}

func TestChildNotSeen(t *testing.T) {
	h, _ := newChildHome(t)
	now := time.Now()
	hours := func(d time.Duration) string { return now.Add(d).Format("15:04") }
	c := h.child(t, child{Cameras: map[string]string{"cam": roleAvoid, "room": roleInside}, UnseenMinutes: 30, SeenFrom: hours(-3 * time.Hour), SeenTo: hours(3 * time.Hour)})
	h.missChildren(now.Add(29 * time.Minute))
	if got := h.standing(t); len(got) != 0 {
		t.Errorf("told before the time was over: %q", got)
	}
	h.missChildren(now.Add(31 * time.Minute))
	h.missChildren(now.Add(40 * time.Minute))
	if got := h.standing(t); len(got) != 1 || got[0] != "Đã 31 phút không camera nào thấy Bi" {
		t.Fatalf("got %q", got)
	}
	if _, err := h.store.addSighting(sighting{childID: c.ID, CameraID: "room", Sure: true}, nil, now.Add(50*time.Minute)); err != nil {
		t.Fatal(err)
	}
	h.judgeSighting(c, sighting{childID: c.ID, CameraID: "room", Sure: true}, now.Add(50*time.Minute))
	if got := h.standing(t); len(got) != 0 {
		t.Errorf("seen again, and still told: %q", got)
	}
	h.missChildren(now.Add(70 * time.Minute))
	h.missChildren(now.Add(4 * time.Hour)) // outside the hours
	if got := h.standing(t); len(got) != 0 {
		t.Errorf("told too early or outside the hours: %q", got)
	}
	h.missChildren(now.Add(85 * time.Minute))
	if got := h.standing(t); len(got) != 1 {
		t.Errorf("missing a second time: %q", got)
	}
}

func TestSeekChildren(t *testing.T) {
	h, _ := newChildHome(t)
	h.says(nobody)                               // while a child is in view it would look on
	h.seekChildren(t.Context(), "cam", "motion") // nobody to look for
	if len(h.ai.asked) != 0 {
		t.Fatal("asked about a camera without children")
	}
	h.child(t, child{Cameras: map[string]string{"cam": roleInside}})
	h.seekChildren(t.Context(), "cam", "vehicle")
	h.seekChildren(t.Context(), "cam", "motion") // ends by itself: the scene stays as it was
	if n := len(h.ai.asked); n < 1 || n > 4 {
		t.Errorf("asked %d times", n)
	}
	if h.children.cameras["cam"].running {
		t.Error("still looking")
	}
}

func TestLooksOfADay(t *testing.T) {
	st := testStore(t)
	now := time.Now()
	for i, want := range []bool{true, true, false} {
		if ok, err := st.claimChildLook(now, 2); ok != want || err != nil {
			t.Errorf("look %d: %v %v", i, ok, err)
		}
	}
	if ok, _ := st.claimChildLook(now, 3); !ok {
		t.Error("an off-limits area has no looks left")
	}
	if ok, _ := st.claimChildLook(now.AddDate(0, 0, 1), 2); !ok {
		t.Error("a new day begins without looks")
	}
}

func TestSameScene(t *testing.T) {
	if !sameScene(sceneOf(greyPicture(200)), sceneOf(greyPicture(200))) {
		t.Error("the same picture counts as a change")
	}
	if sameScene(sceneOf(greyPicture(90)), sceneOf(greyPicture(200))) || sameScene(nil, sceneOf(greyPicture(90))) || sameScene(sceneOf([]byte("x")), sceneOf([]byte("x"))) {
		t.Error("a change goes unnoticed")
	}
}

func TestChildrenPage(t *testing.T) {
	h, _ := newChildHome(t)
	token := func(name string, r role) string {
		h.store.putUser("google", name+"@example.com", r)
		u, err := h.store.signIn("google", name+"@example.com", name, name)
		if err != nil {
			t.Fatal(err)
		}
		token, _ := h.store.createSession(u.ID)
		return token
	}
	boss, guest := token("boss", admin), token("guest", viewer)
	routes := h.routes()
	call := func(token, method, path, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	body := `{"name":"Bi","note":"3 tuổi","enabled":true,"cameras":{"cam":"avoid","room":"inside"}%s}`
	if code, _ := call(guest, "POST", "/api/children", fmt.Sprintf(body, "")); code != http.StatusForbidden {
		t.Errorf("a viewer set it up: %d", code)
	}
	if code, text := call(boss, "POST", "/api/children", fmt.Sprintf(body, "")); code != http.StatusBadRequest || !strings.Contains(text, "đồng ý") {
		t.Errorf("turned on without a yes to the pictures: %d %s", code, text)
	}
	if code, text := call(boss, "POST", "/api/children", fmt.Sprintf(body, `,"agreed":true`)); code != http.StatusForbidden || !strings.Contains(text, "ai_consent") {
		t.Errorf("turned on without the general consent: %d %s", code, text)
	}
	call(boss, "PUT", "/api/ai-consent", `{"allowed":true}`)
	if code, text := call(boss, "POST", "/api/children", fmt.Sprintf(body, `,"agreed":true`)); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, text)
	}
	h.says(alone)
	h.look(t, "cam")

	type page struct {
		Children []struct {
			ID   int64
			Last *sighting
			Path []sighting
		}
	}
	read := func(token string) (p page) {
		_, text := call(token, "GET", "/api/children", "")
		json.Unmarshal([]byte(text), &p)
		return p
	}
	p := read(guest)
	if len(p.Children) != 1 || p.Children[0].Last == nil || p.Children[0].Last.CameraName != "Cổng" || len(p.Children[0].Path) != 1 {
		t.Fatalf("the page is %+v", p)
	}
	at := fmt.Sprintf("/api/sightings/%d", p.Children[0].Last.ID)
	if code, _ := call(guest, "GET", at+"/picture", ""); code != http.StatusOK {
		t.Errorf("no picture: %d", code)
	}
	if code, _ := call(guest, "POST", at, `{"what":"mistake"}`); code != http.StatusForbidden {
		t.Errorf("a viewer changed a sighting: %d", code)
	}

	// Someone who may only see the living room learns nothing about the gate.
	users, _ := h.store.users()
	i := slices.IndexFunc(users, func(u user) bool { return u.Principal == "guest@example.com" })
	if code, text := call(boss, "PUT", fmt.Sprintf("/api/users/%d/access", users[i].ID), `{"limited":true,"places":[],"cameras":["room"]}`); code >= 300 {
		t.Fatalf("%d %s", code, text)
	}
	if p := read(guest); len(p.Children) != 1 || p.Children[0].Last != nil {
		t.Errorf("a limited person sees %+v", p)
	}
	if code, _ := call(guest, "GET", at+"/picture", ""); code != http.StatusNotFound {
		t.Errorf("a limited person got the picture: %d", code)
	}
	if _, text := call(guest, "GET", "/api/alerts", ""); strings.Contains(text, "Bi") {
		t.Errorf("a limited person got the alert: %s", text)
	}

	if code, _ := call(boss, "POST", at, `{"what":"mistake"}`); code != http.StatusNoContent || len(h.standing(t)) != 0 || read(boss).Children[0].Last != nil {
		t.Errorf("a mistake stays: %d %q", code, h.standing(t))
	}
	if code, _ := call(boss, "DELETE", fmt.Sprintf("/api/children/%d", p.Children[0].ID), ""); code != http.StatusNoContent || len(read(boss).Children) != 0 {
		t.Errorf("not removed: %d", code)
	}
}

func TestSilentAIIsTold(t *testing.T) {
	h, _ := newChildHome(t)
	h.child(t, child{Cameras: map[string]string{"room": roleInside}})
	h.says("")
	for range childFailures {
		if h.look(t, "room") {
			t.Error("a failure counts as a sighting")
		}
	}
	if h.children.failed != childFailures {
		t.Errorf("failed = %d", h.children.failed)
	}
	h.says(nobody)
	h.look(t, "room")
	if h.children.failed != 0 {
		t.Error("the AI answers again, but the trouble stays")
	}
}
