package main

import (
	"cmp"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// A USB stick in this server speaks with Zigbee devices, through the service "zigbee" in deploy/docker/compose.yaml. The server
// sees in /sys which stick there is, but can't open it. It writes what it wants to a folder that both share, and reads there
// how it goes. That is kept outside the database on purpose: the stick is in this machine, not in the one a backup goes to.

// Tests replace them.
var (
	zigbeeDir = "/zigbee"
	ttyDir    = "/sys/class/tty"
)

type stick struct {
	Port    string `json:"port"`
	Name    string `json:"name"`
	Adapter string `json:"adapter"` // what Zigbee2MQTT calls its chip; "" when the stick doesn't tell
	id      string // finds it again under another port
	baud    int
	flow    bool
}

// zigbeeSticks come from zigbee-herdsman 11 (MIT), src/adapter/adapterDiscovery.ts. The first that fits counts.
var zigbeeSticks = []struct {
	usb, name, adapter string
	baud               int
	flow               bool
}{
	{"1cf1:0030", "conbee", "deconz", 0, false},
	{"0403:6015", "conbee", "deconz", 0, false},
	{"10c4:ea60", "nabu.casa", "ember", 0, true},
	{"303a:(4001|831a)", "nabu.casa.*zbt-2", "ember", 460800, true},
	{"10c4:ea60", "slzb-06m", "ember", 0, false},
	{"10c4:ea60", "slzb-07(_|$|mg24)", "ember", 0, true},
	{"303a:4001", "sonoff.*cc2674p10", "zstack", 0, false},
	{"10c4:ea60", "sonoff.*cc2674p10", "zstack", 0, false},
	{"1a86:55d4", "sonoff.*plus", "ember", 0, false},
	{"10c4:ea60", "sonoff.*(plus_v2|max|plus.*mg24|lite.*mg21)", "ember", 0, false},
	{"10c4:ea60", "sonoff.*plus", "zstack", 0, false},
	{"0403:6015", "electrolama", "zstack", 0, false},
	{"10c4:ea60", "cc2652rb|slzb-0(7p7|6p7|6p10)|tubeszb", "zstack", 0, false},
	{"0451:(16c8|16a8|bef3)", "", "zstack", 0, false},
	{"1a86:7523", "tubeszb|zigstar", "zstack", 0, false},
	{"2fe3:0100", "zephyr", "zboss", 0, false},
	{"067b:2303|10c4:ea60|0403:6015", "zigate", "zigate", 0, false},
	{"10c4:ea60|1a86:(55d4|7523)", "", "", 0, false}, // the plain serial chips that sticks are made with, and other things too
}

var notInName = regexp.MustCompile(`[^A-Za-z0-9.+_-]+`)

// findSticks looks at the USB serial ports of this machine.
func findSticks() []stick {
	list := []stick{}
	ports, _ := os.ReadDir(ttyDir)
	for _, p := range ports {
		if !strings.HasPrefix(p.Name(), "ttyUSB") && !strings.HasPrefix(p.Name(), "ttyACM") {
			continue
		}
		dir, err := filepath.EvalSymlinks(filepath.Join(ttyDir, p.Name(), "device"))
		if err != nil {
			continue
		}
		read := func(name string) string {
			raw, _ := os.ReadFile(filepath.Join(dir, name))
			return strings.TrimSpace(string(raw))
		}
		for range 3 { // the port, then its interface, then the stick
			if read("idVendor") != "" {
				break
			}
			dir = filepath.Dir(dir)
		}
		usb, maker, product := read("idVendor")+":"+read("idProduct"), read("manufacturer"), read("product")
		called := notInName.ReplaceAllString(maker+"_"+product+"_"+read("serial"), "_")
		for _, known := range zigbeeSticks {
			if !regexp.MustCompile("^("+known.usb+")$").MatchString(usb) || !regexp.MustCompile("(?i)"+known.name).MatchString(called) {
				continue
			}
			name := product
			if !strings.Contains(strings.ToLower(product), strings.ToLower(maker)) {
				name = maker + " " + product
			}
			list = append(list, stick{Port: "/dev/" + p.Name(), Name: cmp.Or(strings.TrimSpace(name), "USB "+usb), Adapter: known.adapter, id: usb + ":" + called, baud: cmp.Or(known.baud, 115200), flow: known.flow})
			break
		}
	}
	return list
}

/* ---------- what is asked of the service ---------- */

func zigbeeSettings() map[string][]string { return factsIn(filepath.Join(zigbeeDir, "settings")) }

func writeZigbee(s stick, key string) error {
	next := filepath.Join(zigbeeDir, ".settings")
	text := fmt.Sprintf("stick=%s\nport=%s\nadapter=%s\nbaud=%d\nflow=%t\nkey=%s\nasked=%d\n", s.id, s.Port, s.Adapter, s.baud, s.flow, key, time.Now().UnixNano()) // asked: once more is a new try
	if err := os.WriteFile(next, []byte(text), 0o600); err != nil {
		return err
	}
	return os.Rename(next, filepath.Join(zigbeeDir, "settings"))
}

// followStick tells the service when the same stick is found at another port, such as after it was put into another socket.
func followStick() {
	now := zigbeeSettings()
	if len(now) == 0 {
		return
	}
	sticks := findSticks()
	if slices.ContainsFunc(sticks, func(s stick) bool { return s.id == fact(now, "stick") && s.Port == fact(now, "port") }) {
		return
	}
	for _, s := range sticks {
		if s.id == fact(now, "stick") {
			s.Adapter = fact(now, "adapter") // an admin may have said it
			if err := writeZigbee(s, fact(now, "key")); err != nil {
				slog.Error("the Zigbee stick moved", "err", err)
			}
			return
		}
	}
}

/* ---------- how it goes ---------- */

type zigbeeView struct {
	Sticks  []stick `json:"sticks"`
	Ready   bool    `json:"ready"` // false when nothing on this machine can download it
	On      bool    `json:"on"`
	Port    string  `json:"port"`    // of the stick in use
	Adapter string  `json:"adapter"` // its chip, as it was found or chosen
	Phase   string  `json:"phase"`   // "" | asked | fetching | starting | gone | failed | running
	Problem string  `json:"problem"` // why it failed, in words
	spoke.ZigbeeState
}

var zigbeeFailures = []struct{ sign, words string }{
	{"cannot lock port|resource temporarily unavailable", "Một phần mềm khác trên máy chủ đang dùng USB này. Hãy tắt phần mềm đó, app tự thử lại."},
	{"econnrefused|not authori[sz]ed|mqtt failed", "Zigbee chưa nối được vào cổng thiết bị. App tự thử lại."},
	{"", "USB Zigbee không trả lời. Hãy rút ra, cắm lại rồi thử lại."},
}

func (a *app) zigbeeNow(w http.ResponseWriter, now time.Time) *zigbeeView {
	update := readUpdate(now)
	if _, err := os.Stat(zigbeeDir); err != nil || !update.Possible {
		return nil
	}
	set := zigbeeSettings()
	v := &zigbeeView{Sticks: findSticks(), Ready: update.Installed, On: len(set) > 0, Port: fact(set, "port"), Adapter: fact(set, "adapter")}
	if !v.On {
		return v
	}
	v.ZigbeeState = a.nodes.station.Zigbee()
	asked := now
	if info, err := os.Stat(filepath.Join(zigbeeDir, "settings")); err == nil {
		asked = info.ModTime()
	}
	helper, heard := readFacts("zigbee"), factsIn(filepath.Join(zigbeeDir, "said"))
	_, err := os.Stat(filepath.Join(updateDir, "ask", "zigbee"))
	waiting := err == nil || len(helper) == 0
	fail := func(words string) { v.Phase, v.Problem = "failed", said(w, words) }
	switch {
	case v.Online:
		v.Phase = "running"
	case !slices.ContainsFunc(v.Sticks, func(s stick) bool { return s.Port == v.Port }):
		v.Phase = "gone"
	case waiting && now.Sub(asked) < updateSilence:
		v.Phase = "asked"
	case waiting:
		fail(updateFailures["unheard"])
	case fact(helper, "phase") == "failed":
		fail("Máy chủ chưa tải được phần Zigbee. Hãy kiểm tra Internet rồi thử lại.")
	case fact(helper, "phase") == "fetching":
		v.Phase = "fetching"
	case fact(heard, "error") != "" && factTime(fact(heard, "at")) >= asked.Unix():
		for _, f := range zigbeeFailures {
			if regexp.MustCompile("(?i)" + f.sign).MatchString(fact(heard, "error")) {
				fail(f.words)
				break
			}
		}
	default:
		v.Phase = "starting"
	}
	return v
}

/* ---------- what an admin does ---------- */

func zigbeeRefusal(message string) error {
	return apiError{http.StatusUnprocessableEntity, "zigbee", message}
}

func (a *app) putZigbee(w http.ResponseWriter, r *request) error {
	var in struct {
		On      bool   `json:"on"`
		Port    string `json:"port"`
		Adapter string `json:"adapter"` // only for a stick that doesn't tell
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if !in.On {
		if err := os.Remove(filepath.Join(zigbeeDir, "settings")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	if password, err := a.store.gatewayPassword(0); err != nil {
		return err
	} else if password == "" {
		return zigbeeRefusal("Hãy bật cổng thiết bị trước.")
	}
	if !readUpdate(time.Now()).Installed {
		return zigbeeRefusal("Máy chủ chưa có bộ cập nhật, nên chưa tải được phần Zigbee. Hãy cài bộ cập nhật một lần trong Cài đặt, Cập nhật.")
	}
	sticks := findSticks()
	i := slices.IndexFunc(sticks, func(s stick) bool { return s.Port == in.Port })
	if i < 0 {
		return zigbeeRefusal("Không còn thấy USB này. Hãy cắm lại vào máy chủ.")
	}
	s := sticks[i]
	if s.Adapter == "" {
		if s.Adapter = in.Adapter; !slices.Contains([]string{"ember", "zstack"}, s.Adapter) {
			return badRequest("Hãy chọn loại chip của USB này.")
		}
	}
	if err := writeZigbee(s, cmp.Or(fact(zigbeeSettings(), "key"), rand.Text())); err != nil {
		return err
	}
	return askHelper(w, "zigbee")
}

// didZigbee hides what Zigbee2MQTT says behind words that help.
func didZigbee(w http.ResponseWriter, err error, words string) error {
	if err != nil {
		slog.Info("zigbee", "err", err)
		return apiError{http.StatusBadGateway, "zigbee", words}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) pairZigbee(w http.ResponseWriter, r *request) error {
	var in struct{ On bool }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	return didZigbee(w, a.nodes.station.Pair(r.Context(), in.On), "Zigbee chưa sẵn sàng. Chờ một lát rồi thử lại.")
}

func (a *app) removeZigbee(w http.ResponseWriter, r *request) error {
	var in struct{ Device string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	return didZigbee(w, a.nodes.station.Unpair(r.Context(), in.Device), "Chưa gỡ được thiết bị này. Hãy thử lại.")
}
