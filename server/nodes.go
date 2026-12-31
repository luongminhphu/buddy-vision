package main

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// Quản trị, for admins: how the hub and its spokes are doing, their versions, what each of them was given, and what
// they watch at their place. Each spoke works for itself: the hub asks a few figures twice a minute and keeps few of them.

const (
	nodeEvery       = 30 * time.Second
	nodeSampleEvery = 5 * time.Minute
	readingsKept    = 30 * 24 * time.Hour
	nodeSensors     = 100 // the most that a spoke takes
	hot             = 80  // °C: a Raspberry Pi slows itself down from there
	full            = 90  // percent
	slowSpoke       = 500 // milliseconds
	clockOff        = 2 * time.Minute
	turnFresh       = 2 * time.Minute // what a sensor told later than that starts no flow
)

// nodeVitals is the last measurement. Its zero value means that there was none.
type nodeVitals struct {
	health  *spoke.Health // nil when the program there is too old to tell
	delay   *float64      // milliseconds, smoothed
	traffic *float64      // bits a second
	at      time.Time
	bytes   int64
	off     time.Duration // how far its clock is from this one
}

type setupState struct {
	at     time.Time // when it took what it has now
	failed string    // why it doesn't have the latest
	sent   []byte    // what it took or refused last
	tried  time.Time
	alone  aloneState
}

// aloneState is what a home does by itself while it is cut off.
type aloneState struct {
	Cameras int `json:"cameras"`
	Flows   int `json:"flows"`
}

// nodes is what belongs to this server itself. Its zero value is ready.
type nodes struct {
	mu      sync.Mutex
	hub     nodeVitals
	started time.Time
	station spoke.Station // the hub is a sensor of its own place too
	once    sync.Once
	ill     map[int64]illness
}

type illness struct {
	since time.Time
	told  bool
}

func (a *app) watchNodes(ctx context.Context) {
	a.nodes.mu.Lock()
	a.nodes.started = time.Now()
	a.nodes.mu.Unlock()
	a.nodes.station.Hub, a.nodes.station.Helper = true, func() string { return fact(zigbeeSettings(), "key") }
	a.relearn()
	a.nodes.station.Instant = a.atOnceFor
	a.giveSetupHere()
	go spoke.Steady(ctx, a.nodes.station.Run)
	go spoke.Steady(ctx, func(ctx context.Context) {
		a.nodes.station.Send(ctx, func(_ context.Context, _ string, data any) (json.RawMessage, error) {
			return nil, a.saveReadings(0, data.([]spoke.Reading), time.Now())
		})
	})
	var sampled time.Time
	for {
		a.relearn() // for what changes without an admin, such as a restored backup
		followStick()
		if m, ok := a.zigbeeElsewhere(); ok {
			a.tellAdmins(m)
		}
		a.measureHub()
		hub.each(func(l *spokeLink) {
			a.measureSpoke(ctx, l)
			a.giveSetup(ctx, l, false) // a camera, a flow, a light or a rule may have changed
			a.giveFinder(ctx, l, false)
		})
		now := time.Now()
		if now.Sub(sampled) >= nodeSampleEvery {
			sampled = now
			if err := a.keepNodeSamples(now); err != nil {
				slog.Error("node measurements not kept", "err", err)
			}
		}
		if err := a.rollOut(ctx, now); err != nil {
			slog.Error("spokes not updated", "err", err)
		}
		if err := a.tellIllNodes(now); err != nil {
			slog.Error("nodes", "err", err)
		}
		if !sleep(ctx, nodeEvery) {
			return
		}
	}
}

/* ---------- how they are doing ---------- */

func (a *app) measureHub() {
	h := spoke.HealthOf("/") // in a container, too, this is the disk of the machine
	a.nodes.mu.Lock()
	defer a.nodes.mu.Unlock()
	a.nodes.hub.health, a.nodes.hub.at = &h, time.Now()
}

func (a *app) measureSpoke(ctx context.Context, l *spokeLink) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	took, err := l.session.Ping()
	if err != nil {
		return // it is about to be dropped
	}
	var health *spoke.Health
	reply, err := l.ask(ctx, spoke.Call{Do: "health"})
	var refused spokeRefusal
	switch {
	case err == nil:
		health = new(spoke.Health)
		if err := json.Unmarshal(reply.Data, health); err != nil {
			health = nil
		}
	case !errors.As(err, &refused): // no answer this time: the figures of last time get old by themselves
		return
	}
	now, ms := time.Now(), float64(took.Microseconds())/1000
	bytes := l.bytes.Load()
	hub.mu.Lock()
	defer hub.mu.Unlock()
	v := &l.vitals
	if v.delay != nil {
		ms = .7**v.delay + .3*ms
	}
	if !v.at.IsZero() && now.Sub(v.at) > time.Second {
		x := float64(bytes-v.bytes) * 8 / now.Sub(v.at).Seconds()
		v.traffic = &x
	}
	v.health, v.delay, v.at, v.bytes = health, &ms, now, bytes
	if health != nil {
		v.off = now.Sub(time.Unix(health.At, 0))
	}
}

func (l *spokeLink) vitalsNow() nodeVitals {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	return l.vitals
}

func (a *app) hubVitals() nodeVitals {
	a.nodes.mu.Lock()
	defer a.nodes.mu.Unlock()
	return a.nodes.hub
}

