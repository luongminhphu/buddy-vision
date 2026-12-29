package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// Imou cameras keep their person detection closed on the home network, so it goes through Imou's Open Platform, with an
// app ID and secret the owner gets there. Format: https://open.imoulife.com/book/05-api/00.overview.html

const (
	imouPerson = "detection.person.enabled"
	imouMotion = "detection.motion.enabled"
	imouWait   = 10 * time.Second
	imouOld    = 5 * time.Minute // an event that comes later is no news
)

// The data centres outside China, the nearest first. Tests replace imouHost.
var (
	imouRegions = []string{"sg", "fk", "or"}
	imouHost    = func(region string) string { return "https://openapi-" + region + ".easy4ip.com" }
)

type imouAccount struct {
	appID, secret, region string
	events                string // why events don't come, "" when they do
	public                string // the address Imou calls
}

// imouFault is the code of a refusal, or "" when Imou was not reached.
type imouFault string

func (f imouFault) Error() string { return "imou: " + cmp.Or(string(f), "not reached") }

func imouReason(err error) string {
	var f imouFault
	if !errors.As(err, &f) {
		return "Chưa làm được. Hãy thử lại."
	}
	switch f {
	case "":
		return "Máy chủ chưa kết nối được tới Imou. Hãy kiểm tra Internet rồi thử lại."
	case "SN1001":
		return "App Secret chưa đúng. Hãy chép lại từ trang của Imou."
	case "SN1004", "OP1008":
		return "App ID chưa đúng. Hãy chép lại từ trang của Imou."
	case "SN1002":
		return "Đồng hồ của máy chủ đang lệch quá 5 phút nên Imou từ chối."
	case "OP1010":
		return "Imou đang khoá ứng dụng này. Hãy mở trang của Imou để xem lý do."
	case "OP1011", "OP1013", "OP1014":
		return "Đã hết lượt gọi Imou cho phép. Hãy xem mục My Resources ở trang của Imou."
	case "PARAM_ILLEGAL_VALUE", "TH1003":
		return "Imou chưa gọi được tới địa chỉ Internet của máy chủ này, nên app chưa biết khi camera thấy người. Bật tắt vẫn dùng được."
	case "DV1007", "DV1020":
		return "Camera đang mất kết nối với Imou. Hãy xem camera có Internet không."
	case "DV1049", "LD1001":
		return "Imou báo camera chưa có thẻ nhớ."
	case "DV1047", "LV1004":
		return "Camera đang mã hoá video trong app Imou Life. Hãy tắt mục đó để xem lại tại đây."
	case "FL1004":
		return "Đã hết lưu lượng xem lại Imou cho phép. Hãy xem mục My Resources ở trang của Imou."
	case "DV2013":
		return "Camera này không nằm trong tài khoản Imou đã kết nối."
	}
	return "Imou từ chối, mã " + string(f) + "."
}

func imouRefusal(err error) error {
	return apiError{http.StatusUnprocessableEntity, "imou", imouReason(err)}
}

func imouSign(secret string, at int64, nonce string) string {
	password := sha256.Sum256([]byte(secret))
	sum := hmac.New(sha256.New, []byte(hex.EncodeToString(password[:])))
	fmt.Fprintf(sum, "time:%d,nonce:%s,appSecret:%s", at, nonce, secret)
	return base64.StdEncoding.EncodeToString(sum.Sum(nil))
}

