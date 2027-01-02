package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// mqttDevice is just enough of MQTT 3.1.1 to act as Zigbee2MQTT. heard gets the topics that somebody sends orders to.
type mqttDevice struct {
	conn  net.Conn
	heard chan [2]string
}

func mqttText(texts ...string) (raw []byte) {
	for _, t := range texts {
		raw = append(binary.BigEndian.AppendUint16(raw, uint16(len(t))), t...)
	}
	return raw
}

func (d mqttDevice) send(kind byte, body []byte) {
	head := binary.AppendUvarint([]byte{kind}, uint64(len(body))) // the same coding as MQTT's
	d.conn.Write(append(head, body...))
}

func (d mqttDevice) say(topic, payload string) { d.send(0x30, append(mqttText(topic), payload...)) }

func newMQTTDevice(t *testing.T, password, listens string) mqttDevice {
	t.Helper()
	return newMQTTUser(t, spoke.GatewayUser, password, listens)
}

func newMQTTUser(t *testing.T, user, password, listens string) mqttDevice {
	t.Helper()
	var d mqttDevice
	for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		conn, err := net.Dial("tcp4", "127.0.0.1:"+strconv.Itoa(int(spoke.GatewayPort)))
		if err == nil {
			d = mqttDevice{conn, make(chan [2]string, 20)}
			break
		}
		if time.Since(start) > 10*time.Second {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { d.conn.Close() })
	d.send(0x10, append(append(mqttText("MQTT"), 4, 0xC2, 0, 60), mqttText("test", user, password)...))
	in := bufio.NewReader(d.conn)
	if answer := make([]byte, 4); true {
		if _, err := io.ReadFull(in, answer); err != nil || answer[3] != 0 {
			t.Fatal("not let in", answer, err)
		}
	}
	d.send(0x82, append(append([]byte{0, 1}, mqttText(listens)...), 0))
	go func() {
		for {
			kind, err := in.ReadByte()
			if err != nil {
				return
			}
			size, _ := binary.ReadUvarint(in)
			body := make([]byte, size)
			if _, err := io.ReadFull(in, body); err != nil {
				return
			}
			if kind>>4 == 3 {
				n := 2 + int(binary.BigEndian.Uint16(body))
				d.heard <- [2]string{string(body[2:n]), string(body[n:])}
			}
		}
	}()
	return d
}

