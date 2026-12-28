package spoke

import (
	"bytes"
	"context"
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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A spoke is also a sensor of its place: it watches devices and reads numbers there, and judges them itself, also while
// it is cut off. The hub only hears of changes and gets one figure every few minutes, so many spokes are little work.

// Sensor is one thing to watch.
type Sensor struct {
	ID      int64    `json:"id"`
	Kind    string   `json:"kind"`    // online: the device is there | number: one that it tells
	MAC     string   `json:"mac"`     // finds the device again at a new address; may be empty
	Address string   `json:"address"` // its IPv4 address when it was chosen, with a port if it is an odd one
	Path    string   `json:"path"`    // number: where it tells it, over HTTP and as JSON
	Field   string   `json:"field"`   // number: which one, see Numbers
	Low     *float64 `json:"low"`     // number: what is outside of these is news
	High    *float64 `json:"high"`
}

// Reading is what a sensor said. A silent one has no value.
type Reading struct {
	Sensor int64    `json:"sensor"`
	At     int64    `json:"at"`
	Value  *float64 `json:"value"`
	State  string   `json:"state"` // ok | low | high | silent
}

// Setup is all that the hub wants this place to have. It is kept on the disk, so a restart without internet loses nothing.
type Setup struct {
	Rules   json.RawMessage `json:"rules"` // only kept so far: this program doesn't follow them yet
	Sensors []Sensor        `json:"sensors"`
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
	Path  string
	Table func() map[string]string // the network cards nearby; ARP when nil

	mu    sync.Mutex
	list  []*watched
	kept  []Reading // not at the hub yet. shortcut: in memory, so a power cut while cut off loses them; use files if that matters
	round int
	news  chan struct{}
}

type watched struct {
	Sensor
	state   string
	poked   bool
	misses  int
	beyond  int // how often in a row it was in another state than told
	told    time.Time
	silence int // so many misses make it silent
}

func (s *Station) signal() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.news == nil {
		s.news = make(chan struct{}, 1)
	}
	return s.news
}

// Load takes up what was kept.
func (s *Station) Load() {
	raw, err := os.ReadFile(s.Path)
	if err == nil {
		err = s.take(raw)
	}
	if err != nil && !os.IsNotExist(err) {
		slog.Warn("setup not read", "err", err)
	}
}

// Set is the hub's word on what this place has from now on.
func (s *Station) Set(raw json.RawMessage) error {
	if err := s.take(raw); err != nil || s.Path == "" {
		return err
	}
	if err := os.WriteFile(s.Path+".new", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(s.Path+".new", s.Path)
}

func (s *Station) take(raw json.RawMessage) error {
	var next Setup
	if err := json.Unmarshal(raw, &next); err != nil {
		return err
	}
	if len(next.Sensors) > maxSensors {
		return errors.New("too many sensors")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list := make([]*watched, 0, len(next.Sensors))
	for _, x := range next.Sensors {
		w := &watched{Sensor: x, silence: 3}
		if x.Kind == "online" {
			w.silence = 6 // a sleeping phone or printer may miss a few
		}
		if i := slices.IndexFunc(s.list, func(old *watched) bool { return same(old.Sensor, x) }); i >= 0 {
			w = s.list[i]
		}
		list = append(list, w)
	}
	s.list = list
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

// Look asks every sensor once.
func (s *Station) Look(ctx context.Context, now time.Time) {
	table := ARP
	if s.Table != nil {
		table = s.Table
	}
	s.mu.Lock()
	list := slices.Clone(s.list)
	s.round++
	round := s.round
	s.mu.Unlock()
	if len(list) == 0 {
		return
	}
	cards, lost := table(), false
	type answer struct {
		value *float64
		there bool
		asked bool
	}
	answers := make([]answer, len(list))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for i, w := range list {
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
		if x := answers[i]; x.asked && slices.Contains(s.list, w) && w.judge(x.value, x.there, now) {
			s.kept = append(s.kept, Reading{w.ID, now.Unix(), x.value, w.state})
			news = true
		}
	}
	if over := len(s.kept) - maxReadings; over > 0 {
		s.kept = slices.Delete(s.kept, 0, over)
	}
	s.mu.Unlock()
	if news {
		select {
		case s.signal() <- struct{}{}:
		default:
		}
	}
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
	} else if w.beyond++; w.beyond >= 2 || was == "" || next == "silent" || was == "silent" {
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
}

// Where Shelly, Tasmota and older Shelly devices tell what they measure, without being set up for it.
var usualPaths = []string{"/rpc/Shelly.GetStatus", "/cm?cmnd=Status%2010", "/status"}

const maxNumbers = 200

// Numbers lists what a device tells, at the given path or at the usual ones.
func Numbers(ctx context.Context, address, path string) ([]Number, error) {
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
var devices = &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
		to, err := netip.ParseAddrPort(address)
		if err != nil || !near(to.Addr()) {
			return nil, errors.New("not on this network")
		}
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp4", address)
	}}}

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
			list = append(list, Number{path, field, v})
		}
	case bool:
		n := Number{path, field, 0}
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
