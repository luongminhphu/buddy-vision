package spoke

// Our own driver for the Zigbee stick of this machine: bv-zigbee (../zigbee), a child of this program that speaks one line
// of JSON per event and per order. It takes the place of Zigbee2MQTT where it is in the system, such as on Buddy OS.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ZigbeeStick is the stick that the admin of this machine chose, as long as it is plugged in.
type ZigbeeStick struct {
	Port  string
	Baud  int
	Flow  bool
	Asked int64 // changes when somebody asks to try again
}

// OwnZigbee runs the driver. The fields are set before Run.
type OwnZigbee struct {
	Program string
	Dir     string                                 // of the driver's state file
	Stick   func() (ZigbeeStick, bool)             // false: none is chosen, or it is not there
	Open    func(port string) error                // makes the port ours to open, "" takes back what was; or nil
	Load    func() ([]byte, error)                 // the copy in the database; nil: none yet
	Store   func(was [32]byte, state []byte) error // keeps it there, if the database still has what it had

	mu       sync.Mutex
	in       io.Writer // nil while it does not run
	ready    bool
	until    int64
	meeting  string
	failed   bool
	trouble  Trouble
	problems map[string]bool // devices that would not be bound or report; asked again on the next try
	warnings map[string]bool // "full", "counter"
	number   uint64
	waiting  map[uint64]chan orderDone
	kept     [32]byte // the sum of what the database has, as far as we know
	opened   bool     // a port was made ours; only Run's goroutine
}

// Trouble is why the driver does not run; the server puts it into words.
type Trouble string

const (
	ZigbeeSilent   Trouble = "silent"  // the stick does not answer
	ZigbeeOldStick Trouble = "old"     // its firmware is too old
	ZigbeeOldApp   Trouble = "new"     // its firmware is newer than the app knows
	ZigbeeNoState  Trouble = "state"   // the network's data can't be read, and neither the database nor the stick has it
	ZigbeeLater    Trouble = "later"   // its data could not be read or written just now
	ZigbeeBroken   Trouble = "broken"  // the driver ended without saying why
	ZigbeeCounter  Trouble = "counter" // the stick does not take over the frame counter
	ZigbeeNoPort   Trouble = "port"    // the port could not be had
)

type orderDone struct {
	ok  bool
	why string
}

type driverLine struct {
	E      string  `json:"e"`
	N      uint64  `json:"n"`
	OK     bool    `json:"ok"`
	Why    string  `json:"why"`
	ID     string  `json:"id"`
	Point  string  `json:"point"`
	Value  float64 `json:"value"`
	State  string  `json:"state"`
	What   string  `json:"what"`
	Until  int64   `json:"until"`
	Online *bool   `json:"online"`
	Model  string  `json:"model"`
	Maker  string  `json:"maker"`
	Lock   bool    `json:"lock"`
	Points []struct {
		ID       string   `json:"id"`
		Measures string   `json:"measures"`
		Unit     string   `json:"unit"`
		Switch   bool     `json:"switch"`
		Set      bool     `json:"set"`
		Stop     bool     `json:"stop"`
		Value    *float64 `json:"value"`
		Covering *int     `json:"covering"` // the type a covering names, if it does
	} `json:"points"`
}

const stateFile = "zigbee.json"

// An order that the driver gets to later than this is not carried out: a light must not come on long after it was asked.
const orderHolds = 5 * time.Second

// How long the driver may say nothing: once it is ready it answers a ping, and before that it may be forming a network.
var zigbeeSilence, zigbeeStarting = 10 * time.Second, 90 * time.Second

// Run keeps the driver going for as long as a stick is chosen and the gateway of this place is on.
func (z *OwnZigbee) Run(ctx context.Context, s *Station) {
	pause := time.Second
	for ctx.Err() == nil {
		stick, ok := z.Stick()
		if s.entrance() == nil || !ok {
			if z.opened && z.Open("") == nil {
				z.opened = false
			}
			z.mu.Lock()
			z.trouble, pause = "", time.Second
			z.mu.Unlock()
			sleepOr(ctx, time.Second)
			continue
		}
		began := time.Now()
		trouble := z.once(ctx, s, stick)
		s.zigbeeGone()
		if ctx.Err() != nil {
			return
		}
		if now, ok := z.Stick(); !ok || now != stick || s.entrance() == nil {
			pause = time.Second
			continue // stopped on purpose, or pulled out
		}
		if time.Since(began) > time.Minute {
			pause = time.Second
		}
		slog.Warn("the Zigbee driver ended", "trouble", trouble, "again in", pause)
		z.mu.Lock()
		z.trouble = trouble
		z.mu.Unlock()
		for end := time.Now().Add(pause); time.Now().Before(end) && ctx.Err() == nil; {
			if now, ok := z.Stick(); !ok || now != stick {
				pause = time.Second / 2
				break
			}
			sleepOr(ctx, 200*time.Millisecond)
		}
		pause = min(2*pause, time.Minute)
	}
}

