package matter

import (
	"context"
	"crypto/elliptic"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke/matter/trydevices"
)

// follower keeps what a plug says.
type follower struct{ on chan any }

func (f follower) Plan(map[Attribute]any) []Attribute { return []Attribute{{1, 6, 0}} }
func (f follower) Gone()                              {}
func (f follower) Told(v map[Attribute]any) bool {
	f.on <- v[Attribute{1, 6, 0}]
	return false
}

func (f follower) wait(t *testing.T, want bool) {
	t.Helper()
	select {
	case v := <-f.on:
		if v != want {
			t.Error("told", v, "instead of", want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("not told")
	}
}

// timed gives one of the commands about sharing, which must follow an announcement.
func timed(t *testing.T, s *session, command uint64, fields structure) any {
	t.Helper()
	e, err := s.exchange()
	if err != nil {
		t.Fatal(err)
	}
	defer e.close()
	m, err := e.ask(t.Context(), interaction, 10, encode(structure{{0, uint64(5000)}, {revisionTag, uint64(revision)}}))
	if v, err := answered(m, err, opAnswer); err != nil || numberAt(v, 0) != 0 {
		t.Fatal(v, err)
	}
	m, err = e.ask(t.Context(), interaction, opInvoke, encode(structure{{0, false}, {1, true},
		{2, array{structure{{0, list{{0, uint64(0)}, {1, uint64(0x3c)}, {2, command}}}, {1, fields}}}}, {revisionTag, uint64(revision)}}))
	v, err := answered(m, err, opInvoked)
	all, _ := at(v, 1).(array)
	if err != nil || len(all) != 1 {
		t.Fatal(v, err)
	}
	return all[0]
}

// share opens a device for one more app, as the app of its maker does, and returns the code for that.
func share(t *testing.T, s *session, passcode uint32) string {
	t.Helper()
	const finder, rounds = 3 << 10, 1000 // the discriminator
	salt := random(16)
	secret, _ := pbkdf2.Key(sha256.New, string(binary.LittleEndian.AppendUint32(nil, passcode)), salt, rounds, 80)
	order := elliptic.P256().Params().N
	w0, w1 := new(big.Int).SetBytes(secret[:40]), new(big.Int).SetBytes(secret[40:])
	w0.Mod(w0, order)
	x, y := elliptic.P256().ScalarBaseMult(w1.Mod(w1, order).FillBytes(make([]byte, 32)))
	proof := append(w0.FillBytes(make([]byte, 32)), point{x, y}.bytes()...)
	timed(t, s, 2, structure{}) // whatever is still open is closed first
	if v := timed(t, s, 0, structure{{0, uint64(180)}, {1, proof}, {2, uint64(finder)}, {3, uint64(rounds)}, {4, salt}}); numberAt(v, 1, 1, 0) != 0 {
		t.Fatal(v)
	}
	digits := fmt.Sprintf("%d%05d%04d", finder>>10, uint32(finder>>8&3)<<14|passcode&0x3fff, passcode>>14)
	for i := range 10 {
		if _, err := parseCode(fmt.Sprint(digits, i)); err == nil {
			return fmt.Sprint(digits, i)
		}
	}
	t.Fatal("no code")
	return ""
}

// A device in two homes at once, as when Apple Home shares it with this app.
func TestShared(t *testing.T) {
	d := trydevices.Start(t, "shared")
	ctx := t.Context()
	open := func() *Controller {
		f, err := NewFabric()
		if err != nil {
			t.Fatal(err)
		}
		c, err := Open(f)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		return c
	}
	first, second := open(), open()
	add := func(c *Controller, code string, id uint64) Node {
		t.Helper()
		start := time.Now()
		n, err := c.Add(ctx, code, id)
		if err != nil {
			t.Fatal(err)
		}
		t.Log("added in", time.Since(start).Round(time.Millisecond))
		return n
	}
	follow := func(c *Controller, n Node) follower {
		c.Have([]Node{n})
		f := follower{make(chan any, 10)}
		ctx, stop := context.WithCancel(ctx)
		t.Cleanup(stop)
		go c.Follow(ctx, n, f)
		f.wait(t, false)
		return f
	}
	n := add(first, d.Codes["shared"], 20)
	a := follow(first, n)
	code := share(t, first.session(20), 31415926)
	if _, err := second.Add(ctx, code[:1]+string("1234567890"[code[1]-'0'])+code[2:], 30); !errors.Is(err, ErrCode) {
		t.Error("a mistyped code:", err)
	}
	m := add(second, code, 30)
	b := follow(second, m)
	if err := second.Command(ctx, 30, 1, 6, 1); err != nil {
		t.Fatal(err)
	}
	a.wait(t, true)
	b.wait(t, true)

	if _, err := second.Add(ctx, share(t, first.session(20), 27182818), 31); !errors.Is(err, ErrAlready) {
		t.Error("added twice:", err)
	}
	// After a restored backup the device still knows this fabric, but this app has forgotten the device.
	second.Have(nil)
	again := add(second, share(t, first.session(20), 16180339), 32)
	if again.Index == n.Index {
		t.Error("took the place of the other app")
	}
	second.Have([]Node{again})
	if err := second.Remove(ctx, 32); err != nil {
		t.Error(err)
	}
	if err := first.Command(ctx, 20, 1, 6, 0); err != nil {
		t.Error("the other app lost the device:", err)
	}
	a.wait(t, false)
}
