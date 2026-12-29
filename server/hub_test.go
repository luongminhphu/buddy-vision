package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// loopbackHome makes this machine's loopback network the home's.
var loopbackHome atomic.Bool

// homePolicy is what the program in a home does with its rules, when a test says so.
var homePolicy atomic.Pointer[func(json.RawMessage) error]

func setPolicy(t *testing.T, f func(json.RawMessage) error) {
	homePolicy.Store(&f)
	t.Cleanup(func() { homePolicy.Store(nil) })
}

// otherHome connects a real spoke to a real server over TLS. The "home" is this machine's loopback network.
func otherHome(t *testing.T) (a *app, p *phone, token string, home spokeInfo, key spoke.Config) {
	t.Helper()
	a = testApp(t)
	a.store.putUser("google", "boss@gmail.com", admin)
	u, err := a.store.signIn("google", "boss@gmail.com", "s", "Boss")
	if err != nil {
		t.Fatal(err)
	}
	token, _ = a.store.createSession(u.ID)
	p = newPhone(t, a)
	a.public = p.srv.URL
	oldRoots := spoke.Roots
	loopbackHome.Store(true)
	spoke.Roots = x509.NewCertPool()
	spoke.Roots.AddCert(p.srv.Certificate())
	t.Cleanup(func() { loopbackHome.Store(false); spoke.Roots = oldRoots })

	status, body := p.api("POST", "/api/spokes", token, map[string]string{"name": "Nhà ba mẹ"})
	if json.Unmarshal([]byte(body), &home); status != 201 || home.Link == "" || len(home.QR) == 0 || !home.Waiting || home.PlaceID == 0 {
		t.Fatalf("adding a home: %d %s", status, body)
	}
	address, code, _ := strings.Cut(home.Link, "/spoke/")
	if key, err = spoke.Join(t.Context(), address, code); err != nil {
		t.Fatal(err)
	}
	if _, err := spoke.Join(t.Context(), address, code); !errors.Is(err, spoke.ErrCode) {
		t.Errorf("the code worked twice: %v", err)
	}
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- key.Run(ctx) }()
	t.Cleanup(func() { stop(); <-ended; hub.drop(home.ID) })
	for start := time.Now(); hub.get(home.ID) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > 10*time.Second {
			t.Fatal("the spoke does not connect")
		}
	}
	return a, p, token, home, key
}

func TestCameraInAnotherHome(t *testing.T) {
	a, p, token, home, _ := otherHome(t)
	f := cameraAt(t, "127.0.0.2", "8899")
	status, body := p.api("POST", "/api/discover", token, map[string]string{"network": "10.255.255.252/30"})
	var found []discovered
	json.Unmarshal([]byte(body), &found)
	var d discovered
	for _, x := range found {
		if x.Spoke == home.ID {
			d = x
		}
	}
	if status != 200 || d.URL != "http://"+spokeHost("127.0.0.2", home.ID)+":8899/onvif/device_service" {
		t.Fatalf("not found: %d %s", status, body)
	}
	status, body = p.api("POST", "/api/cameras", token, map[string]string{"name": "Sân ba mẹ", "url": d.URL, "username": "admin", "password": "s3cret&"})
	var cam camera
	json.Unmarshal([]byte(body), &cam)
	if status != 201 {
		t.Fatalf("not added: %d %s", status, body)
	}
	if cam, _ = a.store.camera(cam.ID); cam.PlaceID != home.PlaceID {
		t.Errorf("the camera is in place %d, want %d", cam.PlaceID, home.PlaceID)
	}
	if status, body := p.api("GET", "/api/cameras/"+cam.ID+"/snapshot", token, nil); status != 200 || body != string(f.snapshot) {
		t.Errorf("picture: %d %q", status, body)
	}
	if err := cam.reach(t.Context()); err != nil {
		t.Error(err)
	}
	if _, body := p.api("GET", "/api/spokes", token, nil); !strings.Contains(body, `"online":true`) || !strings.Contains(body, `"cameras":1`) {
		t.Error(body)
	}
	// Removing the home takes its cameras and its key with it.
	if status, body := p.api("DELETE", "/api/spokes/"+url.PathEscape(strings.TrimSpace(jsonOf(home.ID))), token, nil); status != 204 {
		t.Fatalf("not removed: %d %s", status, body)
	}
	if list, _ := a.store.cameras(); len(list) != 0 {
		t.Errorf("cameras left: %v", list)
	}
	if err := cam.reach(t.Context()); err == nil {
		t.Error("still connected")
	}
}

