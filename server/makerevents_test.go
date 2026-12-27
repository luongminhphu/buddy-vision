package main

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

const dahuaStream = "--myboundary\r\nContent-Type: text/plain\r\n\r\nHeartbeat\r\n" +
	"--myboundary\r\n\r\nCode=VideoMotion;action=Start;index=0;data={\n   \"Id\" : [ 0 ]\n}\r\n" +
	"--myboundary\r\n\r\nCode=SmartMotionHuman;action=Start;index=0;data={\n   \"object\" : [ { \"ObjectType\" : \"Human\" } ]\n}\r\n" +
	"--myboundary\r\n\r\nCode=SmartMotionHuman;action=Stop;index=0\r\n" +
	"--myboundary\r\n\r\nCode=SmartMotionHuman;action=Start;index=3\r\n" +
	"--myboundary\r\n\r\nCode=SmartMotionVehicle;action=Start;index=0\r\n" +
	"--myboundary\r\n\r\nCode=CrossRegionDetection;action=Stop;index=0;data={\n \"ObjectType\" : \"Human\"\n}\r\n" +
	"--myboundary\r\n\r\nCode=CrossLineDetection;action=Start;index=0;data={\n \"ObjectType\" : \"Human\",\n \"ObjectType\" : \"Human\"\n}\r\n"

func TestDahuaTellsPeopleApart(t *testing.T) {
	f := newFakeCamera(t, "LC")
	status := 200
	f.extra = func(w http.ResponseWriter, r *http.Request, _ string) bool {
		if r.URL.Path != "/cgi-bin/eventManager.cgi" {
			return false
		}
		if f.digestOK(w, r) {
			w.WriteHeader(status)
			io.WriteString(w, dahuaStream)
		}
		return true
	}
	a := testApp(t)
	if err := a.store.saveCamera(f.camera()); err != nil {
		t.Fatal(err)
	}
	var got []string
	again, err := a.makerEvents(t.Context(), "cam", func(kind string) { got = append(got, kind) })
	if !again || err != nil || !slices.Equal(got, []string{"person", "vehicle", "person"}) {
		t.Errorf("%v, again %v, %v", got, again, err)
	}
	f.mu.Lock()
	status = 501
	f.mu.Unlock()
	if again, _ := a.makerEvents(t.Context(), "cam", nil); again {
		t.Error("kept asking a camera without the stream")
	}

	// Both ways of hearing a camera end in the same list of events.
	f.mu.Lock()
	status = 200
	f.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go a.watchCamera(ctx, "cam")
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var kinds string
		if err := a.store.db.QueryRow(`SELECT coalesce(string_agg(kind, ',' ORDER BY kind), '') FROM events`).Scan(&kinds); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(kinds, "vehicle") && strings.Count(kinds, "person") == 1 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("events: %s", kinds)
		}
	}
}

func TestDahuaRefusedStreamIsNotRetried(t *testing.T) {
	f := newFakeCamera(t, "Dahua")
	a := testApp(t)
	asked := 0
	f.extra = func(w http.ResponseWriter, r *http.Request, _ string) bool {
		if r.URL.Path != "/cgi-bin/eventManager.cgi" {
			return false
		}
		asked++
		w.Header().Set("WWW-Authenticate", `Digest realm="x", nonce="y", qop="auth"`)
		w.WriteHeader(401)
		return true
	}
	if err := a.store.saveCamera(f.camera()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if again, err := a.makerEvents(t.Context(), "cam", nil); !again || err != errCameraAuth {
			t.Error(again, err)
		}
	}
	conn, err := a.conn(t.Context(), "cam")
	if err != nil {
		t.Fatal(err)
	}
	if _, refused := vendorRefused.LoadAndDelete(conn.cam); !refused || asked != 2 {
		t.Errorf("asked %d times", asked)
	}
}
