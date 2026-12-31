package spoke

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Each make of smart devices uses MQTT in its own way. A new one is a new dialect here, and nothing else changes: not the
// gateway, not the hub, not the flows. All of them run under the gateway's lock.

type dialect interface {
	// hear notes what a message says, and returns false when it isn't one of its own.
	hear(b *book, topic string, payload []byte) bool
	// order is the message that switches or sets a point, or "" when the device isn't one of its own. value is 0 or 1 for a
	// switch and 0 to 100 for a level or a position.
	order(t *Thing, p *Point, value float64, stop bool) (topic, payload string)
}

func allDialects(helper *zigbeeHelper) []dialect {
	return []dialect{&zigbee{bases: map[string]map[string]string{}, helper: helper}, &tasmota{bases: map[string]*tasmotaDevice{}}, &shelly{}}
}

/* ---------- Zigbee2MQTT ---------- */

// zigbee knows, for each Zigbee2MQTT, its devices by the names people gave them.
type zigbee struct {
	bases  map[string]map[string]string
	helper *zigbeeHelper
}

type expose struct {
	Type     string          `json:"type"`
	Name     string          `json:"name"`
	Property string          `json:"property"`
	Access   int             `json:"access"` // 1: it tells, 2: it can be set
	Unit     string          `json:"unit"`
	On       json.RawMessage `json:"value_on"`
	Off      json.RawMessage `json:"value_off"`
	Features []expose        `json:"features"`
	Max      float64         `json:"value_max"`
	Values   []string        `json:"values"`
}

// zigbeeWords are its names for what is measured. Calibrations and other settings are left out.
var zigbeeWords = map[string]string{"contact": Contact, "occupancy": Occupancy, "presence": Occupancy, "water_leak": Leak, "smoke": Smoke, "gas": Gas, "carbon_monoxide": Gas, "vibration": Vibration,
	"temperature": Temperature, "humidity": Humidity, "pressure": Pressure, "illuminance": Illuminance, "illuminance_lux": Illuminance, "co2": CO2, "pm25": PM25, "power": Power, "energy": Energy, "battery": Battery}

// cover is the position of a cover, with the verdict on whether it is a curtain.
func (z *zigbee) cover(t *Thing, list []expose, curtain int) (ids []string) {
	p := Point{Measures: Position, Unit: "%"}
	settable := false
	for _, e := range list {
		switch {
		case e.Name == "position" && e.Type == "numeric" && e.Access&1 == 1:
			p.ID, settable = e.Property, e.Access&2 == 2
		case e.Name == "state" && e.Access&2 == 2 && slices.Contains(e.Values, "STOP"):
			p.stopKey = e.Property
		}
	}
	if settable {
		p.judge(curtain, p.stopKey != "")
	}
	if p.ID != "" && t.has(p) != nil {
		ids = append(ids, p.ID)
	}
	return ids
}

func (z *zigbee) points(t *Thing, list []expose, curtain int) (ids []string) {
	for _, e := range list {
		p := Point{ID: e.Property, Unit: e.Unit, on: e.On, off: e.Off}
		switch {
		case e.Type == "switch" || e.Type == "light":
			inside := z.points(t, e.Features, curtain)
			// the brightness is that of the switch beside it
			i := slices.IndexFunc(inside, func(id string) bool { return t.point(id).Switch })
			for _, id := range inside {
				if l := t.point(id); i >= 0 && l.Measures == Level {
					l.Of = inside[i]
				}
			}
			ids = append(ids, inside...)
			continue
		case e.Type == "cover":
			ids = append(ids, z.cover(t, e.Features, curtain)...)
			continue
		case e.Type == "numeric" && e.Name == "brightness" && e.Access&3 == 3:
			p.Measures, p.Unit, p.Set, p.max = Level, "%", true, cmp.Or(e.Max, 254)
		case e.Type == "binary" && e.Access&3 == 3 && (e.Name == "state" || e.Name == "alarm"): // never a lock: that is a type of its own
			p.Measures, p.Switch = OnOff, true
		case (e.Type == "binary" || e.Type == "numeric") && e.Access&3 == 1 && (e.Type == "binary") == YesNo(zigbeeWords[e.Name]):
			p.Measures = zigbeeWords[e.Name]
		}
		if p.Measures != "" && p.ID != "" && t.has(p) != nil {
			ids = append(ids, p.ID)
		}
	}
	return ids
}

