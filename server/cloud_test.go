package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClouds plays Google, Microsoft and an S3 storage, each by its own rules.
type fakeClouds struct {
	mu      sync.Mutex
	files   map[string][]byte // by "kind/name", which is the ID too
	started map[string]string // uploads: address to name
	parts   []byte
	refresh string // the only one that Microsoft still takes
	fail    func(r *http.Request) (int, string)
	cut     bool
	asked   []string
}

func newFakeClouds(t *testing.T) *fakeClouds {
	f := &fakeClouds{files: map[string][]byte{}, started: map[string]string{}, refresh: "r1"}
	real := cloudClient
	cloudClient = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		f.serve(w, r)
		res := w.Result()
		res.Request = r
		return res, nil
	})}
	t.Cleanup(func() { cloudClient = real })
	return f
}

func (f *fakeClouds) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	if r.ContentLength > 0 && int64(len(body)) != r.ContentLength {
		w.WriteHeader(400)
		return
	}
	path := r.URL.Host + r.URL.Path
	f.asked = append(f.asked, r.Method+" "+path)
	if f.fail != nil {
		if status, text := f.fail(r); status != 0 {
			w.WriteHeader(status)
			io.WriteString(w, text)
			return
		}
	}
	list := func(kind string, row func(id string, size int) any) []any {
		out := []any{}
		for id, raw := range f.files {
			if name, ok := strings.CutPrefix(id, kind+"/"); ok {
				out = append(out, row(name, len(raw)))
			}
		}
		return out
	}
	keep := func(id string, raw []byte) {
		if f.cut {
			raw = raw[:len(raw)/2]
		}
		f.files[id] = raw
	}
	switch {
	case strings.HasSuffix(path, "/token"):
		form, _ := url.ParseQuery(string(body))
		microsoft := strings.HasPrefix(path, "login.microsoftonline.com/")
		if microsoft && form.Get("grant_type") == "refresh_token" && form.Get("refresh_token") != f.refresh {
			writeJSON(w, 400, map[string]string{"error": "invalid_grant"})
			return
		}
		claims := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"chu@nha.vn"}`))
		out := map[string]any{"access_token": "t", "token_type": "Bearer", "expires_in": 3600, "id_token": "x." + claims + ".y", "refresh_token": "g1", "scope": "openid https://www.googleapis.com/auth/drive.file"}
		if microsoft {
			f.refresh += "+"
			out["refresh_token"] = f.refresh
		}
		writeJSON(w, 200, out)
	case strings.HasPrefix(path, "up.example/"): // where an upload goes, without the token
		if r.Header.Get("Authorization") != "" {
			w.WriteHeader(401)
			return
		}
		name := f.started[r.URL.Path]
		if !strings.HasPrefix(name, "onedrive/") {
			keep(name, body)
			w.WriteHeader(200)
			return
		}
		var from, to, size int
		fmt.Sscanf(r.Header.Get("Content-Range"), "bytes %d-%d/%d", &from, &to, &size)
		if from != len(f.parts) || to-from+1 != len(body) || to+1 < size && len(body)%(320<<10) != 0 {
			w.WriteHeader(416)
			return
		}
		if f.parts = append(f.parts, body...); len(f.parts) < size {
			w.WriteHeader(202)
			return
		}
		keep(name, f.parts)
		f.parts = nil
		w.WriteHeader(201)
	case strings.HasPrefix(path, "bucket.example/"):
		key := strings.TrimPrefix(path, "bucket.example/nha/")
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=key/") {
			w.WriteHeader(403)
			return
		}
		switch r.Method {
		case "PUT":
			keep("s3/"+key, body)
		case "DELETE":
			delete(f.files, "s3/"+key)
			w.WriteHeader(204)
		default:
			if key != "bucket.example/nha" && r.URL.RawQuery == "" {
				w.Write(f.files["s3/"+key])
				return
			}
			io.WriteString(w, `<?xml version="1.0"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
			for _, x := range list("s3", func(id string, size int) any {
				return fmt.Sprintf("<Contents><Key>%s</Key><Size>%d</Size></Contents>", id, size)
			}) {
				io.WriteString(w, x.(string))
			}
			io.WriteString(w, `</ListBucketResult>`)
		}
	case r.Header.Get("Authorization") != "Bearer t":
		w.WriteHeader(401)
	case path == "www.googleapis.com/upload/drive/v3/files":
		var in struct {
			Name    string
			Parents []string
		}
		json.Unmarshal(body, &in)
		if len(in.Parents) != 1 || in.Parents[0] != "folder" {
			w.WriteHeader(400)
			return
		}
		f.started["/g"] = "google/" + in.Name
		w.Header().Set("Location", "https://up.example/g")
	case path == "www.googleapis.com/drive/v3/files" && r.Method == "POST":
		f.files["folder"] = nil
		writeJSON(w, 200, map[string]string{"id": "folder"})
	case path == "www.googleapis.com/drive/v3/files":
		out := []any{}
		if _, made := f.files["folder"]; !strings.Contains(r.URL.Query().Get("q"), "mimeType =") {
			out = list("google", func(id string, size int) any {
				return map[string]string{"id": id, "name": id, "size": fmt.Sprint(size)}
			})
		} else if made {
			out = append(out, map[string]string{"id": "folder", "name": "Buddy Vision"})
		}
		writeJSON(w, 200, map[string]any{"files": out})
	case strings.HasSuffix(path, ":/createUploadSession"):
		name := strings.TrimSuffix(strings.TrimPrefix(path, "graph.microsoft.com/v1.0/me/drive/special/approot:/"), ":/createUploadSession")
		f.started["/m"] = "onedrive/" + name
		writeJSON(w, 200, map[string]string{"uploadUrl": "https://up.example/m"})
	case path == "graph.microsoft.com/v1.0/me/drive/special/approot/children":
		writeJSON(w, 200, map[string]any{"value": list("onedrive", func(id string, size int) any { return map[string]any{"id": id, "name": id, "size": size} })})
	default: // one file
		name := strings.TrimSuffix(path[strings.Index(path, "buddy-vision_"):], "/content")
		id := map[bool]string{true: "google/", false: "onedrive/"}[strings.HasPrefix(path, "www.googleapis.com")] + name
		if r.Method == "DELETE" {
			delete(f.files, id)
			w.WriteHeader(204)
			return
		}
		w.Write(f.files[id])
	}
}

