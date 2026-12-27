package main

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// A backup is one encrypted file with everything that people set up and labelled. The server makes one every night, or
// when an admin chose, on its own disk; an admin can download one under a password of their choice, and go back to any of them. The file carries the
// secret key it was made with, so it can be read on a new server too.

const (
	backupMagic   = "BVBACKUP1"
	backupEnding  = ".bvbackup"
	keptUndo      = 2 // made right before going back or updating
	backupBlock   = 64 << 10
	maxBackupSize = 1 << 30
	maxDatabase   = 8 << 30 // unpacked
	backupWait    = 15 * time.Minute
	minPassword   = 10
)

// Tests replace these.
var (
	backupDir        = "/backups"
	passwordRounds   = 600_000
	errWrongPassword = errors.New("wrong password, or a damaged backup")
	errNotBackup     = errors.New("not a backup")
	errNewerBackup   = errors.New("made by a newer version")
)

// notKept are measurements, pictures of past events and what lets a device in. None of it should come back, or it fills up by itself.
var notKept = []string{"event_pictures", "people", "camera_samples", "flows", "flow_hours", "child_sightings", "child_looks", "sessions", "devices", "diagnosis", "camera_options"}

/* ---------- the encrypted file ---------- */

// A sealedWriter encrypts in blocks. Each is bound to its place, and the last one is marked, so a file that was cut or shuffled is refused.
type sealedWriter struct {
	w     io.Writer
	aead  cipher.AEAD
	block uint64
	buf   []byte
}

func blockNonce(n uint64, last bool) []byte {
	nonce := make([]byte, 12)
	binary.BigEndian.PutUint64(nonce[3:], n)
	if last {
		nonce[11] = 1
	}
	return nonce
}

func (s *sealedWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		if len(s.buf) == backupBlock { // only now is it certain not to be the last
			if err := s.flush(false); err != nil {
				return 0, err
			}
		}
		take := min(len(p), backupBlock-len(s.buf))
		s.buf, p = append(s.buf, p[:take]...), p[take:]
	}
	return n, nil
}

func (s *sealedWriter) flush(last bool) error {
	_, err := s.w.Write(s.aead.Seal(nil, blockNonce(s.block, last), s.buf, nil))
	s.block, s.buf = s.block+1, s.buf[:0]
	return err
}

type sealedReader struct {
	r     *bufio.Reader
	aead  cipher.AEAD
	block uint64
	plain []byte
	last  bool
}

func (s *sealedReader) Read(p []byte) (int, error) {
	for len(s.plain) == 0 {
		if s.last {
			return 0, io.EOF
		}
		raw := make([]byte, backupBlock+s.aead.Overhead())
		n, err := io.ReadFull(s.r, raw)
		if err != nil && err != io.ErrUnexpectedEOF {
			return 0, errWrongPassword
		}
		if _, err := s.r.Peek(1); err != nil {
			s.last = true
		}
		if s.plain, err = s.aead.Open(nil, blockNonce(s.block, s.last), raw[:n], nil); err != nil {
			return 0, errWrongPassword
		}
		s.block++
	}
	n := copy(p, s.plain)
	s.plain = s.plain[n:]
	return n, nil
}

// backupKey is made from the password, or from the server's own key when there is none.
func backupKey(secret []byte, password string, salt []byte) (cipher.AEAD, error) {
	var key []byte
	var err error
	if password == "" {
		key, err = hkdf.Key(sha256.New, secret, salt, "buddy-vision backup", 32)
	} else {
		key, err = pbkdf2.Key(sha256.New, password, salt, passwordRounds, 32)
	}
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

/* ---------- what is in it ---------- */

type backupHead struct {
	MadeAt int64         `json:"madeAt"`
	Key    []byte        `json:"key"` // that the passwords inside are encrypted with
	Tables []backupTable `json:"tables"`
}

type backupTable struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
}

// A tableWriter cuts what the database sends into pieces, each after its length. A length of 0 ends the table.
type tableWriter struct{ w io.Writer }

