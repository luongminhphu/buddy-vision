package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/luongminhphu/buddy-vision/server/spoke"
)

var deviceToken = regexp.MustCompile(`^[0-9a-f]{64,200}$`)

// pusher sends alerts to browsers and iPhones. A nil pusher sends nothing.
type pusher struct {
	web   *webPusher
	apple *applePusher // nil when Apple push is not set up
}

// applePusher reaches the iPhone app through Apple's push service.
type applePusher struct {
	signer      jose.Signer
	team, topic string
	hosts       map[bool]string // by "sandbox"
	client      *http.Client

	mu     sync.Mutex
	token  string
	issued time.Time
}

func applePusherFromEnv() (*applePusher, error) {
	encoded := os.Getenv("BV_APNS_KEY")
	if encoded == "" {
		return nil, nil
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errors.New("BV_APNS_KEY must be the .p8 file in base64: base64 -w0 AuthKey_XXXX.p8")
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("BV_APNS_KEY is not a .p8 key")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("BV_APNS_KEY: %w", err)
	}
	id, team := os.Getenv("BV_APNS_KEY_ID"), os.Getenv("BV_APNS_TEAM_ID")
	if id == "" || team == "" {
		return nil, errors.New("BV_APNS_KEY also needs BV_APNS_KEY_ID and BV_APNS_TEAM_ID")
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: key, KeyID: id}}, nil)
	if err != nil {
		return nil, fmt.Errorf("BV_APNS_KEY: %w", err)
	}
	return &applePusher{signer: signer, team: team, topic: firstNonEmpty(os.Getenv("BV_APNS_TOPIC"), "io.github.luongminhphu.buddyvision"),
		hosts:  map[bool]string{false: "https://api.push.apple.com", true: "https://api.sandbox.push.apple.com"},
		client: &http.Client{Timeout: 20 * time.Second}}, nil
}

// bearer reuses a token for 40 minutes: Apple refuses ones older than an hour or renewed too often.
func (p *applePusher) bearer() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Since(p.issued) < 40*time.Minute {
		return p.token, nil
	}
	claims, err := json.Marshal(map[string]any{"iss": p.team, "iat": time.Now().Unix()})
	if err != nil {
		return "", err
	}
	signed, err := p.signer.Sign(claims)
	if err != nil {
		return "", err
	}
	token, err := signed.CompactSerialize()
	if err != nil {
		return "", err
	}
	p.token, p.issued = token, time.Now()
	return token, nil
}

// send reaches every signed-in phone and browser except those of one person, without holding the caller up.
func (p *pusher) send(st *store, except int64, write func(scope) message) {
	if p == nil {
		return
	}
	go func() {
		defer spoke.Caught()
		list, err := st.devices(except)
		if err != nil {
			slog.Error("push devices", "err", err)
			return
		}
		for _, d := range list {
			sees, err := st.scopeOf(d.user)
			if err != nil {
				slog.Error("push scope", "err", err)
				continue
			}
			m := write(sees)
			if m.title == "" {
				continue
			}
			gone, err := p.deliver(d, m.in(d.user.Language))
			if gone {
				err = st.removeDevice(d.token)
			}
			if err != nil {
				slog.Warn("push not delivered", "err", err)
			}
		}
	}()
}

// message is one piece of news. An empty title means that it isn't for this person.
type message struct {
	title, body, camera, from string // camera: opened by a tap; from: where someone came from, for a route
	alert                     int64  // somebody still has to take care of this one, which the iPhone offers on the notification
	link                      string // opened by a tap, an address on this server
	flow                      int64  // the flow that sent it, for somebody who may leave it out today
}

func (m message) in(language string) message {
	m.title, m.body = inLanguage(language, m.title), inLanguage(language, m.body)
	return m
}

// data is what a tap needs, without empty fields.
func (m message) data(fields map[string]any) map[string]any {
	if m.camera != "" {
		fields["camera"] = m.camera
	}
	if m.from != "" {
		fields["from"] = m.from
	}
	if m.link != "" {
		fields["link"] = m.link
	}
	if m.alert != 0 {
		fields["alert"] = m.alert
	}
	if m.flow != 0 {
		fields["flow"] = m.flow
	}
	return fields
}

type device struct {
	token   string // the browser's push address, or Apple's push token
	keys    string // to encrypt for a browser
	sandbox bool
	user    user
}

// about is for news that concerns these cameras and is the same for everyone who may see them.
func about(title, body string, cameraIDs ...string) func(scope) message {
	return func(s scope) message {
		if !s.sees(slices.DeleteFunc(slices.Clone(cameraIDs), func(id string) bool { return id == "" })...) {
			return message{}
		}
		return message{title: title, body: body, camera: cameraIDs[0]}
	}
}

func (p *pusher) deliver(d device, m message) (gone bool, err error) {
	if d.keys != "" {
		return p.web.deliver(d, m)
	}
	if p.apple == nil {
		return false, nil
	}
	return p.apple.deliver(d, m)
}

func (p *applePusher) deliver(d device, m message) (gone bool, err error) {
	token, err := p.bearer()
	if err != nil {
		return false, err
	}
	aps := map[string]any{"alert": map[string]string{"title": m.title, "body": m.body}, "sound": "default", "interruption-level": "time-sensitive"}
	if m.alert != 0 {
		aps["category"] = "alert"
	} else if m.flow != 0 {
		aps["category"] = "flow" // the app shows the button that skips today
	}
	payload, err := json.Marshal(m.data(map[string]any{"aps": aps}))
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", p.hosts[d.sandbox]+"/3/device/"+d.token, bytes.NewReader(payload))
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "bearer "+token)
	req.Header.Set("Apns-Topic", p.topic)
	req.Header.Set("Apns-Push-Type", "alert")
	resp, err := p.client.Do(req)
	if err != nil {
		return false, errors.New("push service unreachable") // the full error holds the device token
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return false, nil
	}
	var reply struct{ Reason string }
	json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&reply)
	return resp.StatusCode == http.StatusGone || reply.Reason == "BadDeviceToken", fmt.Errorf("push service answered %d %s", resp.StatusCode, reply.Reason)
}
