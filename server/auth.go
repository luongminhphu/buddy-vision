package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-webauthn/webauthn/webauthn"
	"golang.org/x/oauth2"
	"rsc.io/qr"
)

const (
	loginTTL        = 10 * time.Minute
	appCallback     = "buddyvision://auth"
	maxCodeFailures = 5
	maxLogins       = 10_000
	maxAsks         = 30 // per person in failureWindow
	failureWindow   = 15 * time.Minute
)

type provider struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	issuer string
	oauth  oauth2.Config

	mu   sync.Mutex
	oidc *oidc.Provider
}

// connect fetches the provider's metadata on first use, so the server starts without internet.
func (p *provider) connect(ctx context.Context) (*oidc.Provider, *oauth2.Config, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.oidc == nil {
		// The key set keeps this context, so it must outlive the request.
		found, err := oidc.NewProvider(context.WithoutCancel(ctx), p.issuer)
		if err != nil {
			return nil, nil, err
		}
		p.oidc = found
		p.oauth.Endpoint = found.Endpoint()
	}
	return p.oidc, &p.oauth, nil
}

// login is one sign-in in progress. It lives in memory: a restart only means signing in again.
type login struct {
	provider               *provider
	state, nonce, verifier string
	challenge              string // from the app; binds the final code to the phone that asked
	web                    bool   // started in a browser, which ends with a cookie instead of a code
	email, emailCode       string // sign-in by email: where the code went, and the code
	guesses                int
	passkey                *webauthn.SessionData // what the browser was asked to sign
	user                   *user                 // set once the provider has confirmed who this is
	trial                  *trial                // set when an admin tries new sign-in settings
	cloud                  *cloudTrial           // set when an admin connects a cloud for backups, which signs nobody in
	expires                time.Time
}

type auth struct {
	mu       sync.Mutex
	logins   map[string]*login // by cookie
	codes    map[string]*login // by one-time code, after MFA
	trials   map[string]*login // by one-time code: new sign-in settings or a cloud, not saved yet
	failures map[int64][]time.Time
	mails    map[string][]time.Time          // codes sent, by member's address
	asks     map[int64][]time.Time           // questions and searches that cost money, by person
	adding   map[int64]*webauthn.SessionData // passkeys being made, by person
}

func newAuth() *auth {
	return &auth{logins: map[string]*login{}, codes: map[string]*login{}, trials: map[string]*login{}, failures: map[int64][]time.Time{}, mails: map[string][]time.Time{}, asks: map[int64][]time.Time{}, adding: map[int64]*webauthn.SessionData{}}
}

func (a *auth) add(m map[string]*login, l *login) string {
	key := rand.Text()
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, old := range m {
		if time.Now().After(old.expires) {
			delete(m, k)
		}
	}
	if len(m) >= maxLogins {
		for k := range m { // anyone may start a sign-in, so a flood pushes out others instead of filling the memory
			delete(m, k)
			break
		}
	}
	m[key] = l
	return key
}

func (a *auth) find(m map[string]*login, key string, take bool) *login {
	a.mu.Lock()
	defer a.mu.Unlock()
	l := m[key]
	if l == nil || time.Now().After(l.expires) {
		return nil
	}
	if take {
		delete(m, key)
	}
	return l
}

// tryCode counts an attempt before it is checked, so parallel guesses cannot pass the limit.
func (a *auth) tryCode(userID int64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return allow(a.failures, userID, maxCodeFailures)
}

func (a *auth) mayMail(to string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return allow(a.mails, to, maxMails)
}

// mayAsk limits what one person can spend on the AI. The reminders have limits of their own.
func (a *auth) mayAsk(userID int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !allow(a.asks, userID, maxAsks) {
		return apiError{http.StatusTooManyRequests, "busy", "Bạn đã hỏi nhiều lần liên tiếp. Hãy thử lại sau ít phút."}
	}
	return nil
}

