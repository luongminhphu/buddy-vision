package spoke

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke/matter"
)

// Matter devices need no broker: the driver in spoke/matter talks to each of them, and what they say stands beside what
// the others say over MQTT. One part of the gateway may fail without the other.

func init() { matter.Caught = Caught }

type matterHome struct {
	g      *gateway
	fabric matter.Fabric
	c      *matter.Controller
	ctx    context.Context
	stop   context.CancelFunc
	nodes  map[uint64]*matterNode
	adding sync.Mutex // one at a time
}

// matterNode is one device, which may be a bridge with many others behind it. All of it is under the gateway's lock.
type matterNode struct {
	h      *matterHome
	id     uint64
	stop   context.CancelFunc
	things []string
	spots  map[matter.Attribute][]spot
	units  map[matter.Attribute]float64 // of air measurements, by the attribute that tells it
	parts  map[uint16]any               // the lists of parts, to notice when a bridge got something new
}

// spot is where a value goes.
type spot struct {
	thing, point string
	read         func(n *matterNode, a matter.Attribute, v any) (float64, bool)
	motion       bool // whether the cover moves, not a value
}

type matterWord struct {
	cluster, attribute uint32
	measures, unit     string
	read               func(n *matterNode, a matter.Attribute, v any) (float64, bool)
}

func times(factor float64) func(*matterNode, matter.Attribute, any) (float64, bool) {
	return func(_ *matterNode, _ matter.Attribute, v any) (float64, bool) {
		f, ok := matter.Number(v)
		return math.Round(f*factor*1e4) / 1e4, ok
	}
}

func is(test func(float64) bool) func(*matterNode, matter.Attribute, any) (float64, bool) {
	return func(_ *matterNode, _ matter.Attribute, v any) (float64, bool) {
		f, ok := matter.Number(v)
		return number01(test(f)), ok
	}
}

const unitOfAir = 8 // the attribute with the unit of an air measurement

// air reads a concentration in the unit that this app uses, when the device uses one that fits.
func air(factors map[float64]float64) func(*matterNode, matter.Attribute, any) (float64, bool) {
	return func(n *matterNode, a matter.Attribute, v any) (float64, bool) {
		a.ID = unitOfAir
		unit, known := n.units[a]
		f, ok := matter.Number(v)
		factor, fits := factors[unit]
		return f * factor, ok && known && fits
	}
}

func positive(v float64) bool { return v > 0 }
func zero(v float64) bool     { return v == 0 }

// matterWords says what of the standard's many clusters is used here. There is no lock among them, and there never is one.
var matterWords = []matterWord{
	{0x06, 0, OnOff, "", is(positive)},
	{levelControl, 0, Level, "%", func(_ *matterNode, _ matter.Attribute, v any) (float64, bool) {
		f, ok := matter.Number(v)
		return math.Round(f * 100 / 254), ok
	}},
	{windowCovering, 0x0e, Position, "%", func(_ *matterNode, _ matter.Attribute, v any) (float64, bool) {
		f, ok := matter.Number(v)
		return math.Round(100 - f/100), ok // the standard counts how far it is closed, in hundredths
	}},
	{0x406, 0, Occupancy, "", is(func(v float64) bool { return int(v)&1 == 1 })},
	{0x5c, 1, Smoke, "", is(positive)},
	{0x5c, 2, Gas, "", is(positive)},
	{0x402, 0, Temperature, "°C", times(0.01)},
	{0x405, 0, Humidity, "%", times(0.01)},
	{0x403, 0, Pressure, "hPa", times(1)},
	{0x400, 0, Illuminance, "lx", func(_ *matterNode, _ matter.Attribute, v any) (float64, bool) {
		f, ok := matter.Number(v)
		if f == 0 { // too dark to tell
			return 0, ok
		}
		return math.Round(math.Pow(10, (f-1)/10000)), ok
	}},
	{0x40d, 0, CO2, "ppm", air(map[float64]float64{0: 1, 1: 0.001})},
	{0x42a, 0, PM25, "µg/m³", air(map[float64]float64{3: 1000, 4: 1, 5: 0.001})},
	{0x90, 8, Power, "W", times(0.001)},
	{0x91, 1, Energy, "kWh", func(_ *matterNode, _ matter.Attribute, v any) (float64, bool) {
		f, ok := matter.Number(matter.First(v))
		return f / 1e6, ok
	}},
	{0x2f, 12, Battery, "%", times(0.5)},
}

