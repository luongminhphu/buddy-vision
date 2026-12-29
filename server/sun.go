package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// The sun hours of places the family drew on a camera: a small grey picture every few minutes,
// and from two weeks of them, when each place is usually in the sun. No AI, compass or location.
const (
	sunEvery  = 5 * time.Minute
	sunKeep   = 14 * 24 * time.Hour
	sunDays   = 3  // clear days before any hours are shown
	sunSlot   = 10 // minutes
	sunWide   = 32
	sunHigh   = 18
	sunMinute = 6 * 60
	// shortcut: fixed hours suit homes near the equator, use sunrise and sunset once the home's position is known
	sunLastMinute = 17*60 + 30
)

const (
	light = "sun"
	shade = "shade"
	stale = "stale" // no picture lately
	// "" is unknown: under cloud nobody can tell shade from sun.
)

type sunArea struct {
	Name  string     `json:"name"`
	X     float64    `json:"x"` // shares of the picture
	Y     float64    `json:"y"`
	W     float64    `json:"w"`
	H     float64    `json:"h"`
	Hours []sunHours `json:"hours"`
	Text  string     `json:"text"`

	states []string // of every picture, once the hours are known
}

// sunHours are minutes after midnight at home.
type sunHours struct {
	From int `json:"from"`
	To   int `json:"to"`
}

type sunFrame struct {
	at   time.Time
	grey []byte // sunWide × sunHigh, in sRGB
}

// sunGrey makes the small picture. It is false for night pictures, which say nothing about the sun.
func sunGrey(data []byte) ([]byte, bool) {
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	pic, ok := img.(*image.YCbCr)
	if !ok || pic.Rect.Dx() < sunWide || pic.Rect.Dy() < sunHigh {
		return nil, false // a grey file is an infrared picture
	}
	var sum [sunWide * sunHigh]float64
	var count [sunWide * sunHigh]float64
	var all, colour, n float64
	for y := range pic.Rect.Dy() {
		for x := range pic.Rect.Dx() {
			c := pic.YCbCrAt(pic.Rect.Min.X+x, pic.Rect.Min.Y+y)
			i := y*sunHigh/pic.Rect.Dy()*sunWide + x*sunWide/pic.Rect.Dx()
			sum[i] += linear[c.Y]
			count[i]++
			all += linear[c.Y]
			colour += math.Abs(float64(c.Cb)-128) + math.Abs(float64(c.Cr)-128)
			n++
		}
	}
	if all/n < 0.015 || colour/n < 1.5 {
		return nil, false
	}
	grey := make([]byte, len(sum))
	for i := range sum {
		grey[i] = byte(math.Round(255 * math.Pow(sum[i]/count[i], 1/2.2)))
	}
	return grey, true
}

var linear = func() (t [256]float64) {
	for i := range t {
		t[i] = math.Pow(float64(i)/255, 2.2)
	}
	return
}()

// low returns the value a share of the list stays under. It reorders the list.
func low(list []float64, share float64) float64 {
	slices.Sort(list)
	return list[int(share*float64(len(list)-1))]
}

// sunExcess says how many times brighter (as a power of two) each part of each picture is than
// the same part in plain shade. The camera's exposure and the colour of things cancel out:
// every part is compared with itself on other pictures, and with the shaded parts of the same one.
// sky marks the parts far brighter than the rest even in shade: clouds there look like sunshine.
func sunExcess(frames []sunFrame) (out [][]float64, sky []bool) {
	const parts = sunWide * sunHigh
	out, sky = make([][]float64, len(frames)), make([]bool, parts)
	if len(frames) == 0 {
		return out, sky
	}
	raw := make([][]float64, len(frames))
	exposure, plain := make([]float64, len(frames)), make([]float64, parts)
	for f := range frames {
		out[f], raw[f] = make([]float64, parts), make([]float64, parts)
		for i, v := range frames[f].grey {
			raw[f][i] = math.Log2(max(linear[v], 0.002))
		}
	}
	row, column := make([]float64, 0, parts), make([]float64, len(frames))
	for range 4 { // each pass sharpens the other half of the estimate
		for f := range frames {
			row = row[:0]
			for i := range parts {
				if !sky[i] {
					row = append(row, raw[f][i]-plain[i])
				}
			}
			exposure[f] = low(row, 0.1)
		}
		for i := range parts {
			for f := range frames {
				column[f] = raw[f][i] - exposure[f]
			}
			plain[i] = low(column, 0.05)
		}
		usual := low(slices.Clone(plain), 0.25)
		for i := range parts {
			sky[i] = plain[i] > usual+1.5
		}
	}
	for f := range frames {
		for i := range parts {
			out[f][i] = raw[f][i] - exposure[f] - plain[i]
		}
	}
	return out, sky
}

