package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// The home's network controller counts what every device sends and receives, cameras without SNMP included. It is asked
// with an account that may only look, and is never told to change anything. A camera is found in its list by MAC.

const (
	routerEvery = 30 * time.Second
	routerPause = 15 * time.Minute // after a refused sign-in, because trying on could lock the account
	weakSignal  = -75              // dBm
)

// routerSettings are kept encrypted. Another brand becomes another Kind.
type routerSettings struct {
	Kind     string // unifi
	Address  string // host, or host:port
	Key      string // an API key, or else the two below
	Username string
	Password string
	Pin      string // SHA-256 of the certificate it had when it was saved: home consoles sign their own
}

type routerView struct {
	Kind     string `json:"kind"`
	Address  string `json:"address"`
	Username string `json:"username"` // empty with an API key
	Checked  int64  `json:"checked"`
	Seen     int    `json:"seen"` // how many of the cameras it knows
	Error    string `json:"error"`
}

// netClient is a device as the controller sees it.
type netClient struct {
	ip                       string
	at                       int64 // when the controller last counted, by its own clock
	sentBytes, receivedBytes int64 // since the device joined
	sent, received           *int64
	signal                   *int64 // dBm; nil by cable
}

// routerState is guarded by the monitor's lock.
type routerState struct {
	unifi   *unifi
	clients map[string]netClient // by MAC
	checked time.Time
	failed  string
	retry   time.Time
}

var (
	errRouterKey     = errors.New("the controller refuses the API key")
	errRouterLogin   = errors.New("the controller refuses the account")
	errRouterMFA     = errors.New("the controller asks for a second factor")
	errRouterBusy    = errors.New("the controller refuses more sign-ins for now")
	errRouterCert    = errors.New("the controller shows another certificate")
	errRouterPublic  = errors.New("the controller is not on a home network")
	errRouterUnknown = errors.New("this is no UniFi console, or it runs without the Network app")
)

// unifi talks to a UniFi console, such as a UCG Ultra.
type unifi struct {
	set      routerSettings
	http     *http.Client
	signedIn bool
	pin      string // of the certificate just seen
}

func newUniFi(set routerSettings) *unifi {
	u := &unifi{set: set}
	jar, _ := cookiejar.New(nil)
	host := (&url.URL{Host: set.Address}).Hostname()
	u.http = &http.Client{Jar: jar, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext: (&net.Dialer{Timeout: 5 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
				if ip, err := netip.ParseAddrPort(address); err != nil || !ip.Addr().Unmap().IsPrivate() && !ip.Addr().Unmap().IsLoopback() {
					return errRouterPublic
				}
				return nil
			}}).DialContext,
			IdleConnTimeout: 90 * time.Second,
			// Checked below instead: the same certificate as when it was saved, or one that is valid for this name.
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
				sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
				u.pin = hex.EncodeToString(sum[:])
				if u.set.Pin == "" || u.set.Pin == u.pin {
					return nil
				}
				between := x509.NewCertPool()
				for _, c := range cs.PeerCertificates[1:] {
					between.AddCert(c)
				}
				if _, err := cs.PeerCertificates[0].Verify(x509.VerifyOptions{DNSName: host, Intermediates: between}); err != nil {
					return errRouterCert
				}
				return nil
			}},
		}}
	return u
}

func (u *unifi) ask(ctx context.Context, method, path string, body, out any) (int, error) {
	raw := []byte(nil)
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://"+u.set.Address+path, bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if u.set.Key != "" {
		req.Header.Set("X-API-KEY", u.set.Key)
	}
	res, err := u.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return res.StatusCode, nil
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(out); err != nil {
		return 0, errRouterUnknown
	}
	return res.StatusCode, nil
}

func (u *unifi) signIn(ctx context.Context) error {
	status, err := u.ask(ctx, "POST", "/api/auth/login", map[string]any{"username": u.set.Username, "password": u.set.Password}, &struct{}{})
	switch {
	case err != nil:
		return err
	case status == http.StatusOK:
		u.signedIn = true
		return nil
	case status == 499: // UniFi's own number
		return errRouterMFA
	case status == http.StatusTooManyRequests:
		return errRouterBusy
	case status == http.StatusBadRequest, status == http.StatusUnauthorized, status == http.StatusForbidden:
		return errRouterLogin
	}
	return errRouterUnknown
}

