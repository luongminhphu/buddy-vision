package main

import (
	"bufio"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/textproto"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luongminhphu/buddy-vision/server/onvif"
)

// fakeCamera answers like a real one: it checks the WS-Security digest against its own, wrong,
// clock and reports an inner address that the server must not follow.
type fakeCamera struct {
	*httptest.Server
	manufacturer string
	clock        time.Duration

	mu         sync.Mutex
	brightness string
	bodies     map[string]string // last request body of each operation
	paths      []string
	pulls      int
	hikEnabled string
	snapshot   []byte
	extra      func(w http.ResponseWriter, r *http.Request, body string) bool // answers first when it returns true
}

func newFakeCamera(t *testing.T, manufacturer string) *fakeCamera {
	f := &fakeCamera{manufacturer: manufacturer, clock: -3 * time.Hour, brightness: "50", bodies: map[string]string{}, hikEnabled: "false", snapshot: []byte("\xff\xd8\xff\xe0 picture")}
	f.Server = httptest.NewServer(f)
	t.Cleanup(f.Close)
	return f
}

func (f *fakeCamera) camera() camera {
	return camera{ID: "cam", Name: "Cổng", URL: f.URL + "/onvif/device_service", Username: "admin", Password: "s3cret&"}
}

func (f *fakeCamera) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths = append(f.paths, r.Method+" "+r.URL.RequestURI())
	if f.extra != nil && f.extra(w, r, string(body)) {
		return
	}
	switch {
	case r.URL.Path == "/snap.jpg":
		if f.digestOK(w, r) {
			w.Write(f.snapshot)
		}
		return
	case strings.HasPrefix(r.URL.Path, "/ISAPI/"):
		if !f.digestOK(w, r) {
			return
		}
		if r.URL.Path != "/ISAPI/Smart/LineDetection/1" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPut {
			f.bodies["ISAPI"] = string(body)
			var doc node
			xml.Unmarshal(body, &doc)
			f.hikEnabled = doc.Text("enabled")
			return
		}
		fmt.Fprintf(w, `<?xml version="1.0"?><LineDetection version="2.0" xmlns="http://www.hikvision.com/ver20/XMLSchema"><id>1</id><enabled>%s</enabled><LineItemList size="1"><LineItem><id>1</id><sensitivityLevel>50</sensitivityLevel></LineItem></LineItemList></LineDetection>`, f.hikEnabled)
		return
	case r.URL.Path == "/cgi-bin/configManager.cgi":
		if !f.digestOK(w, r) {
			return
		}
		switch r.URL.Query().Get("name") {
		case "MotionDetect":
			io.WriteString(w, "table.MotionDetect[0].Enable=true\r\ntable.MotionDetect[0].Name=x\r\n")
		case "VideoAnalyseRule":
			io.WriteString(w, "table.VideoAnalyseRule[0][0].Enable=false\r\ntable.VideoAnalyseRule[0][0].Name=Cong\r\ntable.VideoAnalyseRule[0][0].Type=CrossLineDetection\r\n")
		case "":
			io.WriteString(w, "OK")
		default:
			io.WriteString(w, "Error\r\nBad name")
		}
		return
	}

	var env node
	if err := xml.Unmarshal(body, &env); err != nil {
		http.Error(w, "bad xml: "+err.Error(), 400)
		return
	}
	op := env.Get("Body").Children[0].XMLName.Local
	f.bodies[op] = string(body)
	answer := func(inner string) {
		fmt.Fprintf(w, `<e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope" xmlns:tt="%s" xmlns:x="urn:x"><e:Body><x:%sResponse>%s</x:%sResponse></e:Body></e:Envelope>`, nsSchema, op, inner, op)
	}
	now := time.Now().Add(f.clock).UTC()
	if op == "GetSystemDateAndTime" {
		answer(fmt.Sprintf(`<x:SystemDateAndTime><tt:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:UTCDateTime></x:SystemDateAndTime>`,
			now.Hour(), now.Minute(), now.Second(), now.Year(), now.Month(), now.Day()))
		return
	}
	token := env.Get("Header", "Security", "UsernameToken")
	nonce, _ := base64.StdEncoding.DecodeString(token.Text("Nonce"))
	created, _ := time.Parse(time.RFC3339, token.Text("Created"))
	sum := sha1.Sum([]byte(string(nonce) + token.Text("Created") + "s3cret&"))
	if token.Text("Password") != base64.StdEncoding.EncodeToString(sum[:]) || now.Sub(created).Abs() > 5*time.Second {
		w.WriteHeader(400)
		io.WriteString(w, `<e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope"><e:Body><e:Fault><e:Code><e:Value>e:Sender</e:Value><e:Subcode><e:Value>ter:NotAuthorized</e:Value></e:Subcode></e:Code></e:Fault></e:Body></e:Envelope>`)
		return
	}
	_, port, _ := strings.Cut(strings.TrimPrefix(f.URL, "http://"), ":")
	inner := "http://10.9.9.9:" + port
	switch op {
	case "GetCapabilities":
		answer(`<x:Capabilities><tt:Media><tt:XAddr>` + inner + `/media</tt:XAddr></tt:Media><tt:PTZ><tt:XAddr>` + inner + `/ptz</tt:XAddr></tt:PTZ><tt:Imaging><tt:XAddr>` + inner + `/img</tt:XAddr></tt:Imaging><tt:Events><tt:XAddr>` + inner + `/ev</tt:XAddr></tt:Events></x:Capabilities>`)
	case "GetProfiles":
		answer(`<x:Profiles token="main"><tt:Name>Main</tt:Name><tt:VideoSourceConfiguration token="v"><tt:SourceToken>src</tt:SourceToken></tt:VideoSourceConfiguration><tt:VideoEncoderConfiguration token="enc"><tt:Encoding>H264</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution></tt:VideoEncoderConfiguration><tt:PTZConfiguration token="p"/></x:Profiles>`)
	case "GetDeviceInformation":
		answer(`<x:Manufacturer>` + f.manufacturer + `</x:Manufacturer><x:Model>M1</x:Model><x:FirmwareVersion>1.0</x:FirmwareVersion><x:SerialNumber>SN</x:SerialNumber>`)
	case "GetSnapshotUri":
		answer(`<x:MediaUri><tt:Uri>` + inner + `/snap.jpg</tt:Uri></x:MediaUri>`)
	case "GetStreamUri":
		answer(`<x:MediaUri><tt:Uri>rtsp://10.9.9.9:554/s1?a=1&amp;b=2</tt:Uri></x:MediaUri>`)
	case "GetImagingSettings":
		answer(`<x:ImagingSettings><tt:Brightness>` + f.brightness + `</tt:Brightness><tt:IrCutFilter>AUTO</tt:IrCutFilter><tt:WideDynamicRange><tt:Mode>ON</tt:Mode><tt:Level>30</tt:Level></tt:WideDynamicRange></x:ImagingSettings>`)
	case "GetOptions":
		answer(`<x:ImagingOptions><tt:Brightness><tt:Min>0</tt:Min><tt:Max>100</tt:Max></tt:Brightness><tt:IrCutFilterModes>ON</tt:IrCutFilterModes><tt:IrCutFilterModes>OFF</tt:IrCutFilterModes><tt:IrCutFilterModes>AUTO</tt:IrCutFilterModes><tt:WideDynamicRange><tt:Mode>ON</tt:Mode><tt:Mode>OFF</tt:Mode><tt:Level><tt:Min>0</tt:Min><tt:Max>100</tt:Max></tt:Level></tt:WideDynamicRange></x:ImagingOptions>`)
	case "SetImagingSettings":
		if v := env.Get("Body", "SetImagingSettings", "ImagingSettings").Text("Brightness"); v != "" {
			f.brightness = v
		}
		answer("")
	case "GetVideoEncoderConfiguration":
		answer(`<x:Configuration token="enc"><tt:Name>Main</tt:Name><tt:UseCount>1</tt:UseCount><tt:Encoding>H264</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution><tt:Quality>3</tt:Quality><tt:RateControl><tt:FrameRateLimit>25</tt:FrameRateLimit><tt:EncodingInterval>1</tt:EncodingInterval><tt:BitrateLimit>4096</tt:BitrateLimit></tt:RateControl><tt:SessionTimeout>PT60S</tt:SessionTimeout></x:Configuration>`)
	case "GetVideoEncoderConfigurationOptions":
		answer(`<x:Options><tt:QualityRange><tt:Min>0</tt:Min><tt:Max>5</tt:Max></tt:QualityRange><tt:H264><tt:ResolutionsAvailable><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:ResolutionsAvailable><tt:ResolutionsAvailable><tt:Width>1280</tt:Width><tt:Height>720</tt:Height></tt:ResolutionsAvailable><tt:FrameRateRange><tt:Min>1</tt:Min><tt:Max>25</tt:Max></tt:FrameRateRange></tt:H264></x:Options>`)
	case "GetNodes":
		answer(`<x:PTZNode token="n"><tt:HomeSupported>true</tt:HomeSupported><tt:AuxiliaryCommands>tt:Wiper|On</tt:AuxiliaryCommands><tt:AuxiliaryCommands>tt:Wiper|Off</tt:AuxiliaryCommands></x:PTZNode>`)
	case "GetConfigurationOptions":
		answer(`<x:PTZConfigurationOptions><tt:Spaces><tt:ContinuousPanTiltVelocitySpace/></tt:Spaces></x:PTZConfigurationOptions>`)
	case "GetPresets":
		answer(`<x:Preset token="1"><tt:Name>Cửa</tt:Name></x:Preset><x:Preset token="2"/>`)
	case "GetRelayOutputs":
		answer(`<x:RelayOutputs token="door"/>`)
	case "CreatePullPointSubscription":
		answer(`<x:SubscriptionReference><a:Address xmlns:a="` + onvif.Addressing + `">` + inner + `/ev/7</a:Address><a:ReferenceParameters xmlns:a="` + onvif.Addressing + `"><SubId xmlns="urn:v">7</SubId></a:ReferenceParameters></x:SubscriptionReference>`)
	case "PullMessages":
		f.pulls++
		if f.pulls == 1 {
			answer(notification("tns1:RuleEngine/PeopleDetector/People", "Changed", "IsPeople", "true"))
		} else {
			answer("")
		}
	case "GetServiceCapabilities", "SetVideoEncoderConfiguration", "ContinuousMove", "Stop", "SetRelayOutputState", "SystemReboot",
		"GotoPreset", "GotoHomePosition", "SendAuxiliaryCommand", "Unsubscribe", "SetSystemDateAndTime":
		answer("")
	default:
		http.Error(w, "unexpected "+op, 500)
	}
}

