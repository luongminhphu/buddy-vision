package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luongminhphu/buddy-vision/server/onvif"
	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// A wrong or interrupted firmware update can break a camera for good. So nothing here starts by itself: an admin
// confirms one camera and one version, one camera is updated at a time, and nothing else talks to it meanwhile.
// The camera asks its maker for its own new version where it can, because the maker then picks the file. That happens once
// a day, and admins hear of a new version. Makers' download
// pages are only linked: Hikvision wants a person to accept its licence first, and TP-Link's terms forbid scripts.

const maxFirmwareSize = 128 << 20

// Variables for the tests.
var (
	firmwarePause = 5 * time.Second  // between two looks at a camera that is busy with it
	firmwareWait  = 15 * time.Minute // for a camera to come back
	firmwareWork  = 20 * time.Minute // for a download or an installation inside the camera
)

// No connection is reused, so that a stale one can't cut a file off.
var firmwareHTTP = func() *http.Client {
	t := cameraHTTP.Transport.(*http.Transport).Clone()
	t.DisableKeepAlives = true
	return &http.Client{Transport: t, CheckRedirect: cameraHTTP.CheckRedirect}
}()

// firmware is what a camera runs and the ways it can be updated.
type firmware struct {
	deviceInfo
	brand   string
	refused bool   // the maker's API turned this account down
	asked   bool   // the maker answered whether there is a newer version
	why     string // the camera's own words when it could not ask
	byHand  bool   // the camera has no such question: only a person can fetch the file
	latest  string // "" when there is none
	changes string
	file    string // where the maker keeps latest, as the camera was told
	sum     string
	online  func(ctx context.Context, report func(state string, percent int)) error // the camera fetches latest itself
	upload  func(ctx context.Context, data []byte, report func(state string, percent int)) error
}

func (c *onvifConn) firmware(ctx context.Context) (firmware, error) {
	if c.rtsp {
		return firmware{}, errUnsupported
	}
	info, err := c.info(ctx)
	if err != nil {
		return firmware{}, err
	}
	f := firmware{deviceInfo: info, brand: brandOf(info.Manufacturer, info.Model)}
	_, f.refused = vendorRefused.Load(c.cam)
	if !f.refused {
		switch {
		case vendors[0].match.MatchString(info.Manufacturer):
			err = c.isapiFirmware(ctx, &f)
		case vendors[1].match.MatchString(info.Manufacturer):
			err = c.dahuaFirmware(ctx, &f)
		case vendors[2].match.MatchString(info.Manufacturer):
			err = c.vigiFirmware(ctx, &f)
		}
		if errors.Is(err, errCameraAuth) {
			f.refused = true
			vendorRefused.Store(c.cam, struct{}{})
		}
	}
	if f.upload == nil {
		c.onvifFirmware(ctx, &f)
	}
	if f.online == nil && f.upload != nil && f.file != "" {
		f.online = func(ctx context.Context, report func(string, int)) error {
			report("downloading", 0)
			data, err := fetchFirmware(ctx, f.file, f.sum)
			if err != nil {
				return err
			}
			return f.upload(ctx, data, report)
		}
	}
	return f, nil
}

func (c *onvifConn) onvifFirmware(ctx context.Context, f *firmware) {
	r, err := c.call(ctx, c.device, nsDevice, "GetServiceCapabilities", "")
	if err != nil {
		return
	}
	system := r.Get("Capabilities", "System")
	if system.Attr("HttpFirmwareUpgrade") == "true" {
		f.upload = c.onvifUpload
	}
	if system.Attr("AvailableFirmwareListing") != "true" || system.Attr("CloudFirmwareUpgrade") != "true" {
		return
	}
	if r, err = c.call(ctx, c.device, nsDevice, "GetAvailableFirmwares", ""); err != nil {
		return
	}
	list := slices.DeleteFunc(r.All("FirmwareInfo"), func(n *node) bool { return n.Attr("Beta") == "true" })
	if i := slices.IndexFunc(list, func(n *node) bool { return n.Attr("IsLatest") == "true" }); i >= 0 {
		list = list[i : i+1]
	}
	switch {
	case len(list) == 0 || len(list) == 1 && list[0].Text("FirmwareVersion") == f.Firmware:
		f.asked = true
	case len(list) == 1: // with several and none marked as the latest, the choice would be a guess
		f.asked, f.latest, f.changes = true, list[0].Text("FirmwareVersion"), list[0].Text("FirmwareDescription")
		f.online = func(ctx context.Context, report func(string, int)) error {
			report("installing", 0)
			_, err := c.call(ctx, c.device, nsDevice, "UpgradeFirmware", `<Version>`+esc(f.latest)+`</Version>`)
			return err
		}
	}
}

