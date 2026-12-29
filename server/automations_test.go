package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	aioption "github.com/anthropics/anthropic-sdk-go/v2/option"
)

// flowHouse has a camera at the gate and one in a room, and somebody signed in for each role.
func flowHouse(t *testing.T) (*app, *fakeCamera, func(who role, method, path string, body any) (int, string)) {
	a, f := testApp(t), newFakeCamera(t, "Generic")
	gate, room := f.camera(), f.camera()
	room.ID, room.Name, room.URL = "phong", "Phòng", room.URL+"?2"
	for _, c := range []camera{gate, room} {
		if err := a.store.saveCamera(c); err != nil {
			t.Fatal(err)
		}
	}
	tokens := map[role]string{}
	for _, r := range []role{admin, operator, viewer} {
		a.store.putUser("google", string(r)+"@x.vn", r)
		u, err := a.store.signIn("google", string(r)+"@x.vn", string(r), string(r))
		if err != nil {
			t.Fatal(err)
		}
		tokens[r], _ = a.store.createSession(u.ID)
	}
	p := newPhone(t, a)
	return a, f, func(who role, method, path string, body any) (int, string) {
		return p.api(method, path, tokens[who], body)
	}
}

func flowOf(when trigger, ifs []condition, thens ...action) automation {
	return automation{Name: "Luồng", Enabled: true, When: when, Ifs: ifs, Thens: thens}
}