// wrong lists what an admin should look at, in words.
func (v nodeVitals) wrong() []string {
	list := []string{}
	if h := v.health; h != nil {
		if h.Disk != nil && *h.Disk >= full {
			list = append(list, "Ổ đĩa sắp đầy")
		}
		if h.Memory != nil && *h.Memory >= full {
			list = append(list, "Bộ nhớ sắp hết")
		}
		if h.CPU != nil && *h.CPU >= full {
			list = append(list, "Bộ xử lý đang quá tải")
		}
		if h.Temperature != nil && *h.Temperature >= hot {
			list = append(list, "Máy quá nóng")
		}
		if v.off.Abs() > clockOff {
			list = append(list, "Đồng hồ chạy sai giờ")
		}
	}
	if v.delay != nil && *v.delay >= slowSpoke {
		list = append(list, "Đường truyền chậm")
	}
	return list
}

func (a *app) keepNodeSamples(now time.Time) error {
	add := func(id int64, v nodeVitals) error {
		if v.at.IsZero() || now.Sub(v.at) > 2*nodeEvery {
			return nil
		}
		h := cmp.Or(v.health, &spoke.Health{})
		_, err := a.store.db.Exec(`INSERT INTO node_samples (spoke_id, at, cpu, memory, disk, temperature, delay, traffic)
			SELECT NULLIF($1::BIGINT, 0), $2, $3, $4, $5, $6, $7, $8 WHERE $1 = 0 OR EXISTS (SELECT 1 FROM spokes WHERE id = $1)`, id, now.Unix(), h.CPU, h.Memory, h.Disk, h.Temperature, v.delay, v.traffic)
		return err
	}
	err := add(0, a.hubVitals())
	for _, l := range hub.all() {
		err = errors.Join(err, add(l.id, l.vitalsNow()))
	}
	_, old := a.store.db.Exec(`DELETE FROM node_samples WHERE at < $1`, now.Add(-sampleRetention).Unix())
	_, older := a.store.db.Exec(`DELETE FROM sensor_readings WHERE at < $1`, now.Add(-readingsKept).Unix())
	return errors.Join(err, old, older)
}

// tellIllNodes tells the admins once when something stays wrong. That a spoke is cut off is told by watchHomes.
func (a *app) tellIllNodes(now time.Time) error {
	list, err := a.spokeList()
	if err != nil {
		return err
	}
	ids, names := []int64{0}, map[int64]string{0: "Máy chủ"}
	for _, s := range list {
		ids, names[s.ID] = append(ids, s.ID), s.Name
	}
	for _, id := range ids {
		v := a.hubVitals()
		if id != 0 {
			l := hub.get(id)
			if l == nil {
				continue
			}
			v = l.vitalsNow()
		}
		if m := a.nodes.sick(id, names[id], v.wrong(), now); m.title != "" {
			a.tell(0, func(sees scope) message {
				if !sees.admin {
					return message{}
				}
				return m
			})
		}
	}
	return nil
}

func (n *nodes) sick(id int64, name string, wrong []string, now time.Time) message {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(wrong) == 0 {
		delete(n.ill, id)
		return message{}
	}
	if n.ill == nil {
		n.ill = map[int64]illness{}
	}
	x, ok := n.ill[id]
	if !ok {
		x.since = now
	}
	tell := !x.told && now.Sub(x.since) >= troubleFor
	x.told = x.told || tell
	n.ill[id] = x
	if !tell {
		return message{}
	}
	return message{title: name + " cần xem", body: wrong[0]}
}

/* ---------- new versions, one home after the other ---------- */

// A Raspberry Pi on a card of ours also gets new versions of the system under the program, in the same order. Its cameras
// are away for a few minutes, so by itself that happens only at night.

// spokeUpdateTry is the last try to change the program of a spoke, or its system.
type spokeUpdateTry struct {
	Sum   string `json:"sum"`
	At    int64  `json:"at"`
	Error string `json:"error"` // what the spoke answered
	Tries int    `json:"tries"`
}

const (
	updateTakes  = 10 * time.Minute // to fetch the program, try it, start it and call again
	updateProven = 5 * time.Minute  // a spoke that runs the new program for so long shows that it works
	updateAgain  = time.Hour
	updateTries  = 3
	updateSlots  = 3 // at once: each fetches the whole program from here
)

type nodeProgram struct {
	id      int64
	system  bool // not the program but what it runs on; its sums are the times when a system was made
	newer   bool // than what this server has
	online  bool
	since   time.Time // when it connected
	sum     string
	want    string // "" while this server has no program for that machine
	try     spokeUpdateTry
	version string // "" unknown | current | waiting | updating | failed
}

func (p nodeProgram) judged(now time.Time) nodeProgram {
	took := now.Sub(time.Unix(p.try.At, 0))
	takes, tries := updateTakes, updateTries
	if p.system {
		takes, tries = spoke.SystemTakes+updateTakes, 2 // each one turns the cameras off
	}
	switch {
	case p.want == "" || p.sum == "":
	case p.sum == p.want || p.newer:
		p.version = "current"
	case p.try.Sum != p.want:
		p.version = "waiting"
	case p.try.Error == "" && took < takes:
		p.version = "updating"
	case p.try.Tries < tries && took > updateAgain:
		p.version = "waiting"
	default:
		p.version = "failed"
	}
	return p
}

// nextUpdates picks the spokes that get the new program now: first a single one, and the others only when it has been
// back for a while. When the first one never comes back, nobody else gets it. Every kind of machine has its own program.
func nextUpdates(list []nodeProgram, now time.Time) (next []int64) {
	busy, first := 0, map[string]bool{}
	for _, p := range list {
		if p.version == "updating" {
			busy++
		}
		// Somebody is trying it now, has just come back with it, or was lost with it.
		if p.version == "updating" || p.version == "current" && p.online || p.version == "failed" && !p.online {
			first[p.want] = true
		}
	}
	for _, p := range list {
		if p.version != "waiting" || !p.online || busy >= updateSlots || first[p.want] && !provenIn(list, p.want, now) {
			continue
		}
		first[p.want] = true
		busy++
		next = append(next, p.id)
	}
	return next
}

