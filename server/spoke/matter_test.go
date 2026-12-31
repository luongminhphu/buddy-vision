package spoke

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke/matter"
	"github.com/luongminhphu/buddy-vision/server/spoke/matter/trydevices"
)

func TestMatter(t *testing.T) {
	d := trydevices.Start(t, "plug", "sensors", "lock", "bridge")
	codes, tell := d.Codes, d.Tell
	port := GatewayPort
	GatewayPort = 18931
	defer func() { GatewayPort = port }()
	f, err := matter.NewFabric()
	if err != nil {
		t.Fatal(err)
	}
	s := &Station{}
	give := func() {
		t.Helper()
		raw, _ := json.Marshal(Setup{Gateway: "secret", Matter: &f})
		if err := s.Set(raw); err != nil {
			t.Fatal(err)
		}
	}
	defer s.Set([]byte("{}"))
	give()
	ctx := t.Context()
	pair := func(code string, id uint64) error {
		data, _ := json.Marshal(id)
		got, err := s.Devices(ctx, Call{Do: "pair", Path: code, Data: data})
		if err == nil {
			f.Nodes = append(f.Nodes, got.(matter.Node))
			give()
		}
		return err
	}
	find := func(name string) *Thing {
		all := s.Gateway().Things
		if i := slices.IndexFunc(all, func(x Thing) bool { return x.Name == name }); i >= 0 {
			return &all[i]
		}
		return nil
	}
	values := func(name string) string {
		x := find(name)
		if x == nil {
			return "none"
		}
		var said []string
		for _, p := range x.Points {
			if p.Value != nil {
				v, _ := json.Marshal(*p.Value)
				said = append(said, p.ID+"="+string(v)+p.Unit)
			}
		}
		if !x.Online {
			said = append(said, "away")
		}
		return strings.Join(said, " ")
	}
	wait := func(what string, ok func() bool) {
		t.Helper()
		for start := time.Now(); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Since(start) > 15*time.Second {
				t.Fatalf("never: %s; %+v", what, s.Gateway().Things)
			}
		}
	}
	is := func(name, want string) {
		t.Helper()
		wait(name+" "+want+", but "+values(name), func() bool { return values(name) == want })
	}

	if err := pair("34970112333", 5); !errors.Is(err, matter.ErrCode) {
		t.Error("a mistyped code:", err)
	}
	for i, name := range []string{"plug", "sensors", "lock", "bridge"} {
		if err := pair(codes[name], uint64(256+i)); err != nil {
			t.Fatal(name, err)
		}
	}
	is("Ổ cắm máy giặt", "1/onOff=0")
	is("Maker sensors", "1/contact=0 2/temperature=-12.5°C 3/humidity=61% 4/illuminance=100lx 5/leak=0")
	is("Maker lock", "")
	is("Thing 0", "2/onOff=0")
	is("Thing 11", "13/contact=1")
	if x := find("Maker lock"); len(x.Points) != 0 || !x.Paired {
		t.Errorf("%+v", x)
	}
	if n := len(s.Gateway().Things); n != 4+12 {
		t.Error(n, "things")
	}

	tell(map[string]any{"node": "sensors", "part": "door", "set": map[string]any{"booleanState": map[string]any{"stateValue": false}}})
	tell(map[string]any{"node": "sensors", "part": "leak", "set": map[string]any{"booleanState": map[string]any{"stateValue": true}}})
	is("Maker sensors", "1/contact=1 2/temperature=-12.5°C 3/humidity=61% 4/illuminance=100lx 5/leak=1")
	tell(map[string]any{"node": "bridge", "part": "b3", "set": map[string]any{"bridgedDeviceBasicInformation": map[string]any{"reachable": false}}})
	is("Thing 3", "5/contact=1 away")
	tell(map[string]any{"node": "bridge", "add": 12})
	is("Thing 12", "14/onOff=0")

	for _, on := range []bool{true, false} {
		for _, name := range []string{"Ổ cắm máy giặt", "Thing 2"} {
			x := find(name)
			if err := s.Order(ctx, Order{Thing: x.ID, Point: x.Points[0].ID, On: on}); err != nil {
				t.Error(name, err)
			}
			if v := find(name).Points[0].Value; *v != number01(on) {
				t.Error(name, on, *v)
			}
		}
	}

	// A new password, and with it a new gateway: everything comes back by itself.
	raw, _ := json.Marshal(Setup{Gateway: "another", Matter: &f})
	if err := s.Set(raw); err != nil {
		t.Fatal(err)
	}
	is("Ổ cắm máy giặt", "1/onOff=0")

	data, _ := json.Marshal(f.Nodes[0].ID)
	if _, err := s.Devices(ctx, Call{Do: "unpair", Data: data}); err != nil {
		t.Error(err)
	}
	f.Nodes = f.Nodes[1:]
	give()
	wait("the plug is gone", func() bool { return find("Ổ cắm máy giặt") == nil })
	d.Wait(t, "plug free")

	short, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err := s.PairMatter(short, codes["lock"], 301); err == nil {
		t.Error("a device that waits for nobody was added")
	}
}
