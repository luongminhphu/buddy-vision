package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/xiaomi"
	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// Xiaomi cameras have neither ONVIF nor RTSP. go2rtc, a program of its own in the server's image, speaks their language
// and offers the video as RTSP to this machine only. It runs while there is such a camera, and gets its keys from Xiaomi's cloud.

const bridgeProgram = "go2rtc"

// Tests replace these. The port is not go2rtc's usual one, where a bridge from an earlier version may still run.
var (
	bridgeAddress = "127.0.0.1:18554"
	newXiaomi     = func() xiaomiCloud { return xiaomi.NewCloud("xiaomiio") }
)

type xiaomiCloud interface {
	Login(username, password string) error
	LoginWithCaptcha(captcha string) error
	LoginWithVerify(ticket string) error
	LoginWithToken(userID, passToken string) error
	UserToken() (userID, passToken string)
	Request(baseURL, apiURL, params string, headers map[string]string) ([]byte, error)
}

type xiaomiBridge struct {
	mu     sync.Mutex
	logins map[int64]xiaomiLogin // by the admin who is signing in to Xiaomi
	trying *xiaomiCamera         // being added
	kick   chan struct{}         // something changed
	adding sync.Mutex
}

type xiaomiLogin struct {
	cloud   xiaomiCloud
	expires time.Time
}

type xiaomiCamera struct {
	CameraID string `json:"cameraId"` // "" when it is not in the app yet
	Account  string `json:"-"`
	Region   string `json:"-"`
	Did      string `json:"did"`
	Name     string `json:"name"`
	Model    string `json:"model"`
	Address  string `json:"address"`
	stream   string // where the video is on bridgeAddress. Nobody can guess it.
}

// source is how go2rtc writes such a camera.
func (c xiaomiCamera) source() string {
	return (&url.URL{Scheme: "xiaomi", User: url.UserPassword(c.Account, c.Region), Host: c.Address, RawQuery: url.Values{"did": {c.Did}, "model": {c.Model}}.Encode()}).String()
}

// xiaomiRegions are where Xiaomi keeps devices. The person doesn't have to know theirs. The first is mainland China.
var xiaomiRegions = []string{"cn", "sg", "de", "us", "i2", "ru", "tw"}

func xiaomiAPI(region string) string {
	if region == "cn" {
		return "https://api.io.mi.com/app"
	}
	return "https://" + region + ".api.io.mi.com/app"
}

func xiaomiRefusal(message string) error {
	return apiError{http.StatusUnprocessableEntity, "xiaomi", message}
}

func hasBridge() bool {
	_, err := exec.LookPath(bridgeProgram)
	return err == nil
}

/* ---------- the account ---------- */