// A door at the gateway of another home opens, and a lamp there goes on: all the way through this server and back.
func TestGatewayFromEndToEnd(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := spoke.GatewayPort
	spoke.GatewayPort = uint16(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	station := &spoke.Station{}
	keep, connected, things := spoke.Keep, spoke.Connected, spoke.Things
	spoke.Keep, spoke.Connected = station.Set, station.Serve
	t.Cleanup(func() {
		station.Forget()
		spoke.Keep, spoke.Connected, spoke.Things, spoke.GatewayPort = keep, connected, things, port
	})
	a, p, token, home, _ := otherHome(t)
	call := func(method, path string, in any, want int, into any) {
		t.Helper()
		status, body := p.api(method, path, token, in)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, body)
		}
		if into != nil {
			if err := json.Unmarshal([]byte(body), into); err != nil {
				t.Fatal(err)
			}
		}
	}
	var got struct{ Password string }
	gateway := "/api/nodes/" + jsonOf(home.ID) + "/gateway"
	call("PUT", gateway, map[string]bool{"on": true}, 409, nil) // an old program
	spoke.Things = station.Devices
	call("PUT", gateway, map[string]bool{"on": true}, 200, &got)
	password := got.Password
	if len(password) != 16 {
		t.Fatal(got)
	}
	if call("PUT", gateway, map[string]bool{"on": true}, 200, &got); got.Password != "" {
		t.Error("the password is told again")
	}

	d := newMQTTDevice(t, password, "zigbee2mqtt/+/set")
	list, err := os.ReadFile("spoke/testdata/zigbee2mqtt-devices.json")
	if err != nil {
		t.Fatal(err)
	}
	d.say("zigbee2mqtt/bridge/state", `{"state":"online"}`)
	d.say("zigbee2mqtt/bridge/devices", string(list))
	d.say("zigbee2mqtt/Cửa chính", `{"contact":true}`)
	d.say("zigbee2mqtt/Ổ cắm quạt", `{"state":"OFF"}`)
	var gateways []gatewayView
	wait := func(what string, ok func() bool) {
		t.Helper()
		for start := time.Now(); !ok(); time.Sleep(20 * time.Millisecond) {
			if time.Since(start) > 10*time.Second {
				t.Fatalf("never: %s %+v", what, gateways)
			}
		}
	}
	wait("the devices", func() bool {
		call("GET", "/api/gateways", nil, 200, &gateways)
		return len(gateways) == 2 && !gateways[0].On && gateways[1].On && gateways[1].Listening && len(gateways[1].Things) == 8
	})

	door := map[string]any{"node": home.ID, "name": "Cửa chính", "kind": "device", "address": "zigbee/0x00158d0000000001", "field": "contact", "measures": "contact"}
	call("POST", "/api/sensors", door, 204, nil)
	door["measures"] = "x"
	call("POST", "/api/sensors", door, 400, nil)
	lamp := map[string]any{"node": home.ID, "name": "Đèn", "kind": "light", "device": "zigbee/0x00158d0000000005", "option": "state"}
	call("POST", "/api/gadgets", lamp, 204, nil)
	call("POST", "/api/gadgets", map[string]any{"node": home.ID, "name": "Khoá", "kind": "lock", "device": "zigbee/0x00158d0000000005", "option": "state"}, 400, nil)
	call("POST", "/api/gadgets", map[string]any{"node": home.ID, "name": "Pin", "kind": "light", "device": "zigbee/0x00158d0000000001", "option": "contact"}, 400, nil)
	var gadgets []gadget
	if call("GET", "/api/gadgets", nil, 200, &gadgets); len(gadgets) != 1 || gadgets[0].Node != home.ID || gadgets[0].CameraID != "" {
		t.Fatalf("%+v", gadgets)
	}
	if none := (scope{ids: map[string]bool{}}); none.seesGadget(gadgets[0]) {
		t.Error("somebody who may see some areas only sees it")
	}
	var sensors []sensor
	wait("the first reading", func() bool {
		sensors, _ = a.store.sensors()
		return len(sensors) == 1 && sensors[0].State == "ok"
	})
	flow := automation{Name: "Cửa", Enabled: true, When: trigger{Kind: "sensor", Sensors: []int64{sensors[0].ID}, Becomes: "high"},
		Thens: []action{{Kind: "notify", Text: "{name} vừa mở"}, {Kind: "switch", Gadget: gadgets[0].ID, Seconds: 60}}}
	low := flow
	low.When.Becomes = "low" // a door is never that
	call("POST", "/api/automations", low, 400, nil)
	call("POST", "/api/automations", flow, 200, nil)
	if err := a.store.saveRules(0, homeRules{TellLost: true, LostMinutes: 5, Keep: true, Kinds: []string{"person"}, Days: 7}); err != nil {
		t.Fatal(err)
	}
	if s, err := a.setupFor(home.ID, true); err != nil || s.Gateway != password || len(s.Flows) != 1 || len(s.Flows[0].Sensors) != 1 || s.Flows[0].Becomes != "high" || len(s.Gadgets) != 1 || s.Gadgets[0].Device == "" {
		t.Errorf("%+v %v", s, err)
	}
	if s, err := a.setupFor(0, true); err != nil || s.Gateway != "" || len(s.Sensors) != 0 {
		t.Errorf("%+v %v", s, err)
	}

	d.say("zigbee2mqtt/Cửa chính", `{"contact":false}`)
	select {
	case x := <-d.heard:
		if x[0] != "zigbee2mqtt/Ổ cắm quạt/set" || !strings.Contains(x[1], "ON") {
			t.Fatal(x)
		}
		d.say("zigbee2mqtt/Ổ cắm quạt", `{"state":"ON"}`)
	case <-time.After(10 * time.Second):
		t.Fatal("the lamp was not switched on")
	}
	wait("the run", func() bool {
		list, _ := a.store.automations()
		return len(list) == 1 && list[0].LastAt > 0
	})
	runs, _ := a.runs(nil, 1, 9)
	if g, _ := a.store.gadget(gadgets[0].ID); !g.IsOn || g.OffAt == 0 || len(runs) != 1 || runs[0].About != "Cửa chính" {
		t.Errorf("%+v %+v", g, runs)
	}
	var past struct{ Total int }
	if call("POST", "/api/automations/try", flow, 200, &past); past.Total != 1 {
		t.Error(past)
	}

	// Brightness and curtains, through the same way there and back.
	extra := `,{"ieee_address":"0x1","friendly_name":"den","definition":{"model":"m","vendor":"v","exposes":[{"type":"light","features":[{"type":"binary","name":"state","property":"state","access":7,"value_on":"ON","value_off":"OFF"},{"type":"numeric","name":"brightness","property":"brightness","access":7,"value_max":100}]}]}},
		{"ieee_address":"0x2","friendly_name":"rem","definition":{"model":"m","vendor":"v","description":"Curtain motor","exposes":[{"type":"cover","features":[{"type":"enum","name":"state","property":"state","access":3,"values":["OPEN","CLOSE","STOP"]},{"type":"numeric","name":"position","property":"position","access":7}]}]}}]`
	d.say("zigbee2mqtt/bridge/devices", strings.TrimSuffix(strings.TrimSpace(string(list)), "]")+extra)
	orders := make(chan string, 20)
	go func() {
		for x := range d.heard {
			topic := strings.TrimSuffix(x[0], "/set")
			orders <- x[1]
			if strings.HasSuffix(topic, "/stiff") { // it takes what it is told, and says nothing
				continue
			}
			if strings.Contains(x[1], "brightness") {
				d.say(topic, `{"state":"ON",`+x[1][1:])
			} else {
				d.say(topic, x[1])
			}
		}
	}()
	said := func(want string) {
		t.Helper()
		select {
		case got := <-orders:
			if got != want {
				t.Errorf("%s, not %s", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("never said " + want)
		}
	}
	wait("the new devices", func() bool {
		call("GET", "/api/gateways", nil, 200, &gateways)
		return len(gateways[1].Things) == 10
	})
	d.say("zigbee2mqtt/den", `{"state":"OFF","brightness":80}`)
	d.say("zigbee2mqtt/rem", `{"position":0}`)
	add := func(kind, device, option string, want int) {
		call("POST", "/api/gadgets", map[string]any{"node": home.ID, "name": kind + " " + device, "kind": kind, "device": device, "option": option}, want, nil)
	}
	add("curtain", "zigbee/0x1", "state", 400)
	add("light", "zigbee/0x2", "position", 400)
	add("light", "zigbee/0x1", "state", 204)
	add("curtain", "zigbee/0x2", "position", 204)
	byName := func() map[string]gadget {
		call("GET", "/api/gadgets", nil, 200, &gadgets)
		m := map[string]gadget{}
		for _, g := range gadgets {
			m[g.Name] = g
		}
		return m
	}
	wait("the levels", func() bool {
		l, c := byName()["light zigbee/0x1"], byName()["curtain zigbee/0x2"]
		return l.Dims && l.Level != nil && *l.Level == 80 && c.Stops && c.Level != nil && *c.Level == 0
	})
	light, curtain := byName()["light zigbee/0x1"], byName()["curtain zigbee/0x2"]
	press := func(g gadget, body map[string]any, want int) {
		t.Helper()
		call("POST", "/api/gadgets/"+jsonOf(g.ID)+"/switch", body, want, nil)
	}
	press(light, map[string]any{"on": true, "level": 200}, 400)
	press(light, map[string]any{"on": false, "level": 20}, 400)
	press(light, map[string]any{"on": true, "stop": true}, 400)
	press(light, map[string]any{"on": true, "seconds": 600, "level": 40}, 204)
	said(`{"brightness":40,"state":"ON"}`)
	before, _ := a.store.gadget(light.ID)
	press(light, map[string]any{"on": true, "level": 60}, 204)
	said(`{"brightness":60,"state":"ON"}`)
	if g, _ := a.store.gadget(light.ID); !g.IsOn || g.OffAt == 0 || g.OffAt != before.OffAt {
		t.Error("dimming changed the time limit", before.OffAt, g.OffAt)
	}
	press(curtain, map[string]any{"level": 30}, 204)
	said(`{"position":30}`)
	press(curtain, map[string]any{"stop": true}, 204)
	said(`{"state":"STOP"}`)
	press(curtain, map[string]any{"on": true}, 204) // an app that only knows switching
	said(`{"position":100}`)
	if g, _ := a.store.gadget(curtain.ID); g.IsOn || g.OffAt != 0 || g.Problem != "" {
		t.Errorf("%+v", g)
	}
	call("PUT", "/api/gadgets/"+jsonOf(curtain.ID), map[string]any{"name": "x", "kind": "light"}, 400, nil)
	call("PUT", "/api/gadgets/"+jsonOf(light.ID), map[string]any{"name": "x", "kind": "curtain"}, 400, nil)
	level, tooMuch := 25, 101
	dim := automation{Name: "Tối", Enabled: true, When: flow.When, Thens: []action{{Kind: "switch", Gadget: light.ID, Seconds: 60, Level: &level}, {Kind: "switch", Gadget: curtain.ID, Level: &level}}}
	bad := dim
	bad.Thens = []action{{Kind: "switch", Gadget: curtain.ID, Level: &tooMuch}}
	call("POST", "/api/automations", bad, 400, nil)
	bad.Thens = []action{{Kind: "switch", Gadget: gadgets[0].ID, Seconds: 60, Level: &tooMuch}}
	call("POST", "/api/automations", bad, 400, nil)
	call("POST", "/api/automations", dim, 200, nil)
	d.say("zigbee2mqtt/Cửa chính", `{"contact":true}`)
	wait("the door closed", func() bool {
		sensors, _ = a.store.sensors()
		return sensors[0].State == "ok"
	})
	d.say("zigbee2mqtt/Cửa chính", `{"contact":false}`)
	for seen := map[string]bool{}; !seen[`{"brightness":25,"state":"ON"}`] || !seen[`{"position":25}`]; {
		select {
		case got := <-orders:
			seen[got] = true
		case <-time.After(10 * time.Second):
			t.Fatal("the flow did not dim and open", seen)
		}
	}
	if err := a.checkSwitches([]switching{{curtain.ID, 60}}); err == nil {
		t.Error("a reminder switches a curtain")
	}
	s, err := a.setupFor(home.ID, true)
	if raw := jsonOf(s); err != nil || !strings.Contains(raw, `"curtain":true`) || !strings.Contains(raw, `"level":25`) {
		t.Error(jsonOf(s), err)
	}

	// A program that knows no level saves what it read.
	flows, err := a.store.automations()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(flows, func(x automation) bool { return x.Name == "Tối" })
	id := "/api/automations/" + jsonOf(flows[i].ID)
	old := func(enabled bool, thens ...map[string]any) map[string]any {
		return map[string]any{"name": "Tối", "enabled": enabled, "when": flow.When, "ifs": []any{}, "thens": thens}
	}
	lightOnly := map[string]any{"kind": "switch", "gadget": light.ID, "seconds": 60}
	shut := map[string]any{"kind": "switch", "gadget": curtain.ID, "seconds": 0}
	stored := func() []action {
		x, err := a.store.automation(flows[i].ID)
		if err != nil {
			t.Fatal(err)
		}
		return x.Thens
	}
	call("PUT", id, old(true, lightOnly, shut), 400, nil)  // it would now open the curtain all the way
	call("PUT", id, old(false, lightOnly, shut), 200, nil) // switching it off changes nothing
	if x := stored(); len(x) != 2 || x[0].Level == nil || *x[0].Level != 25 || x[1].Level == nil || *x[1].Level != 25 {
		t.Error("the levels were lost", jsonOf(x))
	}
	call("PUT", id, old(true, lightOnly), 200, nil)
	if x := stored(); x[0].Level == nil || *x[0].Level != 25 {
		t.Error("the light lost its level", jsonOf(x))
	}
	call("PUT", id, old(true, map[string]any{"kind": "switch", "gadget": light.ID, "seconds": 60, "level": nil}), 200, nil)
	if x := stored(); x[0].Level != nil {
		t.Error("a level asked to go stayed", jsonOf(x))
	}

	// A spoke that could not move a curtain says it switched it on: nothing may close it later.
	for len(orders) > 0 {
		<-orders
	}
	if _, err := a.store.db.Exec(`UPDATE gadgets SET is_on = TRUE, off_at = 1 WHERE id = $1`, curtain.ID); err != nil {
		t.Fatal(err)
	}
	a.switchOffDue(t.Context(), time.Now())
	if g, _ := a.store.gadget(curtain.ID); g.IsOn || g.OffAt != 0 {
		t.Errorf("%+v", g)
	}
	select {
	case got := <-orders:
		t.Error("a curtain was told", got)
	case <-time.After(500 * time.Millisecond):
	}

	// What may be a gate is a curtain only on the admin's word, which counts no further than that device as it says it is.
	devices := func(motor, shade string) {
		cover := func(address, name, model, about string) string {
			return `,{"ieee_address":"` + address + `","friendly_name":"` + name + `","definition":{"model":"` + model + `","vendor":"v","description":"` + about + `","exposes":[{"type":"cover","features":[{"type":"numeric","name":"position","property":"position","access":7}]}]}}`
		}
		d.say("zigbee2mqtt/bridge/devices", strings.TrimSuffix(strings.TrimSpace(string(list)), "]")+extra[:len(extra)-1]+
			cover("0x3", motor, "TS0601_cover_1", "Curtain motor")+cover("0x4", "gara", "g", "Garage door opener")+cover("0x5", "s5", "s", shade)+
			`,{"ieee_address":"0x6","friendly_name":"stiff","definition":{"model":"m","vendor":"v","exposes":[{"type":"light","features":[{"type":"binary","name":"state","property":"state","access":7,"value_on":"ON","value_off":"OFF"},{"type":"numeric","name":"brightness","property":"brightness","access":7,"value_max":100}]}]}}]`)
	}
	devices("motor", "Roller blind")
	wait("the new ones", func() bool {
		call("GET", "/api/gateways", nil, 200, &gateways)
		return len(gateways[1].Things) >= 8
	})
	addAs := func(device, name string, sure bool, want int) {
		t.Helper()
		option, kind := "position", "curtain"
		if device == "zigbee/0x6" {
			option, kind = "state", "light"
		}
		call("POST", "/api/gadgets", map[string]any{"node": home.ID, "device": device, "option": option, "kind": kind, "name": name, "sure": sure}, want, nil)
	}
	addAs("zigbee/0x3", "motor", false, 400)
	addAs("zigbee/0x4", "gara", true, 400)
	addAs("zigbee/0x3", "motor", true, 204)
	addAs("zigbee/0x5", "shade", false, 204)
	addAs("zigbee/0x6", "stiff", false, 204)
	call("PUT", "/api/gadgets/"+jsonOf(byName()["shade"].ID), map[string]any{"name": "shade", "kind": "curtain", "sure": true}, 204, nil)
	if byName()["shade"].Sure || !byName()["motor"].Sure {
		t.Error("an edit set the word, or it was not kept")
	}
	if s, err = a.setupFor(home.ID, true); err != nil || !slices.ContainsFunc(s.Gadgets, func(g spoke.Gadget) bool { return g.Device == "zigbee/0x3" && g.Sure }) {
		t.Error("the spoke is not told", jsonOf(s), err)
	}
	for len(orders) > 0 {
		<-orders
	}
	press(byName()["motor"], map[string]any{"level": 40}, 204)
	said(`{"position":40}`)

	// A lamp that was on by its own switch and says nothing of a brightness stays on.
	d.say("zigbee2mqtt/stiff", `{"state":"ON","brightness":80}`)
	wait("the lamp on", func() bool { l := byName()["stiff"]; return l.Level != nil && *l.Level == 80 })
	press(byName()["stiff"], map[string]any{"on": true, "level": 20}, 400)
	said(`{"brightness":20,"state":"ON"}`)
	if g := byName()["stiff"]; g.OffAt != 0 || g.Problem == "" {
		t.Errorf("to be switched off for its brightness: %+v", g)
	}

	// A confirmed one that is renamed, and a certain one that stops saying so, are refused and say why.
	devices("Garage", "Shutter or whatever")
	wait("the new names", func() bool { return byName()["motor"].Problem != "" && byName()["shade"].Problem != "" })
	for _, name := range []string{"motor", "shade"} {
		var refused struct{ Code string }
		call("POST", "/api/gadgets/"+jsonOf(byName()[name].ID)+"/switch", map[string]any{"level": 10}, 400, &refused)
		if refused.Code != "not_curtain" {
			t.Error(name, refused.Code)
		}
	}
	select {
	case got := <-orders:
		t.Error("a refused one was told", got)
	case <-time.After(500 * time.Millisecond):
	}

	call("PUT", gateway, map[string]bool{"on": false}, 200, nil)
	if call("GET", "/api/gateways", nil, 200, &gateways); gateways[1].On || len(gateways[1].Things) != 0 {
		t.Errorf("%+v", gateways[1])
	}
}

func TestSensorNews(t *testing.T) {
	v := 1.0
	for _, x := range []struct {
		measures, before, state, title string
	}{{"contact", "ok", "high", ""}, {"contact", "high", "ok", ""}, {"contact", "ok", "silent", "X không trả lời"}, {"contact", "silent", "ok", "X đã hoạt động lại"}, {"leak", "ok", "high", "X phát hiện rò nước"},
		{"leak", "", "high", "X phát hiện rò nước"}, {"leak", "high", "ok", "X đã hết báo"}, {"leak", "", "ok", ""}, {"temperature", "ok", "high", "X lên cao"}, {"temperature", "high", "high", ""}} {
		s := sensor{Sensor: spoke.Sensor{Kind: "device", Measures: x.measures, High: &v}, Name: "X", State: x.state, Value: &v}
		if m := s.news(x.before); m.title != x.title {
			t.Error(x, m)
		}
	}
	quiet := spoke.Sensor{Kind: "device"}
	if quiet.Starts("", "high") || quiet.Starts("silent", "ok") || !quiet.Starts("silent", "high") || !(spoke.Sensor{Kind: "online"}).Starts("silent", "ok") {
		t.Error("a flow starts for no news, or doesn't for one")
	}
}
