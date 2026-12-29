package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// option is one Advanced control. The app draws it from Kind alone, so a camera can offer
// something new without an app update.
type option struct {
	ID      string   `json:"id"`
	Group   string   `json:"group"`
	Label   string   `json:"label"`
	Kind    string   `json:"kind"` // range | choice | toggle | action | note
	Value   string   `json:"value"`
	Min     float64  `json:"min"`
	Max     float64  `json:"max"`
	Step    float64  `json:"step"`
	Choices []choice `json:"choices"`
	Confirm bool     `json:"confirm"`

	role  role // the lowest role that may use it; empty means admin
	apply func(ctx context.Context, value string) error
}

var errOptionChanged = apiError{http.StatusConflict, "changed", "Cài đặt này trên camera đã khác lúc bạn xem, nên chưa đổi gì. Hãy xem lại rồi chọn lại nếu cần."}

var errInvalidValue = errors.New("value is not allowed for this option")

var valueLabels = map[string]string{
	"ON": "Bật", "OFF": "Tắt", "AUTO": "Tự động", "MANUAL": "Thủ công",
}

func choices(values []string) []choice {
	list := make([]choice, 0, len(values))
	for _, v := range values {
		label := valueLabels[v]
		if label == "" {
			// "tt:IRLamp|On" reads better as "IRLamp On".
			label = strings.ReplaceAll(strings.TrimPrefix(v, "tt:"), "|", " ")
		}
		list = append(list, choice{v, label})
	}
	return list
}

func texts(nodes []*node) []string {
	var list []string
	for _, n := range nodes {
		// Cameras send either repeated elements or one space-separated list.
		list = append(list, strings.Fields(n.Content)...)
	}
	return list
}

func rangeOption(limits *node, current string) (option, bool) {
	lo, err1 := strconv.ParseFloat(limits.Text("Min"), 64)
	hi, err2 := strconv.ParseFloat(limits.Text("Max"), 64)
	if err1 != nil || err2 != nil || current == "" || !(lo < hi) {
		return option{}, false
	}
	step := 1.0
	if hi-lo <= 2 {
		step = (hi - lo) / 100
	}
	return option{Kind: "range", Value: current, Min: lo, Max: hi, Step: step}, true
}

// savedOption is an option as the database keeps it, to show without asking the camera. It can't be applied.
type savedOption struct {
	option
	Role role `json:"role"`
}

// options returns what a camera offered when it was last asked, and when that was. The list is nil when it has to be asked.
func (s *store) options(id string) (list []option, at time.Time, err error) {
	var raw []byte
	var unix int64
	err = s.db.QueryRow(`SELECT list, scanned_at FROM camera_options WHERE camera_id = $1`, id).Scan(&raw, &unix)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, at, nil
	}
	var saved []savedOption
	if err == nil {
		err = json.Unmarshal(raw, &saved)
	}
	for _, o := range saved {
		o.role = o.Role
		list = append(list, o.option)
	}
	return list, time.Unix(unix, 0), err
}

func optionsJSON(list []option) (string, error) {
	saved := []savedOption{}
	for _, o := range list {
		saved = append(saved, savedOption{o, o.role})
	}
	raw, err := json.Marshal(saved)
	return string(raw), err
}

func (s *store) saveOptions(id string, list []option, at time.Time) error {
	raw, err := optionsJSON(list)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO camera_options (camera_id, list, scanned_at, build) VALUES ($1, $2, $3, $4)
		ON CONFLICT (camera_id) DO UPDATE SET list = excluded.list, scanned_at = excluded.scanned_at, build = excluded.build`, id, raw, at.Unix(), s.buildName())
	return err
}

// renewOptions replaces the list read at was, unless a change or a new scan came first.
func (s *store) renewOptions(id string, list []option, at, was time.Time) error {
	raw, err := optionsJSON(list)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE camera_options SET list = $2, scanned_at = $3 WHERE camera_id = $1 AND scanned_at = $4`, id, raw, at.Unix(), was.Unix())
	return err
}

func (s *store) forgetOptions(id string) error {
	_, err := s.db.Exec(`DELETE FROM camera_options WHERE camera_id = $1`, id)
	return err
}

