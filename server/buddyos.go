package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// On Buddy OS there is no helper beside the app, as deploy/docker/updater.sh is: the app downloads the whole new system, and
// hands it to the program that started it (os/init). That one writes it beside the running one, tries it, and goes back by
// itself when the app does not say within its time that all is well. The folder in between stays the same as on Docker, so the
// rest of the app, and the second hub, know no difference.

// Tests replace these.
var (
	osDoor   = "/run/buddy/init"
	osImages = cmp.Or(os.Getenv("BV_OS_IMAGES"), "https://github.com/luongminhphu/buddy-vision/releases/download/buddy-os")
	osWeb    = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 20 * time.Second, ResponseHeaderTimeout: time.Minute}}
	osSelf   = wellHere
	osFree   = spoke.Free
	osProof  = 2 * time.Minute // for so long without a break before a new system stays
	osRest   = 3 * time.Second // so that open pages hear of the restart before the server is gone
	osBeat   = 10 * time.Second
)

func onBuddyOS() bool {
	_, err := os.Stat(osDoor)
	return err == nil
}

// prepareBuddyOS gives the app the folder that the updater makes elsewhere.
func prepareBuddyOS() error {
	updateDir, socketDir, zigbeeDir = filepath.Join(os.Getenv("HOME"), "update"), "/run/db", filepath.Join(os.Getenv("HOME"), "zigbee")
	return errors.Join(os.MkdirAll(zigbeeDir, 0o700), os.MkdirAll(filepath.Join(updateDir, "ask"), 0o700), os.MkdirAll(filepath.Join(updateDir, "state"), 0o700))
}

// notDone is init's own word why not.
type notDone string

func (e notDone) Error() string { return string(e) }

func askInit(line string) (string, error) {
	c, err := net.DialTimeout("unix", osDoor, 5*time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(15 * time.Minute)) // it writes a whole system to a memory card, and reads it again
	if _, err := io.WriteString(c, line+"\n"); err != nil {
		return "", err
	}
	raw, err := io.ReadAll(io.LimitReader(c, 4096))
	if err != nil {
		return "", err
	}
	said := strings.TrimSpace(string(raw))
	if rest, ok := strings.CutPrefix(said, "ok"); ok {
		return strings.TrimSpace(rest), nil
	}
	if said == "" {
		return "", io.ErrUnexpectedEOF
	}
	return "", notDone(strings.TrimPrefix(said, "error "))
}

// systemState is what init says: running=s7 trial=false waiting= failed=
func systemState() (map[string]string, error) {
	said, err := askInit("state")
	state := map[string]string{}
	for word := range strings.FieldsSeq(said) {
		key, value, _ := strings.Cut(word, "=")
		state[key] = value
	}
	return state, err
}

// newSystem is about-<chip>.json beside the images. The number of a system is when its commit was made.
type newSystem struct {
	ID       int64           `json:"id"`
	Commit   string          `json:"commit"`
	Size     int64           `json:"size"`
	Sum      string          `json:"sum"` // SHA-256
	Changes  []string        `json:"changes"`
	Releases json.RawMessage `json:"releases"`
}

func (s newSystem) name() string {
	return fmt.Sprintf("s%d-%s", s.ID, runtime.GOARCH)
}

func writeState(name, text string) {
	path := filepath.Join(updateDir, "state", name)
	if err := errors.Join(os.WriteFile(path+".new", []byte(text), 0o600), os.Rename(path+".new", path)); err != nil {
		slog.Error("update state not written", "err", err)
	}
}

func tellUpdate(phase, reason string, percent int64) {
	writeState("status", fmt.Sprintf("phase=%s\nreason=%s\nprogress=%d\nat=%d\n", phase, reason, percent, time.Now().Unix()))
}

