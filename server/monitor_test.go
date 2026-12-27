package main

import (
	"context"
	"encoding/json"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
)

// fakeAgent answers SNMP 2c like a camera with a loopback and one network port.
type fakeAgent struct {
	mu     sync.Mutex
	values map[string]gosnmp.SnmpPDU
	port   uint16
}

func (f *fakeAgent) set(uptime, received, sent uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.values = map[string]gosnmp.SnmpPDU{}
	for _, x := range []gosnmp.SnmpPDU{
		{Name: oidUptime, Type: gosnmp.TimeTicks, Value: uptime},
		{Name: oidType + ".1", Type: gosnmp.Integer, Value: loopbackType}, {Name: oidType + ".2", Type: gosnmp.Integer, Value: 6},
		{Name: oidReceived + ".1", Type: gosnmp.Counter32, Value: uint32(4e9)}, {Name: oidReceived + ".2", Type: gosnmp.Counter32, Value: received},
		{Name: oidSent + ".1", Type: gosnmp.Counter32, Value: uint32(4e9)}, {Name: oidSent + ".2", Type: gosnmp.Counter32, Value: sent},
	} {
		f.values[x.Name] = x
	}
}

func numbers(oid string) []int {
	var list []int
	for part := range strings.SplitSeq(strings.Trim(oid, "."), ".") {
		n, _ := strconv.Atoi(part)
		list = append(list, n)
	}
	return list
}

func newFakeAgent(t *testing.T) *fakeAgent {
	f := &fakeAgent{}
	f.set(1000, 0, 0)
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	f.port = uint16(conn.LocalAddr().(*net.UDPAddr).Port)
	order := []string{oidUptime, oidType + ".1", oidType + ".2", oidReceived + ".1", oidReceived + ".2", oidSent + ".1", oidSent + ".2"}
	go func() {
		buf := make([]byte, 2000)
		for {
			n, from, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			g := &gosnmp.GoSNMP{Version: gosnmp.Version2c}
			asked, err := g.SnmpDecodePacket(buf[:n])
			if err != nil || asked.Community != "home" || len(asked.Variables) == 0 {
				continue // a camera says nothing to a wrong community
			}
			if asked.PDUType == gosnmp.SetRequest {
				t.Error("something was written to the camera")
			}
			name := asked.Variables[0].Name
			f.mu.Lock()
			answer := gosnmp.SnmpPDU{Name: name, Type: gosnmp.EndOfMibView}
			if asked.PDUType == gosnmp.GetNextRequest {
				if i := slices.IndexFunc(order, func(x string) bool { return slices.Compare(numbers(x), numbers(name)) > 0 }); i >= 0 {
					answer = f.values[order[i]]
				}
			} else if v, ok := f.values[name]; ok {
				answer = v
			}
			f.mu.Unlock()
			packet := &gosnmp.SnmpPacket{Version: gosnmp.Version2c, Community: "home", PDUType: gosnmp.GetResponse, RequestID: asked.RequestID, Variables: []gosnmp.SnmpPDU{answer}}
			if raw, err := packet.MarshalMsg(); err == nil {
				conn.WriteTo(raw, from)
			}
		}
	}()
	return f
}

