package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// yard draws what a camera sees: every part has its own colour, the sun reaches the line
// from 9:00 to 13:00 and the car from 14:00 to 16:00, and the camera changes its exposure as it likes.
func yard(at time.Time, cloudy bool, rnd *rand.Rand) sunFrame {
	minute := at.Hour()*60 + at.Minute()
	exposure := 0.6 + 0.5*rnd.Float64()
	f := sunFrame{at: at, grey: make([]byte, sunWide*sunHigh)}
	for i := range f.grey {
		x, y := i%sunWide, i/sunWide
		material := 0.05 + 0.2*float64(i*7919%101)/100
		from, to := 0, 0
		switch {
		case x < 10 && y < 9:
			from, to = 9*60, 13*60
		case x >= 20 && y >= 9:
			from, to = 14*60, 16*60
		case x >= 20: // a wall that has sun nearly all day
			from, to = 7*60, 17*60
		}
		v := material * exposure
		if !cloudy && minute >= from && minute < to {
			v *= 4
		}
		v *= 0.95 + 0.1*rnd.Float64()
		f.grey[i] = byte(255 * math.Pow(min(v, 1), 1/2.2))
	}
	return f
}

func TestSunHours(t *testing.T) {
	areas := func() []sunArea {
		return []sunArea{{Name: "Dây phơi", X: 0.05, Y: 0.05, W: 0.2, H: 0.3}, {Name: "Xe", X: 0.7, Y: 0.6, W: 0.2, H: 0.3}, {Name: "Hiên", X: 0.4, Y: 0.6, W: 0.1, H: 0.2}}
	}
	rnd := rand.New(rand.NewPCG(1, 2))
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	var frames []sunFrame
	until := func(end time.Time) {
		at := start
		if len(frames) > 0 {
			at = frames[len(frames)-1].at.Add(sunEvery)
		}
		for ; !at.After(end); at = at.Add(sunEvery) {
			if m := at.Hour()*60 + at.Minute(); m >= sunMinute && m < sunLastMinute {
				frames = append(frames, yard(at, at.Day()%3 == 2, rnd)) // the 2nd, 5th, 8th… are cloudy
			}
		}
	}
	learn := func(day, hour, minute int) []sunArea {
		now := start.AddDate(0, 0, day-1).Add(time.Duration(hour*60+minute) * time.Minute)
		until(now)
		list := areas()
		learnSun(frames, list, now)
		return list
	}
	if list := learn(1, 17, 0); list[0].Text != "Đang học, mới có 1 ngày nắng" || len(list[0].Hours) != 0 {
		t.Errorf("after one day: %+v", list[0])
	}
	if list := learn(2, 17, 0); list[0].Text != "Đang học, mới có 1 ngày nắng" {
		t.Errorf("a cloudy day counted: %+v", list[0])
	}
	list := learn(13, 10, 30)
	if got := fmt.Sprint(list[0].Hours, list[1].Hours, list[2].Hours); got != "[{540 780}] [{840 960}] []" {
		t.Errorf("hours: %s", got)
	}
	for i, want := range []string{"Còn nắng khoảng 2 giờ 30 phút", "Thường có nắng từ khoảng 14:00", "Gần đây chỗ này không có nắng"} {
		if list[i].Text != want {
			t.Errorf("%s: %q, want %q", list[i].Name, list[i].Text, want)
		}
	}
	if list := learn(13, 16, 30); list[0].Text != "Hôm nay đã hết nắng" {
		t.Errorf("evening: %q", list[0].Text)
	}
	if list := learn(14, 10, 30); list[0].Text != "Đang nhiều mây, chưa chắc có nắng" || fmt.Sprint(list[0].Hours) != "[{540 780}]" {
		t.Errorf("under cloud: %+v", list[0])
	}
	learnSun(nil, areas(), time.Now()) // nothing seen yet must not fail
}

func TestSunGreySkipsNight(t *testing.T) {
	picture := func(c color.Color) []byte {
		img := image.NewRGBA(image.Rect(0, 0, 320, 180))
		for i := range 320 * 180 {
			img.Set(i%320, i/320, c)
		}
		var b bytes.Buffer
		jpeg.Encode(&b, img, nil)
		return b.Bytes()
	}
	for name, c := range map[string]color.Color{"infrared": color.RGBA{120, 120, 120, 255}, "dark": color.RGBA{20, 12, 8, 255}} {
		if _, ok := sunGrey(picture(c)); ok {
			t.Errorf("used an %s picture", name)
		}
	}
	grey, ok := sunGrey(picture(color.RGBA{140, 120, 90, 255}))
	if !ok || len(grey) != sunWide*sunHigh || grey[0] < 115 || grey[0] > 130 {
		t.Errorf("day picture: %v %d", ok, grey[:min(1, len(grey))])
	}
	if _, ok := sunGrey([]byte("no picture")); ok {
		t.Error("used rubbish")
	}
}

