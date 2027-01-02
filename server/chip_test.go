package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The server sees the chip, fetches its files from the maker, and tells how it does.
func TestChip(t *testing.T) {
	a := testApp(t)
	cards, lent, rest, files, hub := chipCards, chipLent, chipRest, chipFiles, hubDir
	t.Cleanup(func() { chipCards, chipLent, chipRest, chipFiles, hubDir = cards, lent, rest, files, hub })
	root := t.TempDir()
	chipCards, chipLent, chipRest, hubDir = filepath.Join(root, "pci"), filepath.Join(root, "vfio"), time.Hour, filepath.Join(root, "hub")
	put := func(path, text string) {
		t.Helper()
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("hub/state.json", "{}")

	var broken atomic.Bool
	var asked atomic.Int32
	maker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if w.Write([]byte("made by the maker")); broken.Load() {
			w.Write([]byte("!"))
		}
	}))
	t.Cleanup(maker.Close)
	sum := sha256.Sum256([]byte("made by the maker"))
	chipFiles = []chipFile{{"a", maker.URL, hex.EncodeToString(sum[:]), 17}, {"b", maker.URL, hex.EncodeToString(sum[:]), 17}}

	var mu sync.Mutex
	says := chipSeen{State: "works"}
	say := func(x chipSeen) { mu.Lock(); says = x; mu.Unlock() }
	a.people.prepare()
	a.people.open = func(context.Context) (sceneReader, func(), error) {
		return func([]byte, byte, byte) (sceneSeen, error) {
			mu.Lock()
			defer mu.Unlock()
			return sceneSeen{Chip: says}, nil
		}, func() {}, nil
	}
	tokens := map[role]string{}
	for _, m := range []role{admin, operator} {
		a.store.putUser("google", string(m)+"@x.vn", m)
		u, err := a.store.signIn("google", string(m)+"@x.vn", string(m), string(m))
		if err != nil {
			t.Fatal(err)
		}
		tokens[m], _ = a.store.createSession(u.ID)
	}
	p := newPhone(t, a)
	call := func(method, path string) (code int, v chipView) {
		t.Helper()
		code, body := p.api(method, path, tokens[admin], nil)
		json.Unmarshal([]byte(body), &v)
		return code, v
	}
	for _, x := range [][2]string{{"GET", "/api/chip"}, {"POST", "/api/chip/try"}} {
		if code, _ := p.api(x[0], x[1], tokens[operator], nil); code != http.StatusForbidden {
			t.Error("an operator may", x, code)
		}
	}
	expect := func(state, problem string) {
		t.Helper()
		var v chipView
		for range 100 {
			if _, v = call("GET", "/api/chip"); v.State == state && v.Problem == problem {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("%+v, not %s %q", v, state, problem)
	}

	expect("none", "")
	put("pci/1/vendor", "0x14e4\n")
	put("pci/2/vendor", "0x1e60\n")
	put("pci/2/device", "0x45c4\n")
	expect("other", "")
	put("pci/2/device", "0x2864\n")
	put("vfio/vfio0", "") // of another card
	expect("kept", "")
	put("pci/2/vfio-dev/vfio3/dev", "")
	put("vfio/vfio3", "")

	broken.Store(true)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { a.watchChip(ctx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	expect("failed", errChipMoved.Error())
	if left, _ := os.ReadDir(filepath.Join(hubDir, "chip")); len(left) != 0 {
		t.Fatal("a wrong file was kept", left)
	}
	broken.Store(false)
	again := func() {
		t.Helper()
		if code, _ := call("POST", "/api/chip/try"); code != http.StatusNoContent {
			t.Fatal(code)
		}
	}
	again()
	expect("works", "")
	before := asked.Load()
	put("hub/chip/b", "damaged")
	say(chipSeen{"failed", "the AI chip stopped because it is too hot"})
	again()
	expect("failed", chipFailures[0].words)
	if n := asked.Load() - before; n != 1 {
		t.Fatal("asked the maker", n, "times for one damaged file")
	}
	a.people.mu.Lock()
	open := a.people.open
	a.people.open = func(context.Context) (sceneReader, func(), error) { return nil, nil, os.ErrNotExist }
	a.people.mu.Unlock()
	again()
	expect("failed", chipFailures[4].words)
	a.people.mu.Lock()
	a.people.open = open
	a.people.mu.Unlock()
	maker.Close()
	os.Remove(filepath.Join(hubDir, "chip", "a"))
	again()
	expect("failed", errChipOffline.Error())
}
