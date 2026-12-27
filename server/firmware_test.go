package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// firmwareCamera is a pretend camera whose firmware can be replaced. No real camera is ever used for this.
type firmwareCamera struct {
	*fakeCamera
	version string
	next    string // what it runs after the update
	away    int    // requests left unanswered while it restarts
	dies    bool   // it never comes back from a restart
	writing int    // looks at the progress until it is written
	refuse  string // a subStatusCode
	online  string // the version its maker offers
	cloud   string // what Dahua's cloud says
	plain   bool   // ONVIF takes no file
	old     bool   // from before that cloud
	proxy   bool   // wants the proxy named, even when there is none
	record  string // what it found when it asked by itself
	asked   int
	got     [][]byte
	orders  []string
}

func newFirmwareCamera(t *testing.T, manufacturer string) *firmwareCamera {
	pause, wait := firmwarePause, firmwareWait
	firmwarePause, firmwareWait = 5*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { firmwarePause, firmwareWait = pause, wait })
	c := &firmwareCamera{fakeCamera: newFakeCamera(t, manufacturer), version: "1.0", next: "2.0"}
	c.extra = c.answer
	return c
}

func (c *firmwareCamera) restart() {
	c.away, c.version = 3, c.next
	if c.dies {
		c.away = 1 << 30
	}
}

func (c *firmwareCamera) answer(w http.ResponseWriter, r *http.Request, body string) bool {
	if c.away > 0 {
		c.away--
		w.WriteHeader(503)
		return true
	}
	soap := func(op, inner string) {
		fmt.Fprintf(w, `<e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope" xmlns:x="urn:x"><e:Body><x:%sResponse>%s</x:%sResponse></e:Body></e:Envelope>`, op, inner, op)
	}
	switch {
	case strings.Contains(body, "GetDeviceInformation"):
		soap("GetDeviceInformation", `<x:Manufacturer>`+c.manufacturer+`</x:Manufacturer><x:Model>M1</x:Model><x:FirmwareVersion>`+c.version+`</x:FirmwareVersion><x:SerialNumber>SN</x:SerialNumber><x:HardwareId>2.0</x:HardwareId>`)
	case strings.Contains(body, "GetServiceCapabilities") && !c.plain && (c.manufacturer == "Generic" || c.manufacturer == "Dahua"):
		soap("GetServiceCapabilities", `<x:Capabilities><x:System HttpFirmwareUpgrade="true"/></x:Capabilities>`)
	case strings.Contains(body, "StartFirmwareUpgrade"):
		soap("StartFirmwareUpgrade", `<x:UploadUri>http://10.9.9.9:`+c.URL[strings.LastIndex(c.URL, ":")+1:]+`/upload</x:UploadUri><x:UploadDelay>PT0.01S</x:UploadDelay><x:ExpectedDownTime>PT1M</x:ExpectedDownTime>`)
	case r.URL.Path == "/upload":
		c.got = append(c.got, []byte(body))
		c.restart()
	case r.URL.Path == "/cgi-bin/api/CloudUpgrader/check":
		if c.digestOK(w, r) {
			c.asked++
			if c.old {
				w.WriteHeader(501)
				return true
			}
			if !strings.HasPrefix(body, `{"way":0`) || c.cloud == "" || c.proxy && !strings.Contains(body, "proxy") {
				w.WriteHeader(400)
				io.WriteString(w, `{"ErrorCode":10086,"ErrorMsg":"Bad Request!"}`)
				return true
			}
			io.WriteString(w, c.cloud)
		}
	case r.URL.Query().Get("name") == "_DHCloudUpgrade_" && c.record != "":
		io.WriteString(w, "table._DHCloudUpgrade_.LastSubVersion=R\r\ntable._DHCloudUpgrade_.LastVersion="+c.record+"\r\n")
	case !strings.HasPrefix(r.URL.Path, "/ISAPI/System/"):
		return false
	case !c.digestOK(w, r):
	case r.URL.Path == "/ISAPI/System/upgradeStatus":
		fmt.Fprintf(w, `<upgradeStatus><upgrading>%t</upgrading><percent>50</percent></upgradeStatus>`, c.writing > 0)
		if c.writing > 0 && len(c.got) > 0 {
			c.writing--
		}
	case r.URL.Path == "/ISAPI/System/updateFirmware":
		c.got = append(c.got, []byte(body))
		if c.refuse != "" {
			w.WriteHeader(403)
			fmt.Fprintf(w, `<ResponseStatus><statusCode>4</statusCode><subStatusCode>%s</subStatusCode></ResponseStatus>`, c.refuse)
			return true
		}
		io.WriteString(w, `<ResponseStatus><statusCode>7</statusCode><statusString>Reboot Required</statusString></ResponseStatus>`)
	case r.URL.Path == "/ISAPI/System/reboot":
		c.orders = append(c.orders, fmt.Sprintf("reboot, writing %d", c.writing))
		c.restart()
	case c.online == "":
		http.NotFound(w, r)
	case r.URL.Path == "/ISAPI/System/onlineUpgrade/server":
		io.WriteString(w, `<OnlineUpgradeServer><connectStatus>true</connectStatus></OnlineUpgradeServer>`)
	case r.URL.Path == "/ISAPI/System/onlineUpgrade/version":
		fmt.Fprintf(w, `<OnlineUpgradeVersion><newVersionAvailable>%t</newVersionAvailable><newVersion>%s</newVersion><changeLog>Fixes</changeLog></OnlineUpgradeVersion>`, c.online != c.version, c.online)
	case r.URL.Path == "/ISAPI/System/onlineUpgrade/downloadPackage/status":
		io.WriteString(w, `{"DownloadPackageStatus":{"status":"finish","progress":100}}`)
	case r.Method == http.MethodPut:
		c.orders = append(c.orders, strings.TrimPrefix(r.URL.Path, "/ISAPI/System/onlineUpgrade/"))
	case r.URL.Path == "/ISAPI/System/onlineUpgrade/status":
		io.WriteString(w, `<OnlineUpgradeStatus><status>successful</status><percent>100</percent></OnlineUpgradeStatus>`)
		c.restart()
	default:
		http.NotFound(w, r)
	}
	return true
}

