package main

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// What people did, for admins: sign-ins, cameras watched and changes. Never what they typed: no password, code, key or question.

const (
	activityRetention = 90 * 24 * time.Hour
	sameActivity      = time.Minute // the same thing again within this continues one entry
	watchTick         = 10 * time.Second
	activityPage      = 50
)

// deeds names every change that is kept. TestDeeds asks for a decision about each new route.
var deeds = map[string]string{
	"DELETE /api/session":                      "Đăng xuất",
	"POST /api/me/passkeys":                    "Thêm passkey",
	"DELETE /api/me/passkeys/{id}":             "Gỡ passkey",
	"PUT /api/ai-consent":                      "Đổi lựa chọn dùng dịch vụ AI",
	"PUT /api/cameras/{id}/sun":                "Sửa vùng nắng",
	"POST /api/alerts/{id}/take":               "Nhận lo một cảnh báo",
	"DELETE /api/alerts/{id}/take":             "Thôi lo một cảnh báo",
	"PUT /api/cameras/{id}/privacy":            "Che camera riêng tư",
	"DELETE /api/cameras/{id}/privacy":         "Mở lại camera đang che",
	"POST /api/cameras/{id}/move":              "Quay camera",
	"POST /api/cameras/{id}/presets/goto":      "Quay camera",
	"PUT /api/cameras/{id}/options":            "Đổi tuỳ chọn camera",
	"POST /api/subjects":                       "Thêm tên người hoặc vật",
	"PUT /api/subjects/{id}":                   "Sửa tên người hoặc vật",
	"DELETE /api/subjects/{id}":                "Xoá tên người hoặc vật",
	"PUT /api/events/{id}/labels/{subject}":    "Gắn tên vào sự kiện",
	"DELETE /api/events/{id}/labels/{subject}": "Gỡ tên khỏi sự kiện",
	"POST /api/children":                       "Thiết lập An toàn cho bé",
	"DELETE /api/children/{id}":                "Tắt và xoá An toàn cho bé",
	"POST /api/sightings/{id}":                 "Xác nhận người trong ảnh của bé",
	"POST /api/cameras/{id}/lookback":          "Tìm bằng Rewind",
	"POST /api/cameras":                        "Thêm camera",
	"POST /api/cameras/label":                  "Quét tem camera",
	"PUT /api/cameras/{id}":                    "Sửa kết nối camera",
	"DELETE /api/cameras/{id}":                 "Xoá camera",
	"PUT /api/cameras/{id}/snmp":               "Đổi SNMP của camera",
	"DELETE /api/cameras/{id}/snmp":            "Tắt SNMP của camera",
	"PUT /api/router":                          "Đổi kết nối router",
	"DELETE /api/router":                       "Gỡ kết nối router",
	"PUT /api/flows":                           "Bật nhận dữ liệu từ router",
	"DELETE /api/flows":                        "Tắt nhận dữ liệu từ router",
	"POST /api/cameras/{id}/firmware":          "Nâng cấp firmware camera",
	"PUT /api/cameras/{id}/firmware":           "Nâng cấp firmware camera bằng file",
	"PUT /api/cameras/places":                  "Đổi khu vực của camera",
	"PUT /api/cameras/{id}/place":              "Đổi khu vực của camera",
	"POST /api/second":                         "Tạo lệnh cài Hub phụ",
	"DELETE /api/second":                       "Gỡ Hub phụ",
	"POST /api/second/switch":                  "Chuyển sang Hub phụ",
	"POST /api/spokes":                         "Thêm nhà từ xa",
	"PUT /api/spokes/{id}":                     "Đổi tên nhà từ xa",
	"POST /api/spokes/{id}/link":               "Tạo liên kết cài Spoke",
	"DELETE /api/spokes/{id}":                  "Gỡ nhà từ xa",
	"POST /api/spokes/{id}/lock":               "Khoá Spoke",
	"DELETE /api/spokes/{id}/lock":             "Mở khoá Spoke",
	"PUT /api/nodes/updates":                   "Đổi cách cập nhật Spoke",
	"POST /api/nodes/{id}/update":              "Cập nhật Spoke",
	"POST /api/nodes/{id}/system":              "Cập nhật hệ điều hành của Spoke",
	"POST /api/nodes/{id}/setup":               "Đẩy dữ liệu tới Spoke",
	"POST /api/nodes/{id}/finder":              "Thử lại nhận ra người trên Spoke",
	"PUT /api/nodes/{id}/gateway":              "Đổi cổng thiết bị",
	"POST /api/nodes/{id}/gateway/join":        "Nối thiết bị vào cổng",
	"POST /api/nodes/{id}/matter":              "Thêm thiết bị Matter",
	"POST /api/nodes/{id}/matter/remove":       "Gỡ thiết bị Matter",
	"PUT /api/zigbee":                          "Đổi Zigbee",
	"PUT /api/zigbee/pairing":                  "Ghép thiết bị Zigbee",
	"POST /api/zigbee/remove":                  "Gỡ thiết bị Zigbee",
	"POST /api/sensors":                        "Thêm cảm biến",
	"PUT /api/sensors/{id}":                    "Sửa cảm biến",
	"DELETE /api/sensors/{id}":                 "Gỡ cảm biến",
	"PUT /api/cameras/environments":            "Xếp camera trong nhà, ngoài trời",
	"POST /api/places":                         "Thêm khu vực",
	"PUT /api/places/{id}":                     "Sửa khu vực",
	"DELETE /api/places/{id}":                  "Xoá khu vực",
	"PUT /api/map":                             "Sửa bản đồ nhà",
	"POST /api/scans":                          "Thêm mô hình 3D",
	"PUT /api/homes/rules":                     "Đổi quy tắc chung của các nhà",
	"PUT /api/homes/{id}/rules":                "Đổi quy tắc của một nhà",
	"DELETE /api/homes/{id}/rules":             "Cho một nhà theo quy tắc chung",
	"PUT /api/rhythm":                          "Đổi hoạt động thường nhật của mình",
	"DELETE /api/rhythm":                       "Tắt hoạt động thường nhật của mình",
	"POST /api/gadgets":                        "Thêm đèn, còi, khoá",
	"PUT /api/gadgets/{id}":                    "Sửa đèn, còi, khoá",
	"DELETE /api/gadgets/{id}":                 "Gỡ đèn, còi, khoá",
	"POST /api/gadgets/{id}/switch":            "Bật tắt đèn, còi, khoá",
	"POST /api/questions":                      "Thêm câu hỏi cho Trợ lý nhà",
	"DELETE /api/questions/{id}":               "Xoá câu hỏi của Trợ lý nhà",
	"POST /api/watches":                        "Thêm lời nhắc",
	"PUT /api/watches/{id}":                    "Sửa lời nhắc",
	"DELETE /api/watches/{id}":                 "Xoá lời nhắc",
	"POST /api/automations":                    "Thêm luồng tự động",
	"PUT /api/automations/{id}":                "Sửa luồng tự động",
	"DELETE /api/automations/{id}":             "Xoá luồng tự động",
	"PUT /api/automations/{id}/skips":          "Đổi lúc bỏ qua luồng tự động",
	"POST /api/automations/{id}/run":           "Gửi thử luồng tự động",
	"POST /api/customers":                      "Thêm khách quen",
	"PUT /api/customers/{id}":                  "Sửa khách quen",
	"DELETE /api/customers/{id}":               "Xoá khách quen",
	"POST /api/customers/{id}/faces":           "Thêm khuôn mặt khách quen",
	"DELETE /api/customers/{id}/faces":         "Xoá khuôn mặt khách quen",
	"PUT /api/people":                          "Đổi việc tự nhận ra người",
	"PUT /api/people/{group}":                  "Đặt tên cho người camera thấy",
	"DELETE /api/people/{group}":               "Xoá ảnh người camera thấy",
	"POST /api/subjects/{id}/faces":            "Thêm khuôn mặt người nhà",
	"DELETE /api/subjects/{id}/faces":          "Xoá khuôn mặt người nhà",
	"PUT /api/subjects/{id}/me":                "Đánh dấu một tên là Tôi",
	"DELETE /api/subjects/{id}/me":             "Bỏ đánh dấu Tôi",
	"PUT /api/ai":                              "Đổi dịch vụ AI",
	"DELETE /api/ai":                           "Gỡ dịch vụ AI",
	"PUT /api/channels/{kind}":                 "Đổi kênh cảnh báo",
	"DELETE /api/channels/{kind}":              "Gỡ kênh cảnh báo",
	"PUT /api/mail":                            "Đổi hộp thư gửi",
	"DELETE /api/mail":                         "Gỡ hộp thư gửi",
	"PUT /api/address":                         "Đổi cập nhật tên miền",
	"PUT /api/diagnosis":                       "Tạo mã kết nối Claude",
	"DELETE /api/diagnosis":                    "Tắt kết nối Claude",
	"PUT /api/backups/plan":                    "Đổi lịch sao lưu",
	"POST /api/backups/download":               "Tải bản sao lưu",
	"PUT /api/backups/clouds/password":         "Đổi mật khẩu sao lưu trên cloud",
	"POST /api/backups/clouds/{kind}/connect":  "Kết nối nơi sao lưu trên cloud",
	"DELETE /api/backups/clouds/{kind}":        "Ngắt nơi sao lưu trên cloud",
	"POST /api/signin/{provider}/try":          "Đổi cách đăng nhập",
	"DELETE /api/signin/{provider}":            "Gỡ cách đăng nhập",
	"DELETE /api/address":                      "Đổi cập nhật tên miền",
	"POST /api/address/https":                  "Thử lấy lại chứng chỉ HTTPS",
	"DELETE /api/xiaomi/{account}":             "Gỡ tài khoản Xiaomi",
	"PUT /api/imou":                            "Kết nối Imou",
	"PUT /api/cameras/{id}/tapo":               "Nhập mật khẩu Tapo",
	"PUT /api/imou/cameras":                    "Ghép camera với Imou",
	"DELETE /api/imou":                         "Gỡ kết nối Imou",
	"POST /api/xiaomi/cameras":                 "Thêm camera",
	"POST /api/update":                         "Cập nhật Buddy Vision",
	"POST /api/users":                          "Thêm người dùng",
	"PUT /api/users/{id}":                      "Đổi vai trò",
	"DELETE /api/users/{id}":                   "Xoá người dùng",
	"PUT /api/users/{id}/access":               "Đổi camera được xem",
	"POST /api/users/{id}/reset-mfa":           "Đặt lại mã đăng nhập",
	"restore":                                  "Khôi phục từ bản sao lưu",
	"signin":                                   "Đăng nhập",
	"watch":                                    "Xem camera",
	"replay":                                   "Xem bản ghi",
	"diagnose":                                 "Claude đọc số liệu chẩn đoán",
}

