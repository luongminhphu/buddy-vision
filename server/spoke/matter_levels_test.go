package spoke

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke/matter"
	"github.com/luongminhphu/buddy-vision/server/spoke/matter/trydevices"
)

// A dimmable light and a roller shade made with matter.js are dimmed and moved; an awning is only shown.
func TestMatterLevels(t *testing.T) {
	d := trydevices.Start(t, "levels")
	port := GatewayPort
	GatewayPort = 18932
	defer func() { GatewayPort = port }()
	f, err := matter.NewFabric()
	if err != nil {
		t.Fatal(err)
	}
	s := &Station{}
	give := func() {
		raw, _ := json.Marshal(Setup{Gateway: "secret", Matter: &f})
		if err := s.Set(raw); err != nil {
			t.Fatal(err)
		}
	}
	defer s.Set([]byte("{}"))
	give()
	data, _ := json.Marshal(256)
	got, err := s.Devices(t.Context(), Call{Do: "pair", Path: d.Codes["levels"], Data: data})
	if err != nil {
		t.Fatal(err)
	}
	f.Nodes = append(f.Nodes, got.(matter.Node))
	give()
	var x Thing
	var light, shade, awning *Point
	points := func() bool {
		light, shade, awning = nil, nil, nil
		list := s.Gateway().Things
		if len(list) != 1 {
			return false
		}
		x = list[0]
		var covers []*Point
		for i := range x.Points {
			switch p := &x.Points[i]; {
			case p.Switch && x.Dimmer(p.ID) != nil && x.Dimmer(p.ID).Value != nil:
				light = p
			case p.Measures == Position && p.Value != nil:
				covers = append(covers, p)
			}
		}
		slices.SortFunc(covers, func(a, b *Point) int { return len(a.ID) - len(b.ID) })
		for _, p := range covers {
			if p.Set {
				shade = p
			} else {
				awning = p
			}
		}
		return light != nil && shade != nil && awning != nil
	}
	for start := time.Now(); !points(); time.Sleep(20 * time.Millisecond) {
		if time.Since(start) > 15*time.Second {
			t.Fatalf("%+v", s.Gateway().Things)
		}
	}
	if !shade.Stop || awning.Stop {
		t.Errorf("%+v", x.Points)
	}
	half := 50.0
	if err := s.Order(t.Context(), Order{Thing: x.ID, Point: light.ID, On: true, Value: &half}); err != nil {
		t.Error(err)
	}
	d.Wait(t, "lamp 127")
	quarter := 25.0
	if err := s.Order(t.Context(), Order{Thing: x.ID, Point: shade.ID, On: true, Value: &quarter}); err != nil {
		t.Error(err)
	}
	d.Wait(t, "shade 7500")
	if err := s.Order(t.Context(), Order{Thing: x.ID, Point: shade.ID, Stop: true}); err != nil {
		t.Error(err)
	}
	if s.Order(t.Context(), Order{Thing: x.ID, Point: awning.ID, On: true, Value: &quarter}) == nil {
		t.Error("an awning was moved")
	}
}
