package spoke

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"math"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/packets"
	"golang.org/x/text/unicode/norm"

	"github.com/luongminhphu/buddy-vision/server/spoke/matter"
)

// The gateway is where the smart devices of a place meet: they connect to it over MQTT, inside their own network. Each
// make speaks in its own way, see dialects.go. Here they all become the same: a Thing with Points, named after Matter.
// NATS has an MQTT part too, but it refuses topics with a space, and people do call a sensor "Front door".

// Point is one thing that a device measures or does.
type Point struct {
	ID       string   `json:"id"`       // its name on the device
	Measures string   `json:"measures"` // one of those below
	Unit     string   `json:"unit"`
	Value    *float64 `json:"value"` // nil until it said one; of a yes or no 1 is what people want to hear of
	Switch   bool     `json:"switch"`
	// A level or a position that can be set, 0 to 100. Only a curtain's position: not that of a gate, a window or a door.
	Set  bool   `json:"set,omitempty"`
	Ask  bool   `json:"ask,omitempty"`  // of a position: a curtain only if whoever adds it says so
	Of   string `json:"of,omitempty"`   // of a level: the switch of the same light
	Stop bool   `json:"stop,omitempty"` // of a position: it can be stopped on the way

	stopKey string          // the property that Zigbee2MQTT takes a stop in
	max     float64         // of a level as the device counts it, 0 for percent
	moving  bool            // it says that it is on its way
	on, off json.RawMessage // how the device says and wants them, where it chooses its own words
	raw     string          // its name at our own Zigbee driver
}

// What a point can measure. The first ones are a yes or no, see YesNo.
const (
	OnOff       = "onOff"
	Contact     = "contact" // yes: open
	Occupancy   = "occupancy"
	Leak        = "leak"
	Smoke       = "smoke"
	Gas         = "gas" // carbon monoxide too
	Vibration   = "vibration"
	Temperature = "temperature"
	Humidity    = "humidity"
	Pressure    = "pressure"
	Illuminance = "illuminance"
	CO2         = "co2"
	PM25        = "pm25"
	Power       = "power"
	Energy      = "energy"
	Battery     = "battery"
	Level       = "level"    // of a dimmer, in %
	Position    = "position" // of a cover: how far it is open, in %
	Voltage     = "voltage"
	Current     = "current"
)

var (
	yesNo    = []string{OnOff, Contact, Occupancy, Leak, Smoke, Gas, Vibration}
	Measures = append(slices.Clone(yesNo), Temperature, Humidity, Pressure, Illuminance, CO2, PM25, Power, Energy, Battery, Level, Position, Voltage, Current)
)

// Order is what a device is asked to do.
type Order struct {
	Thing string `json:"thing"`
	Point string `json:"point"`          // a switch, or the position of a curtain
	On    bool   `json:"on"`             // of a switch
	Sure  bool   `json:"sure,omitempty"` // somebody said that it is a curtain, see Point.Ask
	// 0 to 100: how bright the light of that switch shall be, or how far that curtain open.
	Value *float64 `json:"value,omitempty"`
	Stop  bool     `json:"stop,omitempty"` // of a curtain that moves
}

var (
	// ErrNoLevel: the lamp was on already, so it is left on whatever became of its brightness.
	ErrNoLevel = errors.New("the lamp did not answer the brightness")
	// ErrNotCurtain: what was added as a curtain is no longer taken for one.
	ErrNotCurtain = errors.New("this is no longer known to be a curtain")
)

// Dimmer is the level that belongs to a switch and can be set, or nil.
func (t *Thing) Dimmer(point string) *Point {
	if i := slices.IndexFunc(t.Points, func(p Point) bool { return p.Measures == Level && p.Set && p.Of == point }); i >= 0 {
		return &t.Points[i]
	}
	return nil
}

// Whether a covering is a curtain.
const (
	coverShown = iota // a garage, a gate, a door, a window, an awning: never moved from here
	coverAsk          // it doesn't say: whoever adds it has to
	coverSure
)