// dahuaFirmware has the camera ask Dahua's cloud, as its own web page does.
// shortcut: only the check is used; let the camera install by itself once the format of CloudUpgrader/execute is confirmed.
func (c *onvifConn) dahuaFirmware(ctx context.Context, f *firmware) error {
	base, err := c.vendorBase()
	if err != nil {
		return err
	}
	var answer struct {
		Info      struct{ State, OldVersion, NewVersion, Attention, PackageURL, CheckSum string }
		ErrorCode int
		ErrorMsg  string
	}
	for _, body := range []string{`{"way":0}`, `{"way":0,"proxy":{"IP":"","Port":0}}`} { // the document doesn't say whether proxy may be left out
		status, _, data, err := c.http(ctx, http.MethodGet, base+"/cgi-bin/api/CloudUpgrader/check", []byte(body), "application/json", 1<<20)
		if err != nil {
			return err
		}
		if status == http.StatusUnauthorized {
			return errCameraAuth
		}
		if status == http.StatusNotImplemented || status == http.StatusNotFound {
			f.byHand = true
			return nil
		}
		if err = json.Unmarshal(data, &answer); err == nil && status == http.StatusOK {
			f.why = ""
			break
		}
		f.why = fmt.Sprintf("HTTP %d", status)
		if answer.ErrorCode != 0 {
			f.why += fmt.Sprintf(", %d %.80s", answer.ErrorCode, answer.ErrorMsg)
		}
	}
	if f.why != "" {
		slog.Info("no firmware check on this Dahua camera", "camera", c.cam.ID, "answer", f.why)
		return c.dahuaRecord(ctx, f)
	}
	now := answer.Info
	running, _, _ := strings.Cut(f.Firmware, ",") // the build date follows
	switch {
	case now.State == "None" || now.NewVersion != "" && (now.NewVersion == now.OldVersion || now.NewVersion == running):
		f.asked = true
	case now.State != "" && now.NewVersion != "":
		f.asked, f.latest, f.changes = true, now.NewVersion, now.Attention
		if u, err := url.Parse(now.PackageURL); err == nil && makerHost(u) {
			f.file, f.sum = now.PackageURL, now.CheckSum
		} else if err == nil {
			slog.Info("firmware is not on a known address of the maker", "camera", c.cam.ID, "scheme", u.Scheme, "host", u.Host)
		}
	default:
		f.why = fmt.Sprintf("State %.40q, NewVersion %.40q", now.State, now.NewVersion)
		return c.dahuaRecord(ctx, f)
	}
	return nil
}

// dahuaRecord reads what the camera wrote down when it last asked by itself. It may be old, so it only counts when it is
// newer than what runs.
func (c *onvifConn) dahuaRecord(ctx context.Context, f *firmware) error {
	status, data, err := c.vendorHTTP(ctx, http.MethodGet, "/cgi-bin/configManager.cgi?action=getConfig&name=_DHCloudUpgrade_", nil)
	if err != nil || status != http.StatusOK {
		return err
	}
	for _, m := range dahuaLine.FindAllStringSubmatch(string(data), -1) {
		if strings.HasSuffix(m[1], ".LastVersion") && newerFirmware(m[2], f.Firmware) {
			f.latest = m[2]
		}
	}
	return nil
}

var versionNumber = regexp.MustCompile(`^\D*(\d+)\.(\d+)\.(\d+)\.(\d+)`)

// newerFirmware compares the four numbers of Dahua versions such as 2.820.0000000.65.R, Build Date 2025-01-21.
func newerFirmware(a, b string) bool {
	x, y := versionNumber.FindStringSubmatch(a), versionNumber.FindStringSubmatch(b)
	if x == nil || y == nil {
		return false
	}
	return slices.CompareFunc(x[1:], y[1:], func(p, q string) int {
		m, _ := strconv.Atoi(p)
		n, _ := strconv.Atoi(q)
		return m - n
	}) > 0
}

var makerDomains = []string{"dahuasecurity.com", "dahuatech.com"}

// makerHost keeps a camera from sending this server anywhere but to its maker.
func makerHost(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && slices.ContainsFunc(makerDomains, func(d string) bool {
		return u.Hostname() == d || strings.HasSuffix(u.Hostname(), "."+d)
	})
}

// Unlike cameras, makers have certificates that can be checked.
var makerHTTP = &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
	if len(via) > 5 || !makerHost(r.URL) {
		return errors.New("redirected away from the maker")
	}
	return nil
}}

func fetchFirmware(ctx context.Context, addr, sum string) ([]byte, error) {
	failed := errors.New("Chưa tải được file từ hãng. Camera chưa bị thay đổi.")
	ctx, cancel := context.WithTimeout(ctx, firmwareWork)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil, failed
	}
	resp, err := makerHTTP.Do(req)
	if err != nil {
		slog.Warn("firmware not downloaded", "err", err)
		return nil, failed
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFirmwareSize+1))
	if err != nil || resp.StatusCode != http.StatusOK {
		slog.Warn("firmware not downloaded", "status", resp.StatusCode, "err", err)
		return nil, failed
	}
	// Dahua doesn't say how it makes the sum, so only one of a known length is compared.
	whole := map[int]string{32: fmt.Sprintf("%x", md5.Sum(data)), 64: fmt.Sprintf("%x", sha256.Sum256(data))}[len(sum)]
	if whole != "" && !strings.EqualFold(whole, sum) {
		return nil, errors.New("File tải từ hãng không khớp mã kiểm tra. Camera chưa bị thay đổi.")
	}
	_, data, err = firmwareFile(path.Base(req.URL.Path), data)
	var said apiError
	if errors.As(err, &said) {
		return nil, errors.New(said.message)
	}
	return data, err
}

