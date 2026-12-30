package matter

import (
	"encoding/binary"
	"errors"
	"math"
)

// Matter writes everything as TLV: a tag, a type, a value. In Go a value is a uint64, int64, float64, bool, string, []byte,
// nil, or one of the three below that hold others.

type field struct {
	tag   int // -1: none, or one that this app has no use for
	value any
}

type (
	structure []field
	list      []field
	array     []any
)

var errTLV = errors.New("damaged TLV")

func encode(v any) []byte { return put(nil, field{-1, v}) }

func put(b []byte, f field) []byte {
	head := func(kind byte) {
		if f.tag < 0 {
			b = append(b, kind)
		} else {
			b = append(b, 0x20|kind, byte(f.tag))
		}
	}
	sized := func(kind byte, n uint64) {
		switch {
		case n <= math.MaxUint8:
			head(kind)
			b = append(b, byte(n))
		case n <= math.MaxUint16:
			head(kind + 1)
			b = binary.LittleEndian.AppendUint16(b, uint16(n))
		case n <= math.MaxUint32:
			head(kind + 2)
			b = binary.LittleEndian.AppendUint32(b, uint32(n))
		default:
			head(kind + 3)
			b = binary.LittleEndian.AppendUint64(b, n)
		}
	}
	switch v := f.value.(type) {
	case int: // never below zero here
		sized(4, uint64(v))
	case uint64:
		sized(4, v)
	case bool:
		if v {
			head(9)
		} else {
			head(8)
		}
	case string:
		sized(0x0c, uint64(len(v)))
		b = append(b, v...)
	case []byte:
		sized(0x10, uint64(len(v)))
		b = append(b, v...)
	case nil:
		head(0x14)
	case structure:
		head(0x15)
		for _, x := range v {
			b = put(b, x)
		}
		b = append(b, 0x18)
	case array:
		head(0x16)
		for _, x := range v {
			b = put(b, field{-1, x})
		}
		b = append(b, 0x18)
	case list:
		head(0x17)
		for _, x := range v {
			b = put(b, x)
		}
		b = append(b, 0x18)
	default:
		panic("not a TLV value")
	}
	return b
}

func decode(b []byte) (any, error) {
	r := reader{b}
	f, end, err := r.next(0)
	if err != nil || end {
		return nil, errTLV
	}
	return f.value, nil
}

type reader struct{ rest []byte }

func (r *reader) take(n uint64) ([]byte, bool) {
	if n > uint64(len(r.rest)) {
		return nil, false
	}
	b := r.rest[:n]
	r.rest = r.rest[n:]
	return b, true
}

func (r *reader) number(width int) (uint64, bool) {
	b, ok := r.take(uint64(width))
	if !ok {
		return 0, false
	}
	var full [8]byte
	copy(full[:], b)
	return binary.LittleEndian.Uint64(full[:]), true
}

func (r *reader) next(depth int) (f field, end bool, err error) {
	control, ok := r.number(1)
	if !ok || depth > 16 {
		return f, false, errTLV
	}
	f.tag = -1
	width := []int{0, 1, 2, 4, 2, 4, 6, 8}[control>>5]
	tag, ok := r.number(width)
	if !ok {
		return f, false, errTLV
	}
	if control>>5 == 1 {
		f.tag = int(tag)
	}
	kind := byte(control & 0x1f)
	switch {
	case kind < 8:
		n, ok := r.number(1 << (kind & 3))
		if !ok {
			return f, false, errTLV
		}
		if f.value = n; kind < 4 {
			shift := 64 - 8<<(kind&3)
			f.value = int64(n<<shift) >> shift
		}
	case kind < 0x0a:
		f.value = kind == 9
	case kind < 0x0c:
		n, ok := r.number(4 << (kind & 1))
		if !ok {
			return f, false, errTLV
		}
		if f.value = math.Float64frombits(n); kind == 0x0a {
			f.value = float64(math.Float32frombits(uint32(n)))
		}
	case kind < 0x14:
		n, ok := r.number(1 << (kind & 3))
		if !ok {
			return f, false, errTLV
		}
		b, ok := r.take(n)
		if !ok {
			return f, false, errTLV
		}
		if f.value = b; kind < 0x10 {
			f.value = string(b)
		}
	case kind == 0x14:
	case kind < 0x18:
		inner := []field{}
		for {
			x, end, err := r.next(depth + 1)
			if err != nil {
				return f, false, err
			}
			if end {
				break
			}
			inner = append(inner, x)
		}
		switch kind {
		case 0x15:
			f.value = structure(inner)
		case 0x17:
			f.value = list(inner)
		default:
			all := make(array, len(inner))
			for i, x := range inner {
				all[i] = x.value
			}
			f.value = all
		}
	case kind == 0x18:
		return f, true, nil
	default:
		return f, false, errTLV
	}
	return f, false, nil
}

// at returns what is inside a structure or list under these tags, one below the other, or nil.
func at(v any, tags ...int) any {
	for _, tag := range tags {
		var inner []field
		switch x := v.(type) {
		case structure:
			inner = x
		case list:
			inner = x
		}
		v = nil
		for _, f := range inner {
			if f.tag == tag {
				v = f.value
				break
			}
		}
	}
	return v
}

func bytesAt(v any, tags ...int) []byte {
	b, _ := at(v, tags...).([]byte)
	return b
}

func textAt(v any, tags ...int) string {
	s, _ := at(v, tags...).(string)
	return s
}

func numberAt(v any, tags ...int) uint64 {
	n, _ := at(v, tags...).(uint64)
	return n
}

func yesAt(v any, tags ...int) bool {
	yes, _ := at(v, tags...).(bool)
	return yes
}
