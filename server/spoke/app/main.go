// Command buddy-spoke links the cameras of one home to a Buddy Vision server elsewhere. See package spoke.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		opened() // by a double click
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var err error
	switch {
	case args[0] == "run":
		err = run(ctx)
	case args[0] == "appliance":
		err = appliance(ctx)
	case args[0] == "verify" && len(args) == 3: // in GitHub Actions, before anything signed is given out
		s := &spoke.Signed{}
		if s.Release, err = os.ReadFile(args[1]); err == nil {
			if s.Bundle, err = os.ReadFile(args[2]); err == nil {
				err = s.Verify()
			}
		}
	case args[0] == "check":
		var c spoke.Config
		if c, err = spoke.Load(spoke.ConfigPath()); err == nil {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			err = c.Reach(ctx)
		}
	case args[0] == "join" && len(args) == 2: // the link from the app: https://host/spoke/CODE
		hub, code, ok := strings.Cut(args[1], "/spoke/")
		if !ok {
			err = errors.New("use the link that Buddy Vision shows")
			break
		}
		err = join(ctx, hub, code, spoke.ConfigPath())
	default:
		err = errors.New("usage: buddy-spoke run | join <link>")
	}
	if err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func join(ctx context.Context, hub, code, path string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	c, err := spoke.Join(ctx, hub, code)
	if err != nil {
		return err
	}
	return c.Save(path)
}

func run(ctx context.Context) error {
	spoke.OnTrial()
	time.AfterFunc(time.Minute, func() { os.Remove(filepath.Join(filepath.Dir(spoke.ConfigPath()), "starts")) }) // see appliance
	station := &spoke.Station{Path: filepath.Join(filepath.Dir(spoke.ConfigPath()), "setup.json")}
	station.Load()
	spoke.Keep, spoke.Connected = station.Set, station.Send
	go station.Run(ctx)
	for {
		c, err := spoke.Load(spoke.ConfigPath())
		if err != nil {
			return err
		}
		if with := c.WithKey(); with != c { // saved first: the hub knows it by this key from the next connection on
			if err := with.Save(spoke.ConfigPath()); err != nil {
				return err
			}
			c = with
		}
		err = c.Run(ctx)
		if errors.Is(err, spoke.ErrUpdated) {
			path, err := os.Executable()
			if err != nil {
				return err
			}
			return spoke.Restart(strings.TrimSuffix(path, ".old")) // Linux says where this program is now
		}
		if !errors.Is(err, spoke.ErrRemoved) {
			return err
		}
		if now, err := spoke.Load(spoke.ConfigPath()); err == nil && now != c {
			return nil // it was installed again, and that one runs now
		}
		// It may have been removed for good, or the hub got an old backup back. Asking now and then costs nothing.
		slog.Warn("the hub does not know this spoke. Add it again in Buddy Vision")
		select {
		case <-time.After(10 * time.Minute):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// The downloaded file carries the hub and the code in its name: nobody has to type anything. Browsers may add " (1)".
var named = regexp.MustCompile(`~([A-Za-z0-9.-]+)(?:_(\d+))?~([A-Z2-7]{26})`)

func fromName(name string) (hub, code string, ok bool) {
	m := named.FindStringSubmatch(name)
	if m == nil {
		return "", "", false
	}
	hub = "https://" + m[1]
	if m[2] != "" {
		hub += ":" + m[2]
	}
	return hub, m[3], true
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}
