package spoke

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/luongminhphu/buddy-vision/server/onvif"
)

// While the hub is out of reach the spoke does its work for this home: it listens to the cameras, keeps what they see, and
// switches lights and sirens by the flows that need nothing but this home. The hub gets all of it afterwards. With the
// hub there it only looks on: two of them at work would switch everything twice.

// Camera is one that the spoke listens to while it is alone. It has the account on the camera, so an admin allows it first.
type Camera struct {
	ID       string `json:"id"`
	URL      string `json:"url"` // of its device service, as this network knows it
	MAC      string `json:"mac"` // finds it again at a new address; may be empty
	Username string `json:"username"`
	Password string `json:"password"`
	People   bool   `json:"people"` // the household has the app find people there, see finder.go
}

// Flow is one of Tự động hoá, or a reminder that switches something on, as far as it is about this home.
type Flow struct {
	ID       int64    `json:"id"`      // negative for a reminder
	Cameras  []string `json:"cameras"` // when one of these sees
	Sees     []string `json:"sees"`    // one of these; or
	Sensors  []int64  `json:"sensors"` // when one of these
	Becomes  string   `json:"becomes"` // gets into this state, see Reading; or, without any of them,
	At       string   `json:"at"`      // at this time
	Days     []int    `json:"days"`    // of these days, 0 is Sunday, empty for every day
	Hours    []Hours  `json:"hours"`   // and only in all of these
	Rest     int64    `json:"rest"`    // seconds between two runs
	Skips    []Span   `json:"skips"`   // when it is left out
	Switches []Switch `json:"switches"`
}

type Span struct {
	From  int64 `json:"from"`
	Until int64 `json:"until"`
}

type Switch struct {
	Gadget  int64 `json:"gadget"`
	Seconds int64 `json:"seconds"`
	Level   *int  `json:"level,omitempty"` // of a dimmed light, or how far a curtain opens
}

// Gadget is a light or a siren on a camera or at the gateway, and how the hub left it.
type Gadget struct {
	ID     int64  `json:"id"`
	Camera string `json:"camera"`
	Device string `json:"device"` // the Thing, when it isn't on a camera
	Option string `json:"option"` // relay/<token>, ptz/aux or device/aux; the Point of a Thing
	On     string `json:"on"`
	Off    string `json:"off"`
	IsOn   bool   `json:"isOn"`
	OffAt  int64  `json:"offAt"` // 0: stays as it is
	At     int64  `json:"at"`    // when the hub switched it
	// A curtain is moved, never switched off after a while.
	Curtain bool `json:"curtain,omitempty"`
	Sure    bool `json:"sure,omitempty"` // see Order
}

// Run is a flow that the spoke ran alone.
type Run struct {
	Flow     int64      `json:"flow"` // negative for a reminder
	Switched []Switched `json:"switched"`
	Failed   bool       `json:"failed"`
}

type Switched struct {
	Gadget int64 `json:"gadget"`
	OffAt  int64 `json:"offAt"`
}

// Hours are a part of the day, and of some days only. They may go over midnight, and the night belongs to the day it began.
type Hours struct {
	From string `json:"from"` // "22:00", or empty for the whole day
	To   string `json:"to"`
	Days []int  `json:"days"`
}

func (h Hours) Hold(at time.Time) bool {
	t := at.Format("15:04")
	switch {
	case h.From == "" || h.From == h.To:
	case h.From < h.To:
		if t < h.From || t >= h.To {
			return false
		}
	case t < h.To:
		at = at.AddDate(0, 0, -1)
	case t < h.From:
		return false
	}
	return OnDay(h.Days, at)
}

func OnDay(days []int, at time.Time) bool {
	return len(days) == 0 || slices.Contains(days, int(at.Weekday()))
}

// Clock is the time "15:04" on the day of now.
func Clock(at string, now time.Time) time.Time {
	t, _ := time.Parse("15:04", at)
	return time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
}

