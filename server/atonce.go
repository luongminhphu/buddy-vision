package main

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// A flow that only switches devices of this machine's gateway, with no condition, is decided from memory where the reading
// arrives: the order goes first, and the reading, the run and off_at are written right after. Every other flow goes the
// ordinary way, see automations.go.

// edgeKept is longer than a reading may still start a flow, see turnFresh.
const edgeKept = 10 * time.Minute

type edge struct{ flow, sensor, at int64 }

type atOnce struct {
	reading sync.Mutex // one learning at a time, so that the later edit is the one that stays
	mu      sync.Mutex
	flows   []automation
	gadgets map[int64]gadget
	sensors map[int64]sensor // those of this machine
	taken   map[edge]bool    // the readings that went this way, so that the ordinary way leaves them
}

// relearn takes the flows from the database. Whoever changes a flow, a gadget or a sensor calls it before answering that
// it is saved. Where it can't be read, nothing goes this way.
func (a *app) relearn() {
	q := &a.atOnce
	q.reading.Lock()
	defer q.reading.Unlock()
	flows, gadgets, sensors := []automation(nil), map[int64]gadget{}, map[int64]sensor{}
	err := func() error {
		all, err := a.store.gadgets()
		if err != nil {
			return err
		}
		for _, g := range all {
			gadgets[g.ID] = g
		}
		watched, err := a.store.sensors()
		if err != nil {
			return err
		}
		for _, x := range watched {
			if x.SpokeID == 0 {
				sensors[x.ID] = x
			}
		}
		flows, err = a.store.automations()
		return err
	}()
	if err != nil {
		slog.Error("automations", "err", err)
		flows = nil
	}
	flows = slices.DeleteFunc(flows, func(x automation) bool {
		return !x.Enabled || x.When.Kind != "sensor" || len(x.Ifs) > 0 || len(x.Thens) == 0 ||
			!slices.ContainsFunc(x.When.Sensors, func(id int64) bool { _, here := sensors[id]; return here }) ||
			slices.ContainsFunc(x.Thens, func(t action) bool {
				g, ok := gadgets[t.Gadget]
				return t.Kind != "switch" || !ok || !g.sentFirst(a.nodes.station.OwnThing)
			})
	})
	q.mu.Lock()
	defer q.mu.Unlock()
	q.flows, q.gadgets, q.sensors = flows, gadgets, sensors
}

// sentFirst says whether this one may be switched on before that is written down. Of sirens only one that our own driver
// sounds may: it ends by itself. Any other, such as a plain plug or one behind MQTT, has nothing but off_at to end it.
func (g gadget) sentFirst(own func(string) bool) bool {
	return g.Device != "" && g.Node == 0 && g.Kind != "lock" && g.Kind != "curtain" && (g.Kind != "siren" || strings.HasPrefix(g.Option, "alarm") && own(g.Device))
}

// atOnceFor is called by the station the moment a sensor of this machine gets into another state. It must not wait.
func (a *app) atOnceFor(sensorID int64, state string, value *float64, at int64) {
	q := &a.atOnce
	q.mu.Lock()
	defer q.mu.Unlock()
	x, here := q.sensors[sensorID]
	if !here {
		return
	}
	o := x.turned(state, value, time.Unix(at, 0))
	for _, x := range q.flows {
		key := edge{x.ID, sensorID, at}
		if !x.fits(o, nil) { // the station tells each start once: a second reading of the same is none
			continue
		}
		if q.taken == nil {
			q.taken = map[edge]bool{}
		}
		for old := range q.taken {
			if old.at < at-int64(edgeKept/time.Second) {
				delete(q.taken, old)
			}
		}
		q.taken[key] = true
		targets := make([]gadget, len(x.Thens))
		for i, t := range x.Thens {
			targets[i] = q.gadgets[t.Gadget]
			targets[i].set = t.level()
		}
		go a.switchAtOnce(x, o, targets)
	}
}

// went says whether this start of the flow was taken care of already.
func (a *app) went(flow int64, o occurrence) bool {
	a.atOnce.mu.Lock()
	defer a.atOnce.mu.Unlock()
	return o.kind == "sensor" && a.atOnce.taken[edge{flow, o.sensorID, o.at.Unix()}]
}

func (a *app) switchAtOnce(x automation, o occurrence, targets []gadget) {
	defer spoke.Caught()
	ctx, cancel := context.WithTimeout(context.Background(), gadgetWait)
	defer cancel()
	failures := make([]error, len(targets))
	var wg spoke.Group
	for i, g := range targets {
		seconds := x.Thens[i].Seconds
		if g.Kind == "siren" {
			seconds = min(seconds, maxSiren)
		}
		offAt := int64(0)
		if seconds > 0 {
			offAt = o.at.Unix() + seconds
		}
		wg.Go(func() {
			// Written beside the order, not after its answer, so that only one commit is between "on" and its end.
			// Where the database is away for a moment it is tried again: off_at switches it off.
			var ours int64
			var kept spoke.Group
			kept.Go(func() {
				stored(func() error {
					// not over somebody who wants it on for longer, or switched it since
					res, err := a.store.db.Exec(`UPDATE gadgets SET off_at = $1, is_on = TRUE, switched_at = $2 WHERE id = $3 AND switched_at <= $2 AND NOT (is_on AND off_at = 0)`, offAt, o.at.Unix(), g.ID)
					if err == nil {
						ours, _ = res.RowsAffected()
					}
					return err
				})
			})
			failures[i] = a.send(ctx, g, g.On)
			kept.Wait()
			if ours != 0 {
				stored(func() error { return a.switched(g, true, failures[i], o.at) })
			}
		})
	}
	wg.Wait()
	var run int64
	stored(func() (err error) {
		run, err = a.store.claimRun(x, o, "")
		return err
	})
	if run == 0 || !slices.ContainsFunc(failures, func(err error) bool { return err != nil }) {
		return
	}
	var failed []string
	for _, err := range failures {
		if err != nil {
			slog.Warn("automation failed", "id", x.ID, "do", "switch", "err", err)
			failed = append(failed, switchFailed)
		}
	}
	stored(func() error {
		_, err := a.store.db.Exec(`UPDATE automation_runs SET failed = $1 WHERE id = $2`, strings.Join(failed, "\n"), run)
		return err
	})
}

// stored writes, and tries again for two minutes where that fails.
// A power cut between an order and its commit: the database holds the old state, so the same report is a turn again after
// the start and "on" is said once more, which is the same as once. Only then does the light get its off_at back.
// shortcut: until that report comes again it stays on with no time limit; write off_at first if that matters more than speed.
func stored(write func() error) {
	var err error
	for _, wait := range []time.Duration{0, time.Second, 5 * time.Second, 30 * time.Second, 90 * time.Second} {
		time.Sleep(wait)
		if err = write(); err == nil {
			return
		}
	}
	slog.Error("a switch that was made is not written down", "err", err)
}
