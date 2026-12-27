package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUpdateFromTheApp(t *testing.T) {
	a, token, _ := backupHome(t)
	updateDir = t.TempDir()
	t.Cleanup(func() { updateDir = "/update" })
	call := func(method, path string) (int, updateState) {
		r, w := newRequest(method, path, "", token, "")
		a.routes().ServeHTTP(w, r)
		var s updateState
		json.Unmarshal(w.Body.Bytes(), &s)
		return w.Code, s
	}
	tell := func(name, text string) {
		os.MkdirAll(filepath.Join(updateDir, "state"), 0o755)
		if err := os.WriteFile(filepath.Join(updateDir, "state", name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if code, _ := call("POST", "/api/update"); code != http.StatusUnprocessableEntity {
		t.Errorf("updating without the helper: %d", code)
	}
	now := time.Now().Unix()
	tell("versions", fmt.Sprintf("checked=%d\nrunning=abc 100\nlatest=def 200\nchange=Add a=b\nchange=Fix c\n", now))
	os.MkdirAll(filepath.Join(updateDir, "ask"), 0o755)
	_, s := call("GET", "/api/update")
	if !s.Installed || s.Silent || s.Running != 100 || s.Latest != 200 || strings.Join(s.Changes, "|") != "Add a=b|Fix c" || s.Phase != "" {
		t.Errorf("before: %+v", s)
	}
	if s.Version != appVersion || s.Next != "" || len(s.News) != 0 || len(s.Releases) != releasesShown || s.Releases[0].Version != appVersion {
		t.Errorf("a helper that knows no release notes: %+v", s)
	}
	tell("releases", `{"version":"1.2.0","date":"2026-12-27T00:28:00+07:00","title":{"vi":"Cũ","en":"Old"}}
{"version":"99.9.0","date":"2027-01-01T00:00:00+07:00","title":{"vi":"Chín","en":"Nine"},"new":[{"vi":"Một","en":"One"}]}{"version":"99.10.0","date":"2027-01-02T00:00:00+07:00","title":{"vi":"Mười","en":"Ten"}}`)
	_, s = call("GET", "/api/update")
	if s.Next != "99.10.0" || len(s.News) != 2 || s.News[0].Title != "Mười" || s.News[1].New[0] != "Một" {
		t.Errorf("release notes: %+v", s.News)
	}
	r, w := newRequest("GET", "/api/update", "", token, "")
	r.AddCookie(&http.Cookie{Name: languageCookie, Value: "en"})
	a.routes().ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), `"title":"Ten"`) {
		t.Errorf("release notes in English: %s", w.Body)
	}
	a.upgrade = &upgrade{}
	if code, _ := call("POST", "/api/update"); code != http.StatusUnprocessableEntity {
		t.Errorf("updating while a camera gets firmware: %d", code)
	}
	a.upgrade = nil
	if code, _ := call("POST", "/api/update"); code != http.StatusAccepted {
		t.Fatalf("asking: %d", code)
	}
	if _, s := call("GET", "/api/update"); s.Phase != "asked" {
		t.Errorf("asked: %+v", s)
	}
	if list, _ := savedBackups(); len(list) != 1 || list[0].Kind != "undo" {
		t.Errorf("no backup before updating: %v", list)
	}
	if code, _ := call("POST", "/api/update"); code != http.StatusUnprocessableEntity {
		t.Errorf("asking twice: %d", code)
	}
	ask := filepath.Join(updateDir, "ask", "update")
	os.Chtimes(ask, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
	if _, s := call("GET", "/api/update"); s.Phase != "failed" || s.Reason == "" {
		t.Errorf("a helper that is not there: %+v", s)
	}
	os.Remove(ask)
	for status, want := range map[string]string{
		fmt.Sprintf("phase=building\nreason=\nat=%d", now):       "building",
		fmt.Sprintf("phase=building\nreason=\nat=%d", now-12000): "failed",
		fmt.Sprintf("phase=failed\nreason=back\nat=%d", now):     "failed",
		fmt.Sprintf("phase=done\nreason=\nat=%d", now):           "done",
	} {
		tell("status", status)
		if _, s := call("GET", "/api/update"); s.Phase != want || (s.Reason != "") != (want == "failed") {
			t.Errorf("%q: %+v", status, s)
		}
	}
	tell("status", fmt.Sprintf("phase=done\nreason=\nat=%d", now)) // the map above ends anywhere
	tell("versions", fmt.Sprintf("checked=%d\n", now-100_000))
	if _, s := call("GET", "/api/update"); !s.Silent {
		t.Errorf("a helper that stopped: %+v", s)
	}
}
