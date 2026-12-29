package spoke

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"

	"github.com/coder/websocket"
)

// Every spoke makes its own key and never gives it away: the hub only has the public half, so neither a copy of its
// database nor what passes between them lets anybody else call in the name of a home.

// Headers of a spoke's call and of the hub's answer to it.
const (
	KeyHeader   = "X-Spoke-Key"   // the public key
	ProveHeader = "X-Spoke-Prove" // the hub sends a riddle first, and wants it signed
	PartHeader  = "X-Spoke-Part"  // from the spoke: which connection this is. From the hub: the parts it knows
	PartVideo   = "video"
)

// signed keeps these signatures apart from all others that a key may ever make.
const signed = "buddy-spoke connects\n"

const riddle = 32

// NewKey makes a private one.
func NewKey() string {
	return base64.StdEncoding.EncodeToString(func() []byte { b := make([]byte, ed25519.SeedSize); rand.Read(b); return b }())
}

func (c Config) private() ed25519.PrivateKey {
	seed, err := base64.StdEncoding.DecodeString(c.Key)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil
	}
	return ed25519.NewKeyFromSeed(seed)
}

// Public is the half of the key that the hub may know, or "" without one.
func (c Config) Public() string {
	key := c.private()
	if key == nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
}

// WithKey gives one to a spoke that was linked before spokes had keys. The hub takes it at the next connection, in the
// place of the token.
func (c Config) WithKey() Config {
	if c.Public() == "" {
		c.Key = NewKey()
	}
	return c
}

// Headers tell the hub who calls.
func (c Config) Headers() http.Header {
	header := http.Header{}
	if c.Token != "" {
		header.Set("Authorization", "Bearer "+c.Token)
	}
	if public := c.Public(); public != "" {
		header.Set(KeyHeader, public)
	}
	return header
}

func (c Config) prove(ctx context.Context, ws *websocket.Conn) error {
	_, question, err := ws.Read(ctx)
	if err != nil {
		return err
	}
	key := c.private()
	if key == nil || len(question) != riddle {
		return errors.New("the hub asks for a proof that makes no sense")
	}
	return ws.Write(ctx, websocket.MessageBinary, ed25519.Sign(key, append([]byte(signed), question...)))
}

// ValidKey says whether that can be a public key.
func ValidKey(public string) bool {
	key, err := base64.StdEncoding.DecodeString(public)
	return err == nil && len(key) == ed25519.PublicKeySize
}

// Proven is the hub's side: whoever is there must have the private half. The riddle is new each time, so an old answer
// is worth nothing.
func Proven(ctx context.Context, ws *websocket.Conn, public string) error {
	question := make([]byte, riddle)
	rand.Read(question)
	if err := ws.Write(ctx, websocket.MessageBinary, question); err != nil {
		return err
	}
	_, answer, err := ws.Read(ctx)
	if err != nil {
		return err
	}
	key, err := base64.StdEncoding.DecodeString(public)
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, append([]byte(signed), question...), answer) {
		return errors.New("wrong key")
	}
	return nil
}
