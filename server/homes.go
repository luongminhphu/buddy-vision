package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// Several homes under one server: the rules they all follow, the ones that differ, what they send after being cut off,
// and one list of how each is doing. How a home is connected is in hub.go.

// homeRules are set once for every home; a home may have its own instead.
type homeRules struct {
	TellLost    bool `json:"tellLost"` // the family hears when the whole home is cut off
	LostMinutes int  `json:"lostMinutes"`
	// The rest is for the program in that home. It is only in force where the program says so, see homeInfo.Follows.
	Keep  bool     `json:"keep"` // work there while the server can't be reached: keep events and run flows, see alone.go
	Kinds []string `json:"kinds"`
	Days  int      `json:"days"`
}

var firstRules = homeRules{TellLost: true, LostMinutes: 5, Kinds: []string{"person", "vehicle"}, Days: 7}

// eventKinds are all that eventKind knows.
var eventKinds = []string{"person", "vehicle", "pet", "face", "line", "intrusion", "tamper", "motion"}

func (r homeRules) valid() bool {
	return r.LostMinutes >= 2 && r.LostMinutes <= 24*60 && r.Days >= 1 && r.Days <= 30 && len(r.Kinds) > 0 && len(r.Kinds) <= len(eventKinds) &&
		!slices.ContainsFunc(r.Kinds, func(k string) bool { return !slices.Contains(eventKinds, k) })
}

// rules returns the common rules, and those of the homes that have their own.
func (s *store) rules() (common homeRules, own map[int64]homeRules, err error) {
	common, own = firstRules, map[int64]homeRules{}
	rows, err := s.db.Query(`SELECT COALESCE(spoke_id, 0), rules FROM home_rules`)
	if err != nil {
		return common, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return common, nil, err
		}
		r := firstRules                 // a rule added later starts with its first value
		r.Kinds = slices.Clone(r.Kinds) // reading into it would write over the first values, and those of other homes
		if err := json.Unmarshal(raw, &r); err != nil {
			return common, nil, err
		}
		if id == 0 {
			common = r
		} else {
			own[id] = r
		}
	}
	return common, own, rows.Err()
}

func (s *store) saveRules(spokeID int64, r homeRules) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if spokeID == 0 {
		_, err = s.db.Exec(`INSERT INTO home_rules (spoke_id, rules) VALUES (NULL, $1) ON CONFLICT ((TRUE)) WHERE spoke_id IS NULL DO UPDATE SET rules = excluded.rules`, string(raw))
		return err
	}
	res, err := s.db.Exec(`INSERT INTO home_rules (spoke_id, rules) SELECT id, $2 FROM spokes WHERE id = $1 ON CONFLICT (spoke_id) DO UPDATE SET rules = excluded.rules`, spokeID, string(raw))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return nil
}

func (s *store) policyFor(spokeID int64) (homeRules, error) {
	common, own, err := s.rules()
	if r, ok := own[spokeID]; ok {
		return r, err
	}
	return common, err
}

// giveRules sends a home its rules, and notes whether its program follows them.
func (a *app) giveRules(ctx context.Context, l *spokeLink) {
	l.ruling.Lock() // one at a time, or older rules could arrive last
	defer l.ruling.Unlock()
	r, err := a.store.policyFor(l.id)
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		err = hub.sendPolicy(ctx, l.id, r)
	}
	if err != nil {
		slog.Info("the home does not follow its rules", "spoke", l.id, "err", err)
	}
	hub.mu.Lock()
	l.follows = err == nil
	hub.mu.Unlock()
}

/* ---------- a home that is cut off ---------- */

// watchHomes tells the family when a whole home is cut off, instead of one message for each camera there.
func (a *app) watchHomes(ctx context.Context) {
	news := homeNews{since: time.Now(), told: map[int64]bool{}}
	for sleep(ctx, 30*time.Second) {
		list, err := a.spokeList()
		if err != nil {
			slog.Error("homes", "err", err)
			continue
		}
		common, own, err := a.store.rules()
		if err != nil {
			slog.Error("home rules", "err", err)
			continue
		}
		cameras, err := a.store.cameras()
		if err != nil {
			slog.Error("homes", "err", err)
			continue
		}
		for _, s := range list {
			r, ok := own[s.ID]
			if !ok {
				r = common
			}
			m, tell := news.next(s, r, time.Now())
			if !tell {
				continue
			}
			ids := camerasIn(cameras, s.ID)
			a.tell(0, func(sees scope) message {
				if !sees.admin && !slices.ContainsFunc(ids, func(id string) bool { return sees.sees(id) }) {
					return message{}
				}
				return m
			})
		}
	}
}