// contrast is how much the parts of one picture differ in brightness, without the sky.
func contrast(grey []byte, sky []bool) float64 {
	var sum, square, n float64
	for i, v := range grey {
		if !sky[i] {
			x := math.Log2(max(linear[v], 0.002))
			sum, square, n = sum+x, square+x*x, n+1
		}
	}
	return math.Sqrt(max(0, square/n-sum*sum/n/n))
}

// parts are the pieces of the small picture inside the area, at least one.
func (s sunArea) parts() (list []int) {
	for y := range sunHigh {
		for x := range sunWide {
			cx, cy := (float64(x)+0.5)/sunWide, (float64(y)+0.5)/sunHigh
			if cx >= s.X && cx <= s.X+s.W && cy >= s.Y && cy <= s.Y+s.H {
				list = append(list, y*sunWide+x)
			}
		}
	}
	if len(list) == 0 {
		x, y := min(int((s.X+s.W/2)*sunWide), sunWide-1), min(int((s.Y+s.H/2)*sunHigh), sunHigh-1)
		list = []int{y*sunWide + x}
	}
	return list
}

// learnSun fills in the usual hours and today's sentence of every area, and counts the clear days.
func learnSun(frames []sunFrame, areas []sunArea, now time.Time) (days int) {
	excess, sky := sunExcess(frames)
	shining := make([]bool, len(frames)) // the sun is out somewhere in the picture
	clear := map[string]int{}
	var sunny, dull []float64 // contrast of the pictures around noon
	for f := range frames {
		bright := 0
		for i, v := range excess[f] {
			if v >= 1 && !sky[i] {
				bright++
			}
		}
		if shining[f] = bright >= sunWide*sunHigh/20; shining[f] {
			clear[frames[f].at.Format(time.DateOnly)]++
		}
		if hour := frames[f].at.Hour(); hour >= 9 && hour < 15 {
			if c := contrast(frames[f].grey, sky); shining[f] {
				sunny = append(sunny, c)
			} else {
				dull = append(dull, c)
			}
		}
	}
	// Sun and shade make a picture more uneven than cloud does. If not, sunlight was taken for
	// the plain look of the place, as on a roof with little shade, and everything is the wrong way round.
	reversed := len(sunny) > 0 && len(dull) > 0 && low(sunny, 0.5) < low(dull, 0.5)
	for _, n := range clear {
		if n >= 12 { // an hour of sun
			days++
		}
	}
	for k := range areas {
		a := &areas[k]
		a.Hours = []sunHours{}
		parts, state, states := a.parts(), "", make([]string, len(frames))
		values := make([]float64, len(parts))
		type votes struct {
			sun, shade int
			days       map[string]bool
		}
		slots, seen, unsure := make([]votes, 24*60/sunSlot), 0, 0
		for f, frame := range frames {
			for i, p := range parts {
				values[i] = excess[f][p]
			}
			middle := low(values, 0.25) // most of the area: white washing in the shade is bright too
			slot, day := &slots[(frame.at.Hour()*60+frame.at.Minute())/sunSlot], frame.at.Format(time.DateOnly)
			if state = ""; !shining[f] {
				continue
			}
			seen++
			switch {
			case middle >= 1:
				state = light
				slot.sun++
				if slot.days == nil {
					slot.days = map[string]bool{}
				}
				slot.days[day] = true
			case middle <= 0.5:
				state = shade
				slot.shade++
			default:
				unsure++
			}
			states[f] = state
		}
		if len(frames) == 0 || now.Sub(frames[len(frames)-1].at) > 3*sunEvery {
			state = stale
		}
		vague := reversed || unsure*5 > seen
		if days >= sunDays && !vague {
			a.states = states
			joined := false // nothing but sun and unknown since the last stretch
			for i, s := range slots {
				switch from := i * sunSlot; {
				case s.sun > s.shade && len(s.days) >= sunDays:
					if n := len(a.Hours); joined {
						a.Hours[n-1].To = from + sunSlot
					} else {
						a.Hours = append(a.Hours, sunHours{from, from + sunSlot})
					}
					joined = true
				case s.shade >= s.sun && s.shade > 0, len(a.Hours) > 0 && from >= a.Hours[len(a.Hours)-1].To+3*sunSlot:
					joined = false
				}
			}
			a.Hours = slices.DeleteFunc(a.Hours, func(h sunHours) bool { return h.To-h.From < 2*sunSlot })
		}
		noon := 0 // times from 9 to 15 o'clock that were seen in the shade: "no sun" needs most of them
		for _, s := range slots[9*60/sunSlot : 15*60/sunSlot] {
			if s.shade > 0 {
				noon++
			}
		}
		if a.Text = sunText(a.Hours, days, state, now); days >= sunDays && (vague || len(a.Hours) == 0 && noon < 3*60/sunSlot) {
			a.Text = "Chưa phân biệt được nắng và râm ở chỗ này"
		}
	}
	return days
}