var (
	neverCurtains  = regexp.MustCompile(`gara|(^|[^a-z])gates?([^a-z]|$)|cổng|cửa cuốn|awning|mái che|mái hiên|opener|pusher|skylight`)
	curtainPhrases = regexp.MustCompile(`(rèm|mành)( che)? cửa( sổ)?|window[ _-]?(covering|curtain|blind|shade)s?`)
	openings       = regexp.MustCompile(`(^|[^a-z])(front|back|side)?(door|window)|cửa`)
	curtains       = regexp.MustCompile(`curtain|blind|shade|rèm|mành`)
	// motors that are sold for shutters and garage doors as much as for curtains, whatever people call them
	anyMotors = regexp.MustCompile(`roller shutter|tubular motor`)
)

// saidOfIt reads a name or a description. never: it names something that no type and nobody's word makes a curtain.
func saidOfIt(text string) (verdict int, never bool) {
	text = strings.ToLower(norm.NFC.String(text)) // accents may come as characters of their own
	if neverCurtains.MatchString(text) {
		return coverShown, true
	}
	text = curtainPhrases.ReplaceAllString(text, " curtain ")
	switch {
	case openings.MatchString(text):
		return coverShown, false
	case curtains.MatchString(text):
		return coverSure, false
	}
	return coverAsk, false
}

// covering judges by the Matter or Zigbee type (-1: none), by what the make says of the device and by the name that
// people gave it. When in doubt it is no curtain: a garage door must never pass for one.
func covering(kind int, about, name string) int {
	its, never := saidOfIt(about)
	theirs, neverToo := saidOfIt(name)
	other := false
	switch kind {
	case 0, 1, 2, 3, 4, 8: // roller shade, drapery, lifting blind
		its = coverSure
	case -1, 255:
	default: // awnings, shutters, screens
		other = true
	}
	switch {
	case never || neverToo || other:
		return coverShown
	case anyMotors.MatchString(strings.ToLower(about)):
		return coverAsk
	case its == coverShown:
		return coverShown
	case its == coverSure && theirs == coverShown: // a blind may well be named after its window
		return coverAsk
	case its == coverSure:
		return coverSure
	}
	return theirs
}

// judge sets what may be done with a position that can be set.
func (p *Point) judge(verdict int, canStop bool) {
	p.Set, p.Ask = verdict == coverSure, verdict == coverAsk
	p.Stop = canStop && verdict != coverShown
}

// YesNo says whether something is measured that is either so or not.
func YesNo(measures string) bool { return slices.Contains(yesNo, measures) }

// Thing is one device, whatever its make.
type Thing struct {
	ID     string  `json:"id"` // stays the same when somebody renames it
	Name   string  `json:"name"`
	Model  string  `json:"model"`
	Online bool    `json:"online"`
	Heard  int64   `json:"heard"`
	Points []Point `json:"points"`
	Paired bool    `json:"paired"` // here, over Matter or with the Zigbee stick of this machine, so it can be removed here too

	address string // where the dialect sends orders
	own     bool   // of our own Zigbee driver, which needs no broker
	node    uint64 // of Matter, which needs no broker; 0 for all others
}

func (t *Thing) point(id string) *Point {
	if i := slices.IndexFunc(t.Points, func(p Point) bool { return p.ID == id }); i >= 0 {
		return &t.Points[i]
	}
	return nil
}

// GatewayState is what the gateway of a place has to tell.
type GatewayState struct {
	Listening bool    `json:"listening"`
	Busy      bool    `json:"busy"` // another program has the port
	Address   string  `json:"address"`
	Things    []Thing `json:"things"`
}

const (
	GatewayUser = "buddy"
	maxThings   = 300
	maxPoints   = 60
	maxClients  = 256
	maxMessage  = 8 << 20        // Zigbee2MQTT tells about all its devices at once
	quietFor    = 25 * time.Hour // a door that nobody opens; the same as in Zigbee2MQTT
	orderWait   = 6 * time.Second
)

// GatewayPort is the usual one of MQTT.
var GatewayPort uint16 = 1883