// A plain yes or no means what the kind of device says.
var matterKinds = map[uint32]matterWord{
	0x15: {0x45, 0, Contact, "", is(zero)}, // there yes means that it touches, which is closed
	0x43: {0x45, 0, Leak, "", is(positive)},
}

// What a cover says it is (WindowCovering, Type): roller shade, drapery and lifting blind are curtains. Awnings,
// shutters, screens and whatever does not say are only shown.
var matterCurtains = []uint32{0, 1, 2, 3, 4, 8}

const (
	levelControl, windowCovering = 0x08, 0x102
	descriptor, bridged          = 0x1d, 0x39
	aggregator                   = 0x0e
	reachable                    = 17
)

// MatterID is what a Matter device is called among the things.
func MatterID(node uint64) string { return fmt.Sprintf("matter/%x", node) }

// Plan makes things of what the device consists of.
func (n *matterNode) Plan(parts map[matter.Attribute]any) (watch []matter.Attribute) {
	g := n.h.g
	g.mu.Lock()
	defer g.mu.Unlock()
	b := &book{things: g.things}
	get := func(endpoint uint16, cluster, id uint32) any {
		return parts[matter.Attribute{Endpoint: endpoint, Cluster: cluster, ID: id}]
	}
	var endpoints []uint16
	for a := range parts {
		if a.Cluster == descriptor && a.ID == 1 {
			endpoints = append(endpoints, a.Endpoint)
		}
	}
	slices.Sort(endpoints)
	owner := map[uint16]uint16{} // the endpoint of the device behind the bridge
	bridge := false
	for _, e := range endpoints {
		bridge = bridge || slices.Contains(matter.Numbers(get(e, descriptor, 0)), aggregator)
		if slices.Contains(matter.Numbers(get(e, descriptor, 1)), bridged) {
			owner[e] = e
			for _, part := range matter.Numbers(get(e, descriptor, 3)) {
				owner[uint16(part)] = e
			}
		}
	}
	named := func(endpoint uint16, cluster uint32) (name, model string) {
		model = strings.TrimSpace(matter.Text(get(endpoint, cluster, 1)) + " " + matter.Text(get(endpoint, cluster, 3)))
		if name = matter.Text(get(endpoint, cluster, 5)); name == "" {
			name = model
		}
		return name, model
	}
	thing := func(id string, endpoint uint16, cluster uint32) *Thing {
		name, model := named(endpoint, cluster)
		t := b.thing(id, name, model, "")
		if t != nil {
			t.node, t.Online = n.id, true
			b.heard(t)
		}
		return t
	}
	root := MatterID(n.id)
	if t := thing(root, 0, 0x28); t != nil {
		t.Paired = true
	}
	n.spots, n.units, n.parts = map[matter.Attribute][]spot{}, map[matter.Attribute]float64{}, map[uint16]any{}
	things, points := []string{root}, map[string][]string{}
	for _, e := range endpoints {
		id := root
		if own, ok := owner[e]; ok {
			if id = root + "/" + strconv.Itoa(int(own)); own == e {
				if thing(id, e, bridged) == nil {
					continue
				}
				things = append(things, id)
				a := matter.Attribute{Endpoint: e, Cluster: bridged, ID: reachable}
				n.spots[a] = append(n.spots[a], spot{thing: id})
				watch = append(watch, a)
			}
		}
		t := b.things[id]
		if t == nil {
			continue
		}
		words := matterWords
		for _, kind := range matter.Numbers(get(e, descriptor, 0)) {
			if w, ok := matterKinds[kind]; ok {
				words = append(slices.Clone(words), w)
			}
		}
		clusters := matter.Numbers(get(e, descriptor, 1))
		for _, w := range words {
			if !slices.Contains(clusters, w.cluster) {
				continue
			}
			p := t.has(Point{ID: fmt.Sprintf("%d/%s", e, w.measures), Measures: w.measures, Unit: w.unit, Switch: w.measures == OnOff})
			if p == nil {
				continue
			}
			points[id] = append(points[id], p.ID)
			a := matter.Attribute{Endpoint: e, Cluster: w.cluster, ID: w.attribute}
			n.spots[a] = append(n.spots[a], spot{id, p.ID, w.read, false})
			watch = append(watch, a)
			switch w.measures {
			case Level: // of the light or the plug at the same endpoint; else it is a fan or a pump
				if slices.Contains(clusters, 0x06) {
					p.Set, p.Of = true, fmt.Sprintf("%d/%s", e, OnOff)
				}
			case Position:
				kind, ok := matter.Number(get(e, windowCovering, 0))
				p.Set = ok && slices.Contains(matterCurtains, uint32(kind))
				p.Stop = p.Set
				moves := matter.Attribute{Endpoint: e, Cluster: windowCovering, ID: 0x0a}
				n.spots[moves] = append(n.spots[moves], spot{id, p.ID, nil, true})
				watch = append(watch, moves)
			}
			if w.measures == CO2 || w.measures == PM25 {
				watch = append(watch, matter.Attribute{Cluster: w.cluster, ID: unitOfAir})
			}
		}
	}
	for _, id := range things {
		if t := b.things[id]; t != nil {
			t.Points = slices.DeleteFunc(t.Points, func(p Point) bool { return !slices.Contains(points[id], p.ID) })
		}
	}
	for _, id := range n.things {
		if !slices.Contains(things, id) {
			delete(g.things, id)
		}
	}
	n.things = things
	if bridge {
		for _, e := range endpoints {
			n.parts[e] = fmt.Sprint(get(e, descriptor, 3))
		}
		watch = append(watch, matter.Attribute{Cluster: descriptor, ID: 3})
	}
	return watch
}

