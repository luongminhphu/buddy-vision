package main

import (
	"context"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
)

// cameraAt runs a fake camera on an address of its own, all on one port as real cameras do.
func cameraAt(t *testing.T, host, port string) *fakeCamera {
	f := newFakeCamera(t, "Generic")
	f.Close()
	l, err := net.Listen("tcp", net.JoinHostPort(host, port))
	if err != nil {
		t.Skip("needs several loopback addresses: ", err)
	}
	f.Server = httptest.NewUnstartedServer(f)
	f.Listener.Close()
	f.Listener = l
	f.Start()
	t.Cleanup(f.Close)
	return f
}

func TestCameraIsFoundAtItsNewAddress(t *testing.T) {
	macs, ids := map[string]string{}, []discovered{}
	oldTable, oldAnnounced := arpTable, announced
	t.Cleanup(func() { arpTable, announced = oldTable, oldAnnounced })
	arpTable = func() map[string]string { return macs }
	announced = func(context.Context) ([]discovered, error) { return ids, nil }

	a := testApp(t)
	gate := cameraAt(t, "127.0.0.2", "0")
	_, port, _ := net.SplitHostPort(gate.Listener.Addr().String())
	cam := gate.camera()
	if err := a.store.saveCamera(cam); err != nil {
		t.Fatal(err)
	}
	saved := func(id string) camera {
		c, err := a.store.camera(id)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	// A camera from before this feature is remembered the next time it opens.
	macs["127.0.0.2"] = "aa:aa:aa:aa:aa:aa"
	if _, err := a.conn(t.Context(), "cam"); err != nil || saved("cam").MAC != "aa:aa:aa:aa:aa:aa" {
		t.Fatalf("not remembered: %v %+v", err, saved("cam"))
	}
	ids = []discovered{{URL: cam.URL, id: "urn:uuid:gate"}}
	if a.learnIDs(t.Context()); saved("cam").DeviceID != "urn:uuid:gate" {
		t.Fatal("ID not learned")
	}

	// The router gives its address to another device, and the camera a new one.
	stranger := gate
	stranger.paths = nil
	macs["127.0.0.2"], macs["127.0.0.3"] = "bb:bb:bb:bb:bb:bb", "aa:aa:aa:aa:aa:aa"
	ids = nil
	cameraAt(t, "127.0.0.3", port)
	a.checkHealth(t.Context(), saved("cam"))
	a.checkHealth(t.Context(), saved("cam"))
	if off, _ := a.health("cam"); !off {
		t.Error("a stranger at the old address passes for the camera")
	}
	if _, err := a.conn(t.Context(), "cam"); err == nil || len(stranger.paths) > 0 {
		t.Errorf("the password went to a stranger: %v", stranger.paths)
	}
	a.findMoved(t.Context(), []camera{saved("cam")})
	if c := saved("cam"); !strings.HasPrefix(c.URL, "http://127.0.0.3:"+port+"/") || c.Name != "Cổng" || c.Password != cam.Password || c.DeviceID != "urn:uuid:gate" {
		t.Fatalf("after the move: %+v", c)
	}
	if off, _ := a.health("cam"); off {
		t.Error("still offline after the move")
	}
	if len(stranger.paths) > 0 {
		t.Errorf("the stranger was asked %v", stranger.paths)
	}

	// Behind a Wi-Fi extender several devices share a card, so only the ID tells.
	macs = map[string]string{"127.0.0.4": "aa:aa:aa:aa:aa:aa", "127.0.0.5": "aa:aa:aa:aa:aa:aa"}
	cameraAt(t, "127.0.0.4", port)
	a.findMoved(t.Context(), []camera{saved("cam")})
	if hostOf(saved("cam").URL) != "127.0.0.3" {
		t.Error("moved on a guess")
	}
	ids = []discovered{{URL: "http://127.0.0.4/onvif/device_service", id: "urn:uuid:gate"}}
	a.findMoved(t.Context(), []camera{saved("cam")})
	if hostOf(saved("cam").URL) != "127.0.0.4" {
		t.Error("not found by its ID")
	}

	// Just after a move the table still holds the old address too.
	macs = map[string]string{"127.0.0.4": "aa:aa:aa:aa:aa:aa", "192.168.0.77": "aa:aa:aa:aa:aa:aa"}
	if got := whereIs(camera{URL: "http://127.0.0.4", MAC: "aa:aa:aa:aa:aa:aa"}, nil, nil, macs); got != "192.168.0.77" {
		t.Errorf("found at %q", got)
	}

	// Two cameras that swap addresses.
	yard := saved("cam")
	yard.ID, yard.Name, yard.URL = "yard", "Sân", strings.Replace(yard.URL, "127.0.0.4", "127.0.0.3", 1)
	a.store.saveCamera(yard)
	a.store.db.Exec(`UPDATE cameras SET mac = 'cc:cc:cc:cc:cc:cc' WHERE id = 'yard'`)
	macs = map[string]string{"127.0.0.3": "aa:aa:aa:aa:aa:aa", "127.0.0.4": "cc:cc:cc:cc:cc:cc"}
	a.findMoved(t.Context(), []camera{saved("cam"), saved("yard")})
	if hostOf(saved("cam").URL) != "127.0.0.3" || hostOf(saved("yard").URL) != "127.0.0.4" {
		t.Errorf("swapped to %s and %s", saved("cam").URL, saved("yard").URL)
	}
}

func TestParseARP(t *testing.T) {
	got := parseARP("IP address       HW type     Flags       HW address            Mask     Device\n" +
		"192.168.1.36     0x1         0x2         AA:bb:cc:00:00:05     *        eth0\n" +
		"192.168.1.66     0x1         0x0         aa:bb:cc:00:00:06     *        eth0\n")
	if len(got) != 1 || got["192.168.1.36"] != "aa:bb:cc:00:00:05" {
		t.Errorf("got %v", got)
	}
}