type gateway struct {
	password string
	helper   func() string // of Zigbee2MQTT on this machine, see zigbee.go; "" for none
	ctx      context.Context
	stop     context.CancelFunc
	left     chan struct{}      // closed when it is gone
	news     func(thing string) // something was measured; called without mu

	mu       sync.Mutex
	broker   *mqtt.Server // nil while it doesn't listen
	busy     bool
	since    time.Time
	things   map[string]*Thing
	dialects []dialect
	zigbee   zigbeeHelper
	matter   *matterHome
	own      *OwnZigbee // nil where Zigbee2MQTT serves the stick
}

// openGateway starts one, once the one before has let go of the port, and tries again until it can listen.
func openGateway(password string, helper func() string, before *gateway, news func(thing string)) *gateway {
	ctx, stop := context.WithCancel(context.Background())
	g := &gateway{password: password, helper: helper, ctx: ctx, stop: stop, left: make(chan struct{}), news: news, things: map[string]*Thing{}, since: time.Now()}
	g.dialects = allDialects(&g.zigbee)
	if before != nil {
		before.stop()
	}
	go func() {
		defer close(g.left)
		if before != nil {
			<-before.left
		}
		Steady(ctx, g.keep)
	}()
	return g
}

func (g *gateway) keep(ctx context.Context) {
	for ctx.Err() == nil {
		err := g.run(ctx)
		g.mu.Lock()
		g.broker, g.busy = nil, errors.Is(err, syscall.EADDRINUSE)
		g.mu.Unlock()
		if ctx.Err() == nil {
			slog.Warn("the device gateway does not listen", "err", err)
		}
		select {
		case <-time.After(10 * time.Second):
		case <-ctx.Done():
		}
	}
}

// doorman lets in only who has the password.
type doorman struct {
	mqtt.HookBase
	password string
	helper   func() string
}

func (d *doorman) ID() string { return "doorman" }
func (d *doorman) Provides(b byte) bool {
	return b == mqtt.OnConnectAuthenticate || b == mqtt.OnACLCheck
}
func (d *doorman) OnConnectAuthenticate(cl *mqtt.Client, pk packets.Packet) bool {
	want := d.password
	if string(pk.Connect.Username) == HelperUser {
		from, err := netip.ParseAddrPort(cl.Net.Remote)
		if want = ""; err == nil && from.Addr().Unmap().IsLoopback() && d.helper != nil {
			want = d.helper()
		}
	} else if string(pk.Connect.Username) != GatewayUser {
		return false
	}
	return want != "" && subtle.ConstantTimeCompare(pk.Connect.Password, []byte(want)) == 1
}

// The helper keeps to its own corner. shortcut: whoever else is let in may say and hear everything here; give each device its
// own password when strangers bring theirs.
func (d *doorman) OnACLCheck(cl *mqtt.Client, topic string, _ bool) bool {
	return string(cl.Properties.Username) != HelperUser || strings.HasPrefix(topic, HelperTopic+"/")
}

func (g *gateway) run(ctx context.Context) error {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{Port: int(GatewayPort)})
	if err != nil {
		return err
	}
	defer listener.Close()
	capabilities := mqtt.NewDefaultServerCapabilities()
	capabilities.MaximumClients, capabilities.MaximumPacketSize = maxClients, maxMessage
	capabilities.MaximumSessionExpiryInterval = 3600
	broker := mqtt.New(&mqtt.Options{InlineClient: true, Capabilities: capabilities, Logger: slog.New(slog.DiscardHandler)})
	defer broker.Close()
	if err := errors.Join(broker.AddHook(&doorman{password: g.password, helper: g.helper}, nil), broker.Serve(),
		broker.Subscribe("#", 1, func(_ *mqtt.Client, _ packets.Subscription, pk packets.Packet) { g.hear(pk.TopicName, pk.Payload) })); err != nil {
		return err
	}
	g.mu.Lock()
	g.broker, g.busy, g.since = broker, false, time.Now()
	g.mu.Unlock()
	open, done := map[net.Conn]bool{}, false
	var mu sync.Mutex
	defer context.AfterFunc(ctx, func() { listener.Close() })()
	defer func() { // nobody stays behind who came in with an old password
		mu.Lock()
		defer mu.Unlock()
		done = true
		for conn := range open {
			conn.Close()
		}
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}
		from := conn.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
		mu.Lock()
		full := done || len(open) >= maxClients
		if !full {
			open[conn] = true
		}
		mu.Unlock()
		if full || !from.IsPrivate() && !from.IsLoopback() { // never from the internet, whatever a router does
			mu.Lock()
			delete(open, conn)
			mu.Unlock()
			conn.Close()
			continue
		}
		go func() {
			defer Caught()
			defer func() {
				mu.Lock()
				defer mu.Unlock()
				delete(open, conn)
				conn.Close()
			}()
			conn.SetReadDeadline(time.Now().Add(10 * time.Second)) // to say who it is; the broker sets its own afterwards
			if err := broker.EstablishConnection("lan", conn); err != nil && !errors.Is(err, io.EOF) {
				slog.Debug("a device left the gateway", "from", from, "err", err)
			}
		}()
	}
}

