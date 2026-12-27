package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"
)

// Hoạt động thường nhật: family elsewhere sees that a home has started its day, without a picture. Only the person who lives
// there can turn it on, and they choose the cameras and who is told. Nothing from before that moment is looked at.
// What it cannot know, it says it does not know.

const (
	rhythmDayStarts = 4 // o'clock; someone up at two in the morning has not started the day
	rhythmLearns    = 7 // days with somebody seen before it says what is usual
	rhythmLooksBack = 14
	rhythmGrace     = time.Hour
	rhythmBlind     = 10 * time.Minute // without an answer from a camera
)

// rhythm is what one person chose. No row: off.
type rhythm struct {
	Cameras []string `json:"cameras"`
	People  []int64  `json:"people"` // who may see it; nobody yet is fine, the app learns meanwhile
	since   int64
}

type rhythmNow struct {
	Name  string `json:"name"`  // whose home
	State string `json:"state"` // started, waiting, late, learning or unknown
	At    int64  `json:"at"`    // started: when somebody was first seen today
	Usual string `json:"usual"` // "06:10", empty while learning
	Days  int    `json:"days"`  // learned so far
	Needs int    `json:"needs"`
}

func dayOf(t time.Time) time.Time {
	start := time.Date(t.Year(), t.Month(), t.Day(), rhythmDayStarts, 0, 0, 0, t.Location())
	if t.Before(start) {
		start = time.Date(t.Year(), t.Month(), t.Day()-1, rhythmDayStarts, 0, 0, 0, t.Location())
	}
	return start
}

// judgeRhythm compares today with the days before. firsts are the times somebody was first seen, by day; blind says
// that a camera did not see the whole of today, so that silence means nothing.
func judgeRhythm(firsts map[time.Time]time.Time, blind bool, now time.Time) rhythmNow {
	today := dayOf(now)
	var past []time.Duration // since the start of the day
	for day, first := range firsts {
		if day.Before(today) {
			past = append(past, first.Sub(day))
		}
	}
	slices.Sort(past)
	got := rhythmNow{Days: min(len(past), rhythmLearns), Needs: rhythmLearns}
	if len(past) >= rhythmLearns {
		got.Usual = today.Add(past[len(past)/2]).Format("15:04")
	}
	first, seen := firsts[today]
	switch {
	case seen:
		got.State, got.At = "started", first.Unix()
	case len(past) < rhythmLearns:
		got.State = "learning"
	case blind:
		got.State = "unknown"
	case now.Before(today.Add(past[len(past)-2] + rhythmGrace)): // the latest day may have been an odd one
		got.State = "waiting"
	default:
		got.State = "late"
	}
	return got
}

func (s *store) rhythms() (map[int64]rhythm, error) {
	rows, err := s.db.Query(`SELECT user_id, since,
		COALESCE((SELECT json_agg(camera_id ORDER BY camera_id) FROM rhythm_cameras c WHERE c.user_id = r.user_id), '[]'),
		COALESCE((SELECT json_agg(viewer_id ORDER BY viewer_id) FROM rhythm_viewers v WHERE v.user_id = r.user_id), '[]') FROM rhythms r`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := map[int64]rhythm{}
	for rows.Next() {
		var id int64
		var r rhythm
		var cameras, people []byte
		if err := rows.Scan(&id, &r.since, &cameras, &people); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal(cameras, &r.Cameras), json.Unmarshal(people, &r.People)); err != nil {
			return nil, err
		}
		list[id] = r
	}
	return list, rows.Err()
}

