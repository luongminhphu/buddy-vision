package main

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// What a spoke needs to work alone while it is cut off, and what it did meanwhile. The other half is spoke/alone.go.

// aloneFlow is the part of a flow that one home can do by itself: a camera or a sensor there notices something, or the
// clock says so, and a light or a siren there goes on. Everything that needs this server is left out, and with it flows that ask for it.
func (h flowHome) aloneFlow(x automation, home int64, cameras []string) (f spoke.Flow, ok bool) {
	if !x.Enabled || h.problem(x) != "" {
		return f, false
	}
	f = spoke.Flow{ID: x.ID, Cameras: []string{}, Rest: int64(x.gap() / time.Second)}
	switch t := x.When; t.Kind {
	case "seen":
		for _, id := range cameras {
			if t.looksAt(id, h.areas) {
				f.Cameras = append(f.Cameras, id)
			}
		}
		for _, kind := range eventKinds {
			if matchesKind(t.Sees, kind) {
				f.Sees = append(f.Sees, kind)
			}
		}
		if len(f.Cameras) == 0 {
			return f, false
		}
	case "sensor":
		for _, x := range h.sensors {
			if x.SpokeID == home && slices.Contains(t.Sensors, x.ID) {
				f.Sensors = append(f.Sensors, x.ID)
			}
		}
		if f.Becomes = t.Becomes; len(f.Sensors) == 0 {
			return f, false
		}
	case "time":
		f.At, f.Days = t.At, t.Days
	default:
		return f, false
	}
	for _, c := range x.Ifs {
		switch c.Kind {
		case "hours":
			f.Hours = append(f.Hours, spoke.Hours{From: c.From, To: c.To, Days: c.Days})
		case "gap":
		default:
			return f, false
		}
	}
	for _, s := range x.Skips {
		f.Skips = append(f.Skips, spoke.Span{From: s.From, Until: s.Until})
	}
	for _, t := range x.Thens {
		if t.Kind == "switch" {
			f.Switches = h.aloneSwitch(f.Switches, t.Gadget, t.Seconds, t.Level, home, cameras)
		}
	}
	return f, len(f.Switches) > 0
}

// aloneIn: one at the gateway of that home, or on a camera that it can reach by itself.
func (g gadget) aloneIn(home int64, cameras []string) bool {
	return g.Kind != "lock" && (g.Device != "" && g.Node == home || g.Device == "" && slices.Contains(cameras, g.CameraID))
}

func (h flowHome) aloneSwitch(list []spoke.Switch, id, seconds int64, level *int, home int64, cameras []string) []spoke.Switch {
	if slices.ContainsFunc(h.gadgets, func(g gadget) bool { return g.ID == id && g.aloneIn(home, cameras) }) {
		list = append(list, spoke.Switch{Gadget: id, Seconds: seconds, Level: level})
	}
	return list
}

// aloneCameras are those that a home can listen to by itself, still without their passwords.
func (h flowHome) aloneCameras(home int64) (list []spoke.Camera, ids []string) {
	for _, c := range h.cameras {
		u, err := url.Parse(c.URL)
		if err != nil || isRTSP(c.URL) || homeOf(c) != home || h.covers[c.ID] != nil {
			continue
		}
		u.Host = strings.Replace(u.Host, u.Hostname(), plainHost(u.Hostname()), 1)
		list, ids = append(list, spoke.Camera{ID: c.ID, URL: u.String(), MAC: c.MAC, Username: c.Username}), append(ids, c.ID)
	}
	return list, ids
}