func TestMonitor(t *testing.T) {
	a, f, agent := testApp(t), newFakeCamera(t, "Generic"), newFakeAgent(t)
	cam := f.camera()
	a.store.saveCamera(cam)
	tokens := map[role]string{}
	for _, r := range []role{admin, operator, viewer} {
		email := string(r) + "@gmail.com"
		a.store.putUser("google", email, r)
		u, err := a.store.signIn("google", email, email, email)
		if err != nil {
			t.Fatal(err)
		}
		tokens[r], _ = a.store.createSession(u.ID)
	}
	p := newPhone(t, a)
	for _, r := range []role{operator, viewer} {
		for _, x := range [][2]string{{"GET", "/api/monitor"}, {"PUT", "/api/cameras/cam/snmp"}, {"DELETE", "/api/cameras/cam/snmp"}} {
			if status, body := p.api(x[0], x[1], tokens[r], map[string]any{}); status != 403 {
				t.Errorf("%s %s as %s: %d %s", x[0], x[1], r, status, body)
			}
		}
	}
	get := func() monitored {
		t.Helper()
		status, body := p.api("GET", "/api/monitor", tokens[admin], nil)
		var got struct{ Cameras []monitored }
		if err := json.Unmarshal([]byte(body), &got); status != 200 || err != nil || len(got.Cameras) != 1 {
			t.Fatalf("%d %s", status, body)
		}
		if strings.Contains(body, "home") || strings.Contains(body, "s3cret") {
			t.Errorf("a secret got out: %s", body)
		}
		return got.Cameras[0]
	}
	if got := get(); got.State != "unknown" || got.Up != nil || got.SNMP != nil {
		t.Errorf("before the first check: %+v", got)
	}

	put := func(community string) (int, string) {
		return p.api("PUT", "/api/cameras/cam/snmp", tokens[admin], map[string]any{"version": "2c", "port": agent.port, "community": community})
	}
	if status, body := put("wrong"); status != 400 || !strings.Contains(body, "không trả lời SNMP") {
		t.Errorf("wrong community: %d %s", status, body)
	}
	if status, body := put("home"); status != 204 {
		t.Fatalf("%d %s", status, body)
	}
	if status, body := put(""); status != 204 {
		t.Errorf("the saved community was not kept: %d %s", status, body)
	}
	var sealed []byte
	a.store.db.QueryRow(`SELECT settings_enc FROM snmp`).Scan(&sealed)
	if len(sealed) == 0 || strings.Contains(string(sealed), "home") {
		t.Error("the community is not encrypted")
	}

	ctx, start := context.Background(), time.Now().Add(-time.Minute)
	agent.set(1000, 1000, 4294967000) // about to start again from 0
	a.store.keepSamples(a.measure(ctx, cam, true, 12*time.Millisecond, start))
	a.live.mu.Lock()
	a.live.tally("cam/main").Write(make([]byte, 375000))
	a.live.mu.Unlock()
	a.monitor.cameras["cam"].snmp.last.at = time.Now().Add(-10 * time.Second)
	agent.set(4000, 2000, 124704) // 1000 bytes in, 125000 out
	a.store.keepSamples(a.measure(ctx, cam, true, 12*time.Millisecond, start.Add(30*time.Second)))
	got := get()
	if got.State != "good" || got.Up == nil || *got.Up != 1 || got.Answer == nil || *got.Answer < 11 || *got.Answer > 13 || got.SNMP == nil || got.SNMP.Uptime != 40 {
		t.Errorf("healthy camera: %+v", got)
	}
	if got.Video == nil || *got.Video != 100000 || got.Sent == nil || *got.Sent < 95000 || *got.Sent > 100500 || got.Received == nil || *got.Received > 810 {
		t.Errorf("rates: %v %v %v", got.Video, got.Sent, got.Received)
	}
	if len(got.Points) == 0 {
		t.Error("nothing for the chart")
	}

	agent.set(10, 5, 5) // it restarted
	a.store.keepSamples(a.measure(ctx, cam, true, 12*time.Millisecond, start.Add(40*time.Second)))
	if got := get(); got.Sent != nil {
		t.Errorf("a restart counted as traffic: %d", *got.Sent)
	}

	a.store.keepSamples(a.measure(ctx, cam, false, 5*time.Second, start.Add(50*time.Second)))
	if got := get(); got.State != "trouble" || *got.Up != .75 {
		t.Errorf("one lost check: %+v", got)
	}
	a.missed["cam"] = 2
	if got := get(); got.State != "lost" || got.Sent != nil || got.Video != nil {
		t.Errorf("lost: %+v", got)
	}

	if status, body := p.api("DELETE", "/api/cameras/cam/snmp", tokens[admin], nil); status != 204 {
		t.Errorf("%d %s", status, body)
	}
	if got := get(); got.SNMP != nil {
		t.Error("SNMP is still on")
	}
	a.store.forgetSamples(time.Now().Add(sampleRetention + time.Hour))
	if got := get(); len(got.Points) != 0 {
		t.Error("old measurements were kept")
	}
}