// loginXiaomi takes one step: the account first, then a captcha or a code if Xiaomi asks for one. The password isn't kept.
func (a *app) loginXiaomi(w http.ResponseWriter, r *request) (err error) {
	var in struct{ Username, Password, Captcha, Verify string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	b := &a.xiaomi
	b.mu.Lock()
	now := b.logins[r.user.ID]
	delete(b.logins, r.user.ID) // one step at a time
	b.mu.Unlock()
	first := in.Captcha == "" && in.Verify == ""
	if first {
		if in.Username == "" || in.Password == "" {
			return badRequest("Hãy nhập tài khoản và mật khẩu Xiaomi.")
		}
		now = xiaomiLogin{newXiaomi(), time.Now().Add(loginTTL)}
	} else if now.cloud == nil || time.Now().After(now.expires) {
		return xiaomiRefusal("Lần đăng nhập Xiaomi này đã hết hạn. Hãy đăng nhập lại từ đầu.")
	}
	defer func() {
		if recover() != nil { // what the library does with an answer at the wrong step
			err = xiaomiRefusal("Lần đăng nhập Xiaomi này đã hết hạn. Hãy đăng nhập lại từ đầu.")
		}
	}()
	switch {
	case in.Captcha != "":
		err = now.cloud.LoginWithCaptcha(strings.TrimSpace(in.Captcha))
	case in.Verify != "":
		err = now.cloud.LoginWithVerify(strings.TrimSpace(in.Verify))
	default:
		err = now.cloud.Login(strings.TrimSpace(in.Username), in.Password)
	}
	var more *xiaomi.LoginError
	if errors.As(err, &more) {
		b.mu.Lock()
		if b.logins == nil {
			b.logins = map[int64]xiaomiLogin{}
		}
		b.logins[r.user.ID] = now
		b.mu.Unlock()
		if len(more.Captcha) > 0 {
			writeJSON(w, http.StatusOK, map[string]any{"step": "captcha", "captcha": more.Captcha})
		} else {
			writeJSON(w, http.StatusOK, map[string]any{"step": "verify", "sentTo": firstNonEmpty(more.VerifyPhone, more.VerifyEmail)})
		}
		return nil
	}
	if err != nil {
		slog.Warn("Xiaomi sign-in failed", "err", xiaomiCode(err))
		var offline net.Error
		switch {
		case errors.As(err, &offline):
			return xiaomiRefusal("Máy chủ chưa kết nối được tới Xiaomi. Hãy kiểm tra mạng rồi thử lại.")
		case strings.Contains(err.Error(), "unsupported verify flag"):
			return xiaomiRefusal("Xiaomi đòi một cách xác minh mà app chưa hỗ trợ. Hãy thêm số điện thoại hoặc email vào tài khoản Xiaomi rồi thử lại.")
		case first:
			return xiaomiRefusal("Xiaomi từ chối tài khoản hoặc mật khẩu này. Hãy thử đăng nhập trong app Xiaomi Home trước.")
		}
		return xiaomiRefusal("Mã chưa đúng. Hãy đăng nhập lại từ đầu.")
	}
	id, token := now.cloud.UserToken()
	if _, err := a.store.db.Exec(`INSERT INTO xiaomi_accounts (id, token_enc) VALUES ($1, $2) ON CONFLICT (id) DO UPDATE SET token_enc = excluded.token_enc`, id, a.store.seal([]byte(token))); err != nil {
		return err
	}
	b.changed()
	writeJSON(w, http.StatusOK, map[string]any{"step": "done"})
	return nil
}

var codeInAnswer = regexp.MustCompile(`"code":\s*(-?\d+)`)

// xiaomiCode leaves out the rest of Xiaomi's answer, which may name the person.
func xiaomiCode(err error) string {
	if m := codeInAnswer.FindStringSubmatch(err.Error()); m != nil {
		return "Xiaomi code " + m[1]
	}
	return mask(err.Error())
}

func (a *app) removeXiaomi(w http.ResponseWriter, r *request) error {
	res, err := a.store.db.Exec(`DELETE FROM xiaomi_accounts WHERE id = $1`, r.PathValue("account"))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	a.xiaomi.changed()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *store) xiaomiAccounts() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT id, token_enc FROM xiaomi_accounts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := map[string]string{}
	for rows.Next() {
		var id string
		var sealed []byte
		if err := rows.Scan(&id, &sealed); err != nil {
			return nil, err
		}
		token, err := s.open(sealed)
		if err != nil {
			return nil, err
		}
		list[id] = string(token)
	}
	return list, rows.Err()
}

