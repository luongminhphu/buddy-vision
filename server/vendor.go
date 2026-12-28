package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/luongminhphu/buddy-vision/server/onvif"
)

// Makers' own APIs, for the AI features and settings ONVIF has no switch for. Each driver reads what the
// camera has and leaves out what it does not answer.

const (
	aiGroup = "AI trên camera"
	vigiAPI = "VIGI OpenAPI"
)

// Imou is Dahua's home brand. Its cameras say Lechange or LC.
var dahuaMakers = onvif.DahuaMakers

var hikvisionMakers = onvif.HikvisionMakers

var vendors = []struct {
	match   *regexp.Regexp // on the manufacturer the camera reports
	name    string
	options func(*onvifConn, context.Context) ([]option, error)
}{
	// Annke, HiLook, HiWatch and others are Hikvision hardware with the same API.
	{hikvisionMakers, "Hikvision", (*onvifConn).hikvisionOptions},
	{dahuaMakers, "Dahua", (*onvifConn).dahuaOptions},
	{regexp.MustCompile(`(?i)tp-?link|vigi`), vigiAPI, (*onvifConn).vigiOptions},
}

// vendorRefused remembers logins a maker's API turned down. Hikvision and Dahua keep ONVIF
// accounts apart from device accounts and lock out repeated failures, so ask only once.
var vendorRefused sync.Map // camera -> struct{}

func (c *onvifConn) vendorOptions(ctx context.Context) ([]option, error) {
	info, err := c.info(ctx)
	if err != nil {
		return nil, err
	}
	for _, v := range vendors {
		if !v.match.MatchString(info.Manufacturer) {
			continue
		}
		err := errCameraAuth
		var list []option
		if _, refused := vendorRefused.Load(c.cam); !refused {
			list, err = v.options(c, ctx)
		}
		if errors.Is(err, errCameraAuth) {
			vendorRefused.Store(c.cam, struct{}{})
			return []option{{ID: "vendor/note", Group: aiGroup, Label: "Chưa mở được API " + v.name, Kind: "note",
				Value: "Tài khoản ONVIF này không dùng được cho API của hãng. Hãy sửa camera và nhập tài khoản quản trị của chính camera."}}, nil
		}
		if errors.Is(err, errCameraUnreachable) {
			if v.name == vigiAPI && !strings.Contains(strings.ToLower(info.Model), "vigi") {
				return c.tapoOptions(ctx)
			}
			return nil, errUnsupported // ONVIF answers, so only the maker's API is off
		}
		if brandOf(info.Manufacturer) == "imou" {
			for i := range list {
				if list[i].ID == "vendor/person" {
					list[i].ID, list[i].Value = "vendor/imou", "Camera Imou không mở mục này trong mạng nhà. Quản trị viên kết nối Imou một lần trong Cài đặt là bật tắt được tại đây."
				}
			}
		}
		return list, err
	}
	return nil, errUnsupported
}

func toggle(id, label string, on bool, apply func(ctx context.Context, value string) error) option {
	return option{ID: id, Group: aiGroup, Label: label, Kind: "toggle", Value: fmt.Sprint(on), apply: apply}
}

var rtspWebPort = "80" // a variable for the tests

func (c *onvifConn) vendorBase() (string, error) {
	u, err := url.Parse(c.device)
	if err != nil {
		return "", err
	}
	if c.rtsp { // known by its stream address alone
		if u, err = url.Parse(c.cam.URL); err != nil {
			return "", err
		}
		return "http://" + net.JoinHostPort(u.Hostname(), rtspWebPort), nil
	}
	return u.Scheme + "://" + u.Host, nil
}

// makerClosed remembers cameras, such as Imou's, that answer ONVIF and leave every question to the maker's API waiting.
var makerClosed sync.Map // camera -> struct{}