func notification(topic, operation, name, value string) string {
	return `<w:NotificationMessage xmlns:w="` + onvif.Notification + `" xmlns:t="` + nsSchema + `"><w:Topic>` + topic + `</w:Topic><w:Message><t:Message PropertyOperation="` + operation + `"><t:Source><t:SimpleItem Name="Rule" Value="r"/></t:Source><t:Data><t:SimpleItem Name="` + name + `" Value="` + value + `"/></t:Data></t:Message></w:Message></w:NotificationMessage>`
}

var digestField = regexp.MustCompile(`(\w+)="?([^",]*)"?`)

func (f *fakeCamera) digestOK(w http.ResponseWriter, r *http.Request) bool {
	p := map[string]string{}
	for _, m := range digestField.FindAllStringSubmatch(strings.TrimPrefix(r.Header.Get("Authorization"), "Digest "), -1) {
		p[m[1]] = m[2]
	}
	want := httpAuthorizationResponse("admin", "s3cret&", "IP Camera", "abc", r.Method, r.URL.RequestURI(), p["cnonce"])
	if p["response"] == want {
		return true
	}
	w.Header().Set("WWW-Authenticate", `Digest qop="auth", realm="IP Camera", nonce="abc"`)
	w.WriteHeader(401)
	return false
}

