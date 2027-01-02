package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBuddyOSUpdatesItself(t *testing.T) {
	oldDoor, oldImages, oldSelf, oldRest, oldProof, oldUpdates, oldSocket := osDoor, osImages, osSelf, osRest, osProof, updateDir, socketDir
	t.Cleanup(func() {
		osDoor, osImages, osSelf, osRest, osProof, updateDir, socketDir = oldDoor, oldImages, oldSelf, oldRest, oldProof, oldUpdates, oldSocket
	})
	t.Setenv("HOME", t.TempDir())
	if err := prepareBuddyOS(); err != nil {
		t.Fatal(err)
	}
	osDoor, osRest, osProof = filepath.Join(t.TempDir(), "init"), 0, 3*time.Second
	door, err := net.Listen("unix", osDoor)
	if err != nil {
		t.Fatal(err)
	}
	defer door.Close()
	var mu sync.Mutex
	running, failed, trial, asked, installed, refuses := "s100", "", false, []string{}, "", ""
	go func() {
		for {
			c, err := door.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			line = strings.TrimSpace(line)
			mu.Lock()
			said := "ok"
			switch what, more, _ := strings.Cut(line, " "); what {
			case "state":
				said = fmt.Sprintf("ok running=%s trial=%v waiting= failed=%s", running, trial, failed)
			case "install":
				raw, _ := os.ReadFile(more)
				if refuses != "" {
					said = "error " + refuses
					break
				}
				installed = string(raw)
				asked = append(asked, what)
			case "restart":
				if _, err := os.Stat(filepath.Join(updateDir, "system")); err == nil {
					t.Error("the download is still there at the restart")
				}
				asked = append(asked, what)
			case "keep":
				trial = false
				fallthrough
			default:
				asked = append(asked, what)
			}
			mu.Unlock()
			fmt.Fprintln(c, said)
			c.Close()
		}
	}()
	image := strings.Repeat("a whole system ", 200_000)
	sum := sha256.Sum256([]byte(image))
	served := image
	fetched := 0
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/about-") {
			writeJSON(w, 200, newSystem{ID: 200, Commit: "abc", Size: int64(len(image)), Sum: hex.EncodeToString(sum[:]), Changes: []string{"one\nthing"}, Releases: []byte(`[]`)})
			return
		}
		fetched++
		w.Write([]byte(served))
	}))
	defer web.Close()
	osImages = web.URL

	if _, err := lookForSystem(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s := readUpdate(time.Now()); !s.Installed || s.Running != 100 || s.Latest != 200 || len(s.Changes) != 1 || s.Silent {
		t.Errorf("an admin sees %+v", s)
	}
	for why, bad := range map[string]string{"changed": image[1:] + "x", "short": image[:1000], "long": image + "more"} {
		served = bad
		updateSystem(t.Context())
		if s := readUpdate(time.Now()); s.Phase != "failed" || s.Reason != updateFailures["network"] || len(asked) > 0 {
			t.Errorf("%s: %+v, init was asked for %v", why, s, asked)
		}
		if _, err := os.Stat(filepath.Join(updateDir, "system")); err == nil {
			t.Errorf("%s: it is left behind", why)
		}
	}
	served = image
	for why, want := range map[string]string{"no room: 37 MB more is needed": "room", "the disk did not keep the new system": "build"} {
		refuses = why
		updateSystem(t.Context())
		s := readUpdate(time.Now())
		detail := map[string]string{"room": "Còn thiếu 37 MB."}[want]
		if s.Phase != "failed" || s.Reason != updateFailures[want] || s.detail != detail || english(s.Reason) == s.Reason || detail != "" && english(detail) != "37 MB more is needed." {
			t.Errorf("%s: %+v", why, s)
		}
	}
	refuses = ""

	// Too little room: nothing is fetched, and what an earlier try left is gone.
	left := filepath.Join(updateDir, "system")
	free, oldFree := int64(256<<20), osFree
	defer func() { osFree = oldFree }()
	osFree = func(string) (int64, bool) { return free, true }
	before := fetched
	os.WriteFile(left, []byte("part"), 0o600)
	updateSystem(t.Context())
	if s := readUpdate(time.Now()); s.Reason != updateFailures["room"] || s.detail != "Còn thiếu 6 MB." || fetched != before || len(asked) > 0 {
		t.Errorf("%+v, %d fetched, init was asked for %v", s, fetched-before, asked)
	}
	if _, err := os.Stat(left); err == nil {
		t.Error("the leftover stays")
	}
	// A second hub asking again says nothing new.
	writeState("status", "phase=failed\nreason=room 6\nat=5\n")
	os.WriteFile(filepath.Join(updateDir, "ask", "update"), []byte(askedByItself), 0o600)
	updateSystem(t.Context())
	if s := readUpdate(time.Now()); s.At != 5 || fetched != before {
		t.Errorf("%+v, %d fetched", s, fetched-before)
	}
	free += 6 << 20
	os.WriteFile(left, []byte("part"), 0o600)
	gone, cancelled := context.WithCancel(t.Context())
	cancelled()
	watchSystem(gone)
	if _, err := os.Stat(left); err == nil {
		t.Error("the leftover stays after a start")
	}
	os.WriteFile(filepath.Join(updateDir, "ask", "update"), nil, 0o600)
	updateSystem(t.Context())
	if s := readUpdate(time.Now()); s.Phase != "restarting" || installed != image || strings.Join(asked, " ") != "install restart" {
		t.Fatalf("%+v, init was asked for %v", s, asked)
	}

	// It starts, is well only after a while, and stays.
	asked, running, trial = nil, "s200", true
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	osSelf = func(context.Context) error { return errors.New("not yet") }
	settleSystem(ctx)
	cancel()
	if len(asked) > 0 {
		t.Fatalf("kept though it is not well: %v", asked)
	}
	calls := 0
	osSelf = func(context.Context) error { // once more it is not
		if calls++; calls == 2 {
			return errors.New("not for long")
		}
		return nil
	}
	settleSystem(t.Context())
	if calls < 5 {
		t.Errorf("kept after %d answers", calls)
	}
	if s := readUpdate(time.Now()); s.Phase != "done" || strings.Join(asked, " ") != "keep" {
		t.Errorf("%+v, init was asked for %v", s, asked)
	}

	// Another did not work, and the old one is back.
	writeState("tried", "system=s300\n")
	settleSystem(t.Context())
	if s := readUpdate(time.Now()); s.Phase != "failed" || s.Reason != updateFailures["back"] {
		t.Errorf("%+v", s)
	}
	// A second hub follows the leader's version by itself, but not to one that has just failed here. An admin may.
	asked, running, failed = nil, "s100", "s200"
	for _, who := range []string{askedByItself, ""} {
		os.WriteFile(filepath.Join(updateDir, "ask", "update"), []byte(who), 0o600)
		updateSystem(t.Context())
		if tried := len(asked) > 0; tried != (who == "") {
			t.Errorf("asked %q, and init for %v", who, asked)
		}
	}
	tellUpdate("failed", "back", 0)
	os.Remove(filepath.Join(updateDir, "state", "tried"))
	settleSystem(t.Context()) // and an ordinary start says nothing new
	if s := readUpdate(time.Now()); s.Reason != updateFailures["back"] {
		t.Errorf("%+v", s)
	}
}

