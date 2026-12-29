package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTellApart(t *testing.T) {
	known := []knownFace{{named{1, "Lan", ""}, []float64{1, 0}, taken}, {named{2, "Bi", ""}, []float64{0, 1}, taken}}
	red, blue := []float32{1, 0, 0}, []float32{0, 1, 0}
	at := func(x float64, look []float32) personSeen {
		return personSeen{X: x, Y: 100, Width: 100, Height: 300, Look: look}
	}
	on := func(x float64, numbers ...float64) face {
		return face{X: x + 10, Y: 110, Width: 70, Height: 80, Numbers: numbers}
	}
	for name, c := range map[string]struct {
		scene sceneSeen
		looks []lookSeen
		want  string // group, subject, by the face, face seen
	}{
		"nobody":                          {want: ""},
		"too far away":                    {scene: sceneSeen{People: []personSeen{{Width: 20, Height: 60, Look: red}}}},
		"new, from behind":                {scene: sceneSeen{People: []personSeen{at(0, red)}}, want: "0 0 false false"},
		"known by the face":               {scene: sceneSeen{People: []personSeen{at(0, red)}, Faces: []face{on(0, 1, 0)}}, want: "0 1 true true"},
		"known by the clothes":            {scene: sceneSeen{People: []personSeen{at(0, red)}}, looks: []lookSeen{{7, 1, red}}, want: "7 1 false false"},
		"another in the same clothes":     {scene: sceneSeen{People: []personSeen{at(0, red)}, Faces: []face{on(0, .1, .1)}}, looks: []lookSeen{{7, 1, red}}, want: "0 0 false true"},
		"the face is not clear about it":  {scene: sceneSeen{People: []personSeen{at(0, red)}, Faces: []face{on(0, .4, .1)}}, looks: []lookSeen{{7, 1, red}}, want: "7 1 false true"},
		"the face wins over the clothes":  {scene: sceneSeen{People: []personSeen{at(0, red)}, Faces: []face{on(0, 0, 1)}}, looks: []lookSeen{{7, 1, red}}, want: "0 2 true true"},
		"a face names a group":            {scene: sceneSeen{People: []personSeen{at(0, blue)}, Faces: []face{on(0, 0, 1)}}, looks: []lookSeen{{8, 0, blue}}, want: "8 2 true true"},
		"two alike are two people":        {scene: sceneSeen{People: []personSeen{at(0, red), at(300, red)}}, looks: []lookSeen{{7, 1, red}, {9, 1, red}}, want: "7 1 false false, 0 0 false false"},
		"a face belongs to whom it is on": {scene: sceneSeen{People: []personSeen{at(0, red), at(300, blue)}, Faces: []face{on(300, 1, 0)}}, want: "0 0 false false, 0 1 true true"},
		"two sisters, more like Bi":       {scene: sceneSeen{People: []personSeen{at(0, red)}, Faces: []face{on(0, .5, .6)}}, want: "0 0 false true maybe 2"},
		"two sisters, clearly Bi":         {scene: sceneSeen{People: []personSeen{at(0, red)}, Faces: []face{on(0, .5, .8)}}, want: "0 2 true true"},
		"a small face names nobody":       {scene: sceneSeen{People: []personSeen{at(0, red)}, Faces: []face{{X: 10, Y: 110, Width: 45, Height: 50, Numbers: []float64{0, 1}}}}, want: "0 0 false false maybe 2"},
	} {
		var got []string
		for _, x := range tellApart(c.scene, known, c.looks, nil) {
			got = append(got, fmt.Sprint(x.group, " ", x.subject, " ", x.face, " ", x.clear))
			if x.maybe != 0 {
				got[len(got)-1] += fmt.Sprint(" maybe ", x.maybe)
			}
		}
		if s := strings.Join(got, ", "); s != c.want {
			t.Errorf("%s: %q, want %q", name, s, c.want)
		}
	}
}

