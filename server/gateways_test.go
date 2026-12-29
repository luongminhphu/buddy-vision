package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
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
