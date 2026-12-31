package main

// Our own Zigbee driver in the app, against the stand-in stick of os/try/stick. Both are Rust programs that have to be
// built first: BV_TEST_ZIGBEE and BV_TEST_STICK say where they are, or else these trials are left out.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

type standIn struct {
	t     *testing.T
	in    io.Writer
	lines chan []string
	path  string
}

func newStandIn(t *testing.T, program string) *standIn {
	cmd := exec.Command(program)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	s := &standIn{t: t, in: in, lines: make(chan []string, 1000)}
	go func() {
		for lines := bufio.NewScanner(out); lines.Scan(); {
			s.lines <- strings.Fields(lines.Text())
		}
	}()
	s.path = s.next("port")[1]
	return s
}

// next waits for the stick's next line that begins with this word.
func (s *standIn) next(word string) []string {
	s.t.Helper()
	for {
		select {
		case l := <-s.lines:
			if l[0] == word {
				return l
			}
		case <-time.After(20 * time.Second):
			s.t.Fatalf("the stick says nothing of %q", word)
		}
	}
}

// do gives the stick an order and tells when it was done.
func (s *standIn) do(words string) (bool, time.Time) {
	s.t.Helper()
	fmt.Fprintln(s.in, words)
	l := s.next("done")
	at, _ := strconv.ParseInt(l[len(l)-1], 10, 64)
	return l[1] == "true", time.UnixMicro(at)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for start := time.Now(); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Since(start) > 30*time.Second {
			t.Fatal("never: " + what)
		}
	}
}

// driverPID finds the driver that keeps this state file.
func driverPID(state string) int {
	list, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, path := range list {
		if raw, _ := os.ReadFile(path); strings.Contains(string(raw), state) {
			pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(path)))
			return pid
		}
	}
	return 0
}