type firmwareBench struct {
	t      *testing.T
	a      *app
	p      *phone
	tokens map[role]string
}

func newFirmwareBench(t *testing.T, c *firmwareCamera) firmwareBench {
	a := testApp(t)
	a.store.saveCamera(c.camera())
	b := firmwareBench{t, a, newPhone(t, a), map[role]string{}}
	for _, r := range []role{admin, operator, viewer} {
		email := string(r) + "@gmail.com"
		a.store.putUser("google", email, r)
		u, err := a.store.signIn("google", email, email, email)
		if err != nil {
			t.Fatal(err)
		}
		b.tokens[r], _ = a.store.createSession(u.ID)
	}
	return b
}

func (b firmwareBench) row() (row firmwareRow) {
	b.t.Helper()
	status, body := b.p.api("GET", "/api/firmware", b.tokens[admin], nil)
	var rows []firmwareRow
	if err := json.Unmarshal([]byte(body), &rows); status != 200 || err != nil || len(rows) != 1 {
		b.t.Fatalf("list: %d %s", status, body)
	}
	return rows[0]
}

func (b firmwareBench) send(who role, from, name string, data []byte) (int, string) {
	b.t.Helper()
	req, _ := http.NewRequest("PUT", b.p.srv.URL+"/api/cameras/cam/firmware?from="+from+"&name="+name, bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+b.tokens[who])
	resp, body := b.p.do(req)
	return resp.StatusCode, body
}

