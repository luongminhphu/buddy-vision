package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// An AI chip in this server, a Hailo-8, finds people in the place of the processor. bv-face drives it (face/hailo). The chip needs
// two files of its maker, who lets nobody else pass them on; so the app fetches them from there, once, on servers with a chip.

const (
	hailoMaker = "0x1e60"
	hailo8     = "0x2864"
)

// Tests point these elsewhere.
var (
	chipCards = "/sys/bus/pci/devices"
	chipLent  = "/dev/vfio/devices"
	chipRest  = time.Minute // before the files are asked for again; longer each time

	chipFiles = []chipFile{
		{"hailo8_fw.bin", "https://hailo-hailort.s3.eu-west-2.amazonaws.com/Hailo8/4.24.0/FW/hailo8_fw.4.24.0.bin", "3ebeb209987bb0e484353be23774d3893908de84069016c4e37361c871d8433a", 156080},
		{"yolox_tiny.hef", "https://hailo-model-zoo.s3.eu-west-2.amazonaws.com/ModelZoo/Compiled/v2.18.0/hailo8/yolox_tiny.hef", "ba95b2a5d522c573aca6b133c70497d458296102b963ea789afbfd2cfacfb3d2", 5753937},
	}
	chipHTTP = &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
)

type chipFile struct {
	name, from, sum string
	size            int64
}

func (f chipFile) fits(raw []byte) bool {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]) == f.sum
}

// chipFolder outlives an update of the app where the machine has a place for that.
func chipFolder() string {
	if info, err := os.Stat(hubDir); err == nil && info.IsDir() {
		return filepath.Join(hubDir, "chip")
	}
	return filepath.Join(os.TempDir(), "chip")
}

// findChip tells which chip is in the machine, and whether a program may have it.
func findChip() (model string, lent bool) {
	fact := func(path string) string {
		raw, _ := os.ReadFile(path)
		return strings.TrimSpace(string(raw))
	}
	cards, _ := filepath.Glob(filepath.Join(chipCards, "*", "vendor"))
	for _, card := range cards {
		if fact(card) == hailoMaker {
			if model = "other"; fact(filepath.Join(filepath.Dir(card), "device")) == hailo8 {
				ways, _ := filepath.Glob(filepath.Join(filepath.Dir(card), "vfio-dev", "vfio*"))
				for _, way := range ways {
					_, err := os.Stat(filepath.Join(chipLent, filepath.Base(way)))
					lent = lent || err == nil
				}
				return "hailo8", lent
			}
		}
	}
	if len(cards) == 0 { // Buddy OS lists no cards, and lends only this one
		if _, err := os.Stat(filepath.Join(chipLent, "vfio0")); err == nil {
			return "hailo8", true
		}
	}
	return model, false
}

type chipWatch struct {
	again chan struct{} // somebody asks for another try

	mu       sync.Mutex
	fetching bool
	trying   bool
	problem  string // why the files are not here, in words
	seen     chipSeen
}

// chipSeen is what bv-face says after each picture.
type chipSeen struct {
	State string `json:"state"` // works | failed | starting | none
	Why   string `json:"why"`
}

// heard keeps how the chip does, and notes once why it fails.
func (c *chipWatch) heard(now chipSeen) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now.State == "failed" && now != c.seen {
		slog.Warn("AI chip", "err", now.Why)
	}
	if now.State != "starting" || c.seen.State == "" {
		c.seen = now
	}
}

var (
	errChipOffline = errors.New("Máy chủ chưa tải được tệp cho chip từ Hailo. Hãy kiểm tra Internet của máy chủ rồi thử lại.")
	errChipMoved   = errors.New("Hailo đã đổi hoặc gỡ tệp mà bản app này cần. Hãy cập nhật app, hoặc thử lại sau.")
	errChipKept    = errors.New("Máy chủ không ghi được tệp cho chip. Ổ đĩa có thể đã đầy.")
)

func (f chipFile) fetch(ctx context.Context, to string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.from, nil)
	if err != nil {
		return err
	}
	res, err := chipHTTP.Do(req)
	if err != nil {
		return errors.Join(errChipOffline, err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 500 {
		return errors.Join(errChipOffline, errors.New(res.Status))
	}
	if res.StatusCode != http.StatusOK {
		return errors.Join(errChipMoved, errors.New(res.Status))
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, f.size+1))
	if err != nil {
		return errors.Join(errChipOffline, err)
	}
	if !f.fits(raw) {
		return errors.Join(errChipMoved, fmt.Errorf("%s is not the file this version knows", f.name))
	}
	if err := writeSafely(to, raw, 0o600); err != nil {
		return errors.Join(errChipKept, err)
	}
	return nil
}

// fetchFiles brings the files that are missing or damaged.
func (c *chipWatch) fetchFiles(ctx context.Context) error {
	folder := chipFolder()
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return errors.Join(errChipKept, err)
	}
	for _, f := range chipFiles {
		path := filepath.Join(folder, f.name)
		if raw, err := os.ReadFile(path); err == nil && f.fits(raw) {
			continue
		}
		c.mu.Lock()
		c.fetching = true
		c.mu.Unlock()
		if err := f.fetch(ctx, path); err != nil {
			return err
		}
	}
	return nil
}

