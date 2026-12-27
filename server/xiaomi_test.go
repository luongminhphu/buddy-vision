package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/xiaomi"
)

// fakeXiaomi asks for a captcha, then for a code, and has one camera in Singapore.
type fakeXiaomi struct{ address string }

func (f *fakeXiaomi) Login(user, password string) error {
	if password != "right" {
		return errors.New(`xiaomi: {"code":70016,"userId":"private"}`)
	}
	return &xiaomi.LoginError{Captcha: []byte("jpeg")}
}
func (f *fakeXiaomi) LoginWithCaptcha(string) error {
	return &xiaomi.LoginError{VerifyPhone: "+84*****12"}
}
func (f *fakeXiaomi) LoginWithVerify(ticket string) error {
	if ticket != "123456" {
		panic("wrong login step")
	}
	return nil
}
func (f *fakeXiaomi) LoginWithToken(id, token string) error {
	if token != "to:ken" {
		return errors.New("no")
	}
	return nil
}
func (f *fakeXiaomi) UserToken() (string, string) { return "77", "to:ken" }
func (f *fakeXiaomi) Request(base, api, params string, _ map[string]string) ([]byte, error) {
	switch {
	case strings.Contains(base, "//sg."):
		return json.Marshal(map[string]any{"list": []map[string]string{{"did": "1", "name": "Ban công", "model": "chuangmi.camera.046c04", "localip": f.address}, {"did": "2", "name": "Đèn", "model": "yeelink.light.x", "localip": "192.168.1.8"}}})
	case strings.Contains(base, "//ru."):
		return nil, errors.New("503")
	}
	return []byte(`{"list":[]}`), nil
}

func TestXiaomi(t *testing.T) {
	cloud, real := &fakeXiaomi{"192.168.1.7"}, newXiaomi
	newXiaomi = func() xiaomiCloud { return cloud }
	t.Cleanup(func() { newXiaomi = real })
	a := testApp(t)
	a.store.putUser("google", "a@x.vn", admin)
	u, _ := a.store.signIn("google", "a@x.vn", "a", "a")
	token, _ := a.store.createSession(u.ID)
	p := newPhone(t, a)
	login := func(in map[string]string) (int, string) { return p.api("POST", "/api/xiaomi/login", token, in) }
	if status, body := login(map[string]string{"username": "a", "password": "wrong"}); status != 422 || strings.Contains(body, "private") {
		t.Errorf("wrong password: %d %s", status, body)
	}
	if status, _ := login(map[string]string{"captcha": "x"}); status != 422 {
		t.Errorf("a captcha out of nowhere: %d", status)
	}
	account := map[string]string{"username": "a", "password": "right"}
	login(account)
	login(map[string]string{"captcha": "x"})
	if status, _ := login(map[string]string{"verify": "000000"}); status != 422 { // the library panics here
		t.Errorf("wrong code: %d", status)
	}
	if _, body := login(account); !strings.Contains(body, `"captcha":"anBlZw=="`) {
		t.Errorf("captcha: %s", body)
	}
	if _, body := login(map[string]string{"captcha": "x"}); !strings.Contains(body, "+84*****12") {
		t.Errorf("code: %s", body)
	}
	if status, body := login(map[string]string{"verify": "123456"}); status != 200 || !strings.Contains(body, "done") {
		t.Fatalf("signed in: %d %s", status, body)
	}
	if _, body := p.api("GET", "/api/xiaomi", token, nil); !strings.Contains(body, "Ban công") || strings.Contains(body, "Đèn") || strings.Contains(body, "to:ken") {
		t.Errorf("list: %s", body)
	}

	if err := a.store.saveCamera(camera{ID: "x", Name: "Ban công", URL: "rtsp://127.0.0.1:18554/SECRET"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.db.Exec(`INSERT INTO xiaomi_cameras VALUES ('x', '77', 'sg', '1', 'chuangmi.camera.046c04', '192.168.1.7')`); err != nil {
		t.Fatal(err)
	}
	cloud.address = "192.168.1.70"
	a.followXiaomi()
	raw, err := a.bridgeConfig()
	var config struct{ Xiaomi, Streams map[string]string }
	json.Unmarshal(raw, &config)
	source, _ := url.Parse(config.Streams["SECRET"])
	if err != nil || config.Xiaomi["77"] != "to:ken" || source == nil || source.Host != "192.168.1.70" || source.User.String() != "77:sg" || source.Query().Get("did") != "1" {
		t.Errorf("configuration: %s", raw)
	}
	a.store.deleteCamera("x")
	if raw, _ := a.bridgeConfig(); raw != nil {
		t.Errorf("still something to do: %s", raw)
	}
}

// The real program takes the configuration, and answers here only.
func TestBridgeStarts(t *testing.T) {
	if _, err := exec.LookPath(bridgeProgram); err != nil {
		t.Skip("no go2rtc here")
	}
	stop := runBridge(context.Background(), []byte(`{"app":{"modules":["rtsp","xiaomi"]},"log":{"level":"warn","format":"text"},"rtsp":{"listen":"`+bridgeAddress+`"},"xiaomi":{"77":"to:ken"},"streams":{"SECRET":"xiaomi://77:sg@192.0.2.1?did=1&model=chuangmi.camera.046c04"}}`))
	defer stop()
	ask := func(path string) string {
		conn, err := net.DialTimeout("tcp", bridgeAddress, time.Second)
		if err != nil {
			return ""
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(8 * time.Second))
		conn.Write([]byte("DESCRIBE rtsp://" + bridgeAddress + "/" + path + " RTSP/1.0\r\nCSeq: 1\r\nAccept: application/sdp\r\n\r\n"))
		buf := make([]byte, 100)
		n, _ := conn.Read(buf)
		return "answered " + string(buf[:n])
	}
	answer := ""
	for deadline := time.Now().Add(10 * time.Second); answer == "" && time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		answer = ask("nothing")
	}
	if !strings.HasPrefix(answer, "answered") || strings.Contains(answer, "200 OK") {
		t.Errorf("a stream that doesn't exist: %q", answer)
	}
}
