package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// A USB stick in this server speaks with Zigbee devices, through the service "zigbee" in deploy/docker/compose.yaml. The server
// sees in /sys which stick there is, but can't open it. It writes what it wants to a folder that both share, and reads there
// how it goes. Where bv-zigbee is in the system, as on Buddy OS, the server runs that one instead (spoke/zigbee_own.go).
// The choice of the stick is kept outside the database on purpose: the stick is in this machine, not in the one a backup goes to.

// Tests replace them.
var (
	zigbeeDir = "/zigbee"
	ttyDir    = "/sys/class/tty"
	devDir    = "/dev"
	zigbeeBin = "bv-zigbee"
)

type stick struct {
	Port    string `json:"port"`
	Name    string `json:"name"`
	Adapter string `json:"adapter"` // what Zigbee2MQTT calls its chip; "" when the stick doesn't tell
	id      string // what it calls itself; finds it again under another port
	socket  string // the USB socket it is in
	plain   bool   // a plain serial chip taken whatever it calls itself, such as a cable: others may be just the same
	baud    int
	flow    bool
}

// zigbeeSticks come from zigbee-herdsman 11 (MIT), src/adapter/adapterDiscovery.ts. The first that fits counts.
var zigbeeSticks = []stickRule{
	rule("1cf1:0030", "conbee", "deconz", 0, false),
	rule("0403:6015", "conbee", "deconz", 0, false),
	rule("10c4:ea60", "nabu.casa", "ember", 0, true),
	rule("303a:(4001|831a)", "nabu.casa.*zbt-2", "ember", 460800, true),
	rule("10c4:ea60", "slzb-06m", "ember", 0, false),
	rule("10c4:ea60", "slzb-07(_|$|mg24)", "ember", 0, true),
	rule("303a:4001", "sonoff.*cc2674p10", "zstack", 0, false),
	rule("10c4:ea60", "sonoff.*cc2674p10", "zstack", 0, false),
	rule("1a86:55d4", "sonoff.*plus", "ember", 0, false),
	rule("10c4:ea60", "sonoff.*(plus_v2|max|plus.*mg24|lite.*mg21)", "ember", 0, false),
	rule("10c4:ea60", "sonoff.*plus", "zstack", 0, false),
	rule("0403:6015", "electrolama", "zstack", 0, false),
	rule("10c4:ea60", "cc2652rb|slzb-0(7p7|6p7|6p10)|tubeszb", "zstack", 0, false),
	rule("0451:(16c8|16a8|bef3)", "", "zstack", 0, false),
	rule("1a86:7523", "tubeszb|zigstar", "zstack", 0, false),
	rule("2fe3:0100", "zephyr", "zboss", 0, false),
	rule("067b:2303|10c4:ea60|0403:6015", "zigate", "zigate", 0, false),
	rule("10c4:ea60|1a86:(55d4|7523)", "", "", 0, false), // the plain serial chips that sticks are made with, and other things too
	rule("0403:6001", "zigbee", "", 0, false),            // the plain FTDI chip, only where the stick names itself
}

type stickRule struct {
	usb, name *regexp.Regexp
	adapter   string
	baud      int
	flow      bool
}

func rule(usb, name, adapter string, baud int, flow bool) stickRule {
	return stickRule{regexp.MustCompile("^(" + usb + ")$"), regexp.MustCompile("(?i)" + name), adapter, baud, flow}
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
			if !known.usb.MatchString(usb) || !known.name.MatchString(called) {
				continue
			}
			name := product
			if !strings.Contains(strings.ToLower(product), strings.ToLower(maker)) {
				name = maker + " " + product
			}
			list = append(list, stick{Port: filepath.Join(devDir, p.Name()), Name: cmp.Or(strings.TrimSpace(name), "USB "+usb), Adapter: known.adapter, id: usb + ":" + called, socket: dir, plain: known.name.String() == "(?i)", baud: cmp.Or(known.baud, 115200), flow: known.flow})
			break
		}
	}
	return list
}

/* ---------- what is asked of the service ---------- */

