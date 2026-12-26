package main

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// Routers give cameras new addresses. A camera is known by what stays the same: its network card (MAC) and the ID it
// announces on the network. Both can be read without its password, so the password only goes to a device already recognised.

// arpTable is the MAC of every device this machine has just talked to, by address. Tests replace it.
var arpTable = func() map[string]string {
	raw, _ := os.ReadFile("/proc/net/arp")
	return parseARP(string(raw))
}

func parseARP(table string) map[string]string {
	macs := map[string]string{}
	for line := range strings.Lines(table) {
		if f := strings.Fields(line); len(f) >= 6 && f[2] != "0x0" && strings.Count(f[3], ":") == 5 && f[3] != "00:00:00:00:00:00" {
			macs[f[0]] = strings.ToLower(f[3])
		}
	}
	return macs
}

// announced asks all cameras on the network to say who they are. Tests replace it.
var announced = discover

var errOtherDevice = fmt.Errorf("%w: another device has its address", errCameraUnreachable)

// reach opens a connection without signing in, and fails when another device now has the camera's address.
func (c camera) reach(ctx context.Context) error {
	u, err := url.Parse(c.URL)
	if err != nil {
		return err
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"https": "443", "rtsp": "554", "rtsps": "322"}[u.Scheme]
	}
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), firstNonEmpty(port, "80")))
	if err != nil {
		return fmt.Errorf("%w: %v", errCameraUnreachable, err)
	}
	conn.Close()
	if now := arpTable()[u.Hostname()]; c.MAC != "" && now != "" && now != c.MAC {
		return errOtherDevice
	}
	return nil
}

// remember notes the network card of a camera that has just accepted its password.
func (a *app) remember(c camera) {
	mac := arpTable()[hostOf(c.URL)]
	if mac == "" && c.MAC == "" {
		mac = a.monitor.macAt(hostOf(c.URL))
	}
	if mac == "" || mac == c.MAC {
		return
	}
	if _, err := a.store.db.Exec(`UPDATE cameras SET mac = $1 WHERE id = $2 AND url = $3`, mac, c.ID, c.URL); err != nil {
		slog.Error("camera not remembered", "camera", c.ID, "err", err)
	}
}

// learnIDs notes what each camera calls itself, for networks where a Wi-Fi extender hides the network cards.
func (a *app) learnIDs(ctx context.Context) {
	found, err := announced(ctx)
	if err != nil {
		slog.Info("cameras not asked for their IDs", "err", err)
		return
	}
	list, err := a.store.cameras()
	if err != nil {
		slog.Error("camera IDs", "err", err)
		return
	}
	macs := arpTable()
	for _, c := range list {
		host := hostOf(c.URL)
		i := slices.IndexFunc(found, func(d discovered) bool { return d.id != "" && hostOf(d.URL) == host })
		if i < 0 || c.MAC == "" || macs[host] != c.MAC || found[i].id == c.DeviceID {
			continue
		}
		if _, err := a.store.db.Exec(`UPDATE cameras SET device_id = $1 WHERE id = $2 AND url = $3`, found[i].id, c.ID, c.URL); err != nil {
			slog.Error("camera ID not saved", "camera", c.ID, "err", err)
		}
	}
}

// searchNow spreads the searches for a camera out: after about 1, 2, 4 and 8 minutes, then every quarter of an hour.
func searchNow(missed int) bool {
	return missed >= 2 && (missed&(missed-1) == 0 || missed%32 == 0)
}

// findMoved looks for cameras that no longer answer where they were.
func (a *app) findMoved(ctx context.Context, lost []camera) {
	if len(lost) == 0 {
		return
	}
	found, err := announced(ctx)
	if err != nil {
		slog.Info("cameras not asked where they are", "err", err)
	}
	wakeNetwork(ctx)
	macs := arpTable()
	all, err := a.store.cameras()
	if err != nil {
		slog.Error("search for a camera", "err", err)
		return
	}
	for _, c := range lost {
		if host := whereIs(c, all, found, macs); host != "" {
			a.move(ctx, c, host, macs[host])
		}
	}
}

