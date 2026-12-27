package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"mime/multipart"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// backupHome is a server with one of everything that matters in a backup.
func backupHome(t *testing.T) (*app, string, user) {
	a := testApp(t)
	backupDir, passwordRounds = t.TempDir(), 1000
	a.store.putUser("google", "chu@nha.vn", admin)
	u, err := a.store.signIn("google", "chu@nha.vn", "g-1", "Chủ nhà")
	if err != nil {
		t.Fatal(err)
	}
	token, _ := a.store.createSession(u.ID)
	for _, c := range []camera{{ID: "cong", Name: "Cổng\t\"một\"\n\\N", URL: "http://192.168.1.9/onvif", Username: "admin", Password: "mật khẩu"}, {ID: "san", Name: "Sân", URL: "http://192.168.1.10/onvif"}} {
		if err := a.store.saveCamera(c); err != nil {
			t.Fatal(err)
		}
	}
	id, _ := a.store.addEvent("cong", "motion", time.Now())
	if err := a.store.addEventPicture(id, bytes.Repeat([]byte("jpeg"), 1000)); err != nil {
		t.Fatal(err)
	}
	scan := make([]byte, 200_000) // several blocks
	rand.Read(scan)
	if _, err := a.store.addScan(scan); err != nil {
		t.Fatal(err)
	}
	return a, token, u
}

func TestBackupOnAnotherServer(t *testing.T) {
	a, _, u := backupHome(t)
	var file bytes.Buffer
	if err := a.store.backup(context.Background(), &file, "một mật khẩu dài"); err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"admin", "192.168", "motion"} {
		if bytes.Contains(file.Bytes(), []byte(private)) {
			t.Errorf("%q can be read in the file", private)
		}
	}

	b := testApp(t) // with a key of its own
	b.store.key = bytes.Repeat([]byte{7}, 32)
	b.store.aead, _ = newAEAD(b.store.key)
	b.store.saveCamera(camera{ID: "cu", Name: "Cũ", URL: "http://old", Password: "x"})
	restore := func(raw []byte, password string) error {
		return b.store.restore(context.Background(), bytes.NewReader(raw), password, u)
	}
	raw := file.Bytes()
	turned := slices.Clone(raw)
	turned[len(turned)/2] ^= 1
	block := backupBlock + 16
	start := len(backupMagic) + 16
	if len(raw) < start+2*block/8 {
		t.Fatalf("only %d bytes", len(raw))
	}
	for what, err := range map[string]error{"wrong password": restore(raw, "sai mật khẩu"), "no password": restore(raw, ""), "cut": restore(raw[:len(raw)-20], "một mật khẩu dài"),
		"changed": restore(turned, "một mật khẩu dài"), "another file": restore([]byte("PK not a backup at all, but long enough"), "x"), "empty": restore(nil, "x")} {
		if err == nil {
			t.Errorf("%s: restored", what)
		}
	}
	if list, _ := b.store.cameras(); len(list) != 1 || list[0].ID != "cu" {
		t.Fatalf("a refused file changed the cameras: %v", list)
	}

	if err := restore(raw, "một mật khẩu dài"); err != nil {
		t.Fatal(err)
	}
	c, err := b.store.camera("cong")
	if err != nil || c.Password != "mật khẩu" || c.Name != "Cổng\t\"một\"\n\\N" {
		t.Errorf("camera: %+v %v", c, err)
	}
	if _, err := b.store.camera("cu"); err != errNotFound {
		t.Errorf("a camera from before is still there: %v", err)
	}
	if got, err := b.store.userByID(u.ID); err != nil || !bytes.Equal(got.TOTPSecret, u.TOTPSecret) || got.Role != admin {
		t.Errorf("user: %+v %v", got, err)
	}
	if err := b.store.putUser("google", "moi@nha.vn", viewer); err != nil {
		t.Errorf("nobody new can be added: %v", err)
	}
	var sessions, pictures int
	b.store.db.QueryRow(`SELECT (SELECT count(*) FROM sessions), (SELECT count(*) FROM event_pictures)`).Scan(&sessions, &pictures)
	if sessions != 0 || pictures != 0 {
		t.Errorf("%d sessions and %d pictures came back", sessions, pictures)
	}
}