func (x imouAccount) post(ctx context.Context, method string, params map[string]any, out any) error {
	ctx, cancel := context.WithTimeout(ctx, imouWait)
	defer cancel()
	at, nonce := time.Now().Unix(), rand.Text()
	body, err := json.Marshal(map[string]any{"id": rand.Text(), "params": params,
		"system": map[string]any{"ver": "1.0", "appId": x.appID, "time": at, "nonce": nonce, "sign": imouSign(x.secret, at, nonce)}})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, imouHost(x.region)+"/openapi/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json;charset=UTF-8")
	resp, err := cloudClient.Do(req)
	if err != nil {
		slog.Info("Imou not reached", "err", err)
		return imouFault("")
	}
	defer resp.Body.Close()
	var answer struct {
		Result struct {
			Code string          `json:"code"`
			Data json.RawMessage `json:"data"`
		} `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAnswer)).Decode(&answer); err != nil {
		return imouFault(fmt.Sprintf("HTTP %d", resp.StatusCode))
	}
	if answer.Result.Code != "0" {
		slog.Info("Imou refused", "method", method, "code", answer.Result.Code)
		return imouFault(answer.Result.Code)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(answer.Result.Data, out)
}

// imouToken is what Imou gave for three days. Asking too often is refused.
type imouToken struct {
	mu      sync.Mutex
	account imouAccount
	token   string
	expires time.Time
}

func (t *imouToken) get(ctx context.Context, x imouAccount) (string, error) {
	x.events, x.public = "", ""
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.account == x && time.Now().Before(t.expires) {
		return t.token, nil
	}
	var got struct {
		AccessToken string `json:"accessToken"`
		ExpireTime  int64  `json:"expireTime"`
	}
	if err := x.post(ctx, "accessToken", map[string]any{}, &got); err != nil {
		return "", err
	}
	t.account, t.token, t.expires = x, got.AccessToken, time.Now().Add(time.Duration(got.ExpireTime)*time.Second-10*time.Minute)
	return t.token, nil
}

func (t *imouToken) drop() {
	t.mu.Lock()
	t.expires = time.Time{}
	t.mu.Unlock()
}

func (a *app) imouCall(ctx context.Context, x imouAccount, method string, params map[string]any, out any) error {
	for attempt := 0; ; attempt++ {
		token, err := a.imou.get(ctx, x)
		if err != nil {
			return err
		}
		params["token"] = token
		err = x.post(ctx, method, params, out)
		if attempt == 0 && (errors.Is(err, imouFault("TK1002")) || errors.Is(err, imouFault("TK1003"))) {
			a.imou.drop()
			continue
		}
		return err
	}
}

/* ---------- what is kept ---------- */

func (s *store) imou() (x imouAccount, err error) {
	var sealed []byte
	err = s.db.QueryRow(`SELECT app_id, secret_enc, region, events, public FROM imou`).Scan(&x.appID, &sealed, &x.region, &x.events, &x.public)
	if errors.Is(err, sql.ErrNoRows) {
		return x, errNotFound
	}
	if err != nil {
		return x, err
	}
	secret, err := s.open(sealed)
	x.secret = string(secret)
	return x, err
}

func (s *store) saveImou(x imouAccount) error {
	_, err := s.db.Exec(`INSERT INTO imou (one, app_id, secret_enc, region) VALUES (TRUE, $1, $2, $3)
		ON CONFLICT (one) DO UPDATE SET app_id = excluded.app_id, secret_enc = excluded.secret_enc, region = excluded.region, events = '', public = '', hook = ''`,
		x.appID, s.seal([]byte(x.secret)), x.region)
	return err
}

// imouCameras maps devices at Imou to cameras here.
func (s *store) imouCameras() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT device_id, camera_id FROM imou_cameras`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := map[string]string{}
	for rows.Next() {
		var device, camera string
		if err := rows.Scan(&device, &camera); err != nil {
			return nil, err
		}
		list[device] = camera
	}
	return list, rows.Err()
}

func (a *app) linkImou(device, camera string) error {
	if _, err := a.store.db.Exec(`WITH old AS (DELETE FROM imou_cameras WHERE device_id = $1 AND camera_id <> $2)
		INSERT INTO imou_cameras (camera_id, device_id) VALUES ($2, $1) ON CONFLICT (camera_id) DO UPDATE SET device_id = excluded.device_id`, device, camera); err != nil {
		return err
	}
	a.forget(camera)
	return a.store.forgetOptions(camera)
}

/* ---------- the switches in Advanced ---------- */

// imouLink returns "" for a camera that is not linked to Imou.
func (a *app) imouLink(id string) (device string, x imouAccount, err error) {
	err = a.store.db.QueryRow(`SELECT device_id FROM imou_cameras WHERE camera_id = $1`, id).Scan(&device)
	if errors.Is(err, sql.ErrNoRows) {
		return "", x, nil
	}
	if err == nil {
		x, err = a.store.imou()
	}
	return device, x, err
}

