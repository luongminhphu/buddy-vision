package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// brand tells a person how to get a maker's camera ready. It lives here, not in the app, so
// that a guide can change without an App Store update.
type brand struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Account string         `json:"account"` // which account to type
	Steps   []string       `json:"steps"`
	Extras  string         `json:"extras"` // what Advanced adds beyond ONVIF
	match   *regexp.Regexp // nil for any other maker
}

var brands = []brand{
	{ID: "hikvision", Name: "Hikvision, HiLook, HiWatch", match: regexp.MustCompile(`(?i)hik|hilook|hiwatch|^ds-`),
		Account: "Tài khoản quản trị của camera, đồng thời là người dùng ONVIF",
		Steps: []string{
			"Mở trang web của camera, vào Configuration > Network > Advanced Settings > Integration Protocol.",
			"Bật ONVIF, rồi thêm một người dùng ONVIF quyền Administrator.",
			"Đặt tên và mật khẩu trùng với tài khoản quản trị để mở thêm tính năng AI.",
		}, Extras: "Vượt hàng rào ảo, xâm nhập vùng, khuôn mặt (ISAPI)"},
	{ID: "annke", Name: "Annke", match: regexp.MustCompile(`(?i)annke`),
		Account: "Tài khoản quản trị của camera, đồng thời là người dùng ONVIF",
		Steps: []string{
			"Mở trang web của camera, vào Configuration > Network > Advanced Settings > Integration Protocol.",
			"Bật ONVIF, rồi thêm một người dùng ONVIF quyền Administrator.",
			"Đặt tên và mật khẩu trùng với tài khoản quản trị để mở thêm tính năng AI.",
		}, Extras: "Vượt hàng rào ảo, xâm nhập vùng (ISAPI, tuỳ mẫu)"},
	{ID: "dahua", Name: "Dahua, Amcrest, Lorex", match: regexp.MustCompile(`(?i)dahua|amcrest|lorex|^(dh-)?ipc-h`),
		Account: "Tài khoản quản trị của camera",
		Steps: []string{
			"Phần lớn mẫu đã bật sẵn ONVIF.",
			"Nếu không kết nối được, mở trang web của camera, tìm mục Access Platform hoặc Integration Protocol và bật ONVIF.",
		}, Extras: "Nhận diện người và xe, hàng rào ảo, xâm nhập vùng (HTTP API)"},
	{ID: "tapo", Name: "TP-Link Tapo", match: regexp.MustCompile(`(?i)tapo|tp-?ipc|^c[1-9]\d{2}\b|^tc\d{2}\b`),
		Account: "Tài khoản camera, không phải tài khoản TP-Link",
		Steps: []string{
			"Mở app Tapo, chọn camera, vào Cài đặt > Cài đặt nâng cao > Tài khoản camera.",
			"Tạo tên và mật khẩu, rồi nhập đúng tài khoản đó vào Buddy Vision.",
		}, Extras: "Sự kiện người, thú cưng, xe từ camera"},
	{ID: "vigi", Name: "TP-Link VIGI", match: regexp.MustCompile(`(?i)vigi|tp-?link`),
		Account: "Tài khoản admin của camera",
		Steps: []string{
			"Mở trang web của camera, vào Settings > Network Settings và bật ONVIF nếu đang tắt.",
			"Bật thêm OpenAPI ở cùng mục để chỉnh được tính năng AI trong phần Advanced.",
		}, Extras: "Nhận diện người và xe, hàng rào ảo, xâm nhập vùng (OpenAPI)"},
	{ID: "other", Name: "Hãng khác",
		Account: "Tài khoản của camera dành cho ứng dụng khác (thường gọi là ONVIF)",
		Steps: []string{
			"Tìm mục ONVIF trong app hoặc trang web của camera và bật lên.",
			"Nếu camera có người dùng ONVIF riêng, hãy tạo một người dùng quyền quản trị.",
		}, Extras: "Mọi tuỳ chọn mà camera khai báo qua ONVIF"},
}

func brandOf(names ...string) string {
	for _, b := range brands {
		for _, n := range names {
			if b.match != nil && n != "" && b.match.MatchString(n) {
				return b.ID
			}
		}
	}
	return "other"
}

// Where makers put ONVIF: 80 for most, 2020 Tapo, 8000 Reolink, 8899 many white-label ones.
var onvifPorts = []string{"80", "2020", "8000", "8080", "8899"}

// findService looks for an ONVIF service on the usual ports of a host. It sends no password.
func findService(ctx context.Context, host string) (string, bool) {
	found := make([]string, len(onvifPorts))
	var wg sync.WaitGroup
	for i, port := range onvifPorts {
		wg.Go(func() {
			addr := net.JoinHostPort(host, port)
			conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", addr)
			if err != nil {
				return
			}
			conn.Close()
			service := (&url.URL{Scheme: "http", Host: addr, Path: "/onvif/device_service"}).String()
			if port == "80" {
				service = "http://" + strings.TrimSuffix(addr, ":80") + "/onvif/device_service"
			}
			probe := &onvifConn{device: service}
			ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			// Any SOAP answer will do, a refusal included.
			_, err = probe.soap(ctx, service, nsDevice, "GetSystemDateAndTime", "", false)
			if err == nil || errors.Is(err, errCameraAuth) || errors.As(err, new(cameraFault)) {
				found[i] = service
			}
		})
	}
	wg.Wait()
	for _, service := range found {
		if service != "" {
			return service, true
		}
	}
	return "", false
}

// scanNetwork asks every address of a home network. It finds cameras whose discovery is off,
// and works where multicast does not, such as inside Kubernetes.
func scanNetwork(ctx context.Context, network netip.Prefix) []discovered {
	var mu sync.Mutex
	var wg sync.WaitGroup
	list := []discovered{}
	slots := make(chan struct{}, 64)
	for ip := network.Masked().Addr(); network.Contains(ip); ip = ip.Next() {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if service, ok := findService(ctx, ip.String()); ok {
				mu.Lock()
				list = append(list, discovered{URL: service})
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return list
}

// parseNetwork accepts only private networks of up to 1024 addresses.
func parseNetwork(s string) (netip.Prefix, bool) {
	p, err := netip.ParsePrefix(s)
	return p, err == nil && p.Addr().Is4() && p.Addr().IsPrivate() && p.Bits() >= 22
}
