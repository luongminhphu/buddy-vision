package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestJudgeRhythm(t *testing.T) {
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.Local)
	today := dayOf(now)
	days := func(n int, minutes ...int) map[time.Time]time.Time { // the first ones differ, the rest are at 06:00
		m := map[time.Time]time.Time{}
		for i := range n {
			at := 120
			if i < len(minutes) {
				at = minutes[i]
			}
			day := today.AddDate(0, 0, -1-i)
			m[day] = day.Add(time.Duration(at) * time.Minute)
		}
		return m
	}
	seen := days(3)
	seen[today] = today.Add(2 * time.Hour)
	for name, c := range map[string]struct {
		firsts map[time.Time]time.Time
		blind  bool
		now    time.Time
		want   string
	}{
		"up":                             {seen, true, now, "started"},
		"too few days":                   {days(6), false, now, "learning"},
		"before the usual time is over":  {days(7), false, today.Add(170 * time.Minute), "waiting"},
		"later than ever":                {days(7), false, now, "late"},
		"one odd day changes nothing":    {days(8, 700), false, now, "late"},
		"two late days do":               {days(8, 300, 300), false, now, "waiting"},
		"a camera that did not see":      {days(7), true, now, "unknown"},
		"at night it is still yesterday": {days(7), false, time.Date(2026, 12, 28, 2, 0, 0, 0, time.Local), "late"},
	} {
		if got := judgeRhythm(c.firsts, c.blind, c.now); got.State != c.want {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := judgeRhythm(days(7), false, now); got.Usual != "06:00" {
		t.Errorf("usual: %+v", got)
	}
}

func TestRhythmIsTheirOwn(t *testing.T) {
	a := testApp(t)
	for _, id := range []string{"kitchen", "other"} {
		a.store.saveCamera(camera{ID: id, Name: id, URL: "http://" + id + "/", Username: "u"})
	}
	sign := func(email string, r role) (int64, string) {
		a.store.putUser("google", email, r)
		u, _ := a.store.signIn("google", email, email, email[:3])
		token, _ := a.store.createSession(u.ID)
		return u.ID, token
	}
	mumID, mum := sign("mum@gmail.com", viewer)
	sonID, son := sign("son@gmail.com", admin)
	_, kid := sign("kid@gmail.com", viewer)
	a.store.setAccess(mumID, access{Limited: true, Cameras: []string{"kitchen"}})
	p := newPhone(t, a)
	type answer struct {
		Mine   *rhythm
		Now    *rhythmNow
		People []struct{ ID int64 }
		Shared []rhythmNow
	}
	see := func(token string) (x answer) {
		t.Helper()
		status, body := p.api("GET", "/api/rhythm", token, nil)
		if json.Unmarshal([]byte(body), &x); status != 200 {
			t.Fatalf("%d %s", status, body)
		}
		return x
	}
	now := time.Now()
	for i := range 10 { // before she agreed: none of our business
		a.store.addEvent("kitchen", "person", dayOf(now).AddDate(0, 0, -i-1).Add(2*time.Hour))
	}
	for _, bad := range []rhythm{{Cameras: []string{"other"}, People: []int64{sonID}}, {People: []int64{sonID}}} {
		if status, _ := p.api("PUT", "/api/rhythm", mum, bad); status != 400 && status != 404 {
			t.Errorf("%+v: %d", bad, status)
		}
	}
	if status, body := p.api("PUT", "/api/rhythm", mum, rhythm{Cameras: []string{"kitchen"}}); status != 204 || see(mum).Mine == nil || len(see(son).Shared) != 0 {
		t.Errorf("turned on before anybody may see it: %d %s", status, body)
	}
	if status, body := p.api("PUT", "/api/rhythm", mum, rhythm{Cameras: []string{"kitchen"}, People: []int64{sonID}}); status != 204 {
		t.Fatalf("%d %s", status, body)
	}
	if x := see(mum); x.Mine == nil || x.Now == nil || x.Now.State != "learning" || x.Now.Days != 0 || len(x.People) != 2 {
		t.Errorf("hers: %+v", x)
	}
	if x := see(son); x.Mine != nil || len(x.Shared) != 1 || x.Shared[0].Name != "mum" {
		t.Errorf("shown to him: %+v", x)
	}
	if x := see(kid); len(x.Shared) != 0 {
		t.Errorf("shown to somebody else: %+v", x)
	}

	// With enough days: a silent morning means something only if the camera was watching.
	a.store.db.Exec(`UPDATE rhythms SET since = $1`, now.AddDate(0, 0, -20).Unix())
	noon := dayOf(now).Add(8 * time.Hour)
	r := rhythm{Cameras: []string{"kitchen"}, since: now.AddDate(0, 0, -20).Unix()}
	if x, err := a.rhythmNow(r, noon); err != nil || x.State != "unknown" {
		t.Errorf("without measurements: %+v %v", x, err)
	}
	for at := dayOf(noon); at.Before(noon); at = at.Add(5 * time.Minute) {
		a.store.db.Exec(`INSERT INTO camera_samples (camera_id, at, ms) VALUES ('kitchen', $1, 3)`, at.Unix())
	}
	if x, _ := a.rhythmNow(r, noon); x.State != "late" || x.Usual != "06:00" {
		t.Errorf("the camera saw nobody: %+v", x)
	}
	a.setSilent("kitchen", "failed")
	if x, _ := a.rhythmNow(r, noon); x.State != "unknown" {
		t.Errorf("a camera that tells nothing: %+v", x)
	}
	if p.api("DELETE", "/api/rhythm", mum, nil); len(see(son).Shared) != 0 {
		t.Error("still shown after she turned it off")
	}
}