const (
	clockGrace  = 10 * time.Minute // what was due while the power was gone still starts, as at the hub
	sameEvent   = 15 * time.Second // cameras repeat a detection while it lasts
	orderTakes  = 25 * time.Second
	saveEvery   = 10 * time.Minute // memory cards wear out
	boxMaxBytes = 200 << 20
)

// AloneAfter is how long the hub has to be gone: a connection that comes back at once is no reason to begin.
var AloneAfter = 10 * time.Second

// memory is what the spoke must still know after a power cut.
type memory struct {
	Clock  int64            `json:"clock"`  // the last time that was surely past
	Unsure bool             `json:"unsure"` // the clock wasn't set since the last start of the machine
	Linked int64            `json:"linked"` // when the hub was last there
	Ran    map[int64]int64  `json:"ran"`    // flow -> its last run here
	Left   map[int64]left   `json:"left"`   // gadget -> how it was left
	Clocks map[string]int64 `json:"clocks"` // camera -> how many seconds its clock is ahead
}

type left struct {
	At    int64 `json:"at"`
	OffAt int64 `json:"offAt"`
	Mine  bool  `json:"mine"` // switched by this spoke, and the hub hasn't taken it over
}

// alone is the part of a Station that takes over. Everything in it is guarded by the station's mu.
type alone struct {
	linked  bool
	since   time.Time // when the hub went away
	memory  memory
	saved   time.Time
	learned time.Time // the clocks of the cameras
	unsure  bool      // of the clock: this machine has none that runs without power
	running map[Camera]context.CancelFunc
	seen    map[[2]string]time.Time
	locks   map[int64]*sync.Mutex
}

// Serve does what a spoke does while the hub is there, until the connection ends. It fits Connected.
func (s *Station) Serve(ctx context.Context, tell func(ctx context.Context, do string, data any) (json.RawMessage, error)) {
	s.link(true)
	defer s.link(false)
	go Steady(ctx, func(ctx context.Context) {
		for {
			if err := s.box().Send(ctx, tell); err != nil && ctx.Err() == nil {
				slog.Info("events not sent", "err", err)
			}
			select { // what was still on its way to the disk goes a little later
			case <-time.After(20 * time.Second):
			case <-ctx.Done():
				return
			}
		}
	})
	s.Send(ctx, tell)
}

func (s *Station) link(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.alone.linked, s.alone.since = on, time.Now()
	if on {
		s.alone.unsure = false // its certificate was checked, so the clock is right
	}
	s.alone.memory.Linked = time.Now().Unix()
	s.remember()
}

func (s *Station) box() Outbox {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Outbox{Dir: filepath.Join(filepath.Dir(s.Path), "outbox"), Keep: time.Duration(cmp.Or(s.rules.Days, 7)) * 24 * time.Hour, MaxBytes: boxMaxBytes}
}

// LastClock is a time that was surely past, for a machine that woke up without knowing any.
func LastClock(dir string) (time.Time, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, memoryFile))
	var m memory
	if err != nil || json.Unmarshal(raw, &m) != nil || m.Clock == 0 {
		return time.Time{}, false
	}
	return time.Unix(m.Clock, 0), true
}

// remember writes the memory down. The caller holds mu.
func (s *Station) remember() {
	if s.Path == "" {
		return
	}
	m := &s.alone.memory
	if !s.alone.unsure {
		m.Clock = time.Now().Unix()
	}
	m.Unsure, s.alone.saved = s.alone.unsure, time.Now()
	raw, err := json.Marshal(m)
	if err == nil {
		err = replaceFile(filepath.Join(filepath.Dir(s.Path), memoryFile), raw)
	}
	if err != nil {
		slog.Error("not remembered", "err", err)
	}
}

// Alone takes over when the hub is gone, and steps back when it returns.
func (s *Station) Alone(ctx context.Context) {
	s.mu.Lock()
	s.alone.since = time.Now()
	s.mu.Unlock()
	last, wake := time.Now(), time.NewTicker(time.Second)
	defer wake.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake.C:
		}
		now := time.Now()
		jumped := now.Round(0).Sub(last.Round(0)) - now.Sub(last) // the wall clock against the one that only counts
		last = now
		s.step(ctx, now, jumped.Abs() > 5*time.Second)
	}
}