// addAlone fills in what a home gets only with the admin's word, see homeRules.Keep: the accounts of its cameras are in it.
func (a *app) addAlone(id int64, setup *spoke.Setup) error {
	h, err := a.flowHome()
	if err != nil {
		return err
	}
	list, err := a.store.automations()
	if err != nil {
		return err
	}
	watches, err := a.store.watches()
	if err != nil {
		return err
	}
	var ids []string
	_, setup.Zone = time.Now().Zone()
	setup.Cameras, ids = h.aloneCameras(id)
	people, err := a.store.peopleSetup()
	if err != nil {
		return err
	}
	for i := range setup.Cameras {
		setup.Cameras[i].People = people.On && !slices.Contains(people.Off, setup.Cameras[i].ID)
		c, err := a.store.camera(setup.Cameras[i].ID)
		if err != nil {
			return err
		}
		setup.Cameras[i].Password = c.Password
	}
	for _, x := range list {
		if f, ok := h.aloneFlow(x, id, ids); ok {
			setup.Flows = append(setup.Flows, f)
		}
	}
	for _, w := range watches {
		if w.Kind != "person" || !w.Enabled || !slices.Contains(ids, w.CameraID) {
			continue
		}
		f := spoke.Flow{ID: -w.ID, Cameras: []string{w.CameraID}, Sees: peopleKinds, Hours: []spoke.Hours{{From: w.From, To: w.To}}, Rest: int64(leastGap / time.Second)}
		for _, x := range w.Switches {
			f.Switches = h.aloneSwitch(f.Switches, x.Gadget, x.Seconds, nil, id, ids)
		}
		if len(f.Switches) > 0 {
			setup.Flows = append(setup.Flows, f)
		}
	}
	for _, g := range h.gadgets {
		if g.aloneIn(id, ids) {
			setup.Gadgets = append(setup.Gadgets, spoke.Gadget{ID: g.ID, Camera: g.CameraID, Device: g.Device, Option: g.Option, On: g.On, Off: g.Off, IsOn: g.IsOn, OffAt: g.OffAt, At: g.SwitchedAt, Curtain: g.Kind == "curtain", Sure: g.Sure})
		}
	}
	return nil
}

// markAlone notes which flows go on while a home is cut off.
func (a *app) markAlone(h flowHome, list []automation) error {
	common, own, err := a.store.rules()
	if err != nil {
		return err
	}
	done := map[int64]bool{0: true}
	homes := []int64{}
	for _, c := range h.cameras {
		homes = append(homes, homeOf(c))
	}
	for _, x := range h.sensors {
		homes = append(homes, x.SpokeID)
	}
	for _, g := range h.gadgets {
		homes = append(homes, g.Node)
	}
	for _, home := range homes {
		if done[home] {
			continue
		}
		done[home] = true
		rules, ok := own[home]
		if !ok {
			rules = common
		}
		l := hub.get(home)
		hub.mu.Lock()
		old := l != nil && !l.follows
		hub.mu.Unlock()
		if !rules.Keep || old {
			continue
		}
		_, ids := h.aloneCameras(home)
		for i := range list {
			if _, ok := h.aloneFlow(list[i], home, ids); ok {
				list[i].Alone = true
			}
		}
	}
	return nil
}

const lateFailed = "Spoke chưa bật được đèn hoặc còi lúc mất mạng."

// saveLateRun writes down what a home did alone, and takes over what it left switched on. isNew: it wasn't sent before.
func (a *app) saveLateRun(e lateEvent, home int64, here []string, now time.Time) (isNew bool, err error) {
	gadgets, err := a.store.gadgets()
	if err != nil {
		return false, err
	}
	for _, x := range e.Run.Switched {
		if !slices.ContainsFunc(gadgets, func(g gadget) bool { return g.ID == x.Gadget && g.aloneIn(home, here) }) {
			continue
		}
		// It is switched off once more when that is past already: one command too many is better than a siren that goes on.
		if _, err := a.store.db.Exec(`UPDATE gadgets SET is_on = TRUE, off_at = $1, switched_at = $2 WHERE id = $3 AND switched_at < $2`,
			min(max(x.OffAt, now.Unix()), now.Add(maxLight*time.Second).Unix()), e.At, x.Gadget); err != nil {
			return false, err
		}
	}
	if e.Run.Flow <= 0 { // a reminder keeps no list of its runs
		return false, nil
	}
	failed, camera := "", ""
	if e.Run.Failed {
		failed = lateFailed
	}
	if slices.Contains(here, e.Camera) {
		camera = a.cameraName(e.Camera)
	}
	var id int64
	err = a.store.db.QueryRow(`INSERT INTO automation_runs (automation_id, at, about, failed, late_key) SELECT id, $2, $3, $4, $5 FROM automations WHERE id = $1
		ON CONFLICT (automation_id, late_key) WHERE late_key IS NOT NULL DO NOTHING RETURNING id`, e.Run.Flow, e.At, camera, failed, e.Key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err == nil {
		slog.Info("a home ran a flow alone", "id", e.Run.Flow, "at", e.At, "failed", e.Run.Failed)
	}
	return err == nil, err
}
