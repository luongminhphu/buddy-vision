package spoke

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke/matter"
)

// A spoke is also a sensor of its place: it watches devices and reads numbers there, and judges them itself, also while
// it is cut off. The hub only hears of changes and gets one figure every few minutes, so many spokes are little work.

// Sensor is one thing to watch.
type Sensor struct {
	ID       int64    `json:"id"`
	Kind     string   `json:"kind"`     // online: the device is there | number: one that it tells | device: a point of a Thing, see gateway.go
	MAC      string   `json:"mac"`      // finds the device again at a new address; may be empty
	Address  string   `json:"address"`  // its IPv4 address when it was chosen, with a port if it is an odd one; device: the Thing
	Path     string   `json:"path"`     // number: where it tells it, over HTTP and as JSON, or see modbus.go
	Field    string   `json:"field"`    // number: which one, see Numbers; device: the Point
	Measures string   `json:"measures"` // device: what the Point does
	Low      *float64 `json:"low"`      // what is outside of these is news; a yes is above a High of one half
	High     *float64 `json:"high"`
}

// Starts says whether getting from one state into another may start a flow. What was silent and is as usual again is no
// news, such as a door that is still shut, except where being there is all that is watched.
func (x Sensor) Starts(was, state string) bool {
	return was != "" && was != state && (was != "silent" || state != "ok" || x.Kind == "online")
}

// Reading is what a sensor said. A silent one has no value.
type Reading struct {
	Sensor int64    `json:"sensor"`
	At     int64    `json:"at"`
	Value  *float64 `json:"value"`
	State  string   `json:"state"`          // ok | low | high | silent
	Late   bool     `json:"late,omitempty"` // the spoke was alone, and did what could be done
}

// Setup is all that the hub wants this place to have. It is kept on the disk, so a restart without internet loses nothing.
type Setup struct {
	Rules   json.RawMessage `json:"rules"`
	Sensors []Sensor        `json:"sensors"`
	Gateway string          `json:"gateway"` // the password of the device gateway, or "" for none
	Matter  *matter.Fabric  `json:"matter,omitempty"`

	// For when it is alone, see alone.go. Without the admin's word there are none of them.
	Zone    int      `json:"zone"` // the hub's, in seconds from UTC. shortcut: a change to summer time while cut off is missed
	Cameras []Camera `json:"cameras"`
	Flows   []Flow   `json:"flows"`
	Gadgets []Gadget `json:"gadgets"`
}

// Rules are those of all that the hub sends that are for this program.
type Rules struct {
	Kinds []string `json:"kinds"` // of events to keep
	Days  int      `json:"days"`
}

const (
	senseEvery  = 30 * time.Second
	reportEvery = 5 * time.Minute
	maxReadings = 20000 // 100 sensors for more than 16 hours
	maxSensors  = 100
	batch       = 500
)

// Station does the watching. Path is where it keeps its setup, or "" to keep nothing.
type Station struct {
	Path     string
	Secret   string                    // what the setup is encrypted with on the disk
	Table    func() map[string]string  // the network cards nearby; ARP when nil
	SetClock func(now time.Time) error // nil where the machine has a clock of its own
	Hub      bool                      // this is the hub itself, which is never cut off from itself
	Helper   func() string             // the password of Zigbee2MQTT on this machine; nil where there is none
	Own      *OwnZigbee                // runs the Zigbee stick of this machine in the place of Zigbee2MQTT; nil where it can not
	// Instant hears at once of a sensor that got into a state that may start a flow. It is called with mu held.
	Instant func(sensor int64, state string, value *float64, at int64)

	mu    sync.Mutex
	list  []*watched
	kept  []Reading // not at the hub yet
	fresh []Reading // those of them that are not on the disk either
	wrote time.Time
	round int
	news  chan struct{}

	rules   Rules
	offset  int
	cameras []Camera
	flows   []Flow
	gadgets []Gadget
	gateway *gateway // nil while it is off
	alone   alone
	finder  finder
}

// Files beside the setup.
const (
	memoryFile   = "memory.json"
	readingsFile = "readings.json" // one on each line
)

type watched struct {
	Sensor
	state   string
	poked   bool
	misses  int
	beyond  int  // how often in a row it was in another state than told
	seen    bool // it has said something since this program started
	told    time.Time
	last    int64 // the time of the last reading
	silence int   // so many misses make it silent
}

func (s *Station) signal() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.news == nil {
		s.news = make(chan struct{}, 1)
	}
	return s.news
}