// A backup from before a table or column existed must still fit, and one from a later version must be refused.
func TestBackupOfAnotherVersion(t *testing.T) {
	a, _, u := backupHome(t)
	var older, newer bytes.Buffer
	ctx := context.Background()
	a.store.db.Exec(`ALTER TABLE users DROP COLUMN language; DROP TABLE upgrades, backup_plan`)
	if err := a.store.backup(ctx, &older, ""); err != nil {
		t.Fatal(err)
	}
	a.store.db.Exec(schema)
	a.store.db.Exec(`UPDATE backup_plan SET keep = 30`)
	if err := a.store.restore(ctx, &older, "", u); err != nil {
		t.Errorf("older: %v", err)
	}
	if plan, err := a.store.backupPlan(); err != nil || plan != (backupPlan{true, 3, -1, 30}) {
		t.Errorf("the plan after an older one: %v %v", plan, err)
	}
	a.store.db.Exec(`ALTER TABLE cameras ADD COLUMN later TEXT`)
	if err := a.store.backup(ctx, &newer, ""); err != nil {
		t.Fatal(err)
	}
	a.store.db.Exec(`ALTER TABLE cameras DROP COLUMN later`)
	if err := a.store.restore(ctx, &newer, "", u); err != errNewerBackup {
		t.Errorf("newer: %v", err)
	}
}

