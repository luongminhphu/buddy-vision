package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"image/jpeg"
	"log/slog"
	"math"
	"slices"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// How recognising gets better from day to day. A guess that somebody confirms teaches the app a face it was unsure about.
// A face it is certain about teaches it too, so that it follows light, glasses and age. What it learned alone is never a
// reason to learn more: only pictures that a person took or confirmed are. Without that rule one mistake brings in the next,
// and learning makes it worse (Orrù, Micheletto, Fierrez and Marcialis, 2020). Who didn't agree teaches nothing.

const (
	taken     = "taken"     // to be remembered, by a person
	confirmed = "confirmed" // seen by a camera, and a person said who it is
	learned   = "learned"   // seen by a camera, and certain

	learnSure    = 0.55 // like a face that a person vouched for
	learnClearer = 0.15 // than anybody else's
	learnNew     = 0.9  // more alike teaches nothing
	learnDaily   = 2    // of one person
	confirmLeast = 0.3  // a confirmed picture less alike than that shows somebody else
	learnedKept  = 10   // of one person, for each way
)

// teaches tells whether a face is worth remembering for a person, and safe.
func teaches(numbers []float64, id int64, known []knownFace, source string) bool {
	own, vouched, other := 0.0, 0.0, 0.0
	for _, k := range known {
		switch how := likeness(numbers, k.numbers); {
		case k.ID != id:
			other = max(other, how)
		case k.source != learned:
			vouched = max(vouched, how)
			fallthrough
		default:
			own = max(own, how)
		}
	}
	if own > learnNew {
		return false
	}
	if source == confirmed {
		return vouched >= confirmLeast && other < vouched
	}
	return vouched >= learnSure && other < vouched-learnClearer
}

// learnFace keeps a face for somebody who agreed to that, one of each group.
func (s *store) learnFace(id, group int64, numbers []float64, source string, now time.Time) error {
	raw, err := json.Marshal(numbers)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var agreed int64 // the row is held, so that taking it back at the same moment wins
	if err := tx.QueryRow(`SELECT face_agreed_at FROM subjects WHERE id = $1 FOR UPDATE`, id).Scan(&agreed); err != nil || agreed == 0 {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO subject_faces (subject_id, numbers_enc, at, source, group_id) SELECT $1::BIGINT, $2::BYTEA, $3::BIGINT, $4::TEXT, $5::BIGINT
		WHERE NOT EXISTS (SELECT 1 FROM subject_faces WHERE subject_id = $1 AND source = $4::TEXT AND group_id = $5::BIGINT)
		AND ($4::TEXT <> 'learned' OR (SELECT count(*) FROM subject_faces WHERE subject_id = $1 AND source = $4::TEXT AND at > $3::BIGINT - 86400) < $6)`, id, s.seal(raw), now.Unix(), source, group, learnDaily); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM subject_faces WHERE subject_id = $1 AND source = $2 AND id NOT IN (SELECT id FROM subject_faces WHERE subject_id = $1 AND source = $2 ORDER BY id DESC LIMIT $3)`, id, source, learnedKept); err != nil {
		return err
	}
	return tx.Commit()
}

// learnConfirmed reads the faces of a group after somebody said who it is.
func (a *app) learnConfirmed(ctx context.Context, group, id int64) {
	defer spoke.Caught()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	known, err := a.store.knownFaces(household)
	if err != nil {
		slog.Error("faces", "err", err)
		return
	}
	agreed := false
	for _, k := range known {
		agreed = agreed || k.ID == id
	}
	if !agreed {
		return
	}
	faces, err := a.facesOf(ctx, scope{all: true}, group, 0, nil)
	if err != nil { // most often there is no clear picture
		return
	}
	for _, f := range faces {
		if teaches(f.Numbers, id, known, confirmed) {
			if err := a.store.learnFace(id, group, f.Numbers, confirmed, time.Now()); err != nil {
				slog.Error("face not learned", "err", err)
			}
			return
		}
	}
}

