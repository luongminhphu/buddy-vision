package spoke

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochi-mqtt/server/v2/packets"
)

// device is a small MQTT client, as a device in the network has one.
type device struct {
	t    *testing.T
	conn net.Conn
	mu   sync.Mutex
	got  [][2]string
	on   func(topic, payload string)
}

func (d *device) send(pk packets.Packet) {
	d.t.Helper()
	raw := new(bytes.Buffer)
	var err error
	switch pk.FixedHeader.Type {
	case packets.Connect:
		err = pk.ConnectEncode(raw)
	case packets.Subscribe:
		err = pk.SubscribeEncode(raw)
	default:
		err = pk.PublishEncode(raw)
	}
	if err == nil {
		_, err = d.conn.Write(raw.Bytes())
	}
	if err != nil {
		d.t.Error(err)
	}
}

func (d *device) say(topic, payload string) {
	d.t.Helper()
	d.send(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Publish}, TopicName: topic, Payload: []byte(payload)})
}

func connect(t *testing.T, password, listens, will string) (d *device, accepted bool) {
	t.Helper()
	return connectAs(t, GatewayUser, password, listens, will)
}

func connectAs(t *testing.T, user, password, listens, will string) (d *device, accepted bool) {
	t.Helper()
	conn, err := net.Dial("tcp4", netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), GatewayPort).String())
	if err != nil {
		return nil, false
	}
	t.Cleanup(func() { conn.Close() })
	d = &device{t: t, conn: conn}
	pk := packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Connect}, ProtocolVersion: 4, Connect: packets.ConnectParams{ProtocolName: []byte("MQTT"), Clean: true, Keepalive: 60, ClientIdentifier: listens,
		UsernameFlag: true, PasswordFlag: true, Username: []byte(user), Password: []byte(password)}}
	if will != "" {
		pk.Connect.WillFlag, pk.Connect.WillTopic, pk.Connect.WillPayload = true, will, []byte("false")
	}
	d.send(pk)
	answer := make([]byte, 4)
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Read(answer); err != nil || answer[3] != 0 {
		return nil, false
	}
	conn.SetReadDeadline(time.Time{})
	d.send(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Subscribe, Qos: 1}, ProtocolVersion: 4, PacketID: 1, Filters: packets.Subscriptions{{Filter: listens}}})
	go d.read()
	return d, true
}

func (d *device) read() {
	for {
		head := make([]byte, 1)
		if _, err := d.conn.Read(head); err != nil {
			return
		}
		size, shift := 0, 0
		for {
			one := make([]byte, 1)
			if _, err := d.conn.Read(one); err != nil {
				return
			}
			size |= int(one[0]&127) << shift
			if shift += 7; one[0] < 128 {
				break
			}
		}
		body := make([]byte, size)
		for n := 0; n < size; {
			m, err := d.conn.Read(body[n:])
			if err != nil {
				return
			}
			n += m
		}
		if head[0]>>4 != packets.Publish {
			continue
		}
		end := 2 + int(body[0])<<8 + int(body[1])
		topic, payload := string(body[2:end]), string(body[end:])
		d.mu.Lock()
		d.got = append(d.got, [2]string{topic, payload})
		on := d.on
		d.mu.Unlock()
		if on != nil {
			on(topic, payload)
		}
	}
}

func (d *device) when(on func(topic, payload string)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.on = on
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never: " + what)
		}
	}
}