// oldOptions says whether another build read this list, as this one may know more about the camera. It says so once, so that
// only one request reads it again.
func (s *store) oldOptions(id string) (bool, error) {
	r, err := s.db.Exec(`UPDATE camera_options SET build = $2 WHERE camera_id = $1 AND build <> $2`, id, s.buildName())
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// renewOptions reads the list again while people use the one from an earlier build. When it can't, the next look tries again.
func (a *app) renewOptions(ctx context.Context, id string, was time.Time) {
	defer spoke.Caught()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	at := time.Now()
	conn, err := a.conn(ctx, id)
	var list []option
	if err == nil {
		list, err = conn.options(ctx)
	}
	if err != nil {
		slog.Info("camera options not renewed", "camera", id, "err", err)
		_, err = a.store.db.Exec(`UPDATE camera_options SET build = '' WHERE camera_id = $1 AND scanned_at = $2`, id, was.Unix())
	} else {
		err = a.store.renewOptions(id, list, at, was)
	}
	if err != nil {
		slog.Error("camera options not renewed", "camera", id, "err", err)
	}
}

// thisBuild tells one build of the server from another.
var thisBuild = sync.OnceValue(func() string {
	sum := sha256.New()
	path, err := os.Executable()
	if err == nil {
		var f *os.File
		if f, err = os.Open(path); err == nil {
			defer f.Close()
			_, err = io.Copy(sum, f)
		}
	}
	if err != nil {
		slog.Warn("which build this is stays unknown", "err", err)
		return ""
	}
	return hex.EncodeToString(sum.Sum(nil))
})

func (s *store) buildName() string {
	if s.build != "" {
		return s.build
	}
	return thisBuild()
}

func forRole(list []option, r role) []option {
	return slices.DeleteFunc(list, func(o option) bool { return !r.allows(cmp.Or(o.role, admin)) })
}

// optionsFor returns the options a role may use. Operators get the picture, the movement and
// the camera's own commands; anything that affects recording, doors or the system is admin's.
func (c *onvifConn) optionsFor(ctx context.Context, r role) ([]option, error) {
	list, err := c.options(ctx)
	return forRole(list, r), err
}

// options asks the camera what it supports. A service that fails is logged and left out, so
// that one bad answer does not hide the rest.
func (c *onvifConn) options(ctx context.Context) ([]option, error) {
	if c.rtsp {
		return []option{}, nil
	}
	list := []option{}
	sources, encoders := []string{}, []string{}
	for _, p := range c.profiles {
		if p.sourceToken != "" && !slices.Contains(sources, p.sourceToken) {
			sources = append(sources, p.sourceToken)
		}
		if p.encoderToken != "" && !slices.Contains(encoders, p.encoderToken) {
			encoders = append(encoders, p.encoderToken)
		}
	}
	parts := []func() ([]option, error){}
	if c.imaging != "" {
		for i, token := range sources {
			group := "Hình ảnh"
			if len(sources) > 1 {
				group = fmt.Sprintf("Hình ảnh, ống kính %d", i+1)
			}
			parts = append(parts, func() ([]option, error) { return c.imagingOptions(ctx, token, group) })
		}
	}
	for i, token := range encoders {
		number := ""
		if len(encoders) > 1 { // cameras often give all of them one name
			number = fmt.Sprintf("%d, ", i+1)
		}
		parts = append(parts, func() ([]option, error) { return c.encoderOptions(ctx, token, number) })
	}
	parts = append(parts,
		func() ([]option, error) { return c.vendorOptions(ctx) },
		func() ([]option, error) { return c.ptzOptions(ctx) },
		func() ([]option, error) { return c.deviceOptions(ctx) },
		func() ([]option, error) { return c.relayOptions(ctx) },
		func() ([]option, error) { return c.clockOptions(ctx) },
	)
	for _, part := range parts {
		found, err := part()
		if errors.Is(err, errCameraAuth) || errors.Is(err, errCameraUnreachable) {
			return nil, err
		}
		if err != nil && !errors.Is(err, errUnsupported) {
			slog.Info("camera option group skipped", "camera", c.cam.ID, "err", err)
		}
		list = append(list, found...)
	}
	if c.more != nil {
		list = append(slices.DeleteFunc(list, func(o option) bool { return o.ID == "vendor/imou" }), c.more(ctx)...)
	}
	return append(list, c.systemOptions()...), nil
}

// setOption sets one value. was is what the person saw, which may be old; nil skips that check.
func (c *onvifConn) setOption(ctx context.Context, r role, id, value string, was *string) error {
	list, err := c.optionsFor(ctx, r)
	if err != nil {
		return err
	}
	for _, o := range list {
		if o.ID != id {
			continue
		}
		switch o.Kind {
		case "toggle":
			if value != "true" && value != "false" {
				return errInvalidValue
			}
		case "range":
			v, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsNaN(v) || v < o.Min || v > o.Max {
				return errInvalidValue
			}
			value = strconv.FormatFloat(v, 'f', -1, 64)
		default:
			if !slices.ContainsFunc(o.Choices, func(ch choice) bool { return ch.Value == value }) {
				return errInvalidValue
			}
		}
		if was != nil && o.Kind != "action" && o.Value != *was {
			return errOptionChanged
		}
		return o.apply(ctx, value)
	}
	if was != nil { // seen in a list from before, perhaps of another camera at this address
		return errOptionChanged
	}
	return errNotFound
}

func (c *onvifConn) imagingOptions(ctx context.Context, token, group string) ([]option, error) {
	source := `<VideoSourceToken>` + esc(token) + `</VideoSourceToken>`
	r, err := c.call(ctx, c.imaging, nsImaging, "GetImagingSettings", source)
	if err != nil {
		return nil, err
	}
	now := r.Get("ImagingSettings")
	if r, err = c.call(ctx, c.imaging, nsImaging, "GetOptions", source); err != nil {
		return nil, err
	}
	limits := r.Get("ImagingOptions")

	var list []option
	add := func(o option, field, label string, body func(value string) string) {
		o.ID, o.Group, o.Label, o.role = "imaging/"+token+"/"+field, group, label, operator
		o.apply = func(ctx context.Context, v string) error {
			// Only the changed setting is sent; ONVIF keeps the ones left out.
			_, err := c.call(ctx, c.imaging, nsImaging, "SetImagingSettings",
				source+`<ImagingSettings>`+body(esc(v))+`</ImagingSettings><ForcePersistence>true</ForcePersistence>`)
			return err
		}
		list = append(list, o)
	}
	for _, f := range [][2]string{{"Brightness", "Độ sáng"}, {"Contrast", "Độ tương phản"}, {"ColorSaturation", "Độ bão hoà màu"}, {"Sharpness", "Độ sắc nét"}} {
		if o, ok := rangeOption(limits.Get(f[0]), now.Text(f[0])); ok {
			add(o, f[0], f[1], func(v string) string { return "<tt:" + f[0] + ">" + v + "</tt:" + f[0] + ">" })
		}
	}
	if modes := texts(limits.All("IrCutFilterModes")); len(modes) > 1 && now.Get("IrCutFilter") != nil {
		// The filter blocks infrared, so ON is the daytime picture.
		o := option{Kind: "choice", Value: now.Text("IrCutFilter"), Choices: choices(modes)}
		for i, ch := range o.Choices {
			o.Choices[i].Label = map[string]string{"ON": "Ban ngày", "OFF": "Ban đêm", "AUTO": "Tự động"}[ch.Value]
			if o.Choices[i].Label == "" {
				o.Choices[i].Label = ch.Label
			}
		}
		add(o, "IrCutFilter", "Chế độ ngày đêm", func(v string) string { return "<tt:IrCutFilter>" + v + "</tt:IrCutFilter>" })
	}
	for _, f := range [][2]string{{"WideDynamicRange", "Chống ngược sáng (WDR)"}, {"BacklightCompensation", "Bù sáng nền"}, {"Exposure", "Phơi sáng"}, {"WhiteBalance", "Cân bằng trắng"}} {
		wrap := func(inner string) string { return "<tt:" + f[0] + ">" + inner + "</tt:" + f[0] + ">" }
		mode, level := now.Text(f[0], "Mode"), now.Text(f[0], "Level")
		if modes := texts(limits.All(f[0], "Mode")); len(modes) > 1 && mode != "" {
			add(option{Kind: "choice", Value: mode, Choices: choices(modes)}, f[0]+".Mode", f[1], func(v string) string {
				keep := ""
				if level != "" {
					keep = "<tt:Level>" + esc(level) + "</tt:Level>"
				}
				return wrap("<tt:Mode>" + v + "</tt:Mode>" + keep)
			})
		}
		if o, ok := rangeOption(limits.Get(f[0], "Level"), level); ok && mode != "" {
			add(o, f[0]+".Level", f[1]+", mức", func(v string) string {
				return wrap("<tt:Mode>" + esc(mode) + "</tt:Mode><tt:Level>" + v + "</tt:Level>")
			})
		}
	}
	return list, nil
}

func (c *onvifConn) encoderOptions(ctx context.Context, token, number string) ([]option, error) {
	ref := `<ConfigurationToken>` + esc(token) + `</ConfigurationToken>`
	r, err := c.call(ctx, c.media, nsMedia, "GetVideoEncoderConfiguration", ref)
	if err != nil {
		return nil, err
	}
	cfg := r.Get("Configuration")
	if r, err = c.call(ctx, c.media, nsMedia, "GetVideoEncoderConfigurationOptions", ref); err != nil {
		return nil, err
	}
	limits := r.Get("Options")
	encoding := cfg.Text("Encoding")
	codec, extended := limits.Get(encoding), limits.Get("Extension", encoding)

	group := "Luồng video " + number + cfg.Text("Name")
	var list []option
	add := func(o option, field, label string, set func(value string)) {
		o.ID, o.Group, o.Label = "encoder/"+token+"/"+field, group, label
		o.apply = func(ctx context.Context, v string) error {
			set(v)
			var b strings.Builder
			for _, child := range cfg.Children {
				child.Write(&b, nsMedia)
			}
			_, err := c.call(ctx, c.media, nsMedia, "SetVideoEncoderConfiguration",
				`<Configuration token="`+esc(token)+`">`+b.String()+`</Configuration><ForcePersistence>true</ForcePersistence>`)
			return err
		}
		list = append(list, o)
	}

	width, height := cfg.Get("Resolution", "Width"), cfg.Get("Resolution", "Height")
	var sizes []choice
	for _, s := range codec.All("ResolutionsAvailable") {
		v := s.Text("Width") + "x" + s.Text("Height")
		sizes = append(sizes, choice{v, strings.Replace(v, "x", " × ", 1)})
	}
	if len(sizes) > 1 && width != nil && height != nil {
		add(option{Kind: "choice", Value: width.Text() + "x" + height.Text(), Choices: sizes}, "Resolution", "Độ phân giải", func(v string) {
			width.Content, height.Content, _ = strings.Cut(v, "x")
		})
	}
	for _, f := range []struct {
		target *node
		limits *node
		label  string
	}{
		{cfg.Get("RateControl", "FrameRateLimit"), codec.Get("FrameRateRange"), "Khung hình mỗi giây"},
		{cfg.Get("RateControl", "BitrateLimit"), extended.Get("BitrateRange"), "Bitrate (kbps)"},
		{cfg.Get(encoding, "GovLength"), codec.Get("GovLengthRange"), "Khoảng cách khung hình chính"},
		{cfg.Get("Quality"), limits.Get("QualityRange"), "Chất lượng"},
	} {
		if o, ok := rangeOption(f.limits, f.target.Text()); ok {
			if f.target.XMLName.Local != "Quality" {
				o.Step = 1 // these are integers in the schema, whatever their range
			}
			add(o, f.target.XMLName.Local, f.label, func(v string) { f.target.Content = v })
		}
	}
	return list, nil
}

func (c *onvifConn) ptzOptions(ctx context.Context) ([]option, error) {
	p, err := c.ptzProfile()
	if err != nil {
		return nil, err
	}
	r, err := c.call(ctx, c.ptz, nsPTZ, "GetNodes", "")
	if err != nil {
		return nil, err
	}
	token := `<ProfileToken>` + esc(p.Token) + `</ProfileToken>`
	var list []option
	if r.Text("PTZNode", "HomeSupported") == "true" {
		position := func(id, label, button, op string, r role) option {
			return option{ID: id, Group: "Quay quét", Label: label, Kind: "action", role: r, Confirm: id == "ptz/set-home", Choices: []choice{{"go", button}},
				apply: func(ctx context.Context, _ string) error {
					_, err := c.call(ctx, c.ptz, nsPTZ, op, token)
					return err
				}}
		}
		list = append(list,
			position("ptz/home", "Vị trí gốc", "Về vị trí gốc", "GotoHomePosition", operator),
			position("ptz/set-home", "Đặt vị trí gốc", "Lưu vị trí hiện tại", "SetHomePosition", admin))
	}
	if commands := texts(r.All("PTZNode", "AuxiliaryCommands")); len(commands) > 0 {
		list = append(list, option{ID: "ptz/aux", Group: "Quay quét", Label: "Lệnh riêng của camera", Kind: "action", role: operator, Choices: choices(commands),
			apply: func(ctx context.Context, v string) error {
				return c.client().Order(ctx, "ptz/aux", v, c.ptz, token)
			}})
	}
	return list, nil
}

func (c *onvifConn) deviceOptions(ctx context.Context) ([]option, error) {
	r, err := c.call(ctx, c.device, nsDevice, "GetServiceCapabilities", "")
	commands := strings.Fields(r.Get("Capabilities", "Misc").Attr("AuxiliaryCommands"))
	if err != nil || len(commands) == 0 {
		return nil, err
	}
	return []option{{ID: "device/aux", Group: "Thiết bị", Label: "Lệnh riêng của camera", Kind: "action", role: operator, Choices: choices(commands),
		apply: func(ctx context.Context, v string) error {
			return c.client().Order(ctx, "device/aux", v, "", "")
		}}}, nil
}

func (c *onvifConn) relayOptions(ctx context.Context) ([]option, error) {
	r, err := c.call(ctx, c.device, nsDevice, "GetRelayOutputs", "")
	var list []option
	for _, relay := range r.All("RelayOutputs") {
		token := relay.Attr("token")
		list = append(list, option{ID: "relay/" + token, Group: "Thiết bị", Label: "Ngõ ra (đèn, còi, khoá cửa) " + token, Kind: "action", Confirm: true, Choices: []choice{{"active", "Bật"}, {"inactive", "Tắt"}},
			apply: func(ctx context.Context, v string) error {
				return c.client().Order(ctx, "relay/"+token, v, "", "")
			}})
	}
	return list, err
}

// clockOptions lets the camera keep its own time from the internet.
func (c *onvifConn) clockOptions(ctx context.Context) ([]option, error) {
	r, err := c.call(ctx, c.device, nsDevice, "GetSystemDateAndTime", "")
	now := r.Get("SystemDateAndTime")
	kind := now.Text("DateTimeType")
	if err != nil || (kind != "NTP" && kind != "Manual") {
		return nil, err
	}
	return []option{{ID: "system/ntp", Group: "Hệ thống", Label: "Tự chỉnh giờ qua Internet (NTP)", Kind: "toggle", Value: fmt.Sprint(kind == "NTP"),
		apply: func(ctx context.Context, v string) error {
			zone := ""
			if tz := now.Text("TimeZone", "TZ"); tz != "" {
				zone = `<TimeZone><tt:TZ>` + esc(tz) + `</tt:TZ></TimeZone>`
			}
			body := `<DateTimeType>NTP</DateTimeType><DaylightSavings>` + esc(firstNonEmpty(now.Text("DaylightSavings"), "false")) + `</DaylightSavings>` + zone
			if v == "false" {
				body = manualTime(firstNonEmpty(now.Text("DaylightSavings"), "false"), zone)
			}
			_, err := c.call(ctx, c.device, nsDevice, "SetSystemDateAndTime", body)
			return err
		}}}, nil
}

func manualTime(daylight, zone string) string {
	t := time.Now().UTC()
	return fmt.Sprintf(`<DateTimeType>Manual</DateTimeType><DaylightSavings>%s</DaylightSavings>%s<UTCDateTime>`+
		`<tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time>`+
		`<tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></UTCDateTime>`,
		esc(daylight), zone, t.Hour(), t.Minute(), t.Second(), t.Year(), t.Month(), t.Day())
}

func (c *onvifConn) systemOptions() []option {
	return []option{
		{ID: "system/time", Group: "Hệ thống", Label: "Đồng hồ", Kind: "action", Choices: []choice{{"sync", "Đồng bộ giờ với máy chủ"}},
			apply: func(ctx context.Context, _ string) error {
				_, err := c.call(ctx, c.device, nsDevice, "SetSystemDateAndTime", manualTime("false", ""))
				return err
			}},
		{ID: "system/reboot", Group: "Hệ thống", Label: "Khởi động lại", Kind: "action", Confirm: true, Choices: []choice{{"reboot", "Khởi động lại camera"}},
			apply: func(ctx context.Context, _ string) error {
				_, err := c.call(ctx, c.device, nsDevice, "SystemReboot", "")
				return err
			}},
	}
}
