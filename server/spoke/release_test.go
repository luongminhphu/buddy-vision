package spoke

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/url"
	"strings"
	"testing"
	"time"
)

// An authority like Sigstore's, and what it signs for whoever asks.
func TestOnlyOurBuildsAreTaken(t *testing.T) {
	make509 := func(c, parent *x509.Certificate, by *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if by == nil {
			parent, by = c, key
		}
		c.SerialNumber = big.NewInt(1)
		raw, err := x509.CreateCertificate(rand.Reader, c, parent, &key.PublicKey, by)
		if err != nil {
			t.Fatal(err)
		}
		c, _ = x509.ParseCertificate(raw)
		return c, key
	}
	long := x509.Certificate{Subject: pkix.Name{CommonName: "root"}, NotBefore: time.Now().Add(-9000 * time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	root, rootKey := make509(&long, nil, nil)
	pemOf := func(c *x509.Certificate) []byte {
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
	}
	const release = `{"built":5,"programs":{"linux-arm64":"x"}}`
	sign := func(workflow, from string, usage x509.ExtKeyUsage) *Signed {
		uri, _ := url.Parse(workflow)
		value, _ := asn1.MarshalWithParams(from, "utf8")
		old := time.Now().Add(-1000 * time.Hour) // over long ago, like every one of them
		leaf, key := make509(&x509.Certificate{NotBefore: old, NotAfter: old.Add(10 * time.Minute), URIs: []*url.URL{uri}, ExtKeyUsage: []x509.ExtKeyUsage{usage}, KeyUsage: x509.KeyUsageDigitalSignature,
			ExtraExtensions: []pkix.Extension{{Id: issuerField, Value: value}}}, root, rootKey)
		sum := sha256.Sum256([]byte(release))
		signature, _ := ecdsa.SignASN1(rand.Reader, key, sum[:])
		bundle, _ := json.Marshal(map[string]any{"verificationMaterial": map[string]any{"certificate": map[string]any{"rawBytes": leaf.Raw}}, "messageSignature": map[string]any{"signature": signature}})
		return &Signed{[]byte(release), bundle}
	}
	good := sign(signer, issuer, x509.ExtKeyUsageCodeSigning)
	if err := good.verify(pemOf(root)); err != nil {
		t.Error(err)
	}
	changed := &Signed{[]byte(strings.Replace(release, "5", "6", 1)), good.Bundle}
	other, _ := make509(&x509.Certificate{Subject: pkix.Name{CommonName: "root"}, NotBefore: long.NotBefore, NotAfter: long.NotAfter, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}, nil, nil)
	for name, err := range map[string]error{
		"another release":   changed.verify(pemOf(root)),
		"another authority": good.verify(pemOf(other)),
		"Sigstore":          good.Verify(),
		"a pull request":    sign(strings.Replace(signer, "heads/main", "pull/1/merge", 1), issuer, x509.ExtKeyUsageCodeSigning).verify(pemOf(root)),
		"another project":   sign(strings.Replace(signer, "luongminhphu", "somebody", 1), issuer, x509.ExtKeyUsageCodeSigning).verify(pemOf(root)),
		"not GitHub":        sign(signer, "https://example.com", x509.ExtKeyUsageCodeSigning).verify(pemOf(root)),
		"another purpose":   sign(signer, issuer, x509.ExtKeyUsageServerAuth).verify(pemOf(root)),
		"no signature":      (&Signed{Release: []byte(release)}).verify(pemOf(root)),
		"nonsense":          (&Signed{[]byte(release), json.RawMessage(`{}`)}).verify(pemOf(root)),
	} {
		if err == nil {
			t.Error("taken: " + name)
		}
	}

	if r, err := changed.Read(); err != nil || r.Built != 6 {
		t.Error("a program built at home takes what its own hub has", err)
	}
	official = "1"
	defer func() { official = "" }()
	for _, s := range []*Signed{nil, changed, {Release: []byte(release)}} {
		if _, err := s.Read(); err == nil {
			t.Error("an official program took an unsigned release")
		}
	}
	l := &link{}
	if err := l.update(t.Context(), Call{Do: "update", Sum: "x"}); err == nil || !strings.Contains(err.Error(), "not signed") {
		t.Error(err)
	}
}

func TestReleaseMustFitTheProgram(t *testing.T) {
	built = "9"
	defer func() { built = "" }()
	for release, want := range map[string]string{
		`{"built":10,"programs":{}}`: "not part of its release",
		`{"built":8,"programs":{"linux-amd64":"x","linux-arm64":"x","windows-amd64":"x"}}`: "older",
	} {
		if err := new(link).update(t.Context(), Call{Sum: "x", Release: &Signed{Release: []byte(release)}}); err == nil || !strings.Contains(err.Error(), want) {
			t.Error(want, err)
		}
	}
}