func jsonOf(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestVideoFromAnotherHome(t *testing.T) {
	_, _, _, home, _ := otherHome(t)
	addr := (&fakeRecorder{burst: true}).start(t, 2)
	u, _ := url.Parse(addr)
	u.Host = spokeHost("127.0.0.1", home.ID) + ":" + u.Port()
	u.User = url.UserPassword("admin", "secret")
	if w, h, err := pictureSize(t.Context(), u.String()); err != nil || w == 0 || h == 0 {
		t.Errorf("%d x %d: %v", w, h, err)
	}
	if picture, err := frame(t.Context(), u.String()); err != nil || !bytes.HasPrefix(picture, []byte("\xff\xd8")) {
		t.Errorf("no picture: %v", err)
	}
	hub.drop(home.ID)
	u.Host = spokeHost("127.0.0.1", home.ID+1)
	if _, err := frame(t.Context(), u.String()); !errors.Is(err, errSpokeAway) {
		t.Errorf("a home that is away: %v", err)
	}
}

func TestSpokeStaysOnItsNetwork(t *testing.T) {
	_, _, _, home, _ := otherHome(t)
	for _, addr := range []string{"127.0.0.9:1", "127.0.1.1:80", "8.8.8.8:53", "10.0.0.1:80", "169.254.169.254:80"} {
		_, err := hub.get(home.ID).ask(t.Context(), spoke.Call{Do: "dial", Address: addr})
		if err == nil || err.Error() != "not on this network" {
			t.Errorf("%s: %v", addr, err)
		}
	}
	if answers := spoke.Ask(t.Context(), spoke.Question{To: "8.8.8.8:3702"}); answers != nil {
		t.Error("asked somebody outside")
	}
}

func TestSpokeNeedsTLSAndItsKey(t *testing.T) {
	_, p, _, _, key := otherHome(t)
	if _, err := spoke.Join(t.Context(), "http://127.0.0.1:1", "x"); err == nil || !strings.Contains(err.Error(), "https") {
		t.Errorf("joined without TLS: %v", err)
	}
	if err := (spoke.Config{Hub: key.Hub, Token: "wrong"}).Run(t.Context()); !errors.Is(err, spoke.ErrRemoved) {
		t.Errorf("wrong key: %v", err)
	}
	spoke.Roots = x509.NewCertPool() // now nobody vouches for the hub
	if err := key.Reach(t.Context()); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("a hub with an unknown certificate: %v", err)
	}
	for _, path := range []string{"/spoke/AAAAAAAAAAAAAAAAAAAAAAAAAA", "/spoke/AAAAAAAAAAAAAAAAAAAAAAAAAA/linux-amd64", "/spoke/AAAAAAAAAAAAAAAAAAAAAAAAAA/install.sh", "/spoke-program/linux-amd64"} {
		if resp, err := p.srv.Client().Get(p.srv.URL + path); err != nil || resp.StatusCode != 404 {
			t.Errorf("%s: %v %v", path, resp.StatusCode, err)
		}
	}
}