func TestOwnZigbee(t *testing.T) {
	driver, program := os.Getenv("BV_TEST_ZIGBEE"), os.Getenv("BV_TEST_STICK")
	if driver == "" || program == "" {
		t.Skip("BV_TEST_ZIGBEE and BV_TEST_STICK are not set")
	}
	zigbeeHome(t)
	oldBin, oldDev := zigbeeBin, devDir
	t.Cleanup(func() { zigbeeBin, devDir = oldBin, oldDev })
	zigbeeBin, devDir = driver, t.TempDir()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := spoke.GatewayPort
	spoke.GatewayPort = uint16(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	a, p, token, _, _ := otherHome(t)
	stopped := a.startZigbee(t.Context())
	go a.watchNodes(t.Context())
	t.Cleanup(func() { <-stopped; a.nodes.station.Forget(); a.nodes.station.Own, spoke.GatewayPort = nil, port })

	stick := newStandIn(t, program)
	node := filepath.Join(devDir, "ttyUSB0")
	plug := func() {
		os.Symlink(stick.path, node)
		plugIn(t, "ttyUSB0", "10c4", "ea60", "Nabu Casa", "SkyConnect", "5e1f")
	}
	call := func(method, path string, in any, want int) string {
		t.Helper()
		status, body := p.api(method, path, token, in)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, body)
		}
		return body
	}
	here := func() gatewayView {
		t.Helper()
		var list []gatewayView
		body := call("GET", "/api/gateways", nil, 200)
		if err := json.Unmarshal([]byte(body), &list); err != nil || list[0].Zigbee == nil || !list[0].Zigbee.Own {
			t.Fatal(body)
		}
		if raw, err := a.store.zigbeeNetwork(); err == nil && raw != nil {
			if key, _, _ := strings.Cut(strings.SplitN(string(raw), `"key": "`, 2)[1], `"`); strings.Contains(body, key) {
				t.Error("the key is told")
			}
		}
		return list[0]
	}
	phase := func(want string) { t.Helper(); eventually(t, want, func() bool { return here().Zigbee.Phase == want }) }
	thing := func(id string) *spoke.Thing {
		t.Helper()
		g := here()
		if i := slices.IndexFunc(g.Things, func(x spoke.Thing) bool { return x.ID == id }); i >= 0 {
			return &g.Things[i]
		}
		return nil
	}
	has := func(id, point string, value float64) func() bool {
		return func() bool {
			x := thing(id)
			return x != nil && x.Online && slices.ContainsFunc(x.Points, func(p spoke.Point) bool { return p.ID == point && p.Value != nil && *p.Value == value })
		}
	}
	const door, socket = "zigbee/0x00124b0000000003", "zigbee/0x0017880100000002"

	// found, and one question adds it
	plug()
	if z := here().Zigbee; !z.Ready || len(z.Sticks) != 1 || z.Sticks[0].Adapter != "ember" {
		t.Fatalf("%+v", z)
	}
	call("PUT", "/api/nodes/0/gateway", map[string]bool{"on": true}, 200)
	call("PUT", "/api/zigbee", map[string]any{"on": true, "port": node}, 204)
	phase("running")

	// pair
	call("PUT", "/api/zigbee/pairing", map[string]bool{"on": true}, 204)
	if here().Zigbee.Until == 0 {
		t.Error("not letting in")
	}
	for _, name := range []string{"door", "plug"} {
		if ok, _ := stick.do("join " + name); !ok {
			t.Fatal(name + " was not let in")
		}
	}
	eventually(t, "the door", has(door, "contact", 0))
	eventually(t, "the socket", has(socket, "state", 1))

	// a reading, a sensor, a light, a flow
	call("POST", "/api/sensors", map[string]any{"node": 0, "kind": "device", "address": door, "field": "contact", "measures": "contact", "name": "Cửa", "unit": "", "low": nil, "high": nil}, 204)
	call("POST", "/api/gadgets", map[string]any{"node": 0, "device": socket, "option": "state", "kind": "light", "name": "Đèn"}, 204)
	var sensor, gadget struct{ ID int64 }
	if err := a.store.db.QueryRow(`SELECT (SELECT id FROM sensors), (SELECT id FROM gadgets)`).Scan(&sensor.ID, &gadget.ID); err != nil {
		t.Fatal(err)
	}
	call("POST", "/api/automations", map[string]any{"name": "Mở cửa bật đèn", "enabled": true, "when": map[string]any{"kind": "sensor", "sensors": []int64{sensor.ID}, "becomes": "high"}, "ifs": []any{}, "thens": []any{map[string]any{"kind": "switch", "gadget": gadget.ID, "seconds": 3600}}}, 200)

	// an order: done when the driver says so
	call("POST", fmt.Sprintf("/api/gadgets/%d/switch", gadget.ID), map[string]bool{"on": false}, 204)
	stick.next("order")
	eventually(t, "switched off", has(socket, "state", 0))

	// a dimmer and a curtain: the level and the stop reach the devices through the driver
	const lamp, shade = "zigbee/0x0017880100000001", "zigbee/0x0017880100000009"
	for _, name := range []string{"lamp", "shade"} {
		if ok, _ := stick.do("join " + name); !ok {
			t.Fatal(name + " was not let in")
		}
	}
	point := func(id, measures string) (found string) {
		eventually(t, measures, func() bool {
			if x := thing(id); x != nil {
				for _, p := range x.Points {
					if p.Measures == measures && p.Value != nil {
						found = p.ID
					}
				}
			}
			return found != ""
		})
		return found
	}
	press := func(device, option, kind, name string, body map[string]any) {
		t.Helper()
		call("POST", "/api/gadgets", map[string]any{"node": 0, "device": device, "option": option, "kind": kind, "name": name}, 204)
		var id int64
		if err := a.store.db.QueryRow(`SELECT id FROM gadgets WHERE name = $1`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		call("POST", fmt.Sprintf("/api/gadgets/%d/switch", id), body, 204)
	}
	// a ZCL order: frame control, sequence, command, then what it carries
	ordered := func(command, carries string) {
		t.Helper()
		if l := stick.next("order"); len(l[2]) < 6 || l[2][4:6] != command || !strings.HasPrefix(l[2][6:], carries) {
			t.Errorf("ordered %v, not command %s %s", l, command, carries)
		}
	}
	on := point(lamp, spoke.OnOff)
	point(lamp, spoke.Level)
	press(lamp, on, "light", "Đèn mờ", map[string]any{"on": true, "level": 40})
	ordered("04", "66") // move to level 102 of 254, and on with it
	cover := point(shade, spoke.Position)
	press(shade, cover, "curtain", "Rèm", map[string]any{"level": 30})
	ordered("05", "46") // 70 % lifted
	var curtain int64
	a.store.db.QueryRow(`SELECT id FROM gadgets WHERE name = 'Rèm'`).Scan(&curtain)
	call("POST", fmt.Sprintf("/api/gadgets/%d/switch", curtain), map[string]any{"stop": true}, 204)
	ordered("02", "")
	if _, err := a.store.db.Exec(`DELETE FROM gadgets WHERE name <> 'Đèn'`); err != nil {
		t.Fatal(err)
	}

	// from the stick's frame to the flow's order leaving
	var took []time.Duration
	judged := func(state string) func() bool {
		return func() bool {
			var now string
			a.store.db.QueryRow(`SELECT state FROM sensors`).Scan(&now)
			return now == state
		}
	}
	eventually(t, "the sensor at work", judged("ok"))
	// BV_ROUNDS and BV_PACE measure longer and faster: the order goes before anything is written, see atonce.go.
	rounds, pace := 100, 150*time.Millisecond
	if testing.Short() {
		rounds = 3
	}
	if n, err := strconv.Atoi(os.Getenv("BV_ROUNDS")); err == nil {
		rounds = n
	}
	if d, err := time.ParseDuration(os.Getenv("BV_PACE")); err == nil {
		pace = d
	}
	for range rounds {
		time.Sleep(pace)
		_, wrote := stick.do("alarm door 1")
		l := stick.next("order")
		at, _ := strconv.ParseInt(l[len(l)-1], 10, 64)
		took = append(took, time.UnixMicro(at).Sub(wrote))
		time.Sleep(pace)
		stick.do("alarm door 0")
	}
	slices.Sort(took)
	t.Logf("frame at the port to the flow's order at the port, %d rounds: median %v, p99 %v, most %v", rounds, took[rounds/2], took[rounds*99/100-1], took[rounds-1])
	// readings quicker than one a second run ahead of the clock by up to 5 s, and are then not kept
	time.Sleep(6 * time.Second)
	stick.do("alarm door 1")
	eventually(t, "open", judged("high"))
	time.Sleep(1100 * time.Millisecond)
	stick.do("alarm door 0")
	eventually(t, "closed", judged("ok"))

	// the network is in the database, sealed
	state := filepath.Join(zigbeeDir, "zigbee.json")
	same := func() bool {
		file, _ := os.ReadFile(state)
		kept, err := a.store.zigbeeNetwork()
		return err == nil && len(file) > 0 && string(file) == string(kept)
	}
	eventually(t, "the network in the database", same)
	var sealed []byte
	a.store.db.QueryRow(`SELECT zigbee_enc FROM gateways WHERE spoke_id IS NULL`).Scan(&sealed)
	if len(sealed) == 0 || strings.Contains(string(sealed), "network_key") {
		t.Error("not sealed")
	}

	// the driver dies: it comes back by itself, and nothing is paired again
	pid := driverPID(state)
	if pid == 0 {
		t.Fatal("no driver")
	}
	if process, err := os.FindProcess(pid); err != nil || process.Kill() != nil {
		t.Fatal("not killed", err)
	}
	phase("failed")
	if x := thing(door); x == nil || x.Online {
		t.Error("the door seems to be heard while nothing listens", x)
	}
	phase("running")
	eventually(t, "the door again", has(door, "contact", 0))

	// pulled out: the app says so and the rest runs on; put in again, it goes on by itself
	os.Remove(node)
	os.RemoveAll(filepath.Join(ttyDir, "ttyUSB0"))
	phase("gone")
	eventually(t, "offline", func() bool { x := thing(door); return x != nil && !x.Online })
	call("POST", fmt.Sprintf("/api/gadgets/%d/switch", gadget.ID), map[string]bool{"on": true}, 500) // as for any device that is not there
	plug()
	phase("running")
	eventually(t, "the door back", has(door, "contact", 0))
	select {
	case l := <-stick.lines:
		if l[0] == "order" {
			t.Error("an old order was sent again", l)
		}
	case <-time.After(time.Second):
	}

	// a backup restored, or a new machine: without its file, the driver gets the database's
	call("PUT", "/api/zigbee", map[string]bool{"on": false}, 204)
	eventually(t, "no driver", func() bool { return driverPID(state) == 0 })
	eventually(t, "the last state in the database", same)
	os.Remove(state)
	os.Remove(state + ".kept")
	call("PUT", "/api/zigbee", map[string]any{"on": true, "port": node}, 204)
	phase("running")
	eventually(t, "the devices from the database", has(socket, "state", 1))

	// and one that is pulled out while the port stays is told as not answering
	stick.do("pull")
	eventually(t, "silent", func() bool {
		z := here().Zigbee
		return z.Phase == "failed" && strings.Contains(z.Problem, "không trả lời")
	})
}
