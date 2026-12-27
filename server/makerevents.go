package main

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Dahua and Imou cameras tell people from other movement on their own event stream, and often only "motion" over ONVIF.

const makerSilence = time.Minute // the camera was asked for a heartbeat every 5 seconds

var (
	dahuaEvent  = regexp.MustCompile(`^Code=(\w+);\s*action=(\w+);\s*index=(\d+)`)
	dahuaPerson = regexp.MustCompile(`"ObjectType"\s*:\s*"Human"`)
)

// watchMaker reports the people and vehicles a camera's own API names, until ctx ends. Everything else comes over ONVIF.
func (a *app) watchMaker(ctx context.Context, id string, found func(kind string)) {
	for wait := 10 * time.Second; ; wait = min(wait*2, 5*time.Minute) {
		started := time.Now()
		again, err := a.makerEvents(ctx, id, found)
		if ctx.Err() != nil || !again {
			return
		}
		if time.Since(started) > 2*makerSilence {
			wait = 10 * time.Second
		}
		slog.Info("maker's events interrupted", "camera", id, "retry", wait, "err", err)
		if !sleep(ctx, wait) {
			return
		}
	}
}

// makerEvents returns false when this camera has no such stream.
func (a *app) makerEvents(ctx context.Context, id string, found func(kind string)) (again bool, err error) {
	conn, err := a.conn(ctx, id)
	if err != nil {
		return true, err
	}
	info, err := conn.info(ctx)
	if err != nil {
		return true, err
	}
	if !dahuaMakers.MatchString(info.Manufacturer) {
		return false, nil
	}
	if _, refused := vendorRefused.Load(conn.cam); refused { // until the password changes or someone scans again
		return true, errCameraAuth
	}
	base, err := conn.vendorBase()
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	quiet := time.AfterFunc(makerSilence, cancel)
	defer quiet.Stop()
	resp, err := conn.openStream(ctx, base+"/cgi-bin/eventManager.cgi?action=attach&codes=[All]&heartbeat=5")
	if err != nil {
		return true, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		vendorRefused.Store(conn.cam, struct{}{})
		return true, errCameraAuth
	case resp.StatusCode != http.StatusOK:
		slog.Info("camera has no event stream of its own", "camera", id, "status", resp.StatusCode)
		return false, nil
	}
	return true, dahuaEvents(resp.Body, func() { quiet.Reset(makerSilence) }, found)
}

func dahuaEvents(from io.Reader, alive func(), found func(kind string)) error {
	lines := bufio.NewScanner(from)
	lines.Buffer(nil, 1<<20)
	begun := false // inside an event that has just begun and has no kind yet
	for lines.Scan() {
		alive()
		line := strings.TrimSpace(lines.Text())
		if m := dahuaEvent.FindStringSubmatch(line); m != nil {
			begun = (m[2] == "Start" || m[2] == "Pulse") && m[3] == "0" // shortcut: channel 1 only, as in the options
			switch code := strings.ToLower(m[1]); {
			case begun && strings.Contains(code, "human"):
				found("person")
				begun = false
			case begun && code == "smartmotionvehicle":
				found("vehicle")
				begun = false
			}
		} else if strings.HasPrefix(line, "--") {
			begun = false
		}
		if begun && dahuaPerson.MatchString(line) { // someone crossed a line or entered an area
			found("person")
			begun = false
		}
	}
	return lines.Err()
}

// openStream signs in like http, but leaves the answer open.
func (c *onvifConn) openStream(ctx context.Context, addr string) (*http.Response, error) {
	client := &http.Client{Transport: cameraHTTP.Transport, CheckRedirect: cameraHTTP.CheckRedirect} // no time limit
	authorization := ""
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
		if err != nil {
			return nil, err
		}
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		resp, err := client.Do(req)
		if err != nil || resp.StatusCode != http.StatusUnauthorized || authorization != "" {
			return resp, err
		}
		resp.Body.Close()
		if authorization = httpAuthorization(resp.Header.Values("WWW-Authenticate"), http.MethodGet, req.URL.RequestURI(), c.cam.Username, c.cam.Password); authorization == "" {
			return resp, nil
		}
	}
}
