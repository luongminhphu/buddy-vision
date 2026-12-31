package spoke

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// heard is what a device was told, written by its reader and read by the test.
type heard struct {
	mu   sync.Mutex
	list []string
}

func (h *heard) add(s string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.list = append(h.list, s)
}

func (h *heard) all() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.list)
}

// What may be done with a covering, by its type (-1: it names none), what its make says and what people call it.
func TestCovering(t *testing.T) {
	combined := "Re\u0300m pho\u0300ng kha\u0301ch" // accents as characters of their own
	for _, c := range []struct {
		kind        int
		about, name string
		want        int
	}{
		{-1, "Curtain motor", "", coverSure}, {-1, "", "Rèm phòng khách", coverSure}, {-1, "", combined, coverSure}, {-1, "", "Roller blind", coverSure},
		{-1, "", "Rèm cửa sổ", coverSure}, {-1, "", "Mành che cửa", coverSure}, {-1, "Window covering controller", "", coverSure},
		{-1, "", "Motor", coverAsk}, {-1, "", "", coverAsk}, {-1, "Shutter switch", "Outdoor", coverAsk},
		{-1, "Garage door opener", "", coverShown}, {-1, "", "Cổng rèm", coverShown}, {-1, "", "Co\u0302\u0309ng", coverShown}, {-1, "", "front_gate", coverShown},
		{-1, "", "Cửa cuốn", coverShown}, {-1, "", "Cửa sổ", coverShown}, {-1, "", "Back door", coverShown}, {-1, "", "Window", coverShown}, {-1, "", "Awning", coverShown},
		{-1, "Skylight blind opener", "", coverShown}, {-1, "Curtain motor", "Garage", coverShown},
		{0, "", "", coverSure}, {4, "", "Phòng ngủ", coverSure}, {8, "", "", coverSure}, {0, "", "Cửa sổ phòng ngủ", coverAsk}, {0, "", "Cổng", coverShown},
		{-1, "Roller shutter", "Rèm", coverAsk}, {-1, "Tubular motor", "Curtain", coverAsk}, {0, "Roller shutter", "", coverAsk}, {-1, "Roller shutter", "Cổng", coverShown}, {5, "Tubular motor", "", coverShown},
		{5, "", "Rèm", coverShown}, {6, "", "", coverShown}, {7, "", "Curtain", coverShown}, {9, "", "Blind", coverShown}, {255, "", "", coverAsk},
	} {
		if got := covering(c.kind, c.about, c.name); got != c.want {
			t.Errorf("%d %q %q: %d, not %d", c.kind, c.about, c.name, got, c.want)
		}
	}
}

func order(t *testing.T, s *Station, thing, point string, value float64) error {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	return s.Order(ctx, Order{Thing: thing, Point: point, On: true, Value: &value})
}

func TestZigbeeLevels(t *testing.T) {
	s := gatewayStation(t, Setup{Gateway: "p"})
	d, _ := connect(t, "p", "zigbee2mqtt/+/set", "")
	cover := func(address, name, about string) string {
		return `{"ieee_address":"` + address + `","friendly_name":"` + name + `","type":"Router","definition":{"model":"m","vendor":"v","description":"` + about + `","exposes":[{"type":"cover","features":[
			{"type":"enum","name":"state","property":"state","access":3,"values":["OPEN","CLOSE","STOP"]},{"type":"numeric","name":"position","property":"position","access":7,"value_max":100}]}]}}`
	}
	d.say("zigbee2mqtt/bridge/devices", `[{"ieee_address":"0x1","friendly_name":"Đèn","type":"Router","definition":{"model":"m","vendor":"v","exposes":[{"type":"light","features":[
		{"type":"binary","name":"state","property":"state","access":7,"value_on":"ON","value_off":"OFF"},{"type":"numeric","name":"brightness","property":"brightness","access":7,"value_max":254}]}]}},`+
		cover("0x2", "Màn", "Curtain motor")+","+cover("0x3", "Gara", "Garage door opener")+"]")
	until(t, "three", func() bool { return len(s.Gateway().Things) == 3 })
	lamp, curtain, garage := thingNamed(s, "Đèn"), thingNamed(s, "Màn"), thingNamed(s, "Gara")
	if l := lamp.Dimmer("state"); l == nil || l.ID != "brightness" {
		t.Fatalf("%+v", lamp)
	}
	if p := curtain.point("position"); p == nil || !p.Set || !p.Stop {
		t.Fatalf("%+v", curtain)
	}
	if p := garage.point("position"); p == nil || p.Set || p.Stop {
		t.Fatalf("a garage door can be moved: %+v", garage)
	}
	var said heard
	d.when(func(topic, payload string) {
		said.add(payload)
		switch {
		case strings.Contains(payload, "brightness"):
			d.say("zigbee2mqtt/Đèn", `{"state":"ON","brightness":127}`)
		case strings.Contains(payload, `"position"`):
			d.say("zigbee2mqtt/Màn", `{"position":30}`)
		}
	})
	if err := order(t, s, lamp.ID, "state", 50); err != nil {
		t.Error(err)
	}
	if err := order(t, s, curtain.ID, "position", 30); err != nil {
		t.Error(err)
	}
	if err := s.Order(t.Context(), Order{Thing: curtain.ID, Point: "position", Stop: true}); err != nil {
		t.Error(err)
	}
	if order(t, s, garage.ID, "position", 100) == nil {
		t.Error("a garage door was opened")
	}
	until(t, "three orders", func() bool { return len(said.all()) == 3 })
	if got, want := strings.Join(said.all(), " "), `{"brightness":127,"state":"ON"} {"position":30} {"state":"STOP"}`; got != want {
		t.Error(got)
	}
}

