package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// Home connections get a new public address now and then. When an admin turns this on, the domain's A record at
// Cloudflare follows it. Only that one record is ever changed, and only from one public address to another.

// Tests replace these two.
var (
	cloudflareAPI = "https://api.cloudflare.com/client/v4"
	// They are asked together, and two must agree: one that is wrong or hijacked can't move the domain.
	addressServices = []string{"https://cloudflare.com/cdn-cgi/trace", "https://api.ipify.org", "https://checkip.amazonaws.com"}
)

// onlyIPv4 because an A record holds nothing else.
var onlyIPv4 = func() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp4", addr)
	}
	return &http.Client{Transport: t, Timeout: 15 * time.Second}
}()

// notPublic are the ranges that IsPrivate and IsGlobalUnicast let through. 100.64.0.0/10 is shared by providers and Tailscale.
var notPublic = []netip.Prefix{netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4")}

func isPublic(ip netip.Addr) bool {
	for _, p := range notPublic {
		if p.Contains(ip) {
			return false
		}
	}
	return ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate()
}

// homeAddress is what admins see, and what the domain should point to.
type homeAddress struct {
	mu        sync.Mutex // one check at a time
	seen      sync.Mutex // guards the fields below
	ip        string
	checkedAt time.Time
	err       error
}

func addressRefusal(message string) error {
	return apiError{http.StatusUnprocessableEntity, "address", message}
}

// publicAddress returns the address that at least two services see this home coming from.
func publicAddress(ctx context.Context) (netip.Addr, error) {
	answers := make(chan netip.Addr, len(addressServices))
	for _, service := range addressServices {
		go func() { answers <- askAddress(ctx, service) }()
	}
	votes := map[netip.Addr]int{}
	for range addressServices {
		if ip := <-answers; isPublic(ip) {
			if votes[ip]++; votes[ip] == 2 {
				return ip, nil
			}
		}
	}
	return netip.Addr{}, addressRefusal("Chưa xác định chắc IP public của nhà bạn, nên tên miền được giữ nguyên.")
}

func askAddress(ctx context.Context, service string) (ip netip.Addr) {
	req, err := http.NewRequestWithContext(ctx, "GET", service, nil)
	if err != nil {
		return
	}
	res, err := onlyIPv4.Do(req)
	if errors.Is(err, context.Canceled) {
		return // two others agreed already
	}
	if err != nil {
		slog.Info("public address not told", "service", service, "err", err)
		return
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	if res.StatusCode != http.StatusOK {
		return
	}
	text := string(raw)
	if _, after, ok := strings.Cut(text, "\nip="); ok { // Cloudflare answers with a list
		text, _, _ = strings.Cut(after, "\n")
	}
	ip, _ = netip.ParseAddr(strings.TrimSpace(text))
	return
}

type dnsRecord struct {
	ID      string `json:"id,omitempty"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
}

func cloudflare(ctx context.Context, token, method, path string, body, out any) error {
	raw := []byte(nil)
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, cloudflareAPI+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := onlyIPv4.Do(req)
	if err != nil {
		slog.Warn("Cloudflare not reached", "err", err)
		return addressRefusal("Chưa kết nối được tới Cloudflare. Máy chủ sẽ tự thử lại.")
	}
	defer res.Body.Close()
	var answer struct {
		Success bool
		Errors  []struct {
			Code    int
			Message string
		}
		Result json.RawMessage
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&answer); err != nil || !answer.Success {
		slog.Warn("Cloudflare refused", "status", res.StatusCode, "path", path, "errors", answer.Errors, "err", err)
		if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusBadRequest {
			return addressRefusal("Cloudflare từ chối token. Token cần quyền Zone:Read và DNS:Edit cho tên miền này.")
		}
		return addressRefusal("Cloudflare đang bận. Máy chủ sẽ tự thử lại.")
	}
	return json.Unmarshal(answer.Result, out)
}

// domainZone finds the zone that a domain is in.
func domainZone(ctx context.Context, token, domain string) (zone string, err error) {
	for name := domain; strings.Contains(name, "."); _, name, _ = strings.Cut(name, ".") {
		var zones []struct{ ID, Name string }
		if err = cloudflare(ctx, token, "GET", "/zones?name="+url.QueryEscape(name), nil, &zones); err != nil {
			return "", err
		}
		for _, z := range zones {
			if strings.EqualFold(z.Name, name) {
				zone = z.ID
			}
		}
		if zone != "" {
			return zone, nil
		}
	}
	return "", addressRefusal("Token Cloudflare không thấy tên miền này. Token cần quyền Zone:Read và DNS:Edit cho tên miền này.")
}

// domainRecord finds the one A record of the app's domain and the zone it is in.
func domainRecord(ctx context.Context, token, domain string) (zone string, found dnsRecord, err error) {
	if zone, err = domainZone(ctx, token, domain); err != nil {
		return "", found, err
	}
	var records []dnsRecord
	if err = cloudflare(ctx, token, "GET", "/zones/"+zone+"/dns_records?type=A&name.exact="+url.QueryEscape(domain), nil, &records); err != nil {
		return "", found, err
	}
	n := 0
	for _, r := range records {
		if r.Type == "A" && strings.EqualFold(r.Name, domain) {
			found, n = r, n+1
		}
	}
	if n != 1 {
		return "", found, addressRefusal("Tên miền cần có đúng một bản ghi A trên Cloudflare. Hãy kiểm tra lại, tên miền được giữ nguyên.")
	}
	return zone, found, nil
}

// followAddress compares the domain with the home's public address and corrects the domain. It says if it did.
func (a *app) followAddress(ctx context.Context, token string) (moved bool, err error) {
	a.address.mu.Lock()
	defer a.address.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	ip, err := publicAddress(ctx)
	if err == nil {
		moved, err = pointDomain(ctx, token, a.domain(), ip)
	}
	a.address.seen.Lock()
	if ip.IsValid() {
		a.address.ip = ip.String()
	}
	a.address.checkedAt, a.address.err = time.Now(), err
	a.address.seen.Unlock()
	if moved {
		if _, dbErr := a.store.db.Exec(`UPDATE address SET changed_at = $1`, time.Now().Unix()); dbErr != nil {
			slog.Error("address change not noted", "err", dbErr)
		}
	}
	return moved, err
}

func pointDomain(ctx context.Context, token, domain string, ip netip.Addr) (bool, error) {
	zone, record, err := domainRecord(ctx, token, domain)
	if err != nil {
		return false, err
	}
	old, err := netip.ParseAddr(record.Content)
	if err != nil || !isPublic(old) {
		return false, addressRefusal("Tên miền đang trỏ tới một địa chỉ trong nhà hoặc Tailscale, nên được giữ nguyên.")
	}
	if old == ip {
		return false, nil
	}
	var now dnsRecord
	// What is not sent, such as "DNS only", stays as it is.
	if err := cloudflare(ctx, token, "PATCH", "/zones/"+zone+"/dns_records/"+record.ID, dnsRecord{Name: record.Name, Type: "A", Content: ip.String(), TTL: record.TTL}, &now); err != nil {
		return false, err
	}
	if now.Content != ip.String() {
		return false, addressRefusal("Cloudflare đang bận. Máy chủ sẽ tự thử lại.")
	}
	slog.Info("domain follows the new public address", "domain", domain, "from", old, "to", ip)
	return true, nil
}

// domain is the app's own.
func (a *app) domain() string {
	u, _ := url.Parse(a.public)
	if own := os.Getenv("BV_DOMAIN"); own != "" || u == nil {
		return own
	}
	return u.Hostname()
}

// cloudflareToken is the one entered in the app, or else the environment's. source tells which: app, server or "".
func (a *app) cloudflareToken() (token, source string, err error) {
	var sealed []byte
	if err := a.store.db.QueryRow(`SELECT token_enc FROM address`).Scan(&sealed); err != nil {
		return "", "", err
	}
	if sealed != nil {
		plain, err := a.store.open(sealed)
		return string(plain), "app", err
	}
	if token = os.Getenv("CLOUDFLARE_API_TOKEN"); token != "" {
		source = "server"
	}
	return token, source, nil
}

// watchAddress checks every 5 minutes, which is how long others may remember the old address anyway.
func (a *app) watchAddress(ctx context.Context) {
	for {
		on, _, err := a.store.address()
		token, _, tokenErr := a.cloudflareToken()
		if err := errors.Join(err, tokenErr); err != nil {
			slog.Error("address setting", "err", err)
		} else if on && token != "" {
			if _, err := a.followAddress(ctx, token); err != nil {
				slog.Warn("domain not checked", "err", err)
			}
		}
		if !sleep(ctx, 5*time.Minute) {
			return
		}
	}
}

func (a *app) getAddress(w http.ResponseWriter, r *request) error {
	on, changed, err := a.store.address()
	if err != nil {
		return err
	}
	token, source, err := a.cloudflareToken()
	if err != nil {
		return err
	}
	a.address.seen.Lock()
	defer a.address.seen.Unlock()
	// token says where it was entered, never what it is.
	out := map[string]any{"possible": token != "", "token": source, "spare": os.Getenv("CLOUDFLARE_API_TOKEN") != "", "on": on, "domain": a.domain(), "ip": a.address.ip, "checkedAt": 0, "changedAt": changed, "error": ""}
	if !a.address.checkedAt.IsZero() {
		out["checkedAt"] = a.address.checkedAt.Unix()
	}
	if refused := (apiError{}); errors.As(a.address.err, &refused) {
		out["error"] = said(w, refused.message)
	} else if a.address.err != nil {
		out["error"] = said(w, "Cloudflare đang bận. Máy chủ sẽ tự thử lại.")
	}
	a.pair.mu.Lock()
	forSecond := a.pair.told.HTTPS
	a.pair.mu.Unlock()
	if httpsAddress() != "" || forSecond {
		a.https.mu.Lock()
		until := int64(0)
		if a.https.have != nil {
			until = a.https.have.Leaf.NotAfter.Unix()
		}
		a.https.mu.Unlock()
		out["https"] = map[string]any{"until": until, "error": said(w, a.https.said())}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// putAddress turns it on only when a first check succeeds, so a wrong token or a private address shows at once.
func (a *app) putAddress(w http.ResponseWriter, r *request) error {
	var in struct {
		On    bool
		Token string // "" keeps the one there is
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if in.On {
		token, _, err := a.cloudflareToken()
		if err != nil {
			return err
		}
		fresh := strings.TrimSpace(in.Token)
		if token = firstNonEmpty(fresh, token); token == "" {
			return addressRefusal("Chưa có token Cloudflare. Hãy nhập trong Cài đặt, mục Tên miền.")
		}
		if _, err := a.followAddress(r.Context(), token); err != nil {
			return err
		}
		if fresh != "" {
			if _, err := a.store.db.Exec(`UPDATE address SET token_enc = $1`, a.store.seal([]byte(fresh))); err != nil {
				return err
			}
			a.https.retry()
		}
	}
	if err := a.store.setAddress(in.On); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// removeAddressToken goes back to the environment's token, or stops following.
func (a *app) removeAddressToken(w http.ResponseWriter, r *request) error {
	if _, err := a.store.db.Exec(`UPDATE address SET token_enc = NULL, is_on = is_on AND $1`, os.Getenv("CLOUDFLARE_API_TOKEN") != ""); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *store) address() (on bool, changed int64, err error) {
	err = s.db.QueryRow(`SELECT is_on, changed_at FROM address`).Scan(&on, &changed)
	return
}

func (s *store) setAddress(on bool) error {
	_, err := s.db.Exec(`UPDATE address SET is_on = $1`, on)
	return err
}
