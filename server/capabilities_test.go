package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestCapabilities(t *testing.T) {
	c := newFirmwareCamera(t, "Dahua")
	b := newFirmwareBench(t, c)
	type row struct {
		CameraID string
		ReadAt   int64
		Can      []capability
	}
	read := func() (row, map[string]string) {
		t.Helper()
		status, body := b.p.api("GET", "/api/capabilities", b.tokens[admin], nil)
		var rows []row
		if err := json.Unmarshal([]byte(body), &rows); status != 200 || err != nil || len(rows) != 1 || len(rows[0].Can) != len(capabilities) {
			t.Fatalf("%d %s", status, body)
		}
		short := map[string]string{}
		for _, x := range rows[0].Can {
			short[x.ID] = x.Has
			if x.On != nil {
				short[x.ID] += map[bool]string{true: " on", false: " off"}[*x.On]
			}
		}
		return rows[0], short
	}
	if status, _ := b.p.api("GET", "/api/capabilities", b.tokens[operator], nil); status != 403 {
		t.Errorf("operator: %d", status)
	}
	if r, can := read(); r.ReadAt != 0 || can["person"] != "unknown" || can["turn"] == "no" && len(b.a.conns) == 0 {
		t.Errorf("never read: %v", can)
	}
	b.p.api("GET", "/api/cameras/cam/options", b.tokens[admin], nil)
	b.a.store.addEvent("cam", "intrusion", time.Now())
	b.a.store.addEvent("cam", "person", time.Now())
	c.mu.Lock()
	c.paths = nil
	c.mu.Unlock()
	r, can := read()
	for id, want := range map[string]string{"person": "yes", "vehicle": "unknown", "motion": "yes on", "line": "yes off", "area": "yes", "speaker": "unknown", "output": "yes"} {
		if can[id] != want {
			t.Errorf("%s: %q, want %q", id, can[id], want)
		}
	}
	c.mu.Lock()
	if r.ReadAt == 0 || len(c.paths) > 0 {
		t.Errorf("read at %d, asked %v", r.ReadAt, c.paths)
	}
	c.mu.Unlock()
}

func TestCapabilitiesAreNotGuessed(t *testing.T) {
	find := func(list []capability, id string) string {
		for _, c := range list {
			if c.ID == id {
				return c.Has + map[bool]string{true: " on", false: ""}[c.On != nil && *c.On]
			}
		}
		return ""
	}
	human := func(smart string) []option {
		return []option{{ID: "dahua/SmartMotionDetect[0].Enable", Kind: "toggle", Value: smart}, {ID: "dahua/SmartMotionDetect[0].ObjectTypes.Human", Kind: "toggle", Value: "true"}}
	}
	fixed, model := false, "DH-IPC-HFW2230SP-S-S2"
	for _, x := range []struct {
		name, id, got, want string
	}{
		{"documented", "person", find(capabilitiesOf(nil, model, nil, nil, nil), "person"), "no"},
		{"the camera knows better than the document", "person", find(capabilitiesOf(human("true"), model, nil, nil, nil), "person"), "yes on"},
		{"main switch off", "person", find(capabilitiesOf(human("false"), "", nil, nil, nil), "person"), "yes"},
		{"a note is no switch", "person", find(capabilitiesOf([]option{personNote("x")}, "IPC-GK2C-5C0WR", nil, nil, nil), "person"), "unknown"},
		{"fixed", "turn", find(capabilitiesOf(nil, "", &fixed, nil, nil), "turn"), "no"},
		{"wired siren", "siren", find(capabilitiesOf(nil, "", nil, nil, []gadget{{Kind: "siren", IsOn: true}}), "siren"), "yes on"},
	} {
		if x.got != x.want {
			t.Errorf("%s: %q, want %q", x.name, x.got, x.want)
		}
	}
	for _, k := range capabilities {
		if english(k.label) == k.label || strings.TrimSpace(k.label) == "" {
			t.Errorf("%s has no English name", k.id)
		}
	}
}