func (n *matterNode) Told(values map[matter.Attribute]any) (again bool) {
	g := n.h.g
	g.mu.Lock()
	b := &book{things: g.things}
	for a, v := range values {
		if u, ok := matter.Number(v); ok && a.ID == unitOfAir {
			n.units[a] = u
		}
		if a.Cluster == descriptor && len(n.parts) > 0 && n.parts[a.Endpoint] != fmt.Sprint(v) {
			again = true
		}
	}
	for a, v := range values {
		for _, s := range n.spots[a] {
			t := b.things[s.thing]
			if t == nil {
				continue
			}
			if s.motion {
				if p := t.point(s.point); p != nil {
					f, _ := matter.Number(v)
					p.moving = f != 0
				}
				continue
			}
			if s.read == nil {
				t.Online, _ = v.(bool)
				continue
			}
			if f, ok := s.read(n, a, v); ok {
				b.tell(t, t.point(s.point), f)
			}
		}
	}
	now := time.Now().Unix()
	for _, id := range n.things {
		if t := b.things[id]; t != nil && t.Online {
			t.Heard = now
		}
	}
	g.mu.Unlock()
	for _, id := range slices.Compact(slices.Sorted(slices.Values(b.changed))) {
		g.news(id)
	}
	return again
}

func (n *matterNode) Gone() {
	n.h.g.mu.Lock()
	defer n.h.g.mu.Unlock()
	for _, id := range n.things {
		if t := n.h.g.things[id]; t != nil {
			t.Online = false
		}
	}
}

/* ---------- the gateway's side ---------- */