// imouOptions returns nil for a camera that is not linked to Imou.
func (a *app) imouOptions(id string) (func(context.Context) []option, error) {
	device, x, err := a.imouLink(id)
	if err != nil || device == "" {
		return nil, err
	}
	return func(ctx context.Context) []option {
		var list []option
		for _, p := range [][2]string{{imouPerson, "Nhận diện người"}, {imouMotion, "Phát hiện chuyển động"}} {
			on, err := a.imouRead(ctx, x, device, p[0])
			if err == nil && on != "0" && on != "1" {
				err = imouFault("DV2003") // 2 is "not loaded"
			}
			if err != nil {
				if p[0] == imouPerson {
					note := personNote("Chưa hỏi được Imou. " + imouReason(err) + " Sau đó bấm Quét lại.")
					if errors.Is(err, imouFault("DV2003")) {
						note = personNote("Imou báo mẫu camera này không cho app khác bật tắt nhận diện người. Hãy chỉnh trong app Imou Life.")
					}
					list = append(list, note)
				}
				continue
			}
			list = append(list, toggle("imou/"+p[0], p[1], on == "1", func(ctx context.Context, v string) error {
				value := 0
				if v == "true" {
					value = 1
				}
				if err := a.imouCall(ctx, x, "v2/device.property.set", map[string]any{"deviceId": device, "channelId": "0", "properties": map[string]any{p[0]: value}}, nil); err != nil {
					return imouRefusal(err)
				}
				return nil
			}))
		}
		return list
	}, nil
}

func (a *app) imouRead(ctx context.Context, x imouAccount, device, property string) (string, error) {
	var got struct {
		Properties map[string]any `json:"properties"`
	}
	err := a.imouCall(ctx, x, "v2/device.property.get", map[string]any{"deviceId": device, "channelId": "0", "properties": []string{property}}, &got)
	return fmt.Sprint(got.Properties[property]), err
}

/* ---------- the page in settings ---------- */

type imouDevice struct {
	ID       string `json:"deviceId"`
	Name     string `json:"deviceName"`
	Model    string `json:"deviceModel"`
	Status   string `json:"deviceStatus"`
	CameraID string `json:"cameraId"` // "" when it is not known here
}

func (a *app) imouDevices(ctx context.Context, x imouAccount) ([]imouDevice, error) {
	list := []imouDevice{}
	for page := 1; ; page++ {
		var got struct {
			DeviceList []imouDevice `json:"deviceList"`
		}
		if err := a.imouCall(ctx, x, "v2/device.detail.page", map[string]any{"page": page, "pageSize": 50}, &got); err != nil {
			return nil, err
		}
		list = append(list, got.DeviceList...)
		if len(got.DeviceList) < 50 || page == 20 {
			return list, nil
		}
	}
}

