package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The example in Imou's documentation of its signature.
func TestImouSignature(t *testing.T) {
	if got := imouSign("test123456789test123456789", 1706511734, "f5a1ae2d-c09c-4d39-a744-83a5c2c653c2"); got != "xjhCQBoJ9hRDsCjyDcHjtDNzRZ3ZJezcawsfWeiaoxU=" {
		t.Error(got)
	}
}

type fakeImou struct {
	mu      sync.Mutex
	person  any // nil: this model has none
	tokens  int
	expired bool
	hook    string
	hookOK  bool

	asked     []string // about recordings
	playFault string
}

func (f *fakeImou) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		System struct {
			AppID, Nonce, Sign string
			Time               int64
		}
		Params map[string]any
	}
	json.NewDecoder(r.Body).Decode(&in)
	f.mu.Lock()
	defer f.mu.Unlock()
	answer := func(code string, data any) {
		json.NewEncoder(w).Encode(map[string]any{"id": "1", "result": map[string]any{"code": code, "msg": "", "data": data}})
	}
	method, sg := strings.TrimPrefix(r.URL.Path[strings.Index(r.URL.Path[1:], "/")+1:], "/openapi/"), strings.HasPrefix(r.URL.Path, "/sg/")
	switch {
	case in.System.AppID != "lc1" || sg: // the account is in Europe
		answer("SN1004", nil)
	case in.System.Sign != imouSign("s3cret", in.System.Time, in.System.Nonce):
		answer("SN1001", nil)
	case method == "accessToken":
		f.tokens++
		f.expired = false
		answer("0", map[string]any{"accessToken": "At_1", "expireTime": 259200})
	case in.Params["token"] != "At_1" || f.expired:
		answer("TK1002", nil)
	case method == "v2/device.detail.page":
		answer("0", map[string]any{"deviceList": []any{map[string]any{"deviceId": "SN", "deviceName": "Sân", "deviceModel": "IPC"}, map[string]any{"deviceId": "OTHER", "deviceName": "Kho"}}})
	case method == "setMessageCallback":
		f.hook, _ = in.Params["callbackUrl"].(string)
		if in.Params["status"] == "on" && !f.hookOK {
			answer("PARAM_ILLEGAL_VALUE", nil)
			return
		}
		answer("0", map[string]any{})
	case method == "queryLocalRecords":
		f.asked = append(f.asked, fmt.Sprint(in.Params["beginTime"], " ", in.Params["endTime"], " ", in.Params["queryRange"]))
		if f.playFault != "" {
			answer(f.playFault, nil)
			return
		}
		records := []any{map[string]any{"beginTime": "2026-12-20 09:10:00", "endTime": "2026-12-20 09:20:00", "type": "Event"}, map[string]any{"beginTime": "2026-12-20 09:00:00", "endTime": "2026-12-20 09:10:00", "type": "Timing"}}
		if in.Params["queryRange"] == "1-100" { // a full page, the rest of it long ago
			for len(records) < 100 {
				records = append(records, map[string]any{"beginTime": "2026-12-20 07:00:00", "endTime": "2026-12-20 07:01:00", "type": "Timing"})
			}
		} else {
			records = []any{map[string]any{"beginTime": "2026-12-20 10:00:00", "endTime": "2026-12-20 10:05:00", "type": "Timing"}}
		}
		answer("0", map[string]any{"records": records})
	case method == "createVideoDownloadStreamUrl":
		f.asked = append(f.asked, fmt.Sprint(in.Params["businessType"], " ", in.Params["beginTime"], " ", in.Params["endTime"]))
		key := sha256.Sum256([]byte("At_1ENCRYPTKEY"))
		block, _ := aes.NewCipher(key[:])
		box, _ := cipher.NewGCM(block)
		nonce := []byte("twelve bytes")
		answer("0", map[string]any{"url": box.Seal(nonce, nonce, []byte("rtsp://play.example/x?token=1"), nil)})
	case method == "v2/device.property.get" && in.Params["properties"].([]any)[0] == imouPerson && f.person != nil && in.Params["channelId"] == "0":
		answer("0", map[string]any{"properties": map[string]any{imouPerson: f.person}})
	case method == "v2/device.property.set" && in.Params["deviceId"] == "SN":
		f.person = in.Params["properties"].(map[string]any)[imouPerson]
		answer("0", map[string]any{})
	default:
		answer("DV2003", nil)
	}
}