func (b firmwareBench) last() (u upgrade) {
	b.t.Helper()
	_, body := b.p.api("GET", "/api/firmware/upgrades", b.tokens[admin], nil)
	var list []upgrade
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		b.t.Fatal(body)
	}
	if len(list) > 0 {
		u = list[0]
	}
	return u
}

func (b firmwareBench) wait() upgrade {
	b.t.Helper()
	for range 1000 {
		if !b.a.upgrading("cam") {
			return b.last()
		}
		time.Sleep(5 * time.Millisecond)
	}
	b.t.Fatal("the upgrade never ended")
	return upgrade{}
}

func zipped(t *testing.T, names ...string) []byte {
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, n := range names {
		f, err := z.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		f.Write(firmwareImage)
	}
	z.Close()
	return out.Bytes()
}

var firmwareImage = bytes.Repeat([]byte{0x01, 0xfe, 0x00, 0x7f}, 100_000)

func TestFirmwareFromAFile(t *testing.T) {
	c := newFirmwareCamera(t, "HIKVISION")
	c.writing = 1 << 30
	b := newFirmwareBench(t, c)
	row := b.row()
	if row.State != "file" || !row.Upload || row.Model != "M1" || row.Firmware != "1.0" || !strings.Contains(row.Page, "hikvision.com") {
		t.Errorf("row = %+v", row)
	}
	for _, x := range []struct {
		who        role
		from, name string
		data       []byte
		want       int
	}{
		{operator, "1.0", "a.dav", firmwareImage, 403},
		{viewer, "1.0", "a.dav", firmwareImage, 403},
		{admin, "0.9", "a.dav", firmwareImage, 409}, // the camera changed since the admin looked
		{admin, "1.0", "a.dav", []byte("<html>not firmware</html>"), 400},
		{admin, "1.0", "a.dav", nil, 400},
		{admin, "1.0", "a.rar", firmwareImage, 400},
		{admin, "1.0", "a.zip", firmwareImage, 400},
		{admin, "1.0", "a.zip", zipped(t, "readme.txt"), 400},
		{admin, "1.0", "a.zip", zipped(t, "one.dav", "two.dav"), 400},
	} {
		if status, body := b.send(x.who, x.from, x.name, x.data); status != x.want {
			t.Errorf("%s %s %s: %d %s", x.who, x.from, x.name, status, body)
		}
	}
	if len(c.got) != 0 || b.a.upgrade != nil {
		t.Fatalf("a refused file reached the camera, or the slot stayed taken: %d", len(c.got))
	}

	if status, body := b.send(admin, "1.0", "M1.zip", zipped(t, "How to update.pdf", "digicap.dav")); status != 202 {
		t.Fatalf("%d %s", status, body)
	}
	if status, _ := b.send(admin, "1.0", "a.dav", firmwareImage); status != 409 {
		t.Errorf("a second one at the same time: %d", status)
	}
	if status, body := b.p.api("GET", "/api/cameras/cam/options", b.tokens[admin], nil); status != 409 {
		t.Errorf("the camera was used meanwhile: %d %s", status, body)
	}
	if row := b.row(); row.State != "busy" {
		t.Errorf("row = %+v", row)
	}
	c.mu.Lock()
	if len(c.orders) != 0 {
		t.Errorf("restarted while writing: %v", c.orders)
	}
	c.writing = 2
	c.mu.Unlock()
	u := b.wait()
	if u.State != "done" || u.From != "1.0" || u.To != "2.0" || u.By != "admin@gmail.com" || !strings.HasSuffix(u.File, "digicap.dav") || u.EndedAt == 0 {
		t.Errorf("upgrade = %+v", u)
	}
	if len(c.got) != 1 || !bytes.Equal(c.got[0], firmwareImage) {
		t.Errorf("the camera got %d files", len(c.got))
	}
	if fmt.Sprint(c.orders) != "[reboot, writing 0]" {
		t.Errorf("orders = %v", c.orders)
	}
}