// ran counts the runs that were not tests, without waiting: automate returns when all is done.
func ran(t *testing.T, a *app) (n int) {
	t.Helper()
	if err := a.store.db.QueryRow(`SELECT count(*) FROM automation_runs WHERE NOT test`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestFlowHours(t *testing.T) {
	night := condition{Kind: "hours", From: "22:00", To: "06:00", Days: []int{5}} // Friday night
	at := func(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, time.Local) }
	for _, x := range []struct {
		at   time.Time
		want bool
	}{{at(25, 23), true}, {at(26, 5), true}, {at(26, 6), false}, {at(26, 23), false}, {at(25, 5), false}} { // the 25th is a Friday
		if got := night.holds(x.at); got != x.want {
			t.Errorf("%s: %v", x.at, got)
		}
	}
}

func TestFlowRuns(t *testing.T) {
	a, _, call := flowHouse(t)
	yard, _ := a.store.savePlace(place{Kind: "site", Name: "Nhà"})
	inner, _ := a.store.savePlace(place{Kind: "open", Name: "Sân", ParentID: yard})
	if err := a.store.setPlace("cam", inner); err != nil {
		t.Fatal(err)
	}
	x := flowOf(trigger{Kind: "seen", Sees: []string{"person"}, Places: []int64{yard}}, []condition{{Kind: "gap", Minutes: 10}}, action{Kind: "screen", Text: "Có khách ở {camera} lúc {time}", Minutes: 5})
	for _, who := range []role{viewer, operator} {
		if status, _ := call(who, "POST", "/api/automations", x); status != 403 {
			t.Errorf("%s made a flow: %d", who, status)
		}
		if status, _ := call(who, "GET", "/api/automations", nil); status != 403 {
			t.Errorf("%s read the flows: %d", who, status)
		}
	}
	if status, body := call(admin, "POST", "/api/automations", x); status != 200 {
		t.Fatal(status, body)
	}
	now := time.Now()
	see := func(camera, kind string, at time.Time) {
		id, err := a.store.addEvent(camera, kind, at)
		if err != nil {
			t.Fatal(err)
		}
		a.automate(occurrence{kind: "seen", cameraID: camera, sees: kind, eventID: id, at: at})
	}
	see("phong", "person", now) // another camera
	see("cam", "vehicle", now)
	if ran(t, a) != 0 {
		t.Fatal("ran for what was not chosen")
	}
	see("cam", "intrusion", now) // a person too, in a place inside the chosen one
	see("cam", "person", now.Add(time.Minute))
	see("cam", "person", now.Add(9*time.Minute))
	if ran(t, a) != 1 {
		t.Fatalf("%d runs in the first ten minutes", ran(t, a))
	}
	see("cam", "person", now.Add(11*time.Minute))
	if ran(t, a) != 2 {
		t.Fatalf("%d runs after the rest", ran(t, a))
	}
	_, body := call(operator, "GET", "/api/counter", nil)
	if want := "Có khách ở Cổng lúc " + now.Format("15:04"); !strings.Contains(body, want) || !strings.Contains(body, `"used":true`) {
		t.Errorf("no card %q in %s", want, body)
	}
	if status, _ := call(viewer, "GET", "/api/counter", nil); status != 403 {
		t.Error("a viewer saw the counter")
	}
	// Going through the past finds the same two times.
	_, body = call(admin, "POST", "/api/automations/try", x)
	if !strings.Contains(body, `"total":2`) {
		t.Error("the trial says", body)
	}
	// Turned off, it does nothing.
	list, _ := a.store.automations()
	off := list[0]
	off.Enabled = false
	if status, body := call(admin, "PUT", fmt.Sprintf("/api/automations/%d", off.ID), off); status != 200 {
		t.Fatal(status, body)
	}
	see("cam", "person", now.Add(time.Hour))
	if ran(t, a) != 2 {
		t.Error("ran while off")
	}
}

func TestFlowAtTheSameMoment(t *testing.T) {
	a, _, call := flowHouse(t)
	call(admin, "POST", "/api/automations", flowOf(trigger{Kind: "seen", Sees: []string{"person"}, Cameras: []string{"cam"}}, nil, action{Kind: "screen", Text: "x", Minutes: 5}))
	done := make(chan bool)
	for _, kind := range []string{"person", "face", "line", "intrusion"} { // one person, told four times
		go func() {
			a.automate(occurrence{kind: "seen", cameraID: "cam", sees: kind, at: time.Now()})
			done <- true
		}()
	}
	for range 4 {
		<-done
	}
	if ran(t, a) != 1 {
		t.Errorf("%d runs for one person", ran(t, a))
	}
}

func TestFlowRecognises(t *testing.T) {
	a, _, call := flowHouse(t)
	lan, _ := a.store.saveSubject(subject{Kind: "person", Name: "Lan"})
	minh, _ := a.store.saveSubject(subject{Kind: "person", Name: "Minh"})
	sure := flowOf(trigger{Kind: "recognised", Subjects: []int64{lan}, Sure: true}, []condition{{Kind: "gap", Minutes: 60}}, action{Kind: "screen", Text: "{name} đã về", Minutes: 5})
	if status, body := call(admin, "POST", "/api/automations", sure); status != 200 {
		t.Fatal(status, body)
	}
	event := func(at time.Time) event {
		id, _ := a.store.addEvent("cam", "person", at)
		e, _ := a.store.event(id)
		return e
	}
	now := event(time.Now())
	a.recognised(now, minh, false)
	a.recognised(now, lan, true)                                // a guess
	a.recognised(event(time.Now().Add(-time.Hour)), lan, false) // a name given to an old picture
	if ran(t, a) != 0 {
		t.Fatal("ran for a guess, for somebody else or for the past")
	}
	a.recognised(now, lan, false)
	a.recognised(now, lan, false)
	if ran(t, a) != 1 {
		t.Fatalf("%d runs", ran(t, a))
	}
	if _, body := call(operator, "GET", "/api/counter", nil); !strings.Contains(body, "Lan đã về") {
		t.Error(body)
	}
	// Nothing of a person is left once their name is deleted.
	if status, _ := call(admin, "DELETE", fmt.Sprintf("/api/subjects/%d", lan), nil); status != 204 {
		t.Fatal(status)
	}
	if ran(t, a) != 0 {
		t.Error("the history kept a deleted name")
	}
	if _, body := call(admin, "GET", "/api/automations", nil); !strings.Contains(body, "Tên mà luồng này chờ không còn") {
		t.Error("a flow that waits for nobody says nothing:", body)
	}
}

func TestFlowChild(t *testing.T) {
	a, _, call := flowHouse(t)
	x := flowOf(trigger{Kind: "child", Alerts: []string{"child_avoid"}}, nil, action{Kind: "screen", Text: "{name}: {camera}", Minutes: 5})
	if status, body := call(admin, "POST", "/api/automations", x); status != 200 {
		t.Fatal("a flow needs child safety before it can be saved:", status, body)
	}
	if _, body := call(admin, "GET", "/api/automations", nil); !strings.Contains(body, "An toàn cho bé đang tắt") {
		t.Error("a flow that can't run says nothing:", body)
	}
	a.store.db.Exec(`DELETE FROM automations`)
	if err := a.store.saveChild(child{Name: "Bin", Enabled: true, Cameras: map[string]string{"cam": roleAvoid}}, "test", time.Now()); err != nil {
		t.Fatal(err)
	}
	if status, body := call(admin, "POST", "/api/automations", x); status != 200 {
		t.Fatal(status, body)
	}
	asks := x
	asks.Ifs = []condition{{Kind: "ask", Text: "Bé khóc không?"}}
	if status, _ := call(admin, "POST", "/api/automations", asks); status != 400 {
		t.Error("a flow may send a child's picture to the AI by itself")
	}
	kids, _ := a.store.children()
	a.raiseChild(kids[0], "child_stranger", "cam", "Bin cạnh người lạ", "", time.Now())
	a.raiseChild(kids[0], "child_avoid", "cam", "Bin tới cổng", "", time.Now())
	a.raiseChild(kids[0], "child_avoid", "cam", "Bin tới cổng", "", time.Now()) // the same alert still stands
	for end := time.Now().Add(5 * time.Second); ran(t, a) == 0 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if ran(t, a) != 1 {
		t.Errorf("%d runs", ran(t, a))
	}
	if _, body := call(admin, "GET", "/api/counter", nil); !strings.Contains(body, "Bin: Cổng") {
		t.Error(body)
	}
	if _, body := call(admin, "POST", "/api/automations/try", x); !strings.Contains(body, `"total":1`) {
		t.Error("the trial says", body)
	}
}

func TestFlowByTheClock(t *testing.T) {
	a, _, call := flowHouse(t)
	if status, body := call(admin, "POST", "/api/automations", flowOf(trigger{Kind: "time", At: "16:30", Days: []int{1}}, nil, action{Kind: "screen", Text: "Đón trẻ", Minutes: 5})); status != 200 {
		t.Fatal(status, body)
	}
	a.store.db.Exec(`UPDATE automations SET timed_at = 0`)
	monday := time.Date(2026, 12, 28, 16, 30, 5, 0, time.Local)
	for _, now := range []time.Time{monday.Add(-time.Minute), monday.AddDate(0, 0, 1), monday.Add(time.Hour)} {
		a.startDue(now)
	}
	time.Sleep(100 * time.Millisecond)
	if ran(t, a) != 0 {
		t.Fatal("ran at another time")
	}
	a.startDue(monday)
	a.startDue(monday.Add(15 * time.Second))
	for end := time.Now().Add(5 * time.Second); ran(t, a) == 0 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if ran(t, a) != 1 {
		t.Errorf("%d runs", ran(t, a))
	}
}

func TestFlowWebhook(t *testing.T) {
	posts := make(chan string, 10)
	refuse := false
	hook := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if refuse {
			w.WriteHeader(404)
			return
		}
		posts <- r.URL.Path + " " + string(raw)
	}))
	defer hook.Close()
	guarded := webhookClient
	defer func() { webhookClient = guarded }()
	webhookClient = hook.Client()
	webhookClient.Transport.(*http.Transport).DialContext = (&dialTo{hook.Listener.Addr().String()}).dial
	webhookClient.Transport.(*http.Transport).TLSClientConfig.ServerName = "example.com"

	a, _, call := flowHouse(t)
	x := flowOf(trigger{Kind: "checkin"}, nil, action{Kind: "webhook", URL: "https://pos.example.com/very-secret"})
	for _, bad := range []string{"", "http://pos.example.com/x", "https://a:b@pos.example.com/x", "https://pos.example.com:8443/x"} {
		y := x
		y.Thens = []action{{Kind: "webhook", URL: bad}}
		if status, _ := call(admin, "POST", "/api/automations", y); status != 400 {
			t.Errorf("took %q: %d", bad, status)
		}
	}
	if status, body := call(admin, "POST", "/api/automations", x); status != 200 {
		t.Fatal(status, body)
	}
	_, body := call(admin, "GET", "/api/automations", nil)
	var raw string
	a.store.db.QueryRow(`SELECT body::TEXT FROM automations`).Scan(&raw)
	if strings.Contains(body+raw, "very-secret") || !strings.Contains(body, `"host":"pos.example.com"`) {
		t.Error("the address is shown:", body, raw)
	}
	// Another block before it, and no address sent: the old one is kept.
	list, _ := a.store.automations()
	list[0].Thens = append([]action{{Kind: "screen", Text: "{name}: {note}", Minutes: 5}}, list[0].Thens...)
	path := fmt.Sprintf("/api/automations/%d", list[0].ID)
	if status, body := call(admin, "PUT", path, list[0]); status != 200 {
		t.Fatal(status, body)
	}
	if status, body := call(admin, "POST", path+"/run", nil); status != 200 || strings.Contains(body, "Phần mềm nhận") {
		t.Fatal(status, body)
	}
	if got := <-posts; !strings.HasPrefix(got, "/very-secret ") || !strings.Contains(got, `"test":true`) {
		t.Error(got)
	}
	refuse = true
	if _, body := call(admin, "POST", path+"/run", nil); !strings.Contains(body, "Phần mềm nhận chưa trả lời đúng") {
		t.Error("a refusal is not told:", body)
	}
	if _, body := call(admin, "GET", path+"/runs", nil); !strings.Contains(body, "Phần mềm nhận chưa trả lời đúng") {
		t.Error("the history doesn't say it:", body)
	}
}