func (s *store) xiaomiCameras() ([]xiaomiCamera, error) {
	rows, err := s.db.Query(`SELECT x.camera_id, x.account, x.region, x.did, c.name, x.model, x.address, c.url FROM xiaomi_cameras x JOIN cameras c ON c.id = x.camera_id ORDER BY x.did`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []xiaomiCamera
	for rows.Next() {
		var c xiaomiCamera
		if err := rows.Scan(&c.CameraID, &c.Account, &c.Region, &c.Did, &c.Name, &c.Model, &c.Address, &c.stream); err != nil {
			return nil, err
		}
		c.stream = c.stream[strings.LastIndex(c.stream, "/")+1:]
		list = append(list, c)
	}
	return list, rows.Err()
}

/* ---------- its cameras ---------- */

// askXiaomi lists the cameras of one account in every region.
func askXiaomi(account, token string) ([]xiaomiCamera, error) {
	cloud := newXiaomi()
	if err := cloud.LoginWithToken(account, token); err != nil {
		return nil, err
	}
	var mu sync.Mutex
	var wg spoke.Group
	var list []xiaomiCamera
	var failed error
	answered := false
	for _, region := range xiaomiRegions {
		wg.Go(func() {
			raw, err := cloud.Request(xiaomiAPI(region), "/v2/home/device_list_page", "{}", nil)
			var found struct {
				List []struct{ Did, Name, Model, LocalIP string }
			}
			if err == nil {
				err = json.Unmarshal(raw, &found)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed = err
				return
			}
			answered = true
			for _, d := range found.List {
				if (strings.Contains(d.Model, ".camera.") || strings.Contains(d.Model, ".cateye.")) && !slices.ContainsFunc(list, func(c xiaomiCamera) bool { return c.Did == d.Did }) {
					list = append(list, xiaomiCamera{Account: account, Region: region, Did: d.Did, Name: d.Name, Model: d.Model, Address: d.LocalIP})
				}
			}
		})
	}
	wg.Wait()
	if !answered {
		return nil, failed
	}
	slices.SortFunc(list, func(x, y xiaomiCamera) int {
		return cmp.Or(strings.Compare(x.Name, y.Name), strings.Compare(x.Did, y.Did))
	})
	return list, nil
}

type xiaomiAccount struct {
	ID      string         `json:"id"`
	Failed  bool           `json:"failed"` // Xiaomi asks to sign in again, or can't be reached
	Cameras []xiaomiCamera `json:"cameras"`
}

func (a *app) listXiaomi(w http.ResponseWriter, r *request) error {
	accounts, err := a.store.xiaomiAccounts()
	if err != nil {
		return err
	}
	saved, err := a.store.xiaomiCameras()
	if err != nil {
		return err
	}
	list := []xiaomiAccount{}
	for id, token := range accounts {
		x := xiaomiAccount{ID: id, Cameras: []xiaomiCamera{}}
		if found, err := askXiaomi(id, token); err != nil {
			slog.Warn("Xiaomi cameras not listed", "err", xiaomiCode(err))
			x.Failed = true
		} else {
			x.Cameras = append(x.Cameras, found...)
		}
		for i := range x.Cameras {
			if j := slices.IndexFunc(saved, func(c xiaomiCamera) bool { return c.Did == x.Cameras[i].Did }); j >= 0 {
				x.Cameras[i].CameraID = saved[j].CameraID
			}
		}
		list = append(list, x)
	}
	slices.SortFunc(list, func(x, y xiaomiAccount) int { return strings.Compare(x.ID, y.ID) })
	writeJSON(w, http.StatusOK, map[string]any{"possible": hasBridge(), "accounts": list})
	return nil
}

// addXiaomi saves a camera once its picture has come through.
func (a *app) addXiaomi(w http.ResponseWriter, r *request) error {
	var in struct{ Account, Did, Name string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if !hasBridge() {
		return xiaomiRefusal("Máy chủ này chưa có phần đọc camera Xiaomi. Hãy cập nhật Buddy Vision.")
	}
	b := &a.xiaomi
	b.adding.Lock()
	defer b.adding.Unlock()
	accounts, err := a.store.xiaomiAccounts()
	if err != nil {
		return err
	}
	token, ok := accounts[in.Account]
	if !ok {
		return errNotFound
	}
	saved, err := a.store.xiaomiCameras()
	if err != nil {
		return err
	}
	if slices.ContainsFunc(saved, func(c xiaomiCamera) bool { return c.Did == in.Did }) {
		return badRequest("Camera ở địa chỉ này đã có trong danh sách.")
	}
	found, err := askXiaomi(in.Account, token)
	if err != nil {
		slog.Warn("Xiaomi cameras not listed", "err", xiaomiCode(err))
		return xiaomiRefusal("Xiaomi chưa trả lời. Hãy đăng nhập lại tài khoản Xiaomi hoặc thử lại sau.")
	}
	i := slices.IndexFunc(found, func(c xiaomiCamera) bool { return c.Did == in.Did })
	if i < 0 {
		return errNotFound
	}
	x := found[i]
	x.stream = rand.Text()
	b.mu.Lock()
	b.trying = &x
	b.mu.Unlock()
	b.changed()
	defer func() {
		b.mu.Lock()
		b.trying = nil
		b.mu.Unlock()
		b.changed()
	}()
	cam := camera{ID: rand.Text(), Name: firstNonEmpty(strings.TrimSpace(in.Name), x.Name, "Xiaomi"), URL: "rtsp://" + bridgeAddress + "/" + x.stream}
	var conn *onvifConn
	for range 3 { // the bridge is just starting
		if !sleep(r.Context(), 2*time.Second) {
			return r.Context().Err()
		}
		if conn, err = openCamera(r.Context(), cam); err == nil {
			break
		}
	}
	if err != nil {
		slog.Warn("no picture from a Xiaomi camera", "err", err)
		return xiaomiRefusal("Chưa lấy được hình từ camera này. Hãy kiểm tra camera đang bật, xem được trong app Xiaomi Home và ở cùng mạng với máy chủ. Một số mẫu chưa được hỗ trợ.")
	}
	if err := a.store.saveCamera(cam); err != nil {
		return err
	}
	if _, err := a.store.db.Exec(`INSERT INTO xiaomi_cameras (camera_id, account, region, did, model, address) VALUES ($1, $2, $3, $4, $5, $6)`, cam.ID, x.Account, x.Region, x.Did, x.Model, x.Address); err != nil {
		return errors.Join(err, a.store.deleteCamera(cam.ID))
	}
	a.keep(conn)
	writeJSON(w, http.StatusCreated, cam)
	return nil
}

/* ---------- the program ---------- */

func (b *xiaomiBridge) changes() chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.kick == nil {
		b.kick = make(chan struct{}, 1)
	}
	return b.kick
}

func (b *xiaomiBridge) changed() {
	select {
	case b.changes() <- struct{}{}:
	default:
	}
}

// bridgeConfig is go2rtc's whole configuration, or nil when there is nothing to do. JSON is YAML too.
func (a *app) bridgeConfig() ([]byte, error) {
	list, err := a.store.xiaomiCameras()
	if err != nil {
		return nil, err
	}
	a.xiaomi.mu.Lock()
	if a.xiaomi.trying != nil && !slices.ContainsFunc(list, func(c xiaomiCamera) bool { return c.Did == a.xiaomi.trying.Did }) {
		list = append(list, *a.xiaomi.trying)
	}
	a.xiaomi.mu.Unlock()
	if len(list) == 0 {
		return nil, nil
	}
	accounts, err := a.store.xiaomiAccounts()
	if err != nil {
		return nil, err
	}
	streams := map[string]string{}
	for _, c := range list {
		streams[c.stream] = c.source()
	}
	// Only these modules: no web page, no other sources.
	return json.Marshal(map[string]any{"app": map[string]any{"modules": []string{"rtsp", "xiaomi"}}, "log": map[string]string{"level": "warn", "format": "text"},
		"rtsp": map[string]string{"listen": bridgeAddress}, "xiaomi": accounts, "streams": streams})
}

func (a *app) watchXiaomi(ctx context.Context) {
	if !hasBridge() {
		return
	}
	go spoke.Steady(ctx, func(ctx context.Context) {
		for sleep(ctx, 15*time.Minute) {
			a.followXiaomi()
		}
	})
	var last string
	var stop func()
	for {
		config, err := a.bridgeConfig()
		if err != nil {
			slog.Error("Xiaomi bridge not set up", "err", err)
		} else if string(config) != last {
			if stop != nil {
				stop()
				stop = nil
			}
			if last = string(config); config != nil {
				stop = runBridge(ctx, config)
			}
		}
		select {
		case <-ctx.Done():
			if stop != nil {
				stop()
			}
			return
		case <-a.xiaomi.changes():
		case <-time.After(time.Minute): // cameras are removed elsewhere
		}
	}
}

// runBridge keeps the program running until stop, which waits for its end.
func runBridge(ctx context.Context, config []byte) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer spoke.Caught()
		defer close(done)
		for ctx.Err() == nil {
			started := time.Now()
			err := oneBridge(ctx, config)
			if ctx.Err() != nil {
				return
			}
			slog.Warn("Xiaomi bridge stopped", "err", err)
			if time.Since(started) < time.Minute {
				sleep(ctx, 10*time.Second)
			}
		}
	}()
	return func() { cancel(); <-done }
}

