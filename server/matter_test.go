package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
	"github.com/luongminhphu/buddy-vision/server/spoke/matter/trydevices"
)

func TestMatterFromTheApp(t *testing.T) {
	d := trydevices.Start(t, "hub")
	port := spoke.GatewayPort
	spoke.GatewayPort = 18932
	a, p, token, _, _ := otherHome(t)
	t.Cleanup(func() { a.nodes.station.Forget(); spoke.GatewayPort = port })
	call := func(method, path string, in any, want int) string {
		t.Helper()
		status, body := p.api(method, path, token, in)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, body)
		}
		return body
	}
	things := func() []spoke.Thing {
		t.Helper()
		var list []gatewayView
		if err := json.Unmarshal([]byte(call("GET", "/api/gateways", nil, 200)), &list); err != nil {
			t.Fatal(err)
		}
		return list[0].Things
	}
	call("POST", "/api/nodes/0/matter", map[string]string{"code": d.Codes["hub"]}, 422) // the gateway is off
	call("PUT", "/api/nodes/0/gateway", map[string]bool{"on": true}, 200)
	if body := call("POST", "/api/nodes/0/matter", map[string]string{"code": "123"}, 422); !strings.Contains(body, "11") {
		t.Error(body)
	}
	call("POST", "/api/nodes/0/matter", map[string]string{"code": d.Codes["hub"]}, 204)
	if all := things(); len(all) != 1 || !all[0].Online || !all[0].Paired || !strings.HasPrefix(all[0].ID, "matter/") {
		t.Fatalf("%+v", all)
	}
	f, err := a.store.fabric(0, nil)
	if err != nil || len(f.Nodes) != 1 || f.Nodes[0].Name != "Maker hub" {
		t.Fatal(f, err)
	}
	var sealed []byte
	if err := a.store.db.QueryRow(`SELECT matter_enc FROM gateways WHERE spoke_id IS NULL`).Scan(&sealed); err != nil || bytes.Contains(sealed, []byte("root")) {
		t.Error("the keys lie open", err)
	}
	ready := func() spoke.Thing {
		t.Helper()
		for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
			if all := things(); len(all) == 1 && all[0].Online && len(all[0].Points) == 1 && all[0].Points[0].Value != nil {
				return all[0]
			}
			if time.Since(start) > 15*time.Second {
				t.Fatalf("never ready: %+v", things())
			}
		}
	}
	plug := ready()
	call("PUT", "/api/nodes/0/gateway", map[string]bool{"on": true, "renew": true}, 200) // keeps the devices
	if now := ready(); now.ID != plug.ID {
		t.Error(now)
	}
	call("POST", "/api/gadgets", map[string]any{"node": 0, "name": "Quạt", "kind": "light", "device": plug.ID, "option": plug.Points[0].ID}, 204)
	var gadgets []gadget
	json.Unmarshal([]byte(call("GET", "/api/gadgets", nil, 200)), &gadgets)
	if len(gadgets) != 1 {
		t.Fatal(gadgets)
	}
	call("POST", "/api/nodes/0/matter/remove", map[string]any{"device": "zigbee/0x1"}, 400)
	call("POST", "/api/nodes/0/matter/remove", map[string]any{"device": "matter/1234"}, 409) // nobody answers there
	call("POST", "/api/nodes/0/matter/remove", map[string]any{"device": plug.ID}, 204)
	d.Wait(t, "hub free")
	if all := things(); len(all) != 0 {
		t.Error(all)
	}

	if _, err := a.store.db.Exec(`UPDATE gateways SET matter_enc = NULL`); err != nil { // as before this version
		t.Fatal(err)
	}
	if s, err := a.setupFor(0, true); err != nil || s.Matter == nil || s.Matter.ID == f.ID {
		t.Error(s.Matter, err)
	}
}
