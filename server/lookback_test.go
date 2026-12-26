package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"strings"
	"testing"
)

func TestLookbackSearch(t *testing.T) {
	const until = 100_000
	const start = until - lookbackWindow
	at := func(hours float64) int64 { return until - int64(hours*3600) }
	whole := []span{{Start: start, End: until + 60}}
	// A world is what the spot really shows at a moment; "" is something in the way.
	changedAt := func(change int64) func(int64) string {
		return func(t int64) string {
			if t < change {
				return "pot"
			}
			return "empty"
		}
	}
	for _, c := range []struct {
		name  string
		spans []span
		world func(int64) string
		state string
		near  int64 // the change must lie inside the answer
	}{
		{"one change", whole, changedAt(at(5.3)), "found", at(5.3)},
		{"minutes ago", whole, changedAt(at(.05)), "found", at(.05)},
		{"near the start of the day", whole, changedAt(at(23.9)), "found", at(23.9)},
		{"nothing changed", whole, changedAt(0), "none", 0},
		{"the latest of two changes", whole, func(t int64) string {
			if t > at(9.5) && t < at(3.2) {
				return "car"
			}
			return "empty"
		}, "found", at(3.2)},
		{"blocked at the change", whole, func(t int64) string {
			if t > at(6.9) && t < at(6.1) {
				return ""
			}
			return changedAt(at(6.5))(t)
		}, "blocked", at(6.5)},
		{"blocked for hours elsewhere", whole, func(t int64) string {
			if t > at(6) && t < at(2) {
				return ""
			}
			return changedAt(at(8.4))(t)
		}, "found", at(8.4)},
		{"always blocked", whole, func(int64) string { return "" }, "unclear", 0},
		{"changed while nothing was recorded", []span{{Start: start, End: at(9)}, {Start: at(6), End: until}}, changedAt(at(7)), "gap", at(7)},
		{"recorded in short pieces", []span{{Start: at(8), End: at(7.9)}, {Start: at(5), End: at(4.9)}, {Start: at(1), End: at(.9)}}, changedAt(at(4.95)), "found", at(4.95)},
		{"recorded only just now", []span{{Start: until - 5, End: until}}, changedAt(0), "none", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			var s lookbacks
			l := &lookback{Start: start, From: start, Until: until, pictures: map[string][]byte{}}
			state, err := s.search(t.Context(), l, c.spans, []byte(c.world(until)), func(_ context.Context, at int64, reference []byte) ([]byte, string, error) {
				if _, in := recordedBefore(c.spans, at); !in {
					t.Fatalf("asked for %d, which was not recorded", at)
				}
				now := c.world(at)
				switch {
				case now == "":
					return []byte(now), spotBlocked, nil
				case now == string(reference) || string(reference) == "":
					return []byte(now), spotSame, nil
				}
				return []byte(now), spotChanged, nil
			})
			if err != nil || state != c.state || l.Looked > 40 {
				t.Fatalf("%s after %d pictures, %v; %d to %d", state, l.Looked, err, l.From, l.Until)
			}
			if c.near == 0 {
				return
			}
			if l.From > c.near || l.Until < c.near || !l.Sure || string(l.pictures["before"]) == string(l.pictures["after"]) {
				t.Errorf("answered %d to %d (sure %v), changed at %d", l.From, l.Until, l.Sure, c.near)
			}
			if state == "found" && l.Until-l.From > lookbackClose {
				t.Errorf("range of %d s", l.Until-l.From)
			}
		})
	}

	t.Run("one wrong answer does not become a result", func(t *testing.T) {
		var s lookbacks
		l := &lookback{Start: start, From: start, Until: until, pictures: map[string][]byte{}}
		world := changedAt(at(10.4))
		wrong := true
		state, err := s.search(t.Context(), l, whole, []byte("empty"), func(_ context.Context, at int64, reference []byte) ([]byte, string, error) {
			now := world(at)
			if at < until-3*3600+5 && wrong {
				wrong = false
				return []byte(now), spotChanged, nil
			}
			if now == string(reference) {
				return []byte(now), spotSame, nil
			}
			return []byte(now), spotChanged, nil
		})
		if err != nil || state != "found" || l.From > at(10.4) || l.Until < at(10.4) {
			t.Errorf("%s %v: %d to %d", state, err, l.From, l.Until)
		}
	})
	t.Run("AI fails midway", func(t *testing.T) {
		var s lookbacks
		l := &lookback{Start: start, Until: until, pictures: map[string][]byte{}}
		if _, err := s.search(t.Context(), l, whole, nil, func(context.Context, int64, []byte) ([]byte, string, error) {
			if l.Looked == 4 {
				return nil, "", errors.New("down")
			}
			return nil, spotSame, nil
		}); err == nil {
			t.Error("the failure was hidden")
		}
	})
	t.Run("endless doubt stops", func(t *testing.T) {
		var s lookbacks
		l := &lookback{Start: start, Until: until, pictures: map[string][]byte{}}
		n := 0
		s.search(t.Context(), l, whole, nil, func(context.Context, int64, []byte) ([]byte, string, error) {
			n++
			return nil, []string{spotChanged, spotSame, spotBlocked}[n%3], nil
		})
		if n > lookbackPictures {
			t.Errorf("%d pictures", n)
		}
	})
}

