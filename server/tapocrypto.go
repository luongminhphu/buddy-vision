package main

import (
	"crypto/aes"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/md5"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math/big"
	"strconv"
	"strings"
)

// What newer Tapo cameras need to sign in: SPAKE2+ on P-256 (RFC 9383), then messages in AES-CCM.
// The order of the steps was learnt from pytapo (MIT licence). The standard library has the parts, but neither whole.

func hexMD5(s string) string    { h := md5.Sum([]byte(s)); return hex.EncodeToString(h[:]) }
func hexSHA256(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

type curvePoint struct{ x, y *big.Int }

func (p curvePoint) bytes() []byte { return elliptic.Marshal(elliptic.P256(), p.x, p.y) }

func (p curvePoint) times(k *big.Int) curvePoint {
	x, y := elliptic.P256().ScalarMult(p.x, p.y, k.Bytes())
	return curvePoint{x, y}
}

func (p curvePoint) plus(q curvePoint) curvePoint {
	x, y := elliptic.P256().Add(p.x, p.y, q.x, q.y)
	return curvePoint{x, y}
}

func (p curvePoint) minus() curvePoint {
	return curvePoint{p.x, new(big.Int).Sub(elliptic.P256().Params().P, p.y)}
}

func namedPoint(s string) curvePoint {
	b, _ := hex.DecodeString(s)
	x, y := elliptic.UnmarshalCompressed(elliptic.P256(), b)
	return curvePoint{x, y}
}

// The two points RFC 9383 names for this curve.
var (
	spakeM = namedPoint("02886e2f97ace46e55ba9dd7242579f2993b64e16ef3dcab95afd497333d8fa12f")
	spakeN = namedPoint("03d8bbd6c639c62937b04d997f38c3770719c629d7014d49a24b4f98baa1292b49")
)

var errSpake = errors.New("the camera's answer to the sign-in makes no sense")

type spakeOffer struct {
	Random     []byte `json:"dev_random"`
	Salt       []byte `json:"dev_salt"`
	Share      []byte `json:"dev_share"`
	Iterations int    `json:"iterations"`
	Extra      struct {
		Type   string `json:"type"`
		Params struct {
			ID     int    `json:"passwd_id"`
			Prefix string `json:"passwd_prefix"`
		} `json:"params"`
	} `json:"extra_crypt"`
}

type spakeProof struct {
	share, confirm []byte // for the camera
	expect         []byte // what a camera that knows the password answers
	key, nonce     []byte
}

func randomScalar() (*big.Int, error) {
	n := new(big.Int).Sub(elliptic.P256().Params().N, big.NewInt(1))
	x, err := rand.Int(rand.Reader, n)
	if err != nil {
		return nil, err
	}
	return x.Add(x, big.NewInt(1)), nil
}

// spakeSecrets turns a password into the two numbers both sides know.
func spakeSecrets(credential string, o spakeOffer) (w0, w1 *big.Int, err error) {
	if o.Iterations < 1 || o.Iterations > 1_000_000 {
		return nil, nil, errSpake
	}
	k, err := pbkdf2.Key(sha256.New, credential, o.Salt, o.Iterations, 80)
	if err != nil {
		return nil, nil, err
	}
	n := elliptic.P256().Params().N
	w0, w1 = new(big.Int).SetBytes(k[:40]), new(big.Int).SetBytes(k[40:])
	return w0.Mod(w0, n), w1.Mod(w1, n), nil
}

func spakeKeys(context, X, Y []byte, Z, V curvePoint, w0 *big.Int) (p spakeProof, err error) {
	var said []byte
	for _, part := range [][]byte{context, nil, nil, spakeM.bytes(), spakeN.bytes(), X, Y, Z.bytes(), V.bytes(), w0.FillBytes(make([]byte, 32))} {
		said = append(binary.LittleEndian.AppendUint64(said, uint64(len(part))), part...)
	}
	secret := sha256.Sum256(said)
	derive := func(from []byte, salt, info string, size int) []byte {
		k, fault := hkdf.Key(sha256.New, from, []byte(salt), info, size)
		err = errors.Join(err, fault)
		return k
	}
	proof := func(key, of []byte) []byte { m := hmac.New(sha256.New, key); m.Write(of); return m.Sum(nil) }
	confirm := derive(secret[:], "", "ConfirmationKeys", 64)
	shared := derive(secret[:], "", "SharedKey", 32)
	p.key = derive(shared, "tp-kdf-salt-aes128-key", "tp-kdf-info-aes128-key", 16)
	p.nonce = derive(shared, "tp-kdf-salt-aes128-iv", "tp-kdf-info-aes128-iv", 12)
	if err != nil {
		return p, err
	}
	p.share, p.confirm, p.expect = X, proof(confirm[:32], Y), proof(confirm[32:], X)
	return p, nil
}

func spakeContext(ours, theirs []byte) []byte {
	h := sha256.Sum256(append(append([]byte("PAKE V1"), ours...), theirs...))
	return h[:]
}

// spakeClient answers the camera's offer with x, a new random number each time.
func spakeClient(o spakeOffer, random []byte, passcode string, x *big.Int) (spakeProof, error) {
	curve := elliptic.P256()
	yx, yy := elliptic.Unmarshal(curve, o.Share)
	if yx == nil { // not on the curve
		return spakeProof{}, errSpake
	}
	credential, err := spakeCredential(passcode, o)
	if err != nil {
		return spakeProof{}, err
	}
	w0, w1, err := spakeSecrets(credential, o)
	if err != nil {
		return spakeProof{}, err
	}
	gx, gy := curve.ScalarBaseMult(x.Bytes())
	X, H := curvePoint{gx, gy}.plus(spakeM.times(w0)), curvePoint{yx, yy}.plus(spakeN.times(w0).minus())
	if H.x.Sign() == 0 && H.y.Sign() == 0 {
		return spakeProof{}, errSpake
	}
	return spakeKeys(spakeContext(random, o.Random), X.bytes(), o.Share, H.times(x), H.times(w1), w0)
}

// spakeCredential is what the camera keeps instead of the password.
func spakeCredential(passcode string, o spakeOffer) (string, error) {
	switch {
	case o.Extra.Type == "":
		return passcode, nil
	case strings.EqualFold(o.Extra.Type, "password_shadow") && o.Extra.Params.ID == 5:
		return sha256Crypt(passcode, o.Extra.Params.Prefix), nil
	case strings.EqualFold(o.Extra.Type, "password_shadow") && o.Extra.Params.ID == 2:
		h := sha1.Sum([]byte(passcode))
		return hex.EncodeToString(h[:]), nil
	}
	return "", errSpake
}

// sha256Crypt is the "$5$" password hash of crypt(3), as specified by Ulrich Drepper.
func sha256Crypt(key, prefix string) string {
	rest, rounds, named := strings.TrimPrefix(prefix, "$5$"), 5000, ""
	if head, tail, ok := strings.Cut(rest, "$"); ok && strings.HasPrefix(head, "rounds=") {
		n, _ := strconv.Atoi(head[len("rounds="):])
		rounds = min(max(n, 1000), 1_000_000) // shortcut: the standard allows more, which would only let a camera keep the server busy
		rest, named = tail, "rounds="+strconv.Itoa(rounds)+"$"
	}
	salt, _, _ := strings.Cut(rest, "$")
	salt = salt[:min(len(salt), 16)]
	sum := func(parts ...string) string { h := sha256.Sum256([]byte(strings.Join(parts, ""))); return string(h[:]) }
	fill := func(s string, n int) string { return strings.Repeat(s, n/32+1)[:n] }
	b := sum(key, salt, key)
	parts := []string{key, salt, fill(b, len(key))}
	for n := len(key); n > 0; n >>= 1 {
		if n&1 == 1 {
			parts = append(parts, b)
		} else {
			parts = append(parts, key)
		}
	}
	c := sum(parts...)
	p := fill(sum(strings.Repeat(key, len(key))), len(key))
	s := fill(sum(strings.Repeat(salt, 16+int(c[0]))), len(salt))
	for i := range rounds {
		first, last := c, p
		if i%2 == 1 {
			first, last = p, c
		}
		if i%3 != 0 {
			first += s
		}
		if i%7 != 0 {
			first += p
		}
		c = sum(first, last)
	}
	const letters = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	var out strings.Builder
	put := func(v uint, n int) {
		for ; n > 0; n-- {
			out.WriteByte(letters[v&63])
			v >>= 6
		}
	}
	for _, at := range cryptOrder {
		put(uint(c[at[0]])<<16|uint(c[at[1]])<<8|uint(c[at[2]]), 4)
	}
	put(uint(c[31])<<8|uint(c[30]), 3)
	return "$5$" + named + salt + "$" + out.String()
}

var cryptOrder = [10][3]int{{0, 10, 20}, {21, 1, 11}, {12, 22, 2}, {3, 13, 23}, {24, 4, 14}, {15, 25, 5}, {6, 16, 26}, {27, 7, 17}, {18, 28, 8}, {9, 19, 29}}

const ccmTag = 16

// ccm runs AES-CCM (RFC 3610) with a 12-byte nonce, a 16-byte tag and nothing besides the message. It returns the other
// text and the tag of the plain one.
func ccm(key, nonce, in []byte, seal bool) (out, tag []byte, err error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	if len(nonce) != 12 || len(in) >= 1<<24 {
		return nil, nil, errSpake
	}
	first := func(flags byte, n int) []byte {
		return append(append([]byte{flags}, nonce...), byte(n>>16), byte(n>>8), byte(n))
	}
	stream := make([]byte, 16)
	out = make([]byte, len(in))
	for i := 0; i < len(in); i += 16 {
		block.Encrypt(stream, first(2, i/16+1))
		subtle.XORBytes(out[i:], in[i:], stream)
	}
	plain := out
	if seal {
		plain = in
	}
	sum := first((ccmTag-2)/2<<3|2, len(in))
	block.Encrypt(sum, sum)
	for i := 0; i < len(plain); i += 16 {
		subtle.XORBytes(sum, sum, plain[i:min(i+16, len(plain))])
		block.Encrypt(sum, sum)
	}
	block.Encrypt(stream, first(2, 0))
	subtle.XORBytes(sum, sum, stream)
	return out, sum, nil
}

func ccmSeal(key, nonce, plain []byte) ([]byte, error) {
	out, tag, err := ccm(key, nonce, plain, true)
	return append(out, tag...), err
}

func ccmOpen(key, nonce, sealed []byte) ([]byte, error) {
	if len(sealed) < ccmTag {
		return nil, errSpake
	}
	cut := len(sealed) - ccmTag
	out, tag, err := ccm(key, nonce, sealed[:cut], false)
	if err == nil && subtle.ConstantTimeCompare(tag, sealed[cut:]) != 1 {
		err = errSpake
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func std64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
