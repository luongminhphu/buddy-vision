package spoke

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/asn1"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// A spoke takes new programs from its hub, but a hub that somebody broke into must not be able to give it just any. So
// GitHub Actions signs what it builds from this repository, without a key that anybody would have to keep: Sigstore gives
// that one run a certificate for a few minutes that names the workflow. The hub only passes the signature on.

// Set by the build in GitHub Actions. A program built elsewhere takes unsigned updates: whoever builds their own server
// has no such signature.
var (
	official string
	built    string // when what it is made from last changed, in Unix seconds
)

// Built is the age of this program, or 0 when it doesn't know.
func Built() int64 {
	at, _ := strconv.ParseInt(built, 10, 64)
	return at
}

// Release says what belongs to one build.
type Release struct {
	Built    int64             `json:"built"`
	Programs map[string]string `json:"programs"` // the checksum for each kind of machine
	System   System            `json:"system"`
	Look     Look              `json:"look"`
}

// Look is bv-look, which finds people for a spoke that is cut off, see finder.go. It has an age of its own, so a change of
// it is no new version of the program.
type Look struct {
	Built    int64             `json:"built"`
	Programs map[string]string `json:"programs"`
}

// System is what a Raspberry Pi runs under the program.
type System struct {
	Built int64  `json:"built"`
	Sum   string `json:"sum"`
}

// Signed goes along with an update. The hub doesn't change a byte of either.
type Signed struct {
	Release []byte          `json:"release"`
	Bundle  json.RawMessage `json:"bundle,omitempty"` // as cosign writes it
}

//go:embed fulcio.pem
var fulcio []byte

const (
	signer = "https://github.com/luongminhphu/buddy-vision/.github/workflows/ci.yml@refs/heads/main"
	issuer = "https://token.actions.githubusercontent.com"
)

var issuerField = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, 8}

// Read returns the release when this program may trust it.
func (s *Signed) Read() (r Release, err error) {
	if s == nil {
		return r, errors.New("this update is not signed")
	}
	if official != "" {
		if err := s.verify(fulcio); err != nil {
			return r, fmt.Errorf("this update is not signed by Buddy Vision: %w", err)
		}
	}
	return r, json.Unmarshal(s.Release, &r)
}

// Verify checks the signature whatever this program is.
func (s *Signed) Verify() error { return s.verify(fulcio) }

// shortcut: the public log of all signatures is not asked, so a certificate that Sigstore gave by mistake would pass.
// Worth it when programs of others are taken too.
func (s *Signed) verify(authorities []byte) error {
	type certificate struct {
		RawBytes []byte `json:"rawBytes"`
	}
	var b struct {
		VerificationMaterial struct {
			Certificate certificate `json:"certificate"`
		} `json:"verificationMaterial"`
		MessageSignature struct {
			Signature []byte `json:"signature"`
		} `json:"messageSignature"`
	}
	if err := json.Unmarshal(s.Bundle, &b); err != nil {
		return err
	}
	leaf, err := x509.ParseCertificate(b.VerificationMaterial.Certificate.RawBytes)
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(authorities) {
		return errors.New("no authority")
	}
	// The certificate is long over when a spoke sees it: what counts is that it was good when the build ran.
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, CurrentTime: leaf.NotBefore.Add(time.Second), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}}); err != nil {
		return err
	}
	from := ""
	for _, e := range leaf.Extensions {
		if e.Id.Equal(issuerField) {
			asn1.Unmarshal(e.Value, &from)
		}
	}
	if len(leaf.URIs) != 1 || leaf.URIs[0].String() != signer || from != issuer {
		return fmt.Errorf("signed by somebody else: %v %s", leaf.URIs, from)
	}
	key, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	sum := sha256.Sum256(s.Release)
	if !ok || !ecdsa.VerifyASN1(key, sum[:], b.MessageSignature.Signature) {
		return errors.New("the signature doesn't fit")
	}
	return nil
}
