package main

import (
	"encoding/json"
	"math"
	"net/http"
	"slices"
)

// houseMap is the scanned home and where the cameras stand in it, in metres with Y up, which
// is how RoomPlan reports a scan.
type houseMap struct {
	Surfaces []surface `json:"surfaces"`
	Pins     []pin     `json:"pins"`
}

type surface struct {
	Kind      string      `json:"kind"` // wall | door | window | opening | floor | object
	Size      [3]float64  `json:"size"`
	Transform [16]float64 `json:"transform"` // 4x4, column by column
}

type pin struct {
	CameraID string  `json:"cameraId"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	Z        float64 `json:"z"`
	Heading  float64 `json:"heading"` // degrees around Y
	View     float64 `json:"view"`    // horizontal field of view in degrees
	Range    float64 `json:"range"`   // how far it sees, in metres
}

const maxSurfaces = 2000

func (m houseMap) valid() bool {
	within := func(limit float64, values ...float64) bool {
		return !slices.ContainsFunc(values, func(v float64) bool { return math.Abs(v) > limit })
	}
	for _, s := range m.Surfaces {
		if !slices.Contains([]string{"wall", "door", "window", "opening", "floor", "object"}, s.Kind) ||
			!within(1000, s.Size[:]...) || !within(1000, s.Transform[:]...) {
			return false
		}
	}
	for _, p := range m.Pins {
		if !within(1000, p.X, p.Y, p.Z) || !within(360, p.Heading) || p.View < 1 || p.View > 360 || p.Range <= 0 || p.Range > 200 {
			return false
		}
	}
	return len(m.Surfaces) <= maxSurfaces && len(m.Pins) <= 200
}

func (a *app) getMap(w http.ResponseWriter, r *request) error {
	raw, err := a.store.houseMap()
	if err != nil {
		return err
	}
	m := houseMap{Surfaces: []surface{}, Pins: []pin{}}
	if raw != nil {
		if err := json.Unmarshal(raw, &m); err != nil {
			return err
		}
	}
	cameras, err := a.store.cameras()
	if err != nil {
		return err
	}
	m.Pins = slices.DeleteFunc(m.Pins, func(p pin) bool {
		return !r.scope.sees(p.CameraID) || !slices.ContainsFunc(cameras, func(c camera) bool { return c.ID == p.CameraID })
	})
	writeJSON(w, http.StatusOK, m)
	return nil
}

func (a *app) putMap(w http.ResponseWriter, r *request) error {
	var m houseMap
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&m); err != nil || !m.valid() {
		return badRequest("Bản đồ nhà không hợp lệ hoặc quá lớn.")
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := a.store.saveHouseMap(raw); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