func oneBridge(ctx context.Context, config []byte) error {
	dir, err := os.MkdirTemp("", "bridge-") // only this server may read it
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	// A file, because arguments are for everyone on the machine to see.
	file := filepath.Join(dir, "config.json")
	if err := os.WriteFile(file, config, 0o600); err != nil {
		return err
	}
	var words strings.Builder
	cmd := exec.CommandContext(ctx, bridgeProgram, "-config", file)
	cmd.Dir, cmd.Env = dir, []string{"HOME=" + dir, "PATH=" + os.Getenv("PATH"), "HTTPS_PROXY=" + os.Getenv("HTTPS_PROXY")}
	cmd.Stdout = &firstWords{&words}
	cmd.Stderr = cmd.Stdout
	err = cmd.Run()
	return fmt.Errorf("%w: %s", cmp.Or(err, errors.New("it ended by itself")), mask(words.String()))
}

// firstWords keeps the beginning of what a program says, which is where it says why it can't start.
type firstWords struct{ to *strings.Builder }

func (l *firstWords) Write(p []byte) (int, error) {
	if room := 2000 - l.to.Len(); room > 0 {
		l.to.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// followXiaomi notes new addresses of the cameras, which routers give out now and then.
func (a *app) followXiaomi() {
	saved, err := a.store.xiaomiCameras()
	if err != nil || len(saved) == 0 {
		return
	}
	accounts, err := a.store.xiaomiAccounts()
	if err != nil {
		slog.Error("Xiaomi accounts", "err", err)
		return
	}
	for id, token := range accounts {
		found, err := askXiaomi(id, token)
		if err != nil {
			slog.Warn("Xiaomi cameras not listed", "err", xiaomiCode(err))
			continue
		}
		for _, x := range found {
			if x.Address == "" || !slices.ContainsFunc(saved, func(c xiaomiCamera) bool { return c.Did == x.Did && c.Address != x.Address }) {
				continue
			}
			if _, err := a.store.db.Exec(`UPDATE xiaomi_cameras SET address = $1 WHERE did = $2`, x.Address, x.Did); err != nil {
				slog.Error("Xiaomi camera's address not saved", "err", err)
				continue
			}
			a.xiaomi.changed()
		}
	}
}