// step is one second of it. jumped: somebody has just set the clock, so it is right now.
func (s *Station) step(ctx context.Context, now time.Time, jumped bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x := &s.alone
	if jumped {
		x.unsure = false
	}
	cut := s.cut(now)
	want := map[Camera]bool{}
	if cut {
		for _, c := range s.cameras {
			want[c] = true
		}
	}
	for c, stop := range x.running {
		if !want[c] || jumped { // they sign in with the time, so they start again when it changes
			stop()
			delete(x.running, c)
		}
	}
	for c := range want {
		if x.running[c] == nil {
			if x.running == nil {
				x.running = map[Camera]context.CancelFunc{}
			}
			here, stop := context.WithCancel(ctx)
			x.running[c] = stop
			go Steady(here, func(ctx context.Context) { s.listen(ctx, c) })
			go Steady(here, func(ctx context.Context) { s.listenMaker(ctx, c) })
		}
	}
	if len(s.cameras) > 0 && x.linked && now.Sub(x.learned) >= saveEvery {
		x.learned, x.memory.Linked = now, now.Unix()
		go s.learnClocks(ctx, slices.Clone(s.cameras))
	}
	if len(s.cameras) > 0 && now.Sub(x.saved) >= saveEvery {
		s.remember()
	}
	if cut && x.unsure && now.Unix()%10 == 0 {
		go s.askClocks(ctx, slices.Clone(s.cameras))
	}
	here := now.In(s.zone())
	for _, f := range s.flows {
		if !cut || f.At == "" || x.unsure {
			continue
		}
		due := Clock(f.At, here)
		if at := due.Unix(); due.After(now) || now.Sub(due) > clockGrace || at <= x.memory.Ran[f.ID] || at < x.memory.Linked-60 || !OnDay(f.Days, due) || !f.fits(due, false) {
			continue
		}
		s.begin(ctx, f, "", now)
	}
	for id, g := range x.memory.Left {
		if g.OffAt != 0 && g.OffAt <= now.Unix() && (g.Mine || cut) {
			go s.switchOff(ctx, id)
		}
	}
}

// cut says whether the hub is really gone. The caller holds mu.
func (s *Station) cut(now time.Time) bool {
	return !s.alone.linked && !s.Hub && now.Sub(s.alone.since) >= AloneAfter
}

// sensed starts the flows that wait for a sensor to get into that state. The caller holds mu.
func (s *Station) sensed(ctx context.Context, sensor int64, state string, now time.Time) {
	for _, f := range s.flows {
		if slices.Contains(f.Sensors, sensor) && f.Becomes == state && f.fits(now.In(s.zone()), s.alone.unsure) {
			s.begin(ctx, f, "", now)
		}
	}
}

func (s *Station) zone() *time.Location { return time.FixedZone("", s.offset) }

// fits says whether the flow may run at this moment. While nobody knows the time, only flows that don't ask for it run.
func (f Flow) fits(at time.Time, unsure bool) bool {
	return (!unsure || len(f.Hours) == 0) &&
		!slices.ContainsFunc(f.Hours, func(h Hours) bool { return !h.Hold(at) }) &&
		!slices.ContainsFunc(f.Skips, func(x Span) bool { return x.From <= at.Unix() && at.Unix() < x.Until })
}