// watchChip gets the chip ready when the server starts, and when somebody asks for another try.
func (a *app) watchChip(ctx context.Context) {
	if a.people.open == nil {
		return
	}
	c, rest := &a.people.chip, chipRest
	for {
		var later <-chan time.Time
		if model, lent := findChip(); model == "hailo8" && lent {
			c.mu.Lock()
			c.trying, c.problem = true, ""
			c.mu.Unlock()
			err := c.fetchFiles(ctx)
			c.mu.Lock()
			if c.fetching = false; err != nil {
				for _, words := range []error{errChipOffline, errChipMoved, errChipKept} {
					if errors.Is(err, words) {
						c.problem = words.Error()
					}
				}
			}
			c.mu.Unlock()
			if err != nil {
				slog.Warn("files for the AI chip", "err", err)
				later = time.After(rest)
				rest = min(rest*2, time.Hour)
			} else {
				rest = chipRest
				a.people.tryChip(ctx)
			}
		}
		c.mu.Lock()
		c.trying = false
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-later:
		case <-c.again:
		}
	}
}

// tryChip starts bv-face afresh, and waits until the chip works or doesn't.
func (p *peopleWatch) tryChip(ctx context.Context) {
	p.mu.Lock()
	if p.look != nil {
		p.ends.Stop()
		p.stop()
		p.look, p.stop = nil, nil
	}
	p.mu.Unlock()
	p.count.Lock()
	p.took = 0 // the chip is faster
	p.count.Unlock()
	p.chip.mu.Lock()
	p.chip.seen = chipSeen{}
	p.chip.mu.Unlock()
	for range 60 {
		got, err := p.see(nil, 0)
		if err != nil { // not the chip's fault, but nothing uses it now
			p.chip.heard(chipSeen{"failed", "the program for people failed"})
			return
		}
		if got.Chip.State != "starting" || !sleep(ctx, time.Second) {
			return
		}
	}
	p.chip.heard(chipSeen{"failed", "the AI chip did not start in a minute"})
}

/* ---------- what an admin sees ---------- */

type chipView struct {
	State   string `json:"state"`   // none | other | kept | fetching | starting | works | failed
	Problem string `json:"problem"` // why it failed, in words
	Ready   bool   `json:"ready"`   // false when this server can't look for people at all
	TookMs  int64  `json:"tookMs"`  // for one picture, lately
}

var chipFailures = []struct{ sign, words string }{
	{"too hot", "Chip quá nóng nên đã tự dừng. Hãy xem quạt và tản nhiệt của máy chủ, rồi thử lại."},
	{"is gone|not there", "Không còn thấy chip. Hãy tắt máy chủ, cắm chặt lại chip rồi bật lên."},
	{"in use|not given to", "Một phần mềm khác trên máy chủ đang giữ chip. Hãy tắt phần mềm đó rồi thử lại."},
	{"the model|the program for the AI", "Chip không nhận tệp của Hailo. Hãy cập nhật app rồi thử lại."},
	{"for people failed", "Phần tìm người chưa khởi động được. Hãy thử lại. Nếu vẫn vậy, hãy cập nhật app."},
	{"", "Chip không trả lời. Hãy thử lại. Nếu vẫn vậy, tắt hẳn máy chủ rồi bật lên."},
}

func (p *peopleWatch) chipNow() chipView {
	v := chipView{Ready: p.open != nil}
	p.count.Lock()
	v.TookMs = p.took.Milliseconds()
	p.count.Unlock()
	model, lent := findChip()
	c := &p.chip
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case !v.Ready || model == "":
		v.State = "none"
	case model == "other":
		v.State = "other"
	case !lent:
		v.State = "kept"
	case c.fetching:
		v.State = "fetching"
	case c.trying:
		v.State = "starting"
	case c.problem != "":
		v.State, v.Problem = "failed", c.problem
	case c.seen.State == "works":
		v.State = "works"
	case c.seen.State == "":
		v.State = "starting"
	default:
		v.State = "failed"
		for _, f := range chipFailures {
			if regexp.MustCompile(f.sign).MatchString(cmp.Or(c.seen.Why, "the AI chip does not answer")) {
				v.Problem = f.words
				break
			}
		}
	}
	return v
}

func (a *app) getChip(w http.ResponseWriter, _ *request) error {
	v := a.people.chipNow()
	v.Problem = said(w, v.Problem)
	writeJSON(w, http.StatusOK, v)
	return nil
}

// retryChip only asks: fetching and starting take longer than a request should.
func (a *app) retryChip(w http.ResponseWriter, _ *request) error {
	c := &a.people.chip
	c.mu.Lock()
	if _, lent := findChip(); lent && !c.trying && a.people.open != nil {
		c.trying = true // so that the page shows it at once
		select {
		case c.again <- struct{}{}:
		default:
		}
	}
	c.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
	return nil
}
