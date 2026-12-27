package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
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

const hikvisionStream1 = "--boundary\r\nContent-Type: application/xml; charset=\"UTF-8\"\r\nContent-Length: 9\r\n\r\n" +
	`<EventNotificationAlert version="2.0" xmlns="http://www.hikvision.com/ver20/XMLSchema">` + "\r\n<channelID>1</channelID><eventType>VMD</eventType>\r\n<eventState>active</eventState>\r\n<targetType>human</targetType></EventNotificationAlert>\r\n--boundary--\r\n" +
	"--boundary\r\n\r\n<EventNotificationAlert><eventType>videoloss</eventType><eventState>inactive</eventState></EventNotificationAlert>\r\n--boundary--\r\n" +
	"\xff\xd8 a picture\n\xff\xd9\r\n" +
	"--boundary\r\n\r\n<EventNotificationAlert><eventType>VMD</eventType><eventState>active</eventState></EventNotificationAlert>\r\n" +
	"--boundary\r\n\r\n<EventNotificationAlert><channelID>2</channelID><eventType>VMD</eventType><eventState>active</eventState><targetType>human</targetType></EventNotificationAlert>\r\n" +
	"--boundary\r\n\r\n<EventNotificationAlert><channelID>1</channelID><eventType>fielddetection</eventType><eventState>inactive</eventState><DetectionRegionList><DetectionRegionEntry><detectionTarget>human</detectionTarget></DetectionRegionEntry></DetectionRegionList></EventNotificationAlert>\r\n" +
	"--boundary\r\n\r\n<EventNotificationAlert><channelID>1</channelID><eventType>linedetection</eventType><eventState>active</eventState><DetectionRegionList><DetectionRegionEntry><detectionTarget>vehicle</detectionTarget></DetectionRegionEntry></DetectionRegionList></EventNotificationAlert>\r\n"

func TestHikvisionTellsPeopleApart(t *testing.T) {
	f := newFakeCamera(t, "HIKVISION")
	target, allowed := "<targetType></targetType>", `<targetType opt="human,vehicle"/>`
	f.extra = func(w http.ResponseWriter, r *http.Request, body string) bool {
		const motion = "/ISAPI/System/Video/inputs/channels/1/motionDetection"
		switch r.Method + " " + r.URL.Path {
		case "GET /ISAPI/Event/notification/alertStream":
			if f.digestOK(w, r) {
				io.WriteString(w, hikvisionStream1)
			}
		case "GET " + motion:
			if f.digestOK(w, r) {
				io.WriteString(w, `<MotionDetection xmlns="http://www.isapi.org/ver20/XMLSchema"><enabled>true</enabled><MotionDetectionLayout><sensitivityLevel>60</sensitivityLevel>`+target+`</MotionDetectionLayout></MotionDetection>`)
			}
		case "GET " + motion + "/capabilities":
			if f.digestOK(w, r) {
				io.WriteString(w, `<MotionDetection><MotionDetectionLayout>`+allowed+`</MotionDetectionLayout></MotionDetection>`)
			}
		case "PUT " + motion:
			if f.digestOK(w, r) {
				f.bodies["motion"] = body
			}
		default:
			return false
		}
		return true
	}
	a := testApp(t)
	if err := a.store.saveCamera(f.camera()); err != nil {
		t.Fatal(err)
	}
	var got []string
	again, err := a.makerEvents(t.Context(), "cam", func(kind string) { got = append(got, kind) })
	if !again || err != nil || !slices.Equal(got, []string{"person", "vehicle"}) {
		t.Errorf("%v, again %v, %v", got, again, err)
	}

	const id = "hikvision/ISAPI/System/Video/inputs/channels/1/motionDetection/targetType"
	look := func() ([]option, *onvifConn) {
		conn := mustOpen(t, f.camera())
		list, err := conn.options(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return list, conn
	}
	list, conn := look()
	if o := findOption(t, list, id); o.Value != "all" || len(o.Choices) != 4 {
		t.Errorf("%+v", o)
	}
	if err := conn.setOption(t.Context(), admin, id, "human", nil); err != nil || !strings.Contains(f.bodies["motion"], "<sensitivityLevel>60</sensitivityLevel><targetType>human</targetType>") {
		t.Errorf("%v %s", err, f.bodies["motion"])
	}
	f.mu.Lock()
	target = "" // it can, and leaves out what isn't set
	f.mu.Unlock()
	_, conn = look()
	if err := conn.setOption(t.Context(), admin, id, "human,vehicle", nil); err != nil || !strings.Contains(f.bodies["motion"], "<targetType>human,vehicle</targetType></MotionDetectionLayout>") {
		t.Errorf("%v %s", err, f.bodies["motion"])
	}
	f.mu.Lock()
	allowed = "" // it can't
	f.mu.Unlock()
	if list, _ = look(); slices.ContainsFunc(list, func(o option) bool { return o.ID == id }) {
		t.Error("offered to a camera that can't tell people apart")
	}
}

func TestSilentStreamIsLeftAlone(t *testing.T) {
	f := newFakeCamera(t, "LC")
	asked := make(chan struct{}, 10)
	var others atomic.Int32
	f.extra = func(w http.ResponseWriter, r *http.Request, _ string) bool {
		if !strings.HasPrefix(r.URL.Path, "/cgi-bin/") {
			return false
		}
		if r.URL.Path == "/cgi-bin/eventManager.cgi" {
			asked <- struct{}{}
		} else {
			others.Add(1)
		}
		panic(http.ErrAbortHandler)
	}
	a := testApp(t)
	if err := a.store.saveCamera(f.camera()); err != nil {
		t.Fatal(err)
	}
	pause := makerPause
	makerPause = time.Millisecond
	defer func() { makerPause = pause }()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	a.watchMaker(ctx, "cam", nil)
	if n := len(asked); n < 3 || n > 6 { // the transport may ask once more by itself
		t.Errorf("asked %d times", n)
	}
	// Nobody waits for that API again.
	conn, err := a.conn(t.Context(), "cam")
	if err != nil {
		t.Fatal(err)
	}
	before := others.Load()
	if _, _, err := conn.vendorHTTP(t.Context(), "GET", "/cgi-bin/global.cgi", nil); !errors.Is(err, errCameraUnreachable) || before == 0 || others.Load() != before {
		t.Errorf("asked %d times, then %d: %v", before, others.Load(), err)
	}
}