// noticed is told of everything that a camera detects while the hub is away. shot is the picture in which this spoke saw
// it itself, see finder.go; nil when the camera told.
func (s *Station) noticed(ctx context.Context, c Camera, kind string, shot []byte) {
	defer Caught()
	now := time.Now()
	s.mu.Lock()
	x := &s.alone
	if key := [2]string{c.ID, kind}; now.Sub(x.seen[key]) < sameEvent {
		s.mu.Unlock()
		return
	} else if x.seen == nil {
		x.seen = map[[2]string]time.Time{key: now}
	} else {
		x.seen[key] = now
	}
	for _, f := range s.flows {
		if slices.Contains(f.Cameras, c.ID) && slices.Contains(f.Sees, kind) && f.fits(now.In(s.zone()), x.unsure) {
			s.begin(ctx, f, c.ID, now)
		}
	}
	if kind == "motion" || kind == "intrusion" || kind == "line" { // the hub looks after these, see events.go
		s.wantLook(ctx, c, now)
	}
	keep := slices.Contains(s.rules.Kinds, kind)
	s.mu.Unlock()
	if !keep {
		return
	}
	// Written down at once: the power may go while the camera makes its picture.
	box, e := s.box(), Event{Camera: c.ID, Kind: kind, At: now.Unix(), Picture: shot}
	var err error
	if e.Key, err = box.Put(e); err != nil {
		slog.Error("event not kept", "err", err)
		return
	}
	if shot != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	if e.Picture, err = s.picture(ctx, c); err != nil {
		slog.Info("no picture for event", "camera", c.ID, "err", err)
	} else if _, err = box.Put(e); err != nil {
		slog.Error("event not kept", "err", err)
	}
}

// begin runs a flow unless it rests. The caller holds mu.
func (s *Station) begin(ctx context.Context, f Flow, camera string, now time.Time) {
	m := &s.alone.memory
	if f.At == "" && now.Unix()-m.Ran[f.ID] < f.Rest {
		return
	}
	if m.Ran == nil {
		m.Ran = map[int64]int64{}
	}
	m.Ran[f.ID] = now.Unix()
	s.remember()
	go func() {
		defer Caught()
		// Written down before and after: the power may go in between.
		e := Event{Camera: camera, Kind: "run", At: now.Unix(), Run: &Run{Flow: f.ID, Switched: []Switched{}}}
		var err error
		if e.Key, err = s.box().Put(e); err != nil {
			slog.Error("run not kept", "err", err)
		}
		var mu sync.Mutex
		var wg Group
		for _, x := range f.Switches {
			wg.Go(func() {
				offAt, err := s.switchOn(context.WithoutCancel(ctx), x)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					e.Run.Failed = true
				}
				if offAt != 0 {
					e.Run.Switched = append(e.Run.Switched, Switched{x.Gadget, offAt})
				}
			})
		}
		wg.Wait()
		if _, err := s.box().Put(e); err != nil {
			slog.Error("run not kept", "err", err)
		}
	}()
}

/* ---------- lights and sirens ---------- */

func (s *Station) lock(gadget int64) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.alone.locks == nil {
		s.alone.locks = map[int64]*sync.Mutex{}
	}
	if s.alone.locks[gadget] == nil {
		s.alone.locks[gadget] = &sync.Mutex{}
	}
	return s.alone.locks[gadget]
}

func (s *Station) leave(gadget int64, l left) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.alone.memory.Left == nil {
		s.alone.memory.Left = map[int64]left{}
	}
	s.alone.memory.Left[gadget] = l
	s.remember()
}

// find returns a gadget with the camera it hangs on.
func (s *Station) find(gadget int64) (g Gadget, c Camera, l left, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.gadgets, func(g Gadget) bool { return g.ID == gadget })
	if i < 0 {
		return g, c, l, false
	}
	g = s.gadgets[i]
	if g.Device != "" {
		return g, c, s.alone.memory.Left[gadget], true
	}
	j := slices.IndexFunc(s.cameras, func(c Camera) bool { return c.ID == g.Camera })
	if j < 0 {
		return g, c, l, false
	}
	return g, s.cameras[j], s.alone.memory.Left[gadget], true
}

