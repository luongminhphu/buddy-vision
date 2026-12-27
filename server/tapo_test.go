package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The expected values come from other programs: openssl passwd, Python's cryptography, and pytapo's arithmetic.
func TestTapoArithmetic(t *testing.T) {
	for prefix, want := range map[string]string{
		"$5$saltstring":                          "$5$saltstring$5B8vYYiY.CVt1RlTTf8KbXBH3hsxY/GNooZaBBGWEc5",
		"$5$rounds=10000$saltstringsaltstring$x": "$5$rounds=10000$saltstringsaltst$3xv.VbSHBb41AL9AvLeujZkZRBAwqFMz2.opqey6IcA",
	} {
		if got := sha256Crypt("Hello world!", prefix); got != want {
			t.Errorf("%s: %s", prefix, got)
		}
	}
	key, nonce := make([]byte, 16), make([]byte, 12)
	for i := range key {
		key[i] = byte(i)
	}
	copy(nonce, key)
	sealed, err := ccmSeal(key, nonce, []byte("Buddy Vision asks two blocks."))
	if want := "71609703a5a092d8027aa68e228bf6eb1f766d45a424d554210427eedeb4b5a6860c4e5b65ad07255e88555ac6"; err != nil || hex.EncodeToString(sealed) != want {
		t.Errorf("%x %v", sealed, err)
	}
	if plain, err := ccmOpen(key, nonce, sealed); err != nil || string(plain) != "Buddy Vision asks two blocks." {
		t.Errorf("%s %v", plain, err)
	}
	sealed[3] ^= 1
	if _, err := ccmOpen(key, nonce, sealed); err == nil {
		t.Error("a changed message was taken")
	}

	share, _ := base64.StdEncoding.DecodeString("BMnuTYGrPqYgTu8aFFrtWLvpJRCOBkwSi7KF6p+KiqYlRjzgVNAWaSi7DQmSgvAMGNKsY43CW2kjEpJ3IxR1aaw=")
	o := spakeOffer{Random: bytes.Repeat([]byte("D"), 32), Salt: []byte("0123456789abcdef"), Share: share, Iterations: 1000}
	o.Extra.Type, o.Extra.Params.ID, o.Extra.Params.Prefix = "password_shadow", 5, "$5$saltstring$"
	p, err := spakeClient(o, bytes.Repeat([]byte("U"), 32), hexMD5("testpass"), big.NewInt(42))
	if got := fmt.Sprintf("%x %x %x %x", p.share, p.confirm, p.key, p.nonce); err != nil || got != "04a911526c8721e5112866cf595658e0ae1ae1bbb43fb0b30bfd5b0c5bceac5494be1e7e47997f0b6cf176725b72f482572d46d38b1ee707a0cc792d0ace9133f6 "+
		"1bf1912cbd4c1d92610dbbd9240b08805a7a46475e48c2778cefb7e3c8cfc884 e03c5363151c366c828cd14252ea15eb f149f24f9dc8df3a2a2bda9e" {
		t.Errorf("%s %v", got, err)
	}
	o.Share = append(slices.Clone(share[:64]), share[64]^1)
	if _, err := spakeClient(o, nil, "x", big.NewInt(42)); err != errSpake {
		t.Errorf("a point off the curve: %v", err)
	}
}

// fakeTapo is a pretend camera with one of the three ways to sign in.
type fakeTapo struct {
	mu       sync.Mutex
	way      string // digest | spake | plain
	password string
	user     string
	locked   int
	wrong    int // sign-ins it refused
	signIns  int
	state    map[string]map[string]any
	lamp     int
	done     []string

	stok, tag, cnonce string
	key, iv           []byte
	seq               uint32
	offer             spakeOffer
	ours              []byte // user_random
	y                 *big.Int
}

const tapoNonce = "FEDCBA9876543210"