// What init goes by: any answer says that the server is there, and none for long says that it stands still.
func TestAliveOnlyWhileItAnswers(t *testing.T) {
	hang := make(chan struct{})
	var stands atomic.Bool
	web := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if stands.Load() {
			<-hang
		}
		w.WriteHeader(http.StatusServiceUnavailable) // as when the database is away
	}))
	defer web.Close()
	defer close(hang)
	old := osBeat
	defer func() { osBeat = old }()
	osBeat = 10 * time.Millisecond
	file := filepath.Join(t.TempDir(), "alive")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { tellAlive(ctx, web.URL, file); close(done) }()
	defer func() { cancel(); <-done }()
	wrote := func() time.Time {
		info, err := os.Stat(file)
		if err != nil {
			return time.Time{}
		}
		return info.ModTime()
	}
	for end := time.Now().Add(5 * time.Second); wrote().IsZero(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it never said that it is alive")
		}
	}
	stands.Store(true)
	time.Sleep(200 * time.Millisecond)
	last := wrote()
	time.Sleep(200 * time.Millisecond)
	if !wrote().Equal(last) {
		t.Fatal("it says that it is alive while nothing answers")
	}
}

func TestReaderThatStandsStillIsEnded(t *testing.T) {
	old := readerStuck
	defer func() { readerStuck = old }()
	readerStuck = 100 * time.Millisecond
	send, stop, err := startReader(t.Context(), "sleep", "60")
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	began := time.Now()
	var into any
	if err := send(nil, []byte("a picture"), &into); err == nil || time.Since(began) > 5*time.Second {
		t.Fatal("not ended:", err, time.Since(began))
	}
}