// switchOn saves when to switch it off first, so that a power cut in between leaves no siren on. offAt is 0 when it left
// the gadget as it was.
func (s *Station) switchOn(ctx context.Context, x Switch) (offAt int64, err error) {
	one := s.lock(x.Gadget)
	one.Lock()
	defer one.Unlock()
	g, c, l, ok := s.find(x.Gadget)
	if !ok {
		return 0, errors.New("unknown gadget")
	}
	var value *float64
	if x.Level != nil {
		v := float64(*x.Level)
		value = &v
	}
	if g.Curtain {
		if value == nil { // never open because nothing was said
			return 0, errors.New("how far the curtain shall open was not said")
		}
		return 0, s.command(ctx, c, g, true, value)
	}
	if g.IsOn && g.OffAt == 0 && l.At <= g.At { // somebody wants it on for longer
		if value != nil { // only as bright as asked
			return 0, s.command(ctx, c, g, true, value)
		}
		return 0, nil
	}
	now := time.Now().Unix()
	offAt = now + x.Seconds
	s.leave(g.ID, left{now, offAt, true})
	if err = s.command(ctx, c, g, true, value); err != nil && !errors.Is(err, ErrNoLevel) { // the command may have arrived and only the answer been lost
		slog.Warn("gadget not switched on", "gadget", g.ID, "err", err)
		offAt = now + 10
		s.leave(g.ID, left{now, offAt, true})
	}
	return offAt, err
}

// switchOff tries again until it is off, slowly when a wrong password could lock the account.
func (s *Station) switchOff(ctx context.Context, gadget int64) {
	defer Caught()
	one := s.lock(gadget)
	if !one.TryLock() {
		return
	}
	defer one.Unlock()
	g, c, l, ok := s.find(gadget)
	now := time.Now().Unix()
	if !ok { // the hub took it away
		s.mu.Lock()
		delete(s.alone.memory.Left, gadget)
		s.mu.Unlock()
		return
	}
	if l.OffAt == 0 || l.OffAt > now {
		return
	}
	err := s.command(ctx, c, g, false, nil)
	switch {
	case err == nil:
		l.OffAt = 0
	case errors.Is(err, onvif.ErrAuth):
		l.OffAt = now + 300
	default:
		l.OffAt = now + 30
	}
	if err != nil {
		slog.Warn("gadget not switched off", "gadget", g.ID, "err", err)
	}
	s.leave(gadget, l)
}

// adopt compares how the hub left the gadgets with how they were left here: the later word counts. The caller holds mu.
func (s *Station) adopt(list []Gadget) {
	m := &s.alone.memory
	next := maps.Clone(m.Left)
	if next == nil {
		next = map[int64]left{}
	}
	for _, g := range list {
		if g.At >= next[g.ID].At {
			next[g.ID] = left{At: g.At, OffAt: g.OffAt}
		}
	}
	if !maps.Equal(next, m.Left) {
		m.Left = next
		s.remember()
	}
}

/* ---------- the time ---------- */

// Without power a Raspberry Pi forgets the time, and without internet nobody tells it. The cameras know it, so the spoke
// learns while it is sure by how much each of their clocks is wrong.

func (s *Station) learnClocks(ctx context.Context, list []Camera) {
	defer Caught()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.remember()
	}()
	for _, c := range list {
		ahead, err := s.clockOf(ctx, c)
		if err != nil {
			continue
		}
		s.mu.Lock()
		if s.alone.memory.Clocks == nil {
			s.alone.memory.Clocks = map[string]int64{}
		}
		s.alone.memory.Clocks[c.ID] = int64(ahead / time.Second)
		s.mu.Unlock()
	}
}

func (s *Station) askClocks(ctx context.Context, list []Camera) {
	defer Caught()
	for _, c := range list {
		ahead, err := s.clockOf(ctx, c)
		if err != nil {
			continue
		}
		s.mu.Lock()
		usual, known := s.alone.memory.Clocks[c.ID]
		now := time.Now().Add(ahead - time.Duration(usual)*time.Second)
		// A camera that lost its own time, too, names one that is long past.
		if known && s.alone.unsure && now.Unix() > s.alone.memory.Clock-60 && s.SetClock != nil {
			if err := s.SetClock(now); err == nil {
				slog.Info("the time comes from a camera", "camera", c.ID)
				s.alone.unsure = false
				s.remember()
			}
		}
		sure := !s.alone.unsure
		s.mu.Unlock()
		if sure {
			return
		}
	}
}

func (s *Station) clockOf(ctx context.Context, c Camera) (ahead time.Duration, err error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return s.client(c).Clock(ctx)
}

/* ---------- the cameras ---------- */