// allow counts one more try and reports false once max were made within failureWindow.
func allow[K comparable](tries map[K][]time.Time, key K, max int) bool {
	recent := slices.DeleteFunc(tries[key], func(t time.Time) bool { return time.Since(t) > failureWindow })
	ok := len(recent) < max
	if ok {
		recent = append(recent, time.Now())
	}
	tries[key] = recent
	return ok
}

func (a *auth) codeAccepted(userID int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.failures, userID)
}

const (
	loginCookie   = "__Host-bv_login"
	sessionCookie = "__Host-bv_session"
)

func setSessionCookie(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: token, Path: "/", Secure: true, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

func (a *app) loginFromCookie(r *http.Request) (*login, string) {
	c, err := r.Cookie(loginCookie)
	if err != nil {
		return nil, ""
	}
	return a.auth.find(a.auth.logins, c.Value, false), c.Value
}

func (a *app) startLogin(w http.ResponseWriter, r *http.Request) {
	if lang := r.URL.Query().Get("lang"); lang == "vi" || lang == "en" { // the iPhone app can't set a cookie in the browser it opens
		setLanguageCookie(w, lang)
		if rec, ok := w.(*statusRecorder); ok {
			rec.language = lang
		}
	}
	if key := r.URL.Query().Get("try"); key != "" {
		a.startTrial(w, r, key)
		return
	}
	ways := a.signIns()
	i := slices.IndexFunc(ways, func(p *provider) bool { return p.ID == r.PathValue("provider") })
	challenge, web := r.URL.Query().Get("challenge"), r.URL.Query().Has("web")
	if raw, err := base64.RawURLEncoding.DecodeString(challenge); i < 0 || !web && (err != nil || len(raw) != sha256.Size) {
		loginPage(w, http.StatusBadRequest, page{Error: "Yêu cầu đăng nhập không hợp lệ. Hãy mở lại."})
		return
	}
	p := ways[i]
	var cfg *oauth2.Config
	if p.oauth.ClientID != "" { // email and passkeys are checked here, not at a provider
		var err error
		if _, cfg, err = p.connect(r.Context()); err != nil {
			slog.Error("identity provider unreachable", "provider", p.ID, "err", err)
			loginPage(w, http.StatusBadGateway, page{Error: "Máy chủ chưa kết nối được tới " + p.Name + ". Hãy thử lại sau."})
			return
		}
	}
	l := &login{provider: p, state: rand.Text(), nonce: rand.Text(), verifier: oauth2.GenerateVerifier(),
		challenge: challenge, web: web, expires: time.Now().Add(loginTTL)}
	http.SetCookie(w, &http.Cookie{Name: loginCookie, Value: a.auth.add(a.auth.logins, l), Path: "/", Secure: true,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: int(loginTTL.Seconds())})
	if p.ID == "passkey" {
		a.askPasskey(w, l)
		return
	}
	if cfg == nil {
		loginPage(w, http.StatusOK, page{AskEmail: true})
		return
	}
	askProvider(w, r, cfg, l)
}

// startTrial begins a sign-in with settings that an admin has just entered.
func (a *app) startTrial(w http.ResponseWriter, r *http.Request, key string) {
	l := a.auth.find(a.auth.trials, key, true)
	if l == nil || l.provider.ID != r.PathValue("provider") {
		loginPage(w, http.StatusBadRequest, page{Error: "Yêu cầu đăng nhập không hợp lệ. Hãy mở lại."})
		return
	}
	cfg := &l.provider.oauth
	if l.cloud == nil {
		var err error
		if _, cfg, err = l.provider.connect(r.Context()); err != nil {
			loginPage(w, http.StatusBadGateway, page{Error: "Máy chủ chưa kết nối được tới " + l.provider.Name + ". Hãy thử lại sau."})
			return
		}
	}
	l.state, l.nonce, l.verifier, l.web = rand.Text(), rand.Text(), oauth2.GenerateVerifier(), r.URL.Query().Has("web")
	http.SetCookie(w, &http.Cookie{Name: loginCookie, Value: a.auth.add(a.auth.logins, l), Path: "/", Secure: true,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: int(loginTTL.Seconds())})
	askProvider(w, r, cfg, l)
}

func askProvider(w http.ResponseWriter, r *http.Request, cfg *oauth2.Config, l *login) {
	options := []oauth2.AuthCodeOption{oidc.Nonce(l.nonce), oauth2.S256ChallengeOption(l.verifier), oauth2.SetAuthURLParam("prompt", "select_account")}
	if l.cloud != nil && l.provider.ID == "google" { // only a fresh consent brings a lasting permission
		options = append(options, oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent select_account"))
	}
	http.Redirect(w, r, cfg.AuthCodeURL(l.state, options...), http.StatusFound)
}

func (a *app) finishProvider(w http.ResponseWriter, r *http.Request) {
	l, key := a.loginFromCookie(r)
	if l == nil || l.user != nil || l.provider.ID != r.PathValue("provider") ||
		subtle.ConstantTimeCompare([]byte(l.state), []byte(r.URL.Query().Get("state"))) != 1 {
		loginPage(w, http.StatusBadRequest, page{Error: "Phiên đăng nhập đã hết hạn. Hãy đăng nhập lại."})
		return
	}
	if l.cloud != nil {
		a.finishCloud(w, r, l, key)
		return
	}
	id, err := l.provider.verify(r.Context(), r.URL.Query().Get("code"), l)
	if err != nil && l.trial != nil {
		slog.Warn("new sign-in settings refused", "provider", l.provider.ID, "err", err)
		message := "Đăng nhập thử chưa được, nên cài đặt mới chưa được lưu. Hãy quay lại Cài đặt và kiểm tra từng ô."
		if refused := (*oauth2.RetrieveError)(nil); errors.As(err, &refused) && refused.ErrorCode == "invalid_client" {
			message = "Client secret chưa đúng, nên cài đặt mới chưa được lưu. Hãy quay lại Cài đặt và dán lại secret."
		}
		loginPage(w, http.StatusForbidden, page{Error: message})
		return
	}
	if err != nil {
		slog.Warn("sign-in refused by provider check", "provider", l.provider.ID, "err", err)
		loginPage(w, http.StatusForbidden, page{Error: "Không xác minh được tài khoản " + l.provider.Name + "."})
		return
	}
	if l.trial != nil {
		a.finishTrial(w, r, l, key)
		return
	}
	u, err := a.store.signIn(l.provider.ID, id.principal, id.subject, id.name)
	if errors.Is(err, errNotFound) {
		slog.Warn("sign-in refused: not a member", "provider", l.provider.ID, "principal", id.principal)
		loginPage(w, http.StatusForbidden, page{Error: "Tài khoản này chưa được cấp quyền. Hãy gửi mã dưới đây cho quản trị viên.", Principal: id.principal})
		return
	}
	if err != nil {
		slog.Error("sign-in failed", "err", err)
		loginPage(w, http.StatusInternalServerError, page{Error: "Máy chủ gặp lỗi. Hãy thử lại sau."})
		return
	}
	a.auth.mu.Lock()
	l.user = &u
	a.auth.mu.Unlock()
	if id.mfa {
		a.finishLogin(w, r, l, key)
		return
	}
	loginPage(w, http.StatusOK, codePage(u, "", l.web))
}

type identity struct {
	principal, subject, name string
	mfa                      bool
}

func (p *provider) verify(ctx context.Context, code string, l *login) (identity, error) {
	op, cfg, err := p.connect(ctx)
	if err != nil {
		return identity{}, err
	}
	token, err := cfg.Exchange(ctx, code, oauth2.VerifierOption(l.verifier))
	if err != nil {
		return identity{}, err
	}
	raw, _ := token.Extra("id_token").(string)
	idToken, err := op.Verifier(&oidc.Config{ClientID: cfg.ClientID}).Verify(ctx, raw)
	if err != nil {
		return identity{}, err
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(l.nonce)) != 1 {
		return identity{}, errors.New("nonce mismatch")
	}
	var claims struct {
		Email    string   `json:"email"`
		Verified bool     `json:"email_verified"`
		ObjectID string   `json:"oid"`
		Username string   `json:"preferred_username"`
		AMR      []string `json:"amr"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return identity{}, err
	}
	if p.ID == "entra" {
		// Microsoft says never to authorize on email: it is mutable. The object ID is not.
		if claims.ObjectID == "" {
			return identity{}, errors.New("no oid claim")
		}
		return identity{principal: strings.ToLower(claims.ObjectID), subject: idToken.Subject,
			name: firstNonEmpty(claims.Username, claims.Email, claims.ObjectID), mfa: slices.Contains(claims.AMR, "mfa")}, nil
	}
	if claims.Email == "" || !claims.Verified {
		return identity{}, errors.New("no verified email")
	}
	// Google does not say whether it asked for a second factor, so this server asks for one.
	return identity{principal: strings.ToLower(claims.Email), subject: idToken.Subject, name: claims.Email}, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func (a *app) checkCode(w http.ResponseWriter, r *http.Request) {
	l, key := a.loginFromCookie(r)
	a.auth.mu.Lock()
	ready := l != nil && l.user != nil
	a.auth.mu.Unlock()
	if !ready {
		loginPage(w, http.StatusBadRequest, page{Error: "Phiên đăng nhập đã hết hạn. Hãy đăng nhập lại."})
		return
	}
	u, err := a.store.userByID(l.user.ID)
	if err != nil || u.TOTPSecret == nil {
		loginPage(w, http.StatusForbidden, page{Error: "Quyền truy cập đã thay đổi. Hãy đăng nhập lại."})
		return
	}
	if !a.auth.tryCode(u.ID) {
		slog.Warn("MFA locked after repeated wrong codes", "user", u.ID)
		loginPage(w, http.StatusTooManyRequests, page{Error: "Bạn đã nhập sai quá nhiều lần. Hãy thử lại sau 15 phút."})
		return
	}
	step := matchTOTP(u.TOTPSecret, strings.ReplaceAll(r.FormValue("code"), " ", ""), time.Now())
	fresh := false
	if step > 0 {
		if fresh, err = a.store.useTOTPStep(u.ID, step); err != nil {
			slog.Error("MFA check failed", "err", err)
		}
	}
	if !fresh {
		slog.Warn("MFA code refused", "user", u.ID)
		loginPage(w, http.StatusUnauthorized, codePage(u, "Mã chưa đúng hoặc đã dùng. Hãy nhập mã mới nhất trong ứng dụng xác thực.", l.web))
		return
	}
	a.auth.codeAccepted(u.ID)
	a.finishLogin(w, r, l, key)
}

// finishLogin sends a one-time code back to the app, which trades it for a session.
func (a *app) finishLogin(w http.ResponseWriter, r *http.Request, l *login, key string) {
	if a.auth.find(a.auth.logins, key, true) == nil {
		loginPage(w, http.StatusBadRequest, page{Error: "Phiên đăng nhập đã được dùng. Hãy đăng nhập lại."})
		return
	}
	done := *l
	done.expires = time.Now().Add(time.Minute)
	http.SetCookie(w, &http.Cookie{Name: loginCookie, Path: "/", Secure: true, HttpOnly: true, MaxAge: -1})
	if l.web {
		token, err := a.store.createSession(l.user.ID)
		if err != nil {
			slog.Error("sign-in failed", "err", err)
			loginPage(w, http.StatusInternalServerError, page{Error: "Máy chủ gặp lỗi. Hãy thử lại sau."})
			return
		}
		slog.Info("signed in", "user", l.user.ID, "provider", l.provider.ID, "web", true)
		a.signedIn(l, r)
		// The language chosen before signing in wins; a new browser gets the one this person uses elsewhere.
		if _, err := r.Cookie(languageCookie); err == nil {
			if err := a.store.setLanguage(l.user.ID, languageOf(r)); err != nil {
				slog.Error("language not saved", "err", err)
			}
		} else if l.user.Language != "" {
			setLanguageCookie(w, l.user.Language)
		}
		setSessionCookie(w, token, int(sessionAbsolute.Seconds()))
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, appCallback+"?code="+url.QueryEscape(a.auth.add(a.auth.codes, &done)), http.StatusSeeOther)
}

func (a *app) createSession(w http.ResponseWriter, r *http.Request) {
	var in struct{ Code, Verifier string }
	if !readJSON(w, r, &in) {
		return
	}
	l := a.auth.find(a.auth.codes, in.Code, true)
	sum := sha256.Sum256([]byte(in.Verifier))
	if l == nil || subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(l.challenge)) != 1 {
		writeError(w, http.StatusUnauthorized, "signed_out", "Đăng nhập không thành công. Hãy thử lại.")
		return
	}
	token, err := a.store.createSession(l.user.ID)
	if err != nil {
		fail(w, r, err)
		return
	}
	slog.Info("signed in", "user", l.user.ID, "provider", l.provider.ID)
	a.signedIn(l, r)
	writeJSON(w, http.StatusCreated, map[string]any{"token": token, "user": l.user})
}

// matchTOTP returns the time step a code belongs to (RFC 6238, one step of drift), or 0.
func matchTOTP(secret []byte, code string, now time.Time) int64 {
	for _, drift := range []int64{0, -1, 1} {
		step := now.Unix()/30 + drift
		if subtle.ConstantTimeCompare([]byte(totp(secret, step)), []byte(code)) == 1 {
			return step
		}
	}
	return 0
}

func totp(secret []byte, step int64) string {
	mac := hmac.New(sha1.New, secret)
	binary.Write(mac, binary.BigEndian, step)
	sum := mac.Sum(nil)
	at := sum[len(sum)-1] & 0xf
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[at:])&0x7fffffff)%1_000_000)
}

type page struct {
	Error, Principal, Secret string
	Link, QR                 template.URL
	AskCode, AskEmail        bool
	MailedTo                 string // asks for the code sent there
	Resent, SecondStep       bool
	Passkey, Nonce           string // what the passkey signs, and what lets this page's one script run
}

func codePage(u user, message string, web bool) page {
	p := page{Error: message, AskCode: true, SecondStep: u.Provider == "email"}
	if u.TOTPLastStep == 0 {
		p.Secret = base32.StdEncoding.EncodeToString(u.TOTPSecret)
		p.Link = template.URL("otpauth://totp/" + url.PathEscape("Buddy Vision:"+u.Name) + "?issuer=Buddy%20Vision&secret=" + p.Secret)
		// The authenticator is on another device than the browser, so it needs something to scan.
		if code, err := qr.Encode(string(p.Link), qr.M); web && err == nil {
			p.QR = template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(code.PNG()))
		}
	}
	return p
}

// loginTemplates holds the sign-in page by language.
var loginTemplates = map[string]*template.Template{"vi": loginTemplate("vi"), "en": loginTemplate("en")}

func loginTemplate(language string) *template.Template {
	return template.Must(template.New("").Funcs(template.FuncMap{"t": func(text string) string { return inLanguage(language, text) }, "logo": func() template.URL {
		icon, _ := webFiles.ReadFile("web/icon.png")
		return template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(icon))
	}}).Parse(`<!DOCTYPE html>
<html lang="` + language + `"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Buddy Vision</title>
<style>
:root{color-scheme:light dark;--bg:light-dark(#faf8f4,#161a22);--card:light-dark(#fff,#1f2530);--ink:light-dark(#1f2a40,#eef0f4);--muted:light-dark(#5b6375,#b0b7c5);--line:light-dark(#868b98,#7c8596);--accent:light-dark(#305390,#a9c1ec)}
body{font:17px/1.5 -apple-system,system-ui,sans-serif;max-width:26rem;margin:0 auto;padding:2.5rem 1.25rem;background:var(--bg);color:var(--ink)}
h1{font-size:1.5rem;line-height:1.2}
code{display:block;font:1.1rem/1.6 ui-monospace,monospace;overflow-wrap:anywhere;user-select:all;padding:.75rem;border:1px solid var(--line);border-radius:12px;background:var(--card)}
input,button,.button{box-sizing:border-box;width:100%;font:inherit;padding:.8rem;border-radius:12px;border:1px solid var(--line)}
input{font-size:1.5rem;letter-spacing:.3em;text-align:center;background:var(--card);color:var(--ink)}
input[type=email]{font-size:1.1rem;letter-spacing:0;text-align:left}
button,.button{display:block;margin-top:1rem;background:var(--accent);color:light-dark(#fff,#101a2c);border:0;font-weight:600;text-align:center;text-decoration:none}
.quiet button{background:none;color:var(--accent);border:1px solid var(--line)}
.quiet{margin-top:2rem}
a:not(.button){display:inline-block;padding:.6rem 0;color:var(--accent)}
small{color:var(--muted);font-size:.95rem}
.logo{width:4rem;border-radius:24%;box-shadow:0 0 0 1px light-dark(#e8e3d8,#363e4c)}
.qr{display:block;width:13rem;margin:1rem auto;image-rendering:pixelated;border-radius:12px}
[role=alert]{border-left:4px solid light-dark(#a93226,#f5a397);padding-left:.75rem}
</style>
<img class="logo" src="{{logo}}" alt="">
<h1>{{if .Secret}}{{t "Thiết lập xác thực hai lớp"}}{{else if .AskCode}}{{t "Nhập mã xác thực"}}{{else if .AskEmail}}{{t "Đăng nhập bằng email"}}{{else if .MailedTo}}{{t "Nhập mã trong email"}}{{else if .Passkey}}{{t "Đăng nhập bằng passkey"}}{{else}}{{t "Không đăng nhập được"}}{{end}}</h1>
{{with .Error}}<p role="alert">{{t .}}</p>{{end}}
{{with .Principal}}<code>{{.}}</code>{{end}}
{{if .SecondStep}}<p><small>{{t "Bước 2 trong 2."}}</small></p>{{end}}
{{if .QR}}<p>{{t "Mở Google Authenticator, Microsoft Authenticator hoặc ứng dụng tương tự trên điện thoại rồi quét mã này."}}</p>
<img class="qr" src="{{.QR}}" alt="{{t "Mã QR để thêm Buddy Vision vào ứng dụng xác thực"}}"><p>{{t "Không quét được? Nhập khoá này:"}}</p><code>{{.Secret}}</code>
{{else if .Secret}}<p>{{t "Thêm Buddy Vision vào Google Authenticator, Microsoft Authenticator hoặc ứng dụng tương tự, bằng nút dưới đây hoặc bằng cách nhập khoá."}}</p>
<a class="button" href="{{.Link}}">{{t "Mở ứng dụng xác thực"}}</a><p>{{t "Khoá thiết lập:"}}</p><code>{{.Secret}}</code>{{end}}
{{if .AskCode}}<form method="post" action="/auth/code"><p><label for="code">{{t "Mã 6 số trong ứng dụng xác thực"}}</label></p>
<input id="code" name="code" inputmode="numeric" autocomplete="one-time-code" pattern="[0-9 ]{6,7}" required autofocus>
<button>{{t "Xác nhận"}}</button></form>{{end}}
{{if .AskEmail}}<p><small>{{t "Bước 1 trong 2. Sau đó bạn nhập mã từ ứng dụng xác thực."}}</small></p>
<form method="post" action="/auth/email/send"><p><label for="email">{{t "Địa chỉ email của bạn"}}</label></p>
<input id="email" name="email" type="email" autocomplete="email" required autofocus>
<button>{{t "Gửi mã"}}</button></form>
{{else if .MailedTo}}<p><small>{{t "Bước 1 trong 2. Sau đó bạn nhập mã từ ứng dụng xác thực."}}</small></p>
{{if .Resent}}<p role="status">{{t "Nếu địa chỉ đúng và bạn chưa xin mã quá nhiều lần, mã mới sẽ đến trong khoảng một phút. Hãy dùng mã trong thư mới nhất."}}</p>
{{else}}<p>{{t (printf "Nếu %s đã được cấp quyền, bạn sẽ nhận mã trong khoảng một phút." .MailedTo)}}</p>{{end}}
<form method="post" action="/auth/email/code"><p><label for="code">{{t "Mã 8 số trong email"}}</label></p>
<input id="code" name="code" inputmode="numeric" autocomplete="one-time-code" pattern="[0-9 ]{8,9}" required autofocus>
<button>{{t "Tiếp tục"}}</button></form>
<form class="quiet" method="post" action="/auth/email/send"><p>{{t "Không nhận được? Hãy xem thư rác, đợi vài phút, kiểm tra lại địa chỉ hoặc hỏi quản trị viên."}}</p>
<p><label for="email">{{t "Địa chỉ email"}}</label></p><input id="email" name="email" type="email" autocomplete="email" value="{{.MailedTo}}" required>
<button>{{t "Gửi lại mã"}}</button></form>
{{else if .Passkey}}<p>{{t "Hãy xác nhận bằng khuôn mặt, vân tay hoặc mã PIN của máy khi trình duyệt hỏi."}}</p>
<form method="post" action="/auth/passkey/check" data-options="{{.Passkey}}"><input type="hidden" name="credential"><p role="alert" hidden data-old="{{t "Trình duyệt này chưa dùng được passkey. Hãy cập nhật trình duyệt hoặc đăng nhập bằng cách khác."}}">{{t "Chưa xác nhận được. Hãy thử lại hoặc đăng nhập bằng cách khác."}}</p>
<button>{{t "Dùng passkey"}}</button></form>
<p><a href="/">{{t "Đăng nhập bằng cách khác"}}</a></p>
<script nonce="{{.Nonce}}">
const form = document.querySelector('form'), told = document.querySelector('[role=alert]');
form.onsubmit = async event => {
  event?.preventDefault();
  told.hidden = true;
  try {
    const publicKey = PublicKeyCredential.parseRequestOptionsFromJSON(JSON.parse(form.dataset.options));
    form.elements.credential.value = JSON.stringify(await navigator.credentials.get({ publicKey }));
    form.submit();
  } catch (error) {
    if (error instanceof TypeError || error instanceof ReferenceError) told.textContent = told.dataset.old;
    told.hidden = false;
  }
};
form.onsubmit();
</script>
{{else if not .AskCode}}<a class="button" href="/">{{t "Đăng nhập lại"}}</a>
<p><small>{{t "Trong ứng dụng iPhone, hãy đóng trang này rồi bấm đăng nhập lần nữa."}}</small></p>{{end}}
</html>`))
}

func loginPage(w http.ResponseWriter, status int, p page) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	policy := "default-src 'none'; img-src data:; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'"
	if p.Nonce != "" {
		policy += "; script-src 'nonce-" + p.Nonce + "'"
	}
	w.Header().Set("Content-Security-Policy", policy)
	w.Header().Set("Referrer-Policy", "no-referrer")
	language := "vi"
	if rec, ok := w.(*statusRecorder); ok {
		language = rec.language
	}
	w.WriteHeader(status)
	if err := loginTemplates[language].Execute(w, p); err != nil {
		slog.Info("login page not delivered", "err", err)
	}
}
