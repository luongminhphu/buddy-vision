package main

import (
	"cmp"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"
)

// On Buddy OS there is no Caddy in front: the app speaks HTTPS itself, with a certificate that it gets from Let's Encrypt and
// renews. It shows that the domain is ours with a DNS record at Cloudflare when it has a token for that, which works at any port
// and without a way in from outside, or else at port 443. The certificate is in the database, so that the second hub has it too.

// Tests replace these.
var (
	acmeDirectory = cmp.Or(os.Getenv("BV_ACME_URL"), acme.LetsEncryptURL)
	acmeWeb       = http.DefaultClient
	dnsSettles    = 20 * time.Second // until all of Cloudflare's name servers have a new record
)

var errNoDomain = errors.New("a certificate needs the name of a domain")

var errNoToken = errors.New("without a token at Cloudflare the second hub gets its certificate only when it leads")

type httpsDoor struct {
	mu    sync.Mutex
	have  *tls.Certificate // nil: none that fits
	spare *tls.Certificate // made here, for the time before: a browser warns, but the machine can be reached
	proof *tls.Certificate // shown to the authority only
	err   error
	now   chan struct{} // somebody wants it tried again at once
}

// httpsAddress is where to answer HTTPS. "": a proxy does that.
func httpsAddress() string { return os.Getenv("BV_HTTPS") }

// serve answers at the usual address, or with HTTPS at its own. It only comes back when that fails.
func (a *app) serve(srv *http.Server) error {
	at := httpsAddress()
	if at == "" {
		return srv.ListenAndServe()
	}
	srv.Addr = at
	srv.TLSConfig = &tls.Config{GetCertificate: a.certificate, NextProtos: []string{"h2", "http/1.1", acme.ALPNProto}}
	// So that live video can ask for more of its connection.
	srv.ConnContext = keepConn
	go func() { // who types the address without https lands here
		plain := &http.Server{Addr: ":80", ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Connection", "close")
			http.Redirect(w, r, a.public+r.URL.RequestURI(), http.StatusPermanentRedirect)
		})}
		slog.Warn("no way from http to https", "err", plain.ListenAndServe())
	}()
	return srv.ListenAndServeTLS("", "")
}

func (a *app) certificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	d := &a.https
	d.mu.Lock()
	defer d.mu.Unlock()
	if slices.Contains(hello.SupportedProtos, acme.ALPNProto) {
		if d.proof == nil {
			return nil, errors.New("nothing to prove")
		}
		return d.proof, nil
	}
	if d.have != nil {
		return d.have, nil
	}
	if d.spare == nil {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		about := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "Buddy Vision"},
			NotBefore: time.Now().Add(-24 * time.Hour), NotAfter: time.Now().AddDate(1, 0, 0), DNSNames: []string{a.domain()}}
		raw, err := x509.CreateCertificate(rand.Reader, about, about, key.Public(), key)
		if err != nil {
			return nil, err
		}
		d.spare = &tls.Certificate{Certificate: [][]byte{raw}, PrivateKey: key}
	}
	return d.spare, nil
}

// watchCertificate keeps the certificate good. The second hub only takes over what the leader got.
func (a *app) watchCertificate(ctx context.Context, leads bool) {
	if httpsAddress() == "" && !leads {
		return
	}
	pressed := false
	for {
		// A proxy has its own. Only a second hub without one then needs this, or it would stand there without at the worst time.
		needed := httpsAddress() != ""
		if !needed {
			a.pair.mu.Lock()
			needed = a.pair.told.HTTPS
			a.pair.mu.Unlock()
		}
		if !needed {
			sleep(ctx, time.Minute)
			if ctx.Err() != nil {
				return
			}
			continue
		}
		tried, err := a.loadCertificate()
		a.https.mu.Lock()
		have, again := a.https.have, a.https.again()
		a.https.mu.Unlock()
		// The authority allows five failures an hour.
		if leads && err == nil && renewalDue(have, time.Now()) && (pressed || time.Since(tried).Abs() > 15*time.Minute) {
			if err = a.obtainCertificate(ctx); err == nil {
				_, err = a.loadCertificate()
			}
		} else if leads && err == nil && have != nil && !renewalDue(have, time.Now()) {
			a.https.note(nil)
		}
		if err != nil {
			if a.https.note(err); !errors.Is(err, errNoDomain) {
				slog.Warn("no new certificate", "err", err)
			}
		}
		pressed = false
		select {
		case <-ctx.Done():
			return
		case <-again:
			pressed = true
		case <-time.After(time.Minute):
		}
	}
}

