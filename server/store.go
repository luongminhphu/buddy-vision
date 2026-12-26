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
  created_at   INTEGER NOT NULL
) STRICT;
CREATE TABLE IF NOT EXISTS users (
  id             INTEGER PRIMARY KEY,
  provider       TEXT NOT NULL CHECK (provider IN ('google', 'entra')),
  principal      TEXT NOT NULL, -- Google: lower-case email. Entra: object ID
  role           TEXT NOT NULL CHECK (role IN ('admin', 'operator', 'viewer')),
  name           TEXT NOT NULL,
  subject        TEXT, -- the provider's account ID, bound at the first sign-in
  totp_enc       BLOB,
  totp_last_step INTEGER NOT NULL DEFAULT 0, -- 0 until the first code is accepted
  UNIQUE (provider, principal)
) STRICT;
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
	rows, err := s.db.Query(`SELECT id, name, url, username FROM cameras ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []camera{}
	for rows.Next() {
		var c camera
		if err := rows.Scan(&c.ID, &c.Name, &c.URL, &c.Username); err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

func (s *store) camera(id string) (camera, error) {
	c := camera{ID: id}
	var enc []byte
	err := s.db.QueryRow(`SELECT name, url, username, password_enc FROM cameras WHERE id = ?`, id).
		Scan(&c.Name, &c.URL, &c.Username, &enc)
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

const userColumns = `u.id, u.provider, u.principal, u.role, u.name, u.totp_enc, u.totp_last_step`

func (s *store) scanUser(row *sql.Row) (user, error) {
	var u user
	var enc []byte
	err := row.Scan(&u.ID, &u.Provider, &u.Principal, &u.Role, &u.Name, &enc, &u.TOTPLastStep)
	if errors.Is(err, sql.ErrNoRows) {
		return u, errNotFound
	}
	if err == nil && enc != nil {
		u.TOTPSecret, err = s.open(enc)
	}
	return u, err
}

func (s *store) users() ([]user, error) {
	rows, err := s.db.Query(`SELECT id, provider, principal, role, name FROM users ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []user{}
	for rows.Next() {
		var u user
		if err := rows.Scan(&u.ID, &u.Provider, &u.Principal, &u.Role, &u.Name); err != nil {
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
		RETURNING id, provider, principal, role, name, totp_enc, totp_last_step`,
		subject, name, s.seal(secret), provider, principal, subject))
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

const eventRetention = 30 * 24 * time.Hour

type event struct {
	ID         int64  `json:"id"`
	CameraID   string `json:"cameraId"`
	CameraName string `json:"cameraName"`
	Kind       string `json:"kind"`
	At         int64  `json:"at"` // Unix seconds
}

func (s *store) addEvent(cameraID, kind string, at time.Time) error {
	if _, err := s.db.Exec(`DELETE FROM events WHERE at < ?`, at.Add(-eventRetention).Unix()); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO events (camera_id, kind, at) VALUES (?, ?, ?)`, cameraID, kind, at.Unix())
	return err
}

// events returns up to 50 events older than the given ID, newest first.
func (s *store) events(before int64) ([]event, error) {
	rows, err := s.db.Query(`SELECT e.id, e.camera_id, c.name, e.kind, e.at FROM events e JOIN cameras c ON c.id = e.camera_id
		WHERE e.id < ? ORDER BY e.id DESC LIMIT 50`, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []event{}
	for rows.Next() {
		var e event
		if err := rows.Scan(&e.ID, &e.CameraID, &e.CameraName, &e.Kind, &e.At); err != nil {
			return nil, err
		}
		list = append(list, e)
	}
	return list, rows.Err()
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