func TestFirmwareRefusedByTheCamera(t *testing.T) {
	c := newFirmwareCamera(t, "ANNKE")
	c.refuse = "badLanguage"
	b := newFirmwareBench(t, c)
	b.send(admin, "1.0", "a.dav", firmwareImage)
	if u := b.wait(); u.State != "failed" || u.Message != firmwareFaults["badLanguage"] {
		t.Errorf("upgrade = %+v", u)
	}
	c.refuse, c.next = "", "1.0" // takes it, and comes back as before
	b.send(admin, "1.0", "a.dav", firmwareImage)
	if u := b.wait(); u.State != "failed" || !strings.Contains(u.Message, "phiên bản cũ") {
		t.Errorf("upgrade = %+v", u)
	}
}

func TestFirmwareThroughOnvif(t *testing.T) {
	c := newFirmwareCamera(t, "Generic")
	b := newFirmwareBench(t, c)
	if row := b.row(); row.State != "file" || row.Page != "" || row.Note == "" {
		t.Errorf("row = %+v", row)
	}
	if status, body := b.send(admin, "1.0", "a.bin", firmwareImage); status != 202 {
		t.Fatalf("%d %s", status, body)
	}
	if u := b.wait(); u.State != "done" || u.To != "2.0" || len(c.got) != 1 || !bytes.Equal(c.got[0], firmwareImage) {
		t.Errorf("upgrade = %+v, %d files", u, len(c.got))
	}
	// One that never comes back.
	c.mu.Lock()
	c.version, c.dies = "1.0", true
	c.mu.Unlock()
	b.send(admin, "1.0", "a.bin", firmwareImage)
	if u := b.wait(); u.State != "failed" {
		t.Errorf("upgrade = %+v", u)
	}
}

func TestFirmwareFromTheMaker(t *testing.T) {
	c := newFirmwareCamera(t, "HIKVISION")
	c.online = "2.0"
	b := newFirmwareBench(t, c)
	if row := b.row(); row.State != "new" || row.Latest != "2.0" || row.Changes != "Fixes" {
		t.Errorf("row = %+v", row)
	}
	order := func(who role, from, to string) int {
		status, _ := b.p.api("POST", "/api/cameras/cam/firmware", b.tokens[who], map[string]string{"from": from, "to": to})
		return status
	}
	if got := []int{order(operator, "1.0", "2.0"), order(admin, "1.0", "3.0"), order(admin, "0.9", "2.0"), order(admin, "1.0", "")}; fmt.Sprint(got) != "[403 409 409 400]" || len(c.orders) != 0 {
		t.Errorf("got %v, camera was told %v", got, c.orders)
	}
	if status := order(admin, "1.0", "2.0"); status != 202 {
		t.Fatal(status)
	}
	if u := b.wait(); u.State != "done" || u.To != "2.0" || u.File != "" {
		t.Errorf("upgrade = %+v", u)
	}
	if fmt.Sprint(c.orders) != "[downloadPackage upgradeWithoutDownload]" {
		t.Errorf("orders = %v", c.orders)
	}
	if row := b.row(); row.State != "latest" || row.Firmware != "2.0" {
		t.Errorf("row = %+v", row)
	}
}

func TestUpgradeCutOffByARestart(t *testing.T) {
	a := testApp(t)
	a.store.saveCamera(camera{ID: "cam", Name: "Cổng", URL: "http://127.0.0.1:1"})
	if _, err := a.store.addUpgrade(upgrade{CameraID: "cam"}); err != nil {
		t.Fatal(err)
	}
	if err := a.store.endLostUpgrades(); err != nil {
		t.Fatal(err)
	}
	if list, err := a.store.upgrades(); err != nil || len(list) != 1 || list[0].State != "failed" || list[0].Message == "" {
		t.Errorf("%+v %v", list, err)
	}
}

