package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TP-Link publishes no API for Tapo cameras. This speaks the one its app uses on the home network, with the owner's password.
// Every wrong password counts towards the camera's own lock, so one that was refused is not tried again.

var tapoPort = "443" // a variable for the tests

var tapoPause = 2 * time.Second // some refuse the first sign-in after a session has ended

var tapoHTTP = &http.Client{
	Timeout: 10 * time.Second,
	Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dialCamera(ctx, 5*time.Second, addr)
		},
		MaxIdleConnsPerHost: 1,
		IdleConnTimeout:     30 * time.Second,
		// Self-signed, and older ones know only ciphers Go no longer offers by itself.
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true, CipherSuites: []uint16{
			tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384, tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA, tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,
			tls.TLS_RSA_WITH_AES_256_GCM_SHA384, tls.TLS_RSA_WITH_AES_128_GCM_SHA256, tls.TLS_RSA_WITH_AES_128_CBC_SHA256, tls.TLS_RSA_WITH_AES_128_CBC_SHA, tls.TLS_RSA_WITH_AES_256_CBC_SHA,
		}},
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

var (
	errTapoPassword = apiError{http.StatusBadRequest, "tapo_password", "Camera không nhận mật khẩu này. Hãy nhập đúng mật khẩu của tài khoản TP-Link mà bạn dùng trong app Tapo."}
	errTapoAnswer   = apiError{http.StatusBadGateway, "tapo", "Camera trả lời điều app chưa hiểu, có thể vì firmware quá mới."}
	errTapoCovered  = apiError{http.StatusConflict, "tapo", "Camera đang che ống kính. Hãy tắt Che ống kính trước."}
)

func errTapoLocked(seconds int) error {
	return apiError{http.StatusTooManyRequests, "tapo_locked", fmt.Sprintf("Camera đang tạm khoá đăng nhập vì đã nhập sai nhiều lần. Chờ %d phút rồi bấm Quét lại.", seconds/60+1)}
}

type tapoLogin struct {
	user, password string
	owner          bool // of the TP-Link account, not of the camera account
}

// tapoLink is one signed-in camera. It outlives onvifConn, so that not every change signs in again.
type tapoLink struct {
	host   string
	logins []tapoLogin // in the order to try them
	forget func() error

	mu      sync.Mutex // the camera counts the messages, so they go one by one
	refused bool
	tried   int // the login that worked is logins[tried]
	stok    string
	seq     uint32
	ends    time.Time
	key, iv []byte
	tag     string // set for the older encrypted sessions
	spake   bool
	plain   bool // the oldest, without encryption of its own
}