func mustOpen(t *testing.T, cam camera) *onvifConn {
	t.Helper()
	conn, err := openCamera(t.Context(), cam)
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

func TestOpenCameraWithWrongClockAndInnerAddress(t *testing.T) {
	f := newFakeCamera(t, "Generic")
	conn := mustOpen(t, f.camera())
	if !strings.HasPrefix(conn.media, f.URL) {
		t.Errorf("media address %q left the camera's host", conn.media)
	}
	if len(conn.profiles) != 1 || !conn.profiles[0].ptz || conn.profiles[0].Width != 1920 {
		t.Errorf("profiles = %+v", conn.profiles)
	}
	bad := f.camera()
	bad.Password = "wrong"
	if _, err := openCamera(t.Context(), bad); !errors.Is(err, errCameraAuth) {
		t.Errorf("wrong password: %v", err)
	}
	f.Close()
	if _, err := openCamera(t.Context(), f.camera()); !errors.Is(err, errCameraUnreachable) {
		t.Errorf("camera off: %v", err)
	}
}

func TestSnapshotAndStreamAddress(t *testing.T) {
	f := newFakeCamera(t, "Generic")
	conn := mustOpen(t, f.camera())
	data, kind, err := conn.snapshot(t.Context())
	if err != nil || kind != "image/jpeg" || !strings.Contains(string(data), "picture") {
		t.Errorf("snapshot = %q %q %v", data, kind, err)
	}
	got, err := conn.streamURL(t.Context(), "main")
	if want := "rtsp://admin:s3cret&@127.0.0.1:554/s1?a=1&b=2"; err != nil || got != want {
		t.Errorf("stream = %q %v, want %q", got, err, want)
	}
}

func ids(list []option) string {
	var s []string
	for _, o := range list {
		s = append(s, o.ID)
	}
	return strings.Join(s, " ")
}

func TestOptionsByRoleAndValue(t *testing.T) {
	f := newFakeCamera(t, "Generic")
	conn := mustOpen(t, f.camera())
	all, err := conn.optionsFor(t.Context(), admin)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ids(all), "imaging/src/Brightness imaging/src/IrCutFilter imaging/src/WideDynamicRange.Mode imaging/src/WideDynamicRange.Level encoder/enc/Resolution encoder/enc/FrameRateLimit encoder/enc/Quality ptz/home ptz/set-home ptz/aux relay/door system/time system/reboot"; got != want {
		t.Errorf("admin options\n got %s\nwant %s", got, want)
	}
	some, _ := conn.optionsFor(t.Context(), operator)
	if got, want := ids(some), "imaging/src/Brightness imaging/src/IrCutFilter imaging/src/WideDynamicRange.Mode imaging/src/WideDynamicRange.Level ptz/home ptz/aux"; got != want {
		t.Errorf("operator options\n got %s\nwant %s", got, want)
	}

	for _, c := range []struct {
		role      role
		id, value string
		want      error
	}{
		{operator, "imaging/src/Brightness", "70", nil},
		{operator, "imaging/src/Brightness", "101", errInvalidValue},
		{operator, "imaging/src/Brightness", "NaN", errInvalidValue},
		{operator, "imaging/src/IrCutFilter", "</x>", errInvalidValue},
		{operator, "system/reboot", "reboot", errNotFound},
		{operator, "relay/door", "active", errNotFound},
		{viewer, "imaging/src/Brightness", "10", errNotFound},
		{admin, "imaging/src/WideDynamicRange.Mode", "OFF", nil},
		{admin, "encoder/enc/Resolution", "1280x720", nil},
	} {
		if err := conn.setOption(t.Context(), c.role, c.id, c.value, nil); !errors.Is(err, c.want) {
			t.Errorf("%s sets %s=%s: %v, want %v", c.role, c.id, c.value, err, c.want)
		}
	}
	if f.brightness != "70" {
		t.Errorf("brightness = %s", f.brightness)
	}
	if b := f.bodies["SetImagingSettings"]; !strings.Contains(b, "<tt:Mode>OFF</tt:Mode><tt:Level>30</tt:Level>") {
		t.Errorf("WDR level was lost: %s", b)
	}
	var env node
	if err := xml.Unmarshal([]byte(f.bodies["SetVideoEncoderConfiguration"]), &env); err != nil {
		t.Fatal(err)
	}
	cfg := env.Get("Body", "SetVideoEncoderConfiguration", "Configuration")
	if cfg.Attr("token") != "enc" || cfg.XMLName.Space != nsMedia || cfg.Get("Resolution").XMLName.Space != nsSchema ||
		cfg.Text("Resolution", "Height") != "720" || cfg.Text("RateControl", "BitrateLimit") != "4096" || cfg.Text("SessionTimeout") != "PT60S" {
		t.Errorf("encoder configuration was not kept whole: %s", f.bodies["SetVideoEncoderConfiguration"])
	}
}

func TestMoveStops(t *testing.T) {
	f := newFakeCamera(t, "Generic")
	conn := mustOpen(t, f.camera())
	if panTilt, zoom := conn.movement(t.Context()); !panTilt || zoom {
		t.Errorf("fixed lens: pan and tilt %v, zoom %v", panTilt, zoom)
	}
	if err := conn.move(t.Context(), 0.5, 0, 0); err != nil {
		t.Fatal(err)
	}
	if b := f.bodies["ContinuousMove"]; !strings.Contains(b, `x="0.50" y="0.00"`) || strings.Contains(b, "Zoom") {
		t.Errorf("move = %s", b)
	}
	if err := conn.move(t.Context(), 0, 0, 0); err != nil || f.bodies["Stop"] == "" {
		t.Errorf("stop was not sent: %v", err)
	}
}

func findOption(t *testing.T, list []option, id string) option {
	t.Helper()
	for _, o := range list {
		if o.ID == id {
			return o
		}
	}
	t.Fatalf("no option %s in %s", id, ids(list))
	return option{}
}

func TestHikvisionKeepsTheRestOfTheRule(t *testing.T) {
	f := newFakeCamera(t, "ANNKE")
	conn := mustOpen(t, f.camera())
	list, err := conn.options(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	o := findOption(t, list, "hikvision/ISAPI/Smart/LineDetection/1")
	if o.Value != "false" || o.Kind != "toggle" {
		t.Errorf("option = %+v", o)
	}
	if err := conn.setOption(t.Context(), operator, o.ID, "true", nil); !errors.Is(err, errNotFound) {
		t.Errorf("operator switched AI: %v", err)
	}
	if err := conn.setOption(t.Context(), admin, o.ID, "true", nil); err != nil {
		t.Fatal(err)
	}
	b := f.bodies["ISAPI"]
	if f.hikEnabled != "true" || !strings.Contains(b, "<sensitivityLevel>50</sensitivityLevel>") || strings.Count(b, "xmlns") != 1 {
		t.Errorf("PUT = %s", b)
	}
}

func TestVendorLoginIsTriedOnce(t *testing.T) {
	f := newFakeCamera(t, "HIKVISION")
	conn := mustOpen(t, f.camera())
	conn.cam.Password = "onvif-only" // the web account differs from the ONVIF one
	if _, err := conn.hikvisionOptions(t.Context()); !errors.Is(err, errCameraAuth) {
		t.Fatalf("got %v", err)
	}
	f.mu.Lock()
	f.paths = nil
	f.mu.Unlock()
	vendorRefused.Store(f.camera(), struct{}{})
	t.Cleanup(func() { vendorRefused.Delete(f.camera()) })
	list, err := mustOpen(t, f.camera()).options(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if o := findOption(t, list, "vendor/note"); o.Kind != "note" {
		t.Errorf("note = %+v", o)
	}
	if strings.Contains(strings.Join(f.paths, " "), "ISAPI") {
		t.Error("a refused login was tried again, which can lock the account")
	}
}

func TestDahuaRules(t *testing.T) {
	f := newFakeCamera(t, "Dahua")
	conn := mustOpen(t, f.camera())
	list, err := conn.options(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	o := findOption(t, list, "dahua/VideoAnalyseRule[0][0].Enable")
	if o.Label != "Vượt hàng rào ảo (Cong)" || o.Value != "false" {
		t.Errorf("option = %+v", o)
	}
	if err := conn.setOption(t.Context(), admin, o.ID, "true", nil); err != nil {
		t.Fatal(err)
	}
	if want := "GET /cgi-bin/configManager.cgi?action=setConfig&VideoAnalyseRule[0][0].Enable=true"; f.paths[len(f.paths)-1] != want {
		t.Errorf("sent %s", f.paths[len(f.paths)-1])
	}
}

func TestVigiHandshake(t *testing.T) {
	enabled := "off"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Method string
			Params map[string]any
		}
		json.NewDecoder(r.Body).Decode(&in)
		switch {
		case in.Method == "doAuth" && in.Params == nil:
			io.WriteString(w, `{"method":"doAuth","authenticate":{"realm":"TP-LINK IP-Camera","nonce":"n1","algorithm":"SHA-256","uri":"doAuth","method":"POST"},"errCode":-10020}`)
		case in.Method == "doAuth":
			// printf of the documented formula for admin / s3cret& / n1
			if in.Params["response"] != vigiExpected {
				io.WriteString(w, `{"method":"doAuth","errCode":-10021}`)
				return
			}
			io.WriteString(w, `{"method":"doAuth","stok":"tok","errCode":0}`)
		case r.URL.Path != "/stok=tok":
			io.WriteString(w, `{"errCode":-10020}`)
		case in.Method == "getPeopleDetectionSwitch":
			fmt.Fprintf(w, `{"errCode":0,"result":{"enabled":%q,"sensitivity":60,"sound_alarm_enabled":"off"}}`, enabled)
		case in.Method == "setPeopleDetectionSwitch" && in.Params["sensitivity"] == 60.0:
			enabled = in.Params["enabled"].(string)
			io.WriteString(w, `{"errCode":0}`)
		default:
			io.WriteString(w, `{"errCode":-1}`)
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	defer func(old string) { vigiPort = old }(vigiPort)
	vigiPort = u.Port()

	f := newFakeCamera(t, "TP-Link")
	conn := mustOpen(t, f.camera())
	list, err := conn.options(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := findOption(t, list, "vigi/PeopleDetection").apply(t.Context(), "true"); err != nil || enabled != "on" {
		t.Errorf("enabled = %s, %v", enabled, err)
	}
	if strings.Contains(ids(list), "sound_alarm") {
		t.Error("offered a siren for a detection that is off")
	}
	if list, err = conn.options(t.Context()); err != nil {
		t.Fatal(err)
	}
	if o := findOption(t, list, "vigi/PeopleDetection/sound_alarm_enabled"); o.Label != "Nhận diện người" || o.Value != "false" {
		t.Errorf("siren = %+v", o)
	}
	if strings.Contains(ids(list), "VehicleDetection") {
		t.Error("offered a feature the camera does not have")
	}
}

func TestEventKind(t *testing.T) {
	for _, c := range []struct{ topic, op, name, value, want string }{
		{"tns1:RuleEngine/PeopleDetector/People", "Changed", "IsPeople", "true", "person"},
		{"tns1:RuleEngine/PeopleDetector/People", "Changed", "IsPeople", "false", ""},
		{"tns1:RuleEngine/PeopleDetector/People", "Initialized", "IsPeople", "true", ""},
		{"tns1:RuleEngine/TPSmartEventDetector/TPSmartEvent", "Changed", "IsVehicle", "true", "vehicle"},
		{"tns1:RuleEngine/TPSmartEventDetector/TPSmartEvent", "Changed", "IsPet", "true", "pet"},
		{"tns1:RuleEngine/CellMotionDetector/Motion", "Changed", "IsMotion", "true", "motion"},
		{"tns1:VideoSource/MotionAlarm", "Changed", "State", "1", "motion"},
		{"tns1:RuleEngine/LineDetector/Crossed", "", "ObjectId", "1", "line"},
		{"tns1:RuleEngine/FieldDetector/ObjectsInside", "Changed", "IsInside", "true", "intrusion"},
		{"tns1:Device/HardwareFailure/StorageFailure", "Changed", "Failed", "true", ""},
	} {
		var n node
		if err := xml.Unmarshal([]byte(notification(c.topic, c.op, c.name, c.value)), &n); err != nil {
			t.Fatal(err)
		}
		if got := onvif.EventKind(&n); got != c.want {
			t.Errorf("%s %s %s=%s: %q, want %q", c.topic, c.op, c.name, c.value, got, c.want)
		}
	}
}

func TestPullEvents(t *testing.T) {
	f := newFakeCamera(t, "Generic")
	a := testApp(t)
	if err := a.store.saveCamera(f.camera()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var got []string
	a.pullEvents(ctx, "cam", func(kind string) { got = append(got, kind); cancel() })
	if len(got) != 1 || got[0] != "person" {
		t.Fatalf("events = %v", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if b := f.bodies["PullMessages"]; !strings.Contains(b, `<SubId xmlns="urn:v">7</SubId>`) || !strings.Contains(b, "PullPointSubscription/PullMessagesRequest") {
		t.Errorf("headers missing: %s", b)
	}
	if f.bodies["Unsubscribe"] == "" {
		t.Error("the subscription was left behind")
	}
}

func TestProbeMatch(t *testing.T) {
	got := parseProbeMatches([]byte(`<e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope" xmlns:d="urn:d"><e:Body><d:ProbeMatches><d:ProbeMatch><a:EndpointReference xmlns:a="urn:a"><a:Address>urn:uuid:1</a:Address></a:EndpointReference><d:Scopes>onvif://www.onvif.org/name/Front%20Door onvif://www.onvif.org/hardware/C200</d:Scopes><d:XAddrs>http://[fe80::1]/onvif/device_service http://192.168.1.9:2020/onvif/device_service</d:XAddrs></d:ProbeMatch></d:ProbeMatches></e:Body></e:Envelope>`))
	want := discovered{URL: "http://192.168.1.9:2020/onvif/device_service", Name: "Front Door", Model: "C200", id: "urn:uuid:1"}
	if len(got) != 1 || got[0] != want {
		t.Errorf("got %+v", got)
	}
}

func TestFindServiceByAddressAlone(t *testing.T) {
	f := newFakeCamera(t, "Generic")
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "<html><body>router</body></html>")
	}))
	defer web.Close()
	port := func(s string) string { u, _ := url.Parse(s); return u.Port() }
	defer func(old []string) { onvifPorts = old }(onvifPorts)
	onvifPorts = []string{"1", port(web.URL), port(f.URL)}
	if got, ok := findService(t.Context(), "127.0.0.1"); !ok || got != f.camera().URL {
		t.Errorf("found %q", got)
	}
	if list := scanNetwork(t.Context(), netip.MustParsePrefix("127.0.0.1/32")); len(list) != 1 {
		t.Errorf("scan = %v", list)
	}
	onvifPorts = onvifPorts[:2]
	if got, ok := findService(t.Context(), "127.0.0.1"); ok {
		t.Errorf("took a router for a camera: %q", got)
	}
}

func TestParseNetwork(t *testing.T) {
	for in, want := range map[string]bool{"192.168.1.23/24": true, "10.0.0.0/8": false, "8.8.8.0/24": false, "fd00::/120": false, "x": false, "": false} {
		if _, ok := parseNetwork(in); ok != want {
			t.Errorf("%q: %v", in, ok)
		}
	}
}

func TestBrandOf(t *testing.T) {
	for name, want := range map[string]string{"HIKVISION DS-2CD2143": "hikvision", "ANNKE C800": "annke", "LC": "imou", "Lechange": "imou", "IPC-GK2C-5C0WR": "imou", "DH-IPC-HFW2230SP-S-S2": "dahua", "Dahua": "dahua", "TP-IPC": "tapo",
		"C200": "tapo", "VIGI C340": "vigi", "CS-H6c-R105": "ezviz", "IPC-A43P": "imou", "IPC-HFW2831": "dahua", "Reolink": "other", "": "other"} {
		if got := brandOf(name); got != want {
			t.Errorf("%q: %s, want %s", name, got, want)
		}
	}
}

func TestDeviceURL(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.1.5":                "http://192.168.1.5/onvif/device_service",
		" cam.local:2020 ":           "http://cam.local:2020/onvif/device_service",
		"https://10.0.0.2/onvif/dev": "https://10.0.0.2/onvif/dev",
		"file:///etc/passwd":         "",
		"http://u:p@10.0.0.2":        "",
		"":                           "",
	} {
		if got, _ := deviceURL(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// Computed outside this program from the formula in TP-Link's document.
const vigiExpected = "c39bb2c05e333edc1dcec0d65f3ccd2a64528f78c3d5d7d4d0a79f812181579c"

// The reference side of the HTTP Digest check, written out from RFC 7616.
func httpAuthorizationResponse(user, password, realm, nonce, method, uri, cnonce string) string {
	sum := func(s string) string { return fmt.Sprintf("%x", md5.Sum([]byte(s))) }
	return sum(sum(user+":"+realm+":"+password) + ":" + nonce + ":00000001:" + cnonce + ":auth:" + sum(method+":"+uri))
}

// A camera without ONVIF: the usual paths are tried until one exists, and a refused login ends the search.
func TestFindVideo(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("needs ffprobe")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var mu sync.Mutex
	asked := map[string]bool{}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				in := textproto.NewReader(bufio.NewReader(conn))
				for {
					line, err := in.ReadLine()
					if err != nil {
						return
					}
					header, _ := in.ReadMIMEHeader()
					status := "200 OK\r\nPublic: DESCRIBE"
					if method, rest, _ := strings.Cut(line, " "); method == "DESCRIBE" {
						u, _ := url.Parse(strings.Fields(rest)[0])
						mu.Lock()
						asked[u.Path] = true
						mu.Unlock()
						status = "404 Not Found"
						if u.Path == "/cam/realmonitor" {
							status = "401 Unauthorized\r\nWWW-Authenticate: Basic realm=\"x\""
						}
					}
					fmt.Fprintf(conn, "RTSP/1.0 %s\r\nCSeq: %s\r\n\r\n", status, header.Get("Cseq"))
				}
			}()
		}
	}()
	_, err = findVideo(context.Background(), camera{URL: "rtsp://" + l.Addr().String(), Username: "admin", Password: "wrong"})
	mu.Lock()
	defer mu.Unlock()
	if !errors.Is(err, errCameraAuth) || !asked["/h264/ch1/main/av_stream"] || asked["/onvif1"] {
		t.Errorf("err %v, asked %v", err, asked)
	}
}

func TestNetworksToScan(t *testing.T) {
	for _, c := range []struct {
		client string
		home   []string
		want   string
	}{
		{"192.168.1.50", []string{"192.168.1.3/23"}, "[192.168.0.0/23]"}, // both halves, wherever the person sits
		{"192.168.0.50", []string{"192.168.1.3/23"}, "[192.168.0.0/23]"},
		{"8.8.8.8", []string{"192.168.1.3/23"}, "[192.168.0.0/23]"},
		{"192.168.20.9", []string{"192.168.1.3/23"}, "[192.168.0.0/23 192.168.20.0/24]"},
		{"192.168.1.50", nil, "[192.168.1.0/24]"},
		{"8.8.8.8", nil, "[]"},
	} {
		if got := fmt.Sprint(networksToScan(c.client, c.home)); got != c.want {
			t.Errorf("%s from %s: %s, want %s", c.home, c.client, got, c.want)
		}
	}
}

func TestTilePicture(t *testing.T) {
	small := paint(false) // 640 by 360
	for _, x := range []struct {
		name, source, size string
		picture            []byte
		want               string
		asked              string // where a profile's picture is, by two connections
	}{
		{"light", "src", "<tt:Width>640</tt:Width><tt:Height>360</tt:Height>", small, string(small), "light light"},
		{"useless", "src", "<tt:Width>640</tt:Width><tt:Height>360</tt:Height>", []byte("no picture"), "main", "light main main"},
		{"squeezed", "src", "<tt:Width>704</tt:Width><tt:Height>576</tt:Height>", small, "main", "main main"},
		{"tiny", "src", "<tt:Width>320</tt:Width><tt:Height>180</tt:Height>", small, "main", "main main"},
		{"another lens", "src2", "<tt:Width>640</tt:Width><tt:Height>360</tt:Height>", small, "main", "main main"},
	} {
		f := newFakeCamera(t, "Generic")
		var asked []string
		f.extra = func(w http.ResponseWriter, r *http.Request, body string) bool {
			switch {
			case strings.Contains(body, "<GetProfiles"):
				one := func(token, source, size string) string {
					return `<x:Profiles token="` + token + `"><tt:Name>n</tt:Name><tt:VideoSourceConfiguration token="v"><tt:SourceToken>` + source + `</tt:SourceToken></tt:VideoSourceConfiguration><tt:VideoEncoderConfiguration token="e"><tt:Encoding>H264</tt:Encoding><tt:Resolution>` + size + `</tt:Resolution></tt:VideoEncoderConfiguration></x:Profiles>`
				}
				return soapAnswer(w, "GetProfiles", one("main", "src", "<tt:Width>1920</tt:Width><tt:Height>1080</tt:Height>")+one("light", x.source, x.size))
			case strings.Contains(body, "<GetSnapshotUri"):
				token := "main"
				if strings.Contains(body, ">light<") {
					token = "light"
				}
				asked = append(asked, token)
				return soapAnswer(w, "GetSnapshotUri", `<x:MediaUri><tt:Uri>`+f.URL+`/`+token+`.jpg</tt:Uri></x:MediaUri>`)
			case r.URL.Path == "/light.jpg":
				w.Write(x.picture)
			case r.URL.Path == "/main.jpg":
				io.WriteString(w, "\xff\xd8\xff\xe0 main")
			default:
				return false
			}
			return true
		}
		for range 2 {
			conn := mustOpen(t, f.camera()) // what was learnt outlives the connection
			if data, _, err := conn.tilePicture(t.Context()); err != nil || !strings.Contains(string(data), x.want) {
				t.Errorf("%s: %d bytes, %v", x.name, len(data), err)
			}
		}
		if got := strings.Join(asked, " "); got != x.asked {
			t.Errorf("%s: asked for %s", x.name, got)
		}
	}
}

func TestLightLive(t *testing.T) {
	a, f := testApp(t), newFakeCamera(t, "Generic")
	f.extra = func(w http.ResponseWriter, r *http.Request, body string) bool {
		one := func(token, source string, width, height int) string {
			return fmt.Sprintf(`<x:Profiles token="%s"><tt:Name>n</tt:Name><tt:VideoSourceConfiguration token="v"><tt:SourceToken>%s</tt:SourceToken></tt:VideoSourceConfiguration><tt:VideoEncoderConfiguration token="e"><tt:Encoding>H264</tt:Encoding><tt:Resolution><tt:Width>%d</tt:Width><tt:Height>%d</tt:Height></tt:Resolution></tt:VideoEncoderConfiguration></x:Profiles>`, token, source, width, height)
		}
		return strings.Contains(body, "<GetProfiles") && soapAnswer(w, "GetProfiles", one("main", "src", 1920, 1080)+one("light", "src", 704, 576)+one("other lens", "src2", 640, 360))
	}
	a.store.saveCamera(f.camera())
	p, looks := newPhone(t, a), signedIn(t, a, viewer)
	for want, in := range map[string]map[string]any{"cam/main": {}, "cam/light": {"light": true}, "cam/other lens": {"light": true, "profile": "other lens"}} {
		status, body := p.api("POST", "/api/cameras/cam/live", looks, in)
		var got struct {
			Path string
			Wide bool
		}
		json.Unmarshal([]byte(body), &got)
		a.live.mu.Lock()
		playing := a.live.tickets[strings.Split(got.Path+"//", "/")[2]]
		a.live.mu.Unlock()
		if status != 201 || playing == nil || playing.key != want || !got.Wide {
			t.Errorf("%v: %d %s, want %s", in, status, body, want)
		}
	}
}

func TestSnapshotAddressThatExpires(t *testing.T) {
	f := newFakeCamera(t, "Generic")
	asked := 0
	f.extra = func(w http.ResponseWriter, r *http.Request, body string) bool {
		switch {
		case strings.Contains(body, "<GetSnapshotUri"):
			asked++
			return soapAnswer(w, "GetSnapshotUri", fmt.Sprintf(`<x:MediaUri><tt:Uri>%s/once%d.jpg</tt:Uri></x:MediaUri>`, f.URL, asked))
		case r.URL.Path == fmt.Sprintf("/once%d.jpg", asked):
			io.WriteString(w, "\xff\xd8\xff\xe0 picture")
		case strings.HasPrefix(r.URL.Path, "/once"):
			http.NotFound(w, r)
		default:
			return false
		}
		return true
	}
	conn := mustOpen(t, f.camera())
	for _, want := range []int{1, 1, 3} {
		if want == 3 {
			asked = 2 // the camera forgets the first address
		}
		if data, _, err := conn.snapshot(t.Context()); err != nil || !strings.Contains(string(data), "picture") || asked != want {
			t.Errorf("asked %d times, want %d: %q %v", asked, want, data, err)
		}
	}
}

func TestCameraWithoutPresets(t *testing.T) {
	f := newFakeCamera(t, "LC")
	f.extra = func(w http.ResponseWriter, _ *http.Request, body string) bool {
		if !strings.Contains(body, "<GetPresets") && !strings.Contains(body, "<GetRelayOutputs") {
			return false
		}
		w.WriteHeader(500)
		io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:Receiver</s:Value></s:Code><s:Reason><s:Text>This optional method is not implemented</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`)
		return true
	}
	c := mustOpen(t, f.camera())
	if list, err := c.presets(t.Context()); err != nil || list == nil || len(list) != 0 {
		t.Errorf("presets: %v, %v", list, err)
	}
	if _, err := c.relayOptions(t.Context()); !errors.Is(err, errUnsupported) {
		t.Errorf("relays: %v", err)
	}
}
