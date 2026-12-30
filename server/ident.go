package main

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	neturl "net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// Which maker, kind and model a device is, before anybody enters a password. ONVIF says it when it is on. Hikvision,
// Dahua and TP-Link cameras also answer their makers' own tools, even with ONVIF off. The network card names the maker
// of the rest. It works the same on the server's own network and through a spoke.

// asker sends a packet to everyone on one network and returns who answered.
type netAsker func(context.Context, spoke.Question) []spoke.Answer

// askHere asks the server's own network. Tests replace it.
var askHere netAsker = func(ctx context.Context, q spoke.Question) []spoke.Answer { return spoke.Ask(ctx, q) }

var makerQuestions = []struct {
	q     func() spoke.Question
	parse func([]byte) (discovered, bool)
}{
	{askHikvision, readHikvision},
	{askDahua, readDahua},
	{askTPLink, readTPLink},
}

// askMakers returns the cameras that answer their makers' tools, by address.
func askMakers(ctx context.Context, ask netAsker) map[string]discovered {
	found := map[string]discovered{}
	var mu sync.Mutex
	var wg spoke.Group
	for _, m := range makerQuestions {
		wg.Go(func() {
			for _, answer := range ask(ctx, m.q()) {
				d, ok := m.parse(answer.Data)
				if ok && net.ParseIP(answer.From) != nil {
					mu.Lock()
					found[answer.From] = d
					mu.Unlock()
				}
			}
		})
	}
	wg.Wait()
	return found
}

func askHikvision() spoke.Question {
	id := uuid()
	return spoke.Question{To: "239.255.255.250:37020", Join: true,
		Payload: []byte(`<?xml version="1.0" encoding="utf-8"?><Probe><Uuid>` + strings.ToUpper(id) + `</Uuid><Types>inquiry</Types></Probe>`)}
}

func readHikvision(data []byte) (discovered, bool) {
	var m node
	if xml.Unmarshal(data, &m) != nil || m.XMLName.Local != "ProbeMatch" {
		return discovered{}, false
	}
	// Annke and others sell the same cameras, and theirs answer too. Their model names tell them apart, if anything does.
	d := discovered{Model: m.Text("DeviceDescription"), Maker: "Hikvision", MAC: plainMAC(m.Text("MAC")), Serial: m.Text("DeviceSN"), port: m.Text("HttpPort")}
	if d.Model == "" {
		return d, false
	}
	switch brandOf(d.Model) {
	case "annke":
		d.Maker = "Annke"
	case "ezviz":
		d.Maker = "Ezviz"
	}
	return d, true
}

func askDahua() spoke.Question {
	return tellDahua(`{"method":"DHDiscover.search","params":{"mac":"","uni":1}}` + "\n")
}

func tellDahua(body string) spoke.Question {
	head := make([]byte, 32)
	copy(head, "\x20\x00\x00\x00DHIP")
	binary.LittleEndian.PutUint32(head[16:], uint32(len(body)))
	binary.LittleEndian.PutUint32(head[24:], uint32(len(body)))
	return spoke.Question{To: "239.255.255.251:37810", Payload: append(head, body...)}
}

func readDahua(data []byte) (discovered, bool) {
	at := bytes.IndexByte(data, '{')
	var m struct {
		MAC    string
		Params struct {
			DeviceInfo struct {
				DeviceClass, DeviceType, Vendor, MachineName, SerialNo string
				HttpPort, Init                                         int
			}
		}
	}
	if at < 0 || json.NewDecoder(bytes.NewReader(data[at:])).Decode(&m) != nil {
		return discovered{}, false
	}
	i := m.Params.DeviceInfo
	d := discovered{Model: i.DeviceType, Name: i.MachineName, Maker: "Dahua", MAC: plainMAC(m.MAC), Serial: i.SerialNo, New: i.Init&3 == 1, Kind: map[string]string{
		"IPC": "camera", "SD": "ptz", "NVR": "recorder", "DVR": "recorder", "HCVR": "recorder", "XVR": "recorder", "VTO": "doorbell"}[strings.ToUpper(i.DeviceClass)]}
	if i.HttpPort != 0 {
		d.port = strconv.Itoa(i.HttpPort)
	}
	if i.Vendor != "" && !strings.EqualFold(i.Vendor, "private") && !strings.EqualFold(i.Vendor, "general") {
		d.Maker = i.Vendor
	}
	if brandOf(d.Model) == "imou" {
		d.Maker = "Imou"
	}
	// An indoor screen or an access card reader is not a camera.
	return d, d.Model != "" && (d.Kind != "" || i.DeviceClass == "")
}