type homeNews struct {
	since time.Time // after this server started, every home needs a moment to call
	told  map[int64]bool
}

func (n homeNews) next(s spokeInfo, r homeRules, now time.Time) (m message, tell bool) {
	switch {
	case s.JoinedAt == 0 || s.LockedAt > 0: // an admin shut it out and knows
		return m, false
	case s.Online:
		if !n.told[s.ID] {
			return m, false
		}
		delete(n.told, s.ID)
		return message{title: s.Name + " đã kết nối lại", body: "Camera ở đó xem được bình thường."}, true
	case n.told[s.ID] || !r.TellLost || now.Unix()-max(s.LastSeen, n.since.Unix()) < int64(r.LostMinutes)*60:
		return m, false
	}
	n.told[s.ID] = true
	return message{title: s.Name + " mất kết nối", body: "Kiểm tra thiết bị Spoke ở đó còn điện và còn mạng không."}, true
}

func homeOf(c camera) int64 {
	u, err := url.Parse(c.URL)
	if err != nil {
		return 0
	}
	id, _ := spokeOf(u.Hostname())
	return id
}

func camerasIn(list []camera, home int64) []string {
	ids := []string{}
	for _, c := range list {
		if homeOf(c) == home {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

/* ---------- what a home kept while it was cut off ---------- */

// lateEvent is one that a home sends after it is back. Key is its name there: sending it twice saves it once.
type lateEvent struct {
	Key     string `json:"key"`
	Camera  string `json:"camera"` // this server's ID of it
	Kind    string `json:"kind"`
	At      int64  `json:"at"`
	Picture []byte `json:"picture"` // JPEG, may be empty

	Run *spoke.Run `json:"run"` // it is not something seen but done
}

const maxLatePicture = 1 << 20

func init() {
	spokeCalls["events"] = func(a *app, _ context.Context, spokeID int64, data json.RawMessage) (any, error) {
		var list []lateEvent
		if err := json.Unmarshal(data, &list); err != nil {
			return nil, err
		}
		return a.saveLate(spokeID, list, time.Now())
	}
}

// saveLate keeps what happened while a home was cut off, and answers with the keys that the home may forget. Those are
// also the ones that will never be saved, such as events of a camera that was removed. It wakes no watch: it is old news.
func (a *app) saveLate(spokeID int64, list []lateEvent, now time.Time) ([]string, error) {
	cameras, err := a.store.cameras()
	if err != nil {
		return nil, err
	}
	here, done, seen, ran := camerasIn(cameras, spokeID), []string{}, map[string]int{}, 0
	for _, e := range list {
		if e.Run != nil && e.Key != "" && len(e.Key) <= 100 && e.At <= now.Add(time.Minute).Unix() && e.At >= now.Add(-eventRetention).Unix() {
			isNew, err := a.saveLateRun(e, spokeID, here, now)
			if err != nil {
				return done, err
			}
			if isNew {
				ran++
			}
			done = append(done, e.Key)
			continue
		}
		if e.Key == "" || len(e.Key) > 100 || !slices.Contains(here, e.Camera) || !slices.Contains(eventKinds, e.Kind) ||
			e.At > now.Add(time.Minute).Unix() || e.At < now.Add(-eventRetention).Unix() {
			slog.Info("late event left out", "spoke", spokeID, "camera", e.Camera, "kind", e.Kind, "at", e.At)
			done = append(done, e.Key)
			continue
		}
		if covered, err := a.store.coveredAt(e.Camera, time.Unix(e.At, 0)); err != nil {
			return done, err
		} else if covered {
			done = append(done, e.Key)
			continue
		}
		if len(e.Picture) > maxLatePicture || http.DetectContentType(e.Picture) != "image/jpeg" {
			e.Picture = nil
		}
		id, err := a.store.addLateEvent(e)
		if err != nil {
			return done, err // the home sends the rest again
		}
		done = append(done, e.Key)
		if id != 0 {
			seen[e.Camera]++
		}
	}
	if len(seen) > 0 || ran > 0 {
		name := "" // of the home
		if err := a.store.db.QueryRow(`SELECT name FROM spokes WHERE id = $1`, spokeID).Scan(&name); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return done, err
		}
		a.tell(0, func(s scope) message {
			n := 0
			for id, count := range seen {
				if s.sees(id) {
					n += count
				}
			}
			alone := fmt.Sprintf("Spoke ở đó đã tự chạy luồng %d lần trong lúc mất kết nối.", ran)
			switch runs := ran > 0 && (s.all || s.admin); {
			case n == 0 && !runs:
				return message{}
			case n == 0:
				return message{title: name + " vẫn chạy lúc mất mạng", body: alone}
			case !runs:
				alone = "Đây là những gì camera ở đó thấy trong lúc mất kết nối."
			}
			return message{title: fmt.Sprintf("%s gửi bù %d sự kiện", name, n), body: alone}
		})
	}
	return done, nil
}

// addLateEvent saves the event with its picture, or returns 0 when it is there already.
func (s *store) addLateEvent(e lateEvent) (id int64, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	err = tx.QueryRow(`INSERT INTO events (camera_id, kind, at, late_key) VALUES ($1, $2, $3, $4)
		ON CONFLICT (camera_id, late_key) WHERE late_key IS NOT NULL DO NOTHING RETURNING id`, e.Camera, e.Kind, e.At, e.Key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err == nil && len(e.Picture) > 0 {
		_, err = tx.Exec(`INSERT INTO event_pictures (event_id, picture) VALUES ($1, $2)`, id, e.Picture)
	}
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

/* ---------- the list ---------- */

type homeInfo struct {
	ID       int64      `json:"id"`   // 0: the home this server is in
	Name     string     `json:"name"` // empty for that one
	Online   bool       `json:"online"`
	Waiting  bool       `json:"waiting"` // not connected for the first time yet
	Locked   bool       `json:"locked"`  // an admin shut its machine out
	LastSeen int64      `json:"lastSeen"`
	Cameras  []string   `json:"cameras"` // that the caller may see
	Rules    *homeRules `json:"rules"`   // for admins, and not for home 0
	Own      bool       `json:"own"`     // it has its own rules
	Follows  bool       `json:"follows"` // its program does what the rules say
}

func (a *app) listHomes(w http.ResponseWriter, r *request) error {
	spokes, err := a.spokeList()
	if err != nil {
		return err
	}
	common, own, err := a.store.rules()
	if err != nil {
		return err
	}
	cameras, err := a.store.cameras()
	if err != nil {
		return err
	}
	cameras = slices.DeleteFunc(cameras, func(c camera) bool { return !r.scope.sees(c.ID) })
	homes := []homeInfo{{Online: true, Cameras: camerasIn(cameras, 0)}}
	for _, s := range spokes {
		h := homeInfo{ID: s.ID, Name: s.Name, Online: s.Online, Waiting: s.JoinedAt == 0, Locked: s.LockedAt > 0, LastSeen: s.LastSeen, Cameras: camerasIn(cameras, s.ID)}
		if r.user.Role == admin {
			rules, ok := own[s.ID]
			if h.Own = ok; !ok {
				rules = common
			}
			h.Rules = &rules
			if l := hub.get(s.ID); l != nil {
				hub.mu.Lock()
				h.Follows = l.follows
				hub.mu.Unlock()
			}
		} else if len(h.Cameras) == 0 {
			continue
		}
		homes = append(homes, h)
	}
	out := map[string]any{"homes": homes}
	if r.user.Role == admin {
		out["rules"] = common
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// putRules changes the common rules, or gives one home its own.
func (a *app) putRules(w http.ResponseWriter, r *request) error {
	in := homeRules{}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if !in.valid() {
		return badRequest("Quy tắc không hợp lệ. Hãy chọn ít nhất một loại sự kiện.")
	}
	slices.SortFunc(in.Kinds, func(a, b string) int { return cmp.Compare(slices.Index(eventKinds, a), slices.Index(eventKinds, b)) })
	in.Kinds = slices.Compact(in.Kinds)
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id == 0 && r.PathValue("id") != "" { // only the other route is about every home
		return errNotFound
	}
	if err := a.store.saveRules(id, in); err != nil {
		return err
	}
	a.giveRulesAgain()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) removeRules(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if _, err := a.store.db.Exec(`DELETE FROM home_rules WHERE spoke_id = $1`, id); err != nil {
		return err
	}
	a.giveRulesAgain()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) giveRulesAgain() {
	go hub.each(func(l *spokeLink) {
		a.giveRules(context.Background(), l)
		a.giveSetup(context.Background(), l, false)
		a.giveFinder(context.Background(), l, false)
	})
}
