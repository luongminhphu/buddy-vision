package matter

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/netip"
	"reflect"
	"testing"
	"time"
)

func TestCode(t *testing.T) {
	for text, want := range map[string]code{
		"34970112332": {20202021, 15, true}, "3497-011-2332": {20202021, 15, true}, " mt:-24J0AFN00KA0648G00": {20202021, 3840, false},
	} {
		if got, err := parseCode(text); err != nil || got != want {
			t.Error(text, got, err)
		}
	}
	for _, text := range []string{"", "34970112323", "3497011233", "349701123321", "00000000000", "MT:", "MT:-24J0AFN00KA0648G0", "MT:!!!!!", "HELLO", "94970112332"} {
		if got, err := parseCode(text); err == nil {
			t.Error(text, "taken as", got)
		}
	}
	if c := (code{0, 15, true}); !c.finds(3840) || c.finds(3583) {
		t.Error("short discriminator")
	}
}

func TestTLV(t *testing.T) {
	v := structure{{1, uint64(300)}, {2, []byte("ab")}, {3, list{{-1, "x"}, {255, true}}}, {4, array{uint64(1), nil, false, structure{}}}, {5, uint64(1) << 40}, {6, bytes.Repeat([]byte{7}, 300)}}
	got, err := decode(encode(v))
	if err != nil || !reflect.DeepEqual(got, v) {
		t.Fatal(got, err)
	}
	if n, _ := decode([]byte{0x01, 0x9c, 0xff}); n != int64(-100) {
		t.Error("below zero:", n)
	}
	if n, _ := decode([]byte{0x0a, 0, 0, 0xc0, 0x3f}); n != 1.5 {
		t.Error("with a fraction:", n)
	}
	if numberAt(v, 3, 255) != 0 || !yesAt(v, 3, 255) || textAt(v, 9, 9) != "" {
		t.Error("at")
	}
}

func FuzzDecode(f *testing.F) {
	f.Add(encode(structure{{1, uint64(300)}, {3, array{"x", nil}}}))
	f.Add(bytes.Repeat([]byte{0x15}, 100))
	f.Add([]byte{0x13, 255, 255, 255, 255, 255, 255, 255, 255})
	f.Fuzz(func(t *testing.T, b []byte) {
		decode(b)
	})
}

// That it is the right cipher shows against real devices. Here: nothing that was changed on the way is let through.
func TestCCM(t *testing.T) {
	c, nonce := newCCM(bytes.Repeat([]byte{1}, 16)), bytes.Repeat([]byte{2}, nonceSize)
	for _, n := range []int{0, 1, 15, 16, 17, 1200} {
		plain := bytes.Repeat([]byte{3}, n)
		sealed := c.seal(nonce, plain, []byte("about"))
		if got, err := c.open(nonce, sealed, []byte("about")); err != nil || !bytes.Equal(got, plain) {
			t.Error(n, err)
		}
		for i := range sealed {
			sealed[i] ^= 1
			if _, err := c.open(nonce, sealed, []byte("about")); err == nil {
				t.Error("changed at", i, "and taken")
			}
			sealed[i] ^= 1
		}
		if _, err := c.open(nonce, sealed, []byte("abouT")); err == nil {
			t.Error("another header was taken")
		}
	}
}

func FuzzAnswers(f *testing.F) {
	packet := ask([]record{{name: pairable, kind: typePTR}})
	packet[2], packet[7] = 0x84, 1
	f.Add(append(packet, 0xc0, 12, 0, typePTR, 0, 1, 0, 0, 0, 9, 0, 4, 1, 'x', 0xc0, 12))
	f.Add(append(packet[:12:12], 0xc0, 12))
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, r := range answers(b) {
			missing(answers(b), r.name)
			placeOf(answers(b), r.name)
		}
	})
}

// Anybody in the network can send anything to the port.
func FuzzReceive(f *testing.F) {
	c := &transport{sessions: map[uint16]*session{}, guests: map[uint64]*session{}}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		f.Fatal(err)
	}
	c.conn = conn
	s := c.guest(nil, pace{time.Second, time.Second})
	delete(c.guests, s.me)
	c.guests[7] = s
	x, _ := s.exchange()
	f.Add([]byte{1, 0, 0, 0, 1, 0, 0, 0, 7, 0, 0, 0, 0, 0, 0, 0, 4, opStatus, byte(x.id), byte(x.id >> 8), 0, 0, 1, 2, 3})
	f.Fuzz(func(t *testing.T, b []byte) {
		c.receive(b, netip.MustParseAddrPort("127.0.0.1:9"))
		select {
		case m := <-x.in:
			expect(m, nil, 0x21)
			answered(m, nil, opReport)
		default:
		}
	})
}

// TestBusyNetwork is about answers that still arrive while a search is ending; the race detector judges it.
func TestBusyNetwork(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: group4, Port: mdnsPort})
	if err != nil {
		t.Skip("no network here:", err)
	}
	defer conn.Close()
	go func() {
		for n := 0; ctx.Err() == nil; n++ {
			b := ask(nil)
			b[2], b[7] = 0x84, 1 // an answer, with one record
			b = append(b, 8)
			b = fmt.Appendf(b, "%08d", n)
			conn.Write(append(b, 0, 0, typeA, 0, 1, 0, 0, 0, 9, 0, 4, 192, 0, 2, 1))
		}
	}()
	for range 50 {
		short, done := context.WithTimeout(ctx, time.Second)
		found := search(short, func([]record) []record { return nil }, func(known []record) bool { return len(known) > 5 })
		done()
		if len(found) == 0 {
			t.Skip("multicast doesn't come back here")
		}
	}
}