func paint(box bool) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 640, 360))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.Gray{120}), image.Point{}, draw.Src)
	if box {
		draw.Draw(img, image.Rect(300, 160, 340, 200), image.NewUniform(color.Gray{30}), image.Point{}, draw.Src)
	}
	var b bytes.Buffer
	jpeg.Encode(&b, img, nil)
	return b.Bytes()
}

func TestSpotPictures(t *testing.T) {
	sp := spot{.4, .4, .2, .2}
	with, err1 := cutSpot(t.Context(), paint(true), sp)
	again, err2 := cutSpot(t.Context(), paint(true), sp)
	without, err3 := cutSpot(t.Context(), paint(false), sp)
	if err := errors.Join(err1, err2, err3); err != nil {
		t.Fatal(err)
	}
	if !nearlyEqual(with, again) || nearlyEqual(with, without) {
		t.Error("the pictures were compared wrongly")
	}
	if _, err := cutSpot(t.Context(), paint(true), spot{0, 0, .01, .01}); !errors.Is(err, errSpotSmall) {
		t.Errorf("a tiny spot: %v", err)
	}
	if _, err := cutSpot(t.Context(), paint(true), spot{.8, .8, .2, .2}); err != nil {
		t.Errorf("a spot in the corner: %v", err)
	}
}

func TestLookbackBelongsToItsOwner(t *testing.T) {
	a, f := testApp(t), newFakeCamera(t, "Generic")
	if err := a.store.saveCamera(f.camera()); err != nil {
		t.Fatal(err)
	}
	token := func(name string, r role) (int64, string) {
		email := name + "@example.com"
		a.store.putUser("google", email, r)
		u, err := a.store.signIn("google", email, email, name)
		if err != nil {
			t.Fatal(err)
		}
		s, err := a.store.createSession(u.ID)
		if err != nil {
			t.Fatal(err)
		}
		return u.ID, s
	}
	an, anToken := token("an", operator)
	_, binhToken := token("binh", operator)
	_, chiToken := token("chi", viewer)
	p := newPhone(t, a)
	area := map[string]any{"x": .4, "y": .4, "w": .2, "h": .2}

	if status, body := p.api("POST", "/api/cameras/cam/lookback", anToken, area); status != 422 || !strings.Contains(body, "no_ai") {
		t.Errorf("without AI: %d %s", status, body)
	}
	a.asker.Store(&asker{})
	a.store.db.Exec(`UPDATE users SET ai_allowed = TRUE`)
	if status, _ := p.api("POST", "/api/cameras/cam/lookback", chiToken, area); status != 403 {
		t.Errorf("a viewer started a search: %d", status)
	}
	for _, bad := range []map[string]any{{"x": .9, "y": 0, "w": .2, "h": .2}, {"x": 0, "y": 0, "w": 0, "h": .2}, {"x": 0, "y": 0, "w": .2, "h": .2, "until": 5}} {
		if status, _ := p.api("POST", "/api/cameras/cam/lookback", anToken, bad); status != 400 {
			t.Errorf("%v: %d", bad, status)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	a.lookbacks.list = map[string]*lookback{"s": {ID: "s", CameraID: "cam", State: "running", userID: an, cancel: cancel, pictures: map[string][]byte{"current": {1}}}}
	if status, body := p.api("POST", "/api/cameras/cam/lookback", binhToken, area); status != 409 {
		t.Errorf("a second search on one camera: %d %s", status, body)
	}
	for _, path := range []string{"/api/lookbacks/s", "/api/lookbacks/s/pictures/current"} {
		if status, _ := p.api("GET", path, anToken, nil); status != 200 {
			t.Errorf("own search %s: %d", path, status)
		}
		if status, _ := p.api("GET", path, binhToken, nil); status != 404 {
			t.Errorf("someone else's search %s: %d", path, status)
		}
	}
	if status, _ := p.api("DELETE", "/api/lookbacks/s", binhToken, nil); status != 404 || ctx.Err() != nil {
		t.Error("someone else stopped the search")
	}
	if status, _ := p.api("DELETE", "/api/lookbacks/s", anToken, nil); status != 204 || ctx.Err() == nil || a.lookbacks.list["s"].State != "stopped" {
		t.Error("the search went on")
	}
	if err := a.store.setAccess(an, access{Limited: true}); err != nil {
		t.Fatal(err)
	}
	if status, _ := p.api("GET", "/api/lookbacks/s", anToken, nil); status != 404 {
		t.Errorf("still readable without access to the camera: %d", status)
	}
}
