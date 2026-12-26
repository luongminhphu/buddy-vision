package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestPresence(t *testing.T) {
	a, f := testApp(t), newFakeCamera(t, "Generic")
	a.store.saveCamera(f.camera())
	tokens := map[string]string{}
	for email, r := range map[string]role{"boss@gmail.com": admin, "op@gmail.com": operator, "view@gmail.com": viewer} {
		a.store.putUser("google", email, r)
		u, err := a.store.signIn("google", email, email, email)
		if err != nil {
			t.Fatal(err)
		}
		tokens[email], _ = a.store.createSession(u.ID)
	}
	p := newPhone(t, a)
	for _, email := range []string{"op@gmail.com", "view@gmail.com"} {
		if status, body := p.api("GET", "/api/presence", tokens[email], nil); status != 403 {
			t.Errorf("%s: %d %s", email, status, body)
		}
	}
	never := func(context.Context) (string, error) { return "", context.Canceled }
	session := hashToken(tokens["view@gmail.com"])
	id := a.live.issue(session, "cam", "main", false, source{address: never})
	a.live.issue(session, "cam", "sub", false, source{address: never}) // the light picture of the same camera is one thing to watch
	get := func() map[string]presence {
		t.Helper()
		status, body := p.api("GET", "/api/presence", tokens["boss@gmail.com"], nil)
		var list []presence
		if err := json.Unmarshal([]byte(body), &list); status != 200 || err != nil {
			t.Fatalf("%d %s", status, body)
		}
		by := map[string]presence{}
		for _, x := range list {
			by[x.Name] = x
		}
		return by
	}
	got := get()["view@gmail.com"]
	if len(got.Watching) != 1 || got.Watching[0].CameraID != "cam" || got.Watching[0].CameraName == "" || !got.Active || got.Devices != 1 {
		t.Errorf("watching: %+v", got)
	}
	a.live.mu.Lock()
	for _, x := range a.live.tickets {
		x.lastUsed = time.Now().Add(-time.Minute) // closed the page
	}
	a.live.mu.Unlock()
	if got := get()["view@gmail.com"]; len(got.Watching) != 0 {
		t.Errorf("still watching %s: %+v", id, got)
	}
	a.store.db.Exec(`UPDATE sessions SET last_seen = last_seen - 7200`)
	a.seen.Clear()
	if by := get(); by["view@gmail.com"].Active || !by["boss@gmail.com"].Active {
		t.Errorf("active: %+v", by)
	}
	a.store.deleteSession(session)
	if _, ok := get()["view@gmail.com"]; ok {
		t.Error("signed out but listed")
	}
}