// vendorHTTP calls an API on the camera's own web port.
func (c *onvifConn) vendorHTTP(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	if _, closed := makerClosed.Load(c.cam); closed {
		return 0, nil, fmt.Errorf("%w: its maker's API stayed silent before", errCameraUnreachable)
	}
	base, err := c.vendorBase()
	if err != nil {
		return 0, nil, err
	}
	contentType := ""
	if body != nil {
		contentType = "application/xml"
	}
	status, _, data, err := c.http(ctx, method, base+path, body, contentType, 1<<20)
	if err == nil && status == http.StatusUnauthorized {
		err = errCameraAuth
	}
	return status, data, err
}

// shortcut: channel 1 only; loop over channels when recorders or multi-lens models are needed.
var hikvisionFeatures = [][2]string{
	{"/ISAPI/System/Video/inputs/channels/1/motionDetection", "Phát hiện chuyển động"},
	{"/ISAPI/Smart/LineDetection/1", "Vượt hàng rào ảo"},
	{"/ISAPI/Smart/FieldDetection/1", "Xâm nhập vùng"},
	{"/ISAPI/Smart/regionEntrance/1", "Đi vào vùng"},
	{"/ISAPI/Smart/regionExiting/1", "Rời khỏi vùng"},
	{"/ISAPI/Smart/FaceDetect/1", "Phát hiện khuôn mặt"},
	{"/ISAPI/Smart/SceneChangeDetection/1", "Camera bị xoay hoặc che"},
}

func (c *onvifConn) hikvisionOptions(ctx context.Context) ([]option, error) {
	var list []option
	for _, f := range hikvisionFeatures {
		doc, err := c.isapi(ctx, http.MethodGet, f[0])
		if err != nil {
			return nil, err
		}
		if doc.Get("enabled") == nil {
			continue
		}
		list = append(list, toggle("hikvision"+f[0], f[1], doc.Text("enabled") == "true", func(ctx context.Context, v string) error {
			doc.Get("enabled").Content = v
			return c.isapiPut(ctx, f[0], doc)
		}))
		if strings.HasSuffix(f[0], "/motionDetection") {
			o, ok, err := c.hikvisionTarget(ctx, f[0], doc)
			if err != nil {
				return nil, err
			}
			if ok {
				list = append(list, o)
			}
		}
	}
	for _, page := range hikvisionPages {
		doc, err := c.isapi(ctx, http.MethodGet, page.path)
		if err != nil {
			return nil, err
		}
		if doc == nil {
			continue
		}
		limits, err := c.isapi(ctx, http.MethodGet, page.path+"/capabilities")
		if err != nil {
			return nil, err
		}
		for _, f := range page.fields {
			part, path := doc, page.path
			if f.part != "" { // a part of the page has an address of its own
				part, path = doc.Get(f.at[0]), page.path+"/"+f.part
			}
			field := doc.Get(f.at...)
			o, ok := isapiOption(field, limits.Get(f.at...))
			if !ok {
				continue
			}
			o.ID, o.Group, o.Label = "hikvision"+page.path+"/"+strings.Join(f.at, "/"), f.group, f.label
			o.apply = func(ctx context.Context, v string) error {
				field.Content = v
				return c.isapiPut(ctx, path, part)
			}
			list = append(list, o)
		}
	}
	return list, nil
}

const anyTarget = "all" // the camera itself leaves the field empty

