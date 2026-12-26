package main

import (
	"net/http"
	"slices"
	"time"
)

// An open page or app asks for news every few seconds.
const activeFor = 45 * time.Second

type watched struct {
	CameraID   string `json:"cameraId"`
	CameraName string `json:"cameraName"`
	Recording  bool   `json:"recording"`
}

type presence struct {
	UserID   int64     `json:"userId"`
	Name     string    `json:"name"`
	Devices  int       `json:"devices"` // signed in
	Active   bool      `json:"active"`  // has the app or page open now
	LastSeen int64     `json:"lastSeen"`
	Watching []watched `json:"watching"`
}

// getPresence tells admins who is signed in and what they watch now. It is worked out when asked and never stored.
func (a *app) getPresence(w http.ResponseWriter, r *request) error {
	cameras, err := a.store.cameras()
	if err != nil {
		return err
	}
	names := map[string]string{}
	for _, c := range cameras {
		names[c.ID] = c.Name
	}
	now := time.Now()
	playing := map[string][]watched{}
	for _, x := range a.live.watching(now) {
		one := watched{x.camera, names[x.camera], x.recording}
		if !slices.Contains(playing[x.session], one) {
			playing[x.session] = append(playing[x.session], one)
		}
	}
	rows, err := a.store.db.Query(`SELECT s.token_hash, s.last_seen, u.id, u.name FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.last_seen >= $1 AND s.created_at >= $2 ORDER BY u.name, u.id`, now.Add(-sessionIdle).Unix(), now.Add(-sessionAbsolute).Unix())
	if err != nil {
		return err
	}
	defer rows.Close()
	list := []presence{}
	for rows.Next() {
		var session, name string
		var seen, id int64
		if err := rows.Scan(&session, &seen, &id, &name); err != nil {
			return err
		}
		if len(list) == 0 || list[len(list)-1].UserID != id {
			list = append(list, presence{UserID: id, Name: name, Watching: []watched{}})
		}
		p := &list[len(list)-1]
		p.Devices++
		if at, ok := a.seen.Load(session); ok {
			seen = max(seen, at.(time.Time).Unix()) // the database is only told once an hour
		}
		p.LastSeen = max(p.LastSeen, seen)
		for _, one := range playing[session] {
			if !slices.Contains(p.Watching, one) {
				p.Watching = append(p.Watching, one)
			}
		}
		p.Active = p.Active || len(playing[session]) > 0 || now.Unix()-seen < int64(activeFor.Seconds())
	}
	if err := rows.Err(); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}