func (d *httpsDoor) again() chan struct{} {
	if d.now == nil {
		d.now = make(chan struct{}, 1)
	}
	return d.now
}

func (d *httpsDoor) note(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.err = err
}

// renewalDue: when a third of its time is left, whatever the authority makes that.
func renewalDue(c *tls.Certificate, now time.Time) bool {
	return c == nil || c.Leaf.NotAfter.Sub(now) < c.Leaf.NotAfter.Sub(c.Leaf.NotBefore)/3
}

// loadCertificate also says when one was last asked for: a server that starts again and again must not use up the tries.
func (a *app) loadCertificate() (tried time.Time, err error) {
	var sealed []byte
	var at int64
	if err := a.store.db.QueryRow(`SELECT CASE WHEN domain = $1 THEN chain_enc END, tried_at FROM certificate`, a.domain()).Scan(&sealed, &at); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return tried, err
	}
	tried = time.Unix(at, 0)
	var have *tls.Certificate
	if sealed != nil {
		plain, err := a.store.open(sealed)
		if err != nil {
			return tried, err
		}
		c, err := tls.X509KeyPair(plain, plain)
		if err != nil {
			return tried, err
		}
		have = &c
	}
	a.https.mu.Lock()
	defer a.https.mu.Unlock()
	a.https.have = have
	return tried, nil
}

func (a *app) acmeAccount() (crypto.Signer, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	raw, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	var sealed []byte
	if err := a.store.db.QueryRow(`INSERT INTO certificate (id, account_enc) VALUES (1, $1) ON CONFLICT (id) DO UPDATE SET id = 1 RETURNING account_enc`, a.store.seal(raw)).Scan(&sealed); err != nil {
		return nil, err
	}
	if raw, err = a.store.open(sealed); err != nil {
		return nil, err
	}
	return x509.ParseECPrivateKey(raw)
}

func (a *app) obtainCertificate(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	domain := a.domain()
	if net.ParseIP(domain) != nil || !strings.Contains(domain, ".") {
		return errNoDomain
	}
	account, err := a.acmeAccount()
	if err != nil {
		return err
	}
	if _, err := a.store.db.Exec(`UPDATE certificate SET tried_at = $1`, time.Now().Unix()); err != nil {
		return err
	}
	token, _, err := a.cloudflareToken()
	if err != nil {
		return err
	}
	if token == "" && httpsAddress() == "" {
		return errNoToken
	}
	client := &acme.Client{Key: account, DirectoryURL: acmeDirectory, HTTPClient: acmeWeb, UserAgent: "buddy-vision"}
	if _, err := client.Register(ctx, &acme.Account{}, acme.AcceptTOS); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return err
	}
	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(domain))
	if err != nil {
		return err
	}
	for _, at := range order.AuthzURLs {
		if err := a.proveDomain(ctx, client, at, domain, token); err != nil {
			return err
		}
	}
	where := order.URI // only the first answer has it for certain
	if order, err = client.WaitOrder(ctx, where); err != nil {
		return err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	ask, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: []string{domain}}, key)
	if err != nil {
		return err
	}
	order.URI = where
	chain, _, err := client.CreateCertFromOrder(ctx, order, ask, true)
	if err != nil {
		return err
	}
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	text := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})
	for _, c := range chain {
		text = append(text, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c})...)
	}
	if _, err := tls.X509KeyPair(text, text); err != nil {
		return err
	}
	if _, err := a.store.db.Exec(`UPDATE certificate SET domain = $1, chain_enc = $2`, domain, a.store.seal(text)); err != nil {
		return err
	}
	slog.Info("there is a new certificate", "domain", domain)
	return nil
}