func (s *store) saveRhythm(userID int64, r rhythm, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO rhythms (user_id, since) VALUES ($1, $2) ON CONFLICT DO NOTHING`, userID, now.Unix()); err != nil {
		return err
	}
	for _, q := range []string{`DELETE FROM rhythm_cameras WHERE user_id = $1`, `DELETE FROM rhythm_viewers WHERE user_id = $1`} {
		if _, err := tx.Exec(q, userID); err != nil {
			return err
		}
	}
	for _, id := range r.Cameras {
		if _, err := tx.Exec(`INSERT INTO rhythm_cameras SELECT $1, id FROM cameras WHERE id = $2 ON CONFLICT DO NOTHING`, userID, id); err != nil {
			return err
		}
	}
	for _, id := range r.People {
		if _, err := tx.Exec(`INSERT INTO rhythm_viewers SELECT $1, id FROM users WHERE id = $2 ON CONFLICT DO NOTHING`, userID, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// firstSeen returns when somebody was first seen on each day since the person agreed.
func (s *store) firstSeen(r rhythm, now time.Time) (map[time.Time]time.Time, error) {
	from := max(r.since, dayOf(now).AddDate(0, 0, -rhythmLooksBack).Unix())
	rows, err := s.db.Query(`SELECT at FROM events WHERE camera_id = ANY($1) AND kind = ANY($2) AND at >= $3 AND at <= $4 ORDER BY at`,
		r.Cameras, peopleKinds, from, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	firsts, agreed := map[time.Time]time.Time{}, dayOf(time.Unix(r.since, 0))
	for rows.Next() {
		var unix int64
		if err := rows.Scan(&unix); err != nil {
			return nil, err
		}
		at := time.Unix(unix, 0)
		day := dayOf(at)
		if _, ok := firsts[day]; !ok && (day.After(agreed) || day.Equal(dayOf(now))) { // the day it was turned on began before that
			firsts[day] = at
		}
	}
	return firsts, rows.Err()
}

// sawAll reports whether every camera answered the whole day so far, and this server was there to ask.
func (s *store) sawAll(cameras []string, from, now time.Time) (bool, error) {
	for _, id := range cameras {
		rows, err := s.db.Query(`SELECT at FROM camera_samples WHERE camera_id = $1 AND at >= $2 AND ms IS NOT NULL ORDER BY at`, id, from.Unix())
		if err != nil {
			return false, err
		}
		last, gap := from.Unix(), int64(0)
		for rows.Next() {
			var at int64
			if err := rows.Scan(&at); err != nil {
				rows.Close()
				return false, err
			}
			gap, last = max(gap, at-last), at
		}
		if err := rows.Err(); err != nil {
			return false, err
		}
		if max(gap, now.Unix()-last) > int64(rhythmBlind.Seconds()) {
			return false, nil
		}
	}
	return len(cameras) > 0, nil
}

func (a *app) rhythmNow(r rhythm, now time.Time) (rhythmNow, error) {
	firsts, err := a.store.firstSeen(r, now)
	if err != nil {
		return rhythmNow{}, err
	}
	whole, err := a.store.sawAll(r.Cameras, dayOf(now), now)
	if err != nil {
		return rhythmNow{}, err
	}
	covered, err := a.store.coveredLong(r.Cameras, dayOf(now), now, rhythmBlind)
	if err != nil {
		return rhythmNow{}, err
	}
	whole = whole && !covered
	for _, id := range r.Cameras {
		if offline, events := a.health(id); offline || events != "" { // it may be on and tell us nothing
			whole = false
		}
	}
	return judgeRhythm(firsts, !whole, now), nil
}

// listRhythm answers with the person's own choice, and the homes that others show them.
func (a *app) listRhythm(w http.ResponseWriter, r *request) error {
	all, err := a.store.rhythms()
	if err != nil {
		return err
	}
	users, err := a.store.users()
	if err != nil {
		return err
	}
	type person struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	out := struct {
		Mine   *rhythm     `json:"mine"`
		Now    *rhythmNow  `json:"now"` // what the others see of mine
		People []person    `json:"people"`
		Shared []rhythmNow `json:"shared"`
	}{People: []person{}, Shared: []rhythmNow{}}
	for _, u := range users {
		if u.ID != r.user.ID && u.Name != "" { // someone who never signed in has no name yet
			out.People = append(out.People, person{u.ID, u.Name})
		}
		own, on := all[u.ID]
		if !on || u.ID != r.user.ID && !slices.Contains(own.People, r.user.ID) {
			continue
		}
		now, err := a.rhythmNow(own, time.Now())
		if err != nil {
			return err
		}
		now.Name = u.Name
		if u.ID == r.user.ID {
			out.Mine, out.Now = &own, &now
		} else {
			out.Shared = append(out.Shared, now)
		}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// putRhythm only ever changes the caller's own: nobody, not even an admin, can turn it on for someone else.
func (a *app) putRhythm(w http.ResponseWriter, r *request) error {
	var in rhythm
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if len(in.Cameras) == 0 {
		return badRequest("Hãy chọn ít nhất một camera.")
	}
	if !r.scope.sees(in.Cameras...) {
		return errNotFound
	}
	if err := a.store.saveRhythm(r.user.ID, in, time.Now()); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) removeRhythm(w http.ResponseWriter, r *request) error {
	if _, err := a.store.db.Exec(`DELETE FROM rhythms WHERE user_id = $1`, r.user.ID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