func TestRegulars(t *testing.T) {
	a, _, call := flowHouse(t)
	lan := map[string]any{"name": "Chị Lan", "note": "cà phê sữa"}
	if status, _ := call(operator, "POST", "/api/customers", lan); status != 400 {
		t.Errorf("a customer was kept without their word: %d", status)
	}
	lan["agreed"] = true
	if status, _ := call(viewer, "POST", "/api/customers", lan); status != 403 {
		t.Errorf("a viewer kept a customer: %d", status)
	}
	status, body := call(operator, "POST", "/api/customers", lan)
	var c customer
	json.Unmarshal([]byte(body), &c)
	if status != 200 || len(c.Code) != 6 {
		t.Fatal(status, body)
	}
	if status, body := call(operator, "POST", "/api/counter/checkin", map[string]any{"code": c.Code}); status != 400 || !strings.Contains(body, "Chưa bật luồng nào") {
		t.Error("nothing says that no flow is on:", status, body)
	}
	call(admin, "POST", "/api/automations", flowOf(trigger{Kind: "checkin"}, nil, action{Kind: "screen", Text: "{name}: {note}", Minutes: 5}))
	if status, _ := call(operator, "POST", "/api/counter/checkin", map[string]any{"code": "x"}); status != 400 {
		t.Error("a wrong code was taken")
	}
	for _, in := range []any{map[string]any{"code": c.Code}, map[string]any{"id": c.ID}} {
		if status, body := call(operator, "POST", "/api/counter/checkin", in); status != 200 {
			t.Fatal(status, body)
		}
	}
	if _, body := call(operator, "GET", "/api/counter", nil); strings.Count(body, "Chị Lan: cà phê sữa") != 2 {
		t.Error(body)
	}
	call(operator, "DELETE", fmt.Sprintf("/api/customers/%d", c.ID), nil)
	if _, body := call(operator, "GET", "/api/counter", nil); strings.Contains(body, "Lan") || ran(t, a) != 0 {
		t.Error("something of a deleted customer is left:", body)
	}
}