func askTPLink() spoke.Question {
	return spoke.Question{To: "255.255.255.255:20002", Payload: []byte("\x02\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00\x46\x3c\xb5\xd3")}
}

func readTPLink(data []byte) (discovered, bool) {
	var m struct {
		Result struct {
			Type  string `json:"device_type"`
			Model string `json:"device_model"`
			Name  string `json:"device_name"`
			MAC   string `json:"mac"`
		} `json:"result"`
	}
	if len(data) < 16 || json.Unmarshal(data[16:], &m) != nil {
		return discovered{}, false
	}
	r := m.Result
	d := discovered{Model: r.Model, Maker: "TP-Link", MAC: plainMAC(r.MAC), Kind: "camera"}
	switch {
	case strings.Contains(r.Type, "DOORBELL"):
		d.Kind = "doorbell"
	case !strings.Contains(r.Type, "IPCAMERA"): // a plug, a lamp or a hub
		return d, false
	}
	d.Maker = "TP-Link Tapo"
	if strings.Contains(strings.ToLower(r.Model), "vigi") {
		d.Maker = "TP-Link VIGI"
	}
	return d, r.Model != ""
}

func plainMAC(s string) string {
	mac, err := net.ParseMAC(strings.TrimSpace(s))
	if err != nil {
		return ""
	}
	return mac.String()
}

// Only makers of cameras, and TP-Link and Xiaomi, which make much else. From the IEEE's public list of 2026.
//
//go:embed makers.txt
var makerCards string

var cardMakers = sync.OnceValue(func() map[string]string {
	makers := map[string]string{}
	for line := range strings.Lines(makerCards) {
		name, cards, _ := strings.Cut(strings.TrimSpace(line), "\t")
		for _, card := range strings.Fields(cards) {
			makers[card] = name
		}
	}
	return makers
})

func makerOfCard(mac string) string {
	digits := strings.ReplaceAll(mac, ":", "")
	for _, n := range []int{9, 7, 6} {
		if len(digits) >= n && cardMakers()[digits[:n]] != "" {
			return cardMakers()[digits[:n]]
		}
	}
	return ""
}

// onlyCameras says whether everything with this maker's network card is a camera, a recorder or a doorbell.
func onlyCameras(maker string) bool {
	return maker != "" && maker != "TP-Link" && maker != "Xiaomi" && maker != "Bosch"
}

var (
	recorderModel = regexp.MustCompile(`(?i)\b(?:nvr|dvr|xvr|hcvr)|nvr\d|^ds-[79]\d|^ids-[79]\d|^i?ds-e\d`)
	doorbellModel = regexp.MustCompile(`(?i)doorbell|\bvto|^ds-(?:kv|kb|kd|hd)|^cs-(?:db|hp)|\btapo d\d`)
	ptzModel      = regexp.MustCompile(`(?i)\bptz\b|^i?ds-2(?:de|df|se)|^(?:dh-)?sd\d|speed ?dome`)
)

// kindOf reads the kind of device from what its maker calls it.
func kindOf(words ...string) string {
	for _, w := range words {
		switch {
		case recorderModel.MatchString(w):
			return "recorder"
		case doorbellModel.MatchString(w):
			return "doorbell"
		case ptzModel.MatchString(w):
			return "ptz"
		}
	}
	return "camera"
}

var pageTitle = regexp.MustCompile(`(?is)<title[^>]*>\s*([^<]{1,80}?)\s*</title>`)

