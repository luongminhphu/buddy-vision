package main

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Bé đi học về: the flow that waits for a child in certain hours, on the days somebody brings the child home. An toàn cho bé
// does the seeing. Not seeing is told as "not seen", and as "unknown" when a camera or the AI was out, never as calm.
// Any flow can be left out for a while: a day off, a holiday, a parent who fetches the child.

const (
	homeSeen = "home_seen"
	homeLate = "home_late" // not seen in time, or nobody can tell

	mostSkips = 20
)

var arrivalAlerts = []string{homeSeen, homeLate}

// window is the hours on the day of at.
func (t trigger) window(at time.Time) (from, to time.Time) {
	return trigger{At: t.From}.on(at), trigger{At: t.To}.on(at)
}

func (t trigger) waitsFor(c child) bool {
	return c.Enabled && (t.Child == 0 || t.Child == c.ID)
}

// arrived is told of every certain sighting. It counts in the hours, and later that day when the child was missed before.
func (a *app) arrived(c child, x sighting, now time.Time) {
	list, err := a.store.automations()
	if err != nil {
		slog.Error("automations", "err", err)
		return
	}
	for _, f := range list {
		t := f.When
		if !f.Enabled || t.Kind != "arrival" || !t.waitsFor(c) || !onDay(t.Days, now) || !t.watches(x.CameraID) {
			continue
		}
		from, to := t.window(now)
		if now.Before(from) {
			continue
		}
		if !now.Before(to) {
			var missed bool
			if err := a.store.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM automation_runs WHERE automation_id = $1 AND subject_id = $2 AND NOT test AND alert = $3 AND at >= $4)`, f.ID, c.ID, homeLate, from.Unix()).Scan(&missed); err != nil || !missed {
				continue
			}
		}
		if o := t.cameHome(c, x, now); f.fits(o, nil) {
			a.start(f, o)
		}
	}
}

func (t trigger) watches(cameraID string) bool {
	return len(t.Cameras) == 0 || slices.Contains(t.Cameras, cameraID)
}

// cameHome says who was with the child. Those who usually bring the child are named so that anybody else stands out.
func (t trigger) cameHome(c child, x sighting, at time.Time) occurrence {
	clock := at.Format("15:04")
	o := occurrence{kind: "arrival", alert: homeSeen, cameraID: x.CameraID, subjectID: c.ID, name: c.Name, at: at}
	switch {
	case x.With == "known" && (len(t.Subjects) == 0 || slices.Contains(t.Subjects, x.adultID)):
		o.note = fmt.Sprintf("%s đã về, cùng %s: %s lúc %s", c.Name, x.Adult, x.CameraName, clock)
	case x.With == "known":
		o.note = fmt.Sprintf("%s đã về cùng %s, không phải người đưa thường ngày: %s lúc %s", c.Name, x.Adult, x.CameraName, clock)
	case x.With == "stranger":
		o.note = fmt.Sprintf("%s đã về cùng người app chưa nhận ra: %s lúc %s", c.Name, x.CameraName, clock)
	case x.With == "unclear":
		o.note = fmt.Sprintf("%s đã về, có người đi cùng nhưng app không rõ là ai: %s lúc %s", c.Name, x.CameraName, clock)
	default:
		o.note = fmt.Sprintf("%s đã về, app không thấy ai đi cùng: %s lúc %s", c.Name, x.CameraName, clock)
	}
	return o
}

// sum tells how the hours of one day ended for one child, from what was written down.
func (a *app) sum(t trigger, c child, from, to time.Time) (o occurrence, unsure bool, err error) {
	seen, err := a.store.sightings(c.ID, from, scope{all: true})
	if err != nil {
		return o, false, err
	}
	slices.Reverse(seen) // the first one counts
	var doubt *sighting
	for i, x := range seen {
		if x.At >= to.Unix() || !t.watches(x.CameraID) {
			continue
		}
		if x.Sure {
			return t.cameHome(c, x, time.Unix(max(x.At, from.Unix()), 0)), false, nil
		}
		doubt = cmp.Or(doubt, &seen[i])
	}
	cameras := slices.DeleteFunc(slices.Sorted(maps.Keys(c.Cameras)), func(id string) bool { return !t.watches(id) })
	o = occurrence{kind: "arrival", alert: homeLate, subjectID: c.ID, name: c.Name, at: to}
	if len(cameras) > 0 {
		o.cameraID = cameras[0]
	}
	if doubt != nil {
		o.cameraID = doubt.CameraID
		o.note = fmt.Sprintf("Chưa chắc %s đã về: có thấy một bé giống ở %s lúc %s", c.Name, doubt.CameraName, time.Unix(doubt.At, 0).Format("15:04"))
		return o, true, nil
	}
	o.note = fmt.Sprintf("Chưa thấy %s về. Đã hết khung giờ %s đến %s", c.Name, t.From, t.To)
	return o, false, nil
}

// blind says why not seeing a child in these hours, which end now, means nothing. "" when everything was looking.
func (a *app) blind(t trigger, c child, from, to time.Time) (string, error) {
	for id := range c.Cameras {
		if !t.watches(id) {
			continue
		}
		var checks, lost int64
		if err := a.store.db.QueryRow(`SELECT count(*), count(*) FILTER (WHERE ms IS NULL) FROM camera_samples WHERE camera_id = $1 AND at >= $2 AND at < $3`, id, from.Unix(), to.Unix()).Scan(&checks, &lost); err != nil {
			return "", err
		}
		covered, err := a.store.coveredLong([]string{id}, from, to, 0)
		if err != nil {
			return "", err
		}
		out, events := a.health(id)
		switch {
		case covered:
			return fmt.Sprintf("Không biết %s đã về chưa: camera %s đã che riêng tư trong khung giờ này", c.Name, a.cameraName(id)), nil
		case out || events != "" || lost >= lostAfter:
			return fmt.Sprintf("Không biết %s đã về chưa: camera %s bị mất tín hiệu", c.Name, a.cameraName(id)), nil
		case checks < int64(to.Sub(from)/time.Minute)/2: // two a minute when the server runs all the time
			return fmt.Sprintf("Không biết %s đã về chưa: app không theo dõi được đủ khung giờ", c.Name), nil
		}
	}
	looks, err := a.store.childLooks(to)
	if err != nil {
		return "", err
	}
	a.children.mu.Lock()
	failed := a.children.failed
	a.children.mu.Unlock()
	if !a.mayLook() || looks >= childLooksPerDay || failed >= childFailures {
		return fmt.Sprintf("Không biết %s đã về chưa: AI không nhìn được lúc này", c.Name), nil
	}
	return "", nil
}

// endArrival runs when the hours are over.
func (a *app) endArrival(x automation, due time.Time) {
	kids, err := a.store.children()
	if err != nil {
		slog.Error("children", "err", err)
		return
	}
	from, to := x.When.window(due)
	for _, c := range kids {
		if !x.When.waitsFor(c) || c.since >= to.Unix() {
			continue
		}
		o, unsure, err := a.sum(x.When, c, from, to)
		if err == nil && o.alert == homeLate && !unsure {
			var why string
			if why, err = a.blind(x.When, c, from, to); why != "" {
				o.note = why
			}
		}
		if err != nil { // a parent must hear that nobody knows
			slog.Error("child's way home", "err", err)
			o.kind, o.alert, o.subjectID, o.name, o.at = "arrival", homeLate, c.ID, c.Name, to
			o.note = fmt.Sprintf("Không biết %s đã về chưa: app không theo dõi được đủ khung giờ", c.Name)
		}
		if x.fits(o, nil) {
			a.start(x, o)
		}
	}
}

/* ---------- leaving out ---------- */

type skip struct {
	From  int64  `json:"from"`
	Until int64  `json:"until"`
	Why   string `json:"why"`
	By    string `json:"by"`
}

// skipped tells whether the flow is left out at this moment. The end of the hours belongs to the hours.
func (x automation) skipped(o occurrence) bool {
	at := o.at.Unix()
	if o.alert == homeLate {
		at--
	}
	return slices.ContainsFunc(x.Skips, func(s skip) bool { return s.From <= at && at < s.Until })
}

// skipAutomation replaces the times in which a flow is left out. Who may see the child's cameras may do it for the way
// home; everything else is for an admin, because an alarm at night must not be silenced by somebody else.
func (a *app) skipAutomation(w http.ResponseWriter, r *request) error {
	var in []skip
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	x, err := a.store.automation(id)
	if err != nil {
		return err
	}
	if !r.user.Role.allows(admin) {
		mine, err := a.sharesArrival(x, r.scope)
		if err != nil {
			return err
		}
		if !mine {
			return errNotFound
		}
	}
	now := time.Now()
	in = slices.DeleteFunc(in, func(s skip) bool { return s.Until <= now.Unix() })
	if len(in) > mostSkips {
		return badRequest("Đã đặt quá nhiều lần bỏ qua. Hãy xoá bớt.")
	}
	for i := range in {
		s := &in[i]
		s.Why = strings.TrimSpace(s.Why)
		if s.Until <= s.From || s.Until > now.AddDate(1, 0, 1).Unix() {
			return badRequest("Hãy chọn lúc kết thúc sau lúc bắt đầu, trong vòng một năm.")
		}
		if utf8.RuneCountInString(s.Why) > 100 {
			return badRequest("Lý do dài nhất 100 ký tự.")
		}
		s.By = r.user.Name
		for _, old := range x.Skips { // the name of who asked first stays
			if old.From == s.From && old.Until == s.Until && old.Why == s.Why {
				s.By = old.By
			}
		}
	}
	slices.SortFunc(in, func(a, b skip) int { return cmp.Compare(a.From, b.From) })
	body, err := json.Marshal(orEmpty(in))
	if err != nil {
		return err
	}
	if _, err := a.store.db.Exec(`UPDATE automations SET skips = $1 WHERE id = $2`, string(body), id); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, orEmpty(in))
	return nil
}

// sharesArrival tells whether somebody with this view may see this way home.
func (a *app) sharesArrival(x automation, sees scope) (bool, error) {
	if x.When.Kind != "arrival" {
		return false, nil
	}
	kids, err := a.store.children()
	return slices.ContainsFunc(kids, func(c child) bool { return x.When.waitsFor(c) && x.When.seenBy(c, sees) }), err
}

func (t trigger) seenBy(c child, sees scope) bool {
	for id := range c.Cameras {
		if t.watches(id) && sees.sees(id) {
			return true
		}
	}
	return false
}

// wayHome is what the page of the child shows of such a flow.
type wayHome struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	From  string `json:"from"`
	To    string `json:"to"`
	Days  []int  `json:"days"`
	Skips []skip `json:"skips"`
	Today string `json:"today"` // what was told today, "" for nothing yet
	State string `json:"state"` // of today: seen | late | ""
}

func (a *app) waysHome(w http.ResponseWriter, c child, sees scope, now time.Time) ([]wayHome, error) {
	out := []wayHome{}
	list, err := a.store.automations()
	if err != nil {
		return nil, err
	}
	for _, x := range list {
		t := x.When
		if !x.Enabled || t.Kind != "arrival" || !t.waitsFor(c) || !t.seenBy(c, sees) {
			continue
		}
		h := wayHome{ID: x.ID, Name: x.Name, From: t.From, To: t.To, Days: t.Days, Skips: x.Skips}
		from, _ := t.window(now)
		err := a.store.db.QueryRow(`SELECT about, substr(alert, 6) FROM automation_runs WHERE automation_id = $1 AND subject_id = $2 AND NOT test AND at >= $3 ORDER BY at DESC, id DESC LIMIT 1`, x.ID, c.ID, from.Unix()).Scan(&h.Today, &h.State)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		h.Today = said(w, h.Today)
		out = append(out, h)
	}
	return out, nil
}

// tryArrival goes through the days of the last week, as far as anybody was looking.
func (a *app) tryArrival(w http.ResponseWriter, x automation, now time.Time) error {
	kids, err := a.store.children()
	if err != nil {
		return err
	}
	times, t := []tried{}, x.When
	for day := now; day.After(now.Add(-tryBack)); day = day.AddDate(0, 0, -1) {
		from, to := t.window(day)
		for _, c := range kids {
			if to.After(now) || !onDay(t.Days, day) || !t.waitsFor(c) || c.since > from.Unix() || now.Sub(from) > sightingsKept {
				continue
			}
			o, _, err := a.sum(t, c, from, to)
			if err != nil {
				return err
			}
			if x.fits(o, nil) {
				times = append(times, tried{At: o.at.Unix(), Text: said(w, o.note)})
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": len(times), "times": times, "note": said(w, "Chỉ tính những ngày app đã theo dõi bé, và chưa tính lúc camera mất kết nối.")})
	return nil
}
