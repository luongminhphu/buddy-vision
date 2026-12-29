package spoke

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// The hub decides which version runs here. The version before stays beside the program (".old"), for two reasons: a new
// one that does not work leads back to it without anybody going there, and when the hub itself goes back, this spoke can
// follow. Nothing older is kept, so a hub that somebody broke into cannot bring back an old hole.
//
// A new version is on trial until it has been connected for a while. It loses when it ends too often, or when it does not
// reach the hub although the one before does: if neither does, the network or the hub is away, which is no version's fault.
// Where nothing starts a program again when it ends, on Windows, the one before stays as a watcher meanwhile.

const (
	versionProven = 5 * time.Minute  // connected for so long
	versionLost   = 10 * time.Minute // without any connection
	versionStarts = 3                // fewer than maxStarts on a memory card, which would lead further back
	watchedEnv    = "BUDDY_WATCHED"
)

// turn is kept beside the program.
type turn struct {
	Trying string `json:"trying,omitempty"` // the checksum of the version on trial
	Starts int    `json:"starts,omitempty"`
	Before string `json:"before,omitempty"` // the checksum of the version that is kept
	Failed string `json:"failed,omitempty"` // the last one that led back
}

type versions struct {
	mu        sync.Mutex
	path      string // where the program belongs, whatever this process was started as
	own       string // the checksum of this one
	connected time.Time
	heard     time.Time
	gone      bool // the hub answers, it only doesn't want this spoke
	reaches   func(program string) bool
}

var running = sync.OnceValue(func() *versions {
	path := Program()
	own, _ := Sum(executable())
	return &versions{path: path, own: own, heard: time.Now(), reaches: func(program string) bool {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		return command(ctx, program, "check").Run() == nil
	}}
})

func executable() string { path, _ := os.Executable(); return path }

// Program is where the program belongs. A watcher runs as the one that is kept.
func Program() string { return strings.TrimSuffix(executable(), ".old") }

func (v *versions) old() string { return v.path + ".old" }

func (v *versions) read() (t turn) {
	raw, _ := os.ReadFile(filepath.Join(filepath.Dir(v.path), "version.json"))
	json.Unmarshal(raw, &t)
	return t
}

func (v *versions) save(t turn) error {
	raw, _ := json.Marshal(t)
	path := filepath.Join(filepath.Dir(v.path), "version.json")
	if err := writeFile(path+".new", strings.NewReader(string(raw)), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// writeFile returns when the file would outlast a power cut.
func writeFile(path string, from io.Reader, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, from)
	return errors.Join(err, f.Sync(), f.Close())
}

// start notes one more start. With back this version has lost, and the program at its place is the one before.
func (v *versions) start() (trying, back bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, end := range []string{".bad", ".gone"} {
		os.Remove(v.path + end)
	}
	t := v.read()
	if t.Trying == "" {
		return false, false
	}
	if t.Trying != v.own { // it led back, or never came into place
		t.Trying, t.Starts = "", 0
		if t.Before == v.own {
			t.Before = ""
		}
		if err := v.save(t); err != nil {
			slog.Error("version", "err", err)
		}
		return false, false
	}
	t.Starts++
	if err := v.save(t); err != nil {
		slog.Error("version", "err", err)
	}
	if t.Failed == t.Trying || t.Starts > versionStarts {
		if err := v.goBack(t); err != nil {
			slog.Error("this version ends too often, and the one before can't take over", "err", err)
			return true, false
		}
		return false, true
	}
	return true, false
}

// goBack puts the version before in its place. What failed is written first, so a power cut on the way loses nothing.
func (v *versions) goBack(t turn) error {
	if sum, err := Sum(v.old()); err != nil || sum != t.Before {
		return fmt.Errorf("the version before is damaged: %v", err)
	}
	t.Failed = t.Trying
	if err := v.save(t); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Rename(v.old(), v.path); err != nil {
			return err
		}
	} else { // a running program can only be renamed
		if err := os.Rename(v.path, v.path+".bad"); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(v.old(), v.path); err != nil {
			os.Rename(v.path+".bad", v.path)
			return err
		}
	}
	return v.save(turn{Failed: t.Failed})
}

// judge says how the trial stands: "" goes on, "stays" and "lost" end it.
func (v *versions) judge(now time.Time) string {
	v.mu.Lock()
	connected, heard, gone := v.connected, v.heard, v.gone
	v.mu.Unlock()
	switch {
	case !connected.IsZero():
		if now.Sub(connected) >= versionProven {
			return "stays"
		}
	case !gone && now.Sub(heard) >= versionLost && v.reaches(v.old()):
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.connected.IsZero() { // it may have come while the other one was asked
			return "lost"
		}
	}
	return ""
}

