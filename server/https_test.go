package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/acme"
)

// authority plays Let's Encrypt. "proven" looks at how the domain was shown to be ours.
func authority(t *testing.T, proven func(kind string) bool) *httptest.Server {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	root := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "a trial's authority"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	state, issued := "pending", []byte(nil)
	var s *httptest.Server
	s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Replay-Nonce", "n")
		var jws struct{ Payload string }
		json.NewDecoder(r.Body).Decode(&jws)
		raw, _ := base64.RawURLEncoding.DecodeString(jws.Payload)
		order := func(status string) map[string]any {
			return map[string]any{"status": status, "authorizations": []string{s.URL + "/authz"}, "finalize": s.URL + "/finalize", "certificate": s.URL + "/cert"}
		}
		switch r.URL.Path {
		case "/":
			writeJSON(w, 200, map[string]any{"newNonce": s.URL + "/nonce", "newAccount": s.URL + "/account", "newOrder": s.URL + "/new"})
		case "/account":
			w.Header().Set("Location", s.URL+"/account/1")
			writeJSON(w, 201, map[string]any{"status": "valid"})
		case "/new":
			state = "pending"
			w.Header().Set("Location", s.URL+"/order")
			writeJSON(w, 201, order("pending"))
		case "/order":
			writeJSON(w, 200, order(map[string]string{"valid": "ready"}[state]))
		case "/authz":
			writeJSON(w, 200, map[string]any{"status": state, "identifier": map[string]string{"type": "dns", "value": "smart.example.com"}, "challenges": []map[string]string{
				{"type": "dns-01", "url": s.URL + "/try/dns", "token": "token", "status": state}, {"type": "tls-alpn-01", "url": s.URL + "/try/tls", "token": "token", "status": state}}})
		case "/try/dns", "/try/tls":
			state = "invalid"
			if proven(strings.TrimPrefix(r.URL.Path, "/try/")) {
				state = "valid"
			}
			writeJSON(w, 200, map[string]string{"type": "x", "url": s.URL + r.URL.Path, "status": "processing", "token": "token"})
		case "/finalize":
			var in struct{ CSR string }
			json.Unmarshal(raw, &in)
			der, _ := base64.RawURLEncoding.DecodeString(in.CSR)
			csr, err := x509.ParseCertificateRequest(der)
			if err != nil {
				t.Error(err)
				return
			}
			issued, err = x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), DNSNames: csr.DNSNames}, root, csr.PublicKey, key)
			if err != nil {
				t.Error(err)
			}
			w.Header().Set("Location", s.URL+"/order")
			writeJSON(w, 200, order("valid"))
		case "/cert":
			w.Write(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: issued}))
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func TestTheAppGetsItsOwnCertificate(t *testing.T) {
	a := testApp(t)
	t.Setenv("BV_DOMAIN", "smart.example.com")
	t.Setenv("CLOUDFLARE_API_TOKEN", "")
	t.Setenv("BV_HTTPS", ":443")
	door, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{TLSConfig: &tls.Config{GetCertificate: a.certificate, NextProtos: []string{"h2", acme.ALPNProto}}, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, clientIP(r)) })}
	go srv.ServeTLS(door, "", "")
	defer srv.Close()
	shown := func(protocol string) *x509.Certificate {
		c, err := tls.Dial("tcp", door.Addr().String(), &tls.Config{InsecureSkipVerify: true, ServerName: "smart.example.com", NextProtos: []string{protocol}})
		if err != nil {
			return nil
		}
		defer c.Close()
		return c.ConnectionState().PeerCertificates[0]
	}
	if c := shown("h2"); c == nil || c.Subject.CommonName != "Buddy Vision" {
		t.Fatalf("before there is one, the machine can still be reached: %v", c)
	}

	yes := true
	var records []dnsRecord
	ca := authority(t, func(kind string) bool {
		if kind == "dns" {
			return yes && len(records) == 1 && records[0].Name == "_acme-challenge.smart.example.com" && records[0].Type == "TXT"
		}
		c := shown(acme.ALPNProto)
		return yes && c != nil && len(c.DNSNames) == 1 && c.DNSNames[0] == "smart.example.com"
	})
	flare := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := any(map[string]string{"id": "r"})
		switch {
		case r.Method == "GET" && r.URL.Query().Get("name") == "example.com":
			answer = []map[string]string{{"id": "z", "name": "example.com"}}
		case r.Method == "GET":
			answer = []any{}
		case r.Method == "POST":
			records = append(records, dnsRecord{})
			json.NewDecoder(r.Body).Decode(&records[len(records)-1])
		case r.Method == "DELETE" && r.URL.Path == "/zones/z/dns_records/r":
			records = nil
		}
		writeJSON(w, 200, map[string]any{"success": true, "result": answer})
	}))
	defer flare.Close()
	oldDirectory, oldWait, oldAPI := acmeDirectory, dnsSettles, cloudflareAPI
	defer func() { acmeDirectory, dnsSettles, cloudflareAPI = oldDirectory, oldWait, oldAPI }()
	acmeDirectory, dnsSettles, cloudflareAPI = ca.URL, 0, flare.URL

	yes = false
	if err := a.obtainCertificate(t.Context()); err == nil {
		t.Fatal("a certificate without a proof")
	} else if a.https.note(err); !strings.Contains(a.https.said(), "443") {
		t.Errorf("an admin reads %q", a.https.said())
	}
	yes = true
	for _, token := range []string{"", "good"} {
		t.Setenv("CLOUDFLARE_API_TOKEN", token)
		if err := a.obtainCertificate(t.Context()); err != nil {
			t.Fatalf("token %q: %v", token, err)
		}
		if tried, err := a.loadCertificate(); err != nil || time.Since(tried) > time.Minute {
			t.Fatal(tried, err)
		}
		if c := shown("h2"); c == nil || c.Issuer.CommonName != "a trial's authority" {
			t.Fatalf("token %q: not shown", token)
		}
	}
	t.Setenv("BV_HTTPS", "")
	t.Setenv("CLOUDFLARE_API_TOKEN", "")
	if err := a.obtainCertificate(t.Context()); !errors.Is(err, errNoToken) {
		t.Errorf("for a second hub without a token: %v", err)
	}
	t.Setenv("CLOUDFLARE_API_TOKEN", "good")
	// A leader behind a proxy gets one for its second hub, when that has no proxy. One that has needs none.
	t.Setenv("BV_HTTPS", "")
	for _, needs := range []bool{false, true} {
		if _, err := a.store.db.Exec(`UPDATE certificate SET chain_enc = NULL, tried_at = 0`); err != nil {
			t.Fatal(err)
		}
		a.https.have, a.pair = nil, &pair{told: secondStatus{HTTPS: needs}}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		a.watchCertificate(ctx, true)
		cancel()
		if _, err := a.loadCertificate(); err != nil || a.https.have != nil != needs {
			t.Errorf("needed %v, there %v, %v", needs, a.https.have != nil, err)
		}
	}
	if len(records) > 0 {
		t.Error("the record is left behind")
	}
	if shown(acme.ALPNProto) != nil {
		t.Error("the proof is still shown")
	}
	now := time.Now()
	if c := a.https.have; renewalDue(c, now) || !renewalDue(c, now.Add(45*time.Minute)) {
		t.Error("renewed at the wrong time")
	}

	// Nobody is in front, so nobody can say where a request comes from but the connection itself.
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	req, _ := http.NewRequest("GET", "https://"+door.Addr().String(), nil)
	req.Header.Set("X-Forwarded-For", "8.8.8.8")
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if raw, _ := io.ReadAll(res.Body); string(raw) != "127.0.0.1" {
		t.Errorf("a forged address counts: %s", raw)
	}
	t.Setenv("BV_DOMAIN", "other.example.com")
	if tried, err := a.loadCertificate(); err != nil || a.https.have != nil || time.Since(tried) > time.Minute {
		t.Errorf("a certificate for another domain is used, or the last try is forgotten: %v", err)
	}
	for _, name := range []string{"192.168.1.4", "buddy"} {
		if t.Setenv("BV_DOMAIN", name); !errors.Is(a.obtainCertificate(t.Context()), errNoDomain) {
			t.Errorf("one is asked for %s", name)
		}
	}
}