func (z *zigbee) hear(b *book, topic string, payload []byte) bool {
	if about, ok := strings.CutPrefix(topic, HelperTopic+"/bridge/"); ok {
		z.helper.hear(about, payload)
	}
	if base, ok := strings.CutSuffix(topic, "/bridge/devices"); ok {
		var list []struct {
			Address    string `json:"ieee_address"`
			Name       string `json:"friendly_name"`
			Type       string `json:"type"`
			Definition *struct {
				Model   string   `json:"model"`
				Vendor  string   `json:"vendor"`
				About   string   `json:"description"`
				Exposes []expose `json:"exposes"`
			} `json:"definition"`
		}
		if json.Unmarshal(payload, &list) != nil {
			return false
		}
		names := map[string]string{}
		for _, d := range list {
			if d.Address == "" || d.Type == "Coordinator" || d.Definition == nil {
				continue
			}
			model := d.Definition.Vendor + " " + d.Definition.Model
			t := b.thing("zigbee/"+d.Address, d.Name, model, base+"/"+d.Name)
			if t == nil {
				continue
			}
			if t.Paired = base == HelperTopic; d.Name == d.Address { // nobody gave it a name yet
				t.Name = cut(model)
			}
			curtain := covering(-1, d.Definition.About, d.Name)
			// Tuya's motors of this kind also move gates, and their description lists all they might be: the name alone counts
			if strings.HasPrefix(d.Definition.Model, "TS0601_cover") {
				curtain = min(covering(-1, "", d.Name), coverAsk)
			}
			ids := z.points(t, d.Definition.Exposes, curtain)
			t.Points = slices.DeleteFunc(t.Points, func(p Point) bool { return !slices.Contains(ids, p.ID) })
			names[d.Name] = t.ID
			if t.Heard == 0 {
				b.heard(t)
			}
		}
		for _, id := range z.bases[base] { // one that was removed there
			if !slices.Contains(slices.Collect(maps.Values(names)), id) {
				if b.get(id) != nil {
					delete(b.things, id)
				}
			}
		}
		z.bases[base] = names
		return true
	}
	for base, names := range z.bases {
		rest, ok := strings.CutPrefix(topic, base+"/")
		if !ok {
			continue
		}
		if rest == "bridge/state" {
			for _, id := range names {
				if t := b.get(id); t != nil {
					if t.Online = !offline(payload); t.Online { // all of them, also those with a battery: nobody hears them now
						b.heard(t)
					}
				}
			}
			return true
		}
		name, about := strings.CutSuffix(rest, "/availability")
		if t := b.get(names[name]); about && t != nil {
			t.Online = !offline(payload) // it knows about batteries
			return true
		}
		t := b.get(names[rest])
		var said map[string]json.RawMessage
		if t == nil || json.Unmarshal(payload, &said) != nil {
			return true
		}
		t.Online = true
		b.heard(t)
		for i := range t.Points {
			p := &t.Points[i]
			raw, ok := said[p.ID]
			if !ok || string(raw) == "null" {
				continue
			}
			if !YesNo(p.Measures) {
				if v, err := strconv.ParseFloat(string(raw), 64); err == nil {
					if p.max != 0 {
						v = math.Round(v * 100 / p.max)
					}
					b.tell(t, p, v)
				}
				continue
			}
			yes := bytes.Equal(raw, p.on)
			if !yes && !bytes.Equal(raw, p.off) {
				continue
			}
			if p.Measures == Contact { // there it is about the magnet: touching means closed
				yes = string(raw) != "true"
			}
			b.tell(t, p, number01(yes))
		}
		return true
	}
	return false
}

func number01(yes bool) float64 {
	if yes {
		return 1
	}
	return 0
}

// offline reads both the old way and the new one.
func offline(payload []byte) bool {
	var x struct{ State string }
	json.Unmarshal(payload, &x)
	return x.State == "offline" || string(payload) == "offline"
}

func (z *zigbee) order(t *Thing, p *Point, value float64, stop bool) (topic, payload string) {
	if !strings.HasPrefix(t.ID, "zigbee/") {
		return "", ""
	}
	key, said := p.ID, p.off
	switch {
	case stop:
		if p.stopKey == "" {
			return "", ""
		}
		key, said = p.stopKey, json.RawMessage(`"STOP"`)
	case p.Measures == Level:
		said, _ = json.Marshal(math.Round(value * p.max / 100))
	case p.Measures == Position:
		said, _ = json.Marshal(math.Round(value))
	case value != 0:
		said = p.on
	}
	words := map[string]json.RawMessage{key: said}
	// some dimmers keep their light off when only the brightness is set
	if sw := t.point(p.Of); p.Measures == Level && sw != nil && sw.on != nil {
		words[sw.ID] = sw.on
	}
	raw, _ := json.Marshal(words)
	return t.address + "/set", string(raw)
}