func TestBackupsInTheApp(t *testing.T) {
	a, token, u := backupHome(t)
	restarted := make(chan bool, 1)
	a.restart = func() { restarted <- true }
	h := a.routes()
	step := time.Now().Unix()/30 - 1
	code := func() string { step++; return totp(u.TOTPSecret, step) } // each works once, and three are near enough
	a.store.useTOTPStep(u.ID, step)
	send := func(token, method, path, body, kind string) (int, []byte) {
		t.Helper()
		r, w := newRequest(method, path, body, token, kind)
		h.ServeHTTP(w, r)
		return w.Code, w.Body.Bytes()
	}
	a.store.putUser("google", "xem@nha.vn", operator)
	other, _ := a.store.signIn("google", "xem@nha.vn", "g-2", "Xem")
	theirs, _ := a.store.createSession(other.ID)
	for _, x := range [][2]string{{"GET", "/api/backups"}, {"POST", "/api/backups"}, {"PUT", "/api/backups/plan"}, {"POST", "/api/backups/download"}, {"POST", "/api/backups/restore"}, {"POST", "/api/backups/saved/x/restore"}} {
		if status, _ := send(theirs, x[0], x[1], `{}`, ""); status != 403 {
			t.Errorf("an operator may %s %s: %d", x[0], x[1], status)
		}
	}
	if status, body := send(token, "POST", "/api/backups", "", ""); status != 204 {
		t.Fatalf("making one: %d %s", status, body)
	}
	list, _ := savedBackups()
	if info, err := os.Stat(filepath.Join(backupDir, list[0].Name)); len(list) != 1 || err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("saved: %v %v", list, err)
	}

	if status, _ := send(token, "POST", "/api/backups/download", `{"password":"một mật khẩu dài","code":"000000"}`, ""); status != 403 {
		t.Errorf("downloaded with a wrong code: %d", status)
	}
	if status, _ := send(token, "POST", "/api/backups/download", `{"password":"ngắn","code":"`+totp(u.TOTPSecret, step+1)+`"}`, ""); status != 400 {
		t.Errorf("downloaded with a short password: %d", status)
	}
	ask, _ := json.Marshal(map[string]string{"password": "một mật khẩu dài", "code": code()})
	status, file := send(token, "POST", "/api/backups/download", string(ask), "")
	if status != 200 || !strings.HasPrefix(string(file), backupMagic) {
		t.Fatalf("download: %d", status)
	}

	a.store.deleteCamera("cong")
	form := func(password, code string) (string, string) {
		var body bytes.Buffer
		m := multipart.NewWriter(&body)
		m.WriteField("code", code)
		m.WriteField("password", password)
		part, _ := m.CreateFormFile("file", "x.bvbackup")
		part.Write(file)
		m.Close()
		return body.String(), m.FormDataContentType()
	}
	body, kind := form("một mật khẩu dài", "000000")
	if status, _ := send(token, "POST", "/api/backups/restore", body, kind); status != 403 {
		t.Errorf("restored with a wrong code: %d", status)
	}
	body, kind = form("một mật khẩu dài", code())
	if status, got := send(token, "POST", "/api/backups/restore", body, kind); status != 204 {
		t.Fatalf("restore: %d %s", status, got)
	}
	select {
	case <-restarted:
	case <-time.After(5 * time.Second):
		t.Error("the server was not started anew")
	}
	if _, err := a.store.camera("cong"); err != nil {
		t.Errorf("the camera did not come back: %v", err)
	}
	if status, _ := send(token, "GET", "/api/backups", "", ""); status != 401 {
		t.Errorf("still signed in after restoring: %d", status)
	}
	if left, _ := filepath.Glob(filepath.Join(backupDir, "new-*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}

	// Everything as it was a moment ago is one press away.
	list, _ = savedBackups()
	undo := slices.IndexFunc(list, func(b savedBackup) bool { return b.Kind == "undo" })
	if undo < 0 {
		t.Fatalf("nothing to undo with: %v", list)
	}
	token, _ = a.store.createSession(u.ID)
	a.store.db.Exec(`UPDATE users SET totp_last_step = $1 WHERE id = $2`, time.Now().Unix()/30-2, u.ID)
	now := `{"code":"` + totp(u.TOTPSecret, time.Now().Unix()/30) + `"}`
	if status, _ := send(token, "POST", "/api/backups/saved/..%2f..%2fetc%2fpasswd/restore", now, ""); status != 404 {
		t.Errorf("another file: %d", status)
	}
	if status, got := send(token, "POST", "/api/backups/saved/"+list[undo].Name+"/restore", now, ""); status != 204 {
		t.Fatalf("undo: %d %s", status, got)
	}
	if _, err := a.store.camera("cong"); err != errNotFound {
		t.Errorf("not undone: %v", err)
	}
}

func TestOldBackupsGo(t *testing.T) {
	a, _, _ := backupHome(t)
	for i := range 12 {
		name := filepath.Join(backupDir, []string{"night", "undo"}[i%2]+"-"+string(rune('a'+i))+backupEnding)
		os.WriteFile(name, nil, 0o600)
		at := time.Now().Add(-time.Duration(i+1) * time.Hour)
		os.Chtimes(name, at, at)
	}
	os.WriteFile(filepath.Join(backupDir, "mine.txt"), nil, 0o600)
	if err := a.saveBackup(context.Background(), "night"); err != nil {
		t.Fatal(err)
	}
	list, _ := savedBackups()
	if nights := len(list) - keptUndo; nights != 7 || list[0].Size == 0 {
		t.Errorf("kept %v", list)
	}
	if _, err := os.Stat(filepath.Join(backupDir, "mine.txt")); err != nil {
		t.Error("a file of somebody else was removed")
	}
	noon := time.Date(2026, 12, 27, 12, 0, 0, 0, time.Local) // a Sunday
	for _, x := range []struct {
		now       time.Time
		hour, day int
		want      string
	}{
		{noon, 3, -1, "27 03"}, {noon.Add(-10 * time.Hour), 3, -1, "26 03"}, {noon, 12, 0, "27 12"}, {noon, 13, 0, "20 13"}, {noon, 23, 1, "21 23"},
	} {
		if got := (backupPlan{Hour: x.hour, Weekday: x.day}).lastDue(x.now).Format("02 15"); got != x.want {
			t.Errorf("%d on %d: %s, not %s", x.hour, x.day, got, x.want)
		}
	}
}

func TestBackupPlan(t *testing.T) {
	a, token, _ := backupHome(t)
	h := a.routes()
	put := func(body string) int {
		r, w := newRequest("PUT", "/api/backups/plan", body, token, "")
		h.ServeHTTP(w, r)
		return w.Code
	}
	for i := range 7 {
		name := filepath.Join(backupDir, "night-"+string(rune('a'+i))+backupEnding)
		os.WriteFile(name, nil, 0o600)
		at := time.Now().Add(-time.Duration(i+1) * time.Hour)
		os.Chtimes(name, at, at)
	}
	for _, bad := range []string{`{"on":true,"hour":24,"weekday":-1,"keep":7}`, `{"on":true,"hour":3,"weekday":7,"keep":7}`, `{"on":true,"hour":3,"weekday":-1,"keep":0,"remove":7}`} {
		if status := put(bad); status != 400 {
			t.Errorf("%s: %d", bad, status)
		}
	}
	if status := put(`{"on":true,"hour":3,"weekday":-1,"keep":3,"remove":3}`); status != 422 {
		t.Errorf("more would go than agreed: %d", status)
	}
	if list, _ := savedBackups(); len(list) != 7 {
		t.Fatalf("left after a refusal: %v", list)
	}
	if status := put(`{"on":false,"hour":22,"weekday":0,"keep":3,"remove":4}`); status != 204 {
		t.Errorf("saving: %d", status)
	}
	if list, _ := savedBackups(); len(list) != 3 || list[2].Name != "night-c"+backupEnding {
		t.Errorf("kept: %v", list)
	}
	if plan, err := a.store.backupPlan(); err != nil || plan != (backupPlan{false, 22, 0, 3}) {
		t.Errorf("saved: %v %v", plan, err)
	}
}