type activity struct {
	ID      int64  `json:"id"`
	UserID  int64  `json:"userId"`
	Name    string `json:"name"`
	Kind    string `json:"kind"` // signin, watch, replay or change
	Text    string `json:"text"`
	About   string `json:"about"` // the camera, person or device
	At      int64  `json:"at"`
	EndedAt int64  `json:"endedAt"` // of watching; otherwise the last time within the same minute
}

// did keeps what somebody did. It never stands in the way of doing it.
func (s *store) did(userID int64, what, about string, now time.Time) {
	res, err := s.db.Exec(`UPDATE activity SET ended_at = $1 WHERE user_id = $2 AND what = $3 AND about = $4 AND ended_at > $5`,
		now.Unix(), userID, what, about, now.Add(-sameActivity).Unix())
	if err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			return
		}
		_, err = s.db.Exec(`INSERT INTO activity (user_id, what, about, at, ended_at) SELECT id, $2, $3, $4, $4 FROM users WHERE id = $1`,
			userID, what, about, now.Unix())
	}
	if err != nil {
		slog.Error("activity not kept", "user", userID, "what", what, "err", err)
	}
}

// aboutOf names the camera or person that a route changes. It is asked first, since the change may be to delete them.
func (a *app) aboutOf(r *http.Request) string {
	name, table := "", ""
	if strings.Contains(r.Pattern, " /api/cameras/{id}") {
		table = "cameras"
	} else if strings.Contains(r.Pattern, " /api/users/{id}") {
		table = "users"
	} else if strings.Contains(r.Pattern, " /api/gadgets/{id}") {
		table = "gadgets"
	} else if strings.Contains(r.Pattern, " /api/automations/{id}") {
		table = "automations"
	} else if strings.Contains(r.Pattern, " /api/children/{id}") {
		table = "subjects"
	} else if strings.Contains(r.Pattern, " /api/homes/{id}") {
		table = "spokes"
	} else if strings.Contains(r.Pattern, " /api/nodes/{id}") {
		table = "spokes"
	} else if strings.Contains(r.Pattern, " /api/sensors/{id}") {
		table = "sensors"
	}
	if table != "" {
		a.store.db.QueryRow(`SELECT name FROM `+table+` WHERE id::text = $1`, r.PathValue("id")).Scan(&name)
	}
	return name
}