/* ---------- Tasmota ---------- */

type tasmota struct{ bases map[string]*tasmotaDevice } // by what its topics begin with

type tasmotaDevice struct {
	id, command, tele, stat, offline string
	words                            []string // off and on
}

var tasmotaWords = map[string]string{"Temperature": Temperature, "Humidity": Humidity, "Pressure": Pressure, "Illuminance": Illuminance, "CarbonDioxide": CO2, "PM2.5": PM25}

func (x *tasmota) hear(b *book, topic string, payload []byte) bool {
	if rest, ok := strings.CutPrefix(topic, "tasmota/discovery/"); ok {
		mac, what, _ := strings.Cut(rest, "/")
		id := "tasmota/" + mac
		if what == "sensors" {
			var said struct {
				SN json.RawMessage `json:"sn"`
			}
			if t := b.get(id); t != nil && json.Unmarshal(payload, &said) == nil {
				x.sensors(b, t, said.SN)
			}
			return true
		}
		var d struct {
			Name    string    `json:"dn"`
			Names   []*string `json:"fn"`
			Model   string    `json:"md"`
			Offline string    `json:"ofln"`
			State   []string  `json:"state"`
			Topic   string    `json:"t"`
			Full    string    `json:"ft"`
			Parts   []string  `json:"tp"`
			Relays  []int     `json:"rl"`
			Battery int       `json:"bat"`
			Light   int       `json:"lt_st"` // what kind of light, 0 for none
		}
		if what != "config" || json.Unmarshal(payload, &d) != nil || d.Topic == "" || len(d.Parts) != 3 || len(d.State) < 2 || !strings.Contains(d.Full, "%prefix%") {
			return true
		}
		at := func(part string) string {
			return strings.NewReplacer("%prefix%", part, "%topic%", d.Topic).Replace(d.Full)
		}
		dev := &tasmotaDevice{id, at(d.Parts[0]), at(d.Parts[2]), at(d.Parts[1]), d.Offline, d.State[:2]}
		t := b.thing(id, d.Name, "Tasmota "+d.Model, dev.command)
		if t == nil {
			return true
		}
		b.heard(t)
		maps.DeleteFunc(x.bases, func(_ string, old *tasmotaDevice) bool { return old.id == id })
		x.bases[dev.tele], x.bases[dev.stat] = dev, dev
		name := func(i int) string {
			if i < len(d.Names) && d.Names[i] != nil {
				return *d.Names[i]
			}
			return d.Name
		}
		shutters, dimmer, second := 0, false, false
		for i, kind := range d.Relays {
			switch kind {
			case 1, 2:
				t.has(Point{ID: "POWER" + strconv.Itoa(i+1), Measures: OnOff, Switch: true})
				if kind == 2 && d.Light > 0 && !dimmer {
					dimmer = true
					t.has(Point{ID: "Dimmer", Measures: Level, Unit: "%", Set: true, Of: "POWER" + strconv.Itoa(i+1)})
				}
			case 3: // a shutter has two relays, which must not be switched apart
				if second = !second; !second {
					continue
				}
				shutters++
				p := Point{ID: "Shutter" + strconv.Itoa(shutters), Measures: Position, Unit: "%"}
				p.judge(covering(-1, "", name(i)), true)
				t.has(p)
			}
		}
		b.answers = append(b.answers, [2]string{dev.command + "STATE", ""}) // how it is now
		return true
	}
	i := strings.LastIndex(topic, "/") + 1
	d := x.bases[topic[:i]]
	if d == nil {
		return false
	}
	t := b.get(d.id)
	if t == nil {
		return true
	}
	what := topic[i:]
	if what == "LWT" {
		b.online(t, string(payload) != d.offline)
		return true
	}
	b.online(t, true)
	power := func(key, value string) {
		if key == "POWER" { // it has only one
			key = "POWER1"
		}
		if p := t.point(key); p != nil && slices.Contains(d.words, value) {
			b.tell(t, p, number01(value == d.words[1]))
		}
	}
	if what == "SENSOR" {
		x.sensors(b, t, payload)
		return true
	}
	var said map[string]any
	if json.Unmarshal(payload, &said) != nil {
		power(what, string(payload))
		return true
	}
	if inner, ok := said["StatusSTS"].(map[string]any); ok {
		said = inner
	}
	for k, v := range said {
		switch v := v.(type) {
		case string:
			power(k, v)
		case float64:
			if k == "Dimmer" && t.point(k) != nil {
				b.tell(t, t.point(k), v)
			}
		}
	}
	x.shutters(b, t, said)
	return true
}