func (g *gateway) say(topic, payload string) error {
	g.mu.Lock()
	broker := g.broker
	g.mu.Unlock()
	if broker == nil {
		return errors.New("the gateway does not listen")
	}
	return broker.Publish(topic, []byte(payload), false, 0)
}

// hear gives a message to whoever understands it.
func (g *gateway) hear(topic string, payload []byte) {
	b := &book{things: g.things}
	g.mu.Lock()
	for _, d := range g.dialects {
		if d.hear(b, topic, payload) {
			break
		}
	}
	g.mu.Unlock()
	for _, x := range b.answers {
		go func() { // the broker is still busy with this message
			defer Caught()
			g.say(x[0], x[1])
		}()
	}
	for _, id := range slices.Compact(slices.Sorted(slices.Values(b.changed))) {
		g.news(id)
	}
}

func (g *gateway) state() GatewayState {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := GatewayState{Listening: g.broker != nil, Busy: g.busy, Things: []Thing{}}
	for _, t := range slices.SortedFunc(maps.Values(g.things), func(a, b *Thing) int { return strings.Compare(a.Name+a.ID, b.Name+b.ID) }) {
		one := *t
		one.Points = append([]Point{}, t.Points...) // never null
		s.Things = append(s.Things, one)
	}
	return s
}

// value is the last word of a device. known is false until there was a chance to hear one.
func (g *gateway) value(thing, point string, now time.Time) (value *float64, there, known bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	t := g.things[thing]
	if t == nil || t.point(point) == nil || t.point(point).Value == nil {
		wait := quietFor
		if strings.HasPrefix(thing, "matter/") { // these are called, not waited for
			wait = 5 * time.Minute
		}
		return nil, false, now.Sub(g.since) > wait
	}
	v := *t.point(point).Value
	// our own driver knows by itself who is still there
	return &v, (g.broker != nil || t.node != 0 || t.own) && t.Online && (t.own || now.Unix()-t.Heard < int64(quietFor/time.Second)), true
}

