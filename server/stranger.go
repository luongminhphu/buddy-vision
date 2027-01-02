package main

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// Somebody the app can't name: a stranger, or one of the household it could not make out. Flows with the trigger "stranger" hear
// of both, unless they ask for a face seen well. Those that wait until somebody lingers also have the camera looked at now and
// then, because a person who stands still is no movement.

const (
	backWithin  = 15 * time.Minute // the same person may leave the picture for so long
	neverEmpty  = 5 * time.Minute  // when nobody is told apart, as at night, somebody unknown has to be there all the time
	longestStay = 2 * time.Hour
	lookAgain   = 2 * time.Minute
)

// unknownSeen is one sighting of somebody without a name.
type unknownSeen struct {
	camera           string
	at, group, event int64
}

// unknowns lists them from new to old, for one camera or for "" all.
func (s *store) unknowns(cameraID string, since time.Time) ([]unknownSeen, error) {
	rows, err := s.db.Query(`SELECT camera_id, at, group_id, event_id FROM people WHERE subject_id IS NULL AND at >= $1 AND ($2 = '' OR camera_id = $2) ORDER BY at DESC, id DESC`, since.Unix(), cameraID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []unknownSeen
	for rows.Next() {
		var x unknownSeen
		if err := rows.Scan(&x.camera, &x.at, &x.group, &x.event); err != nil {
			return nil, err
		}
		list = append(list, x)
	}
	return list, rows.Err()
}

// stayed tells how long somebody of an event has been around its camera.
func stayed(seen []unknownSeen, cameraID string, event, at int64) time.Duration {
	since := at
	back := func(most time.Duration, counts func(unknownSeen) bool) {
		last := at
		for _, x := range seen {
			if x.camera != cameraID || x.at > at || !counts(x) {
				continue
			}
			if last-x.at > int64(most.Seconds()) {
				break
			}
			last = x.at
		}
		since = min(since, last)
	}
	back(neverEmpty, func(unknownSeen) bool { return true })
	for _, x := range seen {
		if x.event == event {
			back(backWithin, func(y unknownSeen) bool { return y.group == x.group })
		}
	}
	return time.Duration(at-since) * time.Second
}

// unknownPerson starts the flows about strangers. clear: a face was seen well and is nobody's.
func (a *app) unknownPerson(ctx context.Context, e event, clear bool) {
	defer spoke.Caught()
	if a.hidden(e.CameraID) != nil {
		return
	}
	known, err := a.store.knownFaces(household)
	if err != nil {
		slog.Error("faces", "err", err)
		return
	}
	if len(known) == 0 { // with nobody to compare with, everyone would be a stranger
		return
	}
	at := time.Unix(e.At, 0)
	seen, err := a.store.unknowns(e.CameraID, at.Add(-longestStay-backWithin))
	if err != nil {
		slog.Error("people", "err", err) // the flows that don't wait still have to hear of it
	}
	a.automate(occurrence{kind: "stranger", cameraID: e.CameraID, sees: "person", eventID: e.ID, clear: clear, stayed: stayed(seen, e.CameraID, e.ID, e.At), at: at})
	a.keepLooking(ctx, e.CameraID, lookAgain)
}

// lingers tells whether a flow waits for somebody to stay around this camera now.
func (a *app) lingers(cameraID string, now time.Time) bool {
	list, err := a.store.automations()
	if err != nil {
		slog.Error("automations", "err", err)
		return false
	}
	list = slices.DeleteFunc(list, func(x automation) bool { return !x.Enabled || x.When.Kind != "stranger" || x.When.Stays == 0 })
	if len(list) == 0 {
		return false
	}
	areas, err := a.store.areas()
	if err != nil {
		slog.Error("automations", "err", err)
		return false
	}
	return slices.ContainsFunc(list, func(x automation) bool {
		return x.fits(occurrence{kind: "stranger", cameraID: cameraID, clear: true, stayed: longestStay, at: now}, areas)
	})
}

// keepLooking looks at a camera until the unknown person has been gone for a while. Whoever is there is noticed as if the camera had said so.
func (a *app) keepLooking(ctx context.Context, cameraID string, every time.Duration) {
	if _, on := a.people.lingering.LoadOrStore(cameraID, true); on {
		return
	}
	defer a.people.lingering.Delete(cameraID)
	for a.lingers(cameraID, time.Now()) && sleep(ctx, every) {
		seen, err := a.store.unknowns(cameraID, time.Now().Add(-backWithin))
		if err != nil || len(seen) == 0 || !a.findsPeople(cameraID) || a.hidden(cameraID) != nil {
			return
		}
		if time.Since(time.Unix(seen[0].at, 0)) < every/2 { // the camera tells by itself
			continue
		}
		conn, err := a.conn(ctx, cameraID)
		if err != nil {
			continue // it may come back
		}
		picture, _, err := conn.snapshot(ctx)
		if err != nil {
			continue
		}
		got, err := a.people.see(picture, 0, 0)
		if err == nil && slices.ContainsFunc(got.People, func(p personSeen) bool { return p.Height >= personLeast }) {
			a.noticed(ctx, cameraID, "person")
		}
	}
}
