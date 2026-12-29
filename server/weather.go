package main

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Rain and sun as something a flow can wait for. They are recognised in rain.go and sun.go; this only passes it on.

const (
	rainComes = "rain"
	sunComes  = light
	sunAgain  = 30 * time.Minute // the same news about one place, when a look back judges the last pictures anew
)

var weatherStates = []string{rainComes, light, shade}

// weatherSpot is a place whose weather is known: washing that is watched for rain, or an area drawn for the sun.
type weatherSpot struct {
	ID       string `json:"id"` // rain/<watch> or sun/<camera>/<name>
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	CameraID string `json:"cameraId"`
	Enabled  bool   `json:"enabled"`
	cameras  []string
}

func rainSpot(watch int64) string        { return "rain/" + strconv.FormatInt(watch, 10) }
func sunSpot(camera, name string) string { return "sun/" + camera + "/" + name }

func (s *store) spots() ([]weatherSpot, error) {
	list := []weatherSpot{}
	watches, err := s.watches()
	if err != nil {
		return nil, err
	}
	for _, w := range watches {
		if w.Kind == "laundry" {
			x := weatherSpot{ID: rainSpot(w.ID), Kind: rainComes, Name: w.Name, CameraID: w.CameraID, Enabled: w.Enabled, cameras: []string{w.CameraID}}
			if w.FromCameraID != "" {
				x.cameras = append(x.cameras, w.FromCameraID)
			}
			list = append(list, x)
		}
	}
	rows, err := s.db.Query(`SELECT camera_id, a.name FROM sun_areas a JOIN cameras c ON c.id = camera_id WHERE c.environment <> 'indoor' ORDER BY c.name, camera_id, position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		x := weatherSpot{Kind: light, Enabled: true}
		if err := rows.Scan(&x.CameraID, &x.Name); err != nil {
			return nil, err
		}
		x.ID, x.cameras = sunSpot(x.CameraID, x.Name), []string{x.CameraID}
		list = append(list, x)
	}
	return list, rows.Err()
}

// listSpots gives each person those they may see every camera of.
func (a *app) listSpots(w http.ResponseWriter, r *request) error {
	list, err := a.store.spots()
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, slices.DeleteFunc(list, func(x weatherSpot) bool { return !r.scope.sees(x.cameras...) }))
	return nil
}

func (h flowHome) spotsOf(t trigger) (list []weatherSpot) {
	for _, x := range h.spots {
		if slices.Contains(t.Spots, x.ID) {
			list = append(list, x)
		}
	}
	return list
}

// goodSpots tells whether the places are of the sort that gets into that state.
func goodSpots(t trigger) bool {
	sort := map[string]string{rainComes: "rain/", light: "sun/", shade: "sun/"}[t.Becomes]
	return len(t.Spots) > 0 && len(t.Spots) <= 100 && !slices.ContainsFunc(t.Spots, func(id string) bool { return !strings.HasPrefix(id, sort) })
}

/* ---------- sun coming and going ---------- */

type sunTurn struct {
	at time.Time
	to string // light or shade
}

// sunTurns finds when a place got sun or lost it. Two pictures in a row must agree, clouds say nothing, and every day begins without sun.
func sunTurns(frames []sunFrame, states []string) (list []sunTurn) {
	day, now, maybe := "", shade, ""
	for i, state := range states {
		if d := frames[i].at.Format(time.DateOnly); d != day {
			day, now, maybe = d, shade, ""
		}
		switch {
		case state == "":
		case state == now:
			maybe = ""
		case state == maybe:
			now, maybe = state, ""
			list = append(list, sunTurn{frames[i].at, state})
		default:
			maybe = state
		}
	}
	return list
}

// sunSince learns a camera's areas again and lists when each got sun or lost it, by name.
func (a *app) sunSince(ctx context.Context, camera string, now time.Time) (map[string][]sunTurn, time.Time, error) {
	select { // see writeSun
	case a.learning <- struct{}{}:
		defer func() { <-a.learning }()
	case <-ctx.Done():
		return nil, time.Time{}, ctx.Err()
	}
	areas, err := a.store.sunAreas(camera)
	if err != nil {
		return nil, time.Time{}, err
	}
	frames, err := a.store.sunFrames(camera, now.Add(-sunKeep))
	if err != nil || len(frames) == 0 {
		return nil, time.Time{}, err
	}
	learnSun(frames, areas, now)
	turns := map[string][]sunTurn{}
	for _, x := range areas {
		turns[x.Name] = sunTurns(frames, x.states)
	}
	return turns, frames[len(frames)-1].at, nil
}

// tellSun starts the flows that wait for sun or shade at a camera which was just looked at. told is when each piece of news was last passed on.
func (a *app) tellSun(ctx context.Context, camera string, now time.Time, told map[string]time.Time) {
	list, err := a.store.automations()
	if err != nil {
		slog.Error("sun", "err", err)
		return
	}
	if !slices.ContainsFunc(list, func(x automation) bool {
		return x.Enabled && x.When.Kind == "weather" && slices.ContainsFunc(x.When.Spots, func(id string) bool { return strings.HasPrefix(id, sunSpot(camera, "")) })
	}) {
		return // looking back over two weeks takes half a second
	}
	turns, last, err := a.sunSince(ctx, camera, now)
	if err != nil {
		slog.Error("sun", "camera", camera, "err", err)
		return
	}
	for name, all := range turns {
		if len(all) == 0 || !all[len(all)-1].at.Equal(last) {
			continue
		}
		o := occurrence{kind: "weather", cameraID: camera, spot: sunSpot(camera, name), becomes: all[len(all)-1].to, name: name, at: now}
		if key := o.becomes + " " + o.spot; now.Sub(told[key]) >= sunAgain {
			told[key] = now
			go a.automate(o)
		}
	}
}

// pastWeather goes through the rain alerts and the pictures that are still kept.
func (a *app) pastWeather(ctx context.Context, t trigger, since, now time.Time) (list []pastOccurrence, err error) {
	h := flowHome{}
	if h.spots, err = a.store.spots(); err != nil {
		return nil, err
	}
	turns := map[string]map[string][]sunTurn{}
	for _, x := range h.spotsOf(t) {
		add := func(at time.Time, becomes string) {
			list = append(list, pastOccurrence{occurrence: occurrence{kind: "weather", cameraID: x.CameraID, spot: x.ID, becomes: becomes, name: x.Name, at: at}, camera: a.cameraName(x.CameraID)})
		}
		if x.Kind == rainComes {
			rows, err := a.store.db.Query(`SELECT at FROM alerts WHERE watch_id = $1 AND at >= $2`, strings.TrimPrefix(x.ID, "rain/"), since.Unix())
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			for rows.Next() {
				var at int64
				if err := rows.Scan(&at); err != nil {
					return nil, err
				}
				add(time.Unix(at, 0), rainComes)
			}
			if err := rows.Err(); err != nil {
				return nil, err
			}
			continue
		}
		if turns[x.CameraID] == nil {
			if turns[x.CameraID], _, err = a.sunSince(ctx, x.CameraID, now); err != nil {
				return nil, err
			}
		}
		for _, turn := range turns[x.CameraID][x.Name] {
			if !turn.at.Before(since) {
				add(turn.at, turn.to)
			}
		}
	}
	slices.SortFunc(list, func(x, y pastOccurrence) int { return x.at.Compare(y.at) })
	return list, nil
}
