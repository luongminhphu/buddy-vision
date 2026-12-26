package main

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"
)

func testPusher() (*pusher, error) {
	apple, err := applePusherFromEnv()
	if err != nil {
		return nil, err
	}
	web, err := newWebPusher(bytes.Repeat([]byte{7}, 32), "https://camera.example.com")
	return &pusher{web: web, apple: apple}, err
}

// The worked example in RFC 8291, section 5.
func TestSealMatchesTheStandard(t *testing.T) {
	raw := func(s string) []byte { b, _ := base64.RawURLEncoding.DecodeString(s); return b }
	mine, err := ecdh.P256().NewPrivateKey(raw("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := seal("BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4.BTBZMqHH6r4Tts7J_aSIgg",
		[]byte("When I grow up, I want to be a watermelon"), raw("DGv6ra1nlYgDCS1FRnbzlw"), mine)
	want := "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	if err != nil || base64.RawURLEncoding.EncodeToString(got) != want {
		t.Errorf("%v\n%s\n%s", err, base64.RawURLEncoding.EncodeToString(got), want)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBrowserNotifications(t *testing.T) {
	a := testApp(t)
	var err error
	if a.push, err = testPusher(); err != nil {
		t.Fatal(err)
	}
	status, sent := http.StatusCreated, 0
	a.push.web.client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		sent++
		if !strings.HasPrefix(r.Header.Get("Authorization"), "vapid t=ey") || r.Header.Get("TTL") == "" || r.Header.Get("Content-Encoding") != "aes128gcm" {
			t.Errorf("bad headers: %v", r.Header)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	p := newPhone(t, a)
	a.store.putUser("google", "an@gmail.com", viewer)
	u, _ := a.store.signIn("google", "an@gmail.com", "An", "an")
	token, _ := a.store.createSession(u.ID)
	browser, _ := ecdh.P256().GenerateKey(rand.Reader)
	add := func(endpoint string) int {
		code, _ := p.api("POST", "/api/browsers", token, map[string]any{"endpoint": endpoint, "try": true, "keys": map[string]string{
			"p256dh": base64.RawURLEncoding.EncodeToString(browser.PublicKey().Bytes()), "auth": base64.RawURLEncoding.EncodeToString(make([]byte, 16))}})
		return code
	}
	for _, bad := range []string{"http://fcm.googleapis.com/x", "https://192.168.1.1/x", "https://fcm.googleapis.com.evil.com/x", "https://fcm.googleapis.com:8443/x", "https://a@web.push.apple.com/x"} {
		if code := add(bad); code != 400 || sent != 0 {
			t.Errorf("%s: %d", bad, code)
		}
	}
	const good = "https://web.push.apple.com/abc"
	status = http.StatusForbidden
	if code := add(good); code != 502 {
		t.Errorf("a refused try: %d", code)
	}
	status = http.StatusCreated
	if code := add(good); code != 204 || sent != 2 {
		t.Errorf("turn on: %d, %d sent", code, sent)
	}
	if list, _ := a.store.devices(0); len(list) != 1 {
		t.Fatalf("%d browsers", len(list))
	}
	if code, _ := p.api("DELETE", "/api/browsers", token, nil); code != 204 {
		t.Errorf("turn off: %d", code)
	}
	if list, _ := a.store.devices(0); len(list) != 0 {
		t.Error("still on after turning off")
	}
	status = http.StatusGone
	if gone, err := a.push.deliver(device{token: good, keys: base64.RawURLEncoding.EncodeToString(browser.PublicKey().Bytes()) + "." + base64.RawURLEncoding.EncodeToString(make([]byte, 16))}, message{title: "a", body: "b"}); !gone || err == nil {
		t.Error("a browser that is gone is kept")
	}
}