// order switches or sets something and waits until the device says that it did.
func (g *gateway) order(ctx context.Context, o Order) (err error) {
	wasOn := false
	defer func() {
		if err != nil && wasOn { // whatever failed, it was on before and stays on
			err = ErrNoLevel
		}
	}()
	want := number01(o.On)
	topic, payload, raw, measures, switched := "", "", "", "", ""
	var node uint64
	var start *float64
	g.mu.Lock()
	home, own := g.matter, g.own
	if t := g.things[o.Thing]; t != nil && t.Online {
		p := t.point(o.Point)
		switch {
		case p == nil:
		case p.Measures == Position && (p.Set || p.Ask && o.Sure) && (o.Stop && p.Stop || !o.Stop && o.Value != nil):
			if !o.Stop {
				want = min(max(*o.Value, 0), 100)
			}
		case p.Measures == Position: // added as a curtain, and no longer taken for one
			if p.Set || p.Ask && o.Sure { // it is one, but cannot do that
				p = nil
				break
			}
			g.mu.Unlock()
			return ErrNotCurtain
		case o.Stop || !p.Switch: // only a curtain stops
			p = nil
		case o.On && o.Value != nil:
			// a light without a dimmer is simply switched on
			if d := t.Dimmer(p.ID); d != nil {
				wasOn = p.Value != nil && *p.Value == 1
				switched, want, p = p.ID, min(max(*o.Value, 1), 100), d
			}
		}
		if p != nil {
			node, measures, start = t.node, p.Measures, p.Value
			if t.own {
				raw = p.raw
			}
			for _, d := range g.dialects {
				if t.own {
					break
				}
				if topic, payload = d.order(t, p, want, o.Stop); topic != "" {
					break
				}
			}
		}
	}
	g.mu.Unlock()
	switch {
	case raw != "" && own != nil:
		value := want
		if o.Stop {
			value = -1
		}
		// it says "done" only once the device itself has confirmed
		return own.ask(ctx, map[string]any{"do": "set", "id": strings.TrimPrefix(o.Thing, "zigbee/"), "point": raw, "value": value})
	case node != 0 && home != nil && measures != "":
		if err := home.order(ctx, node, o.Point, measures, want, o.Stop); err != nil {
			return err
		}
	case topic != "":
		if err := g.say(topic, payload); err != nil {
			return err
		}
	default:
		return errors.New("the device is not there, or can not do that")
	}
	if o.Stop { // where it stands then is told by its position, whenever it comes
		return nil
	}
	point := o.Point
	if switched != "" {
		g.mu.Lock()
		if t := g.things[o.Thing]; t != nil && t.Dimmer(switched) != nil {
			point = t.Dimmer(switched).ID
		}
		g.mu.Unlock()
	}
	sent := time.Now()
	for end := sent.Add(orderWait); time.Now().Before(end); {
		if g.did(o.Thing, point, switched, want, start, wasOn, sent) {
			return nil
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return errors.New("the device did not say that it did it")
}

// did says whether the device has told what was asked of it. switched is the switch of a light that was dimmed.
func (g *gateway) did(thing, point, switched string, want float64, start *float64, wasOn bool, sent time.Time) bool {
	v, there, _ := g.value(thing, point, time.Now())
	g.mu.Lock()
	defer g.mu.Unlock()
	t := g.things[thing]
	if t == nil || t.point(point) == nil {
		return false
	}
	switch p := t.point(point); p.Measures {
	case Level: // devices count it in other steps, so it need not come back to the percent
		on := t.point(switched)
		if !there || on != nil && on.Value != nil && *on.Value != 1 {
			return false
		}
		if v != nil && math.Abs(*v-want) <= 2 {
			return true
		}
		// a lamp may stop short of what was asked: one that came on has done it, one that was on has to have moved
		if time.Since(sent) <= time.Second {
			return false
		}
		if wasOn {
			return v != nil && (start == nil || *v != *start)
		}
		return on != nil && on.Value != nil
	case Position: // a curtain takes its time: that it is on its way is enough
		return p.moving || there && v != nil && (math.Abs(*v-want) <= 2 || start != nil && (want-*start)*(*v-*start) > 0)
	default:
		return there && v != nil && *v == want
	}
}

/* ---------- what the dialects write in ---------- */

type book struct {
	things  map[string]*Thing
	changed []string
	answers [][2]string // topic and payload
	own     bool        // written by our own driver
}

// get is the device with that id, or nil. Those of our own driver are only its to write.
func (b *book) get(id string) *Thing {
	if t := b.things[id]; t != nil && (b.own || !t.own) {
		return t
	}
	return nil
}

// thing returns the device with that id, a new one if need be. nil: there are too many, or it is not ours to write.
func (b *book) thing(id, name, model, address string) *Thing {
	t := b.things[id]
	if t != nil && t.own && !b.own {
		return nil
	}
	if t == nil {
		if len(b.things) >= maxThings || len(id) > 200 {
			return nil
		}
		t = &Thing{ID: id, Name: id, Online: true}
		b.things[id] = t
	}
	if name != "" {
		t.Name = cut(name)
	}
	if model != "" {
		t.Model = cut(model)
	}
	t.address = address
	return t
}

func cut(text string) string { return string([]rune(text)[:min(len([]rune(text)), 60)]) }

// has notes that the device can do that, and keeps the value it had.
func (t *Thing) has(p Point) *Point {
	if old := t.point(p.ID); old != nil {
		p.Value = old.Value
		*old = p
		return old
	}
	if len(t.Points) >= maxPoints || len(p.ID) > 200 {
		return nil
	}
	t.Points = append(t.Points, p)
	return &t.Points[len(t.Points)-1]
}

func (b *book) tell(t *Thing, p *Point, value float64) {
	if p == nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return
	}
	p.Value = &value
	b.changed = append(b.changed, t.ID)
}

func (b *book) heard(t *Thing) { t.Heard = time.Now().Unix() }

// online notes that a device came or went. One with a battery goes to sleep and is still there.
func (b *book) online(t *Thing, yes bool) {
	if !yes && slices.ContainsFunc(t.Points, func(p Point) bool { return p.Measures == Battery }) {
		return
	}
	t.Online = yes
	if yes {
		b.heard(t)
	}
}

/* ---------- the station's side ---------- */

// door opens, closes or changes the gateway. The caller holds mu.
func (s *Station) door(password string, fabric *matter.Fabric) {
	if s.gateway != nil && s.gateway.password == password {
	} else if password != "" {
		s.gateway = openGateway(password, s.Helper, s.gateway, func(thing string) { s.arrived(thing, time.Now()) })
	} else if s.gateway != nil {
		s.gateway.stop()
		s.gateway = nil
	}
	if s.gateway != nil {
		s.gateway.mu.Lock()
		s.gateway.own = s.Own
		s.gateway.mu.Unlock()
		s.gateway.know(fabric)
	}
}

func (s *Station) entrance() *gateway {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gateway
}

// OwnThing says whether our own driver has that device.
func (s *Station) OwnThing(id string) bool {
	g := s.entrance()
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	t := g.things[id]
	return t != nil && t.own
}

// Gateway tells what is connected.
func (s *Station) Gateway() GatewayState {
	g := s.entrance()
	if g == nil {
		return GatewayState{Things: []Thing{}}
	}
	state := g.state()
	state.Address = ownAddress(netip.Addr{})
	return state
}

// Order switches a device of the gateway.
func (s *Station) Order(ctx context.Context, o Order) error {
	g := s.entrance()
	if g == nil {
		return errors.New("the gateway is off")
	}
	return g.order(ctx, o)
}

// ownAddress is this machine's own on the network that leads to the other one, or on the one that leads everywhere.
func ownAddress(to netip.Addr) string {
	if !to.IsValid() {
		to = netip.AddrFrom4([4]byte{192, 0, 2, 1}) // nothing is sent there
	}
	conn, err := net.Dial("udp4", netip.AddrPortFrom(to, 9).String())
	if err != nil {
		if list := Networks(); len(list) > 0 { // no way out, but there may be a network
			return list[0].Addr().String()
		}
		return ""
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String()
}

// arrived judges at once what a device just said: nobody waits half a minute for an open door. Without a name it is about
// all that was said before, for sensors that were just added.
func (s *Station) arrived(thing string, now time.Time) {
	s.mu.Lock()
	news := false
	for _, w := range s.list {
		if w.Kind == "device" && (thing == "" && w.state == "" || w.Address == thing && YesNo(w.Measures)) {
			if v, there, known := s.gateway.lastWord(w.Sensor, now); known && (there || thing != "") {
				news = s.note(context.Background(), w, v, there, now) || news
			}
		}
	}
	s.mu.Unlock()
	if news {
		s.nudge()
	}
}

func (g *gateway) lastWord(x Sensor, now time.Time) (value *float64, there, known bool) {
	if g == nil { // switched off, and with it all that hangs on it
		return nil, false, true
	}
	return g.value(x.Address, x.Field, now)
}