func TestTasmotaLevels(t *testing.T) {
	s := gatewayStation(t, Setup{Gateway: "p"})
	d, _ := connect(t, "p", "cmnd/#", "")
	var said heard
	d.when(func(topic, payload string) {
		what := topic[strings.LastIndex(topic, "/")+1:]
		if what == "STATE" {
			d.say("stat/x/RESULT", `{"POWER1":"OFF","Dimmer":20,"Shutter1":{"Position":0,"Direction":0},"Shutter2":{"Position":0}}`)
			return
		}
		said.add(what + " " + payload)
		switch what {
		case "Dimmer":
			d.say("stat/x/RESULT", `{"POWER1":"ON","Dimmer":`+payload+`}`)
		case "ShutterPosition1": // on its way, not there yet
			d.say("stat/x/RESULT", `{"SHUTTER1":{"Position":5,"Direction":1}}`)
		}
	})
	// the light is relay 1, a curtain 2 and 3, a gate 4 and 5
	d.say("tasmota/discovery/AA/config", `{"dn":"Nhà","fn":["Đèn","Rèm khách",null,"Cổng",null],"md":"x","state":["OFF","ON","TOGGLE","HOLD"],"t":"x","ft":"%prefix%/%topic%/","tp":["cmnd","stat","tele"],"rl":[2,3,3,3,3],"lt_st":1}`)
	until(t, "read", func() bool { return valueOf(thingNamed(s, "Nhà"), "Dimmer") == 20 })
	x := thingNamed(s, "Nhà")
	if len(x.Points) != 4 || x.Dimmer("POWER1") == nil || !x.point("Shutter1").Set || x.point("Shutter2").Set {
		t.Fatalf("%+v", x)
	}
	if err := order(t, s, x.ID, "POWER1", 70); err != nil {
		t.Error(err)
	}
	if err := order(t, s, x.ID, "Shutter1", 80); err != nil {
		t.Error(err)
	}
	if err := s.Order(t.Context(), Order{Thing: x.ID, Point: "Shutter1", Stop: true}); err != nil {
		t.Error(err)
	}
	if order(t, s, x.ID, "Shutter2", 80) == nil {
		t.Error("a gate was opened")
	}
	until(t, "three orders", func() bool { return len(said.all()) == 3 })
	if got := strings.Join(said.all(), ", "); got != "Dimmer 70, ShutterPosition1 80, ShutterStop1 " {
		t.Error(got)
	}
}