// hikvisionTarget lets motion count only when people or vehicles make it. Cameras that can't tell them apart don't mention it.
func (c *onvifConn) hikvisionTarget(ctx context.Context, path string, doc *node) (option, bool, error) {
	layout := doc.Get("MotionDetectionLayout")
	if layout == nil {
		return option{}, false, nil
	}
	limits, err := c.isapi(ctx, http.MethodGet, path+"/capabilities")
	if err != nil {
		return option{}, false, err
	}
	field := layout.Get("targetType")
	can := cmp.Or(limits.Get("MotionDetectionLayout", "targetType"), limits.Get("targetType"), field)
	if can == nil {
		return option{}, false, nil
	}
	allowed := firstNonEmpty(can.Attr("opt"), "human,vehicle")
	value := strings.ReplaceAll(field.Text(), " ", "")
	o := option{ID: "hikvision" + path + "/targetType", Group: aiGroup, Label: "Chỉ báo chuyển động của", Kind: "choice", Value: firstNonEmpty(value, anyTarget), Choices: []choice{{anyTarget, "Mọi thứ"}}}
	if value == "vehicle,human" {
		o.Value = "human,vehicle"
	}
	for _, x := range []choice{{"human", "Người"}, {"vehicle", "Xe"}, {"human,vehicle", "Người và xe"}} {
		if !slices.ContainsFunc(strings.Split(x.Value, ","), func(one string) bool { return !strings.Contains(allowed, one) }) {
			o.Choices = append(o.Choices, x)
		}
	}
	o.apply = func(ctx context.Context, v string) error {
		if field == nil {
			field = &node{XMLName: xml.Name{Space: layout.XMLName.Space, Local: "targetType"}}
			layout.Children = append(layout.Children, field)
		}
		if field.Content = v; v == anyTarget {
			field.Content = ""
		}
		return c.isapiPut(ctx, path, doc)
	}
	return o, len(o.Choices) > 1, nil
}

const (
	lightGroup   = "Đèn hỗ trợ"
	pictureGroup = "Hình ảnh, thêm từ hãng"
	textGroup    = "Chữ trên hình"
	soundGroup   = "Âm thanh"
	privateGroup = "Riêng tư và ghi hình"
)

type isapiField struct {
	part         string // its own address below the page, if it has one
	at           []string
	group, label string
}

// The camera's own capability answer decides which of these it offers, and with what values.
var hikvisionPages = []struct {
	path   string
	fields []isapiField
}{
	{"/ISAPI/Image/channels/1", []isapiField{
		{"SupplementLight", []string{"SupplementLight", "supplementLightMode"}, lightGroup, "Loại đèn"},
		{"SupplementLight", []string{"SupplementLight", "mixedLightBrightnessRegulatMode"}, lightGroup, "Chỉnh độ sáng đèn"},
		{"SupplementLight", []string{"SupplementLight", "whiteLightBrightness"}, lightGroup, "Độ sáng đèn trắng"},
		{"SupplementLight", []string{"SupplementLight", "irLightBrightness"}, lightGroup, "Độ sáng hồng ngoại"},
		{"ImageFlip", []string{"ImageFlip", "enabled"}, pictureGroup, "Lật hình"},
		{"ImageFlip", []string{"ImageFlip", "ImageFlipStyle"}, pictureGroup, "Kiểu lật"},
		{"noiseReduce", []string{"NoiseReduce", "mode"}, pictureGroup, "Giảm nhiễu"},
		{"noiseReduce", []string{"NoiseReduce", "GeneralMode", "generalLevel"}, pictureGroup, "Giảm nhiễu, mức"},
		{"powerLineFrequency", []string{"powerLineFrequency", "powerLineFrequencyMode"}, pictureGroup, "Tần số điện lưới"},
	}},
	{"/ISAPI/System/Video/inputs/channels/1/overlays", []isapiField{
		{"", []string{"DateTimeOverlay", "enabled"}, textGroup, "Hiện ngày giờ"},
		{"", []string{"channelNameOverlay", "enabled"}, textGroup, "Hiện tên camera"},
	}},
	{"/ISAPI/System/TwoWayAudio/channels/1", []isapiField{
		{"", []string{"speakerVolume"}, soundGroup, "Âm lượng loa"},
		{"", []string{"microphoneVolume"}, soundGroup, "Độ nhạy micro"},
		{"", []string{"noisereduce"}, soundGroup, "Lọc tiếng ồn"},
	}},
}

