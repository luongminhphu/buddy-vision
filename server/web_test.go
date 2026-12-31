package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestBrowserSession(t *testing.T) {
	a, idp := testApp(t), newFakeIDP(t)
	a.providers = []*provider{idp.provider("google")}
	a.store.putUser("google", "ba@gmail.com", viewer)
	idp.claims = map[string]any{"sub": "g1", "email": "ba@gmail.com", "email_verified": true}
	p := newPhone(t, a)
	call := func(method, path, site, body string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest(method, p.srv.URL+path, strings.NewReader(body))
		req.Header.Set("Sec-Fetch-Site", site)
		return p.do(req)
	}

	resp, body := p.signInWith(idp, "google", "web")
	if resp.StatusCode != 200 || !strings.Contains(body, "data:image/png;base64,") {
		t.Fatalf("no QR code to enrol with: %d %s", resp.StatusCode, body)
	}
	if resp, _ := call("GET", "/api/session", "same-origin", ""); resp.StatusCode != 401 {
		t.Errorf("signed in before MFA: %d", resp.StatusCode)
	}
	u, _ := a.store.userByID(1)
	resp, _ = p.sendCode(totp(u.TOTPSecret, time.Now().Unix()/30))
	if resp.StatusCode != 303 || resp.Header.Get("Location") != "/" {
		t.Fatalf("not sent to the web app: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookie && (!c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode) {
			t.Errorf("weak session cookie: %+v", c)
		}
	}
	if resp, body := call("GET", "/api/session", "same-origin", ""); resp.StatusCode != 200 || !strings.Contains(body, "ba@gmail.com") {
		t.Errorf("cookie not accepted: %d %s", resp.StatusCode, body)
	}
	if resp, _ := call("GET", "/api/users", "same-origin", ""); resp.StatusCode != 403 {
		t.Errorf("a viewer's cookie opened the user list: %d", resp.StatusCode)
	}

	if resp, _ := call("PUT", "/api/layout", "cross-site", `{}`); resp.StatusCode != 403 {
		t.Errorf("another site changed the layout: %d", resp.StatusCode)
	}
	resp, body = call("PUT", "/api/layout", "same-origin", `{"home":["events","nonsense","events"],"hidden":["home:map","tab:events","tab:evil"],"theme":"dark"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("save layout: %d %s", resp.StatusCode, body)
	}
	got, _ := a.store.layout(1)
	want := layout{Home: []string{"events", "map", "cameras", "assistant"}, Since: 2, Tabs: defaultLayout.Tabs, Hidden: []string{"home:map", "tab:events"},
		Cameras: []string{}, Tile: "large", Theme: "dark", Accent: "blue"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("layout\n got %+v\nwant %+v", got, want)
	}

	old := `"home":["map","assistant","cameras","events"],"theme":"dark"`
	for saved, first := range map[string]string{`{` + old + `}`: "cameras", `{` + old + `,"since":2}`: "assistant"} {
		if err := a.store.saveLayout(1, []byte(saved)); err != nil {
			t.Fatal(err)
		}
		if got, _ := a.store.layout(1); got.Home[1] != first || got.Theme != "dark" {
			t.Errorf("%s: %+v", saved, got)
		}
	}

	for _, c := range []struct{ size, status int }{{256, 200}, {513, 400}} {
		var pic bytes.Buffer
		png.Encode(&pic, image.NewGray(image.Rect(0, 0, c.size, 8)))
		body, _ := json.Marshal(layout{Logo: pic.Bytes()})
		if resp, text := call("PUT", "/api/layout", "same-origin", string(body)); resp.StatusCode != c.status {
			t.Errorf("logo %d px wide: %d %s", c.size, resp.StatusCode, text)
		}
	}
	if got, _ := a.store.layout(1); len(got.Logo) == 0 {
		t.Error("the logo was not kept")
	}

	if resp, _ := call("DELETE", "/api/session", "same-origin", ""); resp.StatusCode != 204 {
		t.Errorf("sign out: %d", resp.StatusCode)
	}
	if resp, _ := call("GET", "/api/layout", "same-origin", ""); resp.StatusCode != 401 {
		t.Errorf("still signed in: %d", resp.StatusCode)
	}
}

func TestWebFiles(t *testing.T) {
	p := newPhone(t, testApp(t))
	req, _ := http.NewRequest("GET", p.srv.URL+"/", nil)
	resp, body := p.do(req)
	if resp.StatusCode != 200 || !strings.Contains(body, "Buddy Vision") || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Errorf("%d %v", resp.StatusCode, resp.Header)
	}
	// not Trim: a version may itself begin or end with a W
	if version := strings.TrimSuffix(strings.TrimPrefix(resp.Header.Get("ETag"), `W/"`), `"`); !strings.Contains(body, `content="`+version+`"`) || !strings.Contains(body, "app.js?"+version) {
		t.Errorf("the page doesn't know its version %s: %s", version, body)
	}
	req.Header.Set("If-None-Match", resp.Header.Get("ETag"))
	if resp, _ := p.do(req); resp.StatusCode != http.StatusNotModified {
		t.Errorf("unchanged files sent again: %d", resp.StatusCode)
	}
}
