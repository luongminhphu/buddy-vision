package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestGadgets(t *testing.T) {
	a := testApp(t)
	a.push = &pusher{}
	f := newFakeCamera(t, "ACME")
	a.store.saveCamera(f.camera())
	sign := func(email string, r role) string {
		a.store.putUser("google", email, r)
		u, _ := a.store.signIn("google", email, email, email)
		token, _ := a.store.createSession(u.ID)
		return token
	}
	boss, helper, kid := sign("boss@gmail.com", admin), sign("helper@gmail.com", operator), sign("kid@gmail.com", viewer)
	p := newPhone(t, a)
	call := func(token, method, path string, in any, want int) string {
		t.Helper()
		status, body := p.api(method, path, token, in)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, body)
		}
		return body
	}
	var offer struct {
		Found  []gadget
		Silent []string
	}
	json.Unmarshal([]byte(call(boss, "GET", "/api/gadgets/found", nil, 200)), &offer)
	if len(offer.Found) != 2 || offer.Found[1].Option != "relay/door" || offer.Found[0].On != "tt:Wiper|On" || len(offer.Silent) != 0 {
		t.Fatalf("found: %+v", offer)
	}
	light := offer.Found[1]
	light.Name, light.Kind = "Đèn sân", "light"
	call(helper, "POST", "/api/gadgets", light, 403)
	wrong := light
	wrong.Option = "system/reboot"
	call(boss, "POST", "/api/gadgets", wrong, http.StatusUnprocessableEntity)
	call(boss, "POST", "/api/gadgets", light, 204)
	now := func() gadget {
		t.Helper()
		var list []gadget
		json.Unmarshal([]byte(call(kid, "GET", "/api/gadgets", nil, 200)), &list)
		if len(list) != 1 {
			t.Fatalf("%+v", list)
		}
		return list[0]
	}
	sent := func() string { f.mu.Lock(); defer f.mu.Unlock(); return f.bodies["SetRelayOutputState"] }
	press := "/api/gadgets/1/switch"
	call(kid, "POST", press, map[string]any{"on": true}, 403)
	call(helper, "POST", press, map[string]any{"on": true}, 204)
	if g := now(); !g.IsOn || g.OffAt != 0 || !strings.Contains(sent(), ">active<") {
		t.Errorf("on: %+v %s", g, sent())
	}

	// A watch must not shorten what somebody switched on for longer.
	w := watch{Kind: "person", Name: "Sân", CameraID: "cam", Enabled: true, Switches: []switching{{1, 60}}}
	call(boss, "POST", "/api/watches", w, 204)
	list, _ := a.store.watches()
	a.react(list[0])
	time.Sleep(100 * time.Millisecond)
	if g := now(); g.OffAt != 0 {
		t.Errorf("shortened: %+v", g)
	}
	call(helper, "POST", press, map[string]any{"on": false}, 204)
	if g := now(); g.IsOn || !strings.Contains(sent(), ">inactive<") {
		t.Errorf("off: %+v", g)
	}
	a.raise(list[0], "Có người ở Sân", time.Now())
	for start := time.Now(); !now().IsOn || !strings.Contains(sent(), ">active<"); time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > 5*time.Second {
			t.Fatal("the watch switched nothing on")
		}
	}
	a.switchOffDue(t.Context(), time.Now())
	if !now().IsOn {
		t.Error("off too early")
	}
	a.switchOffDue(t.Context(), time.Now().Add(2*time.Minute))
	if g := now(); g.IsOn || g.OffAt != 0 || !strings.Contains(sent(), ">inactive<") {
		t.Errorf("still on: %+v", g)
	}

	// An app that doesn't know about switching leaves it as it was.
	call(boss, "PUT", "/api/watches/1", map[string]any{"kind": "person", "name": "Sân", "cameraId": "cam", "enabled": true}, 204)
	if list, _ := a.store.watches(); len(list[0].Switches) != 1 {
		t.Error("an older app removed the light")
	}
	// A lock is never opened by a watch, and not by an operator.
	light.Kind = "lock"
	call(boss, "PUT", "/api/gadgets/1", light, 204)
	if list, _ := a.store.watches(); len(list[0].Switches) != 0 {
		t.Error("a watch can still open the lock")
	}
	call(boss, "POST", "/api/watches", w, 400)
	call(helper, "POST", press, map[string]any{"on": true}, 403)
	call(boss, "POST", press, map[string]any{"on": true}, 204)
	if g := now(); g.OffAt == 0 || g.OffAt > time.Now().Unix()+10 {
		t.Errorf("a lock stays open: %+v", g)
	}

	// Whatever goes wrong, it is tried until it is off.
	f.Close()
	a.forget("cam")
	a.switchOffDue(t.Context(), time.Now().Add(time.Hour))
	if g := now(); !g.IsOn || g.OffAt == 0 || g.Problem == "" {
		t.Errorf("given up: %+v", g)
	}
}
