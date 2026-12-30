package matter

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/subtle"
	"encoding/binary"
	"errors"
)

// ccm is AES-128-CCM with a tag of 16 bytes and a nonce of 13, the only cipher of Matter. Go's own library has only its
// parts: this is RFC 3610 around its AES. No message of Matter is longer than 64 KB.
type ccm struct{ block cipher.Block }

const (
	tagSize   = 16
	nonceSize = 13
)

var errSealed = errors.New("the message is not from this device")

func newCCM(key []byte) ccm {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err) // a key of the wrong length is a mistake of this program
	}
	return ccm{block}
}

func (c ccm) tag(nonce, plain, about []byte) (tag [16]byte) {
	mix := func(b []byte) {
		for len(b) > 0 {
			n := subtle.XORBytes(tag[:], tag[:], b[:min(16, len(b))])
			c.block.Encrypt(tag[:], tag[:])
			b = b[n:]
		}
	}
	first := make([]byte, 0, 16)
	first = append(first, 7<<3|1)
	if len(about) > 0 {
		first[0] |= 1 << 6
	}
	first = binary.BigEndian.AppendUint16(append(first, nonce...), uint16(len(plain)))
	mix(first)
	if len(about) > 0 {
		mix(append(binary.BigEndian.AppendUint16(nil, uint16(len(about))), about...))
	}
	mix(plain)
	return tag
}

func (c ccm) stream(nonce []byte) cipher.Stream {
	return cipher.NewCTR(c.block, append(append([]byte{1}, nonce...), 0, 0))
}

func (c ccm) seal(nonce, plain, about []byte) []byte {
	tag := c.tag(nonce, plain, about)
	out := make([]byte, len(plain)+tagSize)
	s := c.stream(nonce)
	s.XORKeyStream(tag[:], tag[:]) // the first block is for the tag
	s.XORKeyStream(out, plain)
	copy(out[len(plain):], tag[:])
	return out
}

func (c ccm) open(nonce, sealed, about []byte) ([]byte, error) {
	if len(sealed) < tagSize {
		return nil, errSealed
	}
	n := len(sealed) - tagSize
	plain, zero := make([]byte, n), make([]byte, tagSize)
	s := c.stream(nonce)
	s.XORKeyStream(zero, zero)
	s.XORKeyStream(plain, sealed[:n])
	tag := c.tag(nonce, plain, about)
	subtle.XORBytes(tag[:], tag[:], zero)
	if subtle.ConstantTimeCompare(tag[:], sealed[n:]) != 1 {
		return nil, errSealed
	}
	return plain, nil
}