func zigbeeSettings() map[string][]string { return factsIn(filepath.Join(zigbeeDir, "settings")) }

func writeZigbee(s stick, key string) error {
	text := fmt.Sprintf("stick=%s\nat=%s\nport=%s\nadapter=%s\nbaud=%d\nflow=%t\nkey=%s\nasked=%d\n", s.id, s.socket, s.Port, s.Adapter, s.baud, s.flow, key, time.Now().UnixNano()) // asked: once more is a new try
	return writeSafely(filepath.Join(zigbeeDir, "settings"), []byte(text), 0o600)                                                                                                    // or a power cut forgets the stick
}

// theStick is the one of the settings, and never one that may be another: a plain serial chip is known by its socket, any
// other by its name, at the stored port first. alike: something calls itself that, but it can't be told that it is the one.
func theStick(set map[string][]string, sticks []stick) (found stick, ok, alike bool) {
	var like []stick
	for _, s := range sticks {
		if s.id != fact(set, "stick") {
			continue
		}
		if s.plain && s.socket == fact(set, "at") || !s.plain && s.Port == fact(set, "port") {
			return s, true, false
		}
		like = append(like, s)
	}
	// settings from before the socket was kept: the only one of that name at the stored port is taken to be it
	if len(like) == 1 && (!like[0].plain || fact(set, "at") == "" && like[0].Port == fact(set, "port")) {
		return like[0], true, false
	}
	return stick{}, false, len(like) > 0
}

// followStick tells the service when the same stick is found at another port, such as after it was put into another socket.
func followStick() {
	now := zigbeeSettings()
	if len(now) == 0 {
		return
	}
	if s, ok, _ := theStick(now, findSticks()); ok && (s.Port != fact(now, "port") || fact(now, "at") == "") {
		s.Adapter = fact(now, "adapter") // an admin may have said it
		if err := writeZigbee(s, fact(now, "key")); err != nil {
			slog.Error("the Zigbee stick moved", "err", err)
		}
	}
}

/* ---------- our own driver ---------- */

// startZigbee gives the station our own driver where it is in the system. The channel closes once the driver has ended,
// which the server waits for before another hub may take over: two must never run one network.
func (a *app) startZigbee(ctx context.Context) <-chan struct{} {
	stopped := make(chan struct{})
	program, err := exec.LookPath(zigbeeBin)
	if info, gone := os.Stat(zigbeeDir); err != nil || gone != nil || !info.IsDir() {
		close(stopped)
		return stopped
	}
	own := &spoke.OwnZigbee{Program: program, Dir: zigbeeDir, Stick: chosenStick, Load: a.store.zigbeeNetwork, Store: a.store.keepZigbeeNetwork}
	if onBuddyOS() {
		own.Open = func(port string) error {
			line := "stick" // init takes back what it handed us
			if port != "" {
				line += " " + filepath.Base(port) // it hands us this port, and only it
			}
			_, err := askInit(line)
			return err
		}
	}
	a.nodes.station.Own = own
	go func() {
		defer close(stopped)
		spoke.Steady(ctx, func(ctx context.Context) { own.Run(ctx, &a.nodes.station) })
	}()
	return stopped
}

// chosenStick is the one an admin chose, wherever it is plugged in now.
func chosenStick() (spoke.ZigbeeStick, bool) {
	set := zigbeeSettings()
	if fact(set, "adapter") != "ember" {
		return spoke.ZigbeeStick{}, false
	}
	s, ok, _ := theStick(set, findSticks())
	if !ok {
		return spoke.ZigbeeStick{}, false
	}
	asked, _ := strconv.ParseInt(fact(set, "asked"), 10, 64)
	return spoke.ZigbeeStick{Port: s.Port, Baud: s.baud, Flow: s.flow, Asked: asked}, true
}

// keepZigbeeUsed remembers with the network that it is in use, for the machine that gets the database next.
func (s *store) keepZigbeeUsed(used bool) error {
	_, err := s.db.Exec(`UPDATE gateways SET zigbee_used = $1 WHERE spoke_id IS NULL`, used)
	return err
}