// know makes the gateway follow exactly the devices of this fabric. The caller holds the station's lock, so one at a time.
func (g *gateway) know(f *matter.Fabric) {
	g.mu.Lock()
	h := g.matter
	g.mu.Unlock()
	if h != nil && (f == nil || f.ID != h.fabric.ID) {
		h.stop()
		for _, n := range h.nodes {
			g.forget(n)
		}
		h = nil
	}
	if f != nil && h == nil {
		c, err := matter.Open(*f)
		if err != nil {
			slog.Error("Matter", "err", err)
			f = nil
		} else {
			h = &matterHome{g: g, fabric: *f, c: c, nodes: map[uint64]*matterNode{}}
			h.ctx, h.stop = context.WithCancel(g.ctx)
			context.AfterFunc(h.ctx, c.Close)
		}
	}
	g.mu.Lock()
	g.matter = h
	g.mu.Unlock()
	if f == nil || h == nil {
		return
	}
	h.c.Have(f.Nodes)
	wanted := map[uint64]bool{}
	for _, node := range f.Nodes {
		wanted[node.ID] = true
		if h.nodes[node.ID] != nil {
			continue
		}
		ctx, stop := context.WithCancel(h.ctx)
		n := &matterNode{h: h, id: node.ID, stop: stop, things: []string{MatterID(node.ID)}}
		h.nodes[node.ID] = n
		g.mu.Lock()
		if t := (&book{things: g.things}).thing(n.things[0], cmp.Or(node.Name, "Matter"), "", ""); t != nil && t.node == 0 { // until it tells more
			t.node, t.Online, t.Paired = n.id, false, true
		}
		g.mu.Unlock()
		go Steady(ctx, func(ctx context.Context) { h.c.Follow(ctx, node, n) })
	}
	for id, n := range maps.All(h.nodes) {
		if !wanted[id] {
			g.forget(n)
			delete(h.nodes, id)
		}
	}
}

func (g *gateway) forget(n *matterNode) {
	n.stop()
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, id := range n.things {
		delete(g.things, id)
	}
	n.things = nil
}

func (s *Station) matter() (*matterHome, error) {
	g := s.entrance()
	if g == nil {
		return nil, errors.New("the gateway is off")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.matter == nil {
		return nil, errors.New("Matter is not ready")
	}
	return g.matter, nil
}

// PairMatter adds the device with this code. The hub keeps what is returned, and sends it back with the next setup.
func (s *Station) PairMatter(ctx context.Context, code string, id uint64) (matter.Node, error) {
	h, err := s.matter()
	if err != nil {
		return matter.Node{}, err
	}
	h.adding.Lock()
	defer h.adding.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 80*time.Second)
	defer cancel()
	return h.c.Add(ctx, code, id)
}

// UnpairMatter tells a device to forget this place.
func (s *Station) UnpairMatter(ctx context.Context, id uint64) error {
	h, err := s.matter()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return h.c.Remove(ctx, id)
}

// order switches or sets a point, whose name begins with its endpoint.
func (h *matterHome) order(ctx context.Context, node uint64, point, measures string, value float64, stop bool) error {
	part, _, _ := strings.Cut(point, "/")
	endpoint, err := strconv.ParseUint(part, 10, 16)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, orderWait)
	defer cancel()
	cluster, command, arguments := uint32(0x06), uint32(value), []uint64(nil) // off is 0, on is 1
	switch {
	case measures == Level: // to that level and on with it: level, transition time, two options
		cluster, command, arguments = levelControl, 4, []uint64{uint64(max(1, math.Round(value*254/100))), 0, 0, 0}
	case stop:
		cluster, command = windowCovering, 2
	case measures == Position:
		cluster, command, arguments = windowCovering, 5, []uint64{uint64(math.Round((100 - value) * 100))}
	}
	return h.c.Command(ctx, node, uint16(endpoint), cluster, command, arguments...)
}
