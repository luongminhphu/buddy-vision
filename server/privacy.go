package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Riêng tư: one press covers a camera. While covered, this server gives out no picture, video or event of it, asks no AI
// about it, and afterwards that time stays closed in the recordings too. The camera itself knows nothing of this and may go
// on recording, unless it can close its own lens: then the server has it do that as well.

type cover struct {
	Since int64  `json:"since"`
	Until int64  `json:"until"` // 0: until somebody opens it
	By    string `json:"by"`
	Lens  bool   `json:"lens"` // the camera closed its own lens too
}

const (
	coverMargin  = 10 // seconds around a cover: recorders start and stop at a whole picture near the moment asked for
	coverLongest = 24 * 60
	lensOption   = "dahua/LeLensMask[0].Enable" // also of Imou cameras
	lensRetry    = time.Minute
	coverEnd     = `COALESCE(NULLIF(ended_at, 0), NULLIF(until, 0), 9223372036854775807)`
)

var errCovered = apiError{http.StatusLocked, "private", "Camera này đang che riêng tư."}

func (s *store) coveredAt(cameraID string, at time.Time) (on bool, err error) {
	err = s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM covers WHERE camera_id = $1 AND since <= $2 AND `+coverEnd+` > $2)`, cameraID, at.Unix()).Scan(&on)
	return on, err
}

// hidden returns an error while the camera is covered, and also when that can't be known.
func (a *app) hidden(cameraID string) error {
	on, err := a.store.coveredAt(cameraID, time.Now())
	if err == nil && on {
		err = errCovered
	}
	return err
}

// covers returns the ones that stand now, by camera.
func (s *store) covers(now time.Time) (map[string]*cover, error) {
	rows, err := s.db.Query(`SELECT camera_id, since, until, by_name, lens = 'closed' FROM covers WHERE ended_at = 0 AND `+coverEnd+` > $1`, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := map[string]*cover{}
	for rows.Next() {
		var id string
		var c cover
		if err := rows.Scan(&id, &c.Since, &c.Until, &c.By, &c.Lens); err != nil {
			return nil, err
		}
		list[id] = &c
	}
	return list, rows.Err()
}

// cover covers a camera, or changes when a covered one opens by itself.
func (s *store) cover(cameraID, by string, until int64, now time.Time) error {
	if err := s.endCovers(now); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO covers (camera_id, since, until, by_name) VALUES ($1, $2, $3, $4)
		ON CONFLICT (camera_id) WHERE ended_at = 0 DO UPDATE SET until = excluded.until`, cameraID, now.Unix(), until, by)
	return err
}

// endCovers closes the books on those whose time is over.
func (s *store) endCovers(now time.Time) error {
	_, err := s.db.Exec(`UPDATE covers SET ended_at = until WHERE ended_at = 0 AND until > 0 AND until <= $1`, now.Unix())
	return err
}

func (s *store) uncover(cameraID string, now time.Time) error {
	if err := s.endCovers(now); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE covers SET ended_at = $2 WHERE camera_id = $1 AND ended_at = 0`, cameraID, now.Unix())
	return err
}

// coveredLong says whether one of the cameras was covered for longer than that, all in all.
func (s *store) coveredLong(cameras []string, from, now time.Time, than time.Duration) (long bool, err error) {
	err = s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM covers WHERE camera_id = ANY($1) AND since < $3 AND `+coverEnd+` > $2
		GROUP BY camera_id HAVING sum(LEAST(`+coverEnd+`, $3::BIGINT) - GREATEST(since, $2::BIGINT)) > $4)`, cameras, from.Unix(), now.Unix(), int64(than.Seconds())).Scan(&long)
	return long, err
}

