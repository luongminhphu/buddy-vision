package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// On a Raspberry Pi the whole memory card is one image that the hub has made for one home: the card carries the link in
// it, so plugging in power and a network cable is all there is to do. The system is read-only; what changes is in /perm.

const (
	perm      = "/perm/spoke"
	maxStarts = 5 // a version that ends so often is given up for the one on the card
)

// The link stands before the first partition, where the hub writes it into the image. See writeSeed in the server.
const (
	seedAt    = 1 << 20
	seedMagic = "BUDDY-SPOKE-LINK\n"
)

func readSeed(r io.ReaderAt) string {
	raw := make([]byte, 512)
	if _, err := r.ReadAt(raw, seedAt); err != nil {
		return ""
	}
	link, ok := bytes.CutPrefix(raw, []byte(seedMagic))
	line, _, ended := bytes.Cut(link, []byte("\n"))
	if !ok || !ended {
		return ""
	}
	return string(line)
}

func seed() string {
	for _, disk := range []string{"/dev/mmcblk0", "/dev/sda", "/dev/nvme0n1", "/dev/vda"} {
		if f, err := os.Open(disk); err == nil {
			link := readSeed(f)
			f.Close()
			if link != "" {
				return link
			}
		}
	}
	return ""
}

func appliance(ctx context.Context) error {
	for !mounted("/perm") {
		slog.Info("waiting for the card to be prepared") // done by mkfs at the first start, which then restarts the Pi
		if !sleep(ctx, 5*time.Second) {
			return ctx.Err()
		}
	}
	if err := os.MkdirAll(perm, 0o700); err != nil {
		return err
	}
	spoke.OnTrial()
	if at, ok := spoke.LastClock(perm); ok && time.Now().Before(at) && setClock(at) == nil {
		os.Setenv(oldClock, "1") // the home must not wait for the internet
	}
	for time.Now().Year() < 2026 { // no certificate is good before the clock is set. A Pi starts in 1970
		if time.Sleep(time.Second); ctx.Err() != nil {
			return ctx.Err()
		}
	}
	link, done := seed(), filepath.Join(perm, "joined")
	config, program := filepath.Join(perm, "spoke.json"), filepath.Join(perm, "buddy-spoke")
	was, _ := os.ReadFile(done)
	_, err := spoke.Load(config)
	// A card written again may still have the old /perm behind the new system. The link tells.
	for link != "" && (err != nil || string(was) != link) {
		hub, code, _ := strings.Cut(link, "/spoke/")
		if err = join(ctx, hub, code, config); err == nil {
			if err = os.WriteFile(done, []byte(link), 0o600); err != nil {
				return err
			}
			break
		}
		wait := 10 * time.Second // the network cable may come later
		if errors.Is(err, spoke.ErrCode) {
			wait = 10 * time.Minute
		}
		slog.Warn("not joined yet", "err", err)
		if !sleep(ctx, wait) {
			return ctx.Err()
		}
	}
	count := filepath.Join(perm, "starts")
	raw, _ := os.ReadFile(count)
	starts, _ := strconv.Atoi(string(raw))
	if _, err := os.Stat(program); err != nil || starts >= maxStarts {
		own, err := os.Executable()
		if err != nil {
			return err
		}
		if err := copyFile(own, program+".new"); err != nil {
			return err
		}
		if err := errors.Join(os.Chmod(program+".new", 0o755), spoke.Replace(program+".new", program)); err != nil {
			return err
		}
		starts = 0
	}
	os.WriteFile(count, []byte(strconv.Itoa(starts+1)), 0o600)
	return syscall.Exec(program, []string{program, "run"}, os.Environ())
}

func setClock(now time.Time) error {
	t := syscall.NsecToTimeval(now.UnixNano())
	return syscall.Settimeofday(&t)
}

func mounted(path string) bool {
	raw, _ := os.ReadFile("/proc/self/mountinfo")
	for line := range strings.Lines(string(raw)) {
		if f := strings.Fields(line); len(f) > 4 && f[4] == path {
			return true
		}
	}
	return false
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-time.After(d):
		return true
	case <-ctx.Done():
		return false
	}
}