// shutters reads "Shutter1":{"Position":50,"Direction":0}, written in capitals in answers to an order.
func (x *tasmota) shutters(b *book, t *Thing, all map[string]any) {
	for k, v := range all {
		n, ok := strings.CutPrefix(strings.ToUpper(k), "SHUTTER")
		said, _ := v.(map[string]any)
		p := t.point("Shutter" + n)
		if !ok || p == nil {
			continue
		}
		if way, ok := said["Direction"].(float64); ok {
			p.moving = way != 0
		}
		if at, ok := said["Position"].(float64); ok {
			b.tell(t, p, at)
		}
	}
}

func (x *tasmota) sensors(b *book, t *Thing, payload []byte) {
	var all map[string]any
	if json.Unmarshal(payload, &all) != nil {
		return
	}
	x.shutters(b, t, all)
	degree := "°C"
	if all["TempUnit"] == "F" {
		degree = "°F"
	}
	units := map[string]string{Temperature: degree, Humidity: "%", Pressure: "hPa", Illuminance: "lx", CO2: "ppm", PM25: "µg/m³"}
	for _, chip := range slices.Sorted(maps.Keys(all)) {
		said, _ := all[chip].(map[string]any)
		for _, k := range slices.Sorted(maps.Keys(said)) {
			v, ok := said[k].(float64)
			p := Point{ID: chip + "/" + k, Measures: tasmotaWords[k]}
			p.Unit = units[p.Measures]
			if chip == "ENERGY" {
				switch k {
				case "Power":
					p.Measures, p.Unit = Power, "W"
				case "Total":
					p.Measures, p.Unit = Energy, "kWh"
				}
			}
			if ok && p.Measures != "" {
				b.tell(t, t.has(p), v)
			}
		}
	}
}

func (x *tasmota) order(t *Thing, p *Point, value float64, stop bool) (topic, payload string) {
	if !strings.HasPrefix(t.ID, "tasmota/") {
		return "", ""
	}
	n, shutter := strings.CutPrefix(p.ID, "Shutter")
	switch {
	case stop && !shutter:
		return "", ""
	case stop:
		return t.address + "ShutterStop" + n, ""
	case shutter:
		return t.address + "ShutterPosition" + n, strconv.Itoa(int(math.Round(value)))
	}
	return t.address + p.ID, strconv.Itoa(int(math.Round(value)))
}

/* ---------- Shelly, from the second generation on ---------- */

// shelly needs no list: its topics tell whose they are. By itself such a device tells only what changes, so it is asked
// for everything when it comes.
type shelly struct{}

func (shelly) hear(b *book, topic string, payload []byte) bool {
	find := func(prefix string) *Thing { return b.thing("shelly/"+prefix, "", "", prefix) }
	if prefix, ok := strings.CutSuffix(topic, "/online"); ok && (string(payload) == "true" || string(payload) == "false") {
		yes := string(payload) == "true"
		t := b.get("shelly/" + prefix)
		if t == nil && yes {
			t = find(prefix)
			if t != nil {
				t.Name, t.Model = cut(prefix), "Shelly"
			}
		}
		if t == nil {
			return true
		}
		b.online(t, yes)
		if yes {
			b.answers = append(b.answers, [2]string{prefix + "/command", "announce"}, [2]string{prefix + "/command", "status_update"})
		}
		return true
	}
	for _, end := range []string{"/announce", "/status", "/events/rpc"} {
		prefix, ok := strings.CutSuffix(topic, end)
		t := b.get("shelly/" + prefix)
		if !ok || t == nil {
			continue
		}
		b.online(t, true)
		switch end {
		case "/announce":
			var about struct{ Name, App string }
			if json.Unmarshal(payload, &about) == nil {
				find(prefix)
				if about.Name != "" {
					t.Name = cut(about.Name)
					for i := range t.Points { // its status may have come before its name
						if p := &t.Points[i]; p.Measures == Position {
							p.judge(covering(-1, "", t.Name), true)
						}
					}
				}
				if about.App != "" {
					t.Model = cut("Shelly " + about.App)
				}
			}
		case "/status":
			shellyStatus(b, t, payload)
		default:
			var x struct {
				Method string
				Params json.RawMessage
			}
			if json.Unmarshal(payload, &x) == nil && (x.Method == "NotifyStatus" || x.Method == "NotifyFullStatus") {
				shellyStatus(b, t, x.Params)
			}
		}
		return true
	}
	if prefix, part, ok := strings.Cut(topic, "/status/"); ok { // when somebody turned that on
		if t := b.get("shelly/" + prefix); t != nil {
			b.online(t, true)
			raw, _ := json.Marshal(map[string]json.RawMessage{part: payload})
			shellyStatus(b, t, raw)
			return true
		}
	}
	return false
}