// matchImou finds the account's cameras here by the serial number they report themselves.
func (a *app) matchImou(ctx context.Context, x imouAccount) error {
	devices, err := a.imouDevices(ctx, x)
	if err != nil {
		return imouRefusal(err)
	}
	linked, err := a.store.imouCameras()
	if err != nil {
		return err
	}
	cameras, err := a.store.cameras()
	if err != nil {
		return err
	}
	serials := make([]string, len(cameras))
	var wg spoke.Group
	for i, c := range cameras {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, imouWait)
			defer cancel()
			if conn, err := a.conn(ctx, c.ID); err == nil {
				if t, err := conn.describe(ctx); err == nil {
					serials[i] = t.info.Serial
				}
			}
		})
	}
	wg.Wait()
	for _, d := range devices {
		if i := slices.IndexFunc(serials, func(s string) bool { return s != "" && strings.EqualFold(s, d.ID) }); i >= 0 && linked[d.ID] == "" {
			if err := a.linkImou(d.ID, cameras[i].ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// hearImou asks Imou to call this server when a camera sees someone. Imou tries the address at once, and allows ten such
// requests a day.
func (a *app) hearImou(ctx context.Context, x imouAccount) error {
	if a.public == "" || x.public == a.public && x.events == "" {
		return nil
	}
	key := rand.Text() + rand.Text()
	if _, err := a.store.db.Exec(`UPDATE imou SET hook = $1`, hashToken(key)); err != nil {
		return err
	}
	why := ""
	if err := a.imouCall(ctx, x, "setMessageCallback", map[string]any{"status": "on", "callbackUrl": a.public + "/imou/" + key, "callbackFlag": "capabilityEvent,alarm", "basePush": "2"}, nil); err != nil {
		why = imouReason(err)
	}
	_, err := a.store.db.Exec(`UPDATE imou SET events = $1, public = $2`, why, a.public)
	return err
}

func (a *app) getImou(w http.ResponseWriter, r *request) error {
	out := struct {
		Connected bool         `json:"connected"`
		AppID     string       `json:"appId"`
		Events    string       `json:"events"` // why people seen aren't told, "" when they are
		Error     string       `json:"error"`
		Cameras   []imouDevice `json:"cameras"`
	}{Cameras: []imouDevice{}}
	x, err := a.store.imou()
	if errors.Is(err, errNotFound) {
		writeJSON(w, http.StatusOK, out)
		return nil
	}
	if err != nil {
		return err
	}
	linked, err := a.store.imouCameras()
	if err != nil {
		return err
	}
	out.Connected, out.AppID, out.Events = true, x.appID, said(w, x.events)
	if a.public == "" {
		out.Events = said(w, "Máy chủ chưa có địa chỉ trên Internet để Imou gọi tới.")
	}
	if list, err := a.imouDevices(r.Context(), x); err != nil {
		out.Error = said(w, imouReason(err))
	} else {
		out.Cameras = list
	}
	for i := range out.Cameras {
		out.Cameras[i].CameraID = linked[out.Cameras[i].ID]
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (a *app) putImou(w http.ResponseWriter, r *request) error {
	var in struct{ AppID, Secret string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	x := imouAccount{appID: strings.TrimSpace(in.AppID), secret: strings.TrimSpace(in.Secret)}
	if x.appID == "" || x.secret == "" {
		return badRequest("Hãy điền App ID và App Secret.")
	}
	var refused error
	for _, region := range imouRegions { // an account lives in one of them
		x.region = region
		_, err := a.imou.get(r.Context(), x)
		if err == nil {
			refused = nil
			break
		}
		if refused == nil || errors.Is(err, imouFault("SN1001")) { // the one that knows the app says most
			refused = err
		}
	}
	if refused != nil {
		return imouRefusal(refused)
	}
	if err := a.unlinkImou(); err != nil { // perhaps another account
		return err
	}
	if err := a.store.saveImou(x); err != nil {
		return err
	}
	return a.checkImouNow(w, r, x)
}

func (a *app) checkImou(w http.ResponseWriter, r *request) error {
	x, err := a.store.imou()
	if err != nil {
		return err
	}
	return a.checkImouNow(w, r, x)
}

func (a *app) checkImouNow(w http.ResponseWriter, r *request, x imouAccount) error {
	if err := errors.Join(a.hearImou(r.Context(), x), a.matchImou(r.Context(), x)); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) unlinkImou() error {
	linked, err := a.store.imouCameras()
	if err != nil {
		return err
	}
	if _, err := a.store.db.Exec(`DELETE FROM imou_cameras`); err != nil {
		return err
	}
	for _, id := range linked {
		a.forget(id)
		if err := a.store.forgetOptions(id); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) removeImou(w http.ResponseWriter, r *request) error {
	x, err := a.store.imou()
	if err != nil {
		return err
	}
	if err := a.imouCall(r.Context(), x, "setMessageCallback", map[string]any{"status": "off"}, nil); err != nil {
		slog.Info("Imou still calls", "err", err) // to an address that no longer answers
	}
	if err := a.unlinkImou(); err != nil {
		return err
	}
	if _, err := a.store.db.Exec(`DELETE FROM imou`); err != nil {
		return err
	}
	a.imou.drop()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) putImouCamera(w http.ResponseWriter, r *request) error {
	var in struct{ DeviceID, CameraID string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if in.DeviceID == "" || !r.scope.sees(in.CameraID) {
		return errNotFound
	}
	if _, err := a.store.camera(in.CameraID); err != nil {
		return err
	}
	if err := a.linkImou(in.DeviceID, in.CameraID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// hookImou is called by Imou. Its messages are not signed, so the long key in the address is the permission, and nothing
// in them is used but which camera saw a person.
func (a *app) hookImou(w http.ResponseWriter, r *http.Request) {
	var known bool
	if err := a.store.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM imou WHERE hook = $1 AND hook <> '')`, hashToken(r.PathValue("key"))).Scan(&known); err != nil {
		fail(w, r, err)
		return
	}
	if !known {
		fail(w, r, errNotFound)
		return
	}
	var in struct {
		MsgType, DeviceID, LabelType string
		Time                         json.Number
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in)
	w.WriteHeader(http.StatusOK) // also when Imou only tries the address
	what := strings.ToLower(in.MsgType + " " + in.LabelType)
	if err != nil || !strings.Contains(what, "person") && !strings.Contains(what, "human") || strings.Contains(what, "enabled") {
		return
	}
	if at, err := in.Time.Int64(); err == nil && at > 0 && time.Since(time.Unix(at, 0)) > imouOld {
		return
	}
	linked, err := a.store.imouCameras()
	if err != nil {
		slog.Error("Imou event not saved", "err", err)
		return
	}
	if id := linked[in.DeviceID]; id != "" {
		a.noticed(context.WithoutCancel(r.Context()), id, "person")
	}
}
