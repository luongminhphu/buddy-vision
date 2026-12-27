package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"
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

// answered notes whether the guess about a group was right, the first time somebody says who it is (0: not that one), and
// forgets what was learned from it for anybody else.
func (s *store) answered(group, said int64, now time.Time) error {
	for _, q := range []struct {
		text string
		args []any
	}{
		{`INSERT INTO people_answers (at, how, is_right) SELECT $3::BIGINT, how, guess = $2::BIGINT FROM (SELECT COALESCE(max(subject_id), max(maybe_id)) guess, bool_or(sure) sure,
			CASE WHEN max(subject_id) IS NULL THEN 'earlier' WHEN bool_or(by_face) THEN 'face' ELSE 'clothes' END how FROM people WHERE group_id = $1) x WHERE guess IS NOT NULL AND NOT sure`, []any{group, said, now.Unix()}},
		{`DELETE FROM subject_looks WHERE group_id = $1 AND subject_id <> $2`, []any{group, said}},
		{`DELETE FROM subject_faces WHERE group_id = $1 AND group_id <> 0 AND subject_id <> $2`, []any{group, said}},
	} {
		if _, err := s.db.Exec(q.text, q.args...); err != nil {
			return err
		}
	}
	return nil
}

// score is how many guesses were right, of those that somebody answered.
type score struct {
	Right int `json:"right"`
	All   int `json:"all"`
}

// scores returns the last seven days and the seven before.
func (s *store) scores(now time.Time) (list [2]score, err error) {
	week := int64(7 * 24 * 3600)
	err = s.db.QueryRow(`SELECT count(*) FILTER (WHERE is_right AND at > $1), count(*) FILTER (WHERE at > $1), count(*) FILTER (WHERE is_right AND at <= $1), count(*) FILTER (WHERE at <= $1) FROM people_answers WHERE at > $2`,
		now.Unix()-week, now.Unix()-2*week).Scan(&list[0].Right, &list[0].All, &list[1].Right, &list[1].All)
	return list, err
}
