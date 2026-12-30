package main

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"testing"
	"time"
)

// A new route that changes something is either named in deeds or listed here.
func TestDeeds(t *testing.T) {
	source, err := os.ReadFile("http.go")
	if err != nil {
		t.Fatal(err)
	}
	notKept := []string{"DELETE /api/me", "POST /api/me/passkeys/start", "POST /api/router/test", "POST /api/chip/try", "POST /api/imou/check", "POST /api/nodes/{id}/numbers", "POST /api/cameras/{id}/warm", "POST /api/cameras/{id}/live", "POST /api/cameras/{id}/playback", // watching is kept by watchActivity
		"POST /api/devices", "POST /api/browsers", "DELETE /api/browsers", "PUT /api/layout", "POST /api/ask", "POST /api/questions/{id}/refresh",
		"DELETE /api/lookbacks/{id}", "POST /api/discover", "POST /api/automations/try", "POST /api/automations/draft", "POST /api/counter/checkin", "POST /api/counter/{id}/done", "POST /api/channels/{kind}/test",
		"POST /api/update/check", "POST /api/xiaomi/login", "POST /api/backups", "POST /api/backups/restore", "POST /api/backups/saved/{name}/restore", "POST /api/backups/clouds", "POST /api/backups/clouds/{kind}/restore"} // restoring is kept in what was restored
	routes := map[string]bool{}
	for _, m := range regexp.MustCompile(`"((?:POST|PUT|DELETE) /api/[^"]+)", (?:viewer|operator|admin),`).FindAllStringSubmatch(string(source), -1) {
		routes[m[1]] = true
		if (deeds[m[1]] == "") != slices.Contains(notKept, m[1]) {
			t.Errorf("%s: name it in deeds or in notKept", m[1])
		}
	}
	for what := range deeds {
		if !routes[what] && !slices.Contains([]string{"signin", "watch", "replay", "diagnose", "restore"}, what) {
			t.Errorf("%s is no route", what)
		}
	}
}

func TestActivity(t *testing.T) {
	a, f := testApp(t), newFakeCamera(t, "Generic")
	a.store.saveCamera(f.camera())
	tokens, ids := map[role]string{}, map[role]int64{}
	for _, r := range []role{admin, viewer} {
		email := string(r) + "@gmail.com"
		a.store.putUser("google", email, r)
		u, err := a.store.signIn("google", email, email, email)
		if err != nil {
			t.Fatal(err)
		}
		tokens[r], _ = a.store.createSession(u.ID)
		ids[r] = u.ID
	}
	p := newPhone(t, a)
	if status, _ := p.api("GET", "/api/activity", tokens[viewer], nil); status != 403 {
		t.Errorf("viewer: %d", status)
	}
	get := func(query string) []activity {
		t.Helper()
		status, body := p.api("GET", "/api/activity"+query, tokens[admin], nil)
		var list []activity
		if err := json.Unmarshal([]byte(body), &list); status != 200 || err != nil {
			t.Fatalf("%d %s", status, body)
		}
		return list
	}

	// Watching for 40 seconds, then again later, makes two entries.
	a.live.issue(hashToken(tokens[viewer]), "cam", "main", false, source{address: func(context.Context) (string, error) { return "", context.Canceled }})
	now := time.Now()
	at := func(d time.Duration) {
		a.live.mu.Lock()
		for _, x := range a.live.tickets {
			x.lastUsed = now.Add(d)
		}
		a.live.mu.Unlock()
		a.noteWatching(now.Add(d))
	}
	for _, d := range []time.Duration{0, 20 * time.Second, 40 * time.Second, time.Hour} {
		at(d)
	}
	list := get("?user=" + jsonInt(ids[viewer]))
	if len(list) != 2 || list[1].Kind != "watch" || list[1].About != f.camera().Name || list[1].EndedAt-list[1].At != 40 {
		t.Fatalf("watched: %+v", list)
	}

	// A change names the camera even when the change removes it; one that failed is not kept.
	p.api("PUT", "/api/cameras/cam/options", tokens[admin], map[string]string{"id": "none", "value": "secret"})
	if status, body := p.api("DELETE", "/api/cameras/cam", tokens[admin], nil); status >= 300 {
		t.Fatalf("delete: %d %s", status, body)
	}
	if list := get("?user=" + jsonInt(ids[admin])); len(list) != 1 || list[0].Kind != "change" || list[0].Text != "Xoá camera" || list[0].About != f.camera().Name {
		t.Errorf("change: %+v", list)
	}
	if all := get(""); len(all) != 3 || len(get("?before="+jsonInt(all[0].ID))) != 2 {
		t.Errorf("pages: %+v", all)
	}
	if list := get("?kind=change"); len(list) != 1 || list[0].Kind != "change" || len(get("?kind=watch")) != 2 || len(get("?kind=watch&until="+jsonInt(now.Unix()+60))) != 1 {
		t.Errorf("filtered: %+v", list)
	}

	a.noteWatching(now.Add(activityRetention + 30*time.Minute))
	if all := get(""); len(all) != 1 {
		t.Errorf("90 days later: %+v", all)
	}
	a.store.deleteUser(ids[viewer])
	if all := get(""); len(all) != 0 {
		t.Errorf("a removed person's history stays: %+v", all)
	}
}

func jsonInt(n int64) string { raw, _ := json.Marshal(n); return string(raw) }