// shellyWords: the kind of part, the field in it, and what that is.
var shellyWords = []struct {
	part, field, measures, unit string
	switches                    bool
}{
	{"switch", "output", OnOff, "", true}, {"light", "output", OnOff, "", true}, {"light", "brightness", Level, "%", false}, {"cover", "current_pos", Position, "%", false}, {"switch", "apower", Power, "W", false}, {"switch", "aenergy/total", Energy, "Wh", false},
	{"pm1", "apower", Power, "W", false}, {"pm1", "aenergy/total", Energy, "Wh", false}, {"temperature", "tC", Temperature, "°C", false}, {"humidity", "rh", Humidity, "%", false},
	{"illuminance", "lux", Illuminance, "lx", false}, {"flood", "alarm", Leak, "", false}, {"smoke", "alarm", Smoke, "", false}, {"devicepower", "battery/percent", Battery, "%", false},
}

func shellyStatus(b *book, t *Thing, payload []byte) {
	var all map[string]any
	if json.Unmarshal(payload, &all) != nil {
		return
	}
	defer shellyMoves(t, all)
	for _, part := range slices.Sorted(maps.Keys(all)) {
		kind, _, _ := strings.Cut(part, ":")
		for _, w := range shellyWords {
			if w.part != kind {
				continue
			}
			v := all[part]
			for step := range strings.SplitSeq(w.field, "/") {
				inner, _ := v.(map[string]any)
				v = inner[step]
			}
			p := Point{ID: part + "/" + w.field, Measures: w.measures, Unit: w.unit, Switch: w.switches}
			switch w.measures {
			case Level:
				p.Set, p.Of = true, part+"/output"
			case Position:
				p.judge(covering(-1, "", t.Name), true)
			}
			if old := t.point(p.ID); old != nil {
				p.moving = old.moving
			}
			switch v := v.(type) {
			case bool:
				b.tell(t, t.has(p), number01(v))
			case float64:
				b.tell(t, t.has(p), v)
			}
		}
	}
}

// shellyMoves notes that a cover is on its way, which it may say without where it is.
func shellyMoves(t *Thing, all map[string]any) {
	for part, v := range all {
		said, _ := v.(map[string]any)
		state, _ := said["state"].(string)
		if p := t.point(part + "/current_pos"); p != nil && state != "" {
			p.moving = state == "opening" || state == "closing"
		}
	}
}

func (shelly) order(t *Thing, p *Point, value float64, stop bool) (topic, payload string) {
	if !strings.HasPrefix(t.ID, "shelly/") {
		return "", ""
	}
	part, _, _ := strings.Cut(p.ID, "/")
	kind, n, _ := strings.Cut(part, ":")
	method := map[string]string{"switch": "Switch.Set", "light": "Light.Set", "cover": "Cover.GoToPosition"}[kind]
	params := fmt.Sprintf(`"on":%t`, value != 0)
	switch {
	case stop && p.Measures != Position:
		return "", ""
	case p.Measures == Level:
		params = fmt.Sprintf(`"on":true,"brightness":%.0f`, value)
	case stop:
		method, params = "Cover.Stop", ""
	case p.Measures == Position:
		params = fmt.Sprintf(`"pos":%.0f`, value)
	}
	if _, err := strconv.Atoi(n); err != nil || method == "" {
		return "", ""
	}
	if params != "" {
		params = "," + params
	}
	return t.address + "/rpc", fmt.Sprintf(`{"id":1,"src":"%s/buddy","method":"%s","params":{"id":%s%s}}`, GatewayUser, method, n, params)
}