// coveredParts returns when a camera was covered, with the margin.
func (s *store) coveredParts(cameraID string, from, until time.Time) ([]span, error) {
	rows, err := s.db.Query(`SELECT GREATEST(since - $4::BIGINT, $2::BIGINT), LEAST(`+coverEnd+`, $3::BIGINT - $4) + $4 FROM covers
		WHERE camera_id = $1 AND since - $4 < $3 AND `+coverEnd+` > $2 - $4 ORDER BY since`, cameraID, from.Unix(), until.Unix(), coverMargin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []span{}
	for rows.Next() {
		var x span
		if err := rows.Scan(&x.Start, &x.End); err != nil {
			return nil, err
		}
		list = append(list, x)
	}
	return list, rows.Err()
}

// without cuts the covered parts out of recordings.
func without(list, parts []span) []span {
	for _, p := range parts {
		var left []span
		for _, s := range list {
			before, after := s, s
			before.End, after.Start = min(s.End, p.Start), max(s.Start, p.End)
			if before.End > before.Start {
				left = append(left, before)
			}
			if after.End > after.Start {
				left = append(left, after)
			}
		}
		list = left
	}
	if list == nil {
		list = []span{}
	}
	return list
}

func (a *app) putPrivacy(w http.ResponseWriter, r *request) error {
	var in struct {
		Minutes int  // 0: until somebody opens it
		Sure    bool // also when a child is looked after with this camera
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if in.Minutes < 0 || in.Minutes > coverLongest {
		return badRequest("Thời gian che cần từ 1 phút đến 24 giờ.")
	}
	id, now := r.PathValue("id"), time.Now()
	if _, err := a.store.camera(id); err != nil {
		return err
	}
	already, err := a.store.coveredAt(id, now)
	if err != nil {
		return err
	}
	if !already && !in.Sure {
		kids, err := a.store.childrenAt(id)
		if err != nil {
			return err
		}
		if len(kids) > 0 {
			var names []string
			for _, k := range kids {
				names = append(names, k.Name)
			}
			return apiError{http.StatusConflict, "child_watch", fmt.Sprintf("Camera này đang theo dõi %s. Khi che, app không thấy và không báo được gì ở đây.", strings.Join(names, ", "))}
		}
	}
	until := int64(0)
	if in.Minutes > 0 {
		until = now.Add(time.Duration(in.Minutes) * time.Minute).Unix()
	}
	if err := a.store.cover(id, r.user.Name, until, now); err != nil {
		return err
	}
	if !already {
		a.live.drop(id) // whoever watches now, and recordings that would run on into this moment
		a.dropShots(id)
		a.moveLenses()
	}
	return a.sendCover(w, id)
}

func (a *app) removePrivacy(w http.ResponseWriter, r *request) error {
	if err := a.store.uncover(r.PathValue("id"), time.Now()); err != nil {
		return err
	}
	a.dropShots(r.PathValue("id")) // the last one was refused
	a.moveLenses()
	return a.sendCover(w, r.PathValue("id"))
}

func (a *app) dropShots(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.shots, id)
	delete(a.shots, id+"/small")
}

func (a *app) sendCover(w http.ResponseWriter, id string) error {
	list, err := a.store.covers(time.Now())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]*cover{"private": list[id]})
	return nil
}

/* ---------- cameras that close their own lens ---------- */

// moveLenses has watchCovers look at once.
func (a *app) moveLenses() {
	select {
	case a.lenses <- struct{}{}:
	default:
	}
}

// watchCovers ends covers whose time is over, and moves the lens of cameras that have one to close. One loop does it all,
// so closing and opening never cross.
func (a *app) watchCovers(ctx context.Context) {
	later := map[string]time.Time{} // cameras that did not answer
	for {
		now := time.Now()
		if err := a.store.endCovers(now); err != nil {
			slog.Error("covers", "err", err)
		} else {
			a.settleLenses(ctx, now, later)
		}
		select {
		case <-ctx.Done():
			return
		case <-a.lenses:
		case <-time.After(5 * time.Second):
		}
	}
}

func (a *app) settleLenses(ctx context.Context, now time.Time, later map[string]time.Time) {
	// lens: '' was left alone, 'sent' may have closed, 'closed' did. The two last ones are opened again.
	rows, err := a.store.db.Query(`SELECT camera_id, bool_or(ended_at = 0) FROM covers WHERE ended_at = 0 AND lens <> 'closed' OR ended_at > 0 AND lens <> '' GROUP BY camera_id`)
	if err != nil {
		slog.Error("covers", "err", err)
		return
	}
	defer rows.Close()
	want := map[string]bool{}
	for rows.Next() {
		var id string
		var closing bool
		if err := rows.Scan(&id, &closing); err != nil {
			slog.Error("covers", "err", err)
			return
		}
		want[id] = closing
	}
	if err := rows.Err(); err != nil {
		slog.Error("covers", "err", err)
		return
	}
	for id, closing := range want {
		if now.Before(later[id]) {
			continue
		}
		delete(later, id)
		if err := a.moveLens(ctx, id, closing); err != nil {
			later[id] = now.Add(lensRetry)
			if errors.Is(err, errCameraAuth) {
				later[id] = now.Add(time.Hour) // wrong passwords in a row lock the account
			}
			slog.Info("lens not moved", "camera", id, "close", closing, "err", err)
		}
	}
}

func (a *app) moveLens(ctx context.Context, id string, closing bool) error {
	mark := func(lens string) error {
		_, err := a.store.db.Exec(`UPDATE covers SET lens = CASE WHEN ended_at = 0 THEN $2 ELSE '' END WHERE camera_id = $1 AND (ended_at = 0 OR lens <> '')`, id, lens)
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	options, at, err := a.store.options(id)
	if err != nil {
		return err
	}
	if closing {
		if options == nil { // nobody opened its Advanced page yet, so it was never asked what it can do
			conn, err := a.conn(ctx, id)
			if err != nil {
				return err
			}
			at = time.Now()
			if options, err = conn.options(ctx); err != nil {
				return err
			}
			if err := a.store.saveOptions(id, options, at); err != nil {
				return err
			}
		}
		if !slices.ContainsFunc(options, func(o option) bool { return o.ID == lensOption }) {
			return nil
		}
		if err := mark("sent"); err != nil { // first, so that it is opened again whatever happens now
			return err
		}
	}
	conn, err := a.conn(ctx, id)
	if err == nil {
		value := strconv.FormatBool(closing)
		if err = conn.setOption(ctx, admin, lensOption, value, nil); err == nil {
			for i := range options {
				if options[i].ID == lensOption {
					options[i].Value = value
				}
			}
			if options != nil {
				err = a.store.saveOptions(id, options, at)
			}
		}
	}
	switch {
	case err != nil:
		return err
	case closing:
		return mark("closed")
	}
	return mark("")
}
