package main

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"golang.org/x/oauth2"
)

// testStore gives each test its own schema in the database that BV_TEST_DATABASE_URL names.
func testStore(t *testing.T) *store {
	t.Helper()
	address := cmp.Or(os.Getenv("BV_TEST_DATABASE_URL"), "postgres://postgres:test@127.0.0.1:5432/postgres")
	db, err := sql.Open("pgx", address)
	if err != nil {
		t.Fatal(err)
	}
	schema := "t" + strings.ToLower(rand.Text())
	if _, err := db.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatalf("the tests need PostgreSQL, see README: %v", err)
	}
	t.Cleanup(func() { db.Exec("DROP SCHEMA " + schema + " CASCADE"); db.Close() })
	u, _ := url.Parse(address)
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	st, err := openStore(u.String(), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.db.Close() })
	return st
}

func testApp(t *testing.T) *app {
	t.Helper()
	st := testStore(t)
	a := &app{store: st, pair: &pair{}, auth: newAuth(), conns: map[string]cachedConn{}, missed: map[string]int{}, channelNews: map[string]channelNews{}, silent: map[string]string{}, shots: map[string]*shot{}, rain: map[int64]*rainWatch{}, shrinking: make(chan struct{}, 2), learning: make(chan struct{}, 1), learned: map[string]sunView{}, openFaces: openFaces, lenses: make(chan struct{}, 1), live: newLiveManager()}
	t.Cleanup(a.live.close)
	return a
}

// fakeIDP is an OpenID provider that signs whatever claims the test sets.
type fakeIDP struct {
	*httptest.Server
	claims map[string]any
	nonce  string
}

func newFakeIDP(t *testing.T) *fakeIDP {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	idp := &fakeIDP{}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"issuer": idp.URL, "authorization_endpoint": idp.URL + "/authorize", "token_endpoint": idp.URL + "/token",
			"jwks_uri": idp.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key.Public(), KeyID: "k", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		claims := map[string]any{"iss": idp.URL, "aud": "client", "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(), "nonce": idp.nonce}
		for k, v := range idp.claims {
			claims[k] = v
		}
		raw, _ := json.Marshal(claims)
		sig, _ := signer.Sign(raw)
		token, _ := sig.CompactSerialize()
		writeJSON(w, 200, map[string]any{"access_token": "x", "token_type": "Bearer", "id_token": token})
	})
	idp.Server = httptest.NewServer(mux)
	t.Cleanup(idp.Close)
	return idp
}

func (f *fakeIDP) provider(id string) *provider {
	return &provider{ID: id, Name: id, issuer: f.URL, oauth: oauth2.Config{ClientID: "client", RedirectURL: "https://bv.example/auth/" + id + "/callback", Scopes: []string{"openid"}}}
}

// phone is the app plus its sign-in browser.
type phone struct {
	t        *testing.T
	srv      *httptest.Server
	browser  *http.Client
	verifier string
}

func newPhone(t *testing.T, a *app) *phone {
	srv := httptest.NewTLSServer(a.routes())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	c := srv.Client()
	c.Jar = jar
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &phone{t, srv, c, rand.Text()}
}