func freePort(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	old := GatewayPort
	GatewayPort = uint16(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	t.Cleanup(func() { GatewayPort = old })
}

func gatewayStation(t *testing.T, setup Setup) *Station {
	return stationWith(t, setup, nil)
}

func stationWith(t *testing.T, setup Setup, helper func() string) *Station {
	freePort(t)
	s := &Station{Helper: helper, Path: filepath.Join(t.TempDir(), "setup.json"), Table: func() map[string]string { return nil }}
	set := func(setup Setup) {
		raw, _ := json.Marshal(setup)
		if err := s.Set(raw); err != nil {
			t.Fatal(err)
		}
	}
	set(setup)
	t.Cleanup(func() {
		g := s.entrance()
		set(Setup{})
		if g != nil {
			<-g.left
		}
	})
	until(t, "listening", func() bool { return s.Gateway().Listening })
	return s
}

func thingNamed(s *Station, name string) Thing {
	list := s.Gateway().Things
	if i := slices.IndexFunc(list, func(x Thing) bool { return x.Name == name }); i >= 0 {
		return list[i]
	}
	return Thing{}
}

func valueOf(t Thing, point string) float64 {
	if p := t.point(point); p != nil && p.Value != nil {
		return *p.Value
	}
	return -1
}

func TestGatewayNeedsItsPassword(t *testing.T) {
	s := gatewayStation(t, Setup{Gateway: "right"})
	if _, ok := connect(t, "wrong", "a", ""); ok {
		t.Error("the wrong password works")
	}
	if _, ok := connect(t, "right", "a", ""); !ok {
		t.Fatal("the right password doesn't work")
	}
	raw, _ := json.Marshal(Setup{Gateway: "other"})
	s.Set(raw)
	until(t, "listening with the other password", func() bool { _, ok := connect(t, "other", "a", ""); return ok })
	if _, ok := connect(t, "right", "a", ""); ok {
		t.Error("the old password still works")
	}
}

// The list of devices was made with zigbee-herdsman-converters, which Zigbee2MQTT uses.
func TestZigbee(t *testing.T) {
	half := 0.5
	s := gatewayStation(t, Setup{Gateway: "p", Sensors: []Sensor{{ID: 7, Kind: "device", Address: "zigbee/0x00158d0000000001", Field: "contact", Measures: Contact, High: &half}}})
	s.link(true)
	d, _ := connect(t, "p", "zigbee2mqtt/+/set", "")
	list, err := os.ReadFile("testdata/zigbee2mqtt-devices.json")
	if err != nil {
		t.Fatal(err)
	}
	d.say("zigbee2mqtt/bridge/state", `{"state":"online"}`)
	d.say("zigbee2mqtt/bridge/devices", string(list))
	d.say("zigbee2mqtt/Cửa chính", `{"battery":97,"contact":true,"voltage":3005}`)
	d.say("zigbee2mqtt/Bếp/Rò nước", `{"water_leak":false,"battery":100}`)
	d.say("zigbee2mqtt/Phòng ngủ", `{"temperature":27.4,"humidity":61.2,"pressure":null}`)
	until(t, "the temperature", func() bool { return valueOf(thingNamed(s, "Phòng ngủ"), "temperature") == 27.4 })
	door := thingNamed(s, "Cửa chính")
	if len(s.Gateway().Things) != 8 || valueOf(door, "contact") != 0 || valueOf(door, "battery") != 97 || len(door.Points) != 2 || valueOf(thingNamed(s, "Bếp/Rò nước"), "water_leak") != 0 {
		t.Errorf("%+v", s.Gateway())
	}
	if two := thingNamed(s, "Công tắc đôi"); len(two.Points) != 2 || !two.Points[1].Switch || two.Points[1].ID != "state_l2" {
		t.Errorf("%+v", two)
	}

	// An open door is told at once, and closing it in the same second too.
	d.say("zigbee2mqtt/Cửa chính", `{"contact":false}`)
	d.say("zigbee2mqtt/Cửa chính", `{"contact":true}`)
	kept := func() (states string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		last := int64(0)
		for _, r := range s.kept {
			if r.At <= last || r.Late {
				t.Errorf("%+v after %d", r, last)
			}
			states, last = states+" "+r.State, r.At
		}
		return states
	}
	until(t, "ok high ok", func() bool { return kept() == " ok high ok" })

	// The order goes out in its words, and only its answer counts.
	plug := thingNamed(s, "Ổ cắm quạt")
	d.when(func(topic, payload string) {
		if topic == "zigbee2mqtt/Ổ cắm quạt/set" && payload == `{"state":"ON"}` {
			d.say("zigbee2mqtt/Ổ cắm quạt", `{"state":"ON","power":31}`)
		}
	})
	if err := s.Order(t.Context(), Order{Thing: plug.ID, Point: "state", On: true}); err != nil {
		t.Error(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if err := s.Order(ctx, Order{Thing: plug.ID, Point: "state", On: false}); err == nil {
		t.Error("it says it is off, and nobody answered")
	}
	if err := s.Order(t.Context(), Order{Thing: door.ID, Point: "contact", On: true}); err == nil {
		t.Error("a door contact was switched")
	}
	d.say("zigbee2mqtt/bridge/state", `{"state":"offline"}`)
	until(t, "offline", func() bool { return !thingNamed(s, "Cửa chính").Online })
	// Renamed, it is still the same one.
	d.say("zigbee2mqtt/bridge/devices", strings.Replace(string(list), "Cửa chính", "Cửa trước", 1))
	until(t, "the new name", func() bool { return thingNamed(s, "Cửa trước").ID == door.ID })
	d.say("zigbee2mqtt/bridge/devices", `[]`)
	until(t, "none left", func() bool { return len(s.Gateway().Things) == 0 })
}

func TestTasmota(t *testing.T) {
	s := gatewayStation(t, Setup{Gateway: "p"})
	d, _ := connect(t, "p", "cmnd/#", "")
	d.when(func(topic, payload string) {
		switch topic {
		case "cmnd/tasmota_AB12CD/STATE":
			d.say("stat/tasmota_AB12CD/RESULT", `{"Time":"2026-12-29T10:00:00","Uptime":"0T00:10:00","POWER":"OFF","Wifi":{"AP":1}}`)
		case "cmnd/tasmota_AB12CD/POWER1":
			d.say("stat/tasmota_AB12CD/POWER", map[string]string{"1": "ON", "0": "OFF"}[payload])
		}
	})
	d.say("tasmota/discovery/A0B1C2AB12CD/config", `{"ip":"192.168.1.40","dn":"Đèn hiên","fn":["Đèn hiên",null],"hn":"tasmota","mac":"A0B1C2AB12CD","md":"Sonoff Basic","ofln":"Offline","onln":"Online","state":["OFF","ON","TOGGLE","HOLD"],"sw":"15.1.0","t":"tasmota_AB12CD","ft":"%prefix%/%topic%/","tp":["cmnd","stat","tele"],"rl":[1,3,3,0],"bat":0,"ver":1}`)
	d.say("tasmota/discovery/A0B1C2AB12CD/sensors", `{"sn":{"Time":"2026-12-29T10:00:00","AM2301":{"Temperature":25.1,"Humidity":70},"ENERGY":{"Total":1.5,"Power":60,"Voltage":220},"TempUnit":"C"},"ver":1}`)
	until(t, "switched off", func() bool { return valueOf(thingNamed(s, "Đèn hiên"), "POWER1") == 0 })
	x := thingNamed(s, "Đèn hiên")
	if len(x.Points) != 6 || valueOf(x, "AM2301/Temperature") != 25.1 || valueOf(x, "ENERGY/Power") != 60 {
		t.Errorf("%+v", x)
	}
	if err := s.Order(t.Context(), Order{Thing: x.ID, Point: "POWER1", On: true}); err != nil {
		t.Error(err)
	}
	d.say("tele/tasmota_AB12CD/LWT", "Offline")
	until(t, "offline", func() bool { return !thingNamed(s, "Đèn hiên").Online })
}

func TestShelly(t *testing.T) {
	s := gatewayStation(t, Setup{Gateway: "p"})
	const id = "shellyplus1pm-a8032ab12345"
	d, _ := connect(t, "p", id+"/#", id+"/online")
	d.when(func(topic, payload string) {
		switch {
		case topic == id+"/command" && payload == "announce":
			d.say(id+"/announce", `{"name":"Bơm hồ cá","id":"`+id+`","mac":"A8032AB12345","model":"SNSW-001P16EU","gen":2,"app":"Plus1PM","auth_en":false}`)
		case topic == id+"/command" && payload == "status_update":
			d.say(id+"/status", `{"ble":{},"input:0":{"id":0,"state":false},"switch:0":{"id":0,"source":"init","output":false,"apower":0.0,"voltage":225.9,"aenergy":{"total":11.679},"temperature":{"tC":40.1}},"sys":{"mac":"A8032AB12345"}}`)
		case topic == id+"/rpc":
			var x struct {
				Method string
				Params struct{ On bool }
			}
			if json.Unmarshal([]byte(payload), &x); x.Method == "Switch.Set" && x.Params.On {
				d.say(id+"/events/rpc", `{"src":"`+id+`","dst":"`+id+`/events","method":"NotifyStatus","params":{"ts":1798452800.1,"switch:0":{"id":0,"output":true,"source":"MQTT"}}}`)
			}
		}
	})
	d.say(id+"/online", "true")
	until(t, "off", func() bool { return valueOf(thingNamed(s, "Bơm hồ cá"), "switch:0/output") == 0 })
	x := thingNamed(s, "Bơm hồ cá")
	if x.Model != "Shelly Plus1PM" || len(x.Points) != 3 {
		t.Errorf("%+v", x)
	}
	if err := s.Order(t.Context(), Order{Thing: x.ID, Point: "switch:0/output", On: true}); err != nil {
		t.Error(err)
	}
	d.conn.Close() // its last will
	until(t, "offline", func() bool { return !thingNamed(s, "Bơm hồ cá").Online })
}

// While the hub is away, water on the floor still switches the siren on, and off again.
func TestLeakWhileAlone(t *testing.T) {
	old := AloneAfter
	AloneAfter = 0
	defer func() { AloneAfter = old }()
	half := 0.5
	s := gatewayStation(t, Setup{Gateway: "p", Sensors: []Sensor{{ID: 7, Kind: "device", Address: "zigbee/0x00158d0000000003", Field: "water_leak", Measures: Leak, High: &half}},
		Gadgets: []Gadget{{ID: 3, Device: "zigbee/0x00158d0000000005", Option: "state"}}, Flows: []Flow{{ID: 9, Sensors: []int64{7}, Becomes: "high", Switches: []Switch{{Gadget: 3, Seconds: 1}}}}})
	d, _ := connect(t, "p", "zigbee2mqtt/+/set", "")
	d.when(func(topic, payload string) { d.say(strings.TrimSuffix(topic, "/set"), payload) })
	list, _ := os.ReadFile("testdata/zigbee2mqtt-devices.json")
	d.say("zigbee2mqtt/bridge/devices", string(list))
	d.say("zigbee2mqtt/Bếp/Rò nước", `{"water_leak":false}`)
	d.say("zigbee2mqtt/Ổ cắm quạt", `{"state":"OFF"}`)
	d.say("zigbee2mqtt/Bếp/Rò nước", `{"water_leak":true}`)
	until(t, "on", func() bool { return valueOf(thingNamed(s, "Ổ cắm quạt"), "state") == 1 })
	go s.Alone(t.Context())
	until(t, "off again", func() bool { return valueOf(thingNamed(s, "Ổ cắm quạt"), "state") == 0 })
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := len(s.kept); n != 2 || !s.kept[1].Late {
		t.Errorf("%+v", s.kept)
	}
}

// A device that says nothing is asked once only, and a Tasmota, which knows no /shelly, is still found.
func TestSilentDevicesAreAskedOnce(t *testing.T) {
	old, oldNetworks := quick, Networks
	quick = nearby(time.Second, 0)
	Networks = func() []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix("127.0.0.1/8")} }
	defer func() { quick, Networks = old, oldNetworks }()
	serve := func(ip string, h http.HandlerFunc) string {
		l, err := net.Listen("tcp4", ip+":0")
		if err != nil {
			t.Skip(err)
		}
		server := httptest.NewUnstartedServer(h)
		server.Listener = l
		server.Start()
		t.Cleanup(server.Close)
		return l.Addr().String()
	}
	var asked atomic.Int32
	quiet := serve("127.0.0.4", func(_ http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		<-r.Context().Done()
	})
	tasmota := serve("127.0.0.5", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cm" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"StatusMQT":{"MqttHost":"","MqttPort":1883,"MqttClient":"DVES_1"}}`))
	})
	s := &Station{Table: func() map[string]string { return map[string]string{quiet: "aa", tasmota: "bb"} }}
	got := s.joinable(t.Context(), "")
	if len(got) != 1 || got[0].Make != "Tasmota" || got[0].Name != "DVES_1" || got[0].State != "free" {
		t.Errorf("%+v", got)
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("the silent device was asked %d times", n)
	}
}