// Load takes up what was kept. unsure: this machine may have the wrong time, since it was without power.
func (s *Station) Load(unsure bool) {
	dir := filepath.Dir(s.Path)
	s.mu.Lock()
	s.alone.unsure = unsure
	if raw, err := os.ReadFile(filepath.Join(dir, memoryFile)); err == nil {
		var m memory
		if err := json.Unmarshal(raw, &m); err != nil {
			slog.Warn("memory not read", "err", err)
		} else {
			s.alone.memory, s.alone.unsure = m, unsure || m.Unsure
		}
	}
	if raw, err := os.ReadFile(filepath.Join(dir, readingsFile)); err == nil {
		for line := range bytes.Lines(raw) {
			var r Reading
			if json.Unmarshal(line, &r) == nil { // the last one may be cut off
				s.kept = append(s.kept, r)
			}
		}
	}
	s.mu.Unlock()
	s.loadFinder()
	raw, err := os.ReadFile(s.Path)
	if err == nil {
		if raw, err = s.unseal(raw); err == nil {
			err = s.take(raw) // after the memory, which it compares with
		}
	}
	if err != nil && !os.IsNotExist(err) {
		slog.Warn("setup not read", "err", err)
	}
}

// Set is the hub's word on what this place has from now on.
func (s *Station) Set(raw json.RawMessage) error {
	if err := s.take(raw); err != nil {
		return err
	}
	s.arrived("", time.Now())
	if s.Path == "" {
		return nil
	}
	return replaceFile(s.Path, s.seal(raw))
}

// Forget is for a spoke that the hub no longer knows: it must not keep the passwords of the cameras.
func (s *Station) Forget() {
	if err := s.Set(json.RawMessage("{}")); err != nil {
		slog.Error("setup not forgotten", "err", err)
	}
	s.SetFinder(Call{}, nil)
}

const sealed = "BV1\n"

func (s *Station) cipher() cipher.AEAD {
	key := sha256.Sum256([]byte("buddy-spoke setup\n" + s.Secret))
	block, _ := aes.NewCipher(key[:])
	aead, _ := cipher.NewGCM(block)
	return aead
}

func (s *Station) seal(raw []byte) []byte {
	nonce := make([]byte, 12)
	rand.Read(nonce)
	return append([]byte(sealed), s.cipher().Seal(nonce, nonce, raw, nil)...)
}

func (s *Station) unseal(raw []byte) ([]byte, error) {
	rest, ok := bytes.CutPrefix(raw, []byte(sealed))
	if !ok { // from before 1.29
		return raw, nil
	}
	if len(rest) < 12 {
		return nil, errors.New("damaged")
	}
	return s.cipher().Open(nil, rest[:12], rest[12:], nil)
}

func (s *Station) take(raw json.RawMessage) error {
	var next Setup
	if err := json.Unmarshal(raw, &next); err != nil {
		return err
	}
	var rules Rules
	if len(next.Rules) > 0 {
		if err := json.Unmarshal(next.Rules, &rules); err != nil {
			return err
		}
	}
	if len(next.Sensors) > maxSensors {
		return errors.New("too many sensors")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list := make([]*watched, 0, len(next.Sensors))
	for _, x := range next.Sensors {
		w := &watched{Sensor: x, silence: 3}
		if x.Kind != "number" {
			w.silence = 6 // a sleeping phone or printer may miss a few
		}
		if i := slices.IndexFunc(s.list, func(old *watched) bool { return same(old.Sensor, x) }); i >= 0 {
			w = s.list[i]
		}
		list = append(list, w)
	}
	s.list, s.rules, s.offset, s.cameras, s.flows, s.gadgets = list, rules, next.Zone, next.Cameras, next.Flows, next.Gadgets
	s.door(next.Gateway, next.Matter)
	s.adopt(next.Gadgets)
	return nil
}

func same(a, b Sensor) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// Run watches until the context ends, whether there is a connection or not.
func (s *Station) Run(ctx context.Context) {
	for {
		s.Look(ctx, time.Now())
		select {
		case <-time.After(senseEvery):
		case <-ctx.Done():
			return
		}
	}
}

func (s *Station) cards() map[string]string {
	if s.Table != nil {
		return s.Table()
	}
	return ARP()
}

// Look asks every sensor once.
func (s *Station) Look(ctx context.Context, now time.Time) {
	s.mu.Lock()
	list := slices.Clone(s.list)
	s.round++
	round := s.round
	s.mu.Unlock()
	if len(list) == 0 {
		return
	}
	cards, lost := s.cards(), false
	type answer struct {
		value *float64
		there bool
		asked bool
	}
	answers := make([]answer, len(list))
	var wg Group
	slots := make(chan struct{}, 8)
	entrance := s.entrance()
	for i, w := range list {
		if w.Kind == "device" {
			v, there, known := entrance.lastWord(w.Sensor, now)
			answers[i] = answer{v, there, known}
			continue
		}
		at, known := whereIs(cards, w.Sensor)
		lost = lost || !known
		if w.Kind == "online" {
			// The table tells about the packet of the last round: Linux needs seconds to give up on a device.
			answers[i] = answer{there: known, asked: w.poked}
			poke(at)
			w.poked = true // only this function reads it, and it runs once at a time
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			v, err := number(ctx, at, w.Path, w.Field)
			answers[i] = answer{&v, err == nil, true}
			if err != nil {
				answers[i].value = nil
			}
		})
	}
	wg.Wait()
	if lost && round%10 == 1 { // it may have got a new address
		Wake()
	}
	if ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	news := false
	for i, w := range list {
		if x := answers[i]; x.asked && slices.Contains(s.list, w) {
			news = s.note(ctx, w, x.value, x.there, now) || news
		}
	}
	if !s.alone.linked && now.Sub(s.wrote) >= reportEvery {
		s.write(now)
	}
	if over := len(s.kept) - maxReadings; over > 0 {
		s.kept = slices.Delete(s.kept, 0, over+maxReadings/10) // some more, so that this is rare
		if s.fresh = slices.Clone(s.kept); s.Path != "" {
			os.Remove(filepath.Join(filepath.Dir(s.Path), readingsFile))
		}
	}
	s.mu.Unlock()
	if news {
		s.nudge()
	}
}