func TestMakerPage(t *testing.T) {
	for _, x := range []struct{ maker, model, hardware, language, want string }{
		{"TP-Link", "VIGI C440(UN)", "2.0", "vi", "https://www.tp-link.com/vn/support/download/vigi-c440/v2/"},
		{"TP-Link", "VIGI C440", "2.0", "en", "https://www.tp-link.com/support/download/vigi-c440/"},
		{"TP-Link", "Tapo C200", "", "vi", "https://www.tp-link.com/vn/support/download/tapo-c200/"},
		{"EZVIZ", "C6N", "", "vi", "https://www.ezviz.com/trust-center/security/upgrade-policy"},
		{"Unheard of", "X", "", "vi", ""},
	} {
		f := firmware{deviceInfo: deviceInfo{Manufacturer: x.maker, Model: x.model, Hardware: x.hardware}, brand: brandOf(x.maker, x.model)}
		if page, note := makerPage(f, x.language); page != x.want || note == "" {
			t.Errorf("%s %s: %q %q", x.maker, x.model, page, note)
		}
	}
	if d := xsDuration("PT1M1.5S"); d != 61500*time.Millisecond {
		t.Error(d)
	}
}

func TestDahuaAsksItsCloud(t *testing.T) {
	maker := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(zipped(t, "fw.bin")) }))
	defer maker.Close()
	client, domains := makerHTTP, makerDomains
	defer func() { makerHTTP, makerDomains = client, domains }()
	makerHTTP, makerDomains = maker.Client(), []string{"127.0.0.1"}
	says := func(state, version, file string) string {
		return fmt.Sprintf(`{"info":{"State":%q,"OldVersion":"1.0","NewVersion":%q,"Attention":"Fixes","PackageUrl":%q,"CheckSum":"F3D288AB"}}`, state, version, file)
	}
	c := newFirmwareCamera(t, "Dahua")
	b := newFirmwareBench(t, c)
	for _, x := range []struct {
		cloud, state string
		plain        bool
	}{
		{"", "file", false}, // an old camera, or one without the internet
		{"", "none", true},
		{says("None", "1.0", ""), "latest", false},
		{says("Regular", "2.0", ""), "found", false},
		{says("Regular", "2.0", "http://127.0.0.1/a.zip"), "found", false},
		{says("Regular", "2.0", "https://elsewhere.example/a.zip"), "found", false},
		{says("Regular", "2.0", maker.URL+"/a.zip"), "found", true},
		{says("Regular", "2.0", maker.URL+"/a.zip"), "new", false},
	} {
		c.mu.Lock()
		c.cloud, c.plain = x.cloud, x.plain
		c.mu.Unlock()
		b.a.store.forgetCheck("cam")
		row := b.row()
		if row.State != x.state || (row.Latest == "2.0") != (x.state == "found" || x.state == "new") || (row.Device == "") != (x.state == "latest" || x.state == "new") {
			t.Errorf("%s: %+v", x.cloud, row)
		}
	}
	c.mu.Lock()
	before := c.asked
	c.mu.Unlock()
	b.row()
	if c.asked != before {
		t.Error("a saved answer was asked for again")
	}
	if status, body := b.p.api("POST", "/api/cameras/cam/firmware", b.tokens[admin], map[string]string{"from": "1.0", "to": "2.0"}); status != 202 {
		t.Fatal(status, body)
	}
	if u := b.wait(); u.State != "done" || u.To != "2.0" || len(c.got) != 1 || !bytes.Equal(c.got[0], firmwareImage) {
		t.Errorf("upgrade = %+v, %d files", u, len(c.got))
	}
	if row := b.row(); row.Firmware != "2.0" || row.State != "latest" {
		t.Errorf("after: %+v", row)
	}
}

