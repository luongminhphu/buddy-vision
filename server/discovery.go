package main

import (
	"context"
	"crypto/rand"
	"encoding/xml"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

type discovered struct {
	URL   string `json:"url"`
	Name  string `json:"name"`
	Model string `json:"model"`
	Brand string `json:"brand"`
	Added bool   `json:"added"`
	Maker string `json:"maker"` // in its own words, also when it is none of our brands
	Kind  string `json:"kind"`  // camera, ptz, doorbell or recorder
	MAC   string `json:"mac"`
	// Closed: it is there, but offers neither ONVIF nor RTSP yet, so somebody has to turn that on first.
	Closed bool   `json:"closed"`
	New    bool   `json:"new"`    // it has no password yet, and this app can give it one
	Serial string `json:"serial"` // as printed on its label, or ending in that
	Spoke  int64  `json:"spoke"`  // the other home it is in, 0 for the server's own network
	id     string // what the camera calls itself, the same at every address
	port   string // of its web page
}

// discover sends a WS-Discovery probe on every IPv4 interface and collects answers for 3 s.
func discover(ctx context.Context) ([]discovered, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	target := &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 3702}
	deadline := time.Now().Add(3 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	var wg spoke.Group
	var mu sync.Mutex
	list := []discovered{}
	for _, a := range addrs {
		ipNet, ok := a.(*net.IPNet)
		if !ok || ipNet.IP.To4() == nil || ipNet.IP.IsLoopback() {
			continue
		}
		wg.Go(func() {
			conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ipNet.IP})
			if err != nil {
				slog.Info("discovery skipped an interface", "ip", ipNet.IP, "err", err)
				return
			}
			defer conn.Close()
			conn.SetDeadline(deadline)
			if _, err := conn.WriteTo([]byte(probe()), target); err != nil {
				slog.Info("discovery probe failed", "ip", ipNet.IP, "err", err)
				return
			}
			buf := make([]byte, 64<<10)
			for {
				n, _, err := conn.ReadFrom(buf)
				if err != nil {
					return
				}
				found := parseProbeMatches(buf[:n])
				mu.Lock()
				for _, d := range found {
					if !slices.ContainsFunc(list, func(e discovered) bool { return e.URL == d.URL }) {
						list = append(list, d)
					}
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return list, nil
}

func uuid() string {
	id := make([]byte, 16)
	rand.Read(id)
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func probe() string {
	return `<?xml version="1.0" encoding="UTF-8"?><e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope" xmlns:w="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery" xmlns:dn="http://www.onvif.org/ver10/network/wsdl">` +
		`<e:Header><w:MessageID>uuid:` + uuid() + `</w:MessageID><w:To>urn:schemas-xmlsoap-org:ws:2005:04:discovery</w:To><w:Action>http://schemas.xmlsoap.org/ws/2005/04/discovery/Probe</w:Action></e:Header>` +
		`<e:Body><d:Probe><d:Types>dn:NetworkVideoTransmitter</d:Types></d:Probe></e:Body></e:Envelope>`
}

func parseProbeMatches(data []byte) []discovered {
	var env node
	if xml.Unmarshal(data, &env) != nil {
		return nil
	}
	var list []discovered
	for _, m := range env.All("Body", "ProbeMatches", "ProbeMatch") {
		d := discovered{id: m.Text("EndpointReference", "Address")}
		for _, addr := range strings.Fields(m.Text("XAddrs")) {
			u, err := url.Parse(addr)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
				continue
			}
			// Prefer an IPv4 address over the link-local IPv6 one many cameras also list.
			if d.URL == "" || net.ParseIP(u.Hostname()).To4() != nil {
				d.URL = u.String()
			}
		}
		for _, scope := range strings.Fields(m.Text("Scopes")) {
			if v, ok := strings.CutPrefix(scope, "onvif://www.onvif.org/name/"); ok {
				d.Name, _ = url.PathUnescape(v)
			}
			if v, ok := strings.CutPrefix(scope, "onvif://www.onvif.org/hardware/"); ok {
				d.Model, _ = url.PathUnescape(v)
			}
			if strings.EqualFold(scope, "onvif://www.onvif.org/type/ptz") {
				d.Kind = "ptz"
			}
		}
		if d.URL != "" {
			list = append(list, d)
		}
	}
	return list
}