var isapiLabels = map[string]string{
	"mixed": "Kết hợp", "whiteLight": "Đèn trắng", "colorVuWhiteLight": "Đèn trắng", "irLight": "Hồng ngoại", "eventIntelligence": "Thông minh", "close": "Tắt",
	"auto": "Tự động", "manual": "Thủ công", "general": "Thường", "advanced": "Chuyên sâu",
	"LEFTRIGHT": "Trái phải", "UPDOWN": "Trên dưới", "CENTER": "Xoay 180 độ", "AUTO": "Tự động", "50hz": "50 Hz", "60hz": "60 Hz",
}

// isapiOption turns a field into a control by what the capability answer says about it.
func isapiOption(field, limits *node) (option, bool) {
	value := field.Text()
	if value == "true" || value == "false" {
		return option{Kind: "toggle", Value: value}, true
	}
	if value == "" || len(field.Children) > 0 {
		return option{}, false
	}
	if values := strings.FieldsFunc(limits.Attr("opt"), func(r rune) bool { return r == ',' || r == ' ' }); len(values) > 1 {
		o := option{Kind: "choice", Value: value}
		for _, v := range values {
			o.Choices = append(o.Choices, choice{v, firstNonEmpty(isapiLabels[v], v)})
		}
		return o, true
	}
	lo, err1 := strconv.ParseFloat(limits.Attr("min"), 64)
	hi, err2 := strconv.ParseFloat(limits.Attr("max"), 64)
	return option{Kind: "range", Value: value, Min: lo, Max: hi, Step: 1}, err1 == nil && err2 == nil && lo < hi
}

// isapi reads a document. It is nil when the camera has no such page.
func (c *onvifConn) isapi(ctx context.Context, method, path string) (*node, error) {
	status, data, err := c.vendorHTTP(ctx, method, path, nil)
	if err != nil {
		return nil, err
	}
	var doc node
	if status != http.StatusOK || xml.Unmarshal(data, &doc) != nil {
		return nil, nil
	}
	return &doc, nil
}

// isapiPut sends the whole document back, so drawn regions, schedules and fields this server does not know are kept.
func (c *onvifConn) isapiPut(ctx context.Context, path string, doc *node) error {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	doc.Write(&b, "")
	status, data, err := c.vendorHTTP(ctx, http.MethodPut, path, []byte(b.String()))
	if err != nil {
		return err
	}
	return isapiFault(status, data)
}

func isapiFault(status int, data []byte) error {
	if status == http.StatusOK {
		return nil
	}
	var answer node
	xml.Unmarshal(data, &answer)
	return cameraFault{Reason: firstNonEmpty(answer.Text("subStatusCode"), answer.Text("statusString"), fmt.Sprintf("HTTP %d", status))}
}

var (
	dahuaLine  = regexp.MustCompile(`(?m)^table\.([\w.\[\]]+)=(.*?)\r?$`)
	dahuaRule  = regexp.MustCompile(`^VideoAnalyseRule\[0\]\[\d+\]\.Enable$`)
	dahuaTypes = map[string]string{
		"CrossLineDetection": "Vượt hàng rào ảo", "CrossRegionDetection": "Xâm nhập vùng", "FaceDetection": "Phát hiện khuôn mặt",
		"LeftDetection": "Vật bị bỏ lại", "TakenAwayDetection": "Vật bị lấy đi", "WanderDetection": "Lảng vảng",
	}
	dahuaFixed = [][2]string{
		{"MotionDetect[0].Enable", "Phát hiện chuyển động"},
		{"SmartMotionDetect[0].Enable", "Chuyển động thông minh"},
		{"SmartMotionDetect[0].ObjectTypes.Human", "Nhận diện người"},
		{"SmartMotionDetect[0].ObjectTypes.Vehicle", "Nhận diện xe"},
	}
	// Offered only when the camera's own table has the field.
	dahuaMore = []struct{ key, kind, group, label string }{
		{"VideoInOptions[0].Mirror", "toggle", pictureGroup, "Lật trái phải"},
		{"VideoInOptions[0].Flip", "toggle", pictureGroup, "Lật trên dưới"},
		{"VideoWidget[0].TimeTitle.EncodeBlend", "toggle", textGroup, "Hiện ngày giờ"},
		{"VideoWidget[0].ChannelTitle.EncodeBlend", "toggle", textGroup, "Hiện tên camera"},
		{"LightGlobal[0].Enable", "toggle", lightGroup, "Đèn báo trên thân camera"},
		{"LeLensMask[0].Enable", "toggle", privateGroup, "Che ống kính"},
		{"RecordMode[0].Mode", "choice", privateGroup, "Ghi hình trên camera"},
	}
	dahuaHuman  = regexp.MustCompile(`(?i)^\w*(human|people|person)\w*(\[0\])*\.Enable$|^\w+\[0\].*\.\w*(human|people|person)\w*(\.Enable)?$`)
	dahuaSmart  = regexp.MustCompile(`(?i)detect|analy|smart|human|people|person|alarm|track`)
	dahuaRecord = []choice{{"0", "Theo lịch"}, {"1", "Luôn ghi"}, {"2", "Tắt"}}
)