func sleepOr(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// once runs the driver until it ends, or until another stick is wanted or none.
func (z *OwnZigbee) once(ctx context.Context, s *Station, stick ZigbeeStick) Trouble {
	if err := z.restore(); err != nil {
		slog.Error("the Zigbee network could not be written for the driver", "err", err)
		return ZigbeeLater
	}
	if z.Open != nil {
		if err := z.Open(stick.Port); err != nil {
			slog.Error("the Zigbee stick is not ours to open", "err", err)
			return ZigbeeNoPort
		}
		z.opened = true
	}
	run, stop := context.WithCancel(ctx)
	defer stop()
	flow := "0"
	if stick.Flow {
		flow = "1"
	}
	cmd := exec.CommandContext(run, z.Program, stick.Port, strconv.Itoa(stick.Baud), flow, filepath.Join(z.Dir, stateFile))
	in, err := cmd.StdinPipe()
	if err != nil {
		return ZigbeeBroken
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return ZigbeeBroken
	}
	// It ends by itself when its orders end, and writes down what it knows first.
	cmd.Cancel, cmd.WaitDelay, cmd.Stderr = in.Close, 10*time.Second, os.Stderr
	if err := cmd.Start(); err != nil {
		slog.Error("the Zigbee driver could not start", "err", err)
		return ZigbeeBroken
	}
	z.mu.Lock()
	z.in, z.waiting = in, map[uint64]chan orderDone{}
	z.warnings = map[string]bool{}
	z.mu.Unlock()
	began := time.Now()
	var heard atomic.Int64 // when the driver last said something, after began
	watched, saved := make(chan struct{}), make(chan struct{})
	go func() { // on its own: a database that is slow to answer must not hold up the pings
		defer close(saved)
		defer Caught()
		for run.Err() == nil {
			sleepOr(run, time.Second)
			z.keep()
		}
	}()
	go func() { // what the line reader does not notice
		defer close(watched)
		defer Caught()
		g := s.entrance()
		for run.Err() == nil {
			sleepOr(run, time.Second)
			z.mu.Lock()
			limit := zigbeeStarting
			if z.ready {
				limit = zigbeeSilence
			}
			z.mu.Unlock()
			if time.Since(began)-time.Duration(heard.Load()) > limit {
				slog.Warn("the Zigbee driver says nothing, so it is ended")
				cmd.Process.Kill()
				return
			}
			z.write(map[string]any{"do": "ping"})
			now, ok := z.Stick()
			switch here := s.entrance(); {
			case !ok || now != stick || here == nil:
				stop()
			case here != g: // a new gateway knows nothing of our devices yet
				g = here
				z.write(map[string]any{"do": "list"})
			}
		}
	}()
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 1<<20)
	why := ""
	for lines.Scan() {
		heard.Store(int64(time.Since(began)))
		var l driverLine
		if json.Unmarshal(lines.Bytes(), &l) != nil {
			continue
		}
		if l.E == "fatal" {
			why = l.Why
			continue
		}
		z.hear(s, &l)
	}
	if err := lines.Err(); err != nil { // such as a line longer than a driver ever writes
		slog.Warn("the Zigbee driver can't be read, so it is ended", "err", err)
		cmd.Process.Kill()
	}
	stop() // one that only stopped talking is made to end
	err = cmd.Wait()
	<-watched
	<-saved
	z.keep()
	z.mu.Lock()
	z.in, z.ready, z.until, z.meeting, z.failed = nil, false, 0, "", false
	for _, c := range z.waiting {
		select {
		case c <- orderDone{false, "the driver ended"}:
		default: // it was answered and not taken up yet
		}
	}
	z.waiting = nil
	z.mu.Unlock()
	var exit *exec.ExitError
	code := 0
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	}
	if why != "" {
		slog.Warn("Zigbee", "why", why, "exit", code)
	}
	switch {
	case code == 4 && strings.Contains(why, "frame counter"):
		return ZigbeeCounter
	case code == 3:
		return ZigbeeSilent
	case code == 4 && strings.Contains(why, "update the app"):
		return ZigbeeOldApp
	case code == 4:
		return ZigbeeOldStick
	case code == 5 && strings.Contains(why, "can't be taken from the stick"): // the database's copy was put back before the start
		return ZigbeeNoState
	case code == 5:
		return ZigbeeLater
	}
	return ZigbeeBroken
}