func sunText(hours []sunHours, days int, state string, now time.Time) string {
	if days < sunDays {
		if days == 0 {
			return "Đang học, chưa có ngày nắng nào"
		}
		return fmt.Sprintf("Đang học, mới có %d ngày nắng", days)
	}
	if len(hours) == 0 {
		return "Gần đây chỗ này không có nắng"
	}
	minute := now.Hour()*60 + now.Minute()
	for _, h := range hours {
		if minute >= h.To {
			continue
		}
		cloudy := minute >= sunMinute && state == ""
		switch {
		case minute >= max(h.From, sunMinute+15) && state == stale:
			return "Chưa có hình mới, chưa chắc có nắng"
		case minute < h.From && cloudy && h.From-minute < 60, minute >= h.From && cloudy:
			return "Đang nhiều mây, chưa chắc có nắng"
		case minute < h.From:
			return fmt.Sprintf("Thường có nắng từ khoảng %d:%02d", h.From/60, h.From%60)
		case state == shade:
			return "Giờ này thường có nắng, nhưng đang râm"
		default:
			return "Còn nắng khoảng " + spell(h.To-minute)
		}
	}
	return "Hôm nay đã hết nắng"
}

// spell rounds to ten minutes, as the hours are no more exact than that.
func spell(minutes int) string {
	minutes = max(10, (minutes+5)/10*10)
	switch h, m := minutes/60, minutes%60; {
	case h == 0:
		return fmt.Sprintf("%d phút", m)
	case m == 0:
		return fmt.Sprintf("%d giờ", h)
	default:
		return fmt.Sprintf("%d giờ %d phút", h, m)
	}
}

func (a *app) watchSun(ctx context.Context) {
	told := map[string]time.Time{}
	for sleep(ctx, sunEvery) {
		now := time.Now()
		if minute := now.Hour()*60 + now.Minute(); minute < sunMinute || minute >= sunLastMinute {
			continue
		}
		list, err := a.store.sunCameras()
		if err != nil {
			slog.Error("sun", "err", err)
		}
		for _, id := range list {
			s := a.shot(id, true)
			<-s.done
			if s.err != nil {
				continue // the health check already reports a lost camera
			}
			if grey, ok := sunGrey(s.data); ok {
				if err := a.store.addSunFrame(id, sunFrame{time.Now(), grey}); err != nil {
					slog.Error("sun", "camera", id, "err", err)
				}
				a.tellSun(ctx, id, time.Now(), told)
			}
		}
	}
}

// sunView is what the apps show for one camera.
type sunView struct {
	Areas  []sunArea `json:"areas"`
	Days   int       `json:"days"`
	Minute int       `json:"minute"`
	at     time.Time
}

func (a *app) getSun(w http.ResponseWriter, r *request) error { return a.writeSun(w, r, false) }

func (a *app) writeSun(w http.ResponseWriter, r *request, fresh bool) error {
	id := r.PathValue("id")
	// Two weeks take about 0.5 s and 20 MB: one at a time, and once a minute however many people look.
	select {
	case a.learning <- struct{}{}:
		defer func() { <-a.learning }()
	case <-r.Context().Done():
		return r.Context().Err()
	}
	now := time.Now()
	if v, ok := a.learned[id]; ok && !fresh && now.Sub(v.at) < time.Minute {
		writeJSON(w, http.StatusOK, v.said(w))
		return nil
	}
	areas, err := a.store.sunAreas(id)
	if err != nil {
		return err
	}
	v := sunView{Areas: areas, Minute: now.Hour()*60 + now.Minute(), at: now}
	delete(a.learned, id)
	if len(areas) > 0 { // a camera without areas costs nothing, and made-up ids must not fill the memory
		frames, err := a.store.sunFrames(id, now.Add(-sunKeep))
		if err != nil {
			return err
		}
		v.Days = learnSun(frames, areas, now)
		a.learned[id] = v
	}
	writeJSON(w, http.StatusOK, v.said(w))
	return nil
}