func lookForSystem(ctx context.Context) (newSystem, error) {
	var next newSystem
	state, err := systemState()
	if err != nil {
		return next, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	res, err := getImage(ctx, "about-"+runtime.GOARCH+".json")
	if err != nil {
		return next, err
	}
	defer res.Body.Close()
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&next); err != nil {
		return next, err
	}
	if next.ID <= 0 || next.Size <= 0 {
		return next, errors.New("this says nothing of a system")
	}
	var text strings.Builder
	running := strings.TrimPrefix(state["running"], "s")
	fmt.Fprintf(&text, "checked=%d\nrunning=%s\nlatest=%s %d\n", time.Now().Unix(), running, next.Commit, next.ID)
	if fmt.Sprint(next.ID) != running {
		for _, line := range next.Changes {
			fmt.Fprintf(&text, "change=%s\n", strings.ReplaceAll(line, "\n", " "))
		}
	}
	writeState("releases", string(next.Releases))
	writeState("versions", text.String())
	return next, nil
}

func getImage(ctx context.Context, name string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", osImages+"/"+name, nil)
	if err != nil {
		return nil, err
	}
	res, err := osWeb.Do(req)
	if err == nil && res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("%s: %s", name, res.Status)
	}
	return res, err
}

// shortOfRoom is how many MB are missing on the data for the download, init's copy of it and the database's log (os/init).
func shortOfRoom(size int64) int64 {
	free, known := osFree(updateDir)
	if !known {
		return 0 // init looks again before it copies
	}
	return max(2*size+256<<20-free+1<<20-1, 0) >> 20
}

// fetchSystem downloads an image whole, or leaves nothing.
func fetchSystem(ctx context.Context, next newSystem, path string) (err error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	res, err := getImage(ctx, next.name())
	if err != nil {
		return err
	}
	defer res.Body.Close()
	to, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err = errors.Join(err, to.Close()); err != nil {
			os.Remove(path)
		}
	}()
	sum, did, told, block := sha256.New(), int64(0), int64(0), make([]byte, 1<<20)
	for {
		// A connection that says nothing any more does not hold the update for hours.
		quiet := time.AfterFunc(time.Minute, cancel)
		n, err := io.ReadFull(res.Body, block)
		quiet.Stop()
		if did += int64(n); did > next.Size {
			return errors.New("the image is larger than it should be")
		}
		sum.Write(block[:n])
		if _, err := to.Write(block[:n]); err != nil {
			return err
		}
		if percent := did * 100 / next.Size; percent != told {
			told = percent
			tellUpdate("fetching", "", percent)
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if did != next.Size || hex.EncodeToString(sum.Sum(nil)) != next.Sum {
		return errors.New("the image is not what it should be")
	}
	return to.Sync()
}

// Somebody or something asked for the new system. What an admin asks for is tried again even when it has failed before.
const askedByItself = "by itself"

// updateSystem ends with a restart of the machine, or with the word why not.
func updateSystem(ctx context.Context) {
	ask := filepath.Join(updateDir, "ask", "update")
	who, _ := os.ReadFile(ask)
	// A second hub asks again every hour. While there is no room, what it was told stays as it is.
	quiet := string(who) == askedByItself && strings.HasPrefix(fact(readFacts("status"), "reason"), "room ")
	if !quiet {
		tellUpdate("fetching", "", 0)
	}
	os.Remove(ask)
	failed := func(reason string, err error) {
		slog.Error("system not updated", "reason", reason, "err", err)
		tellUpdate("failed", reason, 0)
	}
	next, err := lookForSystem(ctx)
	if err != nil {
		failed("network", err)
		return
	}
	state, err := systemState()
	if err != nil {
		failed("stopped", err)
		return
	}
	if state["running"] == fmt.Sprintf("s%d", next.ID) {
		tellUpdate("done", "", 0)
		return
	}
	if string(who) == askedByItself && state["failed"] == fmt.Sprintf("s%d", next.ID) {
		tellUpdate("failed", "back", 0)
		return
	}
	path := filepath.Join(updateDir, "system")
	os.Remove(path) // what a power cut left: no download goes on from it, and it would count against the room
	if short := shortOfRoom(next.Size); short > 0 {
		if !quiet {
			failed(fmt.Sprintf("room %d", short), fmt.Errorf("%d MB more is needed", short))
		}
		return
	}
	defer os.Remove(path)
	tellUpdate("fetching", "", 0)
	if err := fetchSystem(ctx, next, path); err != nil {
		failed("network", err)
		return
	}
	tellUpdate("trying", "", 0)
	_, err = askInit("install " + path)
	os.Remove(path) // now: the restart may end this server before it gets to anything else
	if err != nil {
		var missing int
		if _, e := fmt.Sscanf(err.Error(), "no room: %d MB", &missing); e == nil {
			failed(fmt.Sprintf("room %d", missing), err)
		} else {
			failed("build", err)
		}
		return
	}
	tellUpdate("restarting", "", 0)
	writeState("tried", fmt.Sprintf("system=s%d\n", next.ID))
	sleep(ctx, osRest)
	if _, err := askInit("restart"); errors.As(err, new(notDone)) { // or else it may be on its way already
		failed("stopped", err)
	}
}

// tellAlive shows init, by writing to the file that it named, that this server still answers. One that has done so and then
// stops for some minutes is started again (os/init). Whatever it answers counts, so that a database that is away does not.
func tellAlive(ctx context.Context, address, file string) {
	for ; ctx.Err() == nil; sleep(ctx, osBeat) {
		if _, err := askItself(ctx, address, 30*time.Second); err == nil {
			if err := os.WriteFile(file, []byte("1"), 0o600); err != nil {
				slog.Warn("init not told that the server is alive", "err", err)
			}
		}
	}
}

// askItself asks a page of this server's own, through the same door as everybody.
func askItself(ctx context.Context, address string, wait time.Duration) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, err
	}
	// The certificate is for the domain, and it is us at this address.
	res, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}).Do(req)
	if err == nil {
		res.Body.Close()
	}
	return res, err
}