func (p *phone) do(req *http.Request) (*http.Response, string) {
	p.t.Helper()
	resp, err := p.browser.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

// signIn goes through the provider and returns the page or redirect that follows.
func (p *phone) signIn(idp *fakeIDP, id string) (*http.Response, string) {
	p.t.Helper()
	sum := sha256.Sum256([]byte(p.verifier))
	return p.signInWith(idp, id, "challenge="+base64.RawURLEncoding.EncodeToString(sum[:]))
}

func (p *phone) signInWith(idp *fakeIDP, id, query string) (*http.Response, string) {
	p.t.Helper()
	req, _ := http.NewRequest("GET", p.srv.URL+"/auth/"+id+"/start?"+query, nil)
	resp, body := p.do(req)
	loc, err := resp.Location()
	if err != nil {
		p.t.Fatalf("start: %d %s", resp.StatusCode, body)
	}
	if loc.Query().Get("code_challenge") == "" {
		p.t.Error("no PKCE towards the provider")
	}
	idp.nonce = loc.Query().Get("nonce")
	req, _ = http.NewRequest("GET", p.srv.URL+"/auth/"+id+"/callback?code=c&state="+loc.Query().Get("state"), nil)
	return p.do(req)
}

func (p *phone) sendCode(code string) (*http.Response, string) {
	p.t.Helper()
	req, _ := http.NewRequest("POST", p.srv.URL+"/auth/code", strings.NewReader(url.Values{"code": {code}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return p.do(req)
}

func (p *phone) api(method, path, token string, in any) (int, string) {
	p.t.Helper()
	raw, _ := json.Marshal(in)
	req, _ := http.NewRequest(method, p.srv.URL+path, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, body := p.do(req)
	return resp.StatusCode, body
}

func (p *phone) redeem(resp *http.Response) (int, string) {
	p.t.Helper()
	loc := resp.Header.Get("Location")
	code, ok := strings.CutPrefix(loc, appCallback+"?code=")
	if !ok {
		p.t.Fatalf("not sent back to the app: %d %q", resp.StatusCode, loc)
	}
	status, body := p.api("POST", "/api/session", "", map[string]string{"code": code, "verifier": p.verifier})
	var out struct{ Token string }
	json.Unmarshal([]byte(body), &out)
	return status, out.Token
}

func TestGoogleSignInNeedsMembershipAndMFA(t *testing.T) {
	a, idp := testApp(t), newFakeIDP(t)
	a.providers = []*provider{idp.provider("google")}
	p := newPhone(t, a)
	idp.claims = map[string]any{"sub": "g1", "email": "An@Gmail.com", "email_verified": true, "amr": []string{"mfa"}}

	if resp, body := p.signIn(idp, "google"); resp.StatusCode != 403 || !strings.Contains(body, "an@gmail.com") {
		t.Fatalf("stranger got %d", resp.StatusCode)
	}
	a.store.putUser("google", "an@gmail.com", viewer)

	idp.claims["email_verified"] = false
	if resp, _ := p.signIn(idp, "google"); resp.StatusCode != 403 {
		t.Errorf("unverified email got %d", resp.StatusCode)
	}
	idp.claims["email_verified"] = true

	resp, body := p.signIn(idp, "google")
	if resp.StatusCode != 200 || !strings.Contains(body, "otpauth://totp/") {
		t.Fatalf("expected MFA enrolment, got %d %s", resp.StatusCode, body)
	}
	u, err := a.store.signIn("google", "an@gmail.com", "g1", "x")
	if err != nil {
		t.Fatal(err)
	}
	code := totp(u.TOTPSecret, time.Now().Unix()/30)
	if resp, _ := p.sendCode("000000x"); resp.StatusCode != 401 {
		t.Errorf("wrong code got %d", resp.StatusCode)
	}
	resp, _ = p.sendCode(code)
	status, token := p.redeem(resp)
	if status != 201 {
		t.Fatalf("session: %d", status)
	}
	if status, _ := p.redeem(resp); status != 401 {
		t.Errorf("one-time code worked twice: %d", status)
	}
	if status, _ := p.api("GET", "/api/cameras", token, nil); status != 200 {
		t.Errorf("cameras: %d", status)
	}

	// The next sign-in does not show the secret again, and a used code is refused.
	if _, body := p.signIn(idp, "google"); strings.Contains(body, "otpauth") {
		t.Error("secret shown after enrolment")
	}
	if resp, _ := p.sendCode(code); resp.StatusCode != 401 {
		t.Errorf("replayed code got %d", resp.StatusCode)
	}
	for range maxCodeFailures {
		resp, _ = p.sendCode("111111")
	}
	if resp.StatusCode != 429 {
		t.Errorf("guessing is not limited: %d", resp.StatusCode)
	}

	// Another account that later owns the same address does not inherit access.
	idp.claims["sub"] = "g2"
	if resp, _ := p.signIn(idp, "google"); resp.StatusCode != 403 {
		t.Errorf("recycled address got %d", resp.StatusCode)
	}

	a.store.deleteUser(u.ID)
	if status, _ := p.api("GET", "/api/cameras", token, nil); status != 401 {
		t.Errorf("removed person still signed in: %d", status)
	}
}

func TestEntraMFAClaim(t *testing.T) {
	a, idp := testApp(t), newFakeIDP(t)
	a.providers = []*provider{idp.provider("entra")}
	oid := "00000000-1111-2222-3333-444444444444"
	a.store.putUser("entra", oid, admin)
	p := newPhone(t, a)
	idp.claims = map[string]any{"sub": "e1", "oid": oid, "preferred_username": "an@corp.vn", "amr": []string{"pwd"}}
	if resp, body := p.signIn(idp, "entra"); resp.StatusCode != 200 || !strings.Contains(body, "otpauth") {
		t.Errorf("password only: %d", resp.StatusCode)
	}
	idp.claims["amr"] = []string{"pwd", "mfa"}
	resp, _ := p.signIn(idp, "entra")
	if status, _ := p.redeem(resp); status != 201 {
		t.Errorf("MFA done at Entra: %d", status)
	}
}

func TestLoginIsBoundToBrowserAndPhone(t *testing.T) {
	a, idp := testApp(t), newFakeIDP(t)
	a.providers = []*provider{idp.provider("entra")}
	oid := "00000000-1111-2222-3333-444444444444"
	a.store.putUser("entra", oid, admin)
	idp.claims = map[string]any{"sub": "e1", "oid": oid, "amr": []string{"mfa"}}

	p := newPhone(t, a)
	resp, _ := p.signIn(idp, "entra")
	p.verifier = "stolen code, other phone"
	if status, _ := p.redeem(resp); status != 401 {
		t.Errorf("code worked on another phone: %d", status)
	}
	req, _ := http.NewRequest("GET", p.srv.URL+"/auth/entra/callback?code=c&state=x", nil)
	if resp, _ := p.do(req); resp.StatusCode != 400 {
		t.Errorf("callback without a login: %d", resp.StatusCode)
	}
	if resp, _ := p.sendCode("123456"); resp.StatusCode != 400 {
		t.Errorf("code without a login: %d", resp.StatusCode)
	}
}

func TestTOTPReferenceValue(t *testing.T) {
	// RFC 6238 appendix B, SHA-1, last six digits.
	if got := totp([]byte("12345678901234567890"), 1111111109/30); got != "081804" {
		t.Errorf("got %s", got)
	}
}

func TestRoles(t *testing.T) {
	a, f := testApp(t), newFakeCamera(t, "Generic")
	a.store.saveCamera(f.camera())
	a.admins = []string{"google:boss@gmail.com"}
	tokens := map[role]string{}
	for _, m := range []struct {
		email string
		role  role
	}{{"boss@gmail.com", admin}, {"op@gmail.com", operator}, {"view@gmail.com", viewer}} {
		a.store.putUser("google", m.email, m.role)
		u, err := a.store.signIn("google", m.email, m.email, m.email)
		if err != nil {
			t.Fatal(err)
		}
		tokens[m.role], _ = a.store.createSession(u.ID)
	}
	p := newPhone(t, a)
	brightness := map[string]string{"id": "imaging/src/Brightness", "value": "20"}
	for _, c := range []struct {
		method, path                    string
		in                              any
		none, viewer, operator, adminOK int
	}{
		{"GET", "/api/cameras", nil, 401, 200, 200, 200},
		{"GET", "/api/cameras/cam", nil, 401, 200, 200, 200},
		{"GET", "/api/cameras/cam/snapshot", nil, 401, 200, 200, 200},
		{"POST", "/api/cameras/cam/warm", nil, 401, 204, 204, 204},
		{"POST", "/api/cameras/cam/live", map[string]string{}, 401, 201, 201, 201},
		{"GET", "/api/events", nil, 401, 200, 200, 200},
		{"GET", "/api/map", nil, 401, 200, 200, 200},
		{"GET", "/api/questions", nil, 401, 200, 200, 200},
		{"POST", "/api/ask", map[string]string{"text": "x"}, 401, 403, 422, 422}, // no AI in this test
		{"GET", "/api/brands", nil, 401, 403, 403, 200},
		{"PUT", "/api/map", houseMap{}, 401, 403, 403, 204},
		{"POST", "/api/questions", map[string]any{"text": "x", "everyMinutes": 1}, 401, 403, 403, 400},
		{"POST", "/api/questions", map[string]any{"text": "x", "everyMinutes": 15}, 401, 403, 403, 201},
		{"DELETE", "/api/questions/1", nil, 401, 403, 403, 204},
		{"POST", "/api/cameras/cam/move", map[string]float64{"pan": 0.1}, 401, 403, 204, 204},
		{"POST", "/api/cameras/cam/move", map[string]float64{"pan": 3}, 401, 403, 400, 400},
		{"GET", "/api/cameras/cam/presets", nil, 401, 403, 200, 200},
		{"GET", "/api/cameras/cam/options", nil, 401, 403, 200, 200},
		{"PUT", "/api/cameras/cam/options", brightness, 401, 403, 204, 204},
		{"PUT", "/api/cameras/cam/options", map[string]string{"id": "system/reboot", "value": "reboot"}, 401, 403, 404, 204},
		{"POST", "/api/cameras", map[string]string{"name": "x", "url": "file:///x"}, 401, 403, 403, 400},
		{"POST", "/api/cameras", map[string]string{"name": "x", "url": f.URL + "/onvif/device_service"}, 401, 403, 403, 400},
		{"PUT", "/api/cameras/cam", map[string]string{"name": "Cổng sau", "url": f.URL, "username": "admin"}, 401, 403, 403, 200},
		{"GET", "/api/users", nil, 401, 403, 403, 200},
		{"POST", "/api/users", map[string]string{"provider": "google", "principal": "New@gmail.com", "role": "viewer"}, 401, 403, 403, 201},
		{"POST", "/api/users", map[string]string{"provider": "google", "principal": "n@gmail.com", "role": "root"}, 401, 403, 403, 400},
		{"POST", "/api/users", map[string]string{"provider": "entra", "principal": "n@corp.vn", "role": "viewer"}, 401, 403, 403, 400},
		{"PUT", "/api/users/1", map[string]string{"role": "viewer"}, 401, 403, 403, 403}, // boss is in BV_ADMINS
		{"DELETE", "/api/users/1", nil, 401, 403, 403, 403},
		{"PUT", "/api/users/3", map[string]string{"role": "operator"}, 401, 403, 403, 204},
		{"DELETE", "/api/cameras/cam", nil, 401, 403, 403, 204},
	} {
		for _, who := range []struct {
			token string
			want  int
		}{{"nonsense", c.none}, {tokens[viewer], c.viewer}, {tokens[operator], c.operator}, {tokens[admin], c.adminOK}} {
			if got, body := p.api(c.method, c.path, who.token, c.in); got != who.want {
				t.Errorf("%s %s %v: %d, want %d (%s)", c.method, c.path, c.in, got, who.want, body)
			}
		}
	}
	// The change above applies to a session that is already open.
	if u, err := a.store.sessionUser(hashToken(tokens[viewer])); err != nil || u.Role != operator {
		t.Errorf("role after change: %v %v", u.Role, err)
	}
}

func TestCameraSecretsStayHidden(t *testing.T) {
	a := testApp(t)
	a.store.saveCamera(camera{ID: "c", Name: "n", URL: "http://192.168.1.5/", Username: "root", Password: "hunter2"})
	var raw []byte
	a.store.db.QueryRow(`SELECT password_enc FROM cameras`).Scan(&raw)
	if len(raw) == 0 || bytes.Contains(raw, []byte("hunter2")) {
		t.Error("password is stored in the clear")
	}
	list, _ := a.store.cameras()
	out, _ := json.Marshal(list[0].forRole(operator))
	if s := string(out); strings.Contains(s, "192.168") || strings.Contains(s, "root") {
		t.Errorf("operator sees %s", s)
	}
}

// A saved password must not be sent to whatever address an edit names.
func TestSavedPasswordStaysWithItsHost(t *testing.T) {
	a := testApp(t)
	asked := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked = true }))
	defer other.Close()
	if err := a.store.saveCamera(camera{ID: "cam", Name: "Cổng", URL: "http://192.0.2.1/onvif", Username: "admin", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	body := strings.NewReader(`{"name":"Cổng","url":"` + other.URL + `","username":"admin"}`)
	r := httptest.NewRequest("PUT", "/api/cameras/cam", body)
	r.SetPathValue("id", "cam")
	err := a.saveCamera(httptest.NewRecorder(), &request{Request: r})
	if err == nil || !strings.Contains(err.Error(), "mật khẩu") || asked {
		t.Errorf("got %v, other host asked: %v", err, asked)
	}
}

func TestFFmpegWordsHideThePassword(t *testing.T) {
	if got := lastWords("open rtsp://admin:secret@10.0.0.9/live: refused", 30); strings.Contains(got, "secret") || strings.Contains(got, "ret@") {
		t.Errorf("logged %q", got)
	}
}

func TestEmailSignIn(t *testing.T) {
	a := testApp(t)
	a.providers = []*provider{{ID: "email", Name: "email"}}
	sent := make(chan string, 10)
	a.sendMail = func(to, code, _ string) error { sent <- to + " " + code; return nil }
	a.store.putUser("email", "an@example.com", viewer)
	p := newPhone(t, a)
	post := func(path, field, value string) (*http.Response, string) {
		req, _ := http.NewRequest("POST", p.srv.URL+path, strings.NewReader(url.Values{field: {value}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return p.do(req)
	}
	start := func() {
		sum := sha256.Sum256([]byte(p.verifier))
		req, _ := http.NewRequest("GET", p.srv.URL+"/auth/email/start?challenge="+base64.RawURLEncoding.EncodeToString(sum[:]), nil)
		if resp, body := p.do(req); resp.StatusCode != 200 || !strings.Contains(body, `type="email"`) {
			t.Fatalf("start: %d %s", resp.StatusCode, body)
		}
	}
	if resp, _ := post("/auth/email/send", "email", "an@example.com"); resp.StatusCode != 400 {
		t.Errorf("a code without a sign-in: %d", resp.StatusCode)
	}

	start()
	_, stranger := post("/auth/email/send", "email", "la@example.com")
	start()
	_, member := post("/auth/email/send", "email", " An@Example.com ")
	if strings.ReplaceAll(stranger, "la@", "an@") != member {
		t.Error("the page tells strangers and members apart")
	}
	mail := <-sent
	code, ok := strings.CutPrefix(mail, "an@example.com ")
	if !ok || len(sent) > 0 || len(code) != 8 {
		t.Fatalf("mail went to %q", mail)
	}
	if resp, _ := p.sendCode(code); resp.StatusCode != 400 {
		t.Errorf("the mailed code passed for the authenticator: %d", resp.StatusCode)
	}
	if resp, _ := post("/auth/email/code", "code", code+"0"); resp.StatusCode != 401 {
		t.Errorf("wrong code: %d", resp.StatusCode)
	}
	if resp, body := post("/auth/email/code", "code", code); resp.StatusCode != 200 || !strings.Contains(body, "otpauth://totp/") {
		t.Fatalf("expected MFA enrolment, got %d %s", resp.StatusCode, body)
	}
	u, err := a.store.signIn("email", "an@example.com", "an@example.com", "an@example.com")
	if err != nil {
		t.Fatal(err)
	}
	resp, _ := p.sendCode(totp(u.TOTPSecret, time.Now().Unix()/30))
	if status, token := p.redeem(resp); status != 201 || token == "" {
		t.Errorf("no session: %d", status)
	}

	start()
	post("/auth/email/send", "email", "an@example.com")
	code = strings.TrimPrefix(<-sent, "an@example.com ")
	for range maxMailGuesses {
		post("/auth/email/code", "code", "x")
	}
	if resp, _ := post("/auth/email/code", "code", code); resp.StatusCode != 429 {
		t.Errorf("right code after too many guesses: %d", resp.StatusCode)
	}
	for range 2 * maxMails {
		post("/auth/email/send", "email", "an@example.com")
	}
	time.Sleep(50 * time.Millisecond)
	if len(sent) != maxMails-2 {
		t.Errorf("%d more mails, want %d", len(sent), maxMails-2)
	}
	a.auth.mu.Lock()
	defer a.auth.mu.Unlock()
	for _, l := range a.auth.logins {
		if l.emailCode != "" && l.user == nil {
			t.Error("a code that was never mailed can be guessed")
		}
	}
}

// The server may stand on the internet, so a new route must not forget to ask who is calling.
func TestNothingAnswersStrangers(t *testing.T) {
	a := testApp(t)
	p := newPhone(t, a)
	source, err := os.ReadFile("http.go")
	if err != nil {
		t.Fatal(err)
	}
	routes := regexp.MustCompile(`"(GET|POST|PUT|DELETE) (/api/[^"]+)", (?:viewer|operator|admin),`).FindAllStringSubmatch(string(source), -1)
	if len(routes) < 60 {
		t.Fatalf("only %d routes found", len(routes))
	}
	for _, r := range routes {
		path := regexp.MustCompile(`\{\w+\}`).ReplaceAllString(r[2], "1")
		if status, body := p.api(r[1], path, "", nil); status != 401 {
			t.Errorf("%s %s without a session: %d %v", r[1], path, status, body)
		}
	}
	for _, path := range regexp.MustCompile(`mux\.Handle(?:Func)?\("([^"]+)"`).FindAllStringSubmatch(string(source), -1) {
		if method, route, _ := strings.Cut(path[1], " "); strings.HasPrefix(route, "/mcp") {
			for _, key := range []string{"", "bvd_", "x"} {
				if status, body := p.api(method, route, key, nil); status != 401 {
					t.Errorf("%s with the key %q: %d %v", path[1], key, status, body)
				}
			}
			continue
		}
		if method, route, _ := strings.Cut(path[1], " "); strings.HasPrefix(route, "/spoke") || strings.HasPrefix(route, "/hub/") && route != "/hub/state" { // a code or a spoke's key opens these
			if status, body := p.api(method, regexp.MustCompile(`\{\w+\}`).ReplaceAllString(route, "x"), "x", map[string]string{"code": "x"}); status != 404 && status != 410 {
				t.Errorf("%s with a wrong key: %d %v", path[1], status, body)
			}
			continue
		}
		if method, route, _ := strings.Cut(path[1], " "); strings.HasPrefix(route, "/imou/") { // the key Imou was given opens it
			if status, body := p.api(method, "/imou/x", "", nil); status != 404 {
				t.Errorf("%s with a wrong key: %d %v", path[1], status, body)
			}
			continue
		}
		if !slices.Contains([]string{"GET /healthz", "GET /api/info", "GET /hub/state", "GET /auth/{provider}/start", "GET /auth/{provider}/callback", "POST /auth/code",
			"POST /auth/email/send", "POST /auth/email/code", "POST /auth/passkey/check", "POST /api/session", "POST /api/language", "GET /live/{ticket}/{file}", "GET /"}, path[1]) {
			t.Errorf("%s is open to everyone: is that meant?", path[1])
		}
	}
}

func newRequest(method, path, body, token, kind string) (*http.Request, *httptest.ResponseRecorder) {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	if kind != "" {
		r.Header.Set("Content-Type", kind)
	}
	return r, httptest.NewRecorder()
}
