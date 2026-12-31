package main

import (
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// A flow that only switches is sent before the database is asked anything, once, and only as the flows are now.
func TestFlowAtOnce(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := spoke.GatewayPort
	spoke.GatewayPort = uint16(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	a, p, token, _, _ := otherHome(t)
	go a.watchNodes(t.Context())
	t.Cleanup(func() { a.nodes.station.Forget(); spoke.GatewayPort = port })
	call := func(method, path string, in any, into any) {
		t.Helper()
		status, body := p.api(method, path, token, in)
		if status != 200 && status != 204 {
			t.Fatalf("%s %s: %d %s", method, path, status, body)
		}
		if into != nil {
			if err := json.Unmarshal([]byte(body), into); err != nil {
				t.Fatal(err)
			}
		}
	}
	var got struct{ Password string }
	call("PUT", "/api/nodes/0/gateway", map[string]bool{"on": true}, &got)
	d := newMQTTDevice(t, got.Password, "zigbee2mqtt/+/set")
	list, err := os.ReadFile("spoke/testdata/zigbee2mqtt-devices.json")
	if err != nil {
		t.Fatal(err)
	}
	const door, plug = "zigbee2mqtt/Cửa chính", "zigbee2mqtt/Ổ cắm quạt"
	d.say("zigbee2mqtt/bridge/state", `{"state":"online"}`)
	d.say("zigbee2mqtt/bridge/devices", string(list))
	d.say(door, `{"contact":true}`)
	d.say(plug, `{"state":"OFF"}`)

	call("POST", "/api/sensors", map[string]any{"node": 0, "name": "Cửa", "kind": "device", "address": "zigbee/0x00158d0000000001", "field": "contact", "measures": "contact"}, nil)
	call("POST", "/api/gadgets", map[string]any{"node": 0, "name": "Đèn", "kind": "light", "device": "zigbee/0x00158d0000000005", "option": "state"}, nil)
	var sensorID, gadgetID int64
	one := func(into any, q string, args ...any) {
		t.Helper()
		if err := a.store.db.QueryRow(q, args...).Scan(into); err != nil {
			t.Fatal(err)
		}
	}
	one(&sensorID, `SELECT id FROM sensors`)
	one(&gadgetID, `SELECT id FROM gadgets`)
	eventually(t, "the sensor", func() bool { s, _ := a.store.sensors(); return len(s) == 1 && s[0].State == "ok" })
	flow := automation{Name: "Cửa", Enabled: true, When: trigger{Kind: "sensor", Sensors: []int64{sensorID}, Becomes: "high"},
		Thens: []action{{Kind: "switch", Gadget: gadgetID, Seconds: 60}}}
	var saved struct{ ID int64 }
	call("POST", "/api/automations", flow, &saved)
	edit := "/api/automations/" + jsonOf(saved.ID)

	runs := func() (n int) { one(&n, `SELECT count(*) FROM automation_runs`); return }
	// shut closes the door again, and waits until that is known.
	shut := func() {
		t.Helper()
		time.Sleep(1100 * time.Millisecond) // one reading of a sensor a second
		d.say(door, `{"contact":true}`)
		eventually(t, "shut", func() bool { s, _ := a.store.sensors(); return s[0].State == "ok" })
		time.Sleep(1100 * time.Millisecond)
	}
	ordered := func(wait time.Duration) bool {
		select {
		case x := <-d.heard:
			if x[0] != plug+"/set" || !strings.Contains(x[1], "ON") {
				t.Fatal(x)
			}
			return true
		case <-time.After(wait):
			return false
		}
	}
	// open opens the door while the database answers nobody, and tells whether the order went out all the same.
	open := func() bool {
		t.Helper()
		tx, err := a.store.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`LOCK TABLE sensors, sensor_readings, gadgets, automations, automation_runs IN ACCESS EXCLUSIVE MODE`); err != nil {
			t.Fatal(err)
		}
		d.say(door, `{"contact":false}`)
		return ordered(2 * time.Second)
	}

	shut()
	if !open() {
		t.Fatal("the order waits for the database")
	}
	// The device has not said yet that it did it: a restart now must not leave the light on for good.
	soon := func() bool { g, _ := a.store.gadget(gadgetID); return g.IsOn && g.OffAt > time.Now().Unix() }
	for start := time.Now(); !soon(); time.Sleep(20 * time.Millisecond) {
		if time.Since(start) > 2*time.Second {
			t.Fatal("off_at waits for the device to confirm")
		}
	}
	eventually(t, "the run", func() bool { return runs() == 1 })
	var about string
	one(&about, `SELECT about FROM automation_runs`)
	if about != "Cửa" {
		t.Errorf("the run does not name the sensor: %q", about)
	}
	eventually(t, "off_at", func() bool { g, _ := a.store.gadget(gadgetID); return g.IsOn && g.OffAt > time.Now().Unix() })
	d.say(door, `{"contact":false}`) // a second reading of the same
	if ordered(time.Second) || runs() != 1 {
		t.Fatal("twice for one edge", runs())
	}

	off := flow
	off.Enabled = false
	call("PUT", edit, off, nil)
	shut()
	if open() || ordered(time.Second) {
		t.Fatal("a flow that was turned off")
	}
	call("PUT", edit, flow, nil)
	call("PUT", edit+"/skips", []skip{{From: time.Now().Unix() - 60, Until: time.Now().Unix() + 3600}}, nil)
	shut()
	if open() || ordered(time.Second) {
		t.Fatal("a flow that is left out now")
	}
	call("PUT", edit+"/skips", []skip{}, nil)
	shut()
	if !open() {
		t.Fatal("back again")
	}
	eventually(t, "its run", func() bool { return runs() == 2 })

	// A plug that is a siren: when it goes off is written down before it is switched on.
	call("PUT", "/api/gadgets/"+jsonOf(gadgetID), map[string]any{"id": gadgetID, "name": "Còi", "kind": "siren"}, nil)
	shut()
	if open() {
		t.Fatal("a siren on a plain plug went before off_at was kept")
	}
	if !ordered(5 * time.Second) {
		t.Fatal("never")
	}
	eventually(t, "its run", func() bool { return runs() == 3 })
	// Only our own driver's siren ends by itself: one behind MQTT, whatever its point is called, keeps off_at first.
	if _, err := a.store.db.Exec(`UPDATE gadgets SET option_id = 'alarm'`); err != nil {
		t.Fatal(err)
	}
	a.relearn()
	a.atOnce.mu.Lock()
	sent := len(a.atOnce.flows)
	a.atOnce.mu.Unlock()
	if sent != 0 {
		t.Error("a siren behind MQTT goes before off_at is kept")
	}
	if _, err := a.store.db.Exec(`UPDATE gadgets SET option_id = 'state'`); err != nil {
		t.Fatal(err)
	}
	call("PUT", "/api/gadgets/"+jsonOf(gadgetID), map[string]any{"id": gadgetID, "name": "Đèn", "kind": "light"}, nil)

	// After a start, what a sensor says first is a turn when the database holds something else, such as a door opened
	// while the server was away, or one whose order was not written down before the power went.
	restart := func() {
		a.nodes.station.Forget()
		a.giveSetupHere()
		d = newMQTTDevice(t, got.Password, "zigbee2mqtt/+/set")
		d.say("zigbee2mqtt/bridge/devices", string(list))
		d.say(door, `{"contact":false}`)
	}
	shut()
	if _, err := a.store.db.Exec(`UPDATE gadgets SET is_on = FALSE, off_at = 0`); err != nil {
		t.Fatal(err)
	}
	restart()
	if !ordered(10 * time.Second) {
		t.Fatal("an opening told first after a start is lost")
	}
	eventually(t, "its run and time limit", func() bool { g, _ := a.store.gadget(gadgetID); return runs() == 4 && g.OffAt > time.Now().Unix() })
	time.Sleep(1100 * time.Millisecond)
	restart()
	if ordered(2*time.Second) || runs() != 4 {
		t.Fatal("switched by what the database held already")
	}
}
