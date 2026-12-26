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
	if err := conn.setOption(t.Context(), admin, light.ID, "colorVuWhiteLight"); err != nil {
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
	if err := conn.setOption(t.Context(), admin, "dahua/RecordMode[0].Mode", "7"); err == nil {
		t.Error("took a value that is not a choice")
	}
	if err := conn.setOption(t.Context(), admin, "dahua/RecordMode[0].Mode", "1"); err != nil || !strings.HasSuffix(f.paths[len(f.paths)-1], "RecordMode[0].Mode=1") {
		t.Errorf("%v, sent %s", err, f.paths[len(f.paths)-1])
	}
}