// deviceOf is the kind of device, from what a browser or the app says about itself.
func deviceOf(r *http.Request) string {
	agent := r.UserAgent()
	for _, d := range [][2]string{{"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Darwin", "iPhone"}, {"Android", "Android"}, {"Windows", "Windows"}, {"Mac OS", "Mac"}, {"Linux", "Linux"}} {
		if strings.Contains(agent, d[0]) {
			return d[1]
		}
	}
	return ""
}

func (a *app) signedIn(l *login, r *http.Request) {
	about := l.provider.Name
	if device := deviceOf(r); device != "" {
		about += ", " + device
	}
	a.store.did(l.user.ID, "signin", about, time.Now())
}

// watchActivity notes who watches what, and forgets what is too old.
func (a *app) watchActivity(ctx context.Context) {
	tick := time.NewTicker(watchTick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			a.noteWatching(now)
		}
	}
}

func (a *app) noteWatching(now time.Time) {
	if _, err := a.store.db.Exec(`DELETE FROM activity WHERE at < $1`, now.Add(-activityRetention).Unix()); err != nil {
		slog.Error("old activity not deleted", "err", err)
	}
	playing := a.live.watching(now)
	if len(playing) == 0 {
		return
	}
	names, err := a.store.cameraNames()
	if err != nil {
		slog.Error("activity not kept", "err", err)
		return
	}
	for _, x := range playing {
		if u, err := a.store.sessionUser(x.session); err == nil {
			what := "watch"
			if x.recording {
				what = "replay"
			}
			a.store.did(u.ID, what, names[x.camera], now)
		}
	}
}