func TestImou(t *testing.T) {
	f := &fakeImou{person: 0, hookOK: true}
	srv := httptest.NewServer(f)
	defer srv.Close()
	client, host := cloudClient, imouHost
	cloudClient, imouHost = srv.Client(), func(region string) string { return srv.URL + "/" + region }
	defer func() { cloudClient, imouHost = client, host }()

	c := newFirmwareCamera(t, "LC")
	b := newFirmwareBench(t, c)
	b.a.public = "https://home.example:1443"
	call := func(method, path string, body any) (int, string) {
		t.Helper()
		status, text := b.p.api(method, path, b.tokens[admin], body)
		return status, text
	}
	options := func() string {
		t.Helper()
		_, body := call("GET", "/api/cameras/cam/options", nil)
		return body
	}
	c.extra = func(w http.ResponseWriter, r *http.Request, _ string) bool {
		if strings.HasPrefix(r.URL.Path, "/cgi-bin/") {
			http.NotFound(w, r)
			return true
		}
		return false
	}
	if body := options(); !strings.Contains(body, "vendor/imou") {
		t.Errorf("no way shown to connect: %s", body)
	}
	for _, x := range [][3]string{{"lc1", "wrong", "App Secret"}, {"other", "s3cret", "App ID"}, {"", "", "Hãy điền"}} {
		if status, body := call("PUT", "/api/imou", map[string]string{"appId": x[0], "secret": x[1]}); status < 400 || !strings.Contains(body, x[2]) {
			t.Errorf("%v: %d %s", x, status, body)
		}
	}
	if status, body := call("PUT", "/api/imou", map[string]string{"appId": " lc1 ", "secret": "s3cret"}); status != 204 {
		t.Fatalf("%d %s", status, body)
	}
	_, body := call("GET", "/api/imou", nil)
	if !strings.Contains(body, `"cameraId":"cam"`) || !strings.Contains(body, `"events":""`) || strings.Contains(body, "s3cret") || !strings.Contains(body, `"error":""`) {
		t.Errorf("%s", body)
	}
	if body := options(); !strings.Contains(body, `"imou/`+imouPerson+`"`) || strings.Contains(body, "vendor/imou") {
		t.Errorf("no switch: %s", body)
	}
	f.mu.Lock()
	f.expired = true
	f.mu.Unlock()
	if status, body := call("PUT", "/api/cameras/cam/options", map[string]string{"id": "imou/" + imouPerson, "value": "true", "was": "false"}); status != 204 {
		t.Errorf("%d %s", status, body)
	}
	f.mu.Lock()
	if f.person != 1.0 || f.tokens != 2 {
		t.Errorf("person %v, %d tokens", f.person, f.tokens)
	}
	hook := strings.TrimPrefix(f.hook, "https://home.example:1443")
	f.person = nil
	f.mu.Unlock()
	if !strings.HasPrefix(hook, "/imou/") {
		t.Fatal(hook)
	}

	// Imou tells about people.
	events := func() (n int) {
		b.a.store.db.QueryRow(`SELECT count(*) FROM events WHERE kind = 'person'`).Scan(&n)
		return n
	}
	send := func(path string, message map[string]any) int {
		status, _ := b.p.api("POST", path, "", message)
		return status
	}
	now := time.Now().Unix()
	for _, x := range []struct {
		message map[string]any
		want    int
	}{
		{map[string]any{"msgType": "detection.motion.detected", "deviceId": "SN", "time": now}, 0},
		{map[string]any{"msgType": "detection.person.detected", "deviceId": "SN", "time": now - 3600}, 0},
		{map[string]any{"msgType": "detection.person.detected", "deviceId": "STRANGER", "time": now}, 0},
		{map[string]any{"msgType": "detection.person.detected", "deviceId": "SN", "time": now, "outputData": map[string]any{}}, 1},
		{map[string]any{"msgType": "human", "deviceId": "SN", "time": now}, 1}, // the same person, in the older form
	} {
		if status := send(hook, x.message); status != 200 || events() != x.want {
			t.Errorf("%v: %d, %d events", x.message, status, events())
		}
	}
	b.a.lastSeen.Clear()
	b.p.api("PUT", "/api/cameras/cam/privacy", b.tokens[admin], map[string]any{})
	if send(hook, map[string]any{"msgType": "human", "deviceId": "SN", "time": now}); events() != 1 {
		t.Error("a covered camera's person was kept")
	}
	b.p.api("DELETE", "/api/cameras/cam/privacy", b.tokens[admin], nil)
	if send(hook, map[string]any{"msgType": "human", "deviceId": "SN", "time": now}); events() != 2 {
		t.Error("uncovered, and still not heard")
	}
	if resp, err := b.p.srv.Client().Get(b.p.srv.URL + hook); err != nil || resp.StatusCode != 200 {
		t.Error("the address doesn't answer when Imou tries it", err)
	} else {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	if status := send("/imou/", map[string]any{}); status == 200 {
		t.Error("an empty key opens it")
	}

	_, body = call("GET", "/api/cameras/cam/options?scan", nil)
	if !strings.Contains(body, "Imou báo mẫu camera này") {
		t.Errorf("a model without it: %s", body)
	}
	if status, _ := call("PUT", "/api/imou/cameras", map[string]string{"deviceId": "OTHER", "cameraId": "cam"}); status != 204 {
		t.Error(status)
	}
	if status, body := call("DELETE", "/api/imou", nil); status != 204 || send(hook, map[string]any{}) != 404 {
		t.Errorf("still open after it was removed: %s", body)
	}
	if body := options(); !strings.Contains(body, "vendor/imou") {
		t.Errorf("%s", body)
	}

	// Imou can't reach this server: the switch works all the same, and the page says why no people are told.
	f.mu.Lock()
	f.hookOK = false
	f.mu.Unlock()
	if status, body := call("PUT", "/api/imou", map[string]string{"appId": "lc1", "secret": "s3cret"}); status != 204 {
		t.Fatalf("%d %s", status, body)
	}
	if _, body := call("GET", "/api/imou", nil); !strings.Contains(body, "chưa gọi được") {
		t.Errorf("%s", body)
	}
}

func TestImouRecordings(t *testing.T) {
	f := &fakeImou{person: 0}
	srv := httptest.NewServer(f)
	defer srv.Close()
	client, host := cloudClient, imouHost
	cloudClient, imouHost = srv.Client(), func(region string) string { return srv.URL + "/" + region }
	defer func() { cloudClient, imouHost = client, host }()
	c := newFirmwareCamera(t, "LC")
	c.clock = 0
	c.extra = func(w http.ResponseWriter, r *http.Request, body string) bool {
		if strings.HasPrefix(r.URL.Path, "/cgi-bin/") {
			panic(http.ErrAbortHandler)
		}
		if !strings.Contains(body, "GetSystemDateAndTime") {
			return false
		}
		for time.Now().Nanosecond() > 2e8 { // its clock has whole seconds: late in one, the app takes it for a second behind
			time.Sleep(10 * time.Millisecond)
		}
		now := time.Now().UTC()
		part := func(name string, t time.Time) string {
			return fmt.Sprintf(`<tt:%s><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:%s>`,
				name, t.Hour(), t.Minute(), t.Second(), t.Year(), t.Month(), t.Day(), name)
		}
		return soapAnswer(w, "GetSystemDateAndTime", `<x:SystemDateAndTime>`+part("UTCDateTime", now)+part("LocalDateTime", now.Add(7*time.Hour))+`</x:SystemDateAndTime>`)
	}
	b := newFirmwareBench(t, c)
	from := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC) // 7 in the morning there
	list := func() (int, string) {
		return b.p.api("GET", fmt.Sprintf("/api/cameras/cam/recordings?from=%d&until=%d", from.Unix(), from.Add(6*time.Hour).Unix()), b.tokens[admin], nil)
	}
	if status, body := list(); status != 422 || !strings.Contains(body, "imou_needed") {
		t.Errorf("not connected: %d %s", status, body)
	}
	if status, body := b.p.api("PUT", "/api/imou", b.tokens[admin], map[string]string{"appId": "lc1", "secret": "s3cret"}); status != 204 {
		t.Fatalf("%d %s", status, body)
	}
	status, body := list()
	at := func(h, m int) int64 {
		return from.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute).Unix()
	}
	for _, want := range []string{fmt.Sprintf(`{"start":%d,"end":%d,"event":false}`, at(2, 0), at(2, 10)), fmt.Sprintf(`{"start":%d,"end":%d,"event":true}`, at(2, 10), at(2, 20)), fmt.Sprintf(`"start":%d`, at(3, 0))} {
		if status != 200 || !strings.Contains(body, want) {
			t.Errorf("no %s: %d %s", want, status, body)
		}
	}
	conn, err := b.a.conn(t.Context(), "cam")
	if err != nil {
		t.Fatal(err)
	}
	spans := conn.recentRecordings(time.Unix(at(2, 5), 0))
	if len(spans) == 0 {
		t.Fatal("the list is not kept")
	}
	if addr, err := spans[0].play(t.Context(), time.Unix(at(2, 5), 0)); err != nil || addr != "rtsp://play.example/x?token=1" {
		t.Errorf("%s %v", addr, err)
	}
	f.mu.Lock()
	if want := []string{"2026-12-20 07:00:00 2026-12-20 13:00:00 1-100", "2026-12-20 07:00:00 2026-12-20 13:00:00 101-200", "localRecord 2026-12-20 09:05:00 2026-12-20 09:20:00"}; !slices.Equal(f.asked, want) {
		t.Errorf("%q", f.asked)
	}
	f.playFault = "OP1019"
	f.mu.Unlock()
	if status, body := list(); status != 200 || !strings.Contains(body, `"recordings":[]`) {
		t.Errorf("%d %s", status, body)
	}
	f.mu.Lock()
	f.playFault = "DV1049"
	f.mu.Unlock()
	if status, body := list(); status != 422 || !strings.Contains(body, "chưa có thẻ nhớ") {
		t.Errorf("%d %s", status, body)
	}
	if _, err := imouAddress("AAAA", "At_1"); err == nil {
		t.Error("nonsense was taken for an address")
	}
}