func TestFlowAI(t *testing.T) {
	a, f, call := flowHouse(t)
	f.snapshot = greyPicture(200)
	asked, state := 0, "no"
	ai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		asked++
		text := fmt.Sprintf(`{"answer":"x","state":%q}`, state)
		if strings.Contains(string(raw), "gapMinutes") {
			text = `{"name":"Đèn sân ban đêm","trigger":"seen","sees":["person"],"cameras":["cam","la"],"places":[99],"subjects":[],"alerts":[],"at":"","days":[],"from":"22:00","to":"06:00","hourDays":[9],"gapMinutes":5,"question":"","notify":"Có người ở {camera}","screen":"","gadget":7,"seconds":60,"missing":"Chưa có đèn sân."}`
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"id": "m", "type": "message", "role": "assistant", "model": "m", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": text}}, "usage": map[string]any{"input_tokens": 1, "output_tokens": 1}})
	}))
	defer ai.Close()
	x := flowOf(trigger{Kind: "seen", Sees: []string{"person"}, Cameras: []string{"cam"}}, []condition{{Kind: "ask", Text: "Đông không?"}, {Kind: "gap", Minutes: 1}}, action{Kind: "screen", Text: "Đông", Minutes: 5})
	if status, body := call(admin, "POST", "/api/automations", x); status != 422 {
		t.Error("a question without AI:", status, body)
	}
	a.asker.Store(&asker{anthropic.NewClient(aioption.WithBaseURL(ai.URL), aioption.WithAPIKey("k"), aioption.WithMaxRetries(0)), "m"})
	if status, body := call(admin, "POST", "/api/automations", x); status != 403 || !strings.Contains(body, "ai_consent") {
		t.Error("a question without consent:", status, body)
	}
	call(admin, "PUT", "/api/ai-consent", map[string]any{"allowed": true})
	if status, body := call(admin, "POST", "/api/automations", x); status != 200 {
		t.Fatal(status, body)
	}
	now := time.Now()
	at := func(d time.Duration) {
		a.automate(occurrence{kind: "seen", cameraID: "cam", sees: "person", at: now.Add(d)})
	}
	at(0)
	at(time.Minute) // too soon to ask again
	if asked != 1 || ran(t, a) != 0 {
		t.Fatalf("asked %d times, %d runs", asked, ran(t, a))
	}
	state = "yes"
	at(4 * time.Minute)
	if asked != 2 || ran(t, a) != 1 {
		t.Fatalf("asked %d times, %d runs", asked, ran(t, a))
	}

	status, body := call(admin, "POST", "/api/automations/draft", map[string]any{"text": "đêm có người ở cổng thì bật đèn sân"})
	var got struct {
		Automation automation
		Notes      []string
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil || status != 200 {
		t.Fatal(status, body)
	}
	d := got.Automation
	if len(d.When.Cameras) != 1 || len(d.When.Places) != 0 || len(d.Ifs) != 2 || len(d.Ifs[0].Days) != 0 || len(d.Thens) != 1 || d.Thens[0].Kind != "notify" || len(got.Notes) != 1 {
		t.Errorf("the draft kept what doesn't exist: %s", body)
	}
	if list, _ := a.store.automations(); len(list) != 1 {
		t.Error("a draft was saved")
	}
	if status, body := call(admin, "POST", "/api/automations", d); status != 200 {
		t.Error("the draft can't be saved as it is:", status, body)
	}
}

