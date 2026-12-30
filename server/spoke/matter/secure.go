package matter

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/netip"
	"time"
)

// Two ways to agree on keys: PASE with the code of a device that is being added, and CASE afterwards, where both sides show
// a certificate of the same home.

var (
	// ErrWrong says that a device was there but the code isn't its own.
	ErrWrong = errors.New("the device does not accept this code")
	errBusy  = errors.New("the device is busy")
)

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func derive(secret, salt []byte, info string, n int) []byte {
	key, err := hkdf.Key(sha256.New, secret, salt, info, n)
	if err != nil {
		panic(err) // only for absurd lengths
	}
	return key
}

func hashOf(parts ...[]byte) []byte {
	h := sha256.New()
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

func macOf(key []byte, parts ...[]byte) []byte {
	h := hmac.New(sha256.New, key)
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

// status is how a device ends an attempt.
func status(m message) (general uint16, code uint16, ok bool) {
	if m.protocol != secureChannel || m.op != opStatus || len(m.payload) < 8 {
		return 0, 0, false
	}
	return binary.LittleEndian.Uint16(m.payload), binary.LittleEndian.Uint16(m.payload[6:]), true
}

func expect(m message, err error, op byte) (any, error) {
	if err != nil {
		return nil, err
	}
	if general, code, ok := status(m); ok {
		if general == 8 || code == 4 {
			return nil, errBusy
		}
		return nil, fmt.Errorf("the device refused: %d/%d", general, code)
	}
	if m.protocol != secureChannel || m.op != op {
		return nil, fmt.Errorf("unexpected answer %d/%x", m.protocol, m.op)
	}
	return decode(m.payload)
}

func accepted(m message, err error) error {
	if err != nil {
		return err
	}
	if general, code, ok := status(m); !ok || general != 0 || code != 0 {
		return fmt.Errorf("the device refused the keys: %d/%d", general, code)
	}
	return nil
}

// begin gives a session its keys.
func (s *session) begin(keys []byte, remote uint16, me, them uint64) {
	out, in := newCCM(keys[:16]), newCCM(keys[16:32])
	s.t.mu.Lock()
	defer s.t.mu.Unlock()
	s.out, s.in, s.remote, s.me, s.them, s.heard = &out, &in, remote, me, them, time.Now()
}

/* ---------- with a code: SPAKE2+ ---------- */

// point is on the curve P-256. shortcut: elliptic's own arithmetic is marked old, but for P-256 it is the same constant-time
// code as in crypto/ecdh, which has no sum of points; filippo.io/nistec would be the replacement.
type point struct{ x, y *big.Int }

func onCurve(b []byte) (p point, err error) {
	if len(b) == 33 {
		p.x, p.y = elliptic.UnmarshalCompressed(elliptic.P256(), b)
	} else {
		p.x, p.y = elliptic.Unmarshal(elliptic.P256(), b)
	}
	if p.x == nil {
		return p, errors.New("not a point of the curve")
	}
	return p, nil
}

func (p point) times(k *big.Int) (q point) {
	q.x, q.y = elliptic.P256().ScalarMult(p.x, p.y, k.FillBytes(make([]byte, 32)))
	return q
}

func (p point) plus(o point) (q point) {
	q.x, q.y = elliptic.P256().Add(p.x, p.y, o.x, o.y)
	return q
}

func (p point) minus(o point) point {
	return p.plus(point{o.x, new(big.Int).Sub(elliptic.P256().Params().P, o.y)})
}

func (p point) bytes() []byte { return elliptic.Marshal(elliptic.P256(), p.x, p.y) }

func fixed(text string) point {
	b, _ := hex.DecodeString(text)
	p, err := onCurve(b)
	if err != nil {
		panic(err)
	}
	return p
}

// From the standard, RFC 9383.
var (
	spakeM = fixed("02886e2f97ace46e55ba9dd7242579f2993b64e16ef3dcab95afd497333d8fa12f")
	spakeN = fixed("03d8bbd6c639c62937b04d997f38c3770719c629d7014d49a24b4f98baa1292b49")
)

func (t *transport) withCode(ctx context.Context, to []netip.AddrPort, p pace, passcode uint32) (_ *session, err error) {
	order := elliptic.P256().Params().N
	guest, s := t.guest(to, p), t.session(nil, p)
	defer guest.close()
	defer func() {
		if err != nil {
			s.close()
		}
	}()
	x, err := guest.exchange()
	if err != nil {
		return nil, err
	}
	defer x.close()

	mine := random(32)
	request := encode(structure{{1, mine}, {2, uint64(s.local)}, {3, uint64(0)}, {4, false}})
	m, err := x.ask(ctx, secureChannel, 0x20, request)
	response := m.payload
	params, err := expect(m, err, 0x21)
	if err != nil {
		return nil, err
	}
	rounds, salt := numberAt(params, 4, 1), bytesAt(params, 4, 2)
	if !bytes.Equal(bytesAt(params, 1), mine) || rounds < 1000 || rounds > 100000 || len(salt) < 16 || len(salt) > 32 {
		return nil, errors.New("the device answers with odd parameters")
	}
	secret, err := pbkdf2.Key(sha256.New, string(binary.LittleEndian.AppendUint32(nil, passcode)), salt, int(rounds), 80)
	if err != nil {
		return nil, err
	}
	w0 := new(big.Int).Mod(new(big.Int).SetBytes(secret[:40]), order)
	w1 := new(big.Int).Mod(new(big.Int).SetBytes(secret[40:]), order)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	pA := point{key.X, key.Y}.plus(spakeM.times(w0)).bytes()
	m, err = x.ask(ctx, secureChannel, 0x22, encode(structure{{1, pA}}))
	answer, err := expect(m, err, 0x23)
	if err != nil {
		return nil, err
	}
	pB, cB := bytesAt(answer, 1), bytesAt(answer, 2)
	theirs, err := onCurve(pB)
	if err != nil {
		return nil, err
	}
	base := theirs.minus(spakeN.times(w0))
	z, v := base.times(key.D), base.times(w1)
	h := sha256.New()
	for _, part := range [][]byte{hashOf([]byte("CHIP PAKE V1 Commissioning"), request, response), nil, nil, spakeM.bytes(), spakeN.bytes(), pA, pB, z.bytes(), v.bytes(), w0.FillBytes(make([]byte, 32))} {
		h.Write(binary.LittleEndian.AppendUint64(nil, uint64(len(part))))
		h.Write(part)
	}
	both := h.Sum(nil)
	confirm := derive(both[:16], nil, "ConfirmationKeys", 32)
	if !hmac.Equal(cB, macOf(confirm[16:], pA)) { // it knows another code
		x.send(secureChannel, opStatus, []byte{1, 0, 0, 0, 0, 0, 2, 0})
		return nil, ErrWrong
	}
	if err := accepted(x.ask(ctx, secureChannel, 0x24, encode(structure{{1, macOf(confirm[:16], pB)}}))); err != nil {
		return nil, err
	}
	s.begin(derive(both[16:], nil, "SessionKeys", 48), uint16(numberAt(params, 3)), 0, 0)
	s.follow(guest)
	return s, nil
}

// follow takes over the address that answered.
func (s *session) follow(guest *session) {
	s.t.mu.Lock()
	defer s.t.mu.Unlock()
	s.to = guest.to
}

/* ---------- with certificates ---------- */

func (t *transport) withCertificate(ctx context.Context, to []netip.AddrPort, p pace, home *identity, node Node) (_ *session, err error) {
	guest, s := t.guest(to, p), t.session(nil, p)
	defer guest.close()
	defer func() {
		if err != nil {
			s.close()
		}
	}()
	x, err := guest.exchange()
	if err != nil {
		return nil, err
	}
	defer x.close()

	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	mine, myKey := random(32), key.PublicKey().Bytes()
	whom := macOf(home.group, mine, home.root, binary.LittleEndian.AppendUint64(nil, home.fabric), binary.LittleEndian.AppendUint64(nil, node.ID))
	first := encode(structure{{1, mine}, {2, uint64(s.local)}, {3, whom}, {4, myKey}})
	m, err := x.ask(ctx, secureChannel, 0x30, first)
	second := m.payload
	answer, err := expect(m, err, 0x31)
	if err != nil {
		return nil, err
	}
	theirKey := bytesAt(answer, 3)
	peer, err := ecdh.P256().NewPublicKey(theirKey)
	if err != nil {
		return nil, err
	}
	shared, err := key.ECDH(peer)
	if err != nil {
		return nil, err
	}
	salted := func(parts ...[]byte) []byte { return bytes.Join(append([][]byte{home.group}, parts...), nil) }
	sealed := derive(shared, salted(bytesAt(answer, 1), theirKey, hashOf(first)), "Sigma2", 16)
	raw, err := newCCM(sealed).open([]byte("NCASE_Sigma2N"), bytesAt(answer, 4), nil)
	if err != nil {
		return nil, err
	}
	shown, err := decode(raw)
	if err != nil {
		return nil, err
	}
	// The device got its certificate from this app, which kept the key in it. So nothing else has to be checked here.
	certificate := bytesAt(shown, 1)
	about, err := decode(certificate)
	if err != nil {
		return nil, err
	}
	signed := structure{{1, certificate}}
	if between := bytesAt(shown, 2); between != nil {
		signed = append(signed, field{2, between})
	}
	if !bytes.Equal(bytesAt(about, 9), node.Key) || !verify(node.Key, encode(append(signed, field{3, theirKey}, field{4, myKey})), bytesAt(shown, 3)) {
		return nil, errors.New("another device answers in its place")
	}
	proof, err := sign(home.key, encode(structure{{1, home.certificate}, {3, myKey}, {4, theirKey}}))
	if err != nil {
		return nil, err
	}
	hidden := newCCM(derive(shared, salted(hashOf(first, second)), "Sigma3", 16)).seal([]byte("NCASE_Sigma3N"), encode(structure{{1, home.certificate}, {3, proof}}), nil)
	third := encode(structure{{1, hidden}})
	if err := accepted(x.ask(ctx, secureChannel, 0x32, third)); err != nil {
		return nil, err
	}
	s.begin(derive(shared, salted(hashOf(first, second, third)), "SessionKeys", 48), uint16(numberAt(answer, 2)), home.node, node.ID)
	s.follow(guest)
	return s, nil
}

func sign(key *ecdsa.PrivateKey, what []byte) ([]byte, error) {
	r, s, err := ecdsa.Sign(rand.Reader, key, hashOf(what))
	if err != nil {
		return nil, err
	}
	b := make([]byte, 64)
	r.FillBytes(b[:32])
	s.FillBytes(b[32:])
	return b, nil
}

func verify(public, what, signature []byte) bool {
	key, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), public)
	return err == nil && len(signature) == 64 && ecdsa.Verify(key, hashOf(what), new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:]))
}

func publicKey(v any) (*ecdsa.PublicKey, error) {
	key, ok := v.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("not a key of the curve P-256")
	}
	return key, nil
}