func (t tableWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := binary.Write(t.w, binary.BigEndian, uint32(len(p))); err != nil {
		return 0, err
	}
	return t.w.Write(p)
}

type tableReader struct {
	r    io.Reader
	left uint32
	done bool
}

func (t *tableReader) Read(p []byte) (int, error) {
	if t.left == 0 && !t.done {
		if err := binary.Read(t.r, binary.BigEndian, &t.left); err != nil {
			return 0, noEOF(err)
		}
		t.done = t.left == 0
	}
	if t.done {
		return 0, io.EOF
	}
	n, err := t.r.Read(p[:min(len(p), int(t.left))])
	t.left -= uint32(n)
	return n, noEOF(err)
}

// noEOF keeps a file that ends too early from looking complete.
func noEOF(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// tables lists every table with its columns, one that others refer to before them.
func tables(ctx context.Context, tx pgx.Tx) ([]backupTable, error) {
	rows, err := tx.Query(ctx, `SELECT c.relname, array_agg(a.attname::TEXT ORDER BY a.attnum),
		ARRAY(SELECT DISTINCT f.relname::TEXT FROM pg_constraint k JOIN pg_class f ON f.oid = k.confrelid WHERE k.conrelid = c.oid AND k.contype = 'f' AND f.oid <> c.oid)
		FROM pg_class c JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped AND a.attgenerated = ''
		WHERE c.relkind = 'r' AND c.relnamespace = current_schema()::regnamespace GROUP BY c.oid, c.relname ORDER BY c.relname`)
	if err != nil {
		return nil, err
	}
	type found struct {
		backupTable
		after []string
	}
	left, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (f found, err error) {
		return f, row.Scan(&f.Name, &f.Columns, &f.after)
	})
	if err != nil {
		return nil, err
	}
	var list []backupTable
	for len(left) > 0 {
		i := slices.IndexFunc(left, func(f found) bool {
			return !slices.ContainsFunc(f.after, func(name string) bool {
				return !slices.ContainsFunc(list, func(t backupTable) bool { return t.Name == name })
			})
		})
		if i < 0 {
			return nil, errors.New("tables refer to each other in a circle")
		}
		list, left = append(list, left[i].backupTable), slices.Delete(left, i, i+1)
	}
	return list, nil
}

// inTx runs work with the driver itself, which can copy whole tables.
func (s *store) inTx(ctx context.Context, options pgx.TxOptions, work func(pgx.Tx) error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Raw(func(driver any) error {
		return pgx.BeginTxFunc(ctx, driver.(*stdlib.Conn).Conn(), options, work)
	})
}

func (t backupTable) sql() string {
	columns := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		columns[i] = pgx.Identifier{c}.Sanitize()
	}
	return pgx.Identifier{t.Name}.Sanitize() + " (" + strings.Join(columns, ", ") + ")"
}