// clients lists the devices now on the network.
func (u *unifi) clients(ctx context.Context) (map[string]netClient, error) {
	var got struct {
		Data []struct {
			MAC           string `json:"mac"`
			IP            string `json:"ip"`
			Wired         bool   `json:"is_wired"`
			Signal        *int64 `json:"signal"`
			LastSeen      int64  `json:"last_seen"`
			Received      int64  `json:"tx_bytes"` // the network's view: it transmits what the device receives
			Sent          int64  `json:"rx_bytes"`
			WiredReceived int64  `json:"wired-tx_bytes"`
			WiredSent     int64  `json:"wired-rx_bytes"`
		} `json:"data"`
	}
	for again := false; ; again = true {
		if u.set.Key == "" && !u.signedIn {
			if err := u.signIn(ctx); err != nil {
				return nil, err
			}
		}
		// A single-home console always calls its site "default". shortcut: one site, let the admin pick when a console has several.
		status, err := u.ask(ctx, "GET", "/proxy/network/api/s/default/stat/sta", nil, &got)
		if err != nil {
			return nil, err
		}
		if status == http.StatusOK {
			break
		}
		switch refused := status == http.StatusUnauthorized || status == http.StatusForbidden; {
		case refused && u.set.Key != "":
			return nil, errRouterKey
		case refused && again:
			return nil, errRouterLogin
		case refused: // the session ran out
			u.signedIn = false
		case status == http.StatusTooManyRequests:
			return nil, errRouterBusy
		default:
			return nil, errRouterUnknown
		}
	}
	list := map[string]netClient{}
	for _, d := range got.Data {
		c := netClient{ip: d.IP, at: d.LastSeen, sentBytes: d.Sent, receivedBytes: d.Received}
		if d.Wired {
			c.sentBytes, c.receivedBytes = max(d.WiredSent, d.Sent), max(d.WiredReceived, d.Received)
		} else if d.Signal != nil && *d.Signal < 0 {
			c.signal = d.Signal
		}
		list[strings.ToLower(d.MAC)] = c
	}
	return list, nil
}

// since works out the rates. The controller counts less often than it is asked, so its own clock says how much time passed.
func (c netClient) since(old netClient) netClient {
	if c.at == old.at {
		old.ip, old.signal = c.ip, c.signal
		return old
	}
	if took := time.Duration(c.at-old.at) * time.Second; c.sentBytes >= old.sentBytes && c.receivedBytes >= old.receivedBytes {
		c.sent, c.received = rate(c.sentBytes-old.sentBytes, took), rate(c.receivedBytes-old.receivedBytes, took)
	}
	return c
}

func (a *app) watchRouter(ctx context.Context) {
	for {
		if err := a.readRouter(ctx, time.Now()); err != nil {
			slog.Error("router settings", "err", err)
		}
		if !sleep(ctx, routerEvery) {
			return
		}
	}
}

// readRouter asks the controller once, if there is one.
func (a *app) readRouter(ctx context.Context, now time.Time) error {
	set, err := a.store.router()
	a.monitor.mu.Lock()
	r := a.monitor.router
	if errors.Is(err, errNotFound) {
		a.monitor.router = routerState{}
		err = nil
	}
	a.monitor.mu.Unlock()
	if err != nil || set.Kind == "" || now.Before(r.retry) {
		return err
	}
	u := r.unifi
	if u == nil || u.set != set {
		u, r = newUniFi(set), routerState{}
	}
	got, err := u.clients(ctx)
	if ctx.Err() != nil {
		return nil
	}
	next := routerState{unifi: u, clients: got, checked: now}
	if err != nil {
		if next.failed = routerProblem(err); r.failed == "" {
			slog.Info("the router's controller does not answer", "err", err)
		}
		if errors.Is(err, errRouterLogin) || errors.Is(err, errRouterKey) || errors.Is(err, errRouterMFA) || errors.Is(err, errRouterBusy) {
			next.retry = now.Add(routerPause)
		}
	}
	for mac, c := range got {
		if old, ok := r.clients[mac]; ok {
			got[mac] = c.since(old)
		}
	}
	if current, err := a.store.router(); err != nil || current != set {
		return nil // changed meanwhile; the next round reads the new one
	}
	a.monitor.mu.Lock()
	a.monitor.router = next
	a.monitor.mu.Unlock()
	return nil
}

// onNetwork is what the controller says about a camera.
func (m *monitor) onNetwork(c camera) (netClient, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.router.clients[c.MAC]
	return d, ok && c.MAC != ""
}

// macAt helps where the server and the camera are on different networks, so that the server never sees its card itself.
func (m *monitor) macAt(host string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	found := ""
	for mac, d := range m.router.clients {
		if d.ip == host {
			if found != "" {
				return "" // two claim it
			}
			found = mac
		}
	}
	return found
}

func routerProblem(err error) string {
	switch {
	case errors.Is(err, errRouterKey):
		return "UniFi không cho API key này đọc lưu lượng. Hãy tạo lại key, hoặc dùng tài khoản chỉ xem."
	case errors.Is(err, errRouterLogin):
		return "UniFi từ chối tài khoản này. Hãy kiểm tra tên và mật khẩu."
	case errors.Is(err, errRouterMFA):
		return "Tài khoản này cần xác thực hai lớp. Hãy tạo trong UniFi một tài khoản cục bộ, chỉ xem."
	case errors.Is(err, errRouterBusy):
		return "UniFi đang tạm chặn đăng nhập vì có quá nhiều lần thử. Máy chủ sẽ thử lại sau 15 phút."
	case errors.Is(err, errRouterCert):
		return "Chứng chỉ của UniFi đã đổi, nên máy chủ ngừng gửi mật khẩu tới đó. Nếu bạn vừa thay chứng chỉ hoặc cài lại UniFi, hãy lưu lại kết nối này."
	case errors.Is(err, errRouterPublic):
		return "Chỉ kết nối tới UniFi bằng địa chỉ trong mạng nhà, như 192.168.0.1."
	case errors.Is(err, errRouterUnknown):
		return "Địa chỉ này không trả lời như UniFi. Hãy nhập địa chỉ bạn dùng để mở trang UniFi trong mạng nhà."
	}
	return "Chưa kết nối được tới UniFi. Hãy kiểm tra địa chỉ và mạng của máy chủ."
}