func TestOldDahuaSaysWhatToDo(t *testing.T) {
	c := newFirmwareCamera(t, "Dahua")
	c.old = true
	if row := newFirmwareBench(t, c).row(); row.State != "file" || row.Page == "" || !strings.Contains(row.Note, "tìm M1 rồi") || !strings.Contains(english(row.Note), "find M1 and") || c.asked != 1 {
		t.Errorf("%+v, asked %d times", row, c.asked)
	}
	for model, want := range map[string]string{"DH-IPC-HDW2230TP-AS-S2": "IPC-HDW2230T-AS-S2", "DH-IPC-HFW2230SP-S-S2": "IPC-HFW2230S-S-S2", "IPC-HFW2230S-S-S2": "IPC-HFW2230S-S-S2", "DH-P1": "P1"} {
		if got := dahuaModel(model); got != want {
			t.Errorf("%s: %s", model, got)
		}
	}
}

func TestDahuaThatCannotAsk(t *testing.T) {
	c := newFirmwareCamera(t, "Dahua")
	c.version = "2.820.0000000.65.R, Build Date 2025-01-21"
	b := newFirmwareBench(t, c)
	if row := b.row(); row.State != "file" || !strings.Contains(row.Note, "HTTP 400, 10086 Bad Request!") || strings.Contains(english(row.Note), "Camera chưa") {
		t.Errorf("%+v", row)
	}
	for _, x := range []struct{ record, state string }{{"2.820.0000000.70.R", "found"}, {"2.820.0000000.65.R", "file"}, {"2.800.0000000.90.R", "file"}, {"", "file"}} {
		c.mu.Lock()
		c.record = x.record
		c.mu.Unlock()
		b.a.store.forgetCheck("cam")
		if row := b.row(); row.State != x.state || (row.Latest != "") != (x.state == "found") {
			t.Errorf("record %q: %+v", x.record, row)
		}
	}
	c.mu.Lock()
	c.proxy, c.cloud = true, `{"info":{"State":"Regular","OldVersion":"0","NewVersion":"2.820.0000000.65.R"}}`
	c.mu.Unlock()
	b.a.store.forgetCheck("cam")
	if row := b.row(); row.State != "latest" {
		t.Errorf("%+v", row)
	}
}

func TestFirmwareIsLookedForDaily(t *testing.T) {
	c := newFirmwareCamera(t, "HIKVISION")
	c.online = "2.0"
	b := newFirmwareBench(t, c)
	now := time.Now()
	if err := b.a.findFirmware(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	saved, err := b.a.store.checks()
	if err != nil || saved["cam"].Latest != "2.0" || len(c.got)+len(c.orders) != 0 {
		t.Fatalf("%+v %v, camera was told %v", saved, err, c.orders)
	}
	count := func() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.paths) }
	before := count()
	if b.a.findFirmware(t.Context(), now.Add(time.Hour)); count() != before {
		t.Error("looked again within the day")
	}
	if b.a.findFirmware(t.Context(), now.Add(25*time.Hour)); count() == before {
		t.Error("did not look the next day")
	}
	if _, told := b.a.checkFirmware(t.Context(), c.camera()); told != "2.0" {
		t.Errorf("told %q: admins would hear of the same version twice", told)
	}
	boss := scope{all: true, admin: true}
	if m := firmwareNews(boss, []string{"Cổng"}, "cam").in("en"); m.title != "Cổng has new firmware" || m.camera != "cam" {
		t.Errorf("%+v", m)
	}
	if firmwareNews(scope{all: true}, []string{"Cổng"}, "cam").title != "" || firmwareNews(boss, nil, "").title != "" {
		t.Error("told somebody who can do nothing about it")
	}
}

func TestMakerHost(t *testing.T) {
	for addr, want := range map[string]bool{"https://download.dahuasecurity.com/a.zip": true, "https://dahuasecurity.com/a": true, "http://dahuasecurity.com/a": false,
		"https://evildahuasecurity.com/a": false, "https://dahuasecurity.com@evil.example/a": false, "https://192.168.1.1/a": false} {
		u, err := url.Parse(addr)
		if err != nil || makerHost(u) != want {
			t.Errorf("%s: %v", addr, !want)
		}
	}
}
