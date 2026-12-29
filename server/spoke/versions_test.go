package spoke

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestMain is also the program that TestVersionThatEnds puts in place: a copy of this very test, with a word behind it.
func TestMain(m *testing.M) {
	if os.Getenv("BUDDY_TEST_PROGRAM") == "" {
		os.Exit(m.Run())
	}
	watchPause = 50 * time.Millisecond
	raw, _ := os.ReadFile(executable())
	switch os.Args[1] {
	case "watch":
		if err := Watch(context.Background()); err != nil {
			os.Exit(1)
		}
	case "run":
		if Trial() {
			StartAgain()
			os.Exit(1)
		}
		note := "good"
		if bytes.HasSuffix(raw, []byte("BAD")) {
			note = "bad"
		}
		f, _ := os.OpenFile(filepath.Join(filepath.Dir(executable()), "ran.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		fmt.Fprint(f, note+" ")
		f.Close()
		if note == "bad" {
			os.Exit(3)
		}
	}
	os.Exit(0)
}

// A new version ends as soon as it starts. The one before runs again, with nobody near.
func TestVersionThatEnds(t *testing.T) {
	dir := t.TempDir()
	path, next := filepath.Join(dir, "buddy-spoke"), filepath.Join(dir, "next")
	if runtime.GOOS == "windows" {
		path, next = path+".exe", next+".exe"
	}
	raw, err := os.ReadFile(executable())
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(path, raw, 0o755)
	os.WriteFile(next, append(raw, "BAD"...), 0o755)
	good, _ := Sum(path)
	bad, _ := Sum(next)
	v := &versions{path: path, own: good}
	if err := v.take(next, bad); err != nil {
		t.Fatal(err)
	}
	if now, _ := Sum(path); now != bad {
		t.Fatal("the new one is not in place")
	}
	t.Setenv("BUDDY_TEST_PROGRAM", "1")
	ran := func() string { raw, _ := os.ReadFile(filepath.Join(dir, "ran.txt")); return string(raw) }
	want := "bad bad bad good "
	for start := time.Now(); ran() != want && time.Since(start) < 30*time.Second; time.Sleep(50 * time.Millisecond) {
		if runtime.GOOS != "windows" || ran() == "" { // systemd starts it again, on Windows only its watcher does
			command(t.Context(), path, "run").Run()
		}
		if runtime.GOOS == "windows" {
			for time.Since(start) < 30*time.Second && ran() != want {
				time.Sleep(50 * time.Millisecond)
			}
		}
	}
	if got := ran(); got != want {
		t.Errorf("ran %q, want %q", got, want)
	}
	if now, _ := Sum(path); now != good {
		t.Error("the version before is not back in its place")
	}
	if got := v.read(); got != (turn{Failed: bad}) {
		t.Errorf("%+v", got)
	}
	time.Sleep(300 * time.Millisecond) // the folder can go once they all ended
}

func TestTrialOfAVersion(t *testing.T) {
	now := time.Now()
	for name, c := range map[string]*struct {
		v       versions
		reaches bool // the version before
		want    string
	}{
		"just begun":                    {versions{heard: now.Add(-time.Minute)}, true, ""},
		"connected a moment ago":        {versions{heard: now, connected: now.Add(-time.Minute)}, true, ""},
		"connected for a while":         {versions{connected: now.Add(-6 * time.Minute)}, true, "stays"},
		"only this one is cut off":      {versions{heard: now.Add(-11 * time.Minute)}, true, "lost"},
		"the internet is away":          {versions{heard: now.Add(-24 * time.Hour)}, false, ""},
		"an admin locked or removed it": {versions{heard: now.Add(-24 * time.Hour), gone: true}, true, ""},
	} {
		c.v.reaches = func(string) bool { return c.reaches }
		if got := c.v.judge(now); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestVersionsBesideEachOther(t *testing.T) {
	dir := t.TempDir()
	path, next := filepath.Join(dir, "p"), filepath.Join(dir, "p.new")
	put := func(text string) string { os.WriteFile(next, []byte(text), 0o700); sum, _ := Sum(next); return sum }
	is := func(want string) {
		t.Helper()
		if got, _ := os.ReadFile(path); string(got) != want {
			t.Errorf("%s runs, want %s", got, want)
		}
	}
	one := put("1")
	os.Rename(next, path)
	at := func(own string) *versions { return &versions{path: path, own: own} }
	two := put("2")
	if err := at(one).take(next, two); err != nil {
		t.Fatal(err)
	}
	is("2")
	v := at(two)
	if trying, back := v.start(); !trying || back {
		t.Error("no trial")
	}
	if err := v.stays(); err != nil {
		t.Fatal(err)
	}
	if trying, _ := v.start(); trying || v.read() != (turn{Before: one}) {
		t.Errorf("still on trial: %+v", v.read())
	}

	// The hub goes back, and the version is still here.
	if err := v.bring(next, one); err != nil {
		t.Fatal(err)
	}
	if v.bring(next+"x", two) == nil {
		t.Error("another version than the one that was asked for")
	}
	if err := v.take(next, one); err != nil {
		t.Fatal(err)
	}
	is("1")
	if got := v.read(); got.Trying != one || got.Before != two {
		t.Errorf("%+v", got)
	}

	// The power went away between the note and the change of place.
	v.save(turn{Trying: "never came", Before: one})
	if trying, back := at(one).start(); trying || back || v.read() != (turn{}) {
		t.Errorf("%+v", v.read())
	}

	// A version that is kept and damaged takes nobody's place.
	three := put("3")
	at(one).take(next, three)
	os.WriteFile(path+".old", []byte("?"), 0o700)
	v = at(three)
	for range versionStarts + 2 {
		if _, back := v.start(); back {
			t.Error("went back to a damaged one")
		}
	}
	is("3")

	// An installation begins anew.
	put("4")
	if err := Replace(next, path); err != nil || v.read() != (turn{}) {
		t.Errorf("%v %+v", err, v.read())
	}
	if _, err := os.Stat(path + ".old"); err == nil {
		t.Error("the old one is still there")
	}
}