func provenIn(list []nodeProgram, want string, now time.Time) bool {
	return slices.ContainsFunc(list, func(p nodeProgram) bool {
		return p.want == want && p.version == "current" && p.online && now.Sub(p.since) >= updateProven
	})
}

// wentBack is what the page looks for in the failure of a system.
const wentBack = "it went back to the old system"

func (a *app) programs(now time.Time) (programs, systems []nodeProgram, err error) {
	_, has := spokeRelease()
	if spokeProgram("raspberry-pi.system") != has.System.Sum {
		has.System.Built = 0
	}
	rows, err := a.store.db.Query(`SELECT id, about, update, system_update FROM spokes WHERE joined_at > 0 AND locked_at = 0 ORDER BY id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p nodeProgram
		var about, try, systemTry []byte
		if err := rows.Scan(&p.id, &about, &try, &systemTry); err != nil {
			return nil, nil, err
		}
		s := nodeProgram{id: p.id, system: true}
		var hello spoke.Hello
		if err := errors.Join(json.Unmarshal(about, &hello), json.Unmarshal(try, &p.try), json.Unmarshal(systemTry, &s.try)); err != nil {
			return nil, nil, err
		}
		if l := hub.get(p.id); l != nil {
			p.online, p.since = true, l.since
			s.online, s.since = p.online, p.since
		}
		p.sum, p.want, p.newer = hello.Sum, spokeProgram(hello.OS+"-"+hello.Arch), has.Built > 0 && hello.Built > has.Built
		programs = append(programs, p.judged(now))
		if hello.System > 0 {
			s.sum = strconv.FormatInt(hello.System, 10)
			if has.System.Built > 0 {
				s.want, s.newer = strconv.FormatInt(has.System.Built, 10), hello.System > has.System.Built
			}
			if s.try.Error == "" && hello.Failed == has.System.Built && s.online && s.since.Unix() > s.try.At {
				s.try.Error = wentBack
			}
		}
		systems = append(systems, s.judged(now))
	}
	return programs, systems, rows.Err()
}

func (a *app) updatesByItself() (yes bool, err error) {
	err = a.store.db.QueryRow(`SELECT by_itself FROM fleet`).Scan(&yes)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return yes, err
}

func (a *app) rollOut(ctx context.Context, now time.Time) error {
	if yes, err := a.updatesByItself(); err != nil || !yes {
		return err
	}
	list, systems, err := a.programs(now)
	if err != nil {
		return err
	}
	for _, id := range nextUpdates(list, now) {
		err = errors.Join(err, a.beginUpdate(ctx, programOf(list, id), now))
	}
	if !atNight(now) {
		return err
	}
	for _, id := range nextUpdates(systems, now) {
		if v := programOf(list, id).version; v == "current" || v == "failed" { // one thing at a time
			err = errors.Join(err, a.beginUpdate(ctx, programOf(systems, id), now))
		}
	}
	return err
}

func programOf(list []nodeProgram, id int64) nodeProgram {
	for _, p := range list {
		if p.id == id {
			return p
		}
	}
	return nodeProgram{}
}

func atNight(now time.Time) bool { return now.Hour() >= 2 && now.Hour() < 5 }

// beginUpdate notes the try before it asks, so a server that restarts meanwhile knows of it.
func (a *app) beginUpdate(ctx context.Context, p nodeProgram, now time.Time) error {
	l := hub.get(p.id)
	if l == nil {
		return errSpokeAway
	}
	try := spokeUpdateTry{Sum: p.want, At: now.Unix(), Tries: 1}
	if p.try.Sum == p.want {
		try.Tries += p.try.Tries
	}
	if err := a.noteUpdate(p, try); err != nil {
		return err
	}
	signed, _ := spokeRelease()
	call, limit := spoke.Call{Do: "update", Sum: p.want, Ticket: l.ticket, Release: signed}, 2*time.Minute
	if p.system {
		call.Do, limit = "system", spoke.SystemTakes
	}
	go func() {
		defer spoke.Caught()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
		defer cancel()
		_, err := l.ask(ctx, call)
		var refused spokeRefusal
		if !errors.As(err, &refused) {
			return // done, or the connection ended on the way: the program that calls next tells
		}
		slog.Warn("spoke not updated", "spoke", p.id, "system", p.system, "err", err)
		if try.Error = string(refused); len(try.Error) > 300 {
			try.Error = strings.ToValidUTF8(try.Error[:300], "")
		}
		if err := a.noteUpdate(p, try); err != nil {
			slog.Error("spokes not updated", "err", err)
		}
	}()
	return nil
}

func (a *app) noteUpdate(p nodeProgram, try spokeUpdateTry) error {
	raw, _ := json.Marshal(try)
	query := `UPDATE spokes SET update = $1 WHERE id = $2`
	if p.system {
		query = `UPDATE spokes SET system_update = $1 WHERE id = $2`
	}
	_, err := a.store.db.Exec(query, strings.ReplaceAll(string(raw), `\u0000`, ""), p.id)
	return err
}

func (a *app) putUpdates(w http.ResponseWriter, r *request) error {
	var in struct {
		ByItself *bool `json:"byItself"`
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if in.ByItself == nil {
		return badRequest("Dữ liệu gửi lên không hợp lệ.")
	}
	if _, err := a.store.db.Exec(`INSERT INTO fleet (one, by_itself) VALUES (TRUE, $1) ON CONFLICT (one) DO UPDATE SET by_itself = excluded.by_itself`, *in.ByItself); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// updateSpoke is an admin's own word: it waits for no other home.
func (a *app) updateSpoke(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	now := time.Now()
	list, systems, err := a.programs(now)
	if err != nil {
		return err
	}
	if strings.HasSuffix(r.Pattern, "/system") {
		if programOf(list, id).version == "updating" {
			return badRequest("Spoke này đang cập nhật.")
		}
		list = systems
	}
	i := slices.IndexFunc(list, func(p nodeProgram) bool { return p.id == id })
	if i < 0 {
		return errNotFound
	}
	switch p := list[i]; {
	case !p.online:
		return errSpokeAway
	case p.version == "current" || p.version == "":
		return badRequest("Spoke này đang chạy bản mới nhất.")
	case p.version == "updating":
		return badRequest("Spoke này đang cập nhật.")
	default:
		p.try.Tries = 0
		if err := a.beginUpdate(r.Context(), p, now); err != nil {
			return err
		}
	}
	w.WriteHeader(http.StatusAccepted)
	return nil
}

/* ---------- what each of them was given ---------- */

// setupFor is everything that one place should have. follows: its program does what the rules say, so it may get the
// accounts of the cameras there when an admin allows that.
func (a *app) setupFor(id int64, follows bool) (setup spoke.Setup, err error) {
	if id != 0 {
		rules, err := a.store.policyFor(id)
		if err != nil {
			return setup, err
		}
		if setup.Rules, err = json.Marshal(rules); err != nil {
			return setup, err
		}
		if follows && rules.Keep {
			if err := a.addAlone(id, &setup); err != nil {
				return setup, err
			}
		}
	}
	if setup.Gateway, err = a.store.gatewayPassword(id); err != nil {
		return setup, err
	}
	if setup.Gateway != "" {
		if setup.Matter, err = a.store.fabric(id, nil); err != nil {
			return setup, err
		}
	}
	list, err := a.store.sensors()
	setup.Sensors = []spoke.Sensor{}
	for _, x := range list {
		if x.SpokeID == id {
			setup.Sensors = append(setup.Sensors, x.Sensor)
		}
	}
	return setup, err
}

// giveSetup makes what a spoke has the same as what it should have. Without force it sends only what is new.
func (a *app) giveSetup(ctx context.Context, l *spokeLink, force bool) {
	defer spoke.Caught()
	l.giving.Lock() // one at a time, or an older one could arrive last
	defer l.giving.Unlock()
	hub.mu.Lock()
	follows, last := l.follows, l.setup
	hub.mu.Unlock()
	setup, err := a.setupFor(l.id, follows)
	var raw []byte
	if err == nil {
		raw, err = json.Marshal(setup)
	}
	if err == nil && !force && bytes.Equal(raw, last.sent) && (last.failed == "" || time.Since(last.tried) < 5*time.Minute) {
		return
	}
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		_, err = spoke.Tell(ctx, l.session, "setup", json.RawMessage(raw))
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	l.setup.sent, l.setup.tried = raw, time.Now()
	if err != nil {
		slog.Info("the spoke did not take its setup", "spoke", l.id, "err", err)
		l.setup.failed = err.Error()
		return
	}
	l.setup.at, l.setup.failed, l.setup.alone = l.setup.tried, "", aloneState{len(setup.Cameras), len(setup.Flows)}
}

func (a *app) giveSetupHere() {
	setup, err := a.setupFor(0, false)
	if err == nil {
		raw, _ := json.Marshal(setup)
		err = a.nodes.station.Set(raw)
	}
	if err != nil {
		slog.Error("sensors of this server", "err", err)
	}
}

// giveSetupTo tells one place, if it is there now. Otherwise it gets it when it connects.
func (a *app) giveSetupTo(id int64) {
	defer spoke.Caught()
	if id == 0 {
		a.giveSetupHere()
	} else if l := hub.get(id); l != nil {
		a.giveSetup(context.Background(), l, true)
	}
}

func (a *app) pushSetup(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	l := hub.get(id)
	if l == nil {
		return errSpokeAway
	}
	a.giveSetup(r.Context(), l, true)
	hub.mu.Lock()
	failed := l.setup.failed
	hub.mu.Unlock()
	if failed != "" {
		return apiError{http.StatusBadGateway, "setup", "Spoke chưa nhận dữ liệu. Có thể nó đang chạy bản cũ, hãy cập nhật nó rồi thử lại."}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// giveFinder tells a home's spoke which bv-look finds people while it is alone, or that it needs none. Only a home where
// working alone is on gets one. A spoke hears each answer once per connection, unless again: an old one doesn't know the call.
func (a *app) giveFinder(ctx context.Context, l *spokeLink, again bool) error {
	defer spoke.Caught()
	l.giving.Lock()
	defer l.giving.Unlock()
	hub.mu.Lock()
	follows, told := l.follows, l.finder
	hub.mu.Unlock()
	rules, err := a.store.policyFor(l.id)
	if err != nil || !follows {
		return err
	}
	call := spoke.Call{Do: "finder"}
	if rules.Keep {
		if call.Sum = spokeProgram("look-" + l.hello.OS + "-" + l.hello.Arch); call.Sum == "" {
			return nil // there is none for that machine
		}
		call.Ticket = l.ticket
		call.Release, _ = spokeRelease()
	}
	if !again && told != nil && *told == call.Sum {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, err = l.ask(ctx, call)
	var refused spokeRefusal
	if err != nil && !errors.As(err, &refused) {
		return err // no answer: the next round asks again
	}
	hub.mu.Lock()
	l.finder = &call.Sum
	hub.mu.Unlock()
	if err != nil && call.Sum != "" {
		slog.Info("the spoke does not look for people", "spoke", l.id, "err", err)
	}
	return err
}

// retryFinder is an admin's "Thử lại".
func (a *app) retryFinder(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	l := hub.get(id)
	if l == nil {
		return errSpokeAway
	}
	rules, err := a.store.policyFor(id)
	if err != nil {
		return err
	}
	if !rules.Keep {
		return badRequest("Spoke tự làm việc đang tắt ở nơi này.")
	}
	err = a.giveFinder(r.Context(), l, true)
	var refused spokeRefusal
	switch {
	case errors.As(err, &refused) && string(refused) == "unknown call":
		return apiError{http.StatusBadGateway, "finder", "Spoke chưa thử lại được. Hãy cập nhật nó rồi bấm lại."}
	case err != nil && !errors.As(err, &refused): // any other refusal shows with the state
		return apiError{http.StatusBadGateway, "finder", "Chưa hỏi được Spoke lúc này. Bấm lại sau ít phút."}
	}
	a.measureSpoke(r.Context(), l) // so that the page shows how it is now
	w.WriteHeader(http.StatusAccepted)
	return nil
}

/* ---------- what they watch ---------- */

type sensor struct {
	spoke.Sensor
	SpokeID int64    `json:"node"` // 0: this server
	Name    string   `json:"name"`
	Unit    string   `json:"unit"`
	State   string   `json:"state"`
	Value   *float64 `json:"value"`
	At      int64    `json:"at"`
	Since   int64    `json:"since"`
}

func (s *store) sensors() ([]sensor, error) {
	rows, err := s.db.Query(`SELECT id, COALESCE(spoke_id, 0), name, kind, mac, address, path, field, measures, unit, low, high, state, value, at, since FROM sensors ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []sensor{}
	for rows.Next() {
		var x sensor
		if err := rows.Scan(&x.ID, &x.SpokeID, &x.Name, &x.Kind, &x.MAC, &x.Address, &x.Path, &x.Field, &x.Measures, &x.Unit, &x.Low, &x.High, &x.State, &x.Value, &x.At, &x.Since); err != nil {
			return nil, err
		}
		list = append(list, x)
	}
	return list, rows.Err()
}

func init() {
	spokeCalls["readings"] = func(a *app, _ context.Context, spokeID int64, data json.RawMessage) (any, error) {
		var list []spoke.Reading
		if err := json.Unmarshal(data, &list); err != nil {
			return nil, err
		}
		return nil, a.saveReadings(spokeID, list, time.Now())
	}
}

var sensorStates = []string{"ok", "low", "high", "silent"}

// saveReadings keeps what one place sent, twice or not. What makes no sense is left out for good, so the spoke may
// forget everything it sent. Only what is true now is told: news from while it was cut off is old.
func (a *app) saveReadings(spokeID int64, list []spoke.Reading, now time.Time) error {
	all, err := a.store.sensors()
	if err != nil {
		return err
	}
	changed := map[int64]sensor{} // as they are now; all has them as they were
	var turns []occurrence
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(x, y spoke.Reading) int { return cmp.Compare(x.At, y.At) })
	tx, err := a.store.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, r := range list {
		i := slices.IndexFunc(all, func(x sensor) bool { return x.ID == r.Sensor && x.SpokeID == spokeID })
		if i < 0 || !slices.Contains(sensorStates, r.State) ||
			r.At > now.Add(clockOff).Unix() || r.At < now.Add(-readingsKept).Unix() {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO sensor_readings (sensor_id, at, value, state) SELECT id, $2, $3, $4 FROM sensors WHERE id = $1 ON CONFLICT DO NOTHING`, r.Sensor, r.At, r.Value, r.State); err != nil {
			return err
		}
		x, ok := changed[r.Sensor]
		if !ok {
			x = all[i]
		}
		if r.At < x.At { // it was sent twice
			continue
		}
		if x.State != r.State {
			if x.Starts(x.State, r.State) && !r.Late && now.Unix()-r.At < int64(turnFresh/time.Second) {
				turns = append(turns, x.turned(r.State, r.Value, time.Unix(r.At, 0)))
			}
			x.State, x.Since = r.State, r.At
		}
		x.Value, x.At = r.Value, r.At
		changed[r.Sensor] = x
	}
	for id, x := range changed {
		if _, err := tx.Exec(`UPDATE sensors SET state = $1, value = $2, at = $3, since = $4 WHERE id = $5 AND at <= $3`, x.State, x.Value, x.At, x.Since, id); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, was := range all {
		x, ok := changed[was.ID]
		if !ok || now.Unix()-x.At >= int64(3*nodeSampleEvery/time.Second) {
			continue
		}
		if m := x.news(was.State); m.title != "" {
			a.tell(0, func(sees scope) message {
				if !sees.admin {
					return message{}
				}
				return m
			})
		}
	}
	for _, o := range turns {
		go a.automate(o)
	}
	return nil
}

func measured(v *float64, unit string) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(strings.Replace(strconv.FormatFloat(math.Round(*v*10)/10, 'f', -1, 64), ".", ",", 1) + " " + unit)
}

// turned is what a flow may wait for.
func (x sensor) turned(state string, value *float64, at time.Time) occurrence {
	o := occurrence{kind: "sensor", sensorID: x.ID, becomes: state, name: x.Name, at: at}
	if !spoke.YesNo(x.Measures) {
		o.note = measured(value, x.Unit)
	}
	return o
}

// Everybody hears of these without asking. Whether a door that opens is news, a flow says.
var dangers = map[string]string{spoke.Leak: "phát hiện rò nước", spoke.Smoke: "phát hiện khói", spoke.Gas: "phát hiện khí gas"}

// news is what the admins hear when it was in another state before. It may be nothing.
func (x sensor) news(before string) message {
	danger := dangers[x.Measures]
	switch {
	case x.State == before || before == "" && x.State == "ok":
	case x.State == "silent":
		return message{title: x.Name + " không trả lời", body: "Kiểm tra thiết bị còn điện và còn mạng không."}
	case x.State == "high" && danger != "":
		return message{title: x.Name + " " + danger, body: "Kiểm tra ngay tại chỗ."}
	case before == "silent" && (x.Kind == "online" || spoke.YesNo(x.Measures)):
		return message{title: x.Name + " đã hoạt động lại", body: "Thiết bị đã có mặt trên mạng."}
	case danger != "":
		return message{title: x.Name + " đã hết báo", body: "Cảm biến không còn thấy nguy hiểm."}
	case spoke.YesNo(x.Measures):
	case x.State == "low":
		return message{title: x.Name + " xuống thấp", body: fmt.Sprintf("Đang là %s, thấp hơn mức %s.", measured(x.Value, x.Unit), measured(x.Low, x.Unit))}
	case x.State == "high":
		return message{title: x.Name + " lên cao", body: fmt.Sprintf("Đang là %s, cao hơn mức %s.", measured(x.Value, x.Unit), measured(x.High, x.Unit))}
	default:
		return message{title: x.Name + " đã về mức bình thường", body: fmt.Sprintf("Đang là %s.", measured(x.Value, x.Unit))}
	}
	return message{}
}

var macForm = regexp.MustCompile(`^([0-9a-f]{2}:){5}[0-9a-f]{2}$`)

func sensorAddress(address string) bool {
	host, port, odd := strings.Cut(address, ":")
	ip, err := netip.ParseAddr(host)
	if odd {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return false
		}
	}
	return err == nil && ip.Is4() && (ip.IsPrivate() || ip.IsLoopback())
}

func (x sensor) check() error {
	x.Name = strings.TrimSpace(x.Name)
	finite := func(v *float64) bool { return v == nil || !math.IsNaN(*v) && !math.IsInf(*v, 0) }
	path, err := url.Parse(x.Path)
	switch {
	case x.Name == "" || !fine(x.Name, 60):
		return badRequest("Hãy đặt tên cho cảm biến.")
	case x.Kind != "device" && !sensorAddress(x.Address) || x.MAC != "" && !macForm.MatchString(x.MAC) || x.Unit != "" && !fine(x.Unit, 12) || !finite(x.Low) || !finite(x.High):
		return badRequest("Dữ liệu gửi lên không hợp lệ.")
	case x.Kind == "number" && (x.Field == "" || !fine(x.Field, 200) || !strings.HasPrefix(x.Path, "/") || len(x.Path) > 300 || err != nil || path.Host != "") && !spoke.ModbusField(x.Path, x.Field):
		return badRequest("Hãy chọn số cần theo dõi.")
	case x.Kind == "device" && (!fine(x.Address, 200) || !fine(x.Field, 200) || !slices.Contains(spoke.Measures, x.Measures)):
		return badRequest("Dữ liệu gửi lên không hợp lệ.")
	case !slices.Contains([]string{"number", "online", "device"}, x.Kind):
		return badRequest("Dữ liệu gửi lên không hợp lệ.")
	case x.Low != nil && x.High != nil && *x.Low >= *x.High:
		return badRequest("Mức thấp phải nhỏ hơn mức cao.")
	}
	return nil
}

// saveSensor adds one, or changes the name, unit and limits. Another device is another sensor.
func (a *app) saveSensor(w http.ResponseWriter, r *request) error {
	var x sensor
	if !readJSON(w, r.Request, &x) {
		return nil
	}
	x.Name, x.MAC, x.Unit = strings.TrimSpace(x.Name), strings.ToLower(x.MAC), strings.TrimSpace(x.Unit)
	if x.Kind == "online" {
		x.Path, x.Field, x.Unit, x.Low, x.High = "", "", "", nil, nil
	}
	if x.Kind != "device" {
		x.Measures = ""
	} else if x.MAC, x.Path = "", ""; spoke.YesNo(x.Measures) {
		half := .5
		x.Unit, x.Low, x.High = "", nil, &half
	}
	if err := x.check(); err != nil {
		return err
	}
	var err error
	if id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64); id != 0 {
		err = a.store.db.QueryRow(`UPDATE sensors SET name = $1, unit = $2, low = $3, high = $4 WHERE id = $5 RETURNING COALESCE(spoke_id, 0)`, x.Name, x.Unit, x.Low, x.High, id).Scan(&x.SpokeID)
	} else {
		err = a.store.db.QueryRow(`INSERT INTO sensors (spoke_id, name, kind, mac, address, path, field, measures, unit, low, high)
			SELECT NULLIF($1::BIGINT, 0), $2, $3, $4, $5, $6, $7, $8, $9, $10, $11 WHERE ($1 = 0 OR EXISTS (SELECT 1 FROM spokes WHERE id = $1))
			AND (SELECT count(*) FROM sensors WHERE COALESCE(spoke_id, 0) = $1) < $12 RETURNING id`,
			x.SpokeID, x.Name, x.Kind, x.MAC, x.Address, x.Path, x.Field, x.Measures, x.Unit, x.Low, x.High, nodeSensors).Scan(&x.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return badRequest("Nơi này đã có đủ 100 cảm biến.")
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	go a.giveSetupTo(x.SpokeID)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) removeSensor(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var place int64
	err := a.store.db.QueryRow(`DELETE FROM sensors WHERE id = $1 RETURNING COALESCE(spoke_id, 0)`, id).Scan(&place)
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	go a.giveSetupTo(place)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type nearbyDevice struct {
	Address string `json:"address"`
	MAC     string `json:"mac"`
	Maker   string `json:"maker"`
	Camera  string `json:"camera"` // its name here
	Modbus  bool   `json:"modbus"` // it listens where such meters and machines do
}

// nodeDevices lists what is on the network of a place. It takes about 10 seconds.
func (a *app) nodeDevices(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var cards map[string]string
	var networks, modbus []string
	var looking spoke.Group
	defer looking.Wait()
	if id == 0 {
		looking.Go(func() { modbus = spoke.Open(r.Context(), []uint16{502}) })
		if spoke.Wake() {
			sleep(r.Context(), 9*time.Second)
		}
		cards = spoke.ARP()
		for _, p := range spoke.Networks() {
			networks = append(networks, p.Masked().String())
		}
	} else {
		l := hub.get(id)
		if l == nil {
			return errSpokeAway
		}
		looking.Go(func() {
			if reply, err := l.ask(r.Context(), spoke.Call{Do: "open", Ports: []uint16{502}}); err == nil {
				modbus = reply.Open
			}
		})
		hub.lookAt(r.Context(), l, true)
		hub.mu.Lock()
		cards, networks = l.macs, l.networks
		hub.mu.Unlock()
	}
	home := func(ip string) bool { // the table also has what runs in containers on that machine
		at, err := netip.ParseAddr(ip)
		return err == nil && slices.ContainsFunc(networks, func(n string) bool { p, err := netip.ParsePrefix(n); return err == nil && p.Contains(at) })
	}
	cameras, err := a.store.cameras()
	if err != nil {
		return err
	}
	looking.Wait()
	list := []nearbyDevice{}
	for ip, mac := range cards {
		if !sensorAddress(ip) || !home(ip) || !macForm.MatchString(mac) {
			continue
		}
		d := nearbyDevice{Address: ip, MAC: mac, Maker: makerOfCard(mac), Modbus: slices.Contains(modbus, ip+":502")}
		for _, c := range cameras {
			if homeOf(c) == id && plainHost(hostOf(c.URL)) == ip {
				d.Camera = c.Name
			}
		}
		list = append(list, d)
	}
	slices.SortFunc(list, func(x, y nearbyDevice) int {
		return netip.MustParseAddr(x.Address).Compare(netip.MustParseAddr(y.Address))
	})
	writeJSON(w, http.StatusOK, list)
	return nil
}

// nodeNumbers asks a device what it measures.
func (a *app) nodeNumbers(w http.ResponseWriter, r *request) error {
	var in struct{ Address, Path string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	modbus := strings.HasPrefix(in.Path, "modbus:")
	if in.Path != "" && !modbus && !strings.HasPrefix(in.Path, "/") {
		in.Path = "/" + in.Path
	}
	if !sensorAddress(in.Address) || len(in.Path) > 300 {
		return badRequest("Địa chỉ chưa đúng. Ví dụ: 192.168.1.50")
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var found []spoke.Number
	var err error
	if id == 0 {
		found, err = spoke.Numbers(r.Context(), in.Address, in.Path)
	} else {
		l := hub.get(id)
		if l == nil {
			return errSpokeAway
		}
		var reply spoke.Reply
		if reply, err = l.ask(r.Context(), spoke.Call{Do: "numbers", Address: in.Address, Path: in.Path}); err == nil {
			err = json.Unmarshal(reply.Data, &found)
		}
	}
	if modbus && err == nil && len(found) == 0 {
		return apiError{http.StatusUnprocessableEntity, "modbus", "Thiết bị có trả lời Modbus nhưng app chưa biết loại này. Hãy nhập số thanh ghi ghi trong tài liệu của thiết bị."}
	}
	if err != nil || len(found) == 0 {
		slog.Info("a device tells no numbers", "node", id, "err", err)
		if modbus {
			return apiError{http.StatusUnprocessableEntity, "modbus", modbusRefusal(err)}
		}
		return apiError{http.StatusUnprocessableEntity, "numbers", "Chưa đọc được số nào từ thiết bị này. Nó phải trả lời bằng JSON qua HTTP và không hỏi mật khẩu, như thiết bị Shelly và Tasmota."}
	}
	writeJSON(w, http.StatusOK, found)
	return nil
}

// modbusRefusal puts what went wrong in words. A spoke only sends the text of the error.
func modbusRefusal(err error) string {
	switch text := err.Error(); {
	case text == "bad address": // from a spoke that takes it for a web address
		return "Spoke ở nơi này đang chạy bản cũ. Hãy cập nhật rồi thử lại."
	case text == spoke.ErrOddModbus.Error():
		return "Số thanh ghi chưa đúng. Ví dụ: 40101, hoặc 100 và chọn bảng."
	case strings.HasPrefix(text, "modbus: refused with 10"), strings.HasPrefix(text, "modbus: refused with 11"):
		return "Bộ chuyển trả lời nhưng không thấy thiết bị phía sau. Hãy kiểm tra số trạm và dây RS485."
	case strings.HasPrefix(text, "modbus: refused with "):
		return "Thiết bị không có thanh ghi này. Hãy xem lại số và bảng trong tài liệu."
	}
	return "Thiết bị không trả lời Modbus. Hãy kiểm tra Modbus TCP đã bật trên thiết bị và số trạm đã đúng."
}

/* ---------- the page ---------- */

type nodeView struct {
	spokeInfo                // ID 0 is this server
	State     string         `json:"state"` // good, trouble, lost, locked, waiting, or unknown before the first measurement
	Reasons   []string       `json:"reasons"`
	Health    *spoke.Health  `json:"health"`
	Delay     *float64       `json:"delay"`
	Traffic   *float64       `json:"traffic"`
	Checked   int64          `json:"checked"`
	Version   string         `json:"version"` // "" unknown | current | waiting | updating | failed
	Failure   string         `json:"failure"` // of the last update, in the program's own words
	System    *nodeSystem    `json:"system"`  // nil when it is not ours: a computer, or this server
	Setup     string         `json:"setup"`   // given | waiting | failed
	SetupAt   int64          `json:"setupAt"`
	Alone     *aloneState    `json:"alone"`  // nil when that is not known now
	Finder    *spoke.Finding `json:"finder"` // finding people while alone; nil unless that is on and the spoke told
}

type nodeSystem struct {
	Built   int64  `json:"built"`
	Version string `json:"version"`
	Failure string `json:"failure"`
}

func (a *app) listNodes(w http.ResponseWriter, r *request) error {
	now := time.Now()
	spokes, err := a.spokeList()
	if err != nil {
		return err
	}
	programs, systems, err := a.programs(now)
	if err != nil {
		return err
	}
	sensors, err := a.store.sensors()
	if err != nil {
		return err
	}
	byItself, err := a.updatesByItself()
	if err != nil {
		return err
	}
	cameras, err := a.store.cameras()
	if err != nil {
		return err
	}
	view := func(s spokeInfo, v nodeVitals) nodeView {
		n := nodeView{spokeInfo: s, State: "unknown", Reasons: []string{}, Setup: "waiting"}
		if !v.at.IsZero() {
			n.State, n.Health, n.Delay, n.Traffic, n.Checked = "good", v.health, v.delay, v.traffic, v.at.Unix()
		}
		for _, text := range v.wrong() {
			n.State, n.Reasons = "trouble", append(n.Reasons, said(w, text))
		}
		return n
	}
	a.nodes.mu.Lock()
	started := a.nodes.started
	a.nodes.mu.Unlock()
	host, _ := os.Hostname()
	mine := spokeInfo{Online: true, Host: host, OS: "linux", Networks: []string{}, Cameras: len(camerasIn(cameras, 0)), Since: started.Unix(), LastSeen: now.Unix()}
	for _, p := range spoke.Networks() {
		mine.Networks = append(mine.Networks, p.Masked().String())
	}
	list := []nodeView{view(mine, a.hubVitals())}
	list[0].Version, list[0].Setup = "current", "given"
	for _, s := range spokes {
		l := hub.get(s.ID)
		var v nodeVitals
		if l != nil {
			v = l.vitalsNow()
		}
		n := view(s, v)
		switch {
		case s.JoinedAt == 0:
			n.State = "waiting"
		case s.LockedAt > 0:
			n.State = "locked"
		case l == nil:
			n.State = "lost"
		}
		if l != nil {
			hub.mu.Lock()
			if n.SetupAt = l.setup.at.Unix(); l.setup.failed != "" {
				n.Setup = "failed"
			} else if !l.setup.at.IsZero() {
				alone := l.setup.alone // written again under the lock while this is being sent
				n.Setup, n.Alone = "given", &alone
			}
			hub.mu.Unlock()
		}
		if rules, err := a.store.policyFor(s.ID); err == nil && rules.Keep && v.health != nil {
			n.Finder = v.health.Finder
		}
		if n.Setup == "waiting" {
			n.SetupAt = 0
		}
		if i := slices.IndexFunc(programs, func(p nodeProgram) bool { return p.id == s.ID }); i >= 0 {
			if n.Version = programs[i].version; n.Version == "failed" {
				n.Failure = programs[i].try.Error
			}
			if x := systems[i]; x.sum != "" {
				n.System = &nodeSystem{Version: x.version}
				if n.System.Built, _ = strconv.ParseInt(x.sum, 10, 64); x.version == "failed" {
					n.System.Failure = x.try.Error
				}
			}
		}
		list = append(list, n)
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": list, "sensors": sensors, "byItself": byItself})
	return nil
}

type nodePoint struct {
	At          int64    `json:"at"`
	CPU         *float64 `json:"cpu"`
	Memory      *float64 `json:"memory"`
	Temperature *float64 `json:"temperature"`
	Delay       *float64 `json:"delay"`
	Traffic     *float64 `json:"traffic"`
}

type sensorPoint struct {
	At    int64    `json:"at"`
	Value *float64 `json:"value"`
	Up    float64  `json:"up"` // share of the readings in which it answered
}

// nodeHistory gives the lines of one node and of what it watches.
func (a *app) nodeHistory(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	period := 24 * time.Hour
	if r.URL.Query().Get("days") == "7" {
		period = sampleRetention
	}
	now := time.Now()
	from, step := now.Add(-period).Unix(), int64(period/time.Second)/monitorPoints
	rows, err := a.store.db.QueryContext(r.Context(), `SELECT $2::BIGINT + (at - $2) / $3 * $3 AS slot, avg(cpu), avg(memory), avg(temperature), avg(delay), avg(traffic)
		FROM node_samples WHERE spoke_id IS NOT DISTINCT FROM NULLIF($1::BIGINT, 0) AND at >= $2 GROUP BY slot ORDER BY slot`, id, from, step)
	if err != nil {
		return err
	}
	defer rows.Close()
	points := []nodePoint{}
	for rows.Next() {
		var p nodePoint
		if err := rows.Scan(&p.At, &p.CPU, &p.Memory, &p.Temperature, &p.Delay, &p.Traffic); err != nil {
			return err
		}
		points = append(points, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	readings, err := a.store.db.QueryContext(r.Context(), `SELECT x.sensor_id, $2::BIGINT + (x.at - $2) / $3 * $3 AS slot, avg(x.value), avg((x.state <> 'silent')::INT)::DOUBLE PRECISION
		FROM sensor_readings x JOIN sensors s ON s.id = x.sensor_id WHERE s.spoke_id IS NOT DISTINCT FROM NULLIF($1::BIGINT, 0) AND x.at >= $2 GROUP BY x.sensor_id, slot ORDER BY slot`, id, from, step)
	if err != nil {
		return err
	}
	defer readings.Close()
	sensors := map[int64][]sensorPoint{}
	for readings.Next() {
		var id int64
		var p sensorPoint
		if err := readings.Scan(&id, &p.At, &p.Value, &p.Up); err != nil {
			return err
		}
		sensors[id] = append(sensors[id], p)
	}
	if err := readings.Err(); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": from, "until": now.Unix(), "points": points, "sensors": sensors})
	return nil
}
