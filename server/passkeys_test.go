package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
)

// laptop is a laptop with a passkey: it answers what the browser would send.
type laptop struct {
	id       []byte
	key      *ecdsa.PrivateKey
	user     string // as the server gave it
	origin   string
	verified bool // the person showed face, finger or PIN
	count    uint32
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func newLaptop(origin string) *laptop {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	return &laptop{id: []byte(rand.Text()), key: key, origin: origin, verified: true}
}

func (d *laptop) answer(kind, challenge, host string, attested []byte) (client, data []byte) {
	client, _ = json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": d.origin, "crossOrigin": false})
	rp := sha256.Sum256([]byte(host))
	flags := byte(1)
	if d.verified {
		flags |= 4
	}
	if attested != nil {
		flags |= 0x40
	}
	d.count++
	data = binary.BigEndian.AppendUint32(append(rp[:], flags), d.count)
	return client, append(data, attested...)
}

func (d *laptop) create(options string) map[string]any {
	var o struct {
		Challenge string
		User      struct{ ID string }
	}
	json.Unmarshal([]byte(options), &o)
	d.user = o.User.ID
	point, _ := d.key.PublicKey.Bytes() // 4, x, y
	cose, _ := webauthncbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: point[1:33], -3: point[33:]})
	attested := append(make([]byte, 16), 0, byte(len(d.id)))
	client, data := d.answer("webauthn.create", o.Challenge, "cam.example", append(append(attested, d.id...), cose...))
	object, _ := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": data})
	return map[string]any{"id": b64(d.id), "rawId": b64(d.id), "type": "public-key",
		"response": map[string]any{"clientDataJSON": b64(client), "attestationObject": b64(object)}}
}