func (s *store) router() (set routerSettings, err error) {
	var sealed []byte
	err = s.db.QueryRow(`SELECT settings_enc FROM router`).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return set, errNotFound
	}
	if err != nil {
		return set, err
	}
	return set, s.unseal(sealed, &set)
}

// routerView is nil while no controller is set up.
func (a *app) routerView(w http.ResponseWriter) (*routerView, error) {
	set, err := a.store.router()
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	list, err := a.store.cameras()
	if err != nil {
		return nil, err
	}
	v := &routerView{Kind: set.Kind, Address: set.Address, Username: set.Username}
	for _, c := range list {
		if _, ok := a.monitor.onNetwork(c); ok {
			v.Seen++
		}
	}
	a.monitor.mu.Lock()
	defer a.monitor.mu.Unlock()
	if r := a.monitor.router; !r.checked.IsZero() {
		v.Checked, v.Error = r.checked.Unix(), said(w, r.failed)
	}
	return v, nil
}

func (a *app) getRouter(w http.ResponseWriter, _ *request) error {
	v, err := a.routerView(w)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"router": v})
	return nil
}

// putRouter saves the connection only if the controller lists its devices. Empty secrets keep the ones saved before,
// but only for the same address, so that they are never sent to another device.
func (a *app) putRouter(w http.ResponseWriter, r *request) error {
	var in struct{ Kind, Address, Key, Username, Password string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if in.Kind != "unifi" {
		return errInvalidValue
	}
	text := strings.TrimSpace(in.Address)
	if !strings.Contains(text, "://") {
		text = "https://" + text
	}
	at, err := url.Parse(text)
	if err != nil || at.Hostname() == "" || at.Scheme != "https" || at.User != nil {
		return badRequest(routerProblem(errRouterUnknown))
	}
	set := routerSettings{Kind: in.Kind, Address: strings.ToLower(at.Host), Key: strings.TrimSpace(in.Key), Username: strings.TrimSpace(in.Username), Password: in.Password}
	old, err := a.store.router()
	if err != nil && !errors.Is(err, errNotFound) {
		return err
	}
	if set.Address == old.Address && set.Username == old.Username {
		set.Password = firstNonEmpty(set.Password, old.Password)
		if set.Username == "" {
			set.Key = firstNonEmpty(set.Key, old.Key)
		}
	}
	if set.Username != "" {
		set.Key = ""
	}
	if set.Key == "" && (set.Username == "" || set.Password == "") {
		return badRequest("Hãy nhập API key, hoặc tên và mật khẩu của tài khoản chỉ xem.")
	}
	u := newUniFi(set)
	got, err := u.clients(r.Context())
	if err != nil {
		slog.Info("the router's controller does not answer", "err", err)
		if errors.Is(err, errRouterKey) || errors.Is(err, errRouterLogin) || errors.Is(err, errRouterMFA) {
			return apiError{http.StatusBadRequest, "account", routerProblem(err)} // the page points at the password, not at the address
		}
		return badRequest(routerProblem(err))
	}
	set.Pin = u.pin
	u.set = set
	plain, err := json.Marshal(set)
	if err != nil {
		return err
	}
	if _, err := a.store.db.Exec(`INSERT INTO router (id, settings_enc) VALUES (1, $1) ON CONFLICT (id) DO UPDATE SET settings_enc = excluded.settings_enc`, a.store.seal(plain)); err != nil {
		return err
	}
	a.monitor.mu.Lock()
	a.monitor.router = routerState{unifi: u, clients: got, checked: time.Now()}
	a.monitor.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// checkRouter asks the controller again now, with what is saved: a changed certificate is still refused.
func (a *app) checkRouter(w http.ResponseWriter, r *request) error {
	a.monitor.mu.Lock()
	if a.monitor.router.failed != routerProblem(errRouterBusy) { // asking more would only prolong that block
		a.monitor.router.retry = time.Time{}
	}
	a.monitor.mu.Unlock()
	if err := a.readRouter(r.Context(), time.Now()); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) removeRouter(w http.ResponseWriter, _ *request) error {
	if _, err := a.store.db.Exec(`DELETE FROM router`); err != nil {
		return err
	}
	a.monitor.mu.Lock()
	a.monitor.router = routerState{}
	a.monitor.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
	return nil
}