func (c *onvifConn) dahuaOptions(ctx context.Context) ([]option, error) {
	config := map[string]string{}
	var order []string
	refused := 0 // the last answer that was no table
	for _, table := range []string{"MotionDetect", "SmartMotionDetect", "VideoAnalyseRule", "VideoInOptions", "VideoWidget", "LightGlobal", "LeLensMask", "RecordMode"} {
		status, data, err := c.vendorHTTP(ctx, http.MethodGet, "/cgi-bin/configManager.cgi?action=getConfig&name="+table, nil)
		if errors.Is(err, errCameraUnreachable) && len(config) == 0 {
			return []option{personNote("Camera không mở API của hãng trong mạng nhà, nên app chưa bật tắt được. Hãy chỉnh trong app của hãng.")}, nil
		}
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			refused = status
			continue
		}
		for _, m := range dahuaLine.FindAllStringSubmatch(string(data), -1) {
			config[m[1]] = m[2]
			order = append(order, m[1])
		}
	}
	var list []option
	set := func(key string) func(context.Context, string) error {
		return func(ctx context.Context, v string) error {
			status, data, err := c.vendorHTTP(ctx, http.MethodGet, "/cgi-bin/configManager.cgi?action=setConfig&"+key+"="+v, nil)
			if err != nil {
				return err
			}
			// A refused write can still be a 200, with "Error" as its body.
			if status != http.StatusOK || strings.HasPrefix(strings.ToLower(strings.TrimSpace(string(data))), "error") {
				return cameraFault{Reason: fmt.Sprintf("HTTP %d %s", status, strings.TrimSpace(string(data[:min(len(data), 100)])))}
			}
			return nil
		}
	}
	add := func(key, label string) {
		if value := config[key]; value == "true" || value == "false" {
			list = append(list, toggle("dahua/"+key, label, value == "true", set(key)))
		}
	}
	for _, f := range dahuaFixed {
		add(f[0], f[1])
	}
	if _, known := config["SmartMotionDetect[0].ObjectTypes.Human"]; !known {
		list = append(list, c.dahuaPeople(ctx, config, refused, set)...)
	}
	for _, key := range order {
		if !dahuaRule.MatchString(key) {
			continue
		}
		rule := strings.TrimSuffix(key, "Enable")
		kind := config[rule+"Type"]
		label := firstNonEmpty(dahuaTypes[kind], kind)
		if name := config[rule+"Name"]; name != "" {
			label += " (" + name + ")"
		}
		add(key, label)
	}
	for _, f := range dahuaMore {
		o := option{ID: "dahua/" + f.key, Group: f.group, Label: f.label, Kind: f.kind, Value: config[f.key], apply: set(f.key)}
		if f.kind == "choice" {
			o.Choices = dahuaRecord
		}
		if o.Value == "true" || o.Value == "false" || slices.ContainsFunc(o.Choices, func(ch choice) bool { return ch.Value == o.Value }) {
			list = append(list, o)
		}
	}
	return list, nil
}