func (v *versions) stays() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	t := v.read()
	slog.Info("this version works and stays")
	return v.save(turn{Before: t.Before})
}

// online is told whenever a connection to the hub begins or ends.
func (v *versions) online(yes bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.heard, v.connected = time.Now(), time.Time{}
	if yes {
		v.connected, v.gone = v.heard, false
	}
}

func (v *versions) unwanted() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.gone = true
}

// take puts the next version in the place of this one, on trial.
func (v *versions) take(next, sum string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	was := v.read()
	if err := v.save(turn{Trying: sum, Before: v.own}); err != nil {
		return err
	}
	if err := swap(next, v.path); err != nil {
		return errors.Join(err, v.save(turn{Failed: was.Failed}))
	}
	return nil
}

// bring copies the version that is kept, when it is still whole.
func (v *versions) bring(to, sum string) error {
	f, err := os.Open(v.old())
	if err != nil {
		return err
	}
	defer f.Close()
	if err := writeFile(to, f, 0o755); err != nil {
		return err
	}
	if got, err := Sum(to); err != nil || got != sum {
		return fmt.Errorf("the version before is damaged: %v", err)
	}
	return nil
}

// swap keeps what was there as ".old".
func swap(next, path string) error {
	old := path + ".old"
	if err := os.Remove(old); err != nil && !os.IsNotExist(err) { // it runs, on Windows
		os.Remove(path + ".gone")
		if err := os.Rename(old, path+".gone"); err != nil {
			return err
		}
	}
	if runtime.GOOS != "windows" && os.Link(path, old) == nil { // this way there is a program at every moment
		return os.Rename(next, path)
	}
	if err := os.Rename(path, old); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(next, path); err != nil {
		os.Rename(old, path)
		return err
	}
	return nil
}

// Trial begins or goes on with the trial of this version. With again the program in its place has to be started, and this
// process has nothing more to do. Call it as early as possible.
func Trial() (again bool) {
	v := running()
	watched := os.Getenv(watchedEnv) != ""
	os.Unsetenv(watchedEnv)                                                // it is about this process alone
	if runtime.GOOS == "windows" && !watched && v.read().Trying == v.own { // the computer was started again meanwhile
		return true
	}
	trying, back := v.start()
	if back {
		slog.Error("this version ended too often. Back to the one before")
		return true
	}
	if !trying {
		return false
	}
	go func() {
		defer Caught()
		for {
			time.Sleep(15 * time.Second)
			switch v.judge(time.Now()) {
			case "stays":
				if err := v.stays(); err != nil {
					slog.Error("version", "err", err)
					continue
				}
				return
			case "lost":
				v.mu.Lock()
				err := v.goBack(v.read())
				v.mu.Unlock()
				if err == nil {
					slog.Error("this version does not reach the hub, the one before does. Back to that one")
					err = Restart(v.path)
				}
				slog.Error("version", "err", err)
				return
			}
		}
	}()
	return false
}

// StartAgain starts what is in the program's place now. A version on trial gets a watcher where it needs one.
func StartAgain() error {
	v := running()
	if t := v.read(); runtime.GOOS == "windows" && t.Trying != "" {
		if err := command(context.Background(), v.old(), "watch").Start(); err == nil {
			os.Exit(0)
		}
		os.Setenv(watchedEnv, "1") // without a watcher then
	}
	return Restart(v.path)
}

// Watch starts the version on trial again whenever it ends, until the trial is over. This process is the version before.
func Watch(ctx context.Context) error {
	v := running()
	for {
		cmd := command(context.Background(), v.path, "run")
		cmd.Env = append(os.Environ(), watchedEnv+"=1")
		ended := make(chan struct{})
		if err := cmd.Start(); err != nil {
			slog.Error("the new version does not start", "err", err)
			if err := v.goBack(v.read()); err != nil {
				return err
			}
			return Restart(v.path)
		}
		go func() { cmd.Wait(); close(ended) }()
		for over := false; !over; {
			select {
			case <-ended:
				over = true
			case <-time.After(5 * time.Second):
			case <-ctx.Done():
				return ctx.Err()
			}
			if v.read().Trying == "" {
				return nil // it stays, or the one before was started again
			}
		}
		select {
		case <-time.After(watchPause):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

var watchPause = 5 * time.Second