func (a *app) proveDomain(ctx context.Context, client *acme.Client, at, domain, token string) error {
	authz, err := client.GetAuthorization(ctx, at)
	if err != nil || authz.Status == acme.StatusValid {
		return err
	}
	kind := "tls-alpn-01"
	if token != "" {
		kind = "dns-01"
	}
	i := slices.IndexFunc(authz.Challenges, func(c *acme.Challenge) bool { return c.Type == kind })
	if i < 0 {
		return fmt.Errorf("the authority does not offer %s", kind)
	}
	challenge := authz.Challenges[i]
	if token != "" {
		value, err := client.DNS01ChallengeRecord(challenge.Token)
		if err != nil {
			return err
		}
		zone, err := domainZone(ctx, token, domain)
		if err != nil {
			return err
		}
		var made dnsRecord
		if err := cloudflare(ctx, token, "POST", "/zones/"+zone+"/dns_records", dnsRecord{Name: "_acme-challenge." + domain, Type: "TXT", Content: `"` + value + `"`, TTL: 60}, &made); err != nil {
			return err
		}
		defer func() { // also when time is up
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
			defer cancel()
			cloudflare(ctx, token, "DELETE", "/zones/"+zone+"/dns_records/"+made.ID, nil, &made)
		}()
		sleep(ctx, dnsSettles)
	} else {
		proof, err := client.TLSALPN01ChallengeCert(challenge.Token, domain)
		if err != nil {
			return err
		}
		show := func(c *tls.Certificate) {
			a.https.mu.Lock()
			defer a.https.mu.Unlock()
			a.https.proof = c
		}
		show(&proof)
		defer show(nil)
	}
	if _, err := client.Accept(ctx, challenge); err != nil {
		return err
	}
	_, err = client.WaitAuthorization(ctx, authz.URI)
	return err
}

// said tells an admin how it stands. "": all is well.
func (d *httpsDoor) said() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	refused, limited := apiError{}, (*acme.Error)(nil)
	switch {
	case d.err == nil:
		return ""
	case errors.Is(d.err, errNoDomain):
		return "Chứng chỉ HTTPS cần một tên miền. Địa chỉ hiện tại của máy chủ là số IP hoặc tên trong mạng nhà."
	case errors.Is(d.err, errNoToken):
		return "Hub phụ chưa có chứng chỉ HTTPS để chạy thay. Hãy nhập token Cloudflare ở đây."
	case errors.As(d.err, &refused):
		return refused.message
	case errors.As(d.err, &limited) && limited.StatusCode == http.StatusTooManyRequests:
		return "Let's Encrypt tạm từ chối vì đã thử quá nhiều lần. Máy chủ sẽ tự thử lại."
	case errors.As(d.err, new(*acme.AuthorizationError)):
		return "Let's Encrypt chưa kiểm tra được tên miền. Hãy nhập token Cloudflare ở đây, hoặc mở cổng 443 trên router tới máy chủ."
	case errors.As(d.err, new(net.Error)):
		return "Chưa kết nối được tới Let's Encrypt. Máy chủ sẽ tự thử lại."
	}
	return "Chưa lấy được chứng chỉ HTTPS. Máy chủ sẽ tự thử lại."
}

func (d *httpsDoor) retry() {
	d.mu.Lock()
	defer d.mu.Unlock()
	select {
	case d.again() <- struct{}{}:
	default:
	}
}

func (a *app) retryCertificate(w http.ResponseWriter, r *request) error {
	a.https.retry()
	w.WriteHeader(http.StatusNoContent)
	return nil
}