type tapoReply struct {
	Code   *int            `json:"error_code"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Data   json.RawMessage `json:"data"`
	Info   json.RawMessage `json:"error_info"`
}

func (r tapoReply) code() int {
	if r.Code == nil {
		return 0
	}
	return *r.Code
}

// lock returns how long the camera refuses every login, 0 when it doesn't.
func (r tapoReply) lock() int {
	type held struct {
		Left int `json:"sec_left"`
	}
	var nested struct {
		held
		Data held `json:"data"`
	}
	json.Unmarshal(r.Result, &nested)
	left := max(nested.Left, nested.Data.Left)
	for _, part := range []json.RawMessage{r.Data, r.Info} {
		var h held
		json.Unmarshal(part, &h)
		left = max(left, h.Left)
	}
	return left
}

type tapoFault struct{ code int }

func (f tapoFault) Error() string { return "tapo: " + strconv.Itoa(f.code) }

func (l *tapoLink) post(ctx context.Context, path, kind string, body []byte, headers map[string]string) ([]byte, error) {
	origin := "https://" + net.JoinHostPort(l.host, tapoPort)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", kind)
	req.Header.Set("Accept", kind)
	req.Header.Set("Referer", origin)
	req.Header.Set("requestByApp", "true")
	req.Header.Set("User-Agent", "Tapo CameraClient Android")
	for k, v := range headers {
		req.Header[k] = []string{v} // as written
	}
	resp, err := tapoHTTP.Do(req)
	if err != nil {
		return nil, errCameraUnreachable
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, errCameraUnreachable
	}
	return data, nil
}

func (l *tapoLink) ask(ctx context.Context, params map[string]any) (r tapoReply, err error) {
	body, err := json.Marshal(map[string]any{"method": "login", "params": params})
	if err != nil {
		return r, err
	}
	data, err := l.post(ctx, "/", "application/json", body, nil)
	if err != nil {
		return r, err
	}
	if json.Unmarshal(data, &r) != nil {
		return r, errUnsupported // something else answers here
	}
	if left := r.lock(); left > 0 {
		return r, errTapoLocked(left)
	}
	return r, nil
}

func (l *tapoLink) signIn(ctx context.Context) error {
	if l.refused {
		return errTapoPassword
	}
	for ; l.tried < len(l.logins); l.tried++ {
		err := l.signInAs(ctx, l.logins[l.tried])
		if !errors.Is(err, errTapoPassword) {
			return err
		}
	}
	l.refused = true
	return errTapoPassword
}

func (l *tapoLink) signInAs(ctx context.Context, as tapoLogin) error {
	random := make([]byte, 8)
	rand.Read(random)
	cnonce := strings.ToUpper(hex.EncodeToString(random))
	r, err := l.ask(ctx, map[string]any{"cnonce": cnonce, "encrypt_type": "3", "username": as.user})
	if err != nil {
		return err
	}
	var hello struct {
		Data struct {
			Code    int
			Types   []string `json:"encrypt_type"`
			Nonce   string
			Confirm string `json:"device_confirm"`
		}
	}
	json.Unmarshal(r.Result, &hello)
	switch {
	case r.code() == -40211:
		if !as.owner { // these know only the TP-Link password
			return errTapoPassword
		}
		return l.signInSpake(ctx, as.password)
	case slices.Contains(hello.Data.Types, "3"):
		return l.signInDigest(ctx, as, cnonce, hello.Data.Nonce, hello.Data.Confirm)
	case r.code() == -40401 && len(hello.Data.Types) > 0:
		return l.signInPlain(ctx, as)
	case hello.Data.Code == -40411:
		return errTapoPassword
	}
	return errUnsupported
}

type tapoSession struct {
	Stok    string
	Seq     uint32 `json:"start_seq"`
	Group   string `json:"user_group"`
	Expired int
	Confirm []byte `json:"dev_confirm"`
}

func (l *tapoLink) signInDigest(ctx context.Context, as tapoLogin, cnonce, nonce, confirm string) error {
	upper := func(s string) string { return strings.ToUpper(hexSHA256(s)) }
	for _, hash := range []string{upper(as.password), strings.ToUpper(hexMD5(as.password))} {
		proof := upper(cnonce + hash + nonce)
		if confirm != proof+nonce+cnonce { // the camera shows first that it knows the password, so a wrong one is never sent
			continue
		}
		r, err := l.ask(ctx, map[string]any{"cnonce": cnonce, "encrypt_type": "3", "digest_passwd": upper(hash+cnonce+nonce) + cnonce + nonce, "username": as.user})
		if err != nil {
			return err
		}
		var s tapoSession
		if json.Unmarshal(r.Result, &s); r.code() != 0 || s.Stok == "" || s.Group != "" && s.Group != "root" {
			return errTapoPassword
		}
		key, iv := sha256.Sum256([]byte("lsk"+cnonce+nonce+proof)), sha256.Sum256([]byte("ivb"+cnonce+nonce+proof))
		l.stok, l.seq, l.key, l.iv, l.tag, l.spake, l.plain = s.Stok, s.Seq, key[:16], iv[:16], upper(hash+cnonce), false, false
		l.ends = time.Now().Add(24 * time.Hour) // it says itself when it is over
		return nil
	}
	return errTapoPassword
}

func (l *tapoLink) signInPlain(ctx context.Context, as tapoLogin) error {
	r, err := l.ask(ctx, map[string]any{"hashed": true, "password": strings.ToUpper(hexMD5(as.password)), "username": as.user})
	if err != nil {
		return err
	}
	var s tapoSession
	if json.Unmarshal(r.Result, &s); r.code() != 0 || s.Stok == "" {
		return errTapoPassword
	}
	l.stok, l.spake, l.plain, l.ends = s.Stok, false, true, time.Now().Add(24*time.Hour)
	return nil
}

func (l *tapoLink) signInSpake(ctx context.Context, password string) error {
	for _, passcode := range []string{hexMD5(password), strings.ToUpper(hexSHA256(password))} {
		random := make([]byte, 32)
		rand.Read(random)
		r, err := l.ask(ctx, map[string]any{"sub_method": "pake_register", "username": hexMD5("admin"), "user_random": std64(random),
			"cipher_suites": []int{1}, "encryption": []string{"aes_128_ccm"}, "passcode_type": "userpw"})
		if err != nil {
			return err
		}
		var offer spakeOffer
		if r.code() != 0 || json.Unmarshal(r.Result, &offer) != nil {
			slog.Info("tapo sign-in not understood", "code", r.code())
			return errTapoAnswer
		}
		x, err := randomScalar()
		if err != nil {
			return err
		}
		proof, err := spakeClient(offer, random, passcode, x)
		if errors.Is(err, errSpake) {
			return errTapoAnswer
		}
		if err != nil {
			return err
		}
		if r, err = l.ask(ctx, map[string]any{"sub_method": "pake_share", "user_share": std64(proof.share), "user_confirm": std64(proof.confirm)}); err != nil {
			return err
		}
		if r.code() == -40401 {
			continue
		}
		var s tapoSession
		if json.Unmarshal(r.Result, &s); r.code() != 0 || s.Stok == "" || subtle.ConstantTimeCompare(s.Confirm, proof.expect) != 1 {
			return errTapoAnswer
		}
		if s.Expired <= 0 {
			s.Expired = 3600
		}
		l.stok, l.seq, l.key, l.iv, l.spake, l.plain, l.ends = s.Stok, s.Seq, proof.key, proof.nonce, true, false, time.Now().Add(time.Duration(s.Expired)*time.Second)
		return nil
	}
	return errTapoPassword
}

// send carries one message inside the session.
func (l *tapoLink) send(ctx context.Context, message []byte) (r tapoReply, err error) {
	path := "/stok=" + url.PathEscape(l.stok) + "/ds"
	seq := l.seq
	l.seq++
	switch {
	case l.plain:
		data, err := l.post(ctx, path, "application/json", message, nil)
		if err == nil && json.Unmarshal(data, &r) != nil {
			err = tapoFault{-40401}
		}
		return r, err
	case l.spake:
		nonce := func(seq uint32) []byte { return binary.BigEndian.AppendUint32(slices.Clone(l.iv[:8]), seq) }
		sealed, err := ccmSeal(l.key, nonce(seq), message)
		if err != nil {
			return r, err
		}
		data, err := l.post(ctx, path, "application/octet-stream", append(binary.BigEndian.AppendUint32(nil, seq), sealed...), nil)
		if err != nil {
			return r, err
		}
		if bytes.HasPrefix(data, []byte("{")) { // refused before it was read
			json.Unmarshal(data, &r)
			return r, tapoFault{r.code()}
		}
		if len(data) < 4 {
			return r, tapoFault{-40401}
		}
		plain, err := ccmOpen(l.key, nonce(binary.BigEndian.Uint32(data)), data[4:])
		if err != nil || json.Unmarshal(plain, &r) != nil {
			return r, tapoFault{-40401}
		}
		return r, nil
	}
	block, err := aes.NewCipher(l.key)
	if err != nil {
		return r, err
	}
	pad := 16 - len(message)%16
	secret := append(slices.Clone(message), bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(block, l.iv).CryptBlocks(secret, secret)
	body, err := json.Marshal(map[string]any{"method": "securePassthrough", "params": map[string]string{"request": std64(secret)}})
	if err != nil {
		return r, err
	}
	number := strconv.FormatUint(uint64(seq), 10)
	data, err := l.post(ctx, path, "application/json", body, map[string]string{"Seq": number, "Tapo_tag": strings.ToUpper(hexSHA256(l.tag + string(body) + number))})
	if err != nil {
		return r, err
	}
	var outer struct {
		Code   int `json:"error_code"`
		Result struct{ Response string }
	}
	if json.Unmarshal(data, &outer) != nil {
		return r, tapoFault{-40401}
	}
	if outer.Code != 0 {
		return r, tapoFault{outer.Code}
	}
	secret, err = base64.StdEncoding.DecodeString(outer.Result.Response)
	if err != nil || len(secret) == 0 || len(secret)%16 != 0 {
		return r, tapoFault{-40401}
	}
	cipher.NewCBCDecrypter(block, l.iv).CryptBlocks(secret, secret)
	if pad := int(secret[len(secret)-1]); pad < 1 || pad > 16 || json.Unmarshal(secret[:len(secret)-pad], &r) != nil {
		return r, tapoFault{-40401}
	}
	return r, nil
}

// session makes sure someone is signed in.
func (l *tapoLink) session(ctx context.Context) error {
	if l.stok != "" && time.Now().Before(l.ends) {
		return nil
	}
	return l.signIn(ctx)
}

type tapoCall struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// call asks several things at once. What a camera doesn't know is missing in the answer.
func (l *tapoLink) call(ctx context.Context, calls ...tapoCall) (map[string]json.RawMessage, error) {
	message, err := json.Marshal(map[string]any{"method": "multipleRequest", "params": map[string]any{"requests": calls}})
	if err != nil {
		return nil, err
	}
	r, err := l.talk(ctx, message)
	if err != nil {
		return nil, err
	}
	var all struct{ Responses []tapoReply }
	if json.Unmarshal(r.Result, &all) != nil {
		return nil, errTapoAnswer
	}
	answers := map[string]json.RawMessage{}
	for i, one := range all.Responses {
		if one.code() != 0 {
			if len(calls) == 1 {
				return nil, tapoSaid(one.code())
			}
			continue
		}
		if one.Method == "" && len(all.Responses) == len(calls) {
			one.Method = calls[i].Method
		}
		answers[one.Method] = one.Result
	}
	return answers, nil
}

// do sends one of the few messages that go by themselves.
func (l *tapoLink) do(ctx context.Context, message map[string]any) error {
	l.mu.Lock()
	err := l.session(ctx)
	spake := l.spake
	l.mu.Unlock()
	if err != nil {
		return err
	}
	if spake { // these take nothing outside a list
		message = map[string]any{"method": "multipleRequest", "params": map[string]any{"requests": []any{message}}}
	}
	text, err := json.Marshal(message)
	if err != nil {
		return err
	}
	r, err := l.talk(ctx, text)
	if err != nil {
		return err
	}
	var all struct{ Responses []tapoReply }
	json.Unmarshal(r.Result, &all)
	for _, one := range all.Responses {
		if one.code() != 0 {
			return tapoSaid(one.code())
		}
	}
	return nil
}

func (l *tapoLink) talk(ctx context.Context, message []byte) (tapoReply, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for again := false; ; again = true {
		err := l.session(ctx)
		if err == nil {
			var r tapoReply
			if r, err = l.send(ctx, message); err == nil && r.code() != 0 {
				err = tapoFault{r.code()}
			}
			if err == nil {
				return r, nil
			}
		}
		var fault tapoFault
		if !errors.As(err, &fault) {
			return tapoReply{}, err
		}
		l.stok = ""
		if again || !slices.Contains([]int{-40401, -40413, -40421, -40210, -1}, fault.code) {
			return tapoReply{}, tapoSaid(fault.code)
		}
		if l.spake && !sleep(ctx, tapoPause) {
			return tapoReply{}, ctx.Err()
		}
	}
}

func tapoSaid(code int) error {
	if code == -64324 {
		return errTapoCovered
	}
	return cameraFault{Reason: fmt.Sprintf("Tapo: mã lỗi %d", code)}
}

const alarmGroup = "Còi và đèn báo động"

var tapoSwitches = []struct {
	id, group, label string
	method           string // after get and set
	root, section    string
	level, levelName string // the field of its sensitivity, if it has one
}{
	{"motion_detection", aiGroup, "Phát hiện chuyển động", "DetectionConfig", "motion_detection", "motion_det", "digital_sensitivity", "Độ nhạy chuyển động"},
	{"people_detection", aiGroup, "Nhận diện người", "PersonDetectionConfig", "people_detection", "detection", "sensitivity", "Độ nhạy với người"},
	{"vehicle_detection", aiGroup, "Nhận diện xe", "VehicleDetectionConfig", "vehicle_detection", "detection", "sensitivity", "Độ nhạy với xe"},
	{"pet_detection", aiGroup, "Nhận diện thú cưng", "PetDetectionConfig", "pet_detection", "detection", "sensitivity", "Độ nhạy với thú cưng"},
	{"bcd", aiGroup, "Nghe tiếng trẻ khóc", "BCDConfig", "sound_detection", "bcd", "", ""},
	{"lens_mask", privateGroup, "Che ống kính", "LensMaskConfig", "lens_mask", "lens_mask_info", "", ""},
	{"led", lightGroup, "Đèn báo trên thân camera", "LedStatus", "led", "config", "", ""},
}

func tapoParams(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func tapoNames(root string, names ...string) json.RawMessage {
	return tapoParams(map[string]any{root: map[string]any{"name": names}})
}

func onOff(v string) string { return map[string]string{"true": "on", "false": "off"}[v] }

func (c *onvifConn) tapoOptions(ctx context.Context) ([]option, error) {
	l := c.tapo
	if l == nil {
		return nil, errUnsupported
	}
	calls := []tapoCall{
		{"getAlertConfig", tapoNames("msg_alarm", "chn1_msg_alarm_info")},
		{"getWhitelampStatus", tapoParams(map[string]any{"image": map[string]any{"get_wtl_status": []string{"null"}}})},
		{"getAudioConfig", tapoNames("audio_config", "speaker", "microphone")},
	}
	for _, s := range tapoSwitches {
		calls = append(calls, tapoCall{"get" + s.method, tapoNames(s.root, s.section)})
	}
	answers, err := l.call(ctx, calls...)
	note := func(id, value string) ([]option, error) {
		return []option{{ID: id, Group: aiGroup, Label: "Camera Tapo", Kind: "note", Value: value}}, nil
	}
	var said apiError
	switch {
	case errors.Is(err, errCameraUnreachable), errors.Is(err, errUnsupported):
		return nil, errUnsupported
	case errors.Is(err, errTapoPassword):
		return note("vendor/tapo", "Nhập mật khẩu TP-Link một lần để bật tắt nhận diện người, còi báo động và che ống kính tại đây.")
	case errors.As(err, &said):
		return note("vendor/tapo-later", said.message)
	case err != nil:
		return nil, err
	}

	var list []option
	field := func(method string, path ...string) string {
		var v any
		json.Unmarshal(answers[method], &v)
		for _, p := range path {
			m, _ := v.(map[string]any)
			v = m[p]
		}
		switch v := v.(type) {
		case string:
			return v
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
		return ""
	}
	send := func(method, root, section string, values map[string]any) func(context.Context, string) error {
		return func(ctx context.Context, _ string) error {
			_, err := l.call(ctx, tapoCall{method, tapoParams(map[string]any{root: map[string]any{section: values}})})
			return err
		}
	}
	for _, s := range tapoSwitches {
		on := field("get"+s.method, s.root, s.section, "enabled")
		if on != "on" && on != "off" {
			continue
		}
		o := toggle("tapo/"+s.id, s.label, on == "on", func(ctx context.Context, v string) error {
			return send("set"+s.method, s.root, s.section, map[string]any{"enabled": onOff(v)})(ctx, v)
		})
		o.Group = s.group
		list = append(list, o)
		level := field("get"+s.method, s.root, s.section, s.level)
		if n, err := strconv.Atoi(level); s.level == "" || on == "off" || err != nil || n < 0 || n > 100 {
			continue
		}
		list = append(list, option{ID: "tapo/" + s.id + "/sensitivity", Group: s.group, Label: s.levelName, Kind: "range", Value: level, Min: 1, Max: 100, Step: 1,
			apply: func(ctx context.Context, v string) error {
				values := map[string]any{"enabled": on, s.level: v}
				if n, _ := strconv.ParseFloat(v, 64); s.level == "digital_sensitivity" { // the older field beside it
					values["sensitivity"] = map[bool]string{true: "low", false: map[bool]string{true: "medium", false: "high"}[n <= 50]}[n <= 20]
				}
				return send("set"+s.method, s.root, s.section, values)(ctx, v)
			}})
	}
	if now := field("getAlertConfig", "msg_alarm", "chn1_msg_alarm_info", "enabled"); now == "on" || now == "off" {
		o := toggle("tapo/alarm", "Tự hú còi và nháy đèn khi phát hiện", now == "on", func(ctx context.Context, v string) error {
			var kept struct {
				Alarm struct {
					Info map[string]any `json:"chn1_msg_alarm_info"`
				} `json:"msg_alarm"`
			}
			json.Unmarshal(answers["getAlertConfig"], &kept)
			info := map[string]any{"enabled": onOff(v), "alarm_type": "0", "light_type": "0", "alarm_mode": []string{"sound", "light"}}
			for k := range info {
				if was, ok := kept.Alarm.Info[k]; ok && k != "enabled" {
					if modes, isList := was.([]any); !isList || len(modes) > 0 {
						info[k] = was
					}
				}
			}
			return l.do(ctx, map[string]any{"method": "set", "msg_alarm": map[string]any{"chn1_msg_alarm_info": info}})
		})
		o.Group = alarmGroup
		list = append(list, o)
		for _, x := range []choice{{"start", "Hú còi ngay"}, {"stop", "Dừng còi"}} {
			list = append(list, option{ID: "tapo/siren/" + x.Value, Group: alarmGroup, Label: x.Label, Kind: "action", Choices: []choice{x}, Confirm: x.Value == "start",
				apply: func(ctx context.Context, v string) error {
					return l.do(ctx, map[string]any{"method": "do", "msg_alarm": map[string]any{"manual_msg_alarm": map[string]any{"action": v}}})
				}})
		}
	}
	if now := field("getWhitelampStatus", "status"); now == "0" || now == "1" {
		o := toggle("tapo/whitelamp", "Bật đèn trắng", now == "1", func(ctx context.Context, v string) error {
			if (now == "1") == (v == "true") { // the camera only knows how to change it
				return nil
			}
			_, err := l.call(ctx, tapoCall{"reverseWhitelampStatus", tapoParams(map[string]any{"image": map[string]any{"reverse_wtl_status": []string{"null"}}})})
			return err
		})
		o.Group = lightGroup
		list = append(list, o)
	}
	for _, x := range [][3]string{{"speaker", "setSpeakerVolume", "Âm lượng loa"}, {"microphone", "setMicrophoneVolume", "Độ nhạy micro"}} {
		volume := field("getAudioConfig", "audio_config", x[0], "volume")
		if n, err := strconv.Atoi(volume); err != nil || n < 0 || n > 100 {
			continue
		}
		list = append(list, option{ID: "tapo/" + x[0] + "Volume", Group: soundGroup, Label: x[2], Kind: "range", Value: volume, Max: 100, Step: 1, apply: func(ctx context.Context, v string) error {
			n, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return errInvalidValue
			}
			_, err = l.call(ctx, tapoCall{x[1], tapoParams(map[string]any{"method": "set", "audio_config": map[string]any{x[0]: map[string]any{"volume": int(n)}}})})
			return err
		}})
	}
	if l.forget != nil {
		list = append(list, option{ID: "tapo/forget", Group: privateGroup, Label: "Mật khẩu TP-Link đã lưu", Kind: "action", Choices: []choice{{"forget", "Quên mật khẩu"}}, Confirm: true,
			apply: func(context.Context, string) error { return l.forget() }})
	}
	return list, nil
}

// tapoPassword returns the password for a camera: its own, or else the last one another camera took, as a home has one account.
func (s *store) tapoPassword(id string) (password string, own bool, err error) {
	var sealed []byte
	err = s.db.QueryRow(`SELECT password_enc, camera_id = $1 FROM tapo ORDER BY camera_id = $1 DESC, at DESC LIMIT 1`, id).Scan(&sealed, &own)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	plain, err := s.open(sealed)
	return string(plain), own, err
}

// tapoLink keeps one link per camera for as long as its address and passwords are the same.
func (a *app) tapoLink(conn *onvifConn) (*tapoLink, error) {
	id := conn.cam.ID
	base, err := conn.vendorBase()
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	password, own, err := a.store.tapoPassword(id)
	if err != nil {
		return nil, err
	}
	fresh := &tapoLink{host: u.Hostname()}
	if password != "" {
		fresh.logins = append(fresh.logins, tapoLogin{"admin", password, true})
	}
	if conn.cam.Password != "" { // some take the camera account, so that nobody has to type anything
		fresh.logins = append(fresh.logins, tapoLogin{conn.cam.Username, conn.cam.Password, false})
	}
	if own {
		fresh.forget = func() error {
			if _, err := a.store.db.Exec(`DELETE FROM tapo WHERE camera_id = $1`, id); err != nil {
				return err
			}
			a.tapo.Delete(id)
			return a.store.forgetOptions(id)
		}
	}
	if old, ok := a.tapo.Load(id); ok {
		if l := old.(*tapoLink); l.host == fresh.host && slices.Equal(l.logins, fresh.logins) && (l.forget == nil) == !own {
			return l, nil
		}
	}
	a.tapo.Store(id, fresh)
	return fresh, nil
}

// putTapo tries the owner's TP-Link password on one camera, and keeps it when the camera takes it.
func (a *app) putTapo(w http.ResponseWriter, r *request) error {
	var in struct{ Password string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if in.Password == "" || len(in.Password) > 200 {
		return badRequest("Hãy nhập mật khẩu TP-Link.")
	}
	conn, err := a.conn(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if conn.tapo == nil {
		return errUnsupported
	}
	id := conn.cam.ID
	try := &tapoLink{host: conn.tapo.host, logins: []tapoLogin{{"admin", in.Password, true}}}
	if err := try.signIn(r.Context()); err != nil {
		return err
	}
	if _, err := a.store.db.Exec(`INSERT INTO tapo (camera_id, password_enc, at) VALUES ($1, $2, $3)
		ON CONFLICT (camera_id) DO UPDATE SET password_enc = excluded.password_enc, at = excluded.at`, id, a.store.seal([]byte(in.Password)), time.Now().UnixMilli()); err != nil {
		return err
	}
	a.tapo.Delete(id)
	// Other Tapo cameras that wait for a password try this one when someone looks at them next.
	rows, err := a.store.db.Query(`DELETE FROM camera_options WHERE camera_id = $1 OR list::text LIKE '%"vendor/tapo"%' RETURNING camera_id`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	a.forget(id)
	for rows.Next() {
		var other string
		if err := rows.Scan(&other); err != nil {
			return err
		}
		a.forget(other)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