func personNote(text string) option {
	return option{ID: "vendor/person", Group: aiGroup, Label: "Nhận diện người", Kind: "note", Value: text}
}

// dahuaPeople looks through everything a camera keeps, as models name their person detection differently. When there is
// none, it says what the camera does have. Only names leave this function: the answer holds passwords too.
func (c *onvifConn) dahuaPeople(ctx context.Context, config map[string]string, refused int, set func(key string) func(context.Context, string) error) []option {
	base, err := c.vendorBase()
	if err != nil {
		return nil
	}
	status, _, data, err := c.http(ctx, http.MethodGet, base+"/cgi-bin/configManager.cgi?action=getConfig&name=All", nil, "", 8<<20)
	if err != nil || status != http.StatusOK {
		data = nil
	}
	var list []option
	tables := map[string]bool{}
	for _, m := range dahuaLine.FindAllStringSubmatch(string(data), -1) {
		name, _, _ := strings.Cut(m[1], "[")
		name, _, _ = strings.Cut(name, ".")
		tables[name] = true
		if dahuaHuman.MatchString(m[1]) && (m[2] == "true" || m[2] == "false") {
			list = append(list, toggle("dahua/"+m[1], "Nhận diện người ("+m[1]+")", m[2] == "true", set(m[1])))
		}
	}
	if len(list) > 0 {
		return list
	}
	if len(config) == 0 && len(tables) == 0 {
		return []option{personNote(fmt.Sprintf("Camera không cho app đọc cài đặt này trong mạng nhà (HTTP %d). Hãy chỉnh trong app của hãng.", refused))}
	}
	for key := range config {
		name, _, _ := strings.Cut(key, "[")
		tables[name] = true
	}
	names := slices.DeleteFunc(slices.Sorted(maps.Keys(tables)), func(name string) bool { return !dahuaSmart.MatchString(name) })
	return []option{personNote("Camera không báo có mục này trong mạng nhà. Các mục nhận dạng camera báo có: " + firstNonEmpty(strings.Join(names[:min(len(names), 20)], ", "), "không có") + ".")}
}

var vigiFeatures = [][2]string{
	{"MotionDetection", "Phát hiện chuyển động"},
	{"PeopleDetection", "Nhận diện người"},
	{"VehicleDetection", "Nhận diện xe"},
	{"CrosslineDetection", "Vượt hàng rào ảo"},
	{"InvasionDetection", "Xâm nhập vùng"},
	{"AreaEntryDetection", "Đi vào vùng"},
	{"AreaLeaveDetection", "Rời khỏi vùng"},
	{"LoiterDetection", "Lảng vảng"},
	{"DropAndTakeDetection", "Vật bị bỏ lại hoặc lấy đi"},
	{"TamperDetection", "Camera bị che"},
	{"SceneChangeDetection", "Camera bị xoay hoặc che"},
	{"AudioAnomalyDetection", "Âm thanh bất thường"},
}

// What a VIGI camera does by itself when a detection that is on fires.
var vigiReactions = [][2]string{{"sound_alarm_enabled", "Phát còi khi phát hiện"}, {"light_alarm_enabled", "Nháy đèn khi phát hiện"}}

var vigiVolumes = [][2]string{{"SpeakerVolume", "Âm lượng loa"}, {"MicrophoneVolume", "Độ nhạy micro"}}