func (s *store) cameraNames() (map[string]string, error) {
	list, err := s.cameras()
	names := map[string]string{}
	for _, c := range list {
		names[c.ID] = c.Name
	}
	return names, err
}

// listActivity answers an admin with the newest entries, or those before one, by person, kind and time.
func (a *app) listActivity(w http.ResponseWriter, r *request) error {
	number := func(name string) int64 { n, _ := strconv.ParseInt(r.URL.Query().Get(name), 10, 64); return n }
	rows, err := a.store.db.QueryContext(r.Context(), `SELECT x.id, x.user_id, u.name, x.what, x.about, x.at, x.ended_at
		FROM activity x JOIN users u ON u.id = x.user_id
		WHERE ($1 = 0 OR x.user_id = $1) AND ($2 = 0 OR x.id < $2)
			AND ($3 = '' OR x.what = $3 OR $3 = 'change' AND x.what LIKE '% %') AND ($4 = 0 OR x.at < $4)
		ORDER BY x.id DESC LIMIT $5`, number("user"), number("before"), r.URL.Query().Get("kind"), number("until"), activityPage)
	if err != nil {
		return err
	}
	defer rows.Close()
	list := []activity{}
	for rows.Next() {
		var x activity
		var what string
		if err := rows.Scan(&x.ID, &x.UserID, &x.Name, &what, &x.About, &x.At, &x.EndedAt); err != nil {
			return err
		}
		x.Kind = what
		if strings.Contains(what, " ") {
			x.Kind = "change"
		}
		x.Text = said(w, firstNonEmpty(deeds[what], "Thay đổi khác"))
		list = append(list, x)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}