// client finds the camera where it is now.
func (s *Station) client(c Camera) *onvif.Client {
	device := c.URL
	if u, err := url.Parse(c.URL); err == nil && c.MAC != "" {
		u.Host, _ = whereIs(s.cards(), Sensor{MAC: c.MAC, Address: u.Host})
		device = u.String()
	}
	return &onvif.Client{Web: cameras, Device: device, Username: c.Username, Password: c.Password}
}

type services struct{ events, media, ptz string }

func (s *Station) open(ctx context.Context, c Camera) (*onvif.Client, services, error) {
	client := s.client(c)
	ahead, err := client.Clock(ctx)
	if errors.Is(err, onvif.ErrUnreachable) {
		return nil, services{}, err
	}
	client.ClockOffset = ahead
	r, err := client.Call(ctx, client.Device, onvif.Device, "GetCapabilities", `<Category>All</Category>`)
	caps := r.Get("Capabilities")
	return client, services{client.SameHost(caps.Text("Events", "XAddr")), client.SameHost(caps.Text("Media", "XAddr")), client.SameHost(caps.Text("PTZ", "XAddr"))}, err
}

// listen hears what the camera detects over ONVIF, until the context ends.
func (s *Station) listen(ctx context.Context, c Camera) {
	s.again(ctx, c, func() error {
		opening, cancel := context.WithTimeout(ctx, 30*time.Second)
		client, at, err := s.open(opening, c)
		cancel()
		if err != nil {
			return err
		}
		same := func(context.Context) error {
			if s.client(c).Device != client.Device {
				return errors.New("the camera has a new address")
			}
			return nil
		}
		return client.Pull(ctx, at.events, func() { slog.Info("listening to a camera alone", "camera", c.ID) }, same, func(kind string) { go s.noticed(ctx, c, kind, nil) })
	})
}

// listenMaker hears people and vehicles from cameras whose maker tells them apart in its own way.
func (s *Station) listenMaker(ctx context.Context, c Camera) {
	s.again(ctx, c, func() error {
		opening, cancel := context.WithTimeout(ctx, 30*time.Second)
		client, _, err := s.open(opening, c)
		var about *onvif.Node
		if err == nil {
			about, err = client.Call(opening, client.Device, onvif.Device, "GetDeviceInformation", "")
		}
		cancel()
		if err != nil {
			return err
		}
		path, read := onvif.MakerStream(about.Text("Manufacturer"))
		base, err := url.Parse(client.Device)
		if path == "" || err != nil {
			return onvif.ErrUnsupported
		}
		return client.Listen(ctx, base.Scheme+"://"+base.Host+path, read, func(kind string) { go s.noticed(ctx, c, kind, nil) })
	})
}

// again goes on with a camera after each failure, slowly when a wrong password could lock the account.
func (s *Station) again(ctx context.Context, c Camera, listen func() error) {
	for wait := 5 * time.Second; ; wait = min(wait*2, 40*time.Second) {
		started := time.Now()
		err := listen()
		if ctx.Err() != nil || errors.Is(err, onvif.ErrUnsupported) {
			return
		}
		if time.Since(started) > time.Minute {
			wait = 5 * time.Second
		}
		if errors.Is(err, onvif.ErrAuth) {
			wait = 5 * time.Minute
		} else if errors.Is(err, onvif.ErrUnreachable) { // after a power cut both start at once
			wait = min(wait, 10*time.Second)
		}
		slog.Info("camera not heard", "camera", c.ID, "again", wait, "err", err)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
	}
}

