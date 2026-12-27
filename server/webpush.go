package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"
)

// webPusher sends alerts to browsers (RFC 8030, 8188, 8291 and 8292). It needs no account with
// anyone: the browser names its own push service, and this key shows who is sending.
type webPusher struct {
	key     *ecdsa.PrivateKey
	public  string // the same key as browsers want it
	contact string
	client  *http.Client
}

// newWebPusher derives the key from the server's secret, so it stays the same without being stored.
func newWebPusher(secret []byte, contact string) (*webPusher, error) {
	raw, err := hkdf.Key(sha256.New, secret, nil, "buddy-vision web push", 32)
	if err != nil {
		return nil, err
	}
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	if err != nil {
		return nil, err
	}
	public, err := key.PublicKey.Bytes()
	if err != nil {
		return nil, err
	}
	return &webPusher{key: key, public: base64.RawURLEncoding.EncodeToString(public), contact: contact,
		client: &http.Client{Timeout: 20 * time.Second}}, nil
}

// pushService accepts only the push services of real browsers: the address comes from a member,
// who could otherwise make the server call anything in the home network.
func pushService(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || len(endpoint) > 2000 || u.Scheme != "https" || u.Port() != "" || u.User != nil {
		return false
	}
	return u.Host == "fcm.googleapis.com" || strings.HasSuffix(u.Host, ".push.apple.com") ||
		strings.HasSuffix(u.Host, ".push.services.mozilla.com") || strings.HasSuffix(u.Host, ".notify.windows.com")
}

// seal encrypts for one browser. keys are its public key and its secret, joined with a dot.
func seal(keys string, text, salt []byte, mine *ecdh.PrivateKey) ([]byte, error) {
	theirs, secret, _ := strings.Cut(keys, ".")
	raw, err := base64.RawURLEncoding.DecodeString(theirs)
	if err != nil {
		return nil, err
	}
	auth, err := base64.RawURLEncoding.DecodeString(secret)
	if err != nil || len(auth) != 16 {
		return nil, errors.New("bad push secret")
	}
	browser, err := ecdh.P256().NewPublicKey(raw)
	if err != nil {
		return nil, err
	}
	shared, err := mine.ECDH(browser)
	if err != nil {
		return nil, err
	}
	public := mine.PublicKey().Bytes()
	ikm, err := hkdf.Key(sha256.New, shared, auth, "WebPush: info\x00"+string(raw)+string(public), 32)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	head := append(bytes.Clone(salt), 0, 0, 16, 0, byte(len(public))) // one record of up to 4096 bytes
	head = append(head, public...)
	return gcm.Seal(head, nonce, append(bytes.Clone(text), 2), nil), nil
}

func (p *webPusher) deliver(d device, m message) (gone bool, err error) {
	fields := map[string]any{"title": m.title, "body": m.body}
	if m.flow != 0 {
		fields["skip"] = inLanguage(d.user.Language, "Bỏ qua hôm nay") // the words on the button
	}
	text, err := json.Marshal(m.data(fields))
	if err != nil {
		return false, err
	}
	mine, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return false, err
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	sealed, err := seal(d.keys, text, salt, mine)
	if err != nil {
		return true, err
	}
	to, err := url.Parse(d.token)
	if err != nil {
		return true, errors.New("bad push address")
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: p.key}, nil)
	if err != nil {
		return false, err
	}
	claims, err := json.Marshal(map[string]any{"aud": "https://" + to.Host, "exp": time.Now().Add(12 * time.Hour).Unix(), "sub": p.contact})
	if err != nil {
		return false, err
	}
	signed, err := signer.Sign(claims)
	if err != nil {
		return false, err
	}
	token, err := signed.CompactSerialize()
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", d.token, bytes.NewReader(sealed))
	if err != nil {
		return false, errors.New("bad push address")
	}
	req.Header.Set("Authorization", "vapid t="+token+", k="+p.public)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", "3600") // an older alert is no longer news
	req.Header.Set("Urgency", "high")
	resp, err := p.client.Do(req)
	if err != nil {
		return false, errors.New("push service unreachable") // the full error holds the address, which works as a password
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 == 2 {
		return false, nil
	}
	return resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusNotFound, fmt.Errorf("push service answered %d", resp.StatusCode)
}

// addBrowser turns on notifications in one browser. "try" sends one at once, so that a server
// without Internet is noticed now and not on the day of the first alert.
func (a *app) addBrowser(w http.ResponseWriter, r *request) error {
	var in struct {
		Endpoint string
		Keys     struct{ P256dh, Auth string }
		Try      bool
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	d := device{token: in.Endpoint, keys: in.Keys.P256dh + "." + in.Keys.Auth}
	mine, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if _, err := seal(d.keys, nil, make([]byte, 16), mine); err != nil || !pushService(d.token) {
		return badRequest("Trình duyệt này chưa hỗ trợ thông báo. Hãy thử Chrome, Edge, Firefox hoặc Safari.")
	}
	if in.Try {
		if _, err := a.push.web.deliver(d, message{title: said(w, "Đã bật thông báo"), body: said(w, "Buddy Vision sẽ báo trên thiết bị này.")}); err != nil {
			return apiError{http.StatusBadGateway, "push", "Máy chủ chưa gửi được thông báo. Hãy kiểm tra máy chủ có Internet."}
		}
	}
	if err := a.store.addDevice(d, r.session); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) removeBrowser(w http.ResponseWriter, r *request) error {
	if err := a.store.removeDevices(r.session); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