// A home that was linked before spokes had keys gets one, and its token ends. Video has a connection of its own.
func TestOwnKeyAndOwnWayForVideo(t *testing.T) {
	a, _, _, home, key := otherHome(t)
	row := func() (token, public string) {
		if err := a.store.db.QueryRow(`SELECT COALESCE(token_hash, ''), COALESCE(public_key, '') FROM spokes WHERE id = $1`, home.ID).Scan(&token, &public); err != nil {
			t.Fatal(err)
		}
		return token, public
	}
	until := func(what string, ready func() bool) {
		t.Helper()
		for start := time.Now(); !ready(); time.Sleep(10 * time.Millisecond) {
			if time.Since(start) > 10*time.Second {
				t.Fatal(what)
			}
		}
	}
	if token, public := row(); token != "" || public == "" || public != key.Public() || key.Token != "" {
		t.Errorf("joined with %q %q", token, public)
	}
	l := hub.get(home.ID)
	video := func() bool { hub.mu.Lock(); defer hub.mu.Unlock(); return l.video != nil }
	until("no connection for video", video)
	cameraAt(t, "127.0.0.2", "8898")
	used := func() int { hub.mu.Lock(); defer hub.mu.Unlock(); return l.video.NumStreams() }
	conn, err := dialCamera(forVideo(t.Context()), 5*time.Second, spokeHost("127.0.0.2", home.ID)+":8898")
	if err != nil {
		t.Fatal(err)
	}
	if used() != 1 {
		t.Error("video goes the way of commands")
	}
	conn.Close()

	// Knowing the public key is not enough.
	thief := spoke.Config{Hub: key.Hub}.WithKey()
	a.store.db.Exec(`UPDATE spokes SET public_key = $1 WHERE id = $2`, thief.Public(), home.ID)
	if err := key.Run(t.Context()); !errors.Is(err, spoke.ErrRemoved) {
		t.Errorf("a key that the hub does not know: %v", err)
	}

	// As in a home from before.
	a.store.db.Exec(`UPDATE spokes SET public_key = NULL, token_hash = $1 WHERE id = $2`, hashToken("old"), home.ID)
	old := spoke.Config{Hub: key.Hub, Token: "old"}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- old.WithKey().Run(ctx) }()
	until("no key after the change", func() bool { token, public := row(); return token == "" && public != "" })
	stop()
	<-ended
	if err := old.Run(t.Context()); !errors.Is(err, spoke.ErrRemoved) {
		t.Errorf("the old token still works: %v", err)
	}
}

// While a new version goes around, the hub works with the spokes of the version before, and this one too: a spoke that
// says nothing of what it keeps connects and gets everything as before.
func TestSpokeFromBeforeSaysLess(t *testing.T) {
	for text, want := range map[string]string{
		`{"host":"pi","os":"linux","arch":"arm64","sum":"a","built":5}`:              "",
		`{"host":"pi","os":"linux","arch":"arm64","sum":"a","before":"b","new":[1]}`: "b", // or one from later says more
	} {
		var h spoke.Hello
		if err := json.Unmarshal([]byte(text), &h); err != nil || h.Sum != "a" || h.Before != want || h.Lost != "" {
			t.Errorf("%s: %+v %v", text, h, err)
		}
	}
}

