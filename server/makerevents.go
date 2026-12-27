package main

import (
	"bufio"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Dahua, Hikvision and Annke cameras tell people from other movement on their own event stream, and often only "motion" over ONVIF.

const makerSilence = time.Minute // Dahua was asked for a heartbeat every 5 seconds, Hikvision sends one every 10

const makerRest = 6 * time.Hour

var makerPause = 10 * time.Second // a variable for the tests

var (
	dahuaEvent  = regexp.MustCompile(`^Code=(\w+);\s*action=(\w+);\s*index=(\d+)`)
	dahuaPerson = regexp.MustCompile(`"ObjectType"\s*:\s*"Human"`)
)

// watchMaker reports the people and vehicles a camera's own API names, until ctx ends. Everything else comes over ONVIF.
func (a *app) watchMaker(ctx context.Context, id string, found func(kind string)) {
	silent := 0 // times in a row that nothing answered at all
	for wait := makerPause; ; wait = min(wait*2, 5*time.Minute) {
		started := time.Now()
		again, err := a.makerEvents(ctx, id, found)
		if ctx.Err() != nil || !again {
			return
		}
		if time.Since(started) > 2*makerSilence {
			wait = makerPause
		}
		why := "said" // a door that stays closed is no trouble, and noteLog takes an "err" for some
		if silent++; !errors.Is(err, errCameraUnreachable) {
			silent, why = 0, "err"
		} else if silent >= 3 { // Imou cameras close this door, but one that was restarting deserves another look
			wait = makerRest
			a.noteClosed(ctx, id)
		}
		slog.Info("maker's events interrupted", "camera", id, "retry", wait, why, err)
		if !sleep(ctx, wait) {
			return
		}
	}
}

// noteClosed spares people the wait for a maker's API that never answers, once that is sure: ONVIF answers now, and even
// the lightest question to the API does not.
func (a *app) noteClosed(ctx context.Context, id string) {
	conn, err := a.conn(ctx, id)
	if err != nil {
		return
	}
	info, err := conn.info(ctx)
	if err != nil || !dahuaMakers.MatchString(info.Manufacturer) {
		return
	}
	makerClosed.Delete(conn.cam)
	if _, _, err := conn.vendorHTTP(ctx, http.MethodGet, "/cgi-bin/global.cgi?action=getCurrentTime", nil); errors.Is(err, errCameraUnreachable) && ctx.Err() == nil {
		makerClosed.Store(conn.cam, struct{}{})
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
	var path string
	var listen func(from io.Reader, alive func(), found func(kind string)) error
	switch {
	case dahuaMakers.MatchString(info.Manufacturer):
		path, listen = "/cgi-bin/eventManager.cgi?action=attach&codes=[All]&heartbeat=5", dahuaEvents
	case hikvisionMakers.MatchString(info.Manufacturer):
		path, listen = "/ISAPI/Event/notification/alertStream", hikvisionEvents
	default:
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
	resp, err := conn.openStream(ctx, base+path)
	if err != nil {
		return true, errors.Join(errCameraUnreachable, err)
	}
	defer resp.Body.Close()
	makerClosed.Delete(conn.cam)
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		vendorRefused.Store(conn.cam, struct{}{})
		return true, errCameraAuth
	case resp.StatusCode != http.StatusOK:
		slog.Info("camera has no event stream of its own", "camera", id, "status", resp.StatusCode)
		return false, nil
	}
	return true, listen(resp.Body, func() { quiet.Reset(makerSilence) }, found)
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

// hikvisionEvents reads one XML document after another. The parts between them are left alone: cameras close the multipart
// answer after each and go on, and their stated lengths are wrong.
func hikvisionEvents(from io.Reader, alive func(), found func(kind string)) error {
	const begin, end = "<EventNotificationAlert", "</EventNotificationAlert>"
	lines := bufio.NewScanner(from)
	lines.Buffer(nil, 1<<20)
	var text strings.Builder
	for lines.Scan() {
		alive()
		line := lines.Text()
		if at := strings.Index(line, begin); at >= 0 {
			text.Reset()
			line = line[at:]
		} else if text.Len() == 0 {
			continue
		}
		text.WriteString(line + "\n")
		if text.Len() > 1<<20 {
			text.Reset()
		}
		doc, _, whole := strings.Cut(text.String(), end)
		if !whole {
			continue
		}
		text.Reset()
		var event node
		if xml.Unmarshal([]byte(doc+end), &event) != nil || event.text("eventState") != "active" {
			continue
		}
		if channel := firstNonEmpty(event.text("dynChannelID"), event.text("channelID")); channel != "" && channel != "1" { // shortcut: channel 1 only, as in the options
			continue
		}
		targets := append(event.all("targetType"), event.all("DetectionRegionList", "DetectionRegionEntry", "detectionTarget")...)
		for kind, target := range map[string]string{"person": "human", "vehicle": "vehicle"} {
			if slices.ContainsFunc(targets, func(n *node) bool { return strings.EqualFold(n.text(), target) }) {
				found(kind)
			}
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