// write gives the driver a line. It reports false when the driver does not run.
func (z *OwnZigbee) write(order map[string]any) bool {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.writeLocked(order)
}

func (z *OwnZigbee) writeLocked(order map[string]any) bool {
	if z.in == nil {
		return false
	}
	raw, err := json.Marshal(order)
	if err != nil {
		return false
	}
	if pipe, ok := z.in.(interface{ SetWriteDeadline(time.Time) error }); ok {
		pipe.SetWriteDeadline(time.Now().Add(time.Second)) // a driver that reads nothing must not hold mu for ever
	}
	_, err = z.in.Write(append(raw, '\n'))
	return err == nil
}

// ask gives an order and waits for the driver to say how it went. Nothing is ever sent again.
func (z *OwnZigbee) ask(ctx context.Context, order map[string]any) error {
	z.mu.Lock()
	if !z.ready {
		z.mu.Unlock()
		return errors.New("zigbee is not running")
	}
	z.number++
	n, c := z.number, make(chan orderDone, 1)
	order["n"] = n
	order["by"] = time.Now().Add(orderHolds).UnixMilli()
	z.waiting[n] = c
	sent := z.writeLocked(order)
	z.mu.Unlock()
	defer func() {
		z.mu.Lock()
		delete(z.waiting, n)
		z.mu.Unlock()
	}()
	if !sent {
		return errors.New("zigbee is not running")
	}
	select {
	case done := <-c:
		if !done.ok {
			return errors.New(done.why)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(15 * time.Second): // longer than the driver ever takes
		return errors.New("the driver did not answer")
	}
}

// hear takes one line of the driver.
func (z *OwnZigbee) hear(s *Station, l *driverLine) {
	z.mu.Lock()
	switch l.E {
	case "ready":
		z.ready, z.trouble = true, ""
		for id := range z.problems {
			z.number++
			z.writeLocked(map[string]any{"n": z.number, "do": "again", "id": id})
		}
		z.problems = map[string]bool{}
	case "restarting":
		z.ready, z.until = false, 0
	case "permit":
		z.until = l.Until
	case "done":
		if c := z.waiting[l.N]; c != nil {
			select {
			case c <- orderDone{l.OK, l.Why}:
			default:
			}
		}
	case "join":
		switch l.State {
		case "joined":
			z.meeting, z.failed = l.ID, false
		case "interviewed":
			if z.meeting == l.ID {
				z.meeting = ""
			}
		case "failed":
			if z.meeting == l.ID {
				z.meeting, z.failed = "", true
			}
		}
	case "problem":
		if l.What == "counter" || l.What == "zone" {
			z.warnings[l.What] = true
		} else if len(z.problems) < 250 {
			if z.problems == nil {
				z.problems = map[string]bool{}
			}
			z.problems[l.ID] = true
		}
	case "full":
		z.warnings["full"] = true
	case "left":
		delete(z.problems, l.ID)
	}
	z.mu.Unlock()
	switch l.E {
	case "device", "value", "online", "left":
		s.zigbeeSays(l)
	}
}

/* ---------- into the one model of the gateway ---------- */

// zigbeeNames are those of Zigbee2MQTT where ours differ, so that flows and sensors would survive a move.
var zigbeeNames = map[string]string{OnOff: "state", Leak: "water_leak", Level: "brightness"}

// pointNames gives each of the driver's points the name that Zigbee2MQTT would: "state", or "state_l2" where a device has
// more than one of a kind.
func pointNames(l *driverLine) map[string]string {
	name := func(id, measures string) (string, string) {
		from, what, _ := strings.Cut(id, "/")
		if what == "alarm" {
			return "alarm", strings.TrimPrefix(from, "tuya")
		}
		if n, ok := zigbeeNames[measures]; ok {
			measures = n
		}
		return measures, strings.TrimPrefix(from, "tuya")
	}
	count := map[string]int{}
	for _, p := range l.Points {
		n, _ := name(p.ID, p.Measures)
		count[n]++
	}
	names := map[string]string{}
	for _, p := range l.Points {
		n, number := name(p.ID, p.Measures)
		if count[n] > 1 && number != "" {
			n += "_l" + number
		}
		names[p.ID] = n
	}
	return names
}

// switchOf is the name of the switch that a level belongs to: that of the same endpoint, or else the only one.
func switchOf(l *driverLine, names map[string]string, level string) string {
	from, _, _ := strings.Cut(level, "/")
	var all []string
	for _, p := range l.Points {
		if !p.Switch {
			continue
		}
		if at, _, _ := strings.Cut(p.ID, "/"); at == from {
			return names[p.ID]
		}
		all = append(all, names[p.ID])
	}
	if len(all) == 1 {
		return all[0]
	}
	return ""
}

// zigbeeSays writes a line of the driver into the gateway's devices.
func (s *Station) zigbeeSays(l *driverLine) {
	g := s.entrance()
	if g == nil || !strings.HasPrefix(l.ID, "0x") {
		return
	}
	id := "zigbee/" + l.ID
	g.mu.Lock()
	b := &book{things: g.things, own: true}
	switch l.E {
	case "left":
		delete(g.things, id)
	case "online":
		if t := g.things[id]; t != nil && t.own && l.Online != nil {
			if t.Online = *l.Online; t.Online {
				b.heard(t)
			}
			b.changed = append(b.changed, id)
		}
	case "value":
		if t := g.things[id]; t != nil && t.own {
			t.Online = true
			b.heard(t)
			for i := range t.Points {
				if t.Points[i].raw == l.Point {
					b.tell(t, &t.Points[i], l.Value)
				}
			}
		}
	case "device":
		model := strings.TrimSpace(l.Maker + " " + l.Model)
		t := b.thing(id, model, model, "")
		if t == nil {
			break
		}
		if t.Name == "" {
			t.Name = id
		}
		t.own, t.Paired = true, true
		if l.Online != nil {
			t.Online = *l.Online
		}
		if t.Heard == 0 {
			b.heard(t)
		}
		names, ids := pointNames(l), []string{}
		for _, p := range l.Points {
			measures := p.Measures
			if measures == "cover" {
				measures = Position
			}
			// a kind that no screen has a place for, or anything of a lock that could be taken for a switch
			if !slices.Contains(Measures, measures) || l.Lock && measures == OnOff {
				continue
			}
			settable := p.Set && !l.Lock && (measures == Level || measures == Position)
			of := ""
			if measures == Level {
				of = switchOf(l, names, p.ID)
			}
			next := Point{ID: names[p.ID], Measures: measures, Unit: p.Unit, Switch: p.Switch && !l.Lock, raw: p.ID, Set: settable, Of: of}
			if settable && measures == Position {
				kind := -1
				if p.Covering != nil {
					kind = *p.Covering
				}
				curtain := covering(kind, l.Maker+" "+l.Model, t.Name)
				if strings.HasPrefix(p.ID, "tuya") { // Tuya's motors of this kind also move gates
					curtain = min(curtain, coverAsk)
				}
				next.judge(curtain, p.Stop)
			}
			point := t.has(next)
			if point == nil {
				continue
			}
			ids = append(ids, point.ID)
			if p.Value != nil && !math.IsNaN(*p.Value) && (point.Value == nil || *point.Value != *p.Value) {
				b.tell(t, point, *p.Value)
			}
		}
		t.Points = slices.DeleteFunc(t.Points, func(p Point) bool { return !slices.Contains(ids, p.ID) })
	}
	g.mu.Unlock()
	for _, id := range slices.Compact(slices.Sorted(slices.Values(b.changed))) {
		g.news(id)
	}
}

// zigbeeGone says that nobody hears our devices now.
func (s *Station) zigbeeGone() {
	g := s.entrance()
	if g == nil {
		return
	}
	g.mu.Lock()
	var gone []string
	for id, t := range g.things {
		if t.own && t.Online {
			t.Online, gone = false, append(gone, id)
		}
	}
	g.mu.Unlock()
	for _, id := range gone {
		g.news(id)
	}
}

/* ---------- the network, kept in the database ---------- */

// network is what of the driver's state file decides which copy counts.
func network(state []byte) (key string, counter uint64, ok bool) {
	var doc struct {
		Metadata struct{ Format string }
		Key      struct {
			Key     string
			Counter uint64 `json:"frame_counter"`
		} `json:"network_key"`
	}
	if json.Unmarshal(state, &doc) != nil || doc.Metadata.Format != "zigpy/open-coordinator-backup" || doc.Key.Key == "" {
		return "", 0, false
	}
	return doc.Key.Key, doc.Key.Counter, true
}

// newer is what the driver's file should be, or nil to leave it. changed says that the database is not what this machine
// left there: a backup was restored, or another hub led meanwhile. The database has its way then, and when the file is
// missing, broken or behind. The frame counter of a network never goes down: devices would drop every frame.
func newer(file, database []byte, changed bool) []byte {
	key, counter, ok := network(database)
	if !ok {
		return nil
	}
	fileKey, fileCounter, fileOK := network(file)
	switch {
	case !fileOK:
		return database
	case bytes.Equal(file, database):
		return nil
	case fileKey == key && counter > fileCounter:
		return database
	case !changed:
		return nil // the driver wrote something that the database never got, such as before a power cut
	case fileKey != key || counter == fileCounter:
		return database
	}
	// an older copy of the same network: its devices, our counter
	var doc map[string]any
	if json.Unmarshal(database, &doc) != nil {
		return nil
	}
	networkKey, ok := doc["network_key"].(map[string]any)
	if !ok {
		return nil
	}
	networkKey["frame_counter"] = fileCounter
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil
	}
	return raw
}