// said copies the areas, as the remembered ones serve every reader.
func (v sunView) said(w http.ResponseWriter) sunView {
	v.Areas = slices.Clone(v.Areas)
	for i := range v.Areas {
		v.Areas[i].Text = said(w, v.Areas[i].Text)
	}
	return v
}

func (a *app) setSun(w http.ResponseWriter, r *request) error {
	var in struct {
		Areas   []sunArea
		Relearn bool // the camera was moved by hand
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if len(in.Areas) > 3 {
		return badRequest("Mỗi camera có tối đa 3 vùng.")
	}
	for i := range in.Areas {
		s := &in.Areas[i]
		if s.Name = strings.TrimSpace(s.Name); s.Name == "" || utf8.RuneCountInString(s.Name) > 40 {
			return badRequest("Hãy đặt tên cho từng vùng, tối đa 40 ký tự.")
		}
		if s.X < 0 || s.Y < 0 || s.W < 0.03 || s.H < 0.03 || s.X+s.W > 1.001 || s.Y+s.H > 1.001 {
			return badRequest("Vùng phải nằm trong hình và không quá nhỏ.")
		}
	}
	id := r.PathValue("id")
	if c, err := a.store.camera(id); err != nil {
		return err
	} else if c.Environment == indoor && len(in.Areas) > 0 {
		return badRequest("Đây là camera trong nhà nên không có vùng nắng.")
	}
	if err := a.store.setSunAreas(id, in.Areas); err != nil {
		return err
	}
	if in.Relearn || len(in.Areas) == 0 {
		if err := a.store.forgetSun(id); err != nil {
			return err
		}
	}
	return a.writeSun(w, r, true)
}

func (s *store) sunCameras() (list []string, err error) {
	rows, err := s.db.Query(`SELECT DISTINCT camera_id FROM sun_areas JOIN cameras c ON c.id = camera_id WHERE c.environment <> 'indoor' ORDER BY camera_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		list = append(list, id)
	}
	return list, rows.Err()
}

func (s *store) sunAreas(camera string) ([]sunArea, error) {
	rows, err := s.db.Query(`SELECT name, x, y, w, h FROM sun_areas WHERE camera_id = $1 ORDER BY position`, camera)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []sunArea{}
	for rows.Next() {
		var a sunArea
		if err := rows.Scan(&a.Name, &a.X, &a.Y, &a.W, &a.H); err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

func (s *store) setSunAreas(camera string, areas []sunArea) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// The lock makes two people saving at once wait for each other, and finds a camera that is gone.
	var found int
	if err := tx.QueryRow(`SELECT 1 FROM cameras WHERE id = $1 FOR UPDATE`, camera).Scan(&found); errors.Is(err, sql.ErrNoRows) {
		return errNotFound
	} else if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sun_areas WHERE camera_id = $1`, camera); err != nil {
		return err
	}
	for i, a := range areas {
		if _, err := tx.Exec(`INSERT INTO sun_areas (camera_id, position, name, x, y, w, h) VALUES ($1, $2, $3, $4, $5, $6, $7)`, camera, i, a.Name, a.X, a.Y, a.W, a.H); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *store) addSunFrame(camera string, f sunFrame) error {
	if _, err := s.db.Exec(`DELETE FROM sun_frames WHERE camera_id = $1 AND taken_at < $2`, camera, f.at.Add(-sunKeep).Unix()); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO sun_frames (camera_id, taken_at, grey) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, camera, f.at.Unix(), f.grey)
	return err
}

func (s *store) sunFrames(camera string, since time.Time) (list []sunFrame, err error) {
	rows, err := s.db.Query(`SELECT taken_at, grey FROM sun_frames WHERE camera_id = $1 AND taken_at >= $2 ORDER BY taken_at`, camera, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var at int64
		var f sunFrame
		if err := rows.Scan(&at, &f.grey); err != nil {
			return nil, err
		}
		f.at = time.Unix(at, 0)
		list = append(list, f)
	}
	return list, rows.Err()
}

// forgetSun starts learning again, after the camera looks somewhere else.
func (s *store) forgetSun(camera string) error {
	_, err := s.db.Exec(`DELETE FROM sun_frames WHERE camera_id = $1`, camera)
	return err
}