func (s *store) zigbeeNetwork() ([]byte, error) {
	var sealed []byte
	err := s.db.QueryRow(`SELECT zigbee_enc FROM gateways WHERE spoke_id IS NULL`).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) || err == nil && sealed == nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.open(sealed)
}

// keepZigbeeNetwork writes only over what the driver has seen: not over a backup restored while it ran.
func (s *store) keepZigbeeNetwork(was [32]byte, state []byte) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var sealed, now []byte
	if err := tx.QueryRow(`SELECT zigbee_enc FROM gateways WHERE spoke_id IS NULL FOR UPDATE`).Scan(&sealed); err != nil {
		return err
	}
	if sealed != nil {
		if now, err = s.open(sealed); err != nil {
			return err
		}
	}
	if sha256.Sum256(now) != was {
		return errors.New("the database has another network than the driver knows")
	}
	if _, err := tx.Exec(`UPDATE gateways SET zigbee_enc = $1 WHERE spoke_id IS NULL`, s.seal(state)); err != nil {
		return err
	}
	return tx.Commit()
}

var zigbeeTroubles = map[spoke.Trouble]string{
	spoke.ZigbeeSilent:   "USB Zigbee không trả lời. Hãy rút ra, cắm lại rồi thử lại.",
	spoke.ZigbeeOldStick: "Phần mềm trong USB này quá cũ. Hãy nâng firmware cho USB rồi thử lại.",
	spoke.ZigbeeOldApp:   "Phần mềm trong USB này mới hơn app biết. Hãy cập nhật app rồi thử lại.",
	spoke.ZigbeeNoState:  "Dữ liệu mạng Zigbee bị hỏng. Hãy khôi phục một bản sao lưu rồi thử lại.",
	spoke.ZigbeeBroken:   "Phần Zigbee dừng đột ngột. App tự thử lại.",
	spoke.ZigbeeCounter:  "USB này không nhận số đếm của mạng Zigbee nên app không dùng được. Hãy nâng firmware cho USB hoặc dùng USB khác.",
	spoke.ZigbeeLater:    "App chưa đọc hay ghi được dữ liệu mạng Zigbee. App tự thử lại.",
	spoke.ZigbeeNoPort:   "App không mở được USB này. Hãy rút ra, cắm lại rồi thử lại.",
}

const zigbeeAlike = "App không chắc USB Zigbee nào là của bạn: nó đã đổi chỗ cắm, hoặc có USB khác giống hệt. Hãy cắm lại đúng chỗ cũ, hoặc ngừng dùng rồi chọn lại."

func (a *app) ownZigbeeNow(w http.ResponseWriter, v *zigbeeView) {
	v.ZigbeeState = a.nodes.station.Zigbee()
	s, ok, alike := theStick(zigbeeSettings(), v.Sticks)
	if !ok {
		v.Phase, v.Port = "gone", ""
		if alike {
			v.Problem = said(w, zigbeeAlike)
		}
		return
	}
	v.Port = s.Port // it may be in another socket
	switch {
	case v.Online:
		v.Phase = "running"
	case v.Trouble != "":
		v.Phase, v.Problem = "failed", said(w, zigbeeTroubles[v.Trouble])
	default:
		v.Phase = "starting"
	}
	switch {
	case v.Counter:
		v.Warning = said(w, "USB chưa nhận lại số đếm của mạng nên thiết bị cũ có thể không trả lời. Hãy rút USB, cắm lại rồi thử lại.")
	case v.Full:
		v.Warning = said(w, "Đã đủ 250 thiết bị, không thêm được nữa.")
	case v.Zone:
		v.Warning = said(w, "Có cảm biến báo động một loại app chưa hiểu nên app không báo được.")
	case v.Unwilling > 0:
		v.Warning = said(w, "Có thiết bị chưa chịu gửi số liệu. Hãy đánh thức thiết bị rồi bấm Thử lại.")
	}
}