func (c *onvifConn) onvifUpload(ctx context.Context, data []byte, report func(string, int)) error {
	r, err := c.call(ctx, c.device, nsDevice, "StartFirmwareUpgrade", "")
	if err != nil {
		return err
	}
	addr := c.sameHost(r.Text("UploadUri"))
	if addr == "" {
		return errUnsupported
	}
	if !sleep(ctx, min(xsDuration(r.Text("UploadDelay")), time.Minute)) {
		return ctx.Err()
	}
	status, _, err := c.sendFile(ctx, http.MethodPost, addr, nil, data, report)
	switch {
	case err != nil:
		return err
	case status == http.StatusUnsupportedMediaType:
		return firmwareFault("packageTypeMismatch")
	case status/100 != 2:
		return cameraFault{Reason: fmt.Sprintf("HTTP %d", status)}
	}
	return nil
}

var durationPart = regexp.MustCompile(`(\d+(?:\.\d+)?)([HMS])`)

// xsDuration reads the hours, minutes and seconds of an XML duration such as PT1M30S.
func xsDuration(s string) (d time.Duration) {
	_, clock, _ := strings.Cut(s, "T")
	for _, m := range durationPart.FindAllStringSubmatch(clock, -1) {
		n, _ := strconv.ParseFloat(m[1], 64)
		d += time.Duration(n * float64(map[string]time.Duration{"H": time.Hour, "M": time.Minute, "S": time.Second}[m[2]]))
	}
	return d
}

func (c *onvifConn) vigiFirmware(ctx context.Context, f *firmware) error {
	token, err := c.vigiLogin(ctx)
	if err != nil {
		return err
	}
	answer, err := c.vigiCall(ctx, token, "getDeviceInfo", nil)
	if err != nil {
		return err
	}
	f.brand = "vigi" // Tapo has no such API
	if hardware, _ := answer.Result["hwVer"].(string); hardware != "" {
		f.Hardware = hardware
	}
	return nil
}

func (c *onvifConn) isapiFirmware(ctx context.Context, f *firmware) error {
	status, err := c.isapi(ctx, http.MethodGet, "/ISAPI/System/upgradeStatus")
	if err != nil {
		return err
	}
	if status.Get("upgrading") != nil {
		f.upload = c.isapiUpload
	}
	server, err := c.isapi(ctx, http.MethodGet, "/ISAPI/System/onlineUpgrade/server")
	if err != nil || server.Text("connectStatus") != "true" {
		return err
	}
	version, err := c.isapi(ctx, http.MethodGet, "/ISAPI/System/onlineUpgrade/version?check=true")
	if version == nil && err == nil {
		version, err = c.isapi(ctx, http.MethodGet, "/ISAPI/System/onlineUpgrade/version")
	}
	if err != nil {
		return err
	}
	switch version.Text("newVersionAvailable") {
	case "false":
		f.asked = true
	case "true":
		if f.latest = version.Text("newVersion"); f.latest != "" {
			f.asked, f.changes, f.online = true, version.Text("changeLog"), c.isapiOnline
		}
	}
	return nil
}

func (c *onvifConn) isapiOnline(ctx context.Context, report func(string, int)) error {
	order := func(path string) error {
		status, data, err := c.vendorHTTP(ctx, http.MethodPut, "/ISAPI/System/onlineUpgrade/"+path+"?format=json", nil)
		if err != nil || status == http.StatusOK {
			return err
		}
		var answer struct{ SubStatusCode, StatusString string }
		json.Unmarshal(data, &answer)
		return firmwareFault(firstNonEmpty(answer.SubStatusCode, answer.StatusString, fmt.Sprintf("HTTP %d", status)))
	}
	report("downloading", 0)
	if err := order("downloadPackage"); err != nil {
		return err
	}
	for end, idle := time.Now().Add(firmwareWork), 0; ; {
		if !sleep(ctx, firmwarePause) {
			return ctx.Err()
		}
		var answer struct {
			DownloadPackageStatus struct {
				Status   string
				Progress int
			}
		}
		_, data, err := c.vendorHTTP(ctx, http.MethodGet, "/ISAPI/System/onlineUpgrade/downloadPackage/status?format=json", nil)
		if err == nil {
			err = json.Unmarshal(data, &answer)
		}
		now := answer.DownloadPackageStatus
		if now.Status == "finish" {
			break
		}
		if now.Status == "incorrectPackage" || now.Status == "hdOperationFailed" {
			return firmwareFault(now.Status)
		}
		if err != nil || now.Status != "downloading" {
			idle++
		} else {
			idle = 0
			report("downloading", now.Progress)
		}
		if idle >= 6 || time.Now().After(end) {
			return errors.New("Camera chưa tải được firmware từ hãng. Phiên bản đang chạy vẫn giữ nguyên.")
		}
	}
	report("installing", 0)
	if err := order("upgradeWithoutDownload"); err != nil {
		return err
	}
	for end := time.Now().Add(firmwareWork); time.Now().Before(end); {
		if !sleep(ctx, firmwarePause) {
			return ctx.Err()
		}
		now, err := c.isapi(ctx, http.MethodGet, "/ISAPI/System/onlineUpgrade/status")
		if err != nil {
			return nil // it restarts; the version it comes back with decides
		}
		switch state := now.Text("status"); state {
		case "upgrading":
			percent, _ := strconv.Atoi(now.Text("percent"))
			report("installing", percent)
		case "languageMismatch", "writeFlashError", "packageTypeMismatch", "packageVersionMismatch", "netUnreachable", "unknownError":
			return firmwareFault(state)
		default:
			return nil
		}
	}
	return nil
}