func (f *fakeTapo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	say := func(code int, result any) {
		json.NewEncoder(w).Encode(map[string]any{"error_code": code, "result": result})
	}
	if r.URL.Path == "/" {
		f.login(body, say)
		return
	}
	if r.URL.Path != "/stok="+f.stok+"/ds" || f.stok == "" {
		say(-40401, nil)
		return
	}
	if f.way == "plain" {
		w.Write(f.answer(body))
		return
	}
	if f.way == "spake" {
		nonce := append(slices.Clone(f.iv[:8]), body[:4]...)
		plain, err := ccmOpen(f.key, nonce, body[4:])
		if err != nil || binary.BigEndian.Uint32(body) != f.seq || !bytes.HasPrefix(plain, []byte(`{"method":"multipleRequest"`)) {
			say(-40401, nil)
			return
		}
		f.seq++
		sealed, _ := ccmSeal(f.key, nonce, f.answer(plain))
		w.Write(append(slices.Clone(body[:4]), sealed...))
		return
	}
	if number := fmt.Sprint(f.seq); r.Header.Get("Seq") != number || r.Header.Get("Tapo_tag") != strings.ToUpper(hexSHA256(f.tag+string(body)+number)) {
		say(-40413, nil)
		return
	}
	f.seq++
	var in struct{ Params struct{ Request []byte } }
	json.Unmarshal(body, &in)
	block, _ := aes.NewCipher(f.key)
	text := in.Params.Request
	cipher.NewCBCDecrypter(block, f.iv).CryptBlocks(text, text)
	out := f.answer(text[:len(text)-int(text[len(text)-1])])
	pad := 16 - len(out)%16
	out = append(out, bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(block, f.iv).CryptBlocks(out, out)
	say(0, map[string]any{"response": out})
}

func (f *fakeTapo) login(body []byte, say func(int, any)) {
	var in struct {
		Params struct {
			Cnonce, Username, Password string
			Digest                     string `json:"digest_passwd"`
			Step                       string `json:"sub_method"`
			Random                     []byte `json:"user_random"`
			Share                      []byte `json:"user_share"`
			Confirm                    []byte `json:"user_confirm"`
		}
	}
	json.Unmarshal(body, &in)
	p := in.Params
	upper := func(s string) string { return strings.ToUpper(hexSHA256(s)) }
	if f.locked > 0 {
		say(-40401, map[string]any{"data": map[string]any{"code": -40404, "sec_left": f.locked}})
		return
	}
	in1 := func() { f.signIns++; f.stok = fmt.Sprint("t", f.signIns); f.seq = 7 }
	switch {
	case f.way == "plain" && p.Password == "":
		say(-40401, map[string]any{"data": map[string]any{"code": -40411, "encrypt_type": []string{"1", "2"}, "time": 9, "max_time": 10, "sec_left": 0}})
	case f.way == "plain":
		if p.Username != f.user || p.Password != strings.ToUpper(hexMD5(f.password)) {
			f.wrong++
			say(-40401, nil)
			return
		}
		in1()
		say(0, map[string]any{"stok": f.stok, "user_group": "root"})
	case f.way == "digest" && p.Digest == "":
		f.cnonce = p.Cnonce
		hash := strings.ToUpper(hexMD5(f.password))
		if p.Username != f.user {
			hash = "?"
		}
		say(-40413, map[string]any{"data": map[string]any{"code": -40401, "encrypt_type": []string{"3"}, "nonce": tapoNonce, "device_confirm": upper(p.Cnonce+hash+tapoNonce) + tapoNonce + p.Cnonce}})
	case f.way == "digest":
		hash := strings.ToUpper(hexMD5(f.password))
		if p.Digest != upper(hash+f.cnonce+tapoNonce)+f.cnonce+tapoNonce {
			f.wrong++
			say(-40413, nil)
			return
		}
		proof := upper(f.cnonce + hash + tapoNonce)
		key, iv := sha256.Sum256([]byte("lsk"+f.cnonce+tapoNonce+proof)), sha256.Sum256([]byte("ivb"+f.cnonce+tapoNonce+proof))
		f.key, f.iv, f.tag = key[:16], iv[:16], upper(hash+f.cnonce)
		in1()
		say(0, map[string]any{"stok": f.stok, "start_seq": f.seq, "user_group": "root"})
	case p.Step == "":
		say(-40211, nil)
	case p.Step == "pake_register":
		f.offer = spakeOffer{Random: bytes.Repeat([]byte("D"), 32), Salt: []byte("0123456789abcdef"), Iterations: 100}
		f.ours, f.y = p.Random, big.NewInt(987654321)
		w0, _, _ := spakeSecrets(hexMD5(f.password), f.offer)
		gx, gy := elliptic.P256().ScalarBaseMult(f.y.Bytes())
		f.offer.Share = curvePoint{gx, gy}.plus(spakeN.times(w0)).bytes()
		say(0, map[string]any{"dev_random": f.offer.Random, "dev_salt": f.offer.Salt, "dev_share": f.offer.Share, "iterations": 100})
	case p.Step == "pake_share": // the camera's side: Z = y(X - w0 M), V = y w1 G
		w0, w1, _ := spakeSecrets(hexMD5(f.password), f.offer)
		x, y := elliptic.Unmarshal(elliptic.P256(), p.Share)
		gx, gy := elliptic.P256().ScalarBaseMult(w1.Bytes())
		proof, _ := spakeKeys(spakeContext(f.ours, f.offer.Random), p.Share, f.offer.Share, curvePoint{x, y}.plus(spakeM.times(w0).minus()).times(f.y), curvePoint{gx, gy}.times(f.y), w0)
		if !bytes.Equal(proof.confirm, p.Confirm) {
			f.wrong++
			say(-40401, nil)
			return
		}
		f.key, f.iv = proof.key, proof.nonce
		in1()
		say(0, map[string]any{"stok": f.stok, "start_seq": f.seq, "dev_confirm": proof.expect, "expired": 3600})
	}
}

func (f *fakeTapo) answer(message []byte) []byte {
	type call struct {
		Method string
		Params map[string]map[string]any
		Alarm  map[string]map[string]any `json:"msg_alarm"`
	}
	one := func(c call) (int, any) {
		for root, section := range c.Params {
			switch {
			case c.Method == "getWhitelampStatus":
				return 0, map[string]any{"status": f.lamp, "rest_time": 0}
			case c.Method == "reverseWhitelampStatus":
				f.lamp = 1 - f.lamp
				return 0, nil
			case f.state[root] == nil:
				return -40106, nil
			case strings.HasPrefix(c.Method, "get"):
				return 0, map[string]any{root: f.state[root]}
			}
			for name, fields := range section {
				now := f.state[root][name].(map[string]any)
				for k, v := range fields.(map[string]any) {
					now[k] = v
				}
			}
			return 0, nil
		}
		if c.Method == "do" || c.Method == "set" {
			text, _ := json.Marshal(c.Alarm)
			f.done = append(f.done, string(text))
			return 0, nil
		}
		return -40106, nil
	}
	var in struct {
		call
		Params json.RawMessage
	}
	json.Unmarshal(message, &in)
	var out any
	if in.Method == "multipleRequest" {
		var p struct{ Requests []json.RawMessage }
		json.Unmarshal(in.Params, &p)
		replies := []any{}
		for _, raw := range p.Requests {
			var c call
			json.Unmarshal(raw, &c)
			if strings.HasSuffix(c.Method, "Volume") { // it has a "method" among its sections
				var v struct {
					Params struct {
						Audio map[string]map[string]any `json:"audio_config"`
					}
				}
				json.Unmarshal(raw, &v)
				f.state["audio_config"]["speaker"] = v.Params.Audio["speaker"]
				c.Method = "done"
				replies = append(replies, map[string]any{"method": "setSpeakerVolume", "error_code": 0})
				continue
			}
			code, result := one(c)
			replies = append(replies, map[string]any{"method": c.Method, "error_code": code, "result": result})
		}
		out = map[string]any{"error_code": 0, "result": map[string]any{"responses": replies}}
	} else {
		code, _ := one(call{Method: in.Method, Alarm: in.Alarm})
		out = map[string]any{"error_code": code}
	}
	text, _ := json.Marshal(out)
	return text
}

func newFakeTapo(t *testing.T, way string) *fakeTapo {
	f := &fakeTapo{way: way, user: "admin", password: "tplink-pw", state: map[string]map[string]any{
		"people_detection": {"detection": map[string]any{"enabled": "off", "sensitivity": "60"}},
		"motion_detection": {"motion_det": map[string]any{"enabled": "on", "digital_sensitivity": "60", "sensitivity": "medium"}},
		"lens_mask":        {"lens_mask_info": map[string]any{"enabled": "off"}},
		"msg_alarm":        {"chn1_msg_alarm_info": map[string]any{"enabled": "off", "alarm_type": "1", "light_type": "1", "alarm_mode": []string{"sound"}}},
		"audio_config":     {"speaker": map[string]any{"volume": "70"}},
	}}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, pause, vigi := tapoPort, tapoPause, vigiPort
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	tapoPort, tapoPause = u.Port(), time.Millisecond
	_, vigiPort, _ = net.SplitHostPort(closed.Addr().String())
	t.Cleanup(func() { tapoPort, tapoPause, vigiPort = port, pause, vigi })
	return f
}

func TestTapo(t *testing.T) {
	for _, way := range []string{"digest", "spake", "plain"} {
		t.Run(way, func(t *testing.T) {
			f := newFakeTapo(t, way)
			b := newFirmwareBench(t, newFirmwareCamera(t, "tp-link"))
			options := func(query string) string {
				t.Helper()
				status, body := b.p.api("GET", "/api/cameras/cam/options"+query, b.tokens[admin], nil)
				if status != 200 {
					t.Fatalf("%d %s", status, body)
				}
				return body
			}
			set := func(id, value, was string) {
				t.Helper()
				if status, body := b.p.api("PUT", "/api/cameras/cam/options", b.tokens[admin], map[string]string{"id": id, "value": value, "was": was}); status != 204 {
					t.Errorf("%s: %d %s", id, status, body)
				}
			}
			password := func(who role, p string) (int, string) {
				return b.p.api("PUT", "/api/cameras/cam/tapo", b.tokens[who], map[string]string{"password": p})
			}

			// Without the TP-Link password it tries the camera account once, then asks for it.
			for range 2 {
				if body := options(""); !strings.Contains(body, `"vendor/tapo"`) {
					t.Fatal(body)
				}
				b.a.store.forgetOptions("cam")
				b.a.forget("cam")
			}
			f.mu.Lock()
			if f.wrong > 1 {
				t.Errorf("%d wrong sign-ins sent", f.wrong)
			}
			f.mu.Unlock()
			if status, _ := password(operator, "tplink-pw"); status != 403 {
				t.Errorf("an operator may set it: %d", status)
			}
			if status, body := password(admin, "nope"); status != 400 || !strings.Contains(body, "tapo_password") {
				t.Errorf("%d %s", status, body)
			}
			f.mu.Lock()
			f.locked = 1500
			f.mu.Unlock()
			if status, body := password(admin, "tplink-pw"); status != 429 || !strings.Contains(body, "26 phút") {
				t.Errorf("%d %s", status, body)
			}
			f.mu.Lock()
			f.locked, f.signIns = 0, 0
			f.mu.Unlock()
			options("") // so that a note is kept
			if status, body := password(admin, "tplink-pw"); status != 204 {
				t.Fatalf("%d %s", status, body)
			}
			body := options("")
			for _, want := range []string{"tapo/people_detection", "tapo/motion_detection/sensitivity", "tapo/lens_mask", "tapo/alarm", "tapo/siren/start", "tapo/whitelamp", "tapo/speakerVolume", "tapo/forget"} {
				if !strings.Contains(body, `"`+want+`"`) {
					t.Errorf("no %s in %s", want, body)
				}
			}
			for _, not := range []string{"vendor/tapo", "tapo/vehicle_detection", "tapo/people_detection/sensitivity", "tplink-pw"} {
				if strings.Contains(body, not) {
					t.Errorf("%s in %s", not, body)
				}
			}

			set("tapo/people_detection", "true", "false")
			set("tapo/motion_detection/sensitivity", "20", "60")
			set("tapo/alarm", "true", "false")
			set("tapo/siren/start", "start", "")
			set("tapo/whitelamp", "true", "false")
			set("tapo/speakerVolume", "30", "70")
			f.mu.Lock()
			if f.signIns != 2 { // the try, and the one that lasts
				t.Errorf("signed in %d times", f.signIns)
			}
			f.stok = "" // its session is over
			f.mu.Unlock()
			set("tapo/lens_mask", "true", "false")
			f.mu.Lock()
			state, _ := json.Marshal(f.state)
			for _, want := range []string{`"detection":{"enabled":"on","sensitivity":"60"}`, `{"digital_sensitivity":"20","enabled":"on","sensitivity":"low"}`, `"lens_mask_info":{"enabled":"on"}`, `"speaker":{"volume":30}`} {
				if !strings.Contains(string(state), want) {
					t.Errorf("no %s in %s", want, state)
				}
			}
			if want := []string{`{"chn1_msg_alarm_info":{"alarm_mode":["sound"],"alarm_type":"1","enabled":"on","light_type":"1"}}`, `{"manual_msg_alarm":{"action":"start"}}`}; !slices.Equal(f.done, want) || f.lamp != 1 {
				t.Errorf("%v, lamp %d", f.done, f.lamp)
			}
			f.mu.Unlock()

			set("tapo/forget", "forget", "")
			if body := options(""); !strings.Contains(body, `"vendor/tapo"`) {
				t.Errorf("not forgotten: %s", body)
			}
		})
	}
}

func TestTapoTakesTheCameraAccount(t *testing.T) {
	f := newFakeTapo(t, "digest")
	c := newFirmwareCamera(t, "tp-link")
	f.user, f.password = c.camera().Username, c.camera().Password
	b := newFirmwareBench(t, c)
	if status, body := b.p.api("GET", "/api/cameras/cam/options", b.tokens[admin], nil); !strings.Contains(body, "tapo/people_detection") || strings.Contains(body, "tapo/forget") {
		t.Errorf("%d %s", status, body)
	}
}