// restore gives the driver the database's copy where that one counts.
func (z *OwnZigbee) restore() error {
	path := filepath.Join(z.Dir, stateFile)
	if err := os.MkdirAll(z.Dir, 0o700); err != nil {
		return err
	}
	file, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	database, err := z.Load()
	if err != nil {
		return err
	}
	sum := sha256.Sum256(database)
	left, _ := os.ReadFile(path + ".kept")
	z.mu.Lock()
	z.kept = sum
	z.mu.Unlock()
	if next := newer(file, database, !bytes.Equal(left, sum[:])); next != nil {
		if key, _, ok := network(file); ok {
			if other, _, _ := network(next); other != key {
				os.WriteFile(path+".old", file, 0o600)
			}
		} else if file != nil {
			os.WriteFile(path+".bad", file, 0o600)
		}
		slog.Info("the Zigbee network comes from the database")
		if err := writeSafely(path, next); err != nil {
			return err
		}
	}
	if database != nil {
		if err := writeSafely(path+".kept", sum[:]); err != nil {
			return err
		}
	}
	z.keep()
	return nil
}

// keep copies the driver's file into the database when it has changed.
func (z *OwnZigbee) keep() {
	path := filepath.Join(z.Dir, stateFile)
	file, err := os.ReadFile(path)
	if _, _, ok := network(file); err != nil || !ok {
		return
	}
	sum := sha256.Sum256(file)
	z.mu.Lock()
	was := z.kept
	z.mu.Unlock()
	if was == sum {
		return
	}
	if err := z.Store(was, file); err != nil {
		slog.Error("the Zigbee network is not in the database yet", "err", err)
		return
	}
	// without this mark, after a power cut, the database counts: the same network, and never a lower counter
	if err := writeSafely(path+".kept", sum[:]); err != nil {
		slog.Warn("the Zigbee network's mark was not written", "err", err)
	}
	z.mu.Lock()
	z.kept = sum
	z.mu.Unlock()
}