func (c *onvifConn) isapiUpload(ctx context.Context, data []byte, report func(string, int)) error {
	base, err := c.vendorBase()
	if err != nil {
		return err
	}
	// Asked without a password first, so that the file goes out once and not again after a refusal.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/ISAPI/System/upgradeStatus", nil)
	if err != nil {
		return err
	}
	resp, err := cameraHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", errCameraUnreachable, err)
	}
	resp.Body.Close()
	status, body, err := c.sendFile(ctx, http.MethodPut, base+"/ISAPI/System/updateFirmware", resp.Header.Values("WWW-Authenticate"), data, report)
	if err != nil {
		return err
	}
	if status == http.StatusUnauthorized {
		return errCameraAuth
	}
	var answer node
	xml.Unmarshal(body, &answer)
	code := answer.Text("statusCode")
	if status != http.StatusOK || code != "" && code != "0" && code != "1" && code != "7" {
		return firmwareFault(firstNonEmpty(answer.Text("subStatusCode"), answer.Text("statusString"), fmt.Sprintf("HTTP %d", status)))
	}
	if code != "7" {
		return nil // it restarts by itself
	}
	// 7: written, and waiting for a restart. Never restart a camera that may still be writing.
	for end := time.Now().Add(firmwareWork); time.Now().Before(end); {
		now, err := c.isapi(ctx, http.MethodGet, "/ISAPI/System/upgradeStatus")
		if err != nil {
			return nil
		}
		if now.Text("upgrading") == "false" {
			c.vendorHTTP(ctx, http.MethodPut, "/ISAPI/System/reboot", nil)
			return nil
		}
		if !sleep(ctx, firmwarePause) {
			return ctx.Err()
		}
	}
	return nil
}

var firmwareFaults = map[string]string{
	"packageTypeMismatch":    "File không dành cho dòng camera này. Camera đã từ chối.",
	"badDevType":             "File không dành cho dòng camera này. Camera đã từ chối.",
	"incorrectPackage":       "File firmware bị hỏng hoặc không đúng loại. Camera đã từ chối.",
	"badLanguage":            "File dành cho camera bán ở vùng khác. Camera đã từ chối.",
	"languageMismatch":       "File dành cho camera bán ở vùng khác. Camera đã từ chối.",
	"packageVersionMismatch": "Camera không nhận phiên bản này.",
	"upgrading":              "Camera đang tự nâng cấp. Đừng tắt nguồn.",
	"badFlash":               "Camera không ghi được firmware. Đừng tắt nguồn, hãy hỏi hãng trước khi thử lại.",
	"writeFlashError":        "Camera không ghi được firmware. Đừng tắt nguồn, hãy hỏi hãng trước khi thử lại.",
	"hdOperationFailed":      "Camera không lưu được file tải về.",
	"netUnreachable":         "Camera chưa tải được firmware từ hãng. Phiên bản đang chạy vẫn giữ nguyên.",
}

func firmwareFault(code string) error {
	if text := firmwareFaults[code]; text != "" {
		return errors.New(text)
	}
	return cameraFault{Reason: code}
}

// sendFile sends a whole file. When the answer is lost after the last byte, status is 200: a camera may restart
// without answering, and the version it comes back with tells what happened.
func (c *onvifConn) sendFile(ctx context.Context, method, addr string, challenges []string, data []byte, report func(string, int)) (int, []byte, error) {
	for attempt := 0; ; attempt++ {
		body := &countedReader{data: data, report: report}
		req, err := http.NewRequestWithContext(ctx, method, addr, body)
		if err != nil {
			return 0, nil, err
		}
		req.ContentLength = int64(len(data))
		req.Header.Set("Content-Type", "application/octet-stream")
		if authorization := onvif.Authorization(challenges, method, req.URL.RequestURI(), c.cam.Username, c.cam.Password); authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		resp, err := firmwareHTTP.Do(req)
		if err != nil {
			if ctx.Err() == nil && body.done() {
				return http.StatusOK, nil, nil
			}
			return 0, nil, errors.New("Đường truyền tới camera bị đứt khi đang gửi file. Camera chưa nhận đủ file.")
		}
		answer, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			challenges = resp.Header.Values("WWW-Authenticate")
			continue
		}
		return resp.StatusCode, answer, nil
	}
}

// countedReader tells how much of the file has gone out.
type countedReader struct {
	mu     sync.Mutex
	data   []byte
	at     int
	report func(string, int)
}

func (r *countedReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.at == len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.at:])
	r.at += n
	if r.at == len(r.data) {
		r.report("installing", 0)
	} else {
		r.report("sending", r.at*100/len(r.data))
	}
	return n, nil
}

func (r *countedReader) done() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.at == len(r.data)
}

var firmwareFiles = []string{".dav", ".bin", ".img", ".pak"}

