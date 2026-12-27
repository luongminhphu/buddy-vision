package main

import (
	"encoding/binary"
	"encoding/json"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/netsampler/goflow2/v2/decoders/netflow"
)

func words(list ...uint16) (out []byte) {
	for _, x := range list {
		out = binary.BigEndian.AppendUint16(out, x)
	}
	return out
}

func long(x uint32) []byte { return binary.BigEndian.AppendUint32(nil, x) }

func ip4(s string) []byte { return netip.MustParseAddr(s).AsSlice() }

func join(parts ...[]byte) (out []byte) {
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func flowSet(id uint16, body []byte) []byte {
	return join(words(id, uint16(len(body)+4)), body)
}

func ipfix(sets ...[]byte) []byte {
	body := join(sets...)
	return join(words(10, uint16(len(body)+16)), long(1), long(1), long(7), body)
}

// What a UniFi gateway sends: addresses, the address behind the router's translation, and bytes.
var (
	flowTemplate   = flowSet(2, words(256, 4, 8, 4, 12, 4, 226, 4, 1, 8))
	sampleTemplate = flowSet(3, words(257, 3, 1, 302, 1, 396, 1, 397, 2))
)

func flowRecord(from, to, inside string, bytes uint32) []byte {
	return join(ip4(from), ip4(to), ip4(inside), long(0), long(bytes))
}

func TestReadFlows(t *testing.T) {
	templates := netflow.CreateTemplateSystem()
	data := flowSet(256, join(flowRecord("192.168.0.20", "8.8.8.8", "8.8.8.8", 1500), flowRecord("8.8.8.8", "203.0.113.9", "192.168.0.20", 90)))
	if list, _, err := readFlows(ipfix(data), templates); len(list) != 0 || err == nil {
		t.Error("read without a template")
	}
	list, sampled, err := readFlows(ipfix(flowTemplate, sampleTemplate, flowSet(257, join([]byte{1, 1}, words(511))), data), templates)
	if err != nil || len(list) != 2 || sampled != 512 || list[0].bytes != 1500 || list[1].inside != netip.MustParseAddr("192.168.0.20") {
		t.Errorf("%v %d %v", list, sampled, err)
	}
	v9 := func(sets ...[]byte) []byte {
		return join(words(9, uint16(len(sets))), long(1), long(1), long(1), long(7), join(sets...))
	}
	list, _, err = readFlows(v9(flowSet(0, words(300, 3, 8, 4, 12, 4, 1, 4)), flowSet(300, join(ip4("192.168.0.20"), ip4("1.1.1.1"), long(77)))), templates)
	if err != nil || len(list) != 1 || list[0].bytes != 77 {
		t.Errorf("NetFlow 9: %v %v", list, err)
	}
	if _, _, err := readFlows(words(5, 1, 0, 0), templates); err != errOldNetFlow {
		t.Error(err)
	}

	frame := join(make([]byte, 12), words(0x8100, 10, 0x0800), []byte{0x45}, make([]byte, 11), ip4("192.168.0.20"), ip4("9.9.9.9"), make([]byte, 2))
	header := join(long(1), long(1000), long(4), long(uint32(len(frame))), frame)
	sample := join(long(1), long(3), long(256), long(0), long(0), long(1), long(2), long(1), long(1), long(uint32(len(header))), header)
	packet := join(long(5), long(1), ip4("192.168.0.2"), long(0), long(1), long(1), long(1), long(1), long(uint32(len(sample))), sample)
	list, sampled, err = readFlows(packet, templates)
	if err != nil || sampled != 256 || len(list) != 1 || list[0].bytes != 256_000 || list[0].to != netip.MustParseAddr("9.9.9.9") {
		t.Errorf("sFlow: %v %d %v", list, sampled, err)
	}
	for _, whole := range [][]byte{ipfix(flowTemplate, data), packet, v9(flowSet(0, words(300, 3, 8, 4, 12, 4, 1, 4)))} {
		for n := range whole { // cut off anywhere, it must not stop the server
			readFlows(whole[:n], templates)
		}
	}
}

func FuzzReadFlows(f *testing.F) {
	f.Add(ipfix(flowTemplate, sampleTemplate, flowSet(256, flowRecord("192.168.0.20", "8.8.8.8", "8.8.8.8", 1))))
	f.Fuzz(func(t *testing.T, raw []byte) { readFlows(raw, netflow.CreateTemplateSystem()) })
}

func TestFlows(t *testing.T) {
	a, f := testApp(t), newFakeCamera(t, "Generic")
	arp := map[string]string{}
	old := arpTable
	arpTable = func() map[string]string { return arp }
	t.Cleanup(func() { arpTable = old })
	cam := f.camera()
	cam.URL = "http://192.168.0.20/onvif/device_service"
	a.store.saveCamera(cam)
	a.store.putUser("google", "a@gmail.com", admin)
	u, _ := a.store.signIn("google", "a@gmail.com", "a", "a")
	token, _ := a.store.createSession(u.ID)
	a.store.putUser("google", "o@gmail.com", operator)
	o, _ := a.store.signIn("google", "o@gmail.com", "o", "o")
	other, _ := a.store.createSession(o.ID)
	p := newPhone(t, a)
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		if status, _ := p.api(method, "/api/flows", other, map[string]any{}); status != 403 {
			t.Errorf("%s as operator: %d", method, status)
		}
	}
	probe, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probe.LocalAddr().(*net.UDPAddr).Port
	probe.Close()
	for _, x := range []map[string]any{{"address": "8.8.8.8", "country": "VN"}, {"address": "192.168.0.1", "port": 80, "country": "VN"}, {"address": "192.168.0.1", "country": "x"}} {
		if status, _ := p.api("PUT", "/api/flows", token, x); status != 400 {
			t.Errorf("%v: %d", x, status)
		}
	}
	go a.watchFlows(t.Context())
	save := func(address string) {
		t.Helper()
		if status, body := p.api("PUT", "/api/flows", token, map[string]any{"address": address, "port": port, "country": "VN"}); status != 204 {
			t.Fatalf("%d %s", status, body)
		}
	}
	type answer struct {
		Flows   *flowsView
		Cameras []monitored
	}
	get := func() (got answer) {
		t.Helper()
		status, body := p.api("GET", "/api/monitor", token, nil)
		if err := json.Unmarshal([]byte(body), &got); status != 200 || err != nil {
			t.Fatalf("%d %s", status, body)
		}
		return got
	}
	// send repeats until something is seen, because the port opens a moment after saving.
	send := func(done func(answer) bool, packet []byte) {
		t.Helper()
		for range 60 {
			if conn, err := net.Dial("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); err == nil {
				conn.Write(packet)
				conn.Close()
			}
			time.Sleep(100 * time.Millisecond)
			if done(get()) {
				return
			}
		}
		t.Fatalf("not seen: %+v", get())
	}
	if got := get(); got.Flows != nil {
		t.Error("on before an admin turned it on")
	}

	// The camera's network card is not known yet, so its address proves nothing.
	report := ipfix(flowTemplate, flowSet(256, join(flowRecord("192.168.0.20", "8.8.8.8", "8.8.8.8", 1500),
		flowRecord("8.8.8.8", "203.0.113.9", "192.168.0.20", 90), flowRecord("192.168.0.20", "192.168.0.5", "192.168.0.5", 999), flowRecord("192.168.0.77", "8.8.4.4", "8.8.4.4", 5))))
	save("127.0.0.1")
	send(func(x answer) bool { return x.Flows.Last > 0 && x.Flows.Hours == 1 }, report)
	if got := get(); len(got.Cameras[0].Destinations) != 0 || got.Cameras[0].Tracked {
		t.Errorf("a camera was taken for known by its address alone: %+v", got.Cameras[0])
	}
	a.store.db.Exec(`UPDATE cameras SET mac = '02:00:00:00:00:01'`)
	arp["127.0.0.1"] = "02:00:00:00:00:aa"
	save("127.0.0.1")
	send(func(x answer) bool { return len(x.Cameras[0].Destinations) == 1 }, report)
	d := get().Cameras[0].Destinations[0]
	if d.Country != "US" || !d.Abroad || d.Addresses != 1 || d.Top[0].IP != "8.8.8.8" || d.Sent%1500 != 0 || d.Received*1500 != d.Sent*90 {
		t.Errorf("%+v", d)
	}
	var n int
	a.store.db.QueryRow(`SELECT count(*) FROM flows`).Scan(&n)
	if n != 1 {
		t.Errorf("%d addresses kept, some of them at home or of other devices", n)
	}
	if set, _ := a.store.flowSource(); set.MAC != "02:00:00:00:00:aa" {
		t.Errorf("the router was not remembered: %+v", set)
	}

	// What comes next waits for the next write, and is not lost when the reports are turned off.
	sent := func() (n int64) {
		a.store.db.QueryRow(`SELECT sum(sent) FROM flows`).Scan(&n)
		return n
	}
	before := sent()
	if conn, err := net.Dial("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); err == nil {
		conn.Write(report)
		conn.Close()
	}
	time.Sleep(300 * time.Millisecond)
	if n := sent(); n != before {
		t.Errorf("written right away: %d, then %d", before, n)
	}

	// Another device with the router's address is not believed.
	set, _ := a.store.flowSource()
	set.MAC = "02:00:00:00:00:bb"
	if a.sameRouter(&set) {
		t.Error("believed another network card")
	}
	// Reports from an address that was not entered are left out, and the admin is told.
	if status, _ := p.api("DELETE", "/api/flows", token, nil); status != 204 {
		t.Error("not removed")
	}
	time.Sleep(1200 * time.Millisecond)
	if conn, err := net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); err != nil {
		t.Error("the port stayed open: ", err)
	} else {
		conn.Close()
	}
	if n := sent(); n < before+1500 {
		t.Errorf("waiting reports were lost: %d, then %d", before, n)
	}
	a.monitor.mu.Lock()
	a.monitor.flows = flowState{set: &flowSettings{Address: "192.168.0.1", Country: "VN"}, other: "192.168.1.1"}
	a.monitor.mu.Unlock()
	if got := get(); !strings.Contains(got.Flows.Error, "192.168.1.1") {
		t.Errorf("%+v", got.Flows)
	}
}
