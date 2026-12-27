package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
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
			"Tạo tên và mật khẩu, mỗi thứ từ 6 đến 32 ký tự và khác mật khẩu TP-Link. Đặt giống nhau trên mọi camera Tapo để thêm tất cả một lần.",
			"Nhập đúng tài khoản đó vào Buddy Vision.",
			"Nếu vẫn không kết nối được, tìm mục Third-Party Compatibility trong app Tapo và bật lên. Mục này nằm ở thẻ Tôi hoặc Tapo Lab, tuỳ phiên bản app.",
			"Camera và chuông cửa chạy pin thường không thêm được, vì hãng không mở ONVIF cho loại này.",
			"Nếu hình bị ngắt khi vừa ghi thẻ nhớ vừa dùng Tapo Care, hãy tắt một trong hai: hãng không cho chạy cả ba cùng lúc.",
		}, Extras: "Sự kiện người, thú cưng, xe từ camera"},
	{ID: "vigi", Name: "TP-Link VIGI", match: regexp.MustCompile(`(?i)vigi|tp-?link`),
		Account: "Tài khoản admin của camera",
		Steps: []string{
			"Mở trang web của camera, vào Settings > Network Settings và bật ONVIF nếu đang tắt.",
			"Bật thêm OpenAPI ở cùng mục để chỉnh được tính năng AI trong phần Advanced.",
		}, Extras: "Nhận diện người và xe, hàng rào ảo, xâm nhập vùng (OpenAPI)"},
	{ID: "ezviz", Name: "Ezviz", match: regexp.MustCompile(`(?i)ezviz|^cs-`),
		Account: "Tên admin, mật khẩu là mã xác thực 6 chữ in hoa trên nhãn camera",
		Steps: []string{
			"Trong app Ezviz, vào Cài đặt > LAN Live View, quét rồi chọn camera và nhập mã trên nhãn.",
			"Bấm biểu tượng bánh răng, mở Local Server Settings và bật RTSP. Mẫu có ONVIF thì bật thêm ONVIF.",
			"Nhập địa chỉ IP của camera vào Buddy Vision. Máy chủ tự tìm đường hình.",
			"Camera dùng pin và một số chuông cửa bị hãng khoá RTSP nên không thêm được.",
		}, Extras: "Mẫu có ONVIF báo được sự kiện. Mẫu chỉ có RTSP thì xem hình và hỏi Trợ lý nhà được, không báo sự kiện"},
	{ID: "imou", Name: "Imou", match: regexp.MustCompile(`(?i)imou|^ipc-[a-z]\d`),
		Account: "Tên admin, mật khẩu là mã an toàn (Safety Code) trên nhãn camera, phân biệt chữ hoa và chữ thường",
		Steps: []string{
			"Nếu đã đổi mật khẩu thiết bị trong app Imou Life, hãy dùng mật khẩu mới.",
			"Nếu app có mục ONVIF trong cài đặt camera, hãy bật lên.",
			"Bấm tìm camera, hoặc nhập địa chỉ IP của camera.",
		}, Extras: "Sự kiện và quay quét qua ONVIF, tuỳ mẫu"},
	{ID: "yoosee", Name: "Yoosee", match: regexp.MustCompile(`(?i)yoosee|gwell`),
		Account: "Tên admin, mật khẩu là mật khẩu RTSP bạn đặt trong app Yoosee",
		Steps: []string{
			"Trong app Yoosee, mở cài đặt camera, tìm mục RTSP hoặc kết nối đầu ghi (NVR), bật lên và đặt mật khẩu.",
			"Nhập địa chỉ IP của camera vào Buddy Vision. Máy chủ tự tìm đường hình.",
		}, Extras: "Quay quét và sự kiện nếu mẫu đó có ONVIF"},
	{ID: "xiaomi", Name: "Xiaomi, IMILAB", match: regexp.MustCompile(`(?i)xiaomi|imilab|mijia|chuangmi`),
		Account: "Để trống. Tài khoản Xiaomi chỉ nhập ở go2rtc",
		Steps: []string{
			"Camera Xiaomi không có ONVIF và RTSP, nên cần go2rtc, một phần mềm mã nguồn mở, làm cầu nối.",
			"Chạy máy chủ kèm go2rtc theo mục Xiaomi trong README, rồi mở trang go2rtc, chọn Add > Xiaomi và đăng nhập.",
			"Thêm camera ở đó, rồi nhập vào Buddy Vision địa chỉ rtsp://127.0.0.1:8554/tên-camera.",
			"Mỗi lần kết nối, go2rtc cần Internet để lấy khoá từ Xiaomi. Hình vẫn chạy trong mạng nhà.",
		}, Extras: "Xem hình và hỏi Trợ lý nhà. Không báo sự kiện, không quay quét"},
	{ID: "other", Name: "Hãng khác",
		Account: "Tài khoản của camera dành cho ứng dụng khác (thường gọi là ONVIF)",
		Steps: []string{
			"Tìm mục ONVIF trong app hoặc trang web của camera và bật lên.",
			"Nếu camera có người dùng ONVIF riêng, hãy tạo một người dùng quyền quản trị.",
			"Camera chỉ có RTSP cũng thêm được: nhập địa chỉ IP, hoặc cả địa chỉ rtsp://.",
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

// Where makers put ONVIF: 80 for most, 2020 Tapo, 8000 Reolink, 8899 many white-label ones, 5000 Yoosee.
var onvifPorts = []string{"80", "2020", "8000", "8080", "8899", "5000"}

// findService looks for an ONVIF service on the usual ports of a host, then for plain video. It sends no password.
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
	if speaksRTSP(ctx, host) {
		return "rtsp://" + net.JoinHostPort(host, "554"), true
	}
	return "", false
}

// scanNetwork asks every address of a home network. It finds cameras whose discovery is off,
// and works where multicast does not, such as inside Kubernetes.
func scanNetwork(ctx context.Context, network netip.Prefix) []discovered {
	var mu sync.Mutex
	var wg sync.WaitGroup
	list := []discovered{}
	slots := make(chan struct{}, 128) // 512 addresses in about 8 seconds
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

// networksToScan are the server's own networks at their real size, and the one the person is on when that is another.
func networksToScan(client string, home []string) []netip.Prefix {
	var list []netip.Prefix
	for _, s := range home {
		if p, ok := parseNetwork(s); ok && !slices.Contains(list, p.Masked()) {
			list = append(list, p.Masked())
		}
	}
	// Its size is unknown from here, and an address from the internet is no network to scan.
	if p, ok := parseNetwork(client + "/24"); ok && !slices.ContainsFunc(list, func(own netip.Prefix) bool { return own.Overlaps(p) }) {
		list = append(list, p.Masked())
	}
	return list
}

// homeNetworks are the private networks the server itself is on. Docker's own are too large to count.
func homeNetworks() (networks []string) {
	list, _ := net.InterfaceAddrs()
	for _, addr := range list {
		if _, ok := parseNetwork(addr.String()); ok {
			networks = append(networks, addr.String())
		}
	}
	return networks
}
