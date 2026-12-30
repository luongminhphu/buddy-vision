package matter

import (
	"errors"
	"slices"
	"strings"
)

// ErrCode says that a pairing code was mistyped.
var ErrCode = errors.New("not a pairing code")

// code is what the owner reads from a device or from the app that shares it.
type code struct {
	passcode uint32
	finder   uint16 // the device's discriminator: all 12 bits from a QR code, the upper 4 from digits
	short    bool
}

func (c code) finds(discriminator uint16) bool {
	if c.short {
		discriminator >>= 8
	}
	return c.finder == discriminator
}

func parseCode(text string) (c code, err error) {
	text = strings.ToUpper(strings.TrimSpace(text))
	if rest, ok := strings.CutPrefix(text, "MT:"); ok {
		c, err = parseQR(rest)
	} else {
		c, err = parseDigits(text)
	}
	// Those the standard forbids, because anybody would try them.
	if err == nil && (c.passcode == 0 || c.passcode > 99999998 || c.passcode == 12345678 || c.passcode == 87654321 || c.passcode%11111111 == 0) {
		err = ErrCode
	}
	return c, err
}

func parseDigits(text string) (c code, err error) {
	var d []int
	for _, r := range text {
		switch {
		case r >= '0' && r <= '9':
			d = append(d, int(r-'0'))
		case r != '-' && r != ' ' && r != '\u00a0' && r != '.':
			return c, ErrCode
		}
	}
	if len(d) != 11 && len(d) != 21 || !verhoeff(d) || (len(d) == 21) != (d[0]&4 != 0) || d[0] > 7 {
		return c, ErrCode
	}
	number := func(d []int) (n uint32) {
		for _, x := range d {
			n = n*10 + uint32(x)
		}
		return n
	}
	middle, last := number(d[1:6]), number(d[6:10])
	if middle > 0xffff || last > 0x1fff {
		return c, ErrCode
	}
	return code{passcode: middle&0x3fff | last<<14, finder: uint16(d[0]&3)<<2 | uint16(middle>>14), short: true}, nil
}

// verhoeff checks the last digit, which gives away a wrong or swapped one.
func verhoeff(digits []int) bool {
	turn := [10]int{1, 5, 7, 6, 2, 8, 3, 0, 9, 4}
	times := func(a, b int) int { // in the group of the pentagon's turns and mirrors
		switch {
		case a < 5 && b < 5:
			return (a + b) % 5
		case a < 5:
			return 5 + (a+b-5)%5
		case b < 5:
			return 5 + (a-5-b+5)%5
		}
		return (a - b + 5) % 5
	}
	sum := 0
	for i, d := range slices.Backward(digits) {
		for range (len(digits) - 1 - i) % 8 {
			d = turn[d]
		}
		sum = times(sum, d)
	}
	return sum == 0
}

func parseQR(text string) (c code, err error) {
	const letters = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ-."
	text, _, _ = strings.Cut(text, "*") // of several devices in one box the first
	var raw []byte
	for len(text) > 0 {
		n := min(5, len(text))
		size := map[int]int{5: 3, 4: 2, 2: 1}[n]
		value := 0
		for i := n - 1; i >= 0; i-- {
			at := strings.IndexByte(letters, text[i])
			if at < 0 {
				return c, ErrCode
			}
			value = value*38 + at
		}
		if size == 0 || value >= 1<<(8*size) {
			return c, ErrCode
		}
		for range size {
			raw = append(raw, byte(value))
			value >>= 8
		}
		text = text[n:]
	}
	if len(raw) < 11 {
		return c, ErrCode
	}
	bits := func(from, n int) (v uint32) {
		for i := range n {
			v |= uint32(raw[(from+i)/8]>>((from+i)%8)&1) << i
		}
		return v
	}
	if bits(0, 3) != 0 { // a version from the future
		return c, ErrCode
	}
	return code{passcode: bits(57, 27), finder: uint16(bits(45, 12))}, nil
}
