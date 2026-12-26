package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
)

// houseMap is the scanned home and where the cameras stand in it, in metres with Y up, which
// is how RoomPlan reports a scan.
type houseMap struct {
	Surfaces []surface `json:"surfaces"`
	Pins     []pin     `json:"pins"`
	Scans    []scan    `json:"scans,omitempty"` // nil from an iPhone app that does not know them
}

// scan places a 3D scan made with a phone. The model itself is kept apart, in the scans table.
type scan struct {
	ID   int64      `json:"id"`
	Name string     `json:"name"`
	X    float64    `json:"x"`
	Y    float64    `json:"y"` // height of its floor
	Z    float64    `json:"z"`
	Turn float64    `json:"turn"` // degrees around Y
	Min  [3]float64 `json:"min"`  // the box around the model before it is placed
	Max  [3]float64 `json:"max"`
	Cut  float64    `json:"cut"` // hides what is higher above its floor, 0 shows everything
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

const (
	maxSurfaces = 2000
	maxScans    = 20
	maxScanSize = 40 << 20
)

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
	for _, s := range m.Scans {
		if s.ID <= 0 || s.Name == "" || len(s.Name) > 200 || !within(1000, s.X, s.Y, s.Z, s.Cut) || !within(360, s.Turn) || !within(1000, s.Min[:]...) || !within(1000, s.Max[:]...) {
			return false
		}
	}
	return len(m.Scans) <= maxScans && len(m.Surfaces) <= maxSurfaces && len(m.Pins) <= 200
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
	if !r.scope.all {
		m.Scans = nil // a scan shows every room it covers, also those whose cameras this person may not see
	}
	writeJSON(w, http.StatusOK, m)
	return nil
}

func (a *app) putMap(w http.ResponseWriter, r *request) error {
	var m houseMap
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&m); err != nil || !m.valid() {
		return badRequest("Bản đồ nhà không hợp lệ hoặc quá lớn.")
	}
	if m.Scans == nil {
		old, err := a.store.houseMap()
		if err != nil {
			return err
		}
		var kept houseMap
		if old != nil {
			if err := json.Unmarshal(old, &kept); err != nil {
				return err
			}
		}
		m.Scans = kept.Scans
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := a.store.saveHouseMap(raw); err != nil {
		return err
	}
	ids := []int64{}
	for _, s := range m.Scans {
		ids = append(ids, s.ID)
	}
	if err := a.store.dropScansExcept(ids); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// addScan keeps a model that the browser has already straightened and made smaller. It shows up
// once a saved map names it.
func (a *app) addScan(w http.ResponseWriter, r *request) error {
	raw, err := io.ReadAll(r.Body) // logRequests limits the size
	if tooBig := (*http.MaxBytesError)(nil); errors.As(err, &tooBig) {
		return badRequest("Mô hình quá lớn. Hãy quét từng tầng hoặc xuất bản nhẹ hơn.")
	}
	if err != nil {
		return err
	}
	if len(raw) < 20 || string(raw[:4]) != "glTF" || binary.LittleEndian.Uint32(raw[4:]) != 2 || binary.LittleEndian.Uint32(raw[8:]) != uint32(len(raw)) {
		return badRequest("Tệp này không phải mô hình GLB, hoặc đã hỏng.")
	}
	id, err := a.store.addScan(raw)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
	return nil
}

func (a *app) getScan(w http.ResponseWriter, r *request) error {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || !r.scope.all {
		return errNotFound
	}
	h, tag := w.Header(), fmt.Sprintf(`"scan-%d"`, id)
	h.Set("ETag", tag)
	h.Set("Cache-Control", "private, no-cache") // asks each time, so signing out also locks the copy
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	raw, err := a.store.scan(id)
	if err != nil {
		return err
	}
	h.Set("Content-Type", "model/gltf-binary")
	w.Write(raw)
	return nil
}