// profile names the first one that can move the camera, or else the one with the smallest good picture: the card and the
// line to the hub have to take many of them. large is the one of the same lens with the largest picture, where that is
// another one.
func profile(ctx context.Context, client *onvif.Client, media string, moves bool) (token, large string, err error) {
	r, err := client.Call(ctx, media, onvif.Media, "GetProfiles", "")
	if err != nil {
		return "", "", err
	}
	best, lens := 0, ""
	named := func(token string) string { return `<ProfileToken>` + onvif.Esc(token) + `</ProfileToken>` }
	for _, p := range r.All("Profiles") {
		video := p.Get("VideoEncoderConfiguration")
		if video == nil || moves && (token != "" || p.Get("PTZConfiguration") == nil) {
			continue
		}
		width, _ := strconv.Atoi(video.Text("Resolution", "Width"))
		if token == "" || width >= 640 && width < best {
			token, best, lens = named(p.Attr("token")), width, p.Text("VideoSourceConfiguration", "SourceToken")
		}
	}
	if token == "" {
		return "", "", onvif.ErrUnsupported
	}
	most := best
	for _, p := range r.All("Profiles") {
		width, _ := strconv.Atoi(p.Text("VideoEncoderConfiguration", "Resolution", "Width"))
		if width > most && p.Text("VideoSourceConfiguration", "SourceToken") == lens {
			large, most = named(p.Attr("token")), width
		}
	}
	return token, large, nil
}

func (s *Station) picture(ctx context.Context, c Camera) ([]byte, error) {
	take, err := s.snapshots(ctx, c)
	if err != nil {
		return nil, err
	}
	return take(ctx)
}

// snapshots asks once where the pictures of a camera are, so that several cost one request each.
func (s *Station) snapshots(ctx context.Context, c Camera) (func(context.Context) ([]byte, error), error) {
	client, at, err := s.open(ctx, c)
	if err != nil {
		return nil, err
	}
	token, _, err := profile(ctx, client, at.media, false)
	if err != nil {
		return nil, err
	}
	return snapshotsOf(ctx, client, at.media, token)
}

// closeUps is snapshots for looking for a person: the camera's largest picture shows who is far away. Where that one
// fails or is too large, the usual one.
func (s *Station) closeUps(ctx context.Context, c Camera) (func(context.Context) ([]byte, error), error) {
	client, at, err := s.open(ctx, c)
	if err != nil {
		return nil, err
	}
	token, large, err := profile(ctx, client, at.media, false)
	if err != nil {
		return nil, err
	}
	usual, err := snapshotsOf(ctx, client, at.media, token)
	if err != nil || large == "" {
		return usual, err
	}
	full, err := snapshotsOf(ctx, client, at.media, large)
	if err != nil {
		return usual, nil
	}
	return func(ctx context.Context) ([]byte, error) {
		if full != nil {
			trying, cancel := context.WithTimeout(ctx, lookTake/2) // time is left for the usual one
			data, err := full(trying)
			cancel()
			if err == nil {
				return data, nil
			}
			full = nil // not tried again for this event
		}
		return usual(ctx)
	}, nil
}

func snapshotsOf(ctx context.Context, client *onvif.Client, media, token string) (func(context.Context) ([]byte, error), error) {
	r, err := client.Call(ctx, media, onvif.Media, "GetSnapshotUri", token)
	if err != nil {
		return nil, err
	}
	uri := client.SameHost(r.Text("MediaUri", "Uri"))
	return func(ctx context.Context) ([]byte, error) {
		data, _, err := client.Picture(ctx, uri)
		if err == nil && len(data) > MaxPicture {
			err = errors.New("the picture is too large")
		}
		if err != nil {
			return nil, err
		}
		return data, nil
	}, nil
}

func (s *Station) command(ctx context.Context, c Camera, g Gadget, on bool, level *float64) error {
	if g.Device != "" {
		return s.Order(ctx, Order{Thing: g.Device, Point: g.Option, On: on, Value: level, Sure: g.Sure})
	}
	value := g.Off
	if on {
		value = g.On
	}
	return s.order(ctx, c, g.Option, value)
}

// order gives a camera the command behind a light or a siren.
func (s *Station) order(ctx context.Context, c Camera, option, value string) error {
	ctx, cancel := context.WithTimeout(ctx, orderTakes)
	defer cancel()
	client, at, err := s.open(ctx, c)
	if err != nil {
		return err
	}
	token := ""
	if option == "ptz/aux" {
		if token, _, err = profile(ctx, client, at.media, true); err != nil {
			return err
		}
	}
	return client.Order(ctx, option, value, at.ptz, token)
}