func (s *Station) nudge() {
	select {
	case s.signal() <- struct{}{}:
	default:
	}
}

// note judges one answer, keeps it for the hub if that should hear of it, and starts what hangs on it while this spoke is
// alone. The caller holds mu.
func (s *Station) note(ctx context.Context, w *watched, value *float64, there bool, now time.Time) (news bool) {
	was := w.state
	if !there {
		value = nil
	}
	if !w.judge(value, there, now) {
		return false
	}
	cut := s.cut(now)
	// The first after a start may be what the database holds already: only the ordinary way can tell, so not Instant.
	first := was == "" || there && !w.seen
	w.seen = w.seen || there
	r := Reading{w.ID, max(now.Unix(), w.last+1), value, w.state, cut} // two in one second are two all the same
	if r.At > now.Unix()+5 {                                           // the clock was set back
		r.At = now.Unix()
	}
	w.last = r.At
	s.kept, s.fresh = append(s.kept, r), append(s.fresh, r)
	if w.state != was {
		if !s.alone.linked {
			s.write(now)
		}
		if w.Starts(was, w.state) {
			if cut {
				s.sensed(ctx, w.ID, w.state, now)
			} else if s.Instant != nil && !first {
				s.Instant(w.ID, w.state, value, r.At)
			}
		}
	}
	return true
}

// write puts the readings on the disk, together, because memory cards wear out. The caller holds mu.
func (s *Station) write(now time.Time) {
	if s.Path == "" || len(s.fresh) == 0 {
		return
	}
	s.wrote = now
	var raw []byte
	for _, r := range s.fresh {
		line, _ := json.Marshal(r)
		raw = append(append(raw, line...), '\n')
	}
	f, err := os.OpenFile(filepath.Join(filepath.Dir(s.Path), readingsFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = f.Write(raw)
		err = errors.Join(err, f.Sync(), f.Close())
	}
	if err != nil {
		slog.Error("readings not kept", "err", err)
		return
	}
	s.fresh = nil
}

// judge notes one answer and says whether the hub should hear of it. One odd answer is no news.
func (w *watched) judge(value *float64, there bool, now time.Time) (tell bool) {
	was, next := w.state, "ok"
	switch {
	case !there:
		if w.misses++; w.misses < w.silence {
			return false
		}
		next = "silent"
	case value != nil && w.Low != nil && *value < *w.Low:
		next = "low"
	case value != nil && w.High != nil && *value > *w.High:
		next = "high"
	}
	if there {
		w.misses = 0
	}
	if next == was {
		w.beyond = 0
	} else if w.beyond++; w.beyond >= 2 || YesNo(w.Measures) || was == "" || next == "silent" || was == "silent" {
		w.state, w.beyond = next, 0
	}
	if w.state == was && now.Sub(w.told) < reportEvery {
		return false
	}
	w.told = now
	return true
}

// Send gives the hub what was kept, and goes on until the connection ends. It fits Connected.
func (s *Station) Send(ctx context.Context, tell func(ctx context.Context, do string, data any) (json.RawMessage, error)) {
	for {
		s.mu.Lock()
		some := slices.Clone(s.kept[:min(len(s.kept), batch)])
		s.mu.Unlock()
		wait := time.Minute
		if len(some) > 0 {
			if _, err := tell(ctx, "readings", some); err == nil {
				s.mu.Lock()
				s.kept = slices.DeleteFunc(s.kept, func(r Reading) bool {
					return slices.ContainsFunc(some, func(x Reading) bool { return x.Sensor == r.Sensor && x.At == r.At })
				})
				if len(s.kept) == 0 {
					if s.fresh = nil; s.Path != "" {
						os.Remove(filepath.Join(filepath.Dir(s.Path), readingsFile))
					}
				}
				s.mu.Unlock()
				continue
			} else if ctx.Err() == nil {
				slog.Info("readings not sent", "err", err)
			}
		}
		select {
		case <-s.signal():
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
	}
}

/* ---------- asking a device ---------- */

// whereIs finds the device by its network card, or else at its old address. A port stays as it is.
func whereIs(cards map[string]string, x Sensor) (address string, known bool) {
	old, port, _ := strings.Cut(x.Address, ":")
	if port != "" {
		port = ":" + port
	}
	if x.MAC == "" || cards[old] == x.MAC {
		return x.Address, cards[old] != ""
	}
	for ip, mac := range cards {
		if mac == x.MAC {
			return ip + port, true
		}
	}
	return x.Address, false
}

// poke sends one tiny packet, for which this machine must find out whether the device is there.
func poke(address string) {
	host, _, _ := strings.Cut(address, ":")
	ip, err := netip.ParseAddr(host)
	if err != nil || !near(ip) {
		return
	}
	if conn, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, 9))); err == nil {
		conn.Write([]byte{0})
		conn.Close()
	}
}