// learnLabel learns from a name that somebody gave to an event, when it is clear whom in the picture they mean.
func (a *app) learnLabel(ctx context.Context, e event, id int64) error {
	ctx = context.WithoutCancel(ctx)
	var seen int
	var group int64 // the only one that can be meant
	if err := a.store.db.QueryRow(`SELECT count(*), CASE count(*) FILTER (WHERE free) WHEN 1 THEN max(group_id) FILTER (WHERE free) ELSE 0 END
		FROM (SELECT group_id, NOT EXISTS (SELECT 1 FROM people q WHERE q.group_id = p.group_id AND q.subject_id <> $2) free FROM people p WHERE event_id = $1) x`, e.ID, id).Scan(&seen, &group); err != nil {
		return err
	}
	if seen == 0 { // nobody was found then, or nobody looked
		go a.lookAgain(ctx, e, id)
	}
	if group == 0 {
		return nil
	}
	if err := a.store.answered(group, id, time.Now()); err != nil {
		return err
	}
	if _, err := a.store.db.Exec(`UPDATE people SET sure = TRUE, subject_id = $1, maybe_id = NULL WHERE group_id = $2`, id, group); err != nil {
		return err
	}
	go a.learnConfirmed(ctx, group, id)
	return nil
}

// lookAgain looks for the person in the picture of an event, now that somebody said that one is there.
func (a *app) lookAgain(ctx context.Context, e event, id int64) {
	defer spoke.Caught()
	if !a.findsPeople(e.CameraID) {
		return
	}
	picture, _, err := a.store.eventPicture(e.ID)
	if err != nil {
		return
	}
	known, err := a.store.knownFaces(household)
	if err != nil {
		slog.Error("faces", "err", err)
		return
	}
	want := wantFaint
	if len(known) > 0 {
		want |= wantFaces
	}
	got, err := a.people.see(picture, want, 0)
	if err != nil || len(got.People) == 0 {
		return
	}
	clear := []personSeen{}
	best := got.People[0]
	for _, p := range got.People {
		if p.Score >= .5 {
			clear = append(clear, p)
		}
		if p.Score > best.Score {
			best = p
		}
	}
	if len(clear) > 1 { // whom the name is for can't be told
		return
	}
	got.People = []personSeen{best}
	looks, err := a.store.looks(time.Now())
	if err != nil {
		slog.Error("people", "err", err)
		return
	}
	list := tellApart(got, known, looks, nil)
	whole, err := jpeg.Decode(bytes.NewReader(picture))
	if err != nil || len(list) == 0 {
		return
	}
	x := list[0]
	if x.subject != id {
		x.group = 0
	}
	x.subject, x.face, x.maybe = id, false, 0
	var still bool // the name may be gone by now
	if err := a.store.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM labels WHERE event_id = $1 AND subject_id = $2 AND NOT guess)`, e.ID, id).Scan(&still); err != nil || !still {
		return
	}
	group, err := a.store.addPerson(e, x, a.cutPerson(ctx, whole, x.personSeen))
	if err == nil {
		_, err = a.store.db.Exec(`UPDATE people SET sure = TRUE WHERE event_id = $1 AND group_id = $2`, e.ID, group)
	}
	if err != nil {
		slog.Error("person not saved", "err", err)
		return
	}
	a.learnConfirmed(ctx, group, id)
}

// answered notes whether the guess about a group was right, the first time somebody says who it is (0: not that one), and
// forgets what was learned from it for anybody else.
func (s *store) answered(group, said int64, now time.Time) error {
	for _, q := range []struct {
		text string
		args []any
	}{
		{`INSERT INTO people_answers (at, how, is_right, match, subject_id) SELECT $3::BIGINT, how, guess = $2::BIGINT, match, guess FROM (SELECT COALESCE(max(subject_id), max(maybe_id)) guess, bool_or(sure) sure,
			` + guessedBy + ` how, COALESCE(max(match) FILTER (WHERE by_face), max(match)) match FROM people p WHERE group_id = $1) x WHERE guess IS NOT NULL AND how <> '' AND NOT sure`, []any{group, said, now.Unix()}},
		{`DELETE FROM subject_looks WHERE group_id = $1 AND subject_id <> $2`, []any{group, said}},
		{`DELETE FROM subject_faces WHERE group_id = $1 AND group_id <> 0 AND subject_id <> $2`, []any{group, said}},
	} {
		if _, err := s.db.Exec(q.text, q.args...); err != nil {
			return err
		}
	}
	return nil
}

// How a guess was made.
const (
	byFace    = "face"
	byAlike   = "alike"   // a small face, or one that looks like two people
	byClothes = "clothes" // of the same day
	byEarlier = "earlier" // looked like this on an earlier day

	// guessedBy is that for a group of people p.
	guessedBy = `CASE WHEN bool_or(p.by_face) THEN 'face' WHEN max(p.subject_id) IS NOT NULL THEN 'clothes' ELSE max(p.how) END`

	answersLike  = 30  // that count for the chance of one guess
	answersLeast = 10  // fewer say nothing
	answersLate  = 200 // of each way; the app was worse before
)

type judged struct {
	match float64
	right bool
}

// answers are the latest ones, by how the guess was made.
type answers map[string][]judged

func (s *store) answers() (answers, error) {
	rows, err := s.db.Query(`SELECT how, match, is_right FROM (SELECT how, match, is_right, row_number() OVER (PARTITION BY how ORDER BY at DESC, id DESC) n FROM people_answers WHERE match IS NOT NULL) x WHERE n <= $1`, answersLate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := answers{}
	for rows.Next() {
		var how string
		var x judged
		if err := rows.Scan(&how, &x.match, &x.right); err != nil {
			return nil, err
		}
		list[how] = append(list[how], x)
	}
	return list, rows.Err()
}

// chance is how often guesses like this one were right, in percent, and 0 while too few were answered. The likeness itself
// is no chance: what 0.5 means depends on the cameras and on who lives there.
func (l answers) chance(how string, match float64) int {
	if len(l[how]) < answersLeast {
		return 0
	}
	near := slices.Clone(l[how])
	slices.SortStableFunc(near, func(a, b judged) int {
		return cmp.Compare(math.Abs(a.match-match), math.Abs(b.match-match))
	})
	near = near[:min(answersLike, len(near))]
	right := 0
	for _, x := range near {
		if x.right {
			right++
		}
	}
	return max(1, 100*(right+1)/(len(near)+2)) // never 100: nothing is certain
}

// needed is how many answers are missing until the first guesses have a chance.
func (l answers) needed() int {
	most := 0
	for _, list := range l {
		most = max(most, len(list))
	}
	return max(0, answersLeast-most)
}

// score is how many guesses were right, of those that somebody answered.
type score struct {
	At    int64 `json:"at"` // when the week started
	Right int   `json:"right"`
	All   int   `json:"all"`
}

const (
	weeksShown = 8
	weekLong   = int64(7 * 24 * 3600)
)

// weeks returns the last ones, the latest at the end.
func (s *store) weeks(now time.Time) ([]score, error) {
	list := make([]score, weeksShown)
	for i := range list {
		list[i].At = now.Unix() - int64(weeksShown-i)*weekLong
	}
	rows, err := s.db.Query(`SELECT (at - $1 - 1) / $2, count(*) FILTER (WHERE is_right), count(*) FROM people_answers WHERE at > $1 AND at <= $3 GROUP BY 1`, list[0].At, weekLong, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var i, right, all int
		if err := rows.Scan(&i, &right, &all); err != nil {
			return nil, err
		}
		list[i].Right, list[i].All = right, all
	}
	return list, rows.Err()
}