// The next camera at a new address must not be sent the old one's SNMP password.
func TestSNMPForgottenWithAddress(t *testing.T) {
	a, f, agent := testApp(t), newFakeCamera(t, "Generic"), newFakeAgent(t)
	cam := f.camera()
	a.store.saveCamera(cam)
	a.store.putUser("google", "a@gmail.com", admin)
	u, _ := a.store.signIn("google", "a@gmail.com", "a", "a")
	token, _ := a.store.createSession(u.ID)
	p := newPhone(t, a)
	p.api("PUT", "/api/cameras/cam/snmp", token, map[string]any{"version": "2c", "port": agent.port, "community": "home"})
	save := func(url string) {
		t.Helper()
		if status, body := p.api("PUT", "/api/cameras/cam", token, map[string]any{"name": "Cổng", "url": url, "username": cam.Username, "password": cam.Password}); status != 200 {
			t.Fatalf("%d %s", status, body)
		}
	}
	save(cam.URL)
	if _, err := a.store.snmp("cam"); err != nil {
		t.Errorf("a new name lost the SNMP settings: %v", err)
	}
	save(strings.Replace(cam.URL, "127.0.0.1", "localhost", 1))
	if _, err := a.store.snmp("cam"); err != errNotFound {
		t.Errorf("SNMP settings kept for another address: %v", err)
	}
}

func TestOneRoundOfSamplesIsOneWrite(t *testing.T) {
	a := testApp(t)
	a.store.saveCamera(camera{ID: "gate", Name: "Cổng", URL: "http://gate/"})
	a.store.saveCamera(camera{ID: "yard", Name: "Sân", URL: "http://yard/"})
	ms := int64(7)
	a.store.keepSamples()
	a.store.keepSamples(&sample{camera: "gate", at: 100, ms: &ms}, nil, &sample{camera: "removed", at: 100}, &sample{camera: "yard", at: 100})
	var rows, writes, answered int
	if err := a.store.db.QueryRow(`SELECT count(*), count(DISTINCT xmin::TEXT), count(ms) FROM camera_samples`).Scan(&rows, &writes, &answered); err != nil {
		t.Fatal(err)
	}
	if rows != 2 || writes != 1 || answered != 1 {
		t.Errorf("%d rows in %d writes, %d answered", rows, writes, answered)
	}
}

func TestOldPicturesMakeRoom(t *testing.T) {
	a := testApp(t)
	defer func(old int64) { keepPictures = old }(keepPictures)
	keepPictures = 250
	a.store.saveCamera(camera{ID: "gate", Name: "Cổng", URL: "http://gate/"})
	var ids []int64
	for range 4 {
		id, err := a.store.addEvent("gate", "person", time.Now())
		if err == nil {
			err = a.store.addEventPicture(id, make([]byte, 100))
		}
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	for i, id := range ids {
		if _, _, err := a.store.eventPicture(id); (err == nil) != (i >= 2) {
			t.Errorf("picture %d of 4: %v", i+1, err)
		}
	}
}

func TestATileAloneStartsNoVideo(t *testing.T) {
	a, f := testApp(t), newFakeCamera(t, "Generic")
	a.store.saveCamera(f.camera())
	a.store.putUser("google", "view@gmail.com", viewer)
	u, err := a.store.signIn("google", "view@gmail.com", "v", "v")
	if err != nil {
		t.Fatal(err)
	}
	token, _ := a.store.createSession(u.ID)
	p := newPhone(t, a)
	running := func() int {
		a.live.mu.Lock()
		defer a.live.mu.Unlock()
		return len(a.live.streams)
	}
	if status, body := p.api("GET", "/api/cameras/cam/snapshot?small", token, nil); status != 200 || running() != 0 {
		t.Errorf("a picture: %d %s, %d streams", status, body, running())
	}
	if status, body := p.api("POST", "/api/cameras/cam/warm", token, nil); status != 204 || running() != 1 {
		t.Errorf("pointing at it: %d %s, %d streams", status, body, running())
	}
}