// A stolen machine is shut out at once, and the home keeps its cameras. It gets in again only when an admin says so.
func TestLockedSpokeStaysOut(t *testing.T) {
	a, p, token, home, key := otherHome(t)
	cameraAt(t, "127.0.0.2", "8897")
	path := "/api/spokes/" + jsonOf(home.ID)
	call := func(method, path string, in any, want int) string {
		t.Helper()
		status, body := p.api(method, path, token, in)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, body)
		}
		return body
	}
	state := func() (n nodeView) {
		t.Helper()
		var page struct{ Nodes []nodeView }
		if err := json.Unmarshal([]byte(call("GET", "/api/nodes", nil, 200)), &page); err != nil || len(page.Nodes) != 2 {
			t.Fatalf("%v %+v", err, page)
		}
		return page.Nodes[1]
	}
	call("POST", "/api/cameras", map[string]string{"name": "Sân ba mẹ", "url": "http://" + spokeHost("127.0.0.2", home.ID) + ":8897/onvif/device_service", "username": "admin", "password": "s3cret&"}, 201)
	var unused spokeInfo
	json.Unmarshal([]byte(call("POST", path+"/link", nil, 200)), &unused)
	address, code, _ := strings.Cut(unused.Link, "/spoke/")

	if status, _ := p.api("POST", path+"/lock", signedIn(t, a, operator), nil); status != 403 {
		t.Errorf("an operator may lock: %d", status)
	}
	call("POST", "/api/spokes/77/lock", nil, 404)
	l := hub.get(home.ID)
	call("POST", path+"/lock", nil, 204)
	select {
	case <-l.session.CloseChan():
	case <-time.After(5 * time.Second):
		t.Fatal("still connected")
	}
	if n := state(); n.State != "locked" || n.LockedAt == 0 || n.Online || n.Cameras != 1 {
		t.Errorf("%+v", n)
	}
	if err := key.Run(t.Context()); !errors.Is(err, spoke.ErrRemoved) {
		t.Errorf("a locked machine: %v", err)
	}
	if _, err := spoke.Join(t.Context(), address, code); !errors.Is(err, spoke.ErrCode) {
		t.Errorf("a link from before still works: %v", err)
	}
	if programs, _, err := a.programs(time.Now()); err != nil || len(programs) != 0 {
		t.Errorf("updates wait for a locked one: %+v %v", programs, err)
	}

	connects := func(key spoke.Config) {
		t.Helper()
		ctx, stop := context.WithCancel(context.Background())
		ended := make(chan error, 1)
		go func() { ended <- key.Run(ctx) }()
		t.Cleanup(func() { stop(); <-ended })
		for start := time.Now(); hub.get(home.ID) == nil; time.Sleep(10 * time.Millisecond) {
			if time.Since(start) > 10*time.Second {
				t.Fatal("does not connect")
			}
		}
	}
	call("DELETE", path+"/lock", nil, 204)
	connects(key)
	back := func() nodeView { // the first connection may try again too, and then takes the place of this one
		n := state()
		for start := time.Now(); !n.Online && time.Since(start) < 5*time.Second; n = state() {
			time.Sleep(10 * time.Millisecond)
		}
		return n
	}
	if n := back(); n.State == "locked" || n.LockedAt != 0 || !n.Online {
		t.Errorf("unlocked: %+v", n)
	}

	// Another machine takes its place. The locked one stays out.
	call("POST", path+"/lock", nil, 204)
	for start := time.Now(); hub.get(home.ID) != nil && time.Since(start) < 5*time.Second; time.Sleep(10 * time.Millisecond) {
	}
	json.Unmarshal([]byte(call("POST", path+"/link", nil, 200)), &unused)
	address, code, _ = strings.Cut(unused.Link, "/spoke/")
	other, err := spoke.Join(t.Context(), address, code)
	if err != nil {
		t.Fatal(err)
	}
	connects(other)
	if n := back(); n.LockedAt != 0 || !n.Online || n.Cameras != 1 {
		t.Errorf("replaced: %+v", n)
	}
	if err := key.Run(t.Context()); !errors.Is(err, spoke.ErrRemoved) {
		t.Errorf("the replaced machine: %v", err)
	}
}

// Somebody who only has the public key sends it, and cannot answer the riddle.
func TestPublicKeyAloneIsNoKey(t *testing.T) {
	_, p, _, home, key := otherHome(t)
	before := hub.get(home.ID)
	ws, resp, err := websocket.Dial(t.Context(), p.srv.URL+"/spoke/link", &websocket.DialOptions{HTTPClient: p.srv.Client(), HTTPHeader: http.Header{spoke.KeyHeader: {key.Public()}, "X-Spoke": {"{}"}}})
	if err != nil || resp.Header.Get(spoke.ProveHeader) == "" {
		t.Fatal(err)
	}
	ws.Read(t.Context())
	ws.Write(t.Context(), websocket.MessageBinary, make([]byte, 64))
	if _, _, err := ws.Read(t.Context()); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Error(err)
	}
	if hub.get(home.ID) != before {
		t.Error("somebody else took the place of this home")
	}
}

