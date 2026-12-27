package main

import (
	"database/sql"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// place is one node of the tree of sites, buildings, floors, rooms and open spaces.
type place struct {
	ID       int64  `json:"id"`
	ParentID int64  `json:"parentId"` // 0 at the top
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Address  string `json:"address"` // sites: where it is on a map
}

// A place only holds smaller ones, which also rules out loops. A level may be skipped: a home needs no site.
var placeRank = map[string]int{"site": 1, "building": 2, "floor": 3, "room": 4, "open": 4}

// scope is the cameras a person may see. Admins manage everything, so they always see all of them.
type scope struct {
	all   bool
	ids   map[string]bool
	admin bool
}

func (s scope) sees(cameraIDs ...string) bool {
	return s.all || !slices.ContainsFunc(cameraIDs, func(id string) bool { return !s.ids[id] })
}

func (s *store) scopeOf(u user) (scope, error) {
	if u.Role == admin || !u.Limited {
		return scope{all: true, admin: u.Role == admin}, nil
	}
	rows, err := s.db.Query(`WITH RECURSIVE area(id) AS (
		SELECT place_id FROM access WHERE user_id = $1 AND place_id IS NOT NULL
		UNION SELECT p.id FROM places p JOIN area ON p.parent_id = area.id)
		SELECT id FROM cameras WHERE place_id IN (SELECT id FROM area)
		UNION SELECT camera_id FROM access WHERE user_id = $2 AND camera_id IS NOT NULL`, u.ID, u.ID)
	if err != nil {
		return scope{}, err
	}
	defer rows.Close()
	got := scope{ids: map[string]bool{}}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return scope{}, err
		}
		got.ids[id] = true
	}
	return got, rows.Err()
}

type access struct {
	Limited bool     `json:"limited"` // false: every camera, those added later included
	Places  []int64  `json:"places"`  // with everything inside them
	Cameras []string `json:"cameras"`
}

func (s *store) accessOf(u user) (access, error) {
	got := access{Limited: u.Limited, Places: []int64{}, Cameras: []string{}}
	rows, err := s.db.Query(`SELECT COALESCE(place_id, 0), COALESCE(camera_id, '') FROM access WHERE user_id = $1`, u.ID)
	if err != nil {
		return got, err
	}
	defer rows.Close()
	for rows.Next() {
		var p int64
		var c string
		if err := rows.Scan(&p, &c); err != nil {
			return got, err
		}
		if p != 0 {
			got.Places = append(got.Places, p)
		} else {
			got.Cameras = append(got.Cameras, c)
		}
	}
	return got, rows.Err()
}