// Number is one that a device tells. Field is the way to it in the JSON, such as temperature:0/tC.
type Number struct {
	Path  string  `json:"path"`
	Field string  `json:"field"`
	Value float64 `json:"value"`

	Measures string `json:"measures,omitempty"` // where the device's kind is known
	Unit     string `json:"unit,omitempty"`
}

// Where Shelly, Tasmota and older Shelly devices tell what they measure, without being set up for it.
var usualPaths = []string{"/rpc/Shelly.GetStatus", "/cm?cmnd=Status%2010", "/status"}

const maxNumbers = 200

// Numbers lists what a device tells, at the given path or at the usual ones.
func Numbers(ctx context.Context, address, path string) ([]Number, error) {
	if unit, ok := strings.CutPrefix(path, modbusPrefix); ok {
		return modbusNumbers(ctx, address, unit)
	}
	paths := usualPaths
	if path != "" {
		paths = []string{path}
	}
	var last error
	for _, p := range paths {
		found, err := numbers(ctx, address, p)
		if len(found) > 0 {
			return found[:min(len(found), maxNumbers)], nil
		}
		last = err
	}
	if last == nil {
		last = errors.New("no numbers there")
	}
	return nil, last
}

func number(ctx context.Context, address, path, field string) (float64, error) {
	if unit, ok := strings.CutPrefix(path, modbusPrefix); ok {
		return modbusNumber(ctx, address, unit, field)
	}
	found, err := numbers(ctx, address, path)
	if err != nil {
		return 0, err
	}
	for _, n := range found {
		if n.Field == field {
			return n.Value, nil
		}
	}
	return 0, errors.New("the device no longer tells this number")
}

// Only devices on this network are asked, and none can send the question elsewhere.
func nearby(limit time.Duration, idle int) *http.Client {
	return &http.Client{Timeout: limit, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DisableKeepAlives: idle == 0, MaxIdleConnsPerHost: idle, IdleConnTimeout: 30 * time.Second,
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // cameras ship self-signed certificates; there is no CA to check them against
			DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
				to, err := netip.ParseAddrPort(address)
				if err != nil || !near(to.Addr()) {
					return nil, errors.New("not on this network")
				}
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp4", address)
			}}}
}

var devices, cameras = nearby(8*time.Second, 0), nearby(15*time.Second, 2)

func numbers(ctx context.Context, address, path string) ([]Number, error) {
	u, err := url.Parse("http://" + address + path)
	if err != nil || !strings.HasPrefix(path, "/") || u.Host != address {
		return nil, errors.New("bad address")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := devices.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	var all any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&all); err != nil {
		return nil, err
	}
	list := flatten(nil, path, "", all)
	slices.SortFunc(list, func(a, b Number) int { return strings.Compare(a.Field, b.Field) })
	return list, nil
}

// flatten finds the numbers in JSON. Yes and no count as 1 and 0: a door contact is a number too.
func flatten(list []Number, path, field string, v any) []Number {
	add := func(key string, v any) {
		if field != "" {
			key = field + "/" + key
		}
		list = flatten(list, path, key, v)
	}
	switch v := v.(type) {
	case float64:
		if !math.IsInf(v, 0) && len(field) <= 200 {
			list = append(list, Number{Path: path, Field: field, Value: v})
		}
	case bool:
		n := Number{Path: path, Field: field}
		if v {
			n.Value = 1
		}
		list = append(list, n)
	case map[string]any:
		for k, x := range v {
			add(k, x)
		}
	case []any:
		for i, x := range v {
			add(strconv.Itoa(i), x)
		}
	}
	return list
}
