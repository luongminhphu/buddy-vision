package main

import (
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// plugIn makes a USB serial port as Linux shows one in /sys.
func plugIn(t *testing.T, port, vendor, product, maker, name, serial string) {
	t.Helper()
	usb := filepath.Join(filepath.Dir(ttyDir), "usb", port)
	inside := filepath.Join(usb, "1-1:1.0", port)
	tty := filepath.Join(ttyDir, port)
	os.RemoveAll(tty)
	for _, dir := range []string{inside, tty} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for file, text := range map[string]string{"idVendor": vendor, "idProduct": product, "manufacturer": maker, "product": name, "serial": serial} {
		os.WriteFile(filepath.Join(usb, file), []byte(text+"\n"), 0o644)
	}
	if err := os.Symlink(inside, filepath.Join(tty, "device")); err != nil {
		t.Fatal(err)
	}
}

func zigbeeHome(t *testing.T) {
	oldZigbee, oldTTY, oldUpdate := zigbeeDir, ttyDir, updateDir
	t.Cleanup(func() { zigbeeDir, ttyDir, updateDir = oldZigbee, oldTTY, oldUpdate })
	zigbeeDir, ttyDir, updateDir = t.TempDir(), filepath.Join(t.TempDir(), "tty"), t.TempDir()
	for _, dir := range []string{"ask", "state"} {
		os.Mkdir(filepath.Join(updateDir, dir), 0o755)
	}
}

func TestFindSticks(t *testing.T) {
	zigbeeHome(t)
	if got := findSticks(); len(got) != 0 {
		t.Error("no USB at all:", got)
	}
	for _, c := range []struct {
		vendor, product, maker, name string
		adapter                      string
		found                        bool
	}{
		{"10c4", "ea60", "ITEAD", "SONOFF Zigbee 3.0 USB Dongle Plus V2", "ember", true},
		{"10c4", "ea60", "ITead", "Sonoff Zigbee 3.0 USB Dongle Plus", "zstack", true},
		{"10c4", "ea60", "SMLIGHT", "SMLIGHT SLZB-07", "ember", true},
		{"1cf1", "0030", "dresden elektronik", "ConBee II", "deconz", true},
		{"1a86", "7523", "", "USB Serial", "", true}, // may be one, the admin has to say
		{"046d", "c52b", "Logitech", "USB Receiver", "", false},
	} {
		plugIn(t, "ttyUSB0", c.vendor, c.product, c.maker, c.name, "a1\nb2")
		got := findSticks()
		if (len(got) == 1) != c.found || c.found && (got[0].Adapter != c.adapter || got[0].Port != "/dev/ttyUSB0" || !strings.Contains(got[0].Name, c.name) || strings.ContainsAny(got[0].id, "\n=")) {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

// Plain serial cables all call themselves the same. A port that was not chosen is never opened.
func TestCablesAlike(t *testing.T) {
	zigbeeHome(t)
	cable := func(port string) { plugIn(t, port, "10c4", "ea60", "Silicon Labs", "CP2102", "0001") }
	named := func(port string) { plugIn(t, port, "10c4", "ea60", "Nabu Casa", "SkyConnect", "0001") }
	out := func(port string) { os.RemoveAll(filepath.Join(ttyDir, port)) }
	choose := func(port string) {
		t.Helper()
		for _, s := range findSticks() {
			if filepath.Base(s.Port) == port {
				s.Adapter = "ember"
				if err := writeZigbee(s, "k"); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatal("not found", port)
	}
	want := func(port string) {
		t.Helper()
		followStick()
		now, ok := chosenStick()
		if ok != (port != "") || ok && filepath.Base(now.Port) != port {
			t.Errorf("want %q, got %v %+v", port, ok, now)
		}
		if port == "" && !strings.HasSuffix(fact(zigbeeSettings(), "port"), "USB1") {
			t.Error("the choice was moved:", zigbeeSettings())
		}
	}
	cable("ttyUSB0")
	cable("ttyUSB1")
	choose("ttyUSB1")
	want("ttyUSB1") // not the first of that name
	out("ttyUSB1")
	want("") // the other cable is not it, though it is the only one left
	cable("ttyUSB1")
	want("ttyUSB1")

	out("ttyUSB0")
	out("ttyUSB1")
	named("ttyUSB1")
	named("ttyUSB2")
	choose("ttyUSB1")
	want("ttyUSB1")
	out("ttyUSB1")
	named("ttyUSB3")
	want("") // two of that name, neither where it was
	out("ttyUSB2")
	want("ttyUSB3") // one with that name: moved

	out("ttyUSB3") // a plain FTDI chip that names itself a Zigbee one is followed too
	mine := func(port string) { plugIn(t, port, "0403", "6001", "Maker", "Zigbee stick", "A1") }
	mine("ttyUSB1")
	choose("ttyUSB1")
	out("ttyUSB1")
	mine("ttyUSB4")
	want("ttyUSB4")

	// Settings from before the socket was kept, on a generic cable: taken over, without a click.
	out("ttyUSB4")
	cable("ttyUSB1")
	choose("ttyUSB1")
	set, _ := os.ReadFile(filepath.Join(zigbeeDir, "settings"))
	set = regexp.MustCompile(`(?m)^at=.*\n`).ReplaceAll(set, nil)
	os.WriteFile(filepath.Join(zigbeeDir, "settings"), set, 0o600)
	want("ttyUSB1")
	if fact(zigbeeSettings(), "at") == "" {
		t.Error("the socket was not kept")
	}
}

func TestZigbeeFromTheApp(t *testing.T) {
	zigbeeHome(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := spoke.GatewayPort
	spoke.GatewayPort = uint16(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	a, p, token, _, _ := otherHome(t)
	a.nodes.station.Helper = func() string { return fact(zigbeeSettings(), "key") } // as watchNodes does
	t.Cleanup(func() { a.nodes.station.Forget(); spoke.GatewayPort = port })
	call := func(method, path string, in any, want int) string {
		t.Helper()
		status, body := p.api(method, path, token, in)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, body)
		}
		return body
	}
	phase := func(want string) zigbeeView {
		t.Helper()
		var list []gatewayView
		body := call("GET", "/api/gateways", nil, 200)
		if json.Unmarshal([]byte(body), &list); len(list) != 2 || list[0].Zigbee == nil || list[1].Zigbee != nil || list[0].Zigbee.Phase != want {
			t.Fatalf("want %q: %s", want, body)
		}
		if key := fact(zigbeeSettings(), "key"); key != "" && strings.Contains(body, key) {
			t.Error("the key is told")
		}
		return *list[0].Zigbee
	}
	state := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	helper, heard := filepath.Join(updateDir, "state", "zigbee"), filepath.Join(zigbeeDir, "said")
	on := map[string]any{"on": true, "port": "/dev/ttyUSB0"}

	plugIn(t, "ttyUSB0", "10c4", "ea60", "Silicon Labs", "CP2102", "0001")
	if z := phase(""); z.Ready || z.On || len(z.Sticks) != 1 {
		t.Errorf("%+v", z)
	}
	call("PUT", "/api/zigbee", on, 422) // the gateway is off
	call("PUT", "/api/nodes/0/gateway", map[string]bool{"on": true}, 200)
	call("PUT", "/api/zigbee", on, 422) // no updater
	state(filepath.Join(updateDir, "state", "versions"), "checked="+strconv.FormatInt(time.Now().Unix(), 10)+"\n")
	call("PUT", "/api/zigbee", on, 400) // which chip?
	call("PUT", "/api/zigbee", map[string]any{"on": true, "port": "/dev/ttyUSB0", "adapter": "ember\nkey=x"}, 400)
	call("PUT", "/api/zigbee", map[string]any{"on": true, "port": "/dev/sda"}, 422)
	if phase("").On {
		t.Error("on after refusals")
	}
	on["adapter"] = "zstack"
	call("PUT", "/api/zigbee", on, 202)
	key := fact(zigbeeSettings(), "key")
	if set := zigbeeSettings(); len(key) < 20 || fact(set, "port") != "/dev/ttyUSB0" || fact(set, "adapter") != "zstack" || fact(set, "baud") != "115200" || fact(set, "flow") != "false" {
		t.Error(set)
	}
	phase("asked")
	os.Remove(filepath.Join(updateDir, "ask", "zigbee")) // as the updater does
	state(helper, "phase=fetching\n")
	phase("fetching")
	state(helper, "phase=failed\n")
	if z := phase("failed"); !strings.Contains(z.Problem, "Internet") {
		t.Error(z.Problem)
	}
	state(helper, "phase=started\n")
	phase("starting")
	at := strconv.FormatInt(time.Now().Unix()+1, 10)
	state(heard, "state=ended\nat="+at+"\nerror=\tzh: Error: Resource temporarily unavailable, cannot lock port\n")
	if z := phase("failed"); !strings.Contains(z.Problem, "phần mềm khác") {
		t.Error(z.Problem)
	}

	call("PUT", "/api/zigbee/pairing", map[string]bool{"on": true}, 502)
	z := newMQTTUser(t, spoke.HelperUser, key, spoke.HelperTopic+"/bridge/request/#")
	z.say(spoke.HelperTopic+"/bridge/state", `{"state":"online"}`)
	for start := time.Now(); !a.nodes.station.Zigbee().Online; time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > 10*time.Second {
			t.Fatal("never online")
		}
	}
	phase("running")
	go func() {
		<-z.heard
		z.say(spoke.HelperTopic+"/bridge/info", `{"permit_join":true,"permit_join_end":`+strconv.FormatInt(time.Now().Add(time.Minute).UnixMilli(), 10)+`}`)
	}()
	call("PUT", "/api/zigbee/pairing", map[string]bool{"on": true}, 204)
	call("POST", "/api/zigbee/remove", map[string]string{"device": "zigbee/0x1"}, 502)

	// Where the database can't be told, the stick stays chosen: else it would be taken up again by itself.
	if _, err := a.store.db.Exec(`CREATE FUNCTION no() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RAISE ''no''; END';
		CREATE TRIGGER no BEFORE UPDATE ON gateways FOR EACH ROW EXECUTE FUNCTION no()`); err != nil {
		t.Fatal(err)
	}
	call("PUT", "/api/zigbee", map[string]bool{"on": false}, 500)
	if len(zigbeeSettings()) == 0 {
		t.Error("off on this machine only")
	}
	if _, err := a.store.db.Exec(`DROP TRIGGER no ON gateways`); err != nil {
		t.Fatal(err)
	}
	call("PUT", "/api/zigbee", map[string]bool{"on": false}, 204)
	call("PUT", "/api/zigbee", map[string]bool{"on": false}, 204)
	if len(zigbeeSettings()) != 0 {
		t.Error("still on")
	}

	// Only admins.
	a.store.putUser("google", "op@gmail.com", operator)
	u, err := a.store.signIn("google", "op@gmail.com", "o", "Op")
	if err != nil {
		t.Fatal(err)
	}
	token, _ = a.store.createSession(u.ID)
	call("PUT", "/api/zigbee", on, 403)
	call("PUT", "/api/zigbee/pairing", map[string]bool{"on": true}, 403)
	call("POST", "/api/zigbee/remove", map[string]string{"device": "zigbee/0x1"}, 403)
}

// The helper outside downloads and starts the service when it is asked to, and tells how that went.
func TestUpdaterStartsZigbee(t *testing.T) {
	script, err := os.ReadFile("../deploy/docker/updater.sh")
	if err != nil {
		t.Skip("only the server is here")
	}
	for exit, want := range []string{"started", "failed"} {
		dir := t.TempDir()
		for name, text := range map[string]string{
			"updater.sh":        string(script),
			"update/ask/zigbee": "",
			"update/state/x":    "",
			"bin/git":           "#!/bin/sh\n",
			"bin/docker":        "#!/bin/sh\ncase \"$*\" in 'compose --profile zigbee up'*) grep phase \"$HOME/update/state/zigbee\" >\"$HOME/seen\"; exit " + strconv.Itoa(exit) + " ;; esac\n",
		} {
			os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		run := exec.Command("sh", filepath.Join(dir, "updater.sh"), "run")
		run.Env = []string{"HOME=" + dir, "PATH=" + filepath.Join(dir, "bin") + ":/usr/bin:/bin"}
		out, _ := run.CombinedOutput() // looking for a new version fails with this Git
		seen, _ := os.ReadFile(filepath.Join(dir, "seen"))
		if got, _ := os.ReadFile(filepath.Join(dir, "update", "state", "zigbee")); string(seen) != "phase=fetching\n" || !strings.HasPrefix(string(got), "phase="+want+"\n") {
			t.Errorf("%s: %q then %q\n%s", want, seen, got, out)
		}
		if _, err := os.Stat(filepath.Join(dir, "update", "ask", "zigbee")); err == nil {
			t.Error("the question is still there")
		}
	}
}

// After the second hub took over, or a backup came to a new machine, the network is here and no stick is chosen.
func TestZigbeeOnAnotherMachine(t *testing.T) {
	zigbeeHome(t)
	a, p, token, _, _ := otherHome(t)
	a.nodes.station.Own = &spoke.OwnZigbee{}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := a.store.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO gateways (spoke_id, is_on, password_enc, zigbee_enc) VALUES (NULL, true, $1, $2)`, a.store.seal([]byte("pw")), a.store.seal([]byte("a network")))
	out := func(port string) { os.RemoveAll(filepath.Join(ttyDir, port)) }
	quiet := func(why string) {
		t.Helper()
		if m, ok := a.zigbeeElsewhere(); ok {
			t.Error(why, m.title)
		}
	}
	plugIn(t, "ttyUSB0", "10c4", "ea60", "Nabu Casa", "SkyConnect", "1")
	quiet("never used")

	// The admin takes the stick into use, and it is remembered with the network; "stop using" is remembered too.
	used := func(want bool) {
		t.Helper()
		var got bool
		if err := a.store.db.QueryRow(`SELECT zigbee_used FROM gateways WHERE spoke_id IS NULL`).Scan(&got); err != nil || got != want {
			t.Fatal("used", got, err)
		}
	}
	for _, on := range []bool{true, false, true} {
		if status, body := p.api("PUT", "/api/zigbee", token, map[string]any{"on": on, "port": "/dev/ttyUSB0"}); status != 204 {
			t.Fatal(status, body)
		}
		used(on)
	}
	quiet("chosen here already")

	// Another machine: the database, no choice.
	os.Remove(filepath.Join(zigbeeDir, "settings"))
	out("ttyUSB0")
	plugIn(t, "ttyUSB0", "10c4", "ea60", "Silicon Labs", "CP2102", "0001") // could be anything
	m, ok := a.zigbeeElsewhere()
	if !ok || m.link != "/#/settings/gadgets" || len(zigbeeSettings()) != 0 {
		t.Fatal("a plain cable is taken, or nothing is said:", ok, m, zigbeeSettings())
	}
	quiet("said once")
	plugIn(t, "ttyUSB1", "10c4", "ea60", "Nabu Casa", "SkyConnect", "1")
	plugIn(t, "ttyUSB2", "10c4", "ea60", "Nabu Casa", "SkyConnect", "2")
	quiet("two to choose from, and it was said")
	out("ttyUSB2")
	m, ok = a.zigbeeElsewhere()
	if now, chosen := chosenStick(); !ok || !chosen || now.Port != "/dev/ttyUSB1" || m.link != "/#/settings/gadgets" {
		t.Fatal(ok, m, chosen, now)
	}
	quiet("done")
}
