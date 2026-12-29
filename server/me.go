package main

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// An admin can say which of the known people they are. When nobody but them was seen, and that is certain, no alert is sent.
// Whatever is in doubt counts as somebody else: a missed alert is worse than one too many.

const (
	meFresh = 30 * time.Minute // after the face was seen, the same clothes are enough
	meWait  = 20 * time.Second // an alert goes out after that, whoever it was
)

type me struct {
	AdminID     int64 `json:"adminId"`     // the admin who is this person, 0 for nobody
	MeByClothes bool  `json:"meByClothes"` // the clothes are enough all day
}

// meColumns are for subjects s. Somebody who is no admin any more is nobody special.
const meColumns = `COALESCE((SELECT id FROM users u WHERE u.id = s.user_id AND u.role = 'admin'), 0), s.me_by_clothes`

// mes returns those who marked themselves, by subject.
func (a *app) mes() map[int64]me {
	list := map[int64]me{}
	rows, err := a.store.db.Query(`SELECT s.id, ` + meColumns + ` FROM subjects s WHERE s.user_id IS NOT NULL`)
	if err != nil {
		slog.Error("people", "err", err)
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var x me
		if err := rows.Scan(&id, &x.AdminID, &x.MeByClothes); err != nil {
			slog.Error("people", "err", err)
			return nil
		}
		if x.AdminID != 0 {
			list[id] = x
		}
	}
	if err := rows.Err(); err != nil {
		slog.Error("people", "err", err)
		return nil
	}
	return list
}

// surelyMe tells whether a name is certain: by the face, or by the clothes when a face or a person said so a short time ago.
func (a *app) surelyMe(x spotted, m me, at int64) (yes bool) {
	if x.face || x.clear { // a clear face that is not known as theirs is a doubt
		return x.face
	}
	fresh := meFresh
	if m.MeByClothes {
		fresh = samplesFresh
	}
	if err := a.store.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM people WHERE group_id = $1 AND subject_id = $2 AND (by_face OR sure) AND at BETWEEN $3 AND $4)`,
		x.group, x.subject, at-int64(fresh.Seconds()), at).Scan(&yes); err != nil {
		slog.Error("people", "err", err)
	}
	return yes
}

// waitForMe finds out who it was before anybody is told.
func (a *app) waitForMe(ctx context.Context, saw occurrence) {
	defer spoke.Caught()
	early := saw
	early.held = true
	go a.automate(early) // the flows that want to run for an admin too
	answer := make(chan bool, 1)
	go func() { answer <- a.picture(ctx, saw.cameraID, saw.eventID, saw.sees, saw.at, true) }()
	onlyMe := false
	select {
	case onlyMe = <-answer: // the flows were started with it
	case <-time.After(meWait):
		go a.automate(saw)
	}
	a.onEvent(ctx, saw.cameraID, saw.sees, saw.at, onlyMe)
}

// guarded keeps others from teaching the app that somebody else is an admin, which would silence the alerts about them.
func (x subject) guarded(r *request) error {
	if x.AdminID != 0 && r.user.Role != admin {
		return apiError{http.StatusForbidden, "forbidden", "Tên này là của quản trị viên, nên chỉ quản trị viên xác nhận hoặc đổi khuôn mặt được."}
	}
	return nil
}

func (a *app) putMe(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in me
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	x, err := a.store.subject(id)
	if err != nil {
		return err
	}
	var child bool
	if err := a.store.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM children WHERE subject_id = $1)`, id).Scan(&child); err != nil {
		return err
	}
	if x.Kind != "person" || child {
		return badRequest("Hãy chọn tên của chính bạn.")
	}
	if x.AdminID != 0 && x.AdminID != r.user.ID {
		return badRequest("Tên này là của một quản trị viên khác.")
	}
	tx, err := a.store.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE subjects SET user_id = NULL, me_by_clothes = FALSE WHERE user_id = $1 AND id <> $2`, r.user.ID, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE subjects SET user_id = $1, me_by_clothes = $2 WHERE id = $3`, r.user.ID, in.MeByClothes, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) removeMe(w http.ResponseWriter, r *request) error {
	if _, err := a.store.db.Exec(`UPDATE subjects SET user_id = NULL, me_by_clothes = FALSE WHERE id::text = $1 AND user_id = $2`, r.PathValue("id"), r.user.ID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