// firmwareFile returns what to send to the camera. Makers hand out zip files with the firmware and a note inside.
func firmwareFile(name string, data []byte) (string, []byte, error) {
	ext := strings.ToLower(path.Ext(name))
	if ext == ".zip" {
		z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return "", nil, badRequest("File zip bị hỏng. Hãy tải lại từ trang của hãng.")
		}
		found := slices.DeleteFunc(slices.Clone(z.File), func(f *zip.File) bool {
			return !slices.Contains(firmwareFiles, strings.ToLower(path.Ext(f.Name))) || strings.HasPrefix(path.Base(f.Name), ".")
		})
		if len(found) != 1 {
			return "", nil, badRequest(fmt.Sprintf("File zip này có %d file firmware. Hãy giải nén rồi chọn đúng file cho camera.", len(found)))
		}
		f, err := found[0].Open()
		if err != nil {
			return "", nil, badRequest("File zip bị hỏng. Hãy tải lại từ trang của hãng.")
		}
		defer f.Close()
		data, err = io.ReadAll(io.LimitReader(f, maxFirmwareSize+1)) // checks the zip's own checksum too
		if err != nil {
			return "", nil, badRequest("File zip bị hỏng. Hãy tải lại từ trang của hãng.")
		}
		name = name + " / " + path.Base(found[0].Name)
	} else if ext == ".rar" || ext == ".7z" {
		return "", nil, badRequest("Hãy giải nén rồi chọn file firmware bên trong.")
	}
	if len(data) > maxFirmwareSize {
		return "", nil, badRequest("File lớn quá 128 MB nên không phải firmware camera.")
	}
	if kind := http.DetectContentType(data); len(data) == 0 || strings.HasPrefix(kind, "text/") || strings.HasPrefix(kind, "image/") || kind == "application/pdf" {
		return "", nil, badRequest("File này không phải firmware camera.")
	}
	return name, data, nil
}

// upgrade is one confirmed update, running or over.
type upgrade struct {
	ID        int64  `json:"id"`
	CameraID  string `json:"cameraId"`
	By        string `json:"by"`
	From      string `json:"from"`
	To        string `json:"to"`      // before the end: the version asked for, "" for a file
	File      string `json:"file"`    // "" when the camera fetched it itself
	State     string `json:"state"`   // downloading | sending | installing | restarting | done | failed
	Percent   int    `json:"percent"` // of this state
	Message   string `json:"message"` // why it failed
	StartedAt int64  `json:"startedAt"`
	EndedAt   int64  `json:"endedAt"`
}

func (s *store) addUpgrade(u upgrade) (id int64, err error) {
	err = s.db.QueryRow(`INSERT INTO upgrades (camera_id, by_name, from_version, to_version, file, state, started_at) VALUES ($1, $2, $3, $4, $5, 'running', $6) RETURNING id`,
		u.CameraID, u.By, u.From, u.To, u.File, u.StartedAt).Scan(&id)
	return id, err
}

func (s *store) endUpgrade(id int64, state, version, message string) error {
	_, err := s.db.Exec(`UPDATE upgrades SET state = $2, to_version = CASE WHEN $3 = '' THEN to_version ELSE $3 END, message = $4, ended_at = $5 WHERE id = $1`, id, state, version, message, time.Now().Unix())
	return err
}

// endLostUpgrades is for the ones this server was stopped in the middle of.
func (s *store) endLostUpgrades() error {
	_, err := s.db.Exec(`UPDATE upgrades SET state = 'failed', message = $1, ended_at = $2 WHERE state = 'running'`,
		"Máy chủ khởi động lại khi camera đang nâng cấp. Hãy xem phiên bản camera đang chạy trước khi thử lại.", time.Now().Unix())
	return err
}