// backup writes one consistent moment of the database while everything goes on.
func (s *store) backup(ctx context.Context, out io.Writer, password string) error {
	salt := make([]byte, 16)
	rand.Read(salt)
	aead, err := backupKey(s.key, password, salt)
	if err != nil {
		return err
	}
	if _, err := out.Write(append([]byte(backupMagic), salt...)); err != nil {
		return err
	}
	sealed := &sealedWriter{w: out, aead: aead}
	zipped := gzip.NewWriter(sealed)
	err = s.inTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		all, err := tables(ctx, tx)
		if err != nil {
			return err
		}
		head := backupHead{MadeAt: time.Now().Unix(), Key: s.key, Tables: slices.DeleteFunc(all, func(t backupTable) bool { return slices.Contains(notKept, t.Name) })}
		raw, _ := json.Marshal(head)
		if _, err := (tableWriter{zipped}).Write(raw); err != nil {
			return err
		}
		for _, t := range head.Tables {
			if _, err := tx.Conn().PgConn().CopyTo(ctx, tableWriter{zipped}, "COPY "+t.sql()+" TO STDOUT"); err != nil {
				return fmt.Errorf("table %s: %w", t.Name, err)
			}
			if err := binary.Write(zipped, binary.BigEndian, uint32(0)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := zipped.Close(); err != nil {
		return err
	}
	return sealed.flush(true)
}

// openBackup checks the password and reads what the backup is.
func (s *store) openBackup(in io.Reader, password string) (io.Reader, backupHead, error) {
	var head backupHead
	start := make([]byte, len(backupMagic)+16)
	if _, err := io.ReadFull(in, start); err != nil || string(start[:len(backupMagic)]) != backupMagic {
		return nil, head, errNotBackup
	}
	aead, err := backupKey(s.key, password, start[len(backupMagic):])
	if err != nil {
		return nil, head, err
	}
	zipped, err := gzip.NewReader(&sealedReader{r: bufio.NewReader(in), aead: aead})
	if err != nil {
		return nil, head, err
	}
	content := bufio.NewReader(io.LimitReader(zipped, maxDatabase))
	var size uint32
	if err := binary.Read(content, binary.BigEndian, &size); err != nil || size > 1<<20 {
		return nil, head, errNotBackup
	}
	raw := make([]byte, size)
	if _, err := io.ReadFull(content, raw); err != nil {
		return nil, head, err
	}
	if err := json.Unmarshal(raw, &head); err != nil || len(head.Key) != 32 {
		return nil, head, errNotBackup
	}
	return content, head, nil
}

// restore puts everything in the backup in the place of what is there now: all of it, or on any error nothing.
func (s *store) restore(ctx context.Context, in io.Reader, password string, by user) error {
	content, head, err := s.openBackup(in, password)
	if err != nil {
		return err
	}
	return s.inTx(ctx, pgx.TxOptions{}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '30s'`); err != nil {
			return err
		}
		now, err := tables(ctx, tx)
		if err != nil {
			return err
		}
		names := make([]string, len(now))
		for i, t := range now {
			names[i] = pgx.Identifier{t.Name}.Sanitize()
		}
		for _, t := range head.Tables {
			i := slices.IndexFunc(now, func(x backupTable) bool { return x.Name == t.Name })
			if i < 0 || slices.Contains(notKept, t.Name) || slices.ContainsFunc(t.Columns, func(c string) bool { return !slices.Contains(now[i].Columns, c) }) {
				return errNewerBackup
			}
		}
		var kept int
		if err := tx.QueryRow(ctx, `SELECT keep FROM backup_plan`).Scan(&kept); err != nil {
			return err
		}
		// The connections of now win over older ones in the backup: those may have ended since.
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE kept_cloud ON COMMIT DROP AS SELECT * FROM cloud`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE kept_cloud_password ON COMMIT DROP AS SELECT * FROM cloud_password`); err != nil {
			return err
		}
		// Going back must not open a camera that is covered now, nor show what was covered since.
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE kept_covers ON COMMIT DROP AS SELECT * FROM covers`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "TRUNCATE "+strings.Join(names, ", ")); err != nil {
			return err
		}
		for _, t := range head.Tables {
			table := &tableReader{r: content}
			if _, err := tx.Conn().PgConn().CopyFrom(ctx, table, "COPY "+t.sql()+" FROM STDIN"); err != nil {
				return fmt.Errorf("table %s: %w", t.Name, err)
			}
			if !table.done {
				return errNotBackup
			}
		}
		if _, err := io.Copy(io.Discard, content); err != nil { // the end proves that the file is whole
			return err
		}
		if err := s.adopt(ctx, tx, head); err != nil {
			return err
		}
		for _, back := range []string{`DELETE FROM cloud WHERE kind IN (SELECT kind FROM kept_cloud)`, `INSERT INTO cloud SELECT * FROM kept_cloud`,
			`DELETE FROM cloud_password WHERE id IN (SELECT id FROM kept_cloud_password)`, `INSERT INTO cloud_password SELECT * FROM kept_cloud_password`,
			`DELETE FROM covers c USING kept_covers k WHERE c.camera_id = k.camera_id AND (c.since = k.since OR c.ended_at = 0)`,
			`INSERT INTO covers (camera_id, since, until, ended_at, by_name, lens) SELECT camera_id, since, until, ended_at, by_name, lens FROM kept_covers WHERE camera_id IN (SELECT id FROM cameras)`} {
			if _, err := tx.Exec(ctx, back); err != nil {
				return err
			}
		}
		// The plan comes back too, but going back must not make the server drop backups that it keeps now.
		if _, err := tx.Exec(ctx, `INSERT INTO backup_plan VALUES (1, true, 3, -1, $1) ON CONFLICT (id) DO UPDATE SET keep = greatest(backup_plan.keep, excluded.keep)`, kept); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO activity (user_id, what, about, at, ended_at) SELECT id, 'restore', '', $3, $3 FROM users WHERE provider = $1 AND principal = $2`,
			by.Provider, by.Principal, time.Now().Unix())
		return err
	})
}

// adopt makes the copied rows this server's own: new ones count on from them, and passwords are encrypted with its key.
func (s *store) adopt(ctx context.Context, tx pgx.Tx, head backupHead) error {
	rows, err := tx.Query(ctx, `SELECT table_name::TEXT, column_name::TEXT, is_identity = 'YES' FROM information_schema.columns
		WHERE table_schema = current_schema() AND (is_identity = 'YES' OR column_name LIKE '%\_enc')`)
	if err != nil {
		return err
	}
	type column struct {
		table, name string
		identity    bool
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (c column, err error) { return c, row.Scan(&c.table, &c.name, &c.identity) })
	if err != nil {
		return err
	}
	old, err := newAEAD(head.Key)
	if err != nil {
		return err
	}
	from := &store{aead: old}
	for _, c := range list {
		table, name := pgx.Identifier{c.table}.Sanitize(), pgx.Identifier{c.name}.Sanitize()
		if c.identity {
			if _, err := tx.Exec(ctx, `SELECT setval(pg_get_serial_sequence($1, $2), greatest((SELECT max(`+name+`) FROM `+table+`), 0) + 1, false)`, table, c.name); err != nil {
				return err
			}
			continue
		}
		type secret struct {
			row    string
			sealed []byte
		}
		rows, err := tx.Query(ctx, `SELECT ctid::TEXT, `+name+` FROM `+table+` WHERE `+name+` IS NOT NULL`)
		if err != nil {
			return err
		}
		secrets, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (x secret, err error) { return x, row.Scan(&x.row, &x.sealed) })
		if err != nil {
			return err
		}
		for _, x := range secrets {
			plain, err := from.open(x.sealed)
			if err != nil {
				return fmt.Errorf("%s.%s: %w", c.table, c.name, err)
			}
			if _, err := tx.Exec(ctx, `UPDATE `+table+` SET `+name+` = $1 WHERE ctid = $2::TEXT::tid`, s.seal(plain), x.row); err != nil {
				return err
			}
		}
	}
	return nil
}

/* ---------- the ones on the server's disk ---------- */

type savedBackup struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // night, or undo: made before something big
	At   int64  `json:"at"`
	Size int64  `json:"size"`
}

// A backupPlan is when the server makes one by itself, and how many of those it keeps.
type backupPlan struct {
	On      bool `json:"on"`
	Hour    int  `json:"hour"`    // on the server's clock
	Weekday int  `json:"weekday"` // 0: Sunday, -1: every day
	Keep    int  `json:"keep"`
}

func (s *store) backupPlan() (p backupPlan, err error) {
	err = s.db.QueryRow(`SELECT is_on, hour, weekday, keep FROM backup_plan`).Scan(&p.On, &p.Hour, &p.Weekday, &p.Keep)
	return
}

// savedBackups lists them, newest first.
func savedBackups() ([]savedBackup, error) {
	files, err := os.ReadDir(backupDir)
	if err != nil {
		return nil, err
	}
	list := []savedBackup{}
	for _, f := range files {
		kind, _, ok := strings.Cut(f.Name(), "-")
		info, err := f.Info()
		if !ok || kind != "night" && kind != "undo" || !strings.HasSuffix(f.Name(), backupEnding) || err != nil || !info.Mode().IsRegular() {
			continue
		}
		list = append(list, savedBackup{f.Name(), kind, info.ModTime().Unix(), info.Size()})
	}
	slices.SortFunc(list, func(a, b savedBackup) int { return int(b.At - a.At) })
	return list, nil
}

// saveBackup makes one on the server's disk and drops the oldest of its kind.
func (a *app) saveBackup(ctx context.Context, kind string) (err error) {
	a.backups.Lock()
	defer a.backups.Unlock()
	temp, err := os.CreateTemp(backupDir, "new-*") // only this server may read it
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name()) // nothing is left there once it has its name
	err = a.store.backup(ctx, temp, "")
	if err == nil {
		err = temp.Sync()
	}
	if closed := temp.Close(); err == nil {
		err = closed
	}
	if err == nil {
		err = os.Rename(temp.Name(), filepath.Join(backupDir, kind+"-"+time.Now().Format("2006-01-02-150405")+backupEnding))
	}
	if err != nil {
		return err
	}
	plan, err := a.store.backupPlan()
	if err != nil {
		return err
	}
	old, err := oldBackups(plan.Keep)
	if err != nil {
		return err
	}
	removeBackups(old)
	return nil
}

// oldBackups are those beyond how many are kept of their kind.
func oldBackups(nights int) ([]savedBackup, error) {
	list, err := savedBackups()
	keep := map[string]int{"night": nights, "undo": keptUndo}
	return slices.DeleteFunc(list, func(b savedBackup) bool { keep[b.Kind]--; return keep[b.Kind] >= 0 }), err
}

func removeBackups(list []savedBackup) {
	for _, b := range list {
		if err := os.Remove(filepath.Join(backupDir, b.Name)); err != nil {
			slog.Warn("old backup not removed", "err", err)
		}
	}
}

func canSaveBackups() bool {
	info, err := os.Stat(backupDir)
	return err == nil && info.IsDir()
}

// lastDue is when the newest backup should have been made.
func (p backupPlan) lastDue(now time.Time) time.Time {
	due := time.Date(now.Year(), now.Month(), now.Day(), p.Hour, 0, 0, 0, now.Location())
	for due.After(now) || p.Weekday >= 0 && int(due.Weekday()) != p.Weekday {
		due = due.AddDate(0, 0, -1)
	}
	return due
}

// watchBackups makes the one that is due, also when the server was off at that hour.
func (a *app) watchBackups(ctx context.Context) {
	if !canSaveBackups() {
		slog.Info("no backups by itself: there is no folder for them", "folder", backupDir)
		return
	}
	left, _ := filepath.Glob(filepath.Join(backupDir, "new-*")) // of a server that stopped halfway
	for _, name := range left {
		os.Remove(name)
	}
	for sleep(ctx, time.Minute) {
		plan, err := a.store.backupPlan()
		if err == nil && !plan.On {
			continue
		}
		var list []savedBackup
		if err == nil {
			list, err = savedBackups()
		}
		night := slices.IndexFunc(list, func(b savedBackup) bool { return b.Kind == "night" })
		if err == nil && night >= 0 && list[night].At >= plan.lastDue(time.Now()).Unix() {
			continue
		}
		if err == nil {
			work, cancel := context.WithTimeout(ctx, backupWait)
			err = a.saveBackup(work, "night")
			cancel()
		}
		a.mu.Lock()
		a.backupFailed = err != nil
		a.mu.Unlock()
		if err != nil {
			slog.Error("planned backup failed", "err", err)
			sleep(ctx, time.Hour)
		}
	}
}

/* ---------- for admins ---------- */

func backupRefusal(message string) error {
	return apiError{http.StatusUnprocessableEntity, "backup", message}
}

func (a *app) listBackups(w http.ResponseWriter, r *request) error {
	out := struct {
		Possible bool          `json:"possible"` // the server has a disk for them
		Failed   bool          `json:"failed"`   // the last one it made by itself
		AskCode  bool          `json:"askCode"`  // otherwise a fresh sign-in is asked for
		Plan     backupPlan    `json:"plan"`
		Backups  []savedBackup `json:"backups"`
	}{canSaveBackups(), false, r.user.TOTPLastStep > 0, backupPlan{}, []savedBackup{}}
	var err error
	if out.Plan, err = a.store.backupPlan(); err != nil {
		return err
	}
	if out.Possible {
		if out.Backups, err = savedBackups(); err != nil {
			return err
		}
	}
	a.mu.Lock()
	out.Failed = a.backupFailed
	a.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
	return nil
}

// putBackupPlan may remove backups for good, so the app says how many the person agreed to.
func (a *app) putBackupPlan(w http.ResponseWriter, r *request) error {
	var in struct {
		backupPlan
		Remove int
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if in.Hour < 0 || in.Hour > 23 || in.Weekday < -1 || in.Weekday > 6 || in.Keep < 1 || in.Keep > 90 {
		return badRequest("Lịch sao lưu chưa hợp lệ.")
	}
	if !canSaveBackups() {
		return backupRefusal("Máy chủ chưa có chỗ để bản sao lưu. Bạn vẫn tải được bản sao lưu về máy.")
	}
	a.backups.Lock()
	defer a.backups.Unlock()
	old, err := oldBackups(in.Keep)
	if err != nil {
		return err
	}
	if len(old) > in.Remove {
		return backupRefusal("Số bản sao lưu vừa thay đổi. Hãy mở lại trang này rồi lưu lần nữa.")
	}
	if _, err := a.store.db.ExecContext(r.Context(), `UPDATE backup_plan SET is_on = $1, hour = $2, weekday = $3, keep = $4`, in.On, in.Hour, in.Weekday, in.Keep); err != nil {
		return err
	}
	removeBackups(old)
	if !in.On {
		a.mu.Lock()
		a.backupFailed = false
		a.mu.Unlock()
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) makeBackup(w http.ResponseWriter, r *request) error {
	if !canSaveBackups() {
		return backupRefusal("Máy chủ chưa có chỗ để bản sao lưu. Bạn vẫn tải được bản sao lưu về máy.")
	}
	if err := a.saveBackup(r.Context(), "night"); err != nil {
		slog.Error("backup failed", "err", err)
		return backupRefusal("Chưa sao lưu được. Có thể ổ đĩa của máy chủ đã đầy.")
	}
	a.mu.Lock()
	a.backupFailed = false
	a.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// downloadBackup holds every password of the home, so it asks who is there and never goes out unprotected.
func (a *app) downloadBackup(w http.ResponseWriter, r *request) error {
	var in struct{ Password, Code string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if len([]rune(in.Password)) < minPassword {
		return badRequest("Mật khẩu của file cần ít nhất 10 ký tự.")
	}
	if err := a.sureItIs(r, in.Code); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="buddy-vision-`+time.Now().Format("2006-01-02")+backupEnding+`"`)
	if err := a.store.backup(r.Context(), w, in.Password); err != nil {
		slog.Error("backup not sent", "err", err)
		panic(http.ErrAbortHandler) // so that the browser doesn't take half a file for a whole one
	}
	return nil
}

// restoreSaved goes back to one of the server's own.
func (a *app) restoreSaved(w http.ResponseWriter, r *request) error {
	var in struct{ Code string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	list, err := savedBackups()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(list, func(b savedBackup) bool { return b.Name == r.PathValue("name") }) { // so no other path gets through
		return errNotFound
	}
	if err := a.sureItIs(r, in.Code); err != nil {
		return err
	}
	file, err := os.Open(filepath.Join(backupDir, r.PathValue("name")))
	if err != nil {
		return err
	}
	defer file.Close()
	return a.goBack(w, r, file, "")
}

// restoreFile takes a form with the code, the password and then the file. The file waits on the disk until it is
// complete, because nothing else can use the database while it goes in.
func (a *app) restoreFile(w http.ResponseWriter, r *request) error {
	parts, err := r.MultipartReader()
	if err != nil {
		return badRequest("Dữ liệu gửi lên không hợp lệ.")
	}
	fields := map[string]string{}
	for {
		part, err := parts.NextPart()
		if err != nil {
			return badRequest("Dữ liệu gửi lên không hợp lệ.")
		}
		if part.FormName() != "file" {
			raw, err := io.ReadAll(io.LimitReader(part, 1000))
			if err != nil {
				return badRequest("Dữ liệu gửi lên không hợp lệ.")
			}
			fields[part.FormName()] = string(raw)
			continue
		}
		if err := a.sureItIs(r, fields["code"]); err != nil {
			return err
		}
		if fields["password"] == "" {
			return badRequest("Hãy nhập mật khẩu của file sao lưu.")
		}
		folder := ""
		if canSaveBackups() {
			folder = backupDir
		}
		temp, err := os.CreateTemp(folder, "new-*")
		if err != nil {
			return err
		}
		defer os.Remove(temp.Name())
		defer temp.Close()
		if _, err := io.Copy(temp, part); err != nil {
			slog.Warn("backup not received", "err", err)
			return backupRefusal("Chưa nhận được trọn file. Hãy thử lại.")
		}
		if _, err := temp.Seek(0, io.SeekStart); err != nil {
			return err
		}
		return a.goBack(w, r, temp, fields["password"])
	}
}

// goBack restores and starts the server anew, so that nothing goes on with what it remembers.
func (a *app) goBack(w http.ResponseWriter, r *request, file io.ReadSeeker, password string) error {
	if !a.restoring.TryLock() {
		return backupRefusal("Máy chủ đang khôi phục một bản khác.")
	}
	defer a.restoring.Unlock()
	a.mu.Lock()
	flashing := a.upgrade != nil
	a.mu.Unlock()
	if flashing {
		return backupRefusal("Đang nâng cấp firmware một camera. Hãy chờ xong rồi làm tiếp.")
	}
	if _, _, err := a.store.openBackup(file, password); err != nil { // before the work of making another one
		return backupProblem(err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if canSaveBackups() {
		if err := a.saveBackup(r.Context(), "undo"); err != nil {
			slog.Error("backup before restoring failed", "err", err)
			return backupRefusal("Chưa sao lưu được dữ liệu hiện tại, nên chưa khôi phục. Có thể ổ đĩa của máy chủ đã đầy.")
		}
	}
	if err := a.store.restore(r.Context(), file, password, r.user); err != nil {
		slog.Error("backup not restored", "err", err)
		return backupProblem(err)
	}
	slog.Info("backup restored, starting anew", "user", r.user.ID)
	setSessionCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
	time.AfterFunc(time.Second, a.restart)
	return nil
}

func backupProblem(err error) error {
	switch {
	case errors.Is(err, errWrongPassword):
		return backupRefusal("Mật khẩu chưa đúng, hoặc file đã hỏng.")
	case errors.Is(err, errNotBackup):
		return backupRefusal("File này không phải bản sao lưu của Buddy Vision.")
	case errors.Is(err, errNewerBackup):
		return backupRefusal("Bản sao lưu này từ phiên bản mới hơn. Hãy cập nhật Buddy Vision trước.")
	}
	return backupRefusal("Chưa khôi phục được, dữ liệu hiện tại vẫn giữ nguyên. Hãy thử lại hoặc chọn bản khác.")
}