// answersItself says whether this server is well.
func answersItself(ctx context.Context, address string) error {
	res, err := askItself(ctx, address, 5*time.Second)
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return errors.New(res.Status)
	}
	return nil
}

// wellHere: the app answers, its database does too, whichever hub this is, and the machine reaches its network.
func wellHere(ctx context.Context) error {
	if err := answersItself(ctx, "https://127.0.0.1"+httpsAddress()+"/healthz"); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db, err := pgx.Connect(ctx, os.Getenv("BV_DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close(context.WithoutCancel(ctx))
	if err := db.Ping(ctx); err != nil {
		return err
	}
	if err := exec.CommandContext(ctx, "ffmpeg", "-version").Run(); err != nil {
		return fmt.Errorf("ffmpeg: %w", err)
	}
	if !alive(ctx) {
		return errors.New("neither the router nor the internet answers")
	}
	return nil
}

// settleSystem keeps a system that is on trial once all has been well for a while, and tells how the update ended.
func settleSystem(ctx context.Context) {
	var good time.Time // since when
	for ctx.Err() == nil {
		state, err := systemState()
		if err == nil {
			tried := fact(readFacts("tried"), "system")
			if state["trial"] != "true" {
				if tried != "" && tried == state["running"] { // kept, but the word of it was lost
					tellUpdate("done", "", 0)
				} else if tried != "" {
					tellUpdate("failed", "back", 0)
				}
				os.Remove(filepath.Join(updateDir, "state", "tried"))
				return
			}
			if err = osSelf(ctx); err != nil {
				good = time.Time{}
			} else if good.IsZero() {
				good = time.Now()
			} else if time.Since(good) >= osProof {
				if _, err = askInit("keep"); err == nil {
					slog.Info("the new system stays", "system", state["running"])
					continue // to tell it
				}
			}
		}
		if err != nil {
			slog.Warn("not settled yet", "err", err)
		}
		sleep(ctx, 2*time.Second)
	}
}

// watchSystem does what the updater does on Docker: it looks every hour, and at once when it is asked.
func watchSystem(ctx context.Context) {
	if !onBuddyOS() {
		return
	}
	os.Remove(filepath.Join(updateDir, "system")) // left by an update that the power or a restart cut short
	settleSystem(ctx)
	ask := filepath.Join(updateDir, "ask")
	for looked := (time.Time{}); ctx.Err() == nil; sleep(ctx, time.Second) {
		waits := func(what string) bool { _, err := os.Stat(filepath.Join(ask, what)); return err == nil }
		switch {
		case waits("update"):
			updateSystem(ctx)
		case waits("check"), time.Since(looked) > time.Hour:
			os.Remove(filepath.Join(ask, "check"))
			looked = time.Now()
			if _, err := lookForSystem(ctx); err != nil {
				slog.Warn("no news of a new system", "err", err)
			}
		}
	}
}