// Every ready-made flow that can be used must be accepted as it is, once a camera was chosen.
func TestReadyFlows(t *testing.T) {
	a, _, call := flowHouse(t)
	read := func() (out struct{ Templates []readyFlow }) {
		_, body := call(admin, "GET", "/api/automations", nil)
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	list := read().Templates
	if len(list) != 26 || list[0].Group != "child" || list[0].Missing != "" || list[0].Automation == nil || !list[0].Child {
		t.Fatalf("%d flows, the first %+v", len(list), list[0])
	}
	a.store.saveChild(child{Name: "Bin", Enabled: true, Cameras: map[string]string{"cam": roleAvoid}}, "test", time.Now())
	a.store.db.Exec(`INSERT INTO gadgets (name, kind, camera_id, option_id, on_value, off_value) VALUES ('Đèn', 'light', 'cam', 'relay/1', 'active', 'inactive')`)
	a.store.db.Exec(`INSERT INTO sensors (name, kind, mac, address, path, field, measures, unit, high) VALUES ('Cửa', 'device', '', 'zigbee/1', '', 'contact', 'contact', '', 0.5), ('Khói', 'device', '', 'zigbee/2', '', 'smoke', 'smoke', '', 0.5)`)
	saved := 0
	for _, x := range read().Templates {
		if x.Automation == nil {
			if x.ID != "queue" && x.ID != "stranger" && x.ID != "night-indoor" && x.ID != "night-outdoor" && x.ID != "nobody-home" && x.ID != "child-where" && x.ID != "child-path" && x.ID != "rain" && x.ID != "sun" {
				t.Errorf("%s still misses %q", x.ID, x.Missing)
			}
			continue
		}
		if x.Automation.When.Kind == "seen" && len(x.Automation.When.Cameras) == 0 {
			x.Automation.When.Cameras = []string{"cam"}
		}
		if status, body := call(admin, "POST", "/api/automations", x.Automation); status != 200 {
			t.Errorf("%s: %d %s", x.ID, status, body)
		}
		saved++
	}
	if saved != 17 {
		t.Errorf("%d saved", saved)
	}
}

func TestFlowsInTheMenu(t *testing.T) {
	a, _, call := flowHouse(t)
	card := action{Kind: "screen", Text: "x", Minutes: 5}
	for name, when := range map[string]trigger{"Của cổng": {Kind: "seen", Sees: []string{"person"}, Cameras: []string{"cam"}}, "Của phòng": {Kind: "seen", Sees: []string{"person"}, Cameras: []string{"phong"}}, "Của quầy": {Kind: "checkin"}, "Theo giờ": {Kind: "time", At: "08:00"}} {
		x := flowOf(when, nil, card)
		x.Name, x.Menu = name, true
		if status, body := call(admin, "POST", "/api/automations", x); status != 200 {
			t.Fatal(status, body)
		}
	}
	if status, body := call(admin, "POST", "/api/automations", flowOf(trigger{Kind: "checkin"}, nil, card)); status != 200 {
		t.Fatal(status, body)
	}
	count := func(who role) int {
		_, body := call(who, "GET", "/api/menu", nil)
		return strings.Count(body, `"runs"`)
	}
	if n := count(admin); n != 4 {
		t.Errorf("an admin sees %d", n)
	}
	if n := count(viewer); n != 3 {
		t.Errorf("a viewer of all cameras sees %d", n)
	}
	var id int64
	a.store.db.QueryRow(`SELECT id FROM users WHERE principal = 'viewer@x.vn'`).Scan(&id)
	if err := a.store.setAccess(id, access{Limited: true, Cameras: []string{"cam"}}); err != nil {
		t.Fatal(err)
	}
	if n := count(viewer); n != 1 {
		t.Errorf("a viewer of one camera sees %d", n)
	}
}

func TestFlowNeverOpensALock(t *testing.T) {
	a, _, call := flowHouse(t)
	var id int64
	a.store.db.QueryRow(`INSERT INTO gadgets (name, kind, camera_id, option_id, on_value, off_value) VALUES ('Khoá', 'light', 'cam', 'relay/1', 'active', 'inactive') RETURNING id`).Scan(&id)
	x := flowOf(trigger{Kind: "checkin"}, nil, action{Kind: "switch", Gadget: id, Seconds: 60})
	if status, body := call(admin, "POST", "/api/automations", x); status != 200 {
		t.Fatal(status, body)
	}
	a.store.db.Exec(`UPDATE gadgets SET kind = 'lock'`)
	if status, _ := call(admin, "POST", "/api/automations", x); status != 400 {
		t.Error("a flow with a lock was saved")
	}
	a.automate(occurrence{kind: "checkin", at: time.Now()})
	var failed string
	a.store.db.QueryRow(`SELECT failed FROM automation_runs`).Scan(&failed)
	if g, _ := a.store.gadget(id); g.IsOn || failed != noLock {
		t.Errorf("on: %v, %q", g.IsOn, failed)
	}
}

// A template tells what the parents haven't set yet, instead of making a flow that never runs.
func TestChildTemplates(t *testing.T) {
	notes := func(kids ...child) map[string]string {
		got := map[string]string{}
		for _, x := range (flowHome{people: true, children: kids, cameras: []camera{{ID: "room", Name: "Phòng khách"}, {ID: "gate", Name: "Cổng"}}}).templates(nil, true) {
			if x.Group == "child" {
				got[x.ID] = x.Missing + x.Note
			}
		}
		return got
	}
	for id, said := range notes() { // no child safety, and nothing in the way
		if asks := id == "child-where" || id == "child-path" || id == "child-avoid"; asks != (said != "") || strings.HasPrefix(said, "Cần") {
			t.Error(id, said)
		}
	}
	for id, said := range notes(child{ID: 1, Enabled: true, Cameras: map[string]string{"gate": roleInside}}) {
		if asks := id == "child-avoid"; asks != (said != "") {
			t.Error(id, said)
		}
	}
	h := flowHome{children: []child{{ID: 1, Enabled: true}, {ID: 2, Enabled: true, SleepFrom: "21:00"}}}
	if h.waits(trigger{Kind: "child", Alerts: []string{childBedtime}}) != "" || h.waits(trigger{Kind: "child", Child: 1, Alerts: []string{childBedtime}}) == "" || h.waits(trigger{Kind: "child", Alerts: []string{childBedtime, childStranger}}) != "" {
		t.Error("the wrong child counts")
	}
}
