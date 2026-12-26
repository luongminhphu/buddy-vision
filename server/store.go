package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS cameras (
  id           TEXT PRIMARY KEY,
  name         TEXT NOT NULL CHECK (name <> ''),
  url          TEXT NOT NULL UNIQUE,
  username     TEXT NOT NULL,
  password_enc BLOB NOT NULL,
  created_at   INTEGER NOT NULL,
  place_id     INTEGER REFERENCES places(id) ON DELETE SET NULL
) STRICT;
CREATE TABLE IF NOT EXISTS places (
  id        INTEGER PRIMARY KEY,
  parent_id INTEGER REFERENCES places(id) ON DELETE SET NULL,
  kind      TEXT NOT NULL CHECK (kind IN ('site', 'building', 'floor', 'room', 'open')),
  name      TEXT NOT NULL CHECK (name <> ''),
  address   TEXT NOT NULL
) STRICT;
CREATE TABLE IF NOT EXISTS users (
  id             INTEGER PRIMARY KEY,
  provider       TEXT NOT NULL CHECK (provider IN ('google', 'entra', 'email')),
  principal      TEXT NOT NULL, -- Google and email: lower-case address. Entra: object ID
  role           TEXT NOT NULL CHECK (role IN ('admin', 'operator', 'viewer')),
  name           TEXT NOT NULL,
  subject        TEXT, -- the provider's account ID, bound at the first sign-in
  limited        INTEGER NOT NULL DEFAULT 0, -- 1: sees only what the access table lists
  totp_enc       BLOB,
  totp_last_step INTEGER NOT NULL DEFAULT 0, -- 0 until the first code is accepted
  UNIQUE (provider, principal)
) STRICT;
CREATE TABLE IF NOT EXISTS access (
  user_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  place_id  INTEGER REFERENCES places(id) ON DELETE CASCADE,
  camera_id TEXT REFERENCES cameras(id) ON DELETE CASCADE,
  CHECK ((place_id IS NULL) <> (camera_id IS NULL))
) STRICT;
CREATE INDEX IF NOT EXISTS access_user ON access(user_id);
CREATE TABLE IF NOT EXISTS sessions (
  token_hash  TEXT PRIMARY KEY,
  user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at  INTEGER NOT NULL,
  last_seen   INTEGER NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS sessions_user ON sessions(user_id);
CREATE TABLE IF NOT EXISTS layouts (
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  layout  TEXT NOT NULL
) STRICT;
CREATE TABLE IF NOT EXISTS events (
  id        INTEGER PRIMARY KEY,
  camera_id TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
  kind      TEXT NOT NULL,
  at        INTEGER NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS events_camera ON events(camera_id);
CREATE INDEX IF NOT EXISTS events_at ON events(at);
CREATE TABLE IF NOT EXISTS event_pictures (
  event_id INTEGER PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,
  picture  BLOB NOT NULL
) STRICT;
CREATE TABLE IF NOT EXISTS subjects (
  id   INTEGER PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('person', 'vehicle', 'pet', 'object')),
  name TEXT NOT NULL CHECK (name <> ''),
  note TEXT NOT NULL,
  auto INTEGER NOT NULL
) STRICT;
CREATE TABLE IF NOT EXISTS labels (
  event_id   INTEGER NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  subject_id INTEGER NOT NULL REFERENCES subjects(id) ON DELETE CASCADE,
  guess      INTEGER NOT NULL, -- 1 while only the AI thinks so
  PRIMARY KEY (event_id, subject_id)
) STRICT;
CREATE INDEX IF NOT EXISTS labels_subject ON labels(subject_id);
CREATE TABLE IF NOT EXISTS samples ( -- outlives the event, which is deleted after a month
  id         INTEGER PRIMARY KEY,
  subject_id INTEGER NOT NULL REFERENCES subjects(id) ON DELETE CASCADE,
  event_id   INTEGER NOT NULL,
  camera_id  TEXT NOT NULL,
  at         INTEGER NOT NULL,
  picture    BLOB NOT NULL,
  UNIQUE (subject_id, event_id)
) STRICT;
CREATE TABLE IF NOT EXISTS watches (
  id         INTEGER PRIMARY KEY,
  kind       TEXT NOT NULL CHECK (kind IN ('door', 'shutter', 'light', 'delivery', 'person', 'route')),
  name       TEXT NOT NULL CHECK (name <> ''),
  camera_id  TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
  from_camera_id TEXT REFERENCES cameras(id) ON DELETE CASCADE, -- route only: where the walk starts
  minutes    INTEGER NOT NULL CHECK (minutes >= 0),
  from_time  TEXT NOT NULL, -- "22:00", or empty for all day
  to_time    TEXT NOT NULL,
  enabled    INTEGER NOT NULL,
  open_since INTEGER NOT NULL DEFAULT 0, -- 0 while closed or off
  checked_at INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE TABLE IF NOT EXISTS alerts (
  id       INTEGER PRIMARY KEY,
  watch_id INTEGER NOT NULL REFERENCES watches(id) ON DELETE CASCADE,
  text     TEXT NOT NULL,
  at       INTEGER NOT NULL,
  taken_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
  ended_at INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE UNIQUE INDEX IF NOT EXISTS alerts_standing ON alerts(watch_id) WHERE ended_at = 0;
CREATE TABLE IF NOT EXISTS devices (
  token   TEXT PRIMARY KEY, -- Apple push token
  sandbox INTEGER NOT NULL,
  session TEXT NOT NULL REFERENCES sessions(token_hash) ON DELETE CASCADE
) STRICT;
CREATE TABLE IF NOT EXISTS house (
  id  INTEGER PRIMARY KEY CHECK (id = 1), -- one server, one home
  map TEXT NOT NULL
) STRICT;
CREATE TABLE IF NOT EXISTS questions (
  id            INTEGER PRIMARY KEY,
  text          TEXT NOT NULL CHECK (text <> ''),
  camera_id     TEXT REFERENCES cameras(id) ON DELETE CASCADE, -- NULL means every camera
  every_minutes INTEGER NOT NULL CHECK (every_minutes >= 0),
  answer        TEXT NOT NULL DEFAULT '',
  state         TEXT NOT NULL DEFAULT '',
  answered_at   INTEGER NOT NULL DEFAULT 0
) STRICT;
`

const (
	sessionIdle     = 30 * 24 * time.Hour
	sessionAbsolute = 90 * 24 * time.Hour
)

var errNotFound = errors.New("not found")

type store struct {
	db   *sql.DB
	aead cipher.AEAD
}

type camera struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Username string `json:"username"`
	Password string `json:"-"`
	PlaceID  int64  `json:"placeId"` // 0 when in no place
	Offline  bool   `json:"offline"` // this and Events are filled in for the list only
	Events   string `json:"events"`  // "" when events arrive, "failed" or "none" when this camera reports nothing
}

type role string

const (
	viewer   role = "viewer"
	operator role = "operator"
	admin    role = "admin"
)

var roleRank = map[role]int{viewer: 1, operator: 2, admin: 3}

// allows is false for any role it does not know.
func (r role) allows(min role) bool { return roleRank[r] > 0 && roleRank[r] >= roleRank[min] }

type user struct {
	ID           int64  `json:"id"`
	Provider     string `json:"provider"`
	Principal    string `json:"principal"`
	Role         role   `json:"role"`
	Name         string `json:"name"`
	Limited      bool   `json:"-"`
	Protected    bool   `json:"protected"` // named in BV_ADMINS, so it cannot be changed in the app
	TOTPSecret   []byte `json:"-"`
	TOTPLastStep int64  `json:"-"`
}

func openStore(dir string, key []byte) (*store, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "buddy-vision.db")+
		"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return &store{db: db, aead: aead}, nil
}

func (s *store) seal(plain []byte) []byte {
	nonce := make([]byte, s.aead.NonceSize())
	rand.Read(nonce)
	return s.aead.Seal(nonce, nonce, plain, nil)
}

func (s *store) open(sealed []byte) ([]byte, error) {
	n := s.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("encrypted value is too short")
	}
	plain, err := s.aead.Open(nil, sealed[:n], sealed[n:], nil)
	if err != nil {
		return nil, errors.New("cannot decrypt stored secret: was BV_SECRET_KEY changed?")
	}
	return plain, nil
}

func (s *store) cameras() ([]camera, error) {
	rows, err := s.db.Query(`SELECT id, name, url, username, COALESCE(place_id, 0) FROM cameras ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []camera{}
	for rows.Next() {
		var c camera
		if err := rows.Scan(&c.ID, &c.Name, &c.URL, &c.Username, &c.PlaceID); err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

func (s *store) camera(id string) (camera, error) {
	c := camera{ID: id}
	var enc []byte
	err := s.db.QueryRow(`SELECT name, url, username, password_enc, COALESCE(place_id, 0) FROM cameras WHERE id = ?`, id).
		Scan(&c.Name, &c.URL, &c.Username, &enc, &c.PlaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return c, errNotFound
	}
	if err != nil {
		return c, err
	}
	pw, err := s.open(enc)
	c.Password = string(pw)
	return c, err
}

func (s *store) saveCamera(c camera) error {
	_, err := s.db.Exec(`INSERT INTO cameras (id, name, url, username, password_enc, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, url = excluded.url,
		  username = excluded.username, password_enc = excluded.password_enc`,
		c.ID, c.Name, c.URL, c.Username, s.seal([]byte(c.Password)), time.Now().Unix())
	return err
}

func (s *store) deleteCamera(id string) error {
	res, err := s.db.Exec(`DELETE FROM cameras WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return nil
}

const userColumns = `u.id, u.provider, u.principal, u.role, u.name, u.limited, u.totp_enc, u.totp_last_step`

func (s *store) scanUser(row *sql.Row) (user, error) {
	var u user
	var enc []byte
	err := row.Scan(&u.ID, &u.Provider, &u.Principal, &u.Role, &u.Name, &u.Limited, &enc, &u.TOTPLastStep)
	if errors.Is(err, sql.ErrNoRows) {
		return u, errNotFound
	}
	if err == nil && enc != nil {
		u.TOTPSecret, err = s.open(enc)
	}
	return u, err
}

func (s *store) users() ([]user, error) {
	rows, err := s.db.Query(`SELECT id, provider, principal, role, name, limited FROM users ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []user{}
	for rows.Next() {
		var u user
		if err := rows.Scan(&u.ID, &u.Provider, &u.Principal, &u.Role, &u.Name, &u.Limited); err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	return list, rows.Err()
}

func (s *store) userByID(id int64) (user, error) {
	return s.scanUser(s.db.QueryRow(`SELECT `+userColumns+` FROM users u WHERE u.id = ?`, id))
}

// putUser adds a person or changes the role of one already there.
func (s *store) putUser(provider, principal string, r role) error {
	_, err := s.db.Exec(`INSERT INTO users (provider, principal, role, name) VALUES (?, ?, ?, ?)
		ON CONFLICT (provider, principal) DO UPDATE SET role = excluded.role`, provider, principal, r, principal)
	return err
}

func (s *store) deleteUser(id int64) error {
	_, err := s.db.Exec(`DELETE FROM users WHERE id = ?`, id)
	return err
}

// signIn returns the person an identity belongs to, or errNotFound if nobody added them. The
// provider's account ID is bound the first time, so a recycled email address does not inherit
// access. A person without an authenticator gets a secret, enrolled once a code is accepted.
func (s *store) signIn(provider, principal, subject, name string) (user, error) {
	secret := make([]byte, 20)
	rand.Read(secret)
	return s.scanUser(s.db.QueryRow(`UPDATE users AS u SET subject = ?, name = ?, totp_enc = COALESCE(totp_enc, ?)
		WHERE provider = ? AND principal = ? AND (subject IS NULL OR subject = ?)
		RETURNING id, provider, principal, role, name, limited, totp_enc, totp_last_step`,
		subject, name, s.seal(secret), provider, principal, subject))
}

func (s *store) isMember(provider, principal string) (yes bool, err error) {
	err = s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM users WHERE provider = ? AND principal = ?)`, provider, principal).Scan(&yes)
	return yes, err
}

// useTOTPStep marks a time step as used and reports false if it, or a later one, already was.
func (s *store) useTOTPStep(userID, step int64) (bool, error) {
	res, err := s.db.Exec(`UPDATE users SET totp_last_step = ? WHERE id = ? AND totp_last_step < ?`, step, userID, step)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// resetMFA makes the user enrol an authenticator again and signs out all their devices.
func (s *store) resetMFA(userID int64) error {
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return err
	}
	res, err := s.db.Exec(`UPDATE users SET totp_enc = NULL, totp_last_step = 0 WHERE id = ?`, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return nil
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func (s *store) createSession(userID int64) (string, error) {
	now := time.Now()
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE last_seen < ? OR created_at < ?`,
		now.Add(-sessionIdle).Unix(), now.Add(-sessionAbsolute).Unix()); err != nil {
		return "", err
	}
	token := rand.Text() + rand.Text()
	_, err := s.db.Exec(`INSERT INTO sessions (token_hash, user_id, created_at, last_seen) VALUES (?, ?, ?, ?)`,
		hashToken(token), userID, now.Unix(), now.Unix())
	return token, err
}

func (s *store) sessionUser(h string) (user, error) {
	now := time.Now()
	u, err := s.scanUser(s.db.QueryRow(`SELECT `+userColumns+` FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.last_seen >= ? AND s.created_at >= ?`,
		h, now.Add(-sessionIdle).Unix(), now.Add(-sessionAbsolute).Unix()))
	if err != nil {
		return u, err
	}
	// One write an hour is enough for a 30-day idle limit.
	_, err = s.db.Exec(`UPDATE sessions SET last_seen = ? WHERE token_hash = ? AND last_seen < ?`,
		now.Unix(), h, now.Add(-time.Hour).Unix())
	return u, err
}

func (s *store) deleteSession(h string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, h)
	return err
}

const (
	eventRetention = 30 * 24 * time.Hour
	keepPictures   = 5000 // about 200 MB
)

type event struct {
	ID         int64   `json:"id"`
	CameraID   string  `json:"cameraId"`
	CameraName string  `json:"cameraName"`
	Kind       string  `json:"kind"`
	At         int64   `json:"at"` // Unix seconds
	Picture    bool    `json:"picture"`
	Labels     []label `json:"labels"`
}

func (s *store) addEvent(cameraID, kind string, at time.Time) (int64, error) {
	if _, err := s.db.Exec(`DELETE FROM events WHERE at < ?`, at.Add(-eventRetention).Unix()); err != nil {
		return 0, err
	}
	res, err := s.db.Exec(`INSERT INTO events (camera_id, kind, at) VALUES (?, ?, ?)`, cameraID, kind, at.Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// addEventPicture keeps what the camera saw, for the newest events only.
func (s *store) addEventPicture(id int64, picture []byte) error {
	if _, err := s.db.Exec(`DELETE FROM event_pictures WHERE event_id <= ?`, id-keepPictures); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO event_pictures (event_id, picture) VALUES (?, ?)`, id, picture)
	return err
}

func (s *store) eventPicture(id int64) (picture []byte, cameraID string, err error) {
	err = s.db.QueryRow(`SELECT p.picture, e.camera_id FROM event_pictures p JOIN events e ON e.id = p.event_id WHERE p.event_id = ?`, id).Scan(&picture, &cameraID)
	if errors.Is(err, sql.ErrNoRows) {
		err = errNotFound
	}
	return picture, cameraID, err
}

// eventFilter narrows the list; empty fields match everything.
type eventFilter struct {
	before       int64 // event ID
	until        int64 // Unix time
	camera, kind string
	scope        scope
	subject      int64 // 0 for any
}

// events returns up to 50 events, newest first.
func (s *store) events(f eventFilter) ([]event, error) {
	rows, err := s.db.Query(`SELECT e.id, e.camera_id, c.name, e.kind, e.at, p.event_id IS NOT NULL
		FROM events e JOIN cameras c ON c.id = e.camera_id LEFT JOIN event_pictures p ON p.event_id = e.id
		WHERE e.id < ? AND e.at < ? AND (? = '' OR e.camera_id = ?) AND (? = '' OR e.kind = ?)
		AND (? OR e.camera_id IN (SELECT value FROM json_each(?)))
		AND (? = 0 OR e.id IN (SELECT event_id FROM labels WHERE subject_id = ?)) ORDER BY e.id DESC LIMIT 50`,
		f.before, f.until, f.camera, f.camera, f.kind, f.kind, f.scope.all, f.scope.jsonList(), f.subject, f.subject)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []event{}
	for rows.Next() {
		var e event
		if err := rows.Scan(&e.ID, &e.CameraID, &e.CameraName, &e.Kind, &e.At, &e.Picture); err != nil {
			return nil, err
		}
		list = append(list, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return list, s.addLabels(list)
}

func (s *store) houseMap() ([]byte, error) {
	var raw []byte
	err := s.db.QueryRow(`SELECT map FROM house`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return raw, err
}

func (s *store) saveHouseMap(raw []byte) error {
	_, err := s.db.Exec(`INSERT INTO house (id, map) VALUES (1, ?) ON CONFLICT (id) DO UPDATE SET map = excluded.map`, string(raw))
	return err
}

func (s *store) questions() ([]question, error) {
	rows, err := s.db.Query(`SELECT id, text, COALESCE(camera_id, ''), every_minutes, answer, state, answered_at FROM questions ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []question{}
	for rows.Next() {
		var q question
		if err := rows.Scan(&q.ID, &q.Text, &q.CameraID, &q.EveryMinutes, &q.Answer, &q.State, &q.AnsweredAt); err != nil {
			return nil, err
		}
		list = append(list, q)
	}
	return list, rows.Err()
}

func (s *store) addQuestion(q question) error {
	_, err := s.db.Exec(`INSERT INTO questions (text, camera_id, every_minutes) VALUES (?, NULLIF(?, ''), ?)`, q.Text, q.CameraID, q.EveryMinutes)
	return err
}

func (s *store) saveAnswer(q question) error {
	_, err := s.db.Exec(`UPDATE questions SET answer = ?, state = ?, answered_at = ? WHERE id = ?`, q.Answer, q.State, q.AnsweredAt, q.ID)
	return err
}

func (s *store) deleteQuestion(id int64) error {
	_, err := s.db.Exec(`DELETE FROM questions WHERE id = ?`, id)
	return err
}

func (s *store) layout(userID int64) (layout, error) {
	var raw []byte
	err := s.db.QueryRow(`SELECT layout FROM layouts WHERE user_id = ?`, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultLayout, nil
	}
	if err != nil {
		return layout{}, err
	}
	var l layout
	return l, json.Unmarshal(raw, &l)
}

func (s *store) saveLayout(userID int64, raw []byte) error {
	_, err := s.db.Exec(`INSERT INTO layouts (user_id, layout) VALUES (?, ?)
		ON CONFLICT (user_id) DO UPDATE SET layout = excluded.layout`, userID, string(raw))
	return err
}

func (s *store) watches() ([]watch, error) {
	rows, err := s.db.Query(`SELECT id, kind, name, camera_id, COALESCE(from_camera_id, ''), minutes, from_time, to_time, enabled, open_since, checked_at FROM watches ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []watch{}
	for rows.Next() {
		var w watch
		if err := rows.Scan(&w.ID, &w.Kind, &w.Name, &w.CameraID, &w.FromCameraID, &w.Minutes, &w.From, &w.To, &w.Enabled, &w.openSince, &w.checkedAt); err != nil {
			return nil, err
		}
		list = append(list, w)
	}
	return list, rows.Err()
}

// saveWatch starts a changed watch afresh, so its old alert cannot stand for the new settings.
func (s *store) saveWatch(w watch) error {
	if w.ID == 0 {
		_, err := s.db.Exec(`INSERT INTO watches (kind, name, camera_id, from_camera_id, minutes, from_time, to_time, enabled) VALUES (?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?)`,
			w.Kind, w.Name, w.CameraID, w.FromCameraID, w.Minutes, w.From, w.To, w.Enabled)
		return err
	}
	res, err := s.db.Exec(`UPDATE watches SET kind = ?, name = ?, camera_id = ?, from_camera_id = NULLIF(?, ''), minutes = ?, from_time = ?, to_time = ?, enabled = ?, checked_at = 0 WHERE id = ?`,
		w.Kind, w.Name, w.CameraID, w.FromCameraID, w.Minutes, w.From, w.To, w.Enabled, w.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return s.setOpenSince(w.ID, 0, time.Now())
}

func (s *store) deleteWatch(id int64) error {
	_, err := s.db.Exec(`DELETE FROM watches WHERE id = ?`, id)
	return err
}

// claimLook reports whether it is time to look again, and starts the wait for the next look.
func (s *store) claimLook(id int64, now time.Time, every time.Duration) (bool, error) {
	res, err := s.db.Exec(`UPDATE watches SET checked_at = ? WHERE id = ? AND checked_at <= ?`, now.Unix(), id, now.Add(-every).Unix())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// setOpenSince records since when something is open; 0 means closed, which ends its alert.
func (s *store) setOpenSince(id, since int64, now time.Time) error {
	if _, err := s.db.Exec(`UPDATE watches SET open_since = ? WHERE id = ?`, since, id); err != nil || since != 0 {
		return err
	}
	_, err := s.db.Exec(`UPDATE alerts SET ended_at = ? WHERE watch_id = ? AND ended_at = 0`, now.Unix(), id)
	return err
}

// addAlert reports false when this watch already has an alert that has not ended.
func (s *store) addAlert(w watch, text string, now time.Time) (bool, error) {
	res, err := s.db.Exec(`INSERT INTO alerts (watch_id, text, at) SELECT ?, ?, ?
		WHERE NOT EXISTS (SELECT 1 FROM alerts WHERE watch_id = ? AND ended_at = 0)`, w.ID, text, now.Unix(), w.ID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// endOldAlerts ends alerts about a moment, and forgets everything past the event retention.
func (s *store) endOldAlerts(before time.Time) error {
	_, err := s.db.Exec(`UPDATE alerts SET ended_at = at + ? WHERE ended_at = 0 AND at < ?
		AND watch_id IN (SELECT id FROM watches WHERE kind IN ('delivery', 'person', 'route'))`, int64(alertFor.Seconds()), before.Unix())
	if err == nil {
		_, err = s.db.Exec(`DELETE FROM alerts WHERE at < ?`, before.Add(-eventRetention).Unix())
	}
	return err
}

const alertColumns = `a.id, a.watch_id, a.text, w.kind, w.camera_id, c.name, COALESCE(w.from_camera_id, ''), a.at, COALESCE(a.taken_by, 0), COALESCE(u.name, ''), a.ended_at
	FROM alerts a JOIN watches w ON w.id = a.watch_id JOIN cameras c ON c.id = w.camera_id LEFT JOIN users u ON u.id = a.taken_by`

func scanAlert(row interface{ Scan(...any) error }) (alert, error) {
	var x alert
	err := row.Scan(&x.ID, &x.WatchID, &x.Text, &x.Kind, &x.CameraID, &x.CameraName, &x.FromCameraID, &x.At, &x.takenByID, &x.TakenBy, &x.EndedAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = errNotFound
	}
	return x, err
}

func (s *store) alerts() ([]alert, error) {
	rows, err := s.db.Query(`SELECT ` + alertColumns + ` ORDER BY a.id DESC LIMIT 30`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []alert{}
	for rows.Next() {
		x, err := scanAlert(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, x)
	}
	return list, rows.Err()
}

var errTaken = errors.New("alert already taken")

// takeAlert returns the alert, with errTaken when someone else was first.
func (s *store) takeAlert(id, userID int64) (alert, error) {
	res, err := s.db.Exec(`UPDATE alerts SET taken_by = ? WHERE id = ? AND (taken_by IS NULL OR taken_by = ?)`, userID, id, userID)
	if err != nil {
		return alert{}, err
	}
	n, _ := res.RowsAffected()
	x, err := scanAlert(s.db.QueryRow(`SELECT `+alertColumns+` WHERE a.id = ?`, id))
	if err == nil && n == 0 {
		err = errTaken
	}
	return x, err
}

// releaseAlert gives an alert back, if this person is the one who took it.
func (s *store) releaseAlert(id, userID int64) (alert, error) {
	res, err := s.db.Exec(`UPDATE alerts SET taken_by = NULL WHERE id = ? AND taken_by = ?`, id, userID)
	if err != nil {
		return alert{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return alert{}, errNotFound
	}
	return scanAlert(s.db.QueryRow(`SELECT `+alertColumns+` WHERE a.id = ?`, id))
}

// addDevice ties a phone to its session, so signing out also stops its notifications.
func (s *store) addDevice(token string, sandbox bool, session string) error {
	_, err := s.db.Exec(`INSERT INTO devices (token, sandbox, session) VALUES (?, ?, ?)
		ON CONFLICT (token) DO UPDATE SET sandbox = excluded.sandbox, session = excluded.session`, token, sandbox, session)
	return err
}

func (s *store) devices(exceptUser int64) ([]device, error) {
	rows, err := s.db.Query(`SELECT d.token, d.sandbox, u.id, u.role, u.limited FROM devices d
		JOIN sessions s ON s.token_hash = d.session JOIN users u ON u.id = s.user_id WHERE s.user_id <> ?`, exceptUser)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []device
	for rows.Next() {
		var d device
		if err := rows.Scan(&d.token, &d.sandbox, &d.user.ID, &d.user.Role, &d.user.Limited); err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	return list, rows.Err()
}

func (s *store) removeDevice(token string) error {
	_, err := s.db.Exec(`DELETE FROM devices WHERE token = ?`, token)
	return err
}