func writeSafely(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

/* ---------- what the app asks of it ---------- */

func (z *OwnZigbee) state() ZigbeeState {
	z.mu.Lock()
	defer z.mu.Unlock()
	state := ZigbeeState{Online: z.ready, Until: z.until, Meeting: z.meeting != "", Failed: z.failed, Trouble: z.trouble,
		Full: z.warnings["full"], Counter: z.warnings["counter"], Unwilling: len(z.problems), Zone: z.warnings["zone"]}
	if state.Until < time.Now().Unix() {
		state.Until = 0
	}
	return state
}

func (z *OwnZigbee) pair(ctx context.Context, on bool) error {
	seconds := 0
	if on {
		seconds = int(pairFor / time.Second)
	}
	return z.ask(ctx, map[string]any{"do": "permit", "seconds": seconds})
}

func (z *OwnZigbee) unpair(ctx context.Context, thing string) error {
	address, ok := strings.CutPrefix(thing, "zigbee/")
	if !ok {
		return errors.New("no such device")
	}
	// One that sleeps or is broken does not answer, and is then taken off the list without its word.
	if err := z.ask(ctx, map[string]any{"do": "remove", "id": address}); err == nil || ctx.Err() != nil {
		return err
	}
	return z.ask(ctx, map[string]any{"do": "remove", "id": address, "force": true})
}