func TestShellyLevels(t *testing.T) {
	s := gatewayStation(t, Setup{Gateway: "p"})
	const id = "shellyplus2pm-aa"
	d, _ := connect(t, "p", id+"/#", id+"/online")
	var said heard
	d.when(func(topic, payload string) {
		switch {
		case topic == id+"/command" && payload == "announce":
			d.say(id+"/announce", `{"name":"Rèm ngủ","app":"Plus2PM"}`)
		case topic == id+"/command":
			d.say(id+"/status", `{"cover:0":{"state":"stopped","current_pos":0},"light:0":{"output":false,"brightness":10}}`)
		case topic == id+"/rpc":
			var x struct {
				Method string
				Params map[string]any
			}
			json.Unmarshal([]byte(payload), &x)
			raw, _ := json.Marshal(x.Params)
			said.add(x.Method + " " + string(raw))
			switch x.Method {
			case "Light.Set":
				d.say(id+"/status", `{"light:0":{"output":true,"brightness":60}}`)
			case "Cover.GoToPosition":
				d.say(id+"/status", `{"cover:0":{"state":"opening","current_pos":0}}`)
			}
		}
	})
	d.say(id+"/online", "true")
	until(t, "read", func() bool { return valueOf(thingNamed(s, "Rèm ngủ"), "light:0/brightness") == 10 })
	x := thingNamed(s, "Rèm ngủ")
	if p := x.point("cover:0/current_pos"); p == nil || !p.Set || !p.Stop || x.Dimmer("light:0/output") == nil {
		t.Fatalf("%+v", x)
	}
	if err := order(t, s, x.ID, "light:0/output", 60); err != nil {
		t.Error(err)
	}
	if err := order(t, s, x.ID, "cover:0/current_pos", 100); err != nil {
		t.Error(err)
	}
	if err := s.Order(t.Context(), Order{Thing: x.ID, Point: "cover:0/current_pos", Stop: true}); err != nil {
		t.Error(err)
	}
	until(t, "three orders", func() bool { return len(said.all()) == 3 })
	want := `Light.Set {"brightness":60,"id":0,"on":true}, Cover.GoToPosition {"id":0,"pos":100}, Cover.Stop {"id":0}`
	if got := strings.Join(said.all(), ", "); got != want {
		t.Error(got)
	}
}

// A spoke that is alone dims a light and moves a curtain as the flow says, and never "switches off" a curtain.
func TestLevelsAlone(t *testing.T) {
	s := gatewayStation(t, Setup{Gateway: "p", Gadgets: []Gadget{{ID: 1, Device: "zigbee/0x1", Option: "state"}, {ID: 2, Device: "zigbee/0x2", Option: "position", Curtain: true}, {ID: 3, Device: "zigbee/0x3", Option: "state"}}})
	d, _ := connect(t, "p", "zigbee2mqtt/+/set", "")
	d.say("zigbee2mqtt/bridge/devices", `[{"ieee_address":"0x1","friendly_name":"a","definition":{"model":"m","vendor":"v","exposes":[{"type":"light","features":[{"type":"binary","name":"state","property":"state","access":7,"value_on":"ON","value_off":"OFF"},{"type":"numeric","name":"brightness","property":"brightness","access":7,"value_max":100}]}]}},
		{"ieee_address":"0x2","friendly_name":"b","definition":{"model":"m","vendor":"v","description":"Curtain","exposes":[{"type":"cover","features":[{"type":"numeric","name":"position","property":"position","access":7}]}]}},
		{"ieee_address":"0x3","friendly_name":"c","definition":{"model":"m","vendor":"v","exposes":[{"type":"light","features":[{"type":"binary","name":"state","property":"state","access":7,"value_on":"ON","value_off":"OFF"},{"type":"numeric","name":"brightness","property":"brightness","access":7,"value_max":100}]}]}}]`)
	until(t, "three", func() bool { return len(s.Gateway().Things) == 3 })
	d.say("zigbee2mqtt/c", `{"state":"ON","brightness":80}`)
	until(t, "on", func() bool { return valueOf(thingNamed(s, "c"), "brightness") == 80 })
	var said heard
	d.when(func(topic, payload string) {
		said.add(payload)
		if topic == "zigbee2mqtt/c/set" {
			return
		}
		if strings.Contains(payload, "brightness") {
			d.say("zigbee2mqtt/a", `{"state":"ON",`+payload[1:])
		} else {
			d.say("zigbee2mqtt/b", payload)
		}
	})
	level := 30
	if offAt, err := s.switchOn(t.Context(), Switch{Gadget: 1, Seconds: 60, Level: &level}); err != nil || offAt == 0 {
		t.Error(offAt, err)
	}
	if offAt, err := s.switchOn(t.Context(), Switch{Gadget: 2, Seconds: 60, Level: &level}); err != nil || offAt != 0 {
		t.Error("a curtain got a time limit", offAt, err)
	}
	until(t, "two orders", func() bool { return len(said.all()) == 2 })
	defer func() {
		offAt, err := s.switchOn(t.Context(), Switch{Gadget: 3, Seconds: 600, Level: &level})
		if !errors.Is(err, ErrNoLevel) || offAt < time.Now().Unix()+500 {
			t.Error("a lamp that was on is switched off for its brightness", offAt-time.Now().Unix(), err)
		}
	}()
	if got := strings.Join(said.all(), " "); got != `{"brightness":30,"state":"ON"} {"position":30}` {
		t.Error(got)
	}
}

