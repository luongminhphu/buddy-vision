package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
)

func TestDomainFollowsThePublicAddress(t *testing.T) {
	var mu sync.Mutex                                             // the third service may still be answering when two agree
	seen := []string{"116.100.7.7", "116.100.7.7", "116.100.7.7"} // what the three services answer
	see := func(answers ...string) {
		mu.Lock()
		defer mu.Unlock()
		seen = answers
	}
	records := []dnsRecord{{ID: "r1", Name: "smart.example.com", Type: "A", Content: "116.100.1.1", TTL: 1}, {ID: "r2", Name: "www.example.com", Type: "A", Content: "116.100.1.1"}}
	var patches []string
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n := strings.TrimPrefix(r.URL.Path, "/ip"); n != r.URL.Path {
			mu.Lock()
			text := seen[n[0]-'0']
			mu.Unlock()
			if n == "0" {
				text = "fl=1\nip=" + text + "\nts=2\n"
			}
			io.WriteString(w, text)
			return
		}
		answer := func(v any) { writeJSON(w, 200, map[string]any{"success": true, "errors": []any{}, "result": v}) }
		switch {
		case r.Header.Get("Authorization") != "Bearer good":
			writeJSON(w, 403, map[string]any{"success": false, "errors": []any{map[string]any{"code": 9109, "message": "no"}}})
		case r.URL.Path == "/zones" && r.URL.Query().Get("name") == "example.com":
			answer([]map[string]string{{"id": "z", "name": "example.com"}})
		case r.URL.Path == "/zones":
			answer([]any{})
		case r.Method == "GET":
			answer(records)
		default:
			raw, _ := io.ReadAll(r.Body)
			patches = append(patches, r.Method+" "+r.URL.Path+" "+string(raw))
			json.Unmarshal(raw, &records[0])
			answer(records[0])
		}
	}))
	defer web.Close()
	oldAPI, oldServices := cloudflareAPI, addressServices
	defer func() { cloudflareAPI, addressServices = oldAPI, oldServices }()
	cloudflareAPI, addressServices = web.URL, []string{web.URL + "/ip0", web.URL + "/ip1", web.URL + "/ip2"}
	t.Setenv("BV_DOMAIN", "smart.example.com")
	t.Setenv("CLOUDFLARE_API_TOKEN", "bad")

	a := testApp(t)
	a.store.putUser("google", "a@x.vn", admin)
	u, _ := a.store.signIn("google", "a@x.vn", "a", "a")
	token, _ := a.store.createSession(u.ID)
	p := newPhone(t, a)
	turnOn := func() int {
		status, _ := p.api("PUT", "/api/address", token, map[string]bool{"on": true})
		return status
	}
	refused := func(why string) {
		t.Helper()
		if on, _, _ := a.store.address(); turnOn() != 422 || on || len(patches) > 0 {
			t.Errorf("%s: on %v, changes %v", why, on, patches)
		}
	}
	refused("a token that Cloudflare refuses")
	t.Setenv("CLOUDFLARE_API_TOKEN", "good")
	see("116.100.7.7", "nonsense", "8.8.8.8")
	refused("services that disagree")
	see("100.64.3.3", "100.64.3.3", "192.168.1.1")
	refused("addresses that are not public")
	see("116.100.7.7", "", "116.100.7.7")
	records[0].Content = "192.168.1.3"
	refused("a domain that points home on purpose")
	records[0].Content = "100.90.1.1"
	refused("a domain that points to Tailscale")
	records[0].Content = "116.100.1.1"
	records[1].Name = "smart.example.com"
	refused("two records for the domain")
	records[1].Name = "www.example.com"

	if status := turnOn(); status != 204 {
		t.Fatalf("not turned on: %d", status)
	}
	if want := `PATCH /zones/z/dns_records/r1 {"name":"smart.example.com","type":"A","content":"116.100.7.7","ttl":1}`; len(patches) != 1 || patches[0] != want {
		t.Fatalf("changes %q", patches)
	}
	if moved, err := a.followAddress(t.Context(), "good"); moved || err != nil || len(patches) != 1 {
		t.Errorf("an unchanged address: %v %v %v", moved, err, patches)
	}
	_, raw := p.api("GET", "/api/address", token, nil)
	if !strings.Contains(raw, `"ip":"116.100.7.7"`) || !strings.Contains(raw, `"on":true`) || strings.Contains(raw, `"changedAt":0`) || strings.Contains(raw, "good") {
		t.Errorf("admins see %s", raw)
	}
	see("", "", "")
	if a.followAddress(t.Context(), "good"); len(patches) != 1 {
		t.Error("changed without an address")
	}
	if _, raw = p.api("GET", "/api/address", token, nil); !strings.Contains(raw, "Chưa xác định chắc") {
		t.Errorf("the error is not shown: %s", raw)
	}
}

func TestAServiceNobodyWaitsForIsNoProblem(t *testing.T) {
	var log strings.Builder
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(old)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if askAddress(ctx, "http://127.0.0.1:1"); log.Len() > 0 {
		t.Errorf("two others agreed already, and it was logged: %s", log.String())
	}
	if askAddress(t.Context(), "http://127.0.0.1:1"); !strings.Contains(log.String(), "public address not told") {
		t.Error("a service that does not answer was not logged")
	}
}

func TestIsPublic(t *testing.T) {
	for ip, want := range map[string]bool{"116.100.131.2": true, "8.8.8.8": true, "192.168.1.3": false, "10.0.0.1": false, "172.20.0.1": false, "100.64.0.1": false, "100.127.9.9": false, "127.0.0.1": false, "169.254.1.1": false, "0.0.0.0": false, "255.255.255.255": false, "2606:4700::1": false} {
		if got := isPublic(netip.MustParseAddr(ip)); got != want {
			t.Errorf("%s: %v", ip, got)
		}
	}
	if isPublic(netip.Addr{}) {
		t.Error("no address counts as public")
	}
}