// Legs look like those of anybody in similar trousers. They name nobody, and nobody is compared with them later.
func TestLegsHaveNoName(t *testing.T) {
	red := []float32{1, 0, 0}
	for name, c := range map[string]struct {
		x, y, width, height float64
		face                float64 // its width
		want                int
	}{
		"a whole person":                   {100, 100, 100, 300, 0, 1},
		"right below the edge":             {100, 25, 100, 300, 0, 1},
		"the head is outside":              {100, 0, 100, 300, 0, 0},
		"nearly outside":                   {100, 15, 100, 300, 0, 0},
		"at the top, with a face":          {100, 0, 100, 300, 50, 1},
		"a face too small to tell":         {100, 0, 100, 300, 20, 0},
		"wider than high":                  {100, 400, 200, 120, 0, 0},
		"close to the camera, with a face": {100, 300, 500, 400, 90, 1},
		"sitting":                          {100, 300, 150, 200, 0, 1},
	} {
		scene := sceneSeen{People: []personSeen{{X: c.x, Y: c.y, Width: c.width, Height: c.height, Look: red}}, Height: 1000}
		if c.face > 0 {
			scene.Faces = []face{{X: c.x + 20, Y: c.y + 5, Width: c.face, Height: c.face, Numbers: []float64{1, 0}}}
		}
		if got := tellApart(scene, nil, []lookSeen{{7, 1, red}}, nil); len(got) != c.want {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestLookedLike(t *testing.T) {
	old := []lookSeen{{1, 1, []float32{1, 0}}, {2, 1, []float32{.6, .8}}, {3, 2, []float32{0, 1}}}
	for name, c := range map[string]struct {
		look []float32
		face map[int64]float64
		want int64
	}{
		"as on an earlier day":  {look: []float32{1, 0}, want: 1},
		"like nobody":           {look: []float32{-1, 0}},
		"two come close":        {look: []float32{.3, .95}},
		"the face is another's": {look: []float32{1, 0}, face: map[int64]float64{1: .1}},
	} {
		if got, _ := lookedLike(c.look, old, c.face); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}

// How people looked is opened once, while who they are is read each time.
func TestLooksAreOpenedOnce(t *testing.T) {
	a := testApp(t)
	a.store.saveCamera(camera{ID: "cam", Name: "Sân", URL: "http://192.168.1.9/"})
	now := time.Now()
	add := func(look ...float32) int64 {
		t.Helper()
		id, err := a.store.addEvent("cam", "person", now)
		if err != nil {
			t.Fatal(err)
		}
		group, err := a.store.addPerson(event{ID: id, CameraID: "cam", At: now.Unix()}, spotted{personSeen: personSeen{Look: look}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return group
	}
	expect := func(when string, want ...lookSeen) {
		t.Helper()
		got, err := a.store.looks(now)
		if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: %v, not %v, %v", when, got, want, err)
		}
		if len(a.store.lookOf) != len(want) {
			t.Errorf("%s: %d are remembered", when, len(a.store.lookOf))
		}
	}
	do := func(query string, args ...any) {
		t.Helper()
		if _, err := a.store.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	expect("nobody yet")
	first := add(1, 0)
	expect("one", lookSeen{first, 0, []float32{1, 0}})
	do(`UPDATE people SET look_enc = 'unreadable'`) // so whoever reads it again fails
	second := add(0, 1)
	expect("another", lookSeen{second, 0, []float32{0, 1}}, lookSeen{first, 0, []float32{1, 0}})
	do(`UPDATE people SET group_id = $1 WHERE group_id = $2`, first+100, first)
	expect("one is in another group", lookSeen{second, 0, []float32{0, 1}}, lookSeen{first + 100, 0, []float32{1, 0}})
	do(`DELETE FROM people WHERE group_id = $1`, second)
	expect("one was removed", lookSeen{first + 100, 0, []float32{1, 0}})
	do(`UPDATE people SET look_enc = NULL`)
	expect("too old to compare")
}

// Somebody without a face is suggested on a later day, and nothing happens until a person says yes.
func TestLongMemory(t *testing.T) {
	a, f, call := flowHouse(t)
	var picture bytes.Buffer
	jpeg.Encode(&picture, image.NewGray(image.Rect(0, 0, 640, 480)), nil)
	f.snapshot = picture.Bytes()
	scene := sceneSeen{People: []personSeen{{X: 10, Y: 10, Width: 80, Height: 200, Look: []float32{1, 0}}}, Faces: []face{{X: 20, Y: 12, Width: 62, Height: 70, Numbers: []float64{1, 0}}}}
	a.people.prepare()
	a.people.open = func(context.Context) (sceneReader, func(), error) {
		return func([]byte, byte) (sceneSeen, error) { return sceneSeen{People: scene.People}, nil }, func() {}, nil
	}
	a.openFaces = func(context.Context) (func([]byte) ([]face, error), func(), error) {
		return func([]byte) ([]face, error) { return scene.Faces, nil }, func() {}, nil
	}
	gap := peopleGap
	peopleGap = 0
	t.Cleanup(func() { peopleGap = gap })
	seen := func() (id int64, named bool) {
		t.Helper()
		a.lastSeen.Clear()
		id, err := a.store.addEvent("cam", "person", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		named, _ = a.seekPeople(t.Context(), event{ID: id, CameraID: "cam", Kind: "person", At: time.Now().Unix()}, f.snapshot)
		return id, named
	}
	groups := func() []peopleGroup {
		t.Helper()
		var got struct{ Groups []peopleGroup }
		_, body := call(operator, "GET", "/api/people", nil)
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatal(body, err)
		}
		return got.Groups
	}
	lan := func() (x subject) {
		t.Helper()
		var list []subject
		_, body := call(operator, "GET", "/api/subjects", nil)
		if err := json.Unmarshal([]byte(body), &list); err != nil || len(list) != 1 {
			t.Fatal(body, err)
		}
		return list[0]
	}
	nextDay := func() {
		t.Helper()
		if _, err := a.store.db.Exec(`UPDATE people SET at = at - 86400`); err != nil {
			t.Fatal(err)
		}
		if err := a.store.forgetPeople(time.Now()); err != nil {
			t.Fatal(err)
		}
	}

	seen()
	call(operator, "POST", "/api/subjects", subject{Kind: "person", Name: "Lan"})
	nextDay()
	if old, _ := a.store.oldLooks(time.Now()); len(old) != 0 {
		t.Fatal("a stranger's look was kept")
	}
	if len(lan().FaceSeen) != 0 {
		t.Error("pictures of a stranger are offered for Lan")
	}

	// A name given at the event counts for the only person there.
	id, _ := seen()
	if status, body := call(operator, "PUT", fmt.Sprintf("/api/events/%d/labels/%d", id, lan().ID), nil); status != 204 {
		t.Fatal(status, body)
	}
	if g := groups(); g[0].Name != "Lan" || !g[0].Sure {
		t.Errorf("the name of the event did not reach the person: %+v", g)
	}
	nextDay()
	if lan().Looks != 1 {
		t.Fatal("the look was not kept:", lan().Looks)
	}

	// Suggested, and nothing more
	id, named := seen()
	g := groups()[0]
	if named || g.SubjectID != 0 || g.Maybe != "Lan" {
		t.Errorf("not only a suggestion: %v %+v", named, g)
	}
	var labels int
	a.store.db.QueryRow(`SELECT count(*) FROM labels WHERE event_id = $1`, id).Scan(&labels)
	if labels != 0 {
		t.Error("a suggestion became a name")
	}
	path := fmt.Sprintf("/api/people/%d", g.ID)
	call(operator, "PUT", path, map[string]any{"subjectId": 0})
	if g := groups()[0]; g.MaybeID != 0 {
		t.Error("it is suggested again after a no")
	}
	if got, _ := a.store.weeks(time.Now()); got[7].Right != 0 || got[7].All != 1 {
		t.Error("the wrong guess is not counted once:", got)
	}
	call(operator, "PUT", path, map[string]any{"subjectId": lan().ID})
	nextDay()
	if lan().Looks != 2 {
		t.Error("looks:", lan().Looks)
	}
	call(operator, "PUT", path, map[string]any{"subjectId": 0})
	if lan().Looks != 1 {
		t.Error("the look of somebody else stays with Lan:", lan().Looks)
	}

	// The face from pictures that somebody picked
	x := lan()
	if len(x.FaceSeen) != 1 {
		t.Fatal("no pictures for the face:", x.FaceSeen)
	}
	url := fmt.Sprintf("/api/subjects/%d/faces?pictures=", x.ID)
	if status, _ := call(operator, "POST", url+fmt.Sprint(x.FaceSeen[0]), nil); status != 400 {
		t.Error("a face without consent:", status)
	}
	if status, _ := call(operator, "POST", url+fmt.Sprint(g.Pictures[0])+"&agreed=self", nil); status != 400 {
		t.Error("the picture of somebody else was taken:", status)
	}
	if status, body := call(operator, "POST", url+fmt.Sprint(x.FaceSeen[0])+"&agreed=self", nil); status != 200 {
		t.Error(status, body)
	}
	if len(lan().FaceSeen) != 0 {
		t.Error("the face is asked for again")
	}

	// A yes teaches the face, though it was not clear enough to be known by itself.
	scene.Faces[0].Numbers = []float64{.4, .9}
	seen()
	g = groups()[0]
	a.store.db.Exec(`UPDATE people SET clear = TRUE`)
	if g.Maybe != "Lan" {
		t.Fatalf("%+v", g)
	}
	call(operator, "PUT", fmt.Sprintf("/api/people/%d", g.ID), map[string]any{"subjectId": g.MaybeID})
	for range 100 {
		if lan().Learned > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got, _ := a.store.weeks(time.Now()); lan().Learned != 1 || got[7].Right != 1 || got[7].All != 2 || lan().Recent.All != 2 {
		t.Error("the yes was not learned from:", lan().Learned, got)
	}
	nextDay()

	// A "no" at the event is not learned from, and a name takes everything with it.
	before := lan().Looks
	id, _ = seen()
	call(operator, "PUT", fmt.Sprintf("/api/events/%d/labels/%d", id, x.ID), nil)
	call(operator, "DELETE", fmt.Sprintf("/api/events/%d/labels/%d", id, x.ID), nil)
	nextDay()
	if lan().Looks != before {
		t.Error("a wrong name was learned:", lan().Looks)
	}
	for range 4 {
		nextDay()
	}
	var left int
	a.store.db.QueryRow(`SELECT count(*) FROM people WHERE look_enc IS NOT NULL OR picture IS NOT NULL`).Scan(&left)
	if left != 0 || lan().Looks != before {
		t.Error("after three days only the named ones are remembered:", left, lan().Looks, before)
	}

	// The app missed the person. A name given to the event makes it look again.
	id, _ = a.store.addEvent("cam", "motion", time.Now())
	a.store.addEventPicture(id, f.snapshot)
	scene.People[0].Score = .3
	call(operator, "PUT", fmt.Sprintf("/api/events/%d/labels/%d", id, x.ID), nil)
	found := func() (n int) {
		a.store.db.QueryRow(`SELECT count(*) FROM people WHERE event_id = $1 AND subject_id = $2 AND sure`, id, x.ID).Scan(&n)
		return n
	}
	for range 100 {
		if found() > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if found() != 1 {
		t.Error("the name of an event without a person taught nothing")
	}
	call(admin, "DELETE", fmt.Sprintf("/api/subjects/%d", x.ID), nil)
	if old, _ := a.store.oldLooks(time.Now()); len(old) != 0 {
		t.Error("the look outlives the name")
	}
}

func TestPeople(t *testing.T) {
	a, f, call := flowHouse(t)
	var picture bytes.Buffer
	jpeg.Encode(&picture, image.NewGray(image.Rect(0, 0, 640, 480)), nil)
	f.snapshot = picture.Bytes()
	var scene sceneSeen
	asked := []bool{}
	a.people.prepare()
	a.people.open = func(context.Context) (sceneReader, func(), error) {
		return func(_ []byte, want byte) (sceneSeen, error) {
			faces := want&wantFaces != 0
			asked = append(asked, faces)
			got := sceneSeen{People: scene.People}
			if faces {
				got.Faces = scene.Faces
			}
			return got, nil
		}, func() {}, nil
	}
	a.openFaces = func(context.Context) (func([]byte) ([]face, error), func(), error) {
		return func([]byte) ([]face, error) { return scene.Faces, nil }, func() {}, nil
	}
	gap := peopleGap
	peopleGap = 0
	t.Cleanup(func() { peopleGap = gap })
	seen := func(kind string) event {
		t.Helper()
		a.lastSeen.Clear()
		id, err := a.store.addEvent("cam", kind, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		a.seekPeople(t.Context(), event{ID: id, CameraID: "cam", Kind: kind, At: time.Now().Unix()}, f.snapshot)
		e, _ := a.store.event(id)
		return e
	}
	people := func(who role) (got struct{ Groups []peopleGroup }) {
		t.Helper()
		_, body := call(who, "GET", "/api/people", nil)
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatal(body, err)
		}
		return got
	}
	runs := func(name string) (n int) {
		t.Helper()
		// recognised and stranger start on their own
		for range 40 {
			a.store.db.QueryRow(`SELECT count(*) FROM automation_runs r JOIN automations x ON x.id = r.automation_id WHERE x.name = $1`, name).Scan(&n)
			if n > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		return n
	}
	flow := func(name string, when trigger, ifs ...condition) {
		t.Helper()
		x := flowOf(when, ifs, action{Kind: "screen", Text: "{name} {camera}", Minutes: 5})
		x.Name = name
		if status, body := call(admin, "POST", "/api/automations", x); status != 200 {
			t.Fatal(name, status, body)
		}
	}

	if e := seen("motion"); e.Kind != "motion" || len(people(viewer).Groups) != 0 {
		t.Error("an empty picture has somebody in it:", e)
	}
	flow("người", trigger{Kind: "seen", Sees: []string{"person"}, Cameras: []string{"cam"}})
	flow("chuyển động khi vắng", trigger{Kind: "seen", Sees: []string{"motion"}, Cameras: []string{"cam"}}, condition{Kind: "who", Minutes: 5, Not: true})
	scene = sceneSeen{People: []personSeen{{X: 10, Y: 10, Width: 80, Height: 200, Look: []float32{1, 0}}}, Faces: []face{{X: 20, Y: 12, Width: 62, Height: 70, Numbers: []float64{1, 0}}}}
	if e := seen("motion"); e.Kind != "person" || runs("người") != 1 || runs("chuyển động khi vắng") != 1 {
		t.Error("a person was not made of a movement:", e, runs("người"), runs("chuyển động khi vắng"))
	}
	// Legs alone: still a person, but nobody to be named or compared with.
	whole := scene
	scene = sceneSeen{People: []personSeen{{X: 10, Y: 0, Width: 80, Height: 200, Look: []float32{1, 0}}}}
	if e := seen("motion"); e.Kind != "person" || people(viewer).Groups[0].Count != 1 {
		t.Error("legs:", e, people(viewer).Groups)
	}
	scene = whole
	seen("person")
	if slices.Contains(asked, true) {
		t.Error("faces were read though nobody agreed to it")
	}
	got := people(viewer).Groups
	if len(got) != 1 || got[0].Count != 2 || got[0].SubjectID != 0 || len(got[0].Pictures) != 2 {
		t.Fatalf("%+v", got)
	}
	if status, _ := call(viewer, "GET", fmt.Sprintf("/api/people/pictures/%d", got[0].Pictures[0]), nil); status != 200 {
		t.Error("no picture:", status)
	}

	// Naming
	var lan, bi subject
	_, body := call(operator, "POST", "/api/subjects", subject{Kind: "person", Name: "Lan"})
	json.Unmarshal([]byte(body), &lan)
	if err := a.store.saveChild(child{Name: "Bi", Note: "3 tuổi", Cameras: map[string]string{}}, "Lan", time.Now()); err != nil {
		t.Fatal(err)
	}
	kids, _ := a.store.children()
	bi.ID = kids[0].ID
	flow("Lan", trigger{Kind: "recognised", Subjects: []int64{lan.ID}, Cameras: []string{"cam"}})
	path := fmt.Sprintf("/api/people/%d", got[0].ID)
	if status, _ := call(viewer, "PUT", path, map[string]any{"subjectId": lan.ID}); status != 403 {
		t.Error("a viewer named somebody:", status)
	}
	if status, body := call(operator, "PUT", path, map[string]any{"subjectId": lan.ID}); status != 204 {
		t.Fatal(status, body)
	}
	if runs("Lan") != 1 {
		t.Error("the flow for Lan did not run")
	}
	e := seen("motion") // by the clothes
	list, _ := a.store.events(eventFilter{id: e.ID, before: math.MaxInt64, until: math.MaxInt64, scope: scope{all: true}})
	if len(list) != 1 || len(list[0].Labels) != 1 || list[0].Labels[0].Name != "Lan" || !list[0].Labels[0].Guess {
		t.Errorf("not recognised: %+v", list)
	}

	// Faces
	faces := func(id int64, query string) (int, string) {
		return call(operator, "POST", fmt.Sprintf("/api/subjects/%d/faces?%s", id, query), nil)
	}
	group := fmt.Sprintf("group=%d", got[0].ID)
	a.store.db.Exec(`UPDATE people SET clear = TRUE`)
	if status, body := faces(lan.ID, group); status != 400 || !strings.Contains(body, "đồng ý") {
		t.Error("a face without consent:", status, body)
	}
	if status, body := faces(bi.ID, group+"&agreed=self"); status != 400 || !strings.Contains(body, "Bố mẹ") {
		t.Error("a child agreed alone:", status, body)
	}
	if status, body := faces(lan.ID, group+"&agreed=self"); status != 200 || !strings.Contains(body, `"faces":3`) {
		t.Error(status, body)
	}
	if known, _ := a.store.knownFaces(regulars); len(known) != 0 {
		t.Error("the household became customers")
	}
	flow("lạ", trigger{Kind: "stranger", Cameras: []string{"cam"}, Sure: true})
	a.store.db.Exec(`DELETE FROM people`)
	scene.People[0].Look = []float32{0, 1} // the next day, other clothes
	seen("motion")
	if got := people(viewer).Groups; len(got) != 1 || got[0].Name != "Lan" || !got[0].Face || !asked[len(asked)-1] {
		t.Errorf("the face was not known: %+v", got)
	}
	scene.Faces[0].Numbers = []float64{0, 1} // somebody else in the same clothes
	seen("motion")
	if got := people(viewer).Groups; len(got) != 2 || got[0].SubjectID != 0 && got[1].SubjectID != 0 || runs("lạ") != 1 {
		t.Errorf("a stranger was taken for Lan: %+v, %d", got, runs("lạ"))
	}
	if known, _ := a.store.knownFaces(household); len(known) != 3 {
		t.Error("a stranger's face was kept:", len(known))
	}
	if _, body := call(admin, "GET", "/api/automations", nil); strings.Contains(body, "chưa phân biệt") {
		t.Error(body)
	}

	// Taking it back
	if status, _ := call(operator, "DELETE", fmt.Sprintf("/api/subjects/%d/faces", lan.ID), nil); status != 204 {
		t.Error(status)
	}
	if _, body := call(admin, "GET", "/api/automations", nil); !strings.Contains(body, "chưa phân biệt") {
		t.Error("nothing says why the flow for strangers can't work")
	}
	for _, g := range people(operator).Groups {
		if status, _ := call(operator, "DELETE", fmt.Sprintf("/api/people/%d", g.ID), nil); status != 204 {
			t.Error(status)
		}
	}
	if status, _ := call(operator, "PUT", "/api/people", peopleSetup{}); status != 403 {
		t.Error("an operator turned it off:", status)
	}
	call(admin, "PUT", "/api/people", peopleSetup{On: true, Off: []string{"cam"}})
	if a.findsPeople("cam") || !a.findsPeople("phong") {
		t.Error("the camera is not left alone")
	}

	// Covered cameras
	if ok, err := a.whoHolds(condition{Minutes: 5, Not: true}, time.Now().Add(time.Hour), ""); !ok || err != nil {
		t.Error("nobody was seen, and it says otherwise:", err)
	}
	a.store.cover("phong", "Lan", 0, time.Now())
	if ok, _ := a.whoHolds(condition{Minutes: 5, Not: true}, time.Now().Add(time.Minute), ""); ok {
		t.Error("it is sure that nobody was there, though a camera was covered")
	}
	a.store.cover("cam", "Lan", 0, time.Now())
	seen("motion")
	if len(people(operator).Groups) != 0 {
		t.Error("somebody was seen by a covered camera")
	}
}