// A lamp that was off and says only that it is on has done it; one that was on has to say something of its brightness.
func TestLevelsAnsweredBy(t *testing.T) {
	s := gatewayStation(t, Setup{Gateway: "p"})
	d, _ := connect(t, "p", "zigbee2mqtt/+/set", "")
	lamp := func(address, name string) string {
		return `{"ieee_address":"` + address + `","friendly_name":"` + name + `","definition":{"model":"m","vendor":"v","exposes":[{"type":"light","features":[{"type":"binary","name":"state","property":"state","access":7,"value_on":"ON","value_off":"OFF"},{"type":"numeric","name":"brightness","property":"brightness","access":7,"value_max":100}]}]}}`
	}
	cover := func(address, name, model, about string) string {
		return `{"ieee_address":"` + address + `","friendly_name":"` + name + `","definition":{"model":"` + model + `","vendor":"v","description":"` + about + `","exposes":[{"type":"cover","features":[{"type":"numeric","name":"position","property":"position","access":7}]}]}}`
	}
	d.say("zigbee2mqtt/bridge/devices", "["+lamp("0x1", "dark")+","+lamp("0x2", "mute")+","+
		cover("0x3", "Rèm khách", "TS0601_cover_1", "Curtain/blind switch, window pusher")+","+cover("0x4", "Rèm bếp", "m", "Tubular motor")+"]")
	until(t, "four", func() bool { return len(s.Gateway().Things) == 4 })
	for _, name := range []string{"Rèm khách", "Rèm bếp"} {
		x := thingNamed(s, name)
		if p := x.point("position"); p == nil || p.Set || !p.Ask {
			t.Errorf("%s: %+v", name, p)
		}
	}
	d.say("zigbee2mqtt/dark", `{"state":"OFF","brightness":30}`)
	d.say("zigbee2mqtt/mute", `{"state":"ON","brightness":30}`)
	d.when(func(topic, _ string) {
		if topic == "zigbee2mqtt/dark/set" {
			d.say("zigbee2mqtt/dark", `{"state":"ON"}`)
		} else {
			d.say("zigbee2mqtt/mute", `{"state":"ON","brightness":30}`)
		}
	})
	until(t, "read", func() bool { return valueOf(thingNamed(s, "mute"), "brightness") == 30 })
	one := 1.0
	if err := s.Order(t.Context(), Order{Thing: thingNamed(s, "dark").ID, Point: "state", On: true, Value: &one}); err != nil {
		t.Error("a lamp that only says it is on:", err)
	}
	if err := s.Order(t.Context(), Order{Thing: thingNamed(s, "mute").ID, Point: "state", On: true, Value: &one}); !errors.Is(err, ErrNoLevel) {
		t.Error("a lamp that was on and did not change:", err)
	}
}

// What the review of the first version found: a light that can't be dimmed, one that stops at its own lowest, a stop
// sent to a plain switch, and a name typed with accents of their own.
func TestLevelsTheAwkwardOnes(t *testing.T) {
	s := gatewayStation(t, Setup{Gateway: "p"})
	d, _ := connect(t, "p", "zigbee2mqtt/+/set", "")
	sw := `{"type":"binary","name":"state","property":"state","access":7,"value_on":"ON","value_off":"OFF"}`
	d.say("zigbee2mqtt/bridge/devices", `[{"ieee_address":"0x1","friendly_name":"plain","definition":{"model":"m","vendor":"v","exposes":[`+sw+`]}},
		{"ieee_address":"0x2","friendly_name":"floor","definition":{"model":"m","vendor":"v","exposes":[{"type":"light","features":[`+sw+`,{"type":"numeric","name":"brightness","property":"brightness","access":7,"value_max":100}]}]}}]`)
	until(t, "two", func() bool { return len(s.Gateway().Things) == 2 })
	var said heard
	d.when(func(topic, payload string) {
		said.add(payload)
		name := strings.TrimSuffix(topic, "/set")
		if strings.Contains(payload, "brightness") {
			d.say(name, `{"state":"ON","brightness":30}`) // it goes no lower
		} else {
			d.say(name, payload)
		}
	})
	plain, floor := thingNamed(s, "plain"), thingNamed(s, "floor")
	if err := order(t, s, plain.ID, "state", 40); err != nil {
		t.Error("a light without a dimmer:", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	one := 1.0
	if err := s.Order(ctx, Order{Thing: floor.ID, Point: "state", On: true, Value: &one}); err != nil {
		t.Error("a lamp that ends at another level:", err)
	}
	n := len(said.all())
	if s.Order(ctx, Order{Thing: plain.ID, Point: "state", Stop: true}) == nil {
		t.Error("a stop was sent to a plug")
	}
	if got := said.all(); len(got) != n || got[0] != `{"state":"ON"}` || got[1] != `{"brightness":1,"state":"ON"}` {
		t.Error(got)
	}
}
