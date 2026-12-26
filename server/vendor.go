package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
)

// Makers' own APIs, for the AI features ONVIF has no switch for. Each driver reads what the
// camera has and leaves out what it does not answer.

const aiGroup = "AI trên camera"

var vendors = []struct {
	match   *regexp.Regexp // on the manufacturer the camera reports
	name    string
	options func(*onvifConn, context.Context) ([]option, error)
}{
	// Annke, HiLook, HiWatch and others are Hikvision hardware with the same API.
	{regexp.MustCompile(`(?i)hik|annke|hilook|hiwatch`), "Hikvision", (*onvifConn).hikvisionOptions},
	{regexp.MustCompile(`(?i)dahua|amcrest|lorex`), "Dahua", (*onvifConn).dahuaOptions},
	{regexp.MustCompile(`(?i)tp-?link|vigi`), "VIGI OpenAPI", (*onvifConn).vigiOptions},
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
			return nil, errUnsupported // ONVIF answers, so only the maker's API is off
		}
		return list, err
	}
	return nil, errUnsupported
}

func toggle(id, label string, on bool, apply func(ctx context.Context, value string) error) option {
	return option{ID: id, Group: aiGroup, Label: label, Kind: "toggle", Value: fmt.Sprint(on), apply: apply}
}

var rtspWebPort = "80" // a variable for the tests

// vendorHTTP calls an API on the camera's own web port.
func (c *onvifConn) vendorHTTP(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	u, err := url.Parse(c.device)
	if err != nil {
		return 0, nil, err
	}
	base := u.Scheme + "://" + u.Host
	if c.rtsp { // known by its stream address alone
		if u, err = url.Parse(c.cam.URL); err != nil {
			return 0, nil, err
		}
		base = "http://" + net.JoinHostPort(u.Hostname(), rtspWebPort)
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
		status, data, err := c.vendorHTTP(ctx, http.MethodGet, f[0], nil)
		if err != nil {
			return nil, err
		}
		var doc node
		if status != http.StatusOK || xml.Unmarshal(data, &doc) != nil || doc.get("enabled") == nil {
			continue
		}
		list = append(list, toggle("hikvision"+f[0], f[1], doc.text("enabled") == "true", func(ctx context.Context, v string) error {
			// The whole document goes back, so drawn regions and schedules are kept.
			doc.get("enabled").Text = v
			var b strings.Builder
			b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
			doc.write(&b, "")
			status, data, err := c.vendorHTTP(ctx, http.MethodPut, f[0], []byte(b.String()))
			if err != nil {
				return err
			}
			if status != http.StatusOK {
				var answer node
				xml.Unmarshal(data, &answer)
				return cameraFault{firstNonEmpty(answer.text("subStatusCode"), answer.text("statusString"), fmt.Sprintf("HTTP %d", status))}
			}
			return nil
		}))
	}
	return list, nil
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
)

func (c *onvifConn) dahuaOptions(ctx context.Context) ([]option, error) {
	config := map[string]string{}
	var order []string
	for _, table := range []string{"MotionDetect", "SmartMotionDetect", "VideoAnalyseRule"} {
		status, data, err := c.vendorHTTP(ctx, http.MethodGet, "/cgi-bin/configManager.cgi?action=getConfig&name="+table, nil)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			continue
		}
		for _, m := range dahuaLine.FindAllStringSubmatch(string(data), -1) {
			config[m[1]] = m[2]
			order = append(order, m[1])
		}
	}
	var list []option
	add := func(key, label string) {
		value := config[key]
		if value != "true" && value != "false" {
			return
		}
		list = append(list, toggle("dahua/"+key, label, value == "true", func(ctx context.Context, v string) error {
			status, data, err := c.vendorHTTP(ctx, http.MethodGet, "/cgi-bin/configManager.cgi?action=setConfig&"+key+"="+v, nil)
			if err != nil {
				return err
			}
			// A refused write can still be a 200, with "Error" as its body.
			if status != http.StatusOK || strings.HasPrefix(strings.ToLower(strings.TrimSpace(string(data))), "error") {
				return cameraFault{fmt.Sprintf("HTTP %d %s", status, strings.TrimSpace(string(data[:min(len(data), 100)])))}
			}
			return nil
		}))
	}
	for _, f := range dahuaFixed {
		add(f[0], f[1])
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
	return list, nil
}

var vigiFeatures = [][2]string{
	{"MotionDetection", "Phát hiện chuyển động"},
	{"PeopleDetection", "Nhận diện người"},
	{"VehicleDetection", "Nhận diện xe"},
	{"CrosslineDetection", "Vượt hàng rào ảo"},
	{"InvasionDetection", "Xâm nhập vùng"},
}

// vigiOptions uses VIGI OpenAPI, which the owner turns on in the camera's web page. Tapo has no
// public API; its AI detections still arrive as ONVIF events.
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
		list = append(list, toggle("vigi/"+f[0], f[1], enabled == "on", func(ctx context.Context, v string) error {
			answer.Result["enabled"] = map[string]string{"true": "on", "false": "off"}[v]
			_, err := c.vigiCall(ctx, token, "set"+f[0]+"Switch", answer.Result)
			return err
		}))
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
		return out, cameraFault{method + ": không đọc được câu trả lời"}
	}
	return out, nil
}

var vigiPort = "20443" // a variable for the tests

func (c *onvifConn) vigiCall(ctx context.Context, token, method string, params any) (vigiAnswer, error) {
	out, err := c.vigiPost(ctx, token, method, params)
	if err == nil && out.ErrCode != 0 {
		err = cameraFault{fmt.Sprintf("%s: mã lỗi %d", method, out.ErrCode)}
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