// One folder, one Networks and one Policy for the whole run: links of earlier tests may still be reading them.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "spoke")
	if err != nil {
		panic(err)
	}
	spokeDir = dir
	networks := spoke.Networks
	spoke.Networks = func() []netip.Prefix {
		if loopbackHome.Load() {
			return []netip.Prefix{netip.MustParsePrefix("127.0.0.9/28")}
		}
		return networks()
	}
	policy := spoke.Policy
	spoke.Policy = func(data json.RawMessage) error {
		if f := homePolicy.Load(); f != nil {
			return (*f)(data)
		}
		return policy(data)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestSpokeDownloadNamesItsHub(t *testing.T) {
	_, p, token, home, _ := otherHome(t)
	program := filepath.Join(spokeDir, "windows-amd64")
	t.Cleanup(func() { os.Remove(program); spokeSums.Clear() })
	os.WriteFile(program, []byte("MZ"), 0o600)
	_, body := p.api("POST", "/api/spokes/"+jsonOf(home.ID)+"/link", token, nil)
	json.Unmarshal([]byte(body), &home)
	resp, err := p.srv.Client().Get(home.Link + "/windows-amd64")
	if err != nil {
		t.Fatal(err)
	}
	address, code, _ := strings.Cut(strings.TrimPrefix(home.Link, "https://"), "/spoke/")
	if name := resp.Header.Get("Content-Disposition"); !strings.Contains(name, "~"+strings.ReplaceAll(address, ":", "_")+"~"+code+".exe") {
		t.Error(name)
	}
	resp, _ = p.srv.Client().Get(home.Link)
	page := new(bytes.Buffer)
	page.ReadFrom(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(page.String(), "Nhà ba mẹ") || !strings.Contains(page.String(), home.Link+"/windows-amd64") {
		t.Errorf("%d %s", resp.StatusCode, page)
	}
}

func TestMakersSayWhatTheyAre(t *testing.T) {
	tapo := append(make([]byte, 16), `{"result":{"device_type":"SMART.IPCAMERA","device_model":"C200","mac":"AA-BB-CC-DD-EE-FF"},"error_code":0}`...)
	plug := append(make([]byte, 16), `{"result":{"device_type":"SMART.TAPOPLUG","device_model":"P100"}}`...)
	dahua := append(make([]byte, 32), `{"mac":"14:a7:8b:00:00:01","method":"client.notifyDevInfo","params":{"deviceInfo":{"DeviceClass":"NVR","DeviceType":"DHI-NVR2108HS","HttpPort":80,"Vendor":"Private"}}}`+"\n\x00"...)
	hik := `<?xml version="1.0" encoding="UTF-8"?><ProbeMatch><Types>inquiry</Types><DeviceDescription>DS-2CD2143G2-I</DeviceDescription><MAC>44-19-b6-00-00-01</MAC><HttpPort>80</HttpPort></ProbeMatch>`
	for name, c := range map[string]struct {
		read  func([]byte) (discovered, bool)
		data  []byte
		brand string
		kind  string
	}{
		"Tapo": {readTPLink, tapo, "tapo", "camera"}, "plug": {readTPLink, plug, "", ""}, "Dahua": {readDahua, dahua, "dahua", "recorder"},
		"Hikvision": {readHikvision, []byte(hik), "hikvision", "camera"}, "noise": {readHikvision, []byte("<Probe/>"), "", ""},
		"short": {readTPLink, []byte("x"), "", ""}, "no JSON": {readDahua, []byte("x"), "", ""},
	} {
		d, ok := c.read(c.data)
		if ok != (c.brand != "") {
			t.Errorf("%s: %v %+v", name, ok, d)
		}
		if !ok {
			continue
		}
		list := describe(t.Context(), nil, map[string]discovered{"192.168.1.7": d}, nil, onvifURL)
		if len(list) != 1 || list[0].Brand != c.brand || list[0].Kind != c.kind || !list[0].Closed || list[0].Model == "" || list[0].MAC == "" {
			t.Errorf("%s: %+v", name, list)
		}
	}
	// A camera whose doors are all shut still has its maker's network card. A lamp by TP-Link is no camera.
	list := describe(t.Context(), nil, nil, map[string]string{"192.168.1.8": "ec:71:db:00:00:01", "192.168.1.9": "00:31:92:00:00:01"}, onvifURL)
	if len(list) != 1 || list[0].Maker != "Reolink" {
		t.Errorf("%+v", list)
	}
	for model, kind := range map[string]string{"DS-7608NI-K2": "recorder", "DS-2DE4425IW-DE": "ptz", "DS-KV6113-WPE1": "doorbell", "IPC-HDW2431T": "camera", "NVR4108": "recorder", "Tapo D230": "doorbell", "": "camera"} {
		if got := kindOf(model); got != kind {
			t.Errorf("%s: %s, want %s", model, got, kind)
		}
	}
}

func TestMessagesBetweenHubAndSpoke(t *testing.T) {
	got := make(chan string, 2)
	oldConnected := spoke.Connected
	t.Cleanup(func() { spoke.Connected = oldConnected; delete(spokeCalls, "hello"); delete(spokeCalls, "broken") })
	spokeCalls["broken"] = func(*app, context.Context, int64, json.RawMessage) (any, error) { panic("a mistake") }
	setPolicy(t, func(data json.RawMessage) error {
		if data[0] == '[' { // the home's own rules, sent as it connects, are an object
			got <- string(data)
		}
		return nil
	})
	spoke.Connected = func(ctx context.Context, tell func(context.Context, string, any) (json.RawMessage, error)) {
		if _, err := tell(ctx, "broken", nil); err == nil { // our mistake there costs this answer, and not the connection
			t.Error("a broken part answered")
		}
		answer, err := tell(ctx, "hello", 7)
		if _, unknown := tell(ctx, "nonsense", nil); err != nil || unknown == nil {
			t.Error(err, unknown)
		}
		got <- string(answer)
	}
	spokeCalls["hello"] = func(_ *app, _ context.Context, id int64, data json.RawMessage) (any, error) {
		return map[string]any{"from": id, "data": data}, nil
	}
	_, _, _, home, _ := otherHome(t)
	if answer, want := <-got, `{"data":7,"from":`+jsonOf(home.ID)+`}`; answer != want {
		t.Errorf("%s, want %s", answer, want)
	}
	if err := hub.sendPolicy(t.Context(), home.ID, []int{1}); err != nil || <-got != "[1]" {
		t.Error(err)
	}
	if err := hub.sendPolicy(t.Context(), home.ID+1, nil); !errors.Is(err, errSpokeAway) {
		t.Error(err)
	}
}

// The card must unpack as one image, with the link where the program looks for it.
func TestCardForRaspberryPi(t *testing.T) {
	_, p, token, home, _ := otherHome(t)
	t.Cleanup(func() {
		os.Remove(filepath.Join(spokeDir, "raspberry-pi.start"))
		os.Remove(filepath.Join(spokeDir, "raspberry-pi.rest.gz"))
	})
	var rest bytes.Buffer
	zip := gzip.NewWriter(&rest)
	zip.Write([]byte("the rest"))
	zip.Close()
	os.WriteFile(filepath.Join(spokeDir, "raspberry-pi.start"), make([]byte, 4<<20), 0o600)
	os.WriteFile(filepath.Join(spokeDir, "raspberry-pi.rest.gz"), rest.Bytes(), 0o600)
	_, body := p.api("POST", "/api/spokes/"+jsonOf(home.ID)+"/link", token, nil)
	json.Unmarshal([]byte(body), &home)
	resp, err := p.srv.Client().Get(home.Link + "/raspberry-pi")
	if err != nil || resp.StatusCode != 200 {
		t.Fatal(resp, err)
	}
	unzip, err := gzip.NewReader(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	card, err := io.ReadAll(unzip)
	if err != nil || len(card) != 4<<20+8 || !bytes.HasSuffix(card, []byte("the rest")) || !bytes.HasPrefix(card[1<<20:], []byte("BUDDY-SPOKE-LINK\n"+home.Link+"\n")) {
		t.Errorf("%d bytes, %v", len(card), err)
	}
}
