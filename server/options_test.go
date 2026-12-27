package main

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestHikvisionOffersWhatTheCameraSaysItCan(t *testing.T) {
	f := newFakeCamera(t, "HIKVISION")
	page := `<ImageChannel><id>1</id><SupplementLight%s><supplementLightMode%s>irLight</supplementLightMode><whiteLightBrightness%s>40</whiteLightBrightness></SupplementLight><ImageFlip><enabled>false</enabled></ImageFlip></ImageChannel>`
	sent := ""
	f.extra = func(w http.ResponseWriter, r *http.Request, body string) bool {
		if !strings.HasPrefix(r.URL.Path, "/ISAPI/Image/") || !f.digestOK(w, r) {
			return strings.HasPrefix(r.URL.Path, "/ISAPI/Image/")
		}
		switch {
		case r.Method == http.MethodPut:
			sent = r.URL.Path + " " + body
		case strings.HasSuffix(r.URL.Path, "/capabilities"):
			fmt.Fprintf(w, page, "", ` opt="irLight,colorVuWhiteLight"`, ` min="0" max="100"`)
		case r.URL.Path == "/ISAPI/Image/channels/1":
			fmt.Fprintf(w, page, "", "", "")
		default:
			http.NotFound(w, r)
		}
		return true
	}
	conn := mustOpen(t, f.camera())
	list, err := conn.options(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var light, bright option
	for _, o := range list {
		switch o.Label {
		case "Loại đèn":
			light = o
		case "Độ sáng đèn trắng":
			bright = o
		case "Giảm nhiễu":
			t.Error("offered a field the camera does not have")
		}
	}
	if light.Kind != "choice" || light.Value != "irLight" || len(light.Choices) != 2 || light.Choices[0].Label != "Hồng ngoại" || bright.Kind != "range" || bright.Max != 100 {
		t.Fatalf("light %+v, brightness %+v", light, bright)
	}
	if err := conn.setOption(t.Context(), admin, light.ID, "colorVuWhiteLight", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent, "SupplementLight ") || !strings.Contains(sent, ">colorVuWhiteLight<") || !strings.Contains(sent, ">40<") || strings.Contains(sent, "ImageFlip") {
		t.Errorf("sent %s", sent)
	}
}

func TestDahuaMore(t *testing.T) {
	f := newFakeCamera(t, "Dahua")
	f.extra = func(w http.ResponseWriter, r *http.Request, _ string) bool {
		switch r.URL.Query().Get("name") {
		case "RecordMode":
			io.WriteString(w, "table.RecordMode[0].Mode=0\r\n")
		case "LeLensMask":
			io.WriteString(w, "table.LeLensMask[0].Enable=false\r\n")
		default:
			return false
		}
		return true
	}
	conn := mustOpen(t, f.camera())
	list, err := conn.options(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if o := findOption(t, list, "dahua/LeLensMask[0].Enable"); o.Kind != "toggle" || o.Group != privateGroup {
		t.Errorf("%+v", o)
	}
	if strings.Contains(ids(list), "VideoWidget") {
		t.Error("offered a table the camera does not have")
	}
	if err := conn.setOption(t.Context(), admin, "dahua/RecordMode[0].Mode", "7", nil); err == nil {
		t.Error("took a value that is not a choice")
	}
	if err := conn.setOption(t.Context(), admin, "dahua/RecordMode[0].Mode", "1", nil); err != nil || !strings.HasSuffix(f.paths[len(f.paths)-1], "RecordMode[0].Mode=1") {
		t.Errorf("%v, sent %s", err, f.paths[len(f.paths)-1])
	}
}

func TestOptionsAreAskedOnce(t *testing.T) {
	c := newFirmwareCamera(t, "Generic")
	b := newFirmwareBench(t, c)
	asked := func() (n int) {
		c.mu.Lock()
		defer c.mu.Unlock()
		n, c.paths = len(c.paths), nil
		return n
	}
	list := func(who role, query string) string {
		t.Helper()
		status, body := b.p.api("GET", "/api/cameras/cam/options"+query, b.tokens[who], nil)
		if status != 200 {
			t.Fatalf("%d %s", status, body)
		}
		return body
	}
	set := func(value, was string) int {
		status, _ := b.p.api("PUT", "/api/cameras/cam/options", b.tokens[admin], map[string]string{"id": "imaging/src/Brightness", "value": value, "was": was})
		return status
	}
	some := list(operator, "")
	all := list(admin, "")
	if strings.Contains(some, "system/reboot") || !strings.Contains(all, "system/reboot") {
		t.Errorf("operator %s\nadmin %s", some, all)
	}
	asked()
	b.a.forget("cam") // as after a restart
	if list(admin, "") != all || list(operator, "") != some || asked() != 0 {
		t.Error("the camera was asked again, or the saved list differs")
	}

	c.mu.Lock()
	c.brightness = "80" // in the maker's app
	c.mu.Unlock()
	if status := set("60", "50"); status != 409 || c.brightness != "80" {
		t.Errorf("an old value was the base for a change: %d, now %s", status, c.brightness)
	}
	if !strings.Contains(list(admin, ""), `"80"`) {
		t.Error("the value was not read again")
	}
	if status := set("60", "80"); status != 204 || !strings.Contains(list(admin, ""), `"60"`) {
		t.Errorf("change: %d", status)
	}
	asked()
	c.mu.Lock()
	c.brightness = "33"
	c.mu.Unlock()
	if !strings.Contains(list(admin, "?scan"), `"33"`) || asked() == 0 {
		t.Error("a new scan did not ask the camera")
	}

	for _, x := range []struct {
		build string
		kept  bool
	}{{"one", false}, {"one", true}, {"two", false}} {
		if err := b.a.store.forgetOldOptions(x.build); err != nil {
			t.Fatal(err)
		}
		if got, _, err := b.a.store.options("cam"); err != nil || (got != nil) != x.kept {
			t.Errorf("build %s: %d options kept, %v", x.build, len(got), err)
		}
		list(admin, "")
	}
	if id, err := thisBuild(); err != nil || len(id) != 64 {
		t.Error(id, err)
	}
}