func (f *fakeClouds) names(kind string) (list []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id := range f.files {
		if name, ok := strings.CutPrefix(id, kind+"/"); ok {
			list = append(list, name)
		}
	}
	return list
}

func TestClouds(t *testing.T) {
	const password = "một mật khẩu dài"
	f := newFakeClouds(t)
	a, token, u := backupHome(t)
	a.public = "https://nha.example:1443"
	a.providers = []*provider{signInClient{"google", "123-x.apps.googleusercontent.com", "s", ""}.make(a.public)}
	p := newPhone(t, a)
	code := func(a *app) string { // a code works only once
		a.store.db.Exec(`UPDATE users SET totp_last_step = 1`)
		return totp(u.TOTPSecret, time.Now().Unix()/30)
	}
	call := func(method, path string, in map[string]any) (int, string) {
		t.Helper()
		if in != nil {
			in["code"] = code(a)
		}
		return p.api(method, "/api/backups/clouds"+path, token, in)
	}
	// connect goes through the page of Google or Microsoft.
	connect := func(kind string, in map[string]any) (*http.Response, url.Values) {
		t.Helper()
		status, body := call("POST", "/"+kind+"/connect", in)
		var out struct{ URL string }
		if json.Unmarshal([]byte(body), &out); status != 200 {
			t.Fatalf("%s: %d %s", kind, status, body)
		}
		resp, _ := p.do(must(http.NewRequest("GET", p.srv.URL+out.URL+"&web", nil)))
		at, err := resp.Location()
		if err != nil {
			t.Fatal(err)
		}
		back := at.Query().Get("redirect_uri")
		resp, _ = p.do(must(http.NewRequest("GET", p.srv.URL+strings.TrimPrefix(back, a.public)+"?code=c&state="+at.Query().Get("state"), nil)))
		return resp, at.Query()
	}

	code(a)
	if status, _ := p.api("POST", "/api/backups/clouds/google/connect", token, map[string]string{"code": "000000"}); status != 403 {
		t.Errorf("connected without the code: %d", status)
	}
	if status, _ := call("POST", "", nil); status != 422 {
		t.Errorf("sent to nowhere: %d", status)
	}
	resp, asked := connect("google", map[string]any{})
	if resp.StatusCode != 303 || resp.Header.Get("Location") != "/?saved=cloud#/settings/backup" || strings.Contains(strings.Join(resp.Header.Values("Set-Cookie"), ""), sessionCookie) {
		t.Fatalf("google: %d %v", resp.StatusCode, resp.Header)
	}
	if asked.Get("access_type") != "offline" || !strings.Contains(asked.Get("prompt"), "consent") || strings.Contains(asked.Get("scope"), "auth/drive ") {
		t.Errorf("asked Google for %v", asked)
	}
	if status, _ := call("POST", "/onedrive/connect", map[string]any{"personal": false}); status != 422 {
		t.Errorf("a company's OneDrive without its sign-in: %d", status)
	}
	if resp, _ := connect("onedrive", map[string]any{"personal": true, "clientId": "aaaaaaaa-2222-3333-4444-555555555555", "secret": "s"}); resp.StatusCode != 303 {
		t.Fatalf("onedrive: %d", resp.StatusCode)
	}
	for what, in := range map[string]map[string]any{"no https": {"address": "http://bucket.example", "bucket": "nha"}, "a bad name": {"address": "https://bucket.example", "bucket": "../x"}, "no secret": {"address": "https://bucket.example/nha", "clientId": "key"}} {
		if status, _ := call("POST", "/s3/connect", in); status != 400 {
			t.Errorf("s3, %s: %d", what, status)
		}
	}
	if status, _ := call("POST", "/s3/connect", map[string]any{"address": "https://bucket.example/nha", "clientId": "wrong", "secret": "s"}); status != 422 {
		t.Errorf("s3 with a wrong key: %d", status)
	}
	if status, body := call("POST", "/s3/connect", map[string]any{"address": "https://bucket.example/nha", "clientId": "key", "secret": "very secret"}); status != 204 {
		t.Fatalf("s3: %d %s", status, body)
	}

	// Nothing leaves before there is a password.
	if err := a.sendDue(context.Background(), time.Now()); err != nil || len(f.names("google")) != 0 {
		t.Errorf("sent without a password: %v", err)
	}
	if status, _ := call("PUT", "/password", map[string]any{"password": "ngắn"}); status != 400 {
		t.Error("a short password was taken")
	}
	if status, body := call("PUT", "/password", map[string]any{"password": password}); status != 204 {
		t.Fatalf("password: %d %s", status, body)
	}

	// Each keeps its newest three. What belongs to another home, or to nobody, stays.
	a.store.db.Exec(`UPDATE backup_plan SET keep = 3`)
	kinds := []string{"google", "onedrive", "s3"}
	for _, kind := range kinds {
		for i := range 4 {
			f.files[fmt.Sprintf("%s/buddy-vision_nha.example_2026-01-0%d-030000.bvbackup", kind, i+1)] = []byte("old")
		}
		f.files[kind+"/buddy-vision_khac.example_2020-01-01-030000.bvbackup"] = []byte("theirs")
		f.files[kind+"/buddy-vision_notes.txt"] = []byte("mine")
	}
	if err := a.sendDue(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, kind := range kinds {
		names := strings.Join(f.names(kind), " ")
		if len(f.names(kind)) != 5 || !strings.Contains(names, "khac.example") || !strings.Contains(names, "notes.txt") || strings.Contains(names, "2026-01-02") || !strings.Contains(names, "2026-01-03") {
			t.Errorf("%s has %s", kind, names)
		}
	}
	before := len(f.asked)
	a.sendDue(context.Background(), time.Now())
	if len(f.asked) != before {
		t.Error("sent again on the same day")
	}
	status, body := call("GET", "", nil)
	if status != 200 || strings.Contains(body, "very secret") || strings.Contains(body, "g1") || !strings.Contains(body, `"account":"chu@nha.vn"`) || strings.Contains(body, `"sentAt":0`) {
		t.Errorf("list: %d %s", status, body)
	}

	// A file that arrived in part doesn't count, and pushes nothing out.
	time.Sleep(1100 * time.Millisecond) // names have seconds
	f.cut = true
	count := len(f.names("s3"))
	if status, _ := call("POST", "", nil); status != 204 {
		t.Errorf("send now: %d", status)
	}
	f.cut = false
	if c, _ := a.store.cloud("s3"); c.fault != faultCut || !c.told || len(f.names("s3")) != count {
		t.Errorf("a cut file: %+v", c)
	}
	for status, want := range map[string]cloudFault{"403 accessNotConfigured": faultAPI, "403 storageQuotaExceeded": faultFull, "503 ": faultBusy, "401 ": faultSignIn} {
		f.fail = func(r *http.Request) (int, string) {
			var n int
			var text string
			fmt.Sscan(status, &n, &text)
			if strings.HasSuffix(r.URL.Path, "/token") {
				return 0, ""
			}
			return n, text
		}
		c, _ := a.store.cloud("google")
		if a.sendToClouds(context.Background(), []cloud{c}, password); must(a.store.cloud("google")).fault != want {
			t.Errorf("%s gave %q", status, must(a.store.cloud("google")).fault)
		}
	}
	f.fail = nil
	if status, body := call("POST", "", nil); status != 204 || must(a.store.cloud("google")).fault != "" {
		t.Errorf("after the faults: %d %s", status, body)
	}

	// The machine is gone. A new one with another key needs only the account and the password.
	for _, kind := range kinds {
		b, token, _ := backupHome(t)
		b.store.key = bytes.Repeat([]byte{9}, 32)
		b.store.aead, _ = newAEAD(b.store.key)
		b.public = "https://moi.example"
		b.restart = func() {}
		b.store.db.Exec(`UPDATE users SET totp_enc = NULL, totp_last_step = 0`)
		b.store.saveCamera(camera{ID: "cong", Name: "Khác", URL: "http://other"})
		c := must(a.store.cloud(kind))
		if err := b.store.saveCloud(c); err != nil {
			t.Fatal(err)
		}
		q := newPhone(t, b)
		_, body := q.api("GET", "/api/backups/clouds/"+kind+"/files", token, nil)
		var files []cloudFile
		if json.Unmarshal([]byte(body), &files); len(files) == 0 || files[0].Home != "nha.example" || files[0].Mine {
			t.Fatalf("%s: %s", kind, body)
		}
		send := func(file, password string) (int, string) {
			return q.api("POST", "/api/backups/clouds/"+kind+"/restore", token, map[string]string{"file": file, "password": password})
		}
		if status, _ := send(files[0].ID, ""); status != 400 {
			t.Errorf("%s without a password: %d", kind, status)
		}
		if status, _ := send(files[0].ID, "sai mật khẩu rồi"); status != 422 {
			t.Errorf("%s with a wrong password: %d", kind, status)
		}
		if status, _ := send("../../x", password); status != 422 {
			t.Errorf("%s, another file: %d", kind, status)
		}
		if status, body := send(files[0].ID, password); status != 204 {
			t.Fatalf("%s: %d %s", kind, status, body)
		}
		if got, err := b.store.camera("cong"); err != nil || got.Password != "mật khẩu" {
			t.Errorf("%s: camera %+v %v", kind, got, err)
		}
		if got, err := b.store.cloudPassword(); err != nil || got != password {
			t.Errorf("%s: password %q %v", kind, got, err)
		}
		if list, err := b.store.clouds(); err != nil || len(list) != 3 {
			t.Errorf("%s: %d clouds, %v", kind, len(list), err)
		}
	}
	if status, _ := call("DELETE", "/google", nil); status != 204 || len(f.names("google")) == 0 {
		t.Errorf("disconnect: %d", status)
	}
}

// Going back to an older backup must not bring back a connection that has been renewed since.
func TestRestoreKeepsCloudConnections(t *testing.T) {
	a, _, u := backupHome(t)
	save := func(refresh string) {
		if err := a.store.saveCloud(cloud{kind: "google", account: "x", cloudSettings: cloudSettings{Refresh: refresh}}); err != nil {
			t.Fatal(err)
		}
	}
	save("old")
	var file bytes.Buffer
	if err := a.store.backup(context.Background(), &file, "x"); err != nil {
		t.Fatal(err)
	}
	save("new")
	if err := a.store.restore(context.Background(), &file, "x", u); err != nil {
		t.Fatal(err)
	}
	if c, err := a.store.cloud("google"); err != nil || c.Refresh != "new" {
		t.Errorf("%+v %v", c, err)
	}
}

// The example in Amazon's own description of Signature Version 4, "GET Bucket (List Objects)".
func TestS3Signature(t *testing.T) {
	req := must(http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J", nil))
	signS3(req, "AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", s3Empty, time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC))
	if got := req.Header.Get("Authorization"); !strings.HasSuffix(got, "Signature=34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7") {
		t.Error(got)
	}
	for host, want := range map[string]string{"x.r2.cloudflarestorage.com": "auto", "s3.us-west-004.backblazeb2.com": "us-west-004", "s3.ap-southeast-1.amazonaws.com": "ap-southeast-1", "s3.amazonaws.com": "us-east-1", "kho.example": "us-east-1"} {
		if got := regionOf(host); got != want {
			t.Errorf("%s is in %s", host, got)
		}
	}
}
