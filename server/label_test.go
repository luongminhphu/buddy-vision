package main

import (
	"context"
	"crypto/aes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

func TestReadLabel(t *testing.T) {
	for text, want := range map[string]cameraLabel{
		"{SN:7H056D3FPAZ8961,DT:IPC-C22EP-A-imou,SC:L2565F3A,NC:005}": {"imou", "7H056D3FPAZ8961", "IPC-C22EP-A-imou", "L2565F3A"},
		"{SN:7H056D3FPAZ8961,SC:L2565F3A,PID:WKuVw9K2}":               {"imou", "7H056D3FPAZ8961", "", "L2565F3A"},
		"{SN:7H056D3FPAZ8961,DT:IPC-C12P-imou,NC:006}":                {"imou", "7H056D3FPAZ8961", "IPC-C12P-imou", ""},
		"{SN:7H056D3FPAZ8961,DT:DH-IPC-HFW2431T,SC:L2565F3A,NC:005}":  {"dahua", "7H056D3FPAZ8961", "DH-IPC-HFW2431T", ""},
		"7H056D3FPAZ8961": {"imou", "7H056D3FPAZ8961", "", ""},
		"www.ezviz.com\rBA1234567\rABCDEF\rCS-C6N-A0-1C2WFR":     {"ezviz", "BA1234567", "CS-C6N-A0-1C2WFR", "ABCDEF"},
		"www.hik-connect.com\nD12345678\nABCDEF\nDS-2CD2143G2-I": {"hikvision", "D12345678", "DS-2CD2143G2-I", ""},
	} {
		if got, ok := readLabel(text); !ok || got != want {
			t.Errorf("%q: %v %+v", text, ok, got)
		}
	}
	for _, text := range []string{"", "{", "{}", "{SN:}", "https://www.tapo.com/app", "WIFI:S:home;T:WPA;P:secret;;", "MT:Y.K9042C00KA0648G00", "\r\r"} {
		if got, ok := readLabel(text); ok {
			t.Errorf("%q was read as %+v", text, got)
		}
	}
}

// fakeNew is a Dahua or Imou camera on the network at 127.0.0.x, with no password until it gets one.
type fakeNew struct {
	*testing.T
	key *rsa.PrivateKey
	ip  string

	mu       sync.Mutex
	password string
	serial   string
}

func (f *fakeNew) answer(_ context.Context, q spoke.Question) []spoke.Answer {
	f.mu.Lock()
	defer f.mu.Unlock()
	var in struct {
		MAC, Method string
		Params      struct{ Cipher, Content, Salt string }
	}
	if q.To != "239.255.255.251:37810" {
		return nil
	}
	if !dahuaSays(q.Payload, &in) || string(q.Payload[4:8]) != "DHIP" {
		f.Errorf("asked %q", q.Payload)
	}
	say := func(text string, args ...any) []spoke.Answer {
		return []spoke.Answer{{From: "127.0.0.99", Data: append(make([]byte, 32), "{}\x00"...)}, {From: f.ip, Data: append(make([]byte, 32), fmt.Sprintf(text, args...)+"\x00"...)}}
	}
	if in.Method == "DHDiscover.search" {
		state := 1157
		if f.password != "" {
			state = 1158
		}
		return say(`{"mac":"14:A7:8B:00:00:01","method":"client.notifyDevInfo","params":{"deviceInfo":{"DeviceClass":"IPC","DeviceType":"IPC-C22EP-A","Vendor":"LC","SerialNo":"%s","Init":%d}}}`, f.serial, state)
	}
	if in.MAC != "14:A7:8B:00:00:01" || f.password != "" {
		f.Errorf("%s for %q, with password %q", in.Method, in.MAC, f.password)
		return nil
	}
	if in.Method == "Security.getEncryptInfo" {
		return say(`{"mac":"%s","method":"client.notifyEncryptInfo","params":{"asymmetric":"RSA","pub":"N:%X,E:010001","cipher":["AES"]}}`, in.MAC, f.key.N)
	}
	salt, _ := hex.DecodeString(in.Params.Salt)
	key, err := rsa.DecryptPKCS1v15(nil, f.key, salt)
	if err != nil {
		f.Error(err)
		return nil
	}
	text, _ := base64.StdEncoding.DecodeString(in.Params.Content)
	block, _ := aes.NewCipher(key)
	for i := 0; i < len(text); i += 16 {
		block.Decrypt(text[i:], text[i:])
	}
	var account struct{ Name, Pwd string }
	if err := json.Unmarshal([]byte(strings.TrimRight(string(text), "\x00")), &account); err != nil || account.Name != "admin" {
		f.Errorf("%q: %v", text, err)
	}
	f.password = account.Pwd
	return say(`{"method":"client.notifyDevInit","params":{"result":true}}`)
}

func TestAddByLabel(t *testing.T) {
	a := testApp(t)
	a.store.putUser("google", "phu@gmail.com", admin)
	u, err := a.store.signIn("google", "phu@gmail.com", "phu@gmail.com", "Phu")
	if err != nil {
		t.Fatal(err)
	}
	token, _ := a.store.createSession(u.ID)
	p := newPhone(t, a)
	cameraAt(t, "127.0.0.3", "8899") // its password is s3cret&
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeNew{T: t, key: key, ip: "127.0.0.3", password: "s3cret&", serial: "7H056D3FPAZ8961"}
	old := askHere
	askHere = f.answer
	t.Cleanup(func() { askHere = old })
	scan := func(in map[string]any) labelAnswer {
		t.Helper()
		status, body := p.api("POST", "/api/cameras/label", token, in)
		var out labelAnswer
		if json.Unmarshal([]byte(body), &out); status != 200 {
			t.Fatalf("%d %s", status, body)
		}
		return out
	}
	const text = "{SN:7H056D3FPAZ8961,DT:IPC-C22EP-A-imou,SC:L2565F3A,NC:005}"
	if got := scan(map[string]any{"text": "https://example.com"}); got.State != "unknown" {
		t.Errorf("%+v", got)
	}
	// The password was changed in the maker's app: the code fails once, then the person types it.
	got := scan(map[string]any{"text": text})
	if got.State != "password" || !got.Ask || hostOf(got.URL) != "127.0.0.3" || got.Name != "Imou C22EP-A" {
		t.Fatalf("%+v", got)
	}
	got = scan(map[string]any{"text": text, "url": got.URL, "password": "s3cret&"})
	if got.State != "added" || got.ID == "" {
		t.Fatalf("%+v", got)
	}
	if got := scan(map[string]any{"text": text}); got.State != "here" {
		t.Errorf("%+v", got)
	}
	a.store.deleteCamera(got.ID)
	// Nobody may give a camera a password that has one.
	if status, body := p.api("POST", "/api/cameras/label", token, map[string]any{"text": text, "url": "http://127.0.0.3/", "new": true}); status != 409 {
		t.Errorf("%d %s", status, body)
	}
	// After a reset it has none, and the app says so before it does anything.
	f.password = ""
	got = scan(map[string]any{"text": text})
	if got.State != "new" || got.Ask || f.password != "" {
		t.Fatalf("%+v, password %q", got, f.password)
	}
	got = scan(map[string]any{"text": text, "url": got.URL, "new": true})
	if f.password != "L2565F3A" || got.State != "password" { // this fake camera's ONVIF keeps its own password
		t.Errorf("%+v, password %q", got, f.password)
	}
	if status, _ := p.api("POST", "/api/cameras/label", "", map[string]any{"text": text}); status != 401 {
		t.Errorf("without signing in: %d", status)
	}
}

func TestGoodPassword(t *testing.T) {
	for s, want := range map[string]bool{"L2565F3A": true, "abcdefgh": false, "12345678": false, "abc123": false, "abcd'1234": false, "abcd 1234": false, "abcd1234": true, "mật khẩu 1": false, strings.Repeat("a1", 17): false} {
		if goodPassword(s) != want {
			t.Errorf("%q", s)
		}
	}
}