// whereIs returns the one address that must be this camera's, or "" when there is none or more than one.
func whereIs(c camera, all []camera, found []discovered, macs map[string]string) string {
	hosts := map[string]bool{}
	for host, mac := range macs {
		// It doesn't answer at its old address, which stays in the table for up to a minute.
		if c.MAC != "" && mac == c.MAC && host != hostOf(c.URL) {
			hosts[host] = true
		}
	}
	if len(hosts) == 1 {
		return slices.Collect(maps.Keys(hosts))[0]
	}
	// Several addresses behind one card is a Wi-Fi extender, and none is a camera that went behind one.
	clear(hosts)
	for _, d := range found {
		host := hostOf(d.URL)
		// Some cheap cameras all have the same ID, so one that belongs to another saved camera is not taken.
		taken := slices.ContainsFunc(all, func(o camera) bool { return o.ID != c.ID && hostOf(o.URL) == host && o.MAC != c.MAC })
		if c.DeviceID != "" && d.id == c.DeviceID && !taken {
			hosts[host] = true
		}
	}
	if len(hosts) == 1 {
		return slices.Collect(maps.Keys(hosts))[0]
	}
	return ""
}

// move saves a new address once the camera has accepted its password there. Everything else about it stays.
func (a *app) move(ctx context.Context, c camera, host, mac string) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	u, err := url.Parse(c.URL)
	if err != nil {
		return
	}
	port := u.Port()
	if u.Host = host; port != "" {
		u.Host = net.JoinHostPort(host, port)
	}
	cam, err := a.store.camera(c.ID)
	if err != nil || cam.URL != c.URL {
		return // changed or removed by someone in the meantime
	}
	cam.URL, cam.MAC = u.String(), mac
	conn, err := openCamera(ctx, cam)
	if err != nil {
		slog.Info("camera found but not opened", "camera", c.ID, "err", err)
		return
	}
	all, err := a.store.cameras()
	if err == nil {
		err = a.store.moveCamera(c.ID, c.URL, cam.URL, mac)
	}
	if err != nil {
		slog.Error("new camera address not saved", "camera", c.ID, "err", err)
		return
	}
	slog.Info("camera has a new address", "camera", c.ID, "from", hostOf(c.URL), "to", host)
	for _, o := range all {
		if o.ID == c.ID || o.URL == cam.URL {
			a.live.drop(o.ID)
			a.forget(o.ID)
		}
	}
	a.keep(conn)
	a.mu.Lock()
	delete(a.missed, c.ID)
	a.mu.Unlock()
}

// moveCamera also handles two cameras that got each other's address: the other one is then looked for in turn.
func (s *store) moveCamera(id, from, to, mac string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, step := range []struct {
		query string
		args  []any
	}{
		{`UPDATE cameras SET url = 'moving:' || id WHERE url = $1 AND id <> $2`, []any{to, id}},
		{`UPDATE cameras SET url = $1, mac = $2 WHERE id = $3 AND url = $4`, []any{to, mac, id, from}},
		{`UPDATE cameras SET url = $1 WHERE url = 'moving:' || id`, []any{from}},
	} {
		if _, err := tx.Exec(step.query, step.args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// wakeNetwork sends one tiny packet to every address at home, so that this machine learns which device is where.
func wakeNetwork(ctx context.Context) {
	sent := false
	for _, network := range homeNetworks() {
		own, _ := parseNetwork(network)
		for ip := own.Masked().Addr(); own.Contains(ip); ip = ip.Next() {
			if conn, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, 9))); err == nil {
				conn.Write([]byte{0})
				conn.Close()
				sent = true
			}
		}
	}
	if sent {
		sleep(ctx, 9*time.Second) // an address left behind takes Linux 8 seconds to forget
	}
}
