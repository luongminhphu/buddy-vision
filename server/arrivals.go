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

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// Bé đi học về: the flow that waits for a child in certain hours, on the days somebody brings the child home. An toàn cho bé
// does the seeing where it is on; elsewhere the server recognises the child by the face, as it does the household. Not seeing is told as "not seen", and as "unknown" when a camera or the AI was out, never as calm.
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

// awaited gives the children a way home waits for. One that An toàn cho bé doesn't follow at these cameras is recognised by the server.
func (t trigger) awaited(kids []child, subjects []subject, cameras []camera, off []string) []child {
	out := []child{}
	for _, c := range kids {
		if t.waitsFor(c) && t.seenBy(c, scope{all: true}) {
			c.faceless = !slices.ContainsFunc(subjects, func(s subject) bool { return s.ID == c.ID && s.Faces > 0 })
			out = append(out, c)
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, s := range subjects {
		if s.ID != t.Child || s.Kind != "person" {
			continue
		}
		c := child{ID: s.ID, Name: s.Name, Cameras: map[string]string{}, local: true, faceless: s.Faces == 0}
		for _, x := range cameras {
			if t.watches(x.ID) && !slices.Contains(off, x.ID) {
				c.Cameras[x.ID] = roleInside
			}
		}
		out = append(out, c)
	}
	return out
}

func (a *app) awaited(t trigger) ([]child, error) {
	kids, err := a.store.children()
	if err != nil {
		return nil, err
	}
	subjects, err := a.store.subjects(scope{all: true})
	if err != nil {
		return nil, err
	}
	cameras, err := a.store.cameras()
	if err != nil {
		return nil, err
	}
	setup, err := a.store.peopleSetup()
	return t.awaited(kids, subjects, cameras, setup.Off), err
}

// recognitions gives when the server recognised somebody, the first time first, and who was in the same pictures. Clothes alone
// are not certain. event 0 is every event; usual are those to name before others.
func (s *store) recognitions(id, since, event int64, usual []int64) ([]sighting, error) {
	rows, err := s.db.Query(`WITH p AS (SELECT p.*, `+certainPerson+` certain FROM people p WHERE p.at >= $2 AND ($3::BIGINT = 0 OR p.event_id = $3))
		SELECT p.camera_id, c.name, p.at, p.certain, COALESCE(o.company, ''), COALESCE(o.subject_id, 0), COALESCE(o.name, '') FROM p JOIN cameras c ON c.id = p.camera_id LEFT JOIN LATERAL (
			SELECT CASE WHEN q.certain THEN 'known' WHEN q.subject_id IS NULL AND q.clear THEN 'stranger' ELSE 'unclear' END company, q.subject_id, s.name
			FROM p q LEFT JOIN subjects s ON s.id = q.subject_id WHERE q.event_id = p.event_id AND q.subject_id IS DISTINCT FROM p.subject_id AND NOT EXISTS (SELECT 1 FROM children k WHERE k.subject_id = q.subject_id)
			ORDER BY q.certain AND q.subject_id = ANY($4) DESC, q.subject_id IS NULL AND q.clear DESC, q.certain DESC, q.id LIMIT 1) o ON TRUE
		WHERE p.subject_id = $1 ORDER BY p.at, p.id`, id, since, event, orEmpty(usual))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []sighting{}
	for rows.Next() {
		x := sighting{childID: id}
		if err := rows.Scan(&x.CameraID, &x.CameraName, &x.At, &x.Sure, &x.With, &x.adultID, &x.Adult); err != nil {
			return nil, err
		}
		list = append(list, x)
	}
	return list, rows.Err()
}

// cameBySight tells the ways home that the server itself recognised somebody.
func (a *app) cameBySight(e event, subjectID int64) {
	defer spoke.Caught()
	if at := time.Unix(e.At, 0); time.Since(at) <= labelsFresh {
		a.arrived(child{ID: subjectID, local: true}, sighting{ID: e.ID, CameraID: e.CameraID}, at)
	}
}

// arrived is told of every certain sighting, or for a local child of an event by its id. It counts in the hours, and later that day when the child was missed before.
func (a *app) arrived(c child, x sighting, now time.Time) {
	defer spoke.Caught()
	list, err := a.store.automations()
	if err != nil {
		slog.Error("automations", "err", err)
		return
	}
	for _, f := range list {
		t := f.When
		if !f.Enabled || t.Kind != "arrival" || t.Child != 0 && t.Child != c.ID || !spoke.OnDay(t.Days, now) || !t.watches(x.CameraID) {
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
		kids, err := a.awaited(t)
		i := slices.IndexFunc(kids, func(k child) bool { return k.ID == c.ID }) // the face counts for those An toàn cho bé follows too
		if err != nil || i < 0 {
			continue
		}
		seen := x
		if c.local {
			list, err := a.store.recognitions(c.ID, 0, x.ID, t.Subjects)
			if err != nil || len(list) == 0 || !list[0].Sure {
				continue
			}
			seen = list[0]
		}
		if o := t.cameHome(kids[i], seen, now); f.fits(o, nil) {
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
	seen, err := a.store.recognitions(c.ID, from.Unix(), 0, t.Subjects)
	if err != nil {
		return o, false, err
	}
	looked, err := a.store.sightings(c.ID, from, scope{all: true})
	if err != nil {
		return o, false, err
	}
	seen = append(seen, looked...)
	slices.SortStableFunc(seen, func(a, b sighting) int { return cmp.Compare(a.At, b.At) }) // the first one counts
	var doubt, inside *sighting
	for i, x := range seen {
		if x.At >= to.Unix() {
			continue
		}
		if !t.watches(x.CameraID) {
			if x.Sure {
				inside = cmp.Or(inside, &seen[i])
			}
			continue
		}
		if x.Sure {
			return t.cameHome(c, x, time.Unix(max(x.At, from.Unix()), 0)), false, nil
		}
		doubt = cmp.Or(doubt, &seen[i])
	}
	if inside != nil { // whoever is in the living room came home, though the door missed it
		at := time.Unix(max(inside.At, from.Unix()), 0)
		o = occurrence{kind: "arrival", alert: homeSeen, cameraID: inside.CameraID, subjectID: c.ID, name: c.Name, at: at}
		o.note = fmt.Sprintf("Đã thấy %s ở %s lúc %s, nhưng camera của luồng không thấy lúc bé về", c.Name, inside.CameraName, at.Format("15:04"))
		return o, false, nil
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
	setup, err := a.store.peopleSetup()
	if err != nil {
		return "", err
	}
	if c.local {
		if a.people.open == nil || !setup.On {
			return fmt.Sprintf("Không biết %s đã về chưa: tự nhận ra người đang tắt", c.Name), nil
		}
		if c.faceless {
			return fmt.Sprintf("Không biết %s đã về chưa: app chưa nhớ khuôn mặt của bé", c.Name), nil
		}
	}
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
	if c.local || a.people.open != nil && setup.On && !c.faceless && slices.ContainsFunc(slices.Collect(maps.Keys(c.Cameras)), func(id string) bool { return t.watches(id) && !slices.Contains(setup.Off, id) }) {
		return "", nil
	}
	looks, err := a.store.childLooks(to)
	if err != nil {
		return "", err
	}
	a.children.mu.Lock()
	failed := a.children.failed
	a.children.mu.Unlock()
	if !a.mayLook() || looks == 0 || looks >= childLooksPerDay || failed >= childFailures {
		return fmt.Sprintf("Không biết %s đã về chưa: AI không nhìn được lúc này", c.Name), nil
	}
	return "", nil
}

// unnamed finds the last time somebody was at these cameras and nobody could tell who: that may have been the child.
func (a *app) unnamed(t trigger, c child, from, to time.Time) (camera, name string, at int64, err error) {
	cameras := slices.DeleteFunc(slices.Collect(maps.Keys(c.Cameras)), func(id string) bool { return !t.watches(id) })
	err = a.store.db.QueryRow(`SELECT e.camera_id, c.name, e.at FROM events e JOIN cameras c ON c.id = e.camera_id WHERE e.at >= $1 AND e.at < $2 AND e.camera_id = ANY($3) AND e.kind = ANY($4)
		AND (EXISTS (SELECT 1 FROM people p WHERE p.event_id = e.id AND p.subject_id IS NULL) OR NOT EXISTS (SELECT 1 FROM people p WHERE p.event_id = e.id) AND NOT EXISTS (SELECT 1 FROM labels l WHERE l.event_id = e.id))
		ORDER BY e.at DESC, e.id DESC LIMIT 1`, from.Unix(), to.Unix(), orEmpty(cameras), peopleKinds).Scan(&camera, &name, &at)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return camera, name, at, err
}

// waitedAt gives the children some flow waits for at this camera right now, and who weren't seen today. They are worth a longer look.
func (a *app) waitedAt(cameraID string, now time.Time) (ids []int64) {
	list, err := a.store.automations()
	if err != nil {
		slog.Error("automations", "err", err)
		return nil
	}
	for _, f := range list {
		from, to := f.When.window(now)
		if !f.Enabled || f.When.Kind != "arrival" || !spoke.OnDay(f.When.Days, now) || now.Before(from) || !now.Before(to) || !f.When.watches(cameraID) {
			continue
		}
		kids, err := a.awaited(f.When)
		if err != nil {
			slog.Error("children", "err", err)
			continue
		}
		for _, c := range kids {
			var told bool
			err := a.store.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM automation_runs WHERE automation_id = $1 AND subject_id = $2 AND NOT test AND alert = $3 AND at >= $4)`, f.ID, c.ID, homeSeen, from.Unix()).Scan(&told)
			if err == nil && !told && !c.faceless {
				ids = append(ids, c.ID)
			}
		}
	}
	return ids
}

// cameraDay is what one camera of a way home noticed in the hours, to tell why the child wasn't recognised.
type cameraDay struct {
	CameraID string  `json:"cameraId"`
	Events   int     `json:"events"`
	People   int     `json:"people"` // looks that belong together count once
	Faces    int     `json:"faces"`  // of them, whose face was seen well
	Child    int     `json:"child"`  // who was taken for the child
	Groups   []int64 `json:"groups"` // as in the list of people
}

// getArrivalDay tells what the cameras of a way home saw in the hours of the day of at.
func (a *app) getArrivalDay(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	x, err := a.store.automation(id)
	if err != nil {
		return err
	}
	at, err := strconv.ParseInt(r.URL.Query().Get("at"), 10, 64)
	if err != nil || x.When.Kind != "arrival" {
		return badRequest("Dữ liệu gửi lên không hợp lệ.")
	}
	kids, err := a.awaited(x.When)
	if err != nil {
		return err
	}
	from, to := x.When.window(time.Unix(at, 0))
	type name struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	names, ids, cameras := []name{}, []int64{}, []string{}
	for _, c := range kids {
		names, ids = append(names, name{c.ID, c.Name}), append(ids, c.ID)
		for id := range c.Cameras {
			if x.When.watches(id) && !slices.Contains(cameras, id) {
				cameras = append(cameras, id)
			}
		}
	}
	slices.Sort(cameras)
	list := []cameraDay{}
	for _, id := range cameras {
		d := cameraDay{CameraID: id}
		var groups string
		if err := a.store.db.QueryRow(`SELECT (SELECT count(*) FROM events WHERE camera_id = $1 AND at >= $2 AND at < $3), count(DISTINCT group_id), count(DISTINCT group_id) FILTER (WHERE clear), count(DISTINCT group_id) FILTER (WHERE subject_id = ANY($4)),
			COALESCE(string_agg(DISTINCT group_id::TEXT, ' '), '') FROM people WHERE camera_id = $1 AND at >= $2 AND at < $3`, id, from.Unix(), to.Unix(), ids).Scan(&d.Events, &d.People, &d.Faces, &d.Child, &groups); err != nil {
			return err
		}
		d.Groups = idsOf(groups)
		list = append(list, d)
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": from.Unix(), "to": to.Unix(), "children": names, "cameras": list})
	return nil
}

// endArrival runs when the hours are over.
func (a *app) endArrival(x automation, due time.Time) {
	defer spoke.Caught()
	kids, err := a.awaited(x.When)
	if err != nil {
		slog.Error("children", "err", err)
		return
	}
	from, to := x.When.window(due)
	for _, c := range kids {
		if c.since >= to.Unix() {
			continue
		}
		o, unsure, err := a.sum(x.When, c, from, to)
		if err == nil && o.alert == homeLate && !unsure {
			var why string
			if why, err = a.blind(x.When, c, from, to); why != "" {
				o.note = why
			} else if camera, name, at, e := a.unnamed(x.When, c, from, to); e != nil {
				err = e
			} else if at != 0 {
				o.cameraID = camera
				o.note = fmt.Sprintf("Chưa chắc %s đã về: có người ở %s lúc %s, app chưa nhận ra là ai", c.Name, name, time.Unix(at, 0).Format("15:04"))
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
	kids, err := a.awaited(x.When)
	return slices.ContainsFunc(kids, func(c child) bool { return x.When.seenBy(c, sees) }), err
}

func (t trigger) seenBy(c child, sees scope) bool {
	if c.local { // any of these cameras may be the one, so all of them count
		return len(c.Cameras) > 0 && sees.sees(slices.Collect(maps.Keys(c.Cameras))...)
	}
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
		if !x.Enabled || t.Kind != "arrival" {
			continue
		}
		kids, err := a.awaited(t)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(kids, func(k child) bool { return k.ID == c.ID && t.seenBy(k, sees) }) {
			continue
		}
		h := wayHome{ID: x.ID, Name: x.Name, From: t.From, To: t.To, Days: t.Days, Skips: x.Skips}
		from, _ := t.window(now)
		err = a.store.db.QueryRow(`SELECT about, substr(alert, 6) FROM automation_runs WHERE automation_id = $1 AND subject_id = $2 AND NOT test AND at >= $3 ORDER BY at DESC, id DESC LIMIT 1`, x.ID, c.ID, from.Unix()).Scan(&h.Today, &h.State)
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
	kids, err := a.awaited(x.When)
	if err != nil {
		return err
	}
	for i := range kids {
		if c := &kids[i]; c.local { // nobody could be recognised before the face was remembered
			if err := a.store.db.QueryRow(`SELECT COALESCE(MIN(at), $1) FROM subject_faces WHERE subject_id = $2`, now.Unix(), c.ID).Scan(&c.since); err != nil {
				return err
			}
		}
	}
	times, t := []tried{}, x.When
	for day := now; day.After(now.Add(-tryBack)); day = day.AddDate(0, 0, -1) {
		from, to := t.window(day)
		for _, c := range kids {
			if to.After(now) || !spoke.OnDay(t.Days, day) || c.since > from.Unix() || now.Sub(from) > sightingsKept {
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