// introduce asks the device's web page and video service what they call themselves. It sends no password.
func introduce(ctx context.Context, host string) (words []string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+"/", nil); err == nil {
		if resp, err := cameraHTTP.Do(req); err == nil {
			page, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
			resp.Body.Close()
			if m := pageTitle.FindSubmatch(page); m != nil {
				words = append(words, string(m[1]))
			}
			words = append(words, resp.Header.Get("Server"), resp.Header.Get("WWW-Authenticate"))
			if to, err := resp.Location(); err == nil {
				words = append(words, to.Path)
			}
		}
	}
	conn, err := dialCamera(ctx, time.Second, net.JoinHostPort(host, "554"))
	if err != nil {
		return words
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	io.WriteString(conn, "DESCRIBE rtsp://"+strings.TrimSuffix(host, ".spoke")+"/ RTSP/1.0\r\nCSeq: 1\r\n\r\n")
	in := bufio.NewReader(io.LimitReader(conn, 4<<10))
	for {
		line, err := in.ReadString('\n')
		name, value, _ := strings.Cut(strings.TrimSpace(line), ":")
		if strings.EqualFold(name, "Server") || strings.EqualFold(name, "WWW-Authenticate") {
			words = append(words, value)
		}
		if err != nil || line == "\r\n" {
			return words
		}
	}
}

// describe completes what was found on one network: the cameras seen by ONVIF or a scan, those that answered their
// makers' tools, and those known only by their network card.
func describe(ctx context.Context, list []discovered, makers map[string]discovered, cards map[string]string, url func(ip string) string) []discovered {
	for ip, m := range makers {
		i := slices.IndexFunc(list, func(d discovered) bool { return hostOf(d.URL) == hostOf(url(ip)) })
		if i < 0 {
			m.URL, m.Closed = url(ip), true
			if u, err := neturl.Parse(m.URL); err == nil && m.port != "" && m.port != "80" {
				u.Host += ":" + m.port
				m.URL = u.String()
			}
			list = append(list, m)
			continue
		}
		d := &list[i]
		d.Name, d.Model, d.Maker, d.MAC, d.Kind = firstNonEmpty(d.Name, m.Name), firstNonEmpty(m.Model, d.Model), m.Maker, m.MAC, firstNonEmpty(m.Kind, d.Kind)
		d.Serial, d.New = m.Serial, m.New
	}
	for ip, mac := range cards {
		i := slices.IndexFunc(list, func(d discovered) bool { return hostOf(d.URL) == hostOf(url(ip)) })
		if i >= 0 {
			list[i].MAC = firstNonEmpty(list[i].MAC, mac)
		} else if maker := makerOfCard(mac); onlyCameras(maker) {
			list = append(list, discovered{URL: url(ip), Maker: maker, MAC: mac, Closed: true})
		}
	}
	var wg spoke.Group
	for i := range list {
		d := &list[i]
		wg.Go(func() {
			d.Brand = brandOf(d.Name, d.Model, d.Maker)
			var words []string
			if d.Brand == "other" && d.Maker == "" && !d.Closed {
				words = introduce(ctx, hostOf(d.URL))
				d.Brand = brandOf(words...)
			}
			if maker := makerOfCard(d.MAC); d.Maker == "" && maker != "" {
				d.Maker = maker
				if d.Brand == "other" {
					d.Brand = brandOf(maker)
				}
			}
			if d.Brand == "vigi" && d.Maker == "TP-Link" && strings.Contains(d.URL, ":2020/") {
				d.Brand, d.Maker = "tapo", "TP-Link Tapo" // only Tapo puts ONVIF there
			}
			if d.Brand == "other" && d.Maker == "" && strings.Contains(d.URL, ":2020/") {
				d.Brand = "tapo" // its guide is the one that helps
			}
			if d.Kind == "" {
				d.Kind = kindOf(append([]string{d.Model, d.Name}, words...)...)
			}
		})
	}
	wg.Wait()
	return list
}

func onvifURL(host string) string {
	return (&neturl.URL{Scheme: "http", Host: host, Path: "/onvif/device_service"}).String()
}