func TestSunAreas(t *testing.T) {
	a := testApp(t)
	a.store.saveCamera(camera{ID: "c1", Name: "Sân", URL: "http://x/", Username: "u"})
	a.store.putUser("google", "boss@gmail.com", admin)
	a.store.putUser("google", "kid@gmail.com", viewer)
	token := func(email string) string {
		u, _ := a.store.signIn("google", email, email, "x")
		s, _ := a.store.createSession(u.ID)
		return s
	}
	p, boss, kid := newPhone(t, a), token("boss@gmail.com"), token("kid@gmail.com")
	line := map[string]any{"name": " Dây phơi ", "x": 0.1, "y": 0.1, "w": 0.3, "h": 0.2}
	save := func(who string, relearn bool, areas ...any) (int, string) {
		return p.api("PUT", "/api/cameras/c1/sun", who, map[string]any{"areas": append([]any{}, areas...), "relearn": relearn})
	}
	if status, _ := save(kid, false, line); status != 403 {
		t.Errorf("a viewer drew an area: %d", status)
	}
	if status, _ := p.api("PUT", "/api/cameras/nope/sun", boss, map[string]any{"areas": []any{line}}); status != 404 {
		t.Errorf("unknown camera: %d", status)
	}
	for _, bad := range [][]any{{line, line, line, line}, {map[string]any{"name": "", "w": 0.5, "h": 0.5}}, {map[string]any{"name": "x", "x": 0.8, "w": 0.5, "h": 0.5}}} {
		if status, _ := save(boss, false, bad...); status != 400 {
			t.Errorf("accepted %v", bad)
		}
	}
	if status, body := save(boss, false, line, map[string]any{"name": "Xe", "x": 0.5, "y": 0.5, "w": 0.5, "h": 0.5}); status != 200 || !strings.Contains(body, `"name":"Dây phơi"`) {
		t.Fatalf("save: %d %s", status, body)
	}
	count := func() int { list, _ := a.store.sunFrames("c1", time.Unix(0, 0)); return len(list) }
	grey := make([]byte, sunWide*sunHigh)
	a.store.addSunFrame("c1", sunFrame{time.Now().Add(-20 * 24 * time.Hour), grey})
	a.store.addSunFrame("c1", sunFrame{time.Now(), grey})
	if n := count(); n != 1 {
		t.Errorf("%d pictures kept, want only the one from the last two weeks", n)
	}
	if status, body := p.api("GET", "/api/cameras/c1/sun", kid, nil); status != 200 || !strings.Contains(body, "Đang học, chưa có ngày nắng nào") {
		t.Errorf("viewer: %d %s", status, body)
	}
	save(boss, false, line)
	if count() != 1 {
		t.Error("redrawing an area threw the pictures away")
	}
	save(boss, true, line)
	if count() != 0 {
		t.Error("learning again kept the old pictures")
	}
}

func BenchmarkLearnSun(b *testing.B) {
	rnd := rand.New(rand.NewPCG(1, 2))
	var frames []sunFrame
	for i := range 14 * 138 {
		frames = append(frames, yard(time.Unix(int64(i)*300, 0), false, rnd))
	}
	for b.Loop() {
		learnSun(frames, []sunArea{{X: 0.1, Y: 0.1, W: 0.2, H: 0.2}}, time.Now())
	}
}

// roof draws a place seen from above: a share of it is shaded all day, the area has sun from 9:00 to 13:00,
// and rows of sky are on top. A cloud leaves only even light, and makes the sky brighter.
func roof(at time.Time, cloudy bool, shaded, sky int, rnd *rand.Rand) sunFrame {
	minute, exposure := at.Hour()*60+at.Minute(), 0.6+0.5*rnd.Float64()
	f := sunFrame{at: at, grey: make([]byte, sunWide*sunHigh)}
	for i := range f.grey {
		v := 0.05 + 0.05*float64(i*7919%101)/100
		switch x, y := i%sunWide, i/sunWide; {
		case y < sky:
			if v = 0.25; cloudy {
				v = 0.8
			}
		case cloudy:
		case x < 10 && y < 9:
			if minute >= 9*60 && minute < 13*60 {
				v *= 5
			}
		case i*7919%100 >= shaded:
			v *= 5
		}
		f.grey[i] = byte(255 * math.Pow(min(v*exposure*(0.95+0.1*rnd.Float64()), 1), 1/2.2))
	}
	return f
}

func TestSunNeverGuesses(t *testing.T) {
	learn := func(shaded, sky int) sunArea {
		rnd, start := rand.New(rand.NewPCG(1, 2)), time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
		var frames []sunFrame
		for at := start; at.Before(start.AddDate(0, 0, 9)); at = at.Add(sunEvery) {
			if m := at.Hour()*60 + at.Minute(); m >= sunMinute && m < sunLastMinute {
				frames = append(frames, roof(at, at.Day()%3 != 1, shaded, sky, rnd))
			}
		}
		list := []sunArea{{X: 0.05, Y: 0.3, W: 0.2, H: 0.15}}
		learnSun(frames, list, start.AddDate(0, 0, 8).Add(10*time.Hour))
		return list[0]
	}
	if got := learn(3, 0); len(got.Hours) != 0 || got.Text != "Chưa phân biệt được nắng và râm ở chỗ này" {
		t.Errorf("a roof with hardly any shade: %+v", got)
	}
	if got := learn(70, 5); fmt.Sprint(got.Hours) != "[{540 780}]" {
		t.Errorf("bright clouds in the sky: %+v", got)
	}
	noon := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	if got := sunText([]sunHours{{540, 780}}, 5, stale, noon); got != "Chưa có hình mới, chưa chắc có nắng" {
		t.Errorf("camera lost: %q", got)
	}
}