func TestJoining(t *testing.T) {
	var asked []string
	var mu sync.Mutex
	shelly := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/shelly":
			w.Write([]byte(`{"name":null,"id":"shelly1minig3-1","gen":3,"app":"Mini1G3","auth_en":false}`))
		case "/rpc/Mqtt.GetConfig":
			w.Write([]byte(`{"enable":false,"server":null,"topic_prefix":"shelly1minig3-1"}`))
		case "/rpc":
			var x struct {
				Method string
				Params struct{ Config map[string]any }
			}
			json.NewDecoder(r.Body).Decode(&x)
			mu.Lock()
			asked = append(asked, x.Method)
			if x.Method == "Mqtt.SetConfig" && (x.Params.Config["pass"] != "secret" || x.Params.Config["server"] != "127.0.0.1:"+strconv.Itoa(int(GatewayPort))) {
				t.Errorf("%+v", x)
			}
			mu.Unlock()
			w.Write([]byte(`{"id":1,"result":{"restart_required":true}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	l, err := net.Listen("tcp4", "127.0.0.3:0")
	if err != nil {
		t.Skip(err)
	}
	shelly.Listener = l
	shelly.Start()
	defer shelly.Close()
	oldNetworks := Networks
	Networks = func() []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix("127.0.0.1/8")} }
	defer func() { Networks = oldNetworks }()
	s := gatewayStation(t, Setup{Gateway: "secret"})
	s.Table = func() map[string]string { return map[string]string{l.Addr().String(): "aa"} }
	got := s.joinable(t.Context(), "")
	if len(got) != 1 || got[0].State != "free" || got[0].Name != "shelly1minig3-1" {
		t.Fatalf("%+v", got)
	}
	if err := s.join(t.Context(), got[0].Address, ""); err != nil {
		t.Error(err)
	}
	if !slices.Equal(asked, []string{"Mqtt.SetConfig", "Shelly.Reboot"}) {
		t.Error(asked)
	}
}
