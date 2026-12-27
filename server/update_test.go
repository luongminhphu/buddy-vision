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
