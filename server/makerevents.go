package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/luongminhphu/buddy-vision/server/onvif"
)

// Dahua, Hikvision and Annke cameras tell people from other movement on their own event stream, and often only "motion" over ONVIF.

const makerRest = 6 * time.Hour

var makerPause = 10 * time.Second // a variable for the tests

// watchMaker reports the people and vehicles a camera's own API names, until ctx ends. Everything else comes over ONVIF.
func (a *app) watchMaker(ctx context.Context, id string, found func(kind string)) {
	silent := 0 // times in a row that nothing answered at all
	for wait := makerPause; ; wait = min(wait*2, 5*time.Minute) {
		started := time.Now()
		again, err := a.makerEvents(ctx, id, found)
		if ctx.Err() != nil || !again {
			return
		}
		if time.Since(started) > 2*onvif.MakerSilence {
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
	path, listen := onvif.MakerStream(info.Manufacturer)
	if path == "" {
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
	quiet := time.AfterFunc(onvif.MakerSilence, cancel)
	defer quiet.Stop()
	resp, err := conn.client().Stream(ctx, base+path)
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
	return true, listen(resp.Body, func() { quiet.Reset(onvif.MakerSilence) }, found)
}