// zigbeeElsewhere is for a machine that has the network but no stick chosen: the second hub after it took over, or a new
// machine with a restored backup. The one stick that names itself as a Zigbee one is taken; the admin is told either way.
func (a *app) zigbeeElsewhere() (message, bool) {
	told := filepath.Join(zigbeeDir, "told")
	if a.nodes.station.Own == nil || len(zigbeeSettings()) > 0 {
		os.Remove(told)
		return message{}, false
	}
	var used bool
	err := a.store.db.QueryRow(`SELECT zigbee_used AND is_on AND zigbee_enc IS NOT NULL FROM gateways WHERE spoke_id IS NULL`).Scan(&used)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Error("zigbee", "err", err)
	}
	if !used {
		return message{}, false
	}
	const link = "/#/settings/gadgets"
	sure := slices.DeleteFunc(findSticks(), func(s stick) bool { return s.Adapter != "ember" }) // a plain serial chip has none
	if len(sure) == 1 {
		if err := writeZigbee(sure[0], rand.Text()); err != nil {
			slog.Error("zigbee", "err", err)
			return message{}, false
		}
		return message{title: "Zigbee đã chuyển sang máy này", body: "Máy này có đúng một USB Zigbee nên app dùng nó cho mạng Zigbee của bạn. Hãy mở Thiết bị thông minh để kiểm tra.", link: link}, true
	}
	if _, err := os.Stat(told); err == nil {
		return message{}, false
	}
	if err := os.WriteFile(told, nil, 0o600); err != nil {
		slog.Error("zigbee", "err", err)
	}
	return message{title: "Zigbee chưa chạy trên máy này", body: "App chưa biết dùng USB Zigbee nào trên máy đang chạy. Hãy cắm USB Zigbee vào máy này rồi chọn nó trong Thiết bị thông minh.", link: link}, true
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
	Own     bool   `json:"own"`     // our own driver: Silicon Labs sticks only
	Warning string `json:"warning"` // something to know while it runs, in words
}

var zigbeeFailures = []struct{ sign, words string }{
	{"cannot lock port|resource temporarily unavailable", "Một phần mềm khác trên máy chủ đang dùng USB này. Hãy tắt phần mềm đó, app tự thử lại."},
	{"econnrefused|not authori[sz]ed|mqtt failed", "Zigbee chưa nối được vào cổng thiết bị. App tự thử lại."},
	{"", "USB Zigbee không trả lời. Hãy rút ra, cắm lại rồi thử lại."},
}

func (a *app) zigbeeNow(w http.ResponseWriter, now time.Time) *zigbeeView {
	update := readUpdate(now)
	own := a.nodes.station.Own != nil
	if _, err := os.Stat(zigbeeDir); err != nil || !update.Possible && !own {
		return nil
	}
	set := zigbeeSettings()
	v := &zigbeeView{Sticks: findSticks(), Ready: update.Installed || own, On: len(set) > 0, Port: fact(set, "port"), Adapter: fact(set, "adapter"), Own: own}
	if !v.On {
		return v
	}
	if own {
		a.ownZigbeeNow(w, v)
		return v
	}
	v.ZigbeeState = a.nodes.station.Zigbee()
	_, there, alike := theStick(set, v.Sticks)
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
	case !there:
		v.Phase, v.Port = "gone", ""
		if alike {
			v.Problem = said(w, zigbeeAlike)
		}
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
		// the database first: with the settings gone and the network still in use there, the stick would be taken up again
		if err := a.store.keepZigbeeUsed(false); err != nil {
			return err
		}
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
	own := a.nodes.station.Own != nil
	if !own && !readUpdate(time.Now()).Installed {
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
	if own && s.Adapter != "ember" {
		return zigbeeRefusal("Hiện chỉ dùng được USB Zigbee chip Silicon Labs.")
	}
	if err := writeZigbee(s, cmp.Or(fact(zigbeeSettings(), "key"), rand.Text())); err != nil {
		return err
	}
	if own {
		if err := a.store.keepZigbeeUsed(true); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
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