// vigiOptions uses VIGI OpenAPI, which the owner turns on in the camera's web page. Tapo cameras don't have it: tapoOptions is for them.
func (c *onvifConn) vigiOptions(ctx context.Context) ([]option, error) {
	token, err := c.vigiLogin(ctx)
	if err != nil {
		return nil, err
	}
	var list []option
	for _, f := range vigiFeatures {
		answer, err := c.vigiCall(ctx, token, "get"+f[0]+"Switch", nil)
		if errors.Is(err, errCameraUnreachable) {
			return nil, err
		}
		enabled, ok := answer.Result["enabled"].(string)
		if err != nil || !ok {
			continue
		}
		set := func(key string) func(context.Context, string) error {
			return func(ctx context.Context, v string) error {
				answer.Result[key] = map[string]string{"true": "on", "false": "off"}[v]
				_, err := c.vigiCall(ctx, token, "set"+f[0]+"Switch", answer.Result)
				return err
			}
		}
		list = append(list, toggle("vigi/"+f[0], f[1], enabled == "on", set("enabled")))
		for _, x := range vigiReactions {
			if now, ok := answer.Result[x[0]].(string); ok && enabled == "on" {
				o := toggle("vigi/"+f[0]+"/"+x[0], f[1], now == "on", set(x[0]))
				o.Group = x[1]
				list = append(list, o)
			}
		}
	}
	for _, f := range vigiVolumes {
		answer, err := c.vigiCall(ctx, token, "get"+f[0], nil)
		if errors.Is(err, errCameraUnreachable) {
			return nil, err
		}
		volume, ok := answer.Result["volume"].(float64)
		if err != nil || !ok {
			continue
		}
		list = append(list, option{ID: "vigi/" + f[0], Group: soundGroup, Label: f[1], Kind: "range", Value: strconv.Itoa(int(volume)), Max: 100, Step: 1,
			apply: func(ctx context.Context, v string) error {
				n, err := strconv.ParseFloat(v, 64)
				if err != nil {
					return errInvalidValue
				}
				_, err = c.vigiCall(ctx, token, "set"+f[0], map[string]int{"volume": int(n)})
				return err
			}})
	}
	return list, nil
}

type vigiAnswer struct {
	ErrCode      int            `json:"errCode"`
	Token        string         `json:"stok"`
	Result       map[string]any `json:"result"`
	Authenticate struct{ Realm, Nonce, URI, Method string }
}

func (c *onvifConn) vigiPost(ctx context.Context, token, method string, params any) (vigiAnswer, error) {
	var out vigiAnswer
	u, err := url.Parse(c.device)
	if err != nil {
		return out, err
	}
	body, err := json.Marshal(map[string]any{"method": method, "params": params})
	if err != nil {
		return out, err
	}
	addr := "https://" + net.JoinHostPort(u.Hostname(), vigiPort) + "/"
	if token != "" {
		addr += "stok=" + url.PathEscape(token)
	}
	_, _, data, err := c.http(ctx, http.MethodPost, addr, body, "application/json", 1<<20)
	if err != nil {
		return out, err
	}
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&out); err != nil {
		return out, cameraFault{Reason: method + ": không đọc được câu trả lời"}
	}
	return out, nil
}

var vigiPort = "20443" // a variable for the tests

func (c *onvifConn) vigiCall(ctx context.Context, token, method string, params any) (vigiAnswer, error) {
	out, err := c.vigiPost(ctx, token, method, params)
	if err == nil && out.ErrCode != 0 {
		err = cameraFault{Reason: fmt.Sprintf("%s: mã lỗi %d", method, out.ErrCode)}
	}
	return out, err
}

func (c *onvifConn) vigiLogin(ctx context.Context) (string, error) {
	ask, err := c.vigiPost(ctx, "", "doAuth", nil)
	if err != nil {
		return "", err
	}
	sum := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return hex.EncodeToString(h[:])
	}
	a := ask.Authenticate
	// The API has one account, "admin", whatever name ONVIF uses.
	response := sum(sum("admin:"+a.Realm+":"+c.cam.Password) + ":" + a.Nonce + ":" + sum(a.Method+":"+a.URI))
	out, err := c.vigiPost(ctx, "", "doAuth", map[string]string{"nonce": a.Nonce, "response": response})
	if err != nil {
		return "", err
	}
	if out.ErrCode != 0 || out.Token == "" {
		return "", errCameraAuth
	}
	return out.Token, nil
}