// upgrades returns the last one of each camera.
func (s *store) upgrades() ([]upgrade, error) {
	rows, err := s.db.Query(`SELECT DISTINCT ON (camera_id) id, camera_id, by_name, from_version, to_version, file, state, message, started_at, ended_at FROM upgrades ORDER BY camera_id, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []upgrade{}
	for rows.Next() {
		var u upgrade
		if err := rows.Scan(&u.ID, &u.CameraID, &u.By, &u.From, &u.To, &u.File, &u.State, &u.Message, &u.StartedAt, &u.EndedAt); err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	return list, rows.Err()
}

var errUpgrading = apiError{http.StatusConflict, "upgrading", "Camera đang nâng cấp firmware. Hãy đợi xong."}

func (a *app) upgrading(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.upgrade != nil && a.upgrade.CameraID == id
}

type firmwareRow struct {
	CameraID string `json:"cameraId"`
	deviceInfo
	State   string `json:"state"`   // new | found (new, but not to be had from here) | latest | file | none | lost | busy
	Latest  string `json:"latest"`  // for new and found
	Changes string `json:"changes"` // the maker's own words
	Upload  bool   `json:"upload"`  // takes a file from here
	Note    string `json:"note"`
	Page    string `json:"page"`   // the maker's page for this camera, "" when it has none
	Device  string `json:"device"` // the camera's own page, where that is the way
	Brand   string `json:"brand"`
	// 0 when it was never reached
	CheckedAt int64 `json:"checkedAt"`
}

func (a *app) listFirmware(w http.ResponseWriter, r *request) error {
	list, err := a.store.cameras()
	if err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(c camera) bool { return !r.scope.sees(c.ID) })
	saved, err := a.store.checks()
	if err != nil {
		return err
	}
	if r.URL.Query().Has("scan") {
		clear(saved)
	}
	rows := make([]firmwareRow, len(list))
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	var wg spoke.Group
	for i, c := range list {
		var ok bool
		if rows[i], ok = saved[c.ID]; !ok || a.upgrading(c.ID) {
			wg.Go(func() { rows[i], _ = a.checkFirmware(ctx, c) })
		}
	}
	wg.Wait()
	for i := range rows {
		rows[i].Note = said(w, rows[i].Note)
		rows[i].Page, _ = makerPage(firmware{deviceInfo: rows[i].deviceInfo, brand: rows[i].Brand}, languageOf(r.Request))
	}
	writeJSON(w, http.StatusOK, rows)
	return nil
}

// checkFirmware asks a camera and keeps the answer. told is the new version admins knew about before.
func (a *app) checkFirmware(ctx context.Context, cam camera) (row firmwareRow, told string) {
	row = a.firmwareOf(ctx, cam)
	if row.State == "lost" || row.State == "busy" {
		return row, row.Latest
	}
	row.CheckedAt = time.Now().Unix()
	told, err := a.store.saveCheck(row)
	if err != nil {
		slog.Error("firmware check not kept", "camera", cam.ID, "err", err)
		return row, row.Latest
	}
	return row, told
}

const firmwareEvery = 24 * time.Hour

// watchFirmware looks for new versions once a day. It only looks: an admin confirms every upgrade.
func (a *app) watchFirmware(ctx context.Context) {
	for wait := 10 * time.Minute; sleep(ctx, wait); wait = time.Hour {
		if err := a.findFirmware(ctx, time.Now()); err != nil {
			slog.Error("firmware check", "err", err)
		}
	}
}

func (a *app) findFirmware(ctx context.Context, now time.Time) error {
	list, err := a.store.cameras()
	if err != nil {
		return err
	}
	saved, err := a.store.checks()
	if err != nil {
		return err
	}
	var names []string
	camera := ""
	for _, c := range list {
		if now.Sub(time.Unix(saved[c.ID].CheckedAt, 0)) < firmwareEvery {
			continue
		}
		look, cancel := context.WithTimeout(ctx, 40*time.Second)
		row, told := a.checkFirmware(look, c)
		cancel()
		if row.Latest != "" && row.Latest != told {
			names, camera = append(names, c.Name), c.ID
		}
	}
	a.push.send(a.store, 0, func(s scope) message { return firmwareNews(s, names, camera) })
	return nil
}

func firmwareNews(s scope, names []string, camera string) message {
	if !s.admin || len(names) == 0 {
		return message{}
	}
	m := message{title: names[0] + " có firmware mới", body: "Xem và xác nhận trong Cài đặt, mục Firmware.", camera: camera}
	if len(names) > 1 {
		m.title, m.camera = fmt.Sprintf("%d camera có firmware mới", len(names)), ""
	}
	return m
}

func (s *store) checks() (map[string]firmwareRow, error) {
	rows, err := s.db.Query(`SELECT camera_id, found FROM firmware_checks`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := map[string]firmwareRow{}
	for rows.Next() {
		var id string
		var raw []byte
		var row firmwareRow
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &row); err != nil {
			return nil, err
		}
		list[id] = row
	}
	return list, rows.Err()
}

// saveCheck returns the new version that was known before.
func (s *store) saveCheck(row firmwareRow) (told string, err error) {
	raw, err := json.Marshal(row)
	if err != nil {
		return "", err
	}
	err = s.db.QueryRow(`INSERT INTO firmware_checks (camera_id, found, told, checked_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (camera_id) DO UPDATE SET found = excluded.found, told = excluded.told, checked_at = excluded.checked_at
		RETURNING COALESCE((SELECT told FROM firmware_checks WHERE camera_id = $1), '')`, row.CameraID, string(raw), row.Latest, row.CheckedAt).Scan(&told)
	return told, err
}

func (s *store) forgetCheck(id string) error {
	_, err := s.db.Exec(`DELETE FROM firmware_checks WHERE camera_id = $1`, id)
	return err
}

func (a *app) firmwareOf(ctx context.Context, cam camera) firmwareRow {
	row := firmwareRow{CameraID: cam.ID}
	if a.upgrading(cam.ID) {
		row.State = "busy"
		return row
	}
	conn, err := a.conn(ctx, cam.ID)
	var f firmware
	if err == nil {
		f, err = conn.firmware(ctx)
	}
	switch {
	case errors.Is(err, errUnsupported):
		row.State, row.Note = "none", "Camera này chỉ cho xem hình nên app không biết model. Hãy cập nhật trong app của hãng."
		return row
	case errors.Is(err, errCameraAuth):
		row.State, row.Note = "lost", "Camera từ chối tên đăng nhập hoặc mật khẩu."
		return row
	case err != nil:
		slog.Info("firmware not read", "camera", cam.ID, "err", err)
		row.State, row.Note = "lost", "Không kết nối được tới camera."
		return row
	}
	row.deviceInfo, row.Brand, row.Upload, row.Latest, row.Changes = f.deviceInfo, f.brand, f.upload != nil, f.latest, f.changes
	_, row.Note = makerPage(f, "")
	switch {
	case f.online != nil:
		row.State, row.Note = "new", ""
	case f.latest != "":
		row.State = "found"
	case f.asked:
		row.State, row.Note = "latest", ""
	case f.upload != nil:
		row.State = "file"
	default:
		row.State = "none"
	}
	if row.State == "none" && !slices.Contains(appOnly, f.brand) || f.brand == "dahua" && (row.State == "found" || row.State == "file") {
		if u, err := url.Parse(cam.URL); err == nil {
			row.Device = u.Scheme + "://" + u.Host + "/"
		}
	}
	if f.byHand && row.State == "file" {
		row.Note = "Camera này không hỏi được bản mới từ Dahua. Bấm Trang của hãng, tìm " + dahuaModel(f.Model) + " rồi tải file về. Sau đó bấm Tải file lên."
	}
	if f.why != "" {
		row.Note = "Camera chưa hỏi được Dahua về bản mới (" + f.why + "). Khi ở cùng mạng với camera, mở Trang của camera, vào phần nâng cấp rồi bấm kiểm tra."
	}
	if f.refused && row.State != "latest" {
		row.Note = "Tài khoản đang lưu không mở được API của hãng. Hãy sửa camera, nhập tài khoản quản trị của chính camera rồi xem lại."
	}
	return row
}

var palModel = regexp.MustCompile(`^(IPC-[A-Z]+\d+[A-Z]+)P(-|$)`)

// dahuaModel is the name Dahua's pages use: without DH- and without the P that marks PAL.
func dahuaModel(model string) string {
	return palModel.ReplaceAllString(strings.TrimPrefix(model, "DH-"), "$1$2")
}

// These makers give new firmware only through their own apps.
var appOnly = []string{"tapo", "ezviz", "imou", "yoosee", "xiaomi"}

var notInSlug = regexp.MustCompile(`\([^)]*\)|[^a-z0-9]+`)

// makerPage points to where a maker publishes firmware for this camera, and says what to look for.
func makerPage(f firmware, language string) (page, note string) {
	vietnamese := language != "en"
	pick := func(vi, en string) string {
		if vietnamese {
			return vi
		}
		return en
	}
	switch f.brand {
	case "hikvision":
		return pick("https://www.hikvision.com/vn/support/download/firmware/", "https://www.hikvision.com/en/support/download/firmware/"),
			"Tìm đúng model trên trang của Hikvision, đọc và đồng ý giấy phép để tải file."
	case "annke":
		return "https://help.annke.com/hc/en-us/articles/4402695147161", "Annke gửi firmware khi được yêu cầu. Mở bài hướng dẫn để xin file cho đúng model."
	case "dahua":
		return "https://www.dahuasecurity.com/download-center/firmware", "Khi ở cùng mạng với camera, mở Trang của camera, vào phần nâng cấp rồi bấm kiểm tra: camera tự hỏi Dahua. Hoặc tìm đúng model trên trang của hãng."
	case "tapo", "vigi":
		model := strings.ToLower(f.Model)
		model = strings.Trim(notInSlug.ReplaceAllString(model, "-"), "-")
		model = f.brand + "-" + strings.TrimPrefix(model, f.brand+"-")
		page = pick("https://www.tp-link.com/vn", "https://www.tp-link.com") + "/support/download/" + model + "/"
		if f.brand == "tapo" {
			return page, "Hãng chỉ cập nhật camera này qua app Tapo."
		}
		if major, _, _ := strings.Cut(f.Hardware, "."); vietnamese && major != "" && strings.Trim(major, "0123456789") == "" {
			page += "v" + major + "/"
		}
		return page, "Chọn đúng phiên bản phần cứng ghi trên nhãn camera, và trang của nước nơi bạn mua camera."
	case "ezviz":
		return "https://www.ezviz.com/trust-center/security/upgrade-policy", "Hãng chỉ cập nhật camera này qua app Ezviz."
	case "imou":
		return "", "Hãng chỉ cập nhật camera này qua app Imou Life."
	case "yoosee":
		return "", "Hãng chỉ cập nhật camera này qua app Yoosee."
	case "xiaomi":
		return "", "Hãng chỉ cập nhật camera này qua app Xiaomi Home."
	}
	return "", "App chưa biết trang tải của hãng này. Hãy tìm firmware đúng model trên trang chính thức của hãng."
}

func (a *app) listUpgrades(w http.ResponseWriter, r *request) error {
	list, err := a.store.upgrades()
	if err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(u upgrade) bool { return !r.scope.sees(u.CameraID) })
	a.mu.Lock()
	for i := range list {
		if a.upgrade != nil && a.upgrade.ID == list[i].ID {
			list[i] = *a.upgrade
		}
	}
	a.mu.Unlock()
	for i := range list {
		list[i].Message = said(w, list[i].Message)
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

// upgradeOnline has the camera fetch the version the admin confirmed.
func (a *app) upgradeOnline(w http.ResponseWriter, r *request) error {
	var in struct{ From, To string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if in.To == "" {
		return badRequest("Dữ liệu gửi lên không hợp lệ.")
	}
	return a.startUpgrade(w, r, upgrade{From: in.From, To: in.To}, nil)
}

// uploadFirmware takes a file the admin got from the maker. All of it is here before the camera sees any.
func (a *app) uploadFirmware(w http.ResponseWriter, r *request) error {
	var body bytes.Buffer
	if r.ContentLength > 0 && r.ContentLength <= maxFirmwareSize {
		body.Grow(int(r.ContentLength))
	}
	if _, err := body.ReadFrom(r.Body); err != nil {
		if errors.As(err, new(*http.MaxBytesError)) {
			return badRequest("File lớn quá 128 MB nên không phải firmware camera.")
		}
		return badRequest("File chưa tải lên hết. Hãy thử lại. Camera chưa bị thay đổi.")
	}
	name, data, err := firmwareFile(path.Base(r.URL.Query().Get("name")), body.Bytes())
	if err != nil {
		return err
	}
	return a.startUpgrade(w, r, upgrade{From: r.URL.Query().Get("from"), File: name}, data)
}

func (a *app) startUpgrade(w http.ResponseWriter, r *request, u upgrade, data []byte) (err error) {
	u.CameraID, u.By, u.StartedAt, u.State = r.PathValue("id"), firstNonEmpty(r.user.Name, r.user.Principal), time.Now().Unix(), "installing"
	// Sending a large file may have used up the request's own time.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	cam, err := a.store.camera(u.CameraID)
	if err != nil {
		return err
	}
	if readUpdate(time.Now()).running() { // it would stop this server halfway
		return updateRefusal("Máy chủ đang cập nhật.")
	}
	a.mu.Lock()
	if a.upgrade != nil {
		a.mu.Unlock()
		return apiError{http.StatusConflict, "upgrading", "Đang nâng cấp một camera khác. Mỗi lần chỉ nâng cấp một camera."}
	}
	a.upgrade = &u
	a.mu.Unlock()
	release := func() {
		a.mu.Lock()
		a.upgrade = nil
		a.mu.Unlock()
	}
	defer func() {
		if err != nil {
			release()
		}
	}()
	if err := cam.reach(ctx); err != nil {
		return err
	}
	conn, err := openCamera(ctx, cam)
	if err != nil {
		return err
	}
	f, err := conn.firmware(ctx)
	if err != nil {
		return err
	}
	// What the admin confirmed must still be true.
	if f.Firmware != u.From || data == nil && (f.online == nil || f.latest != u.To) {
		return apiError{http.StatusConflict, "changed", "Phiên bản firmware đã khác lúc bạn xem. Hãy tải lại danh sách rồi xác nhận lại."}
	}
	if data != nil && f.upload == nil {
		return errUnsupported
	}
	started := u
	if started.ID, err = a.store.addUpgrade(u); err != nil {
		return err
	}
	a.mu.Lock()
	u.ID = started.ID
	a.mu.Unlock()
	slog.Info("firmware upgrade confirmed", "user", r.user.ID, "camera", cam.ID, "model", f.Model, "from", u.From, "to", u.To, "file", u.File, "bytes", len(data))
	a.live.drop(cam.ID)
	a.forget(cam.ID)
	report := func(state string, percent int) {
		a.mu.Lock()
		u.State, u.Percent = state, percent
		a.mu.Unlock()
	}
	go func() {
		defer spoke.Caught()
		defer release()
		ctx, cancel := context.WithTimeout(context.Background(), 2*firmwareWork+firmwareWait)
		defer cancel()
		version := ""
		err := spoke.Attempt(func() (err error) {
			if data == nil {
				err = f.online(ctx, report)
			} else {
				err = f.upload(ctx, data, report)
			}
			if err == nil {
				report("restarting", 0)
				version, err = awaitFirmware(ctx, cam, started.From)
			}
			return err
		})
		state, message := "done", ""
		if err != nil {
			state, message = "failed", upgradeMessage(err)
		}
		a.forget(cam.ID)
		if err := errors.Join(a.store.forgetOptions(cam.ID), a.store.forgetCheck(cam.ID)); err != nil { // new firmware may offer more
			slog.Error("old answers of the camera not forgotten", "camera", cam.ID, "err", err)
		}
		if err := a.store.endUpgrade(started.ID, state, version, message); err != nil {
			slog.Error("firmware upgrade not recorded", "camera", cam.ID, "err", err)
		}
		slog.Info("firmware upgrade over", "camera", cam.ID, "state", state, "version", version, "err", err)
	}()
	writeJSON(w, http.StatusAccepted, started)
	return nil
}

func upgradeMessage(err error) string {
	var fault cameraFault
	switch {
	case errors.As(err, &fault):
		return "Camera báo lỗi: " + fault.Reason
	case errors.Is(err, errCameraAuth):
		return "Camera từ chối tên đăng nhập hoặc mật khẩu."
	case errors.Is(err, errCameraUnreachable), errors.Is(err, context.DeadlineExceeded):
		return "Mất kết nối với camera khi đang nâng cấp. Đừng tắt nguồn, đợi vài phút rồi xem lại phiên bản."
	case errors.Is(err, errUnsupported):
		return "Camera không hỗ trợ chức năng này."
	}
	return err.Error()
}

// awaitFirmware waits until the camera reports another version than before.
func awaitFirmware(ctx context.Context, cam camera, from string) (string, error) {
	left, same, refused := false, 0, 0
	for end := time.Now().Add(firmwareWait); time.Now().Before(end); {
		if !sleep(ctx, firmwarePause) {
			break
		}
		look, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := cam.reach(look)
		var info deviceInfo
		if err == nil {
			var conn *onvifConn
			if conn, err = openCamera(look, cam); err == nil {
				info, err = conn.info(look)
			}
		}
		cancel()
		switch {
		case errors.Is(err, errCameraAuth):
			if refused++; refused == 3 { // more could lock the account
				return "", errors.New("Camera đã trở lại nhưng từ chối mật khẩu đang lưu. Hãy sửa camera và nhập lại mật khẩu.")
			}
		case err != nil || info.Firmware == "":
			left, same = true, 0
		case info.Firmware != from:
			return info.Firmware, nil
		case left:
			if same++; same == 3 {
				return "", errors.New("Camera đã khởi động lại nhưng vẫn chạy phiên bản cũ.")
			}
		}
	}
	if left {
		return "", errors.New("Camera chưa trở lại sau khi nâng cấp. Đừng tắt nguồn. Nếu lâu vẫn chưa có hình, hãy hỏi hãng.")
	}
	return "", errors.New("Camera đã nhận firmware nhưng vẫn báo phiên bản cũ. Hãy khởi động lại camera trong phần Nâng cao rồi xem lại.")
}