func (d *laptop) get(challenge string) string {
	client, data := d.answer("webauthn.get", challenge, "cam.example", nil)
	hash := sha256.Sum256(client)
	sum := sha256.Sum256(append(append([]byte{}, data...), hash[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, d.key, sum[:])
	raw, _ := json.Marshal(map[string]any{"id": b64(d.id), "rawId": b64(d.id), "type": "public-key",
		"response": map[string]any{"clientDataJSON": b64(client), "authenticatorData": b64(data), "signature": b64(sig), "userHandle": d.user}})
	return string(raw)
}

func (p *phone) askPasskey() string {
	p.t.Helper()
	req, _ := http.NewRequest("GET", p.srv.URL+"/auth/passkey/start?web", nil)
	resp, body := p.do(req)
	found := regexp.MustCompile(`data-options="([^"]+)"`).FindStringSubmatch(body)
	if found == nil {
		p.t.Fatalf("no passkey page: %d %s", resp.StatusCode, body)
	}
	var o struct{ Challenge, UserVerification string }
	json.Unmarshal([]byte(html.UnescapeString(found[1])), &o)
	if o.UserVerification != "required" {
		p.t.Errorf("the device may skip the face or PIN: %q", o.UserVerification)
	}
	return o.Challenge
}

func (p *phone) sendPasskey(answer string) int {
	p.t.Helper()
	req, _ := http.NewRequest("POST", p.srv.URL+"/auth/passkey/check", strings.NewReader(url.Values{"credential": {answer}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, _ := p.do(req)
	return resp.StatusCode
}

func TestPasskey(t *testing.T) {
	a := testApp(t)
	origin := "https://cam.example:1443" // the port belongs to the origin, not to the name
	a.passkeys = newRelyingParty(origin)
	if newRelyingParty("https://192.168.1.3") != nil {
		t.Error("an IP address can't have passkeys")
	}
	member := func(email string) (user, string) {
		a.store.putUser("google", email, viewer)
		u, err := a.store.signIn("google", email, email, email)
		if err != nil {
			t.Fatal(err)
		}
		token, _ := a.store.createSession(u.ID)
		return u, token
	}
	an, token := member("an@gmail.com")
	binh, other := member("binh@gmail.com")
	a.store.useTOTPStep(an.ID, 1) // enrolled long ago
	a.store.useTOTPStep(binh.ID, 1)
	p := newPhone(t, a)

	if len(a.signIns()) != 0 {
		t.Error("offered before anybody has one")
	}
	if status, _ := p.api("POST", "/api/me/passkeys/start", token, map[string]string{"code": "000000x"}); status != 403 {
		t.Errorf("a passkey needs the authenticator code: %d", status)
	}
	d := newLaptop(origin)
	add := func(d *laptop) int {
		t.Helper()
		a.store.db.Exec(`UPDATE users SET totp_last_step = 1`)
		status, options := p.api("POST", "/api/me/passkeys/start", token, map[string]string{"code": totp(an.TOTPSecret, time.Now().Unix()/30)})
		if status != 200 {
			t.Fatalf("start: %d %s", status, options)
		}
		status, _ = p.api("POST", "/api/me/passkeys", token, map[string]any{"name": "Laptop", "credential": d.create(options)})
		return status
	}
	lazy := newLaptop(origin)
	lazy.verified = false
	if status := add(lazy); status != 400 {
		t.Errorf("made without face or PIN: %d", status)
	}
	if status := add(d); status != 204 {
		t.Fatalf("add: %d", status)
	}
	if ways := a.signIns(); len(ways) != 1 || ways[0].ID != "passkey" {
		t.Error("not offered")
	}

	answer := d.get(p.askPasskey())
	if status := p.sendPasskey(answer); status != 303 {
		t.Fatalf("sign in: %d", status)
	}
	if status := p.sendPasskey(answer); status != 400 {
		t.Errorf("used twice: %d", status)
	}
	p.askPasskey()
	if status := p.sendPasskey(answer); status != 403 {
		t.Errorf("answer to an older question: %d", status)
	}
	d.verified = false
	if status := p.sendPasskey(d.get(p.askPasskey())); status != 403 {
		t.Errorf("without face or PIN: %d", status)
	}
	d.verified, d.origin = true, "https://cam.example.evil"
	if status := p.sendPasskey(d.get(p.askPasskey())); status != 403 {
		t.Errorf("answered on another site: %d", status)
	}
	d.origin = origin
	mine := d.user
	d.user = b64(keyHolder{user: binh}.WebAuthnID())
	if status := p.sendPasskey(d.get(p.askPasskey())); status != 403 {
		t.Errorf("signed in as somebody else: %d", status)
	}
	d.user, d.count = mine, 0
	if status := p.sendPasskey(d.get(p.askPasskey())); status != 403 {
		t.Errorf("a copy that lags behind: %d", status)
	}
	d.count = 100

	// The iPhone app gets a code instead of a cookie.
	sum := sha256.Sum256([]byte(p.verifier))
	req, _ := http.NewRequest("GET", p.srv.URL+"/auth/passkey/start?challenge="+b64(sum[:]), nil)
	_, body := p.do(req)
	var o struct{ Challenge string }
	json.Unmarshal([]byte(html.UnescapeString(regexp.MustCompile(`data-options="([^"]+)"`).FindStringSubmatch(body)[1])), &o)
	req, _ = http.NewRequest("POST", p.srv.URL+"/auth/passkey/check", strings.NewReader(url.Values{"credential": {d.get(o.Challenge)}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, _ := p.do(req)
	if status, _ := p.redeem(resp); status != 201 {
		t.Errorf("iPhone app: %d", status)
	}

	// Only the owner removes a passkey, and then it is worth nothing.
	p.api("DELETE", "/api/me/passkeys/"+b64(d.id), other, nil)
	if list, _ := a.store.passkeys(an.ID); len(list) != 1 || list[0].UsedAt == 0 {
		t.Errorf("list: %+v", list)
	}
	challenge := p.askPasskey()
	p.api("DELETE", "/api/me/passkeys/"+b64(d.id), token, nil)
	if status := p.sendPasskey(d.get(challenge)); status != 403 {
		t.Errorf("removed passkey: %d", status)
	}
	if status := add(newLaptop(origin)); status != 204 {
		t.Fatalf("add again: %d", status)
	}
	if err := a.store.resetMFA(an.ID); err != nil || a.store.anyPasskey() {
		t.Errorf("a reset must forget passkeys: %v", err)
	}

	// Whoever does the second step at Entra has no code here, so the sign-in must be recent.
	if status, _ := p.api("POST", "/api/me/passkeys/start", other, nil); status != 403 {
		t.Errorf("no code: %d", status)
	}
	a.store.db.Exec(`UPDATE users SET totp_last_step = 0`)
	if status, _ := p.api("POST", "/api/me/passkeys/start", other, map[string]string{}); status != 200 {
		t.Errorf("signed in just now: %d", status)
	}
	a.store.db.Exec(`UPDATE sessions SET created_at = created_at - 3600`)
	if status, _ := p.api("POST", "/api/me/passkeys/start", other, map[string]string{}); status != 403 {
		t.Errorf("signed in an hour ago: %d", status)
	}
}