func (s *store) setAccess(userID int64, a access) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE users SET limited = $1 WHERE id = $2`, a.Limited, userID); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM access WHERE user_id = $1`, userID); err != nil {
		return err
	}
	// Places and cameras removed meanwhile are left out.
	for _, id := range a.Places {
		if _, err = tx.Exec(`INSERT INTO access (user_id, place_id) SELECT $1, id FROM places WHERE id = $2`, userID, id); err != nil {
			return err
		}
	}
	for _, id := range a.Cameras {
		if _, err = tx.Exec(`INSERT INTO access (user_id, camera_id) SELECT $1, id FROM cameras WHERE id = $2`, userID, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *store) places() ([]place, error) {
	rows, err := s.db.Query(`SELECT id, COALESCE(parent_id, 0), kind, name, address FROM places ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []place{}
	for rows.Next() {
		var p place
		if err := rows.Scan(&p.ID, &p.ParentID, &p.Kind, &p.Name, &p.Address); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func (s *store) savePlace(p place) (int64, error) {
	if p.ID == 0 {
		err := s.db.QueryRow(`INSERT INTO places (parent_id, kind, name, address) VALUES (NULLIF($1::BIGINT, 0), $2, $3, $4) RETURNING id`, p.ParentID, p.Kind, p.Name, p.Address).Scan(&p.ID)
		return p.ID, err
	}
	_, err := s.db.Exec(`UPDATE places SET parent_id = NULLIF($1::BIGINT, 0), kind = $2, name = $3, address = $4 WHERE id = $5`, p.ParentID, p.Kind, p.Name, p.Address, p.ID)
	return p.ID, err
}

// deletePlace hands what is inside over to the place around it, so that nothing disappears with a wrong tap.
func (s *store) deletePlace(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var parent sql.NullInt64
	if err := tx.QueryRow(`SELECT parent_id FROM places WHERE id = $1`, id).Scan(&parent); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		return err
	}
	for _, q := range []string{`UPDATE places SET parent_id = $1 WHERE parent_id = $2`, `UPDATE cameras SET place_id = $1 WHERE place_id = $2`} {
		if _, err := tx.Exec(q, parent, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM places WHERE id = $1`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) setPlace(cameraID string, placeID int64) error {
	res, err := s.db.Exec(`UPDATE cameras SET place_id = NULLIF($1::BIGINT, 0) WHERE id = $2`, placeID, cameraID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return nil
}

func (a *app) listPlaces(w http.ResponseWriter, r *request) error {
	list, err := a.store.places()
	if err != nil {
		return err
	}
	if !r.scope.all { // only the way down to the cameras this person may see
		cameras, err := a.store.cameras()
		if err != nil {
			return err
		}
		parent, keep := map[int64]int64{}, map[int64]bool{}
		for _, p := range list {
			parent[p.ID] = p.ParentID
		}
		for _, c := range cameras {
			for id := c.PlaceID; r.scope.sees(c.ID) && id != 0 && !keep[id]; {
				keep[id] = true
				id = parent[id]
			}
		}
		list = slices.DeleteFunc(list, func(p place) bool { return !keep[p.ID] })
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

func (a *app) savePlace(w http.ResponseWriter, r *request) error {
	var in place
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	in.ID, _ = strconv.ParseInt(r.PathValue("id"), 10, 64)
	in.Name, in.Address = strings.TrimSpace(in.Name), strings.TrimSpace(in.Address)
	if in.Name == "" || len([]rune(in.Name)) > 60 || len([]rune(in.Address)) > 200 {
		return badRequest("Tên khu vực cần có từ 1 đến 60 ký tự, địa chỉ không quá 200 ký tự.")
	}
	rank := placeRank[in.Kind]
	if rank == 0 {
		return badRequest("Loại khu vực không hợp lệ.")
	}
	list, err := a.store.places()
	if err != nil {
		return err
	}
	if len(list) >= 1000 {
		return badRequest("Đã đủ 1000 khu vực.")
	}
	known := in.ID == 0
	parent := in.ParentID == 0
	for _, p := range list {
		known = known || p.ID == in.ID
		if p.ID == in.ParentID {
			parent = placeRank[p.Kind] < rank
		}
		if in.ID != 0 && p.ParentID == in.ID && placeRank[p.Kind] <= rank {
			return badRequest("Bên trong đang có khu vực không đặt được vào loại này. Hãy chuyển chúng ra trước.")
		}
	}
	if !known {
		return errNotFound
	}
	if !parent {
		return badRequest("Khu vực này không đặt được vào nơi đã chọn. Thứ tự từ lớn đến nhỏ là địa điểm, toà nhà, tầng, rồi phòng hoặc khoảng trống.")
	}
	if in.ID, err = a.store.savePlace(in); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, in)
	return nil
}

func (a *app) removePlace(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := a.store.deletePlace(id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) putCameraPlace(w http.ResponseWriter, r *request) error {
	var in struct{ PlaceID int64 }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	list, err := a.store.places()
	if err != nil {
		return err
	}
	if in.PlaceID != 0 && !slices.ContainsFunc(list, func(p place) bool { return p.ID == in.PlaceID }) {
		return errNotFound
	}
	if err := a.store.setPlace(r.PathValue("id"), in.PlaceID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// putCameraPlaces moves one or many cameras at once. Who sees more or less by it is told first, and only done when confirmed.
func (a *app) putCameraPlaces(w http.ResponseWriter, r *request) error {
	var in struct {
		Cameras   map[string]int64
		Confirmed bool
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	places, err := a.store.places()
	if err != nil {
		return err
	}
	cameras, err := a.store.cameras()
	if err != nil {
		return err
	}
	parent := map[int64]int64{}
	for _, p := range places {
		parent[p.ID] = p.ParentID
	}
	cameras = slices.DeleteFunc(cameras, func(c camera) bool { _, moved := in.Cameras[c.ID]; return !moved })
	if len(cameras) != len(in.Cameras) {
		return errNotFound
	}
	for _, id := range in.Cameras {
		if _, ok := parent[id]; id != 0 && !ok {
			return errNotFound
		}
	}
	if !in.Confirmed {
		users, err := a.store.users()
		if err != nil {
			return err
		}
		var gained, lost []string
		for _, u := range users {
			if u.Role == admin || !u.Limited {
				continue
			}
			got, err := a.store.accessOf(u)
			if err != nil {
				return err
			}
			within := func(id int64) bool {
				for ; id != 0; id = parent[id] {
					if slices.Contains(got.Places, id) {
						return true
					}
				}
				return false
			}
			var more, less []string
			for _, c := range cameras {
				if slices.Contains(got.Cameras, c.ID) {
					continue // given by itself, wherever it is
				}
				switch before, after := within(c.PlaceID), within(in.Cameras[c.ID]); {
				case after && !before:
					more = append(more, c.Name)
				case before && !after:
					less = append(less, c.Name)
				}
			}
			name := firstNonEmpty(u.Name, u.Principal)
			if len(more) > 0 {
				gained = append(gained, name+" ("+strings.Join(more, ", ")+")")
			}
			if len(less) > 0 {
				lost = append(lost, name+" ("+strings.Join(less, ", ")+")")
			}
		}
		var changes []string
		if len(gained) > 0 {
			changes = append(changes, said(w, "Sẽ xem được thêm: "+strings.Join(gained, ", ")+"."))
		}
		if len(lost) > 0 {
			changes = append(changes, said(w, "Sẽ không còn xem được: "+strings.Join(lost, ", ")+"."))
		}
		if len(changes) > 0 {
			return apiError{http.StatusConflict, "access", strings.Join(changes, " ")}
		}
	}
	if err := a.store.setPlaces(in.Cameras); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *store) setPlaces(cameras map[string]int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, place := range cameras {
		if _, err := tx.Exec(`UPDATE cameras SET place_id = NULLIF($1::BIGINT, 0) WHERE id = $2`, place, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (a *app) putAccess(w http.ResponseWriter, r *request) error {
	var in access
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	u, err := a.store.userByID(id)
	if err != nil {
		return err
	}
	if u.Role == admin && in.Limited {
		return badRequest("Quản trị viên luôn xem được mọi camera. Hãy đổi vai trò trước.")
	}
	if err := a.store.setAccess(id, in); err != nil {
		return err
	}
	slog.Info("access changed", "by", r.user.ID, "user", id, "limited", in.Limited, "places", len(in.Places), "cameras", len(in.Cameras))
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s scope) list() []string { return slices.Collect(maps.Keys(s.ids)) }
