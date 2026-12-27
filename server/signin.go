package main

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// An admin can set up signing in with Google and Microsoft in the app. What is entered there wins over the environment,
// and is saved only after the admin has really signed in with it once, so a wrong secret can't lock anybody out.

var providerNames = map[string]string{"google": "Google", "entra": "Microsoft"}

// A signInClient is what Google or Microsoft gave out for this server.
type signInClient struct{ provider, clientID, secret, tenant string }

// Tests replace it.
var issuerOf = func(c signInClient) string {
	if c.provider == "google" {
		return "https://accounts.google.com"
	}
	return "https://login.microsoftonline.com/" + c.tenant + "/v2.0"
}

func (c signInClient) make(public string) *provider {
	return &provider{ID: c.provider, Name: providerNames[c.provider], issuer: issuerOf(c), oauth: oauth2.Config{
		ClientID: c.clientID, ClientSecret: c.secret, RedirectURL: public + "/auth/" + c.provider + "/callback",
		Scopes: []string{"openid", "email", "profile"}}}
}

func envClients() ([]signInClient, error) {
	var list []signInClient
	if id := os.Getenv("GOOGLE_CLIENT_ID"); id != "" {
		list = append(list, signInClient{"google", id, os.Getenv("GOOGLE_CLIENT_SECRET"), ""})
	}
	if id := os.Getenv("ENTRA_CLIENT_ID"); id != "" {
		tenant := strings.ToLower(os.Getenv("ENTRA_TENANT_ID"))
		if !objectID.MatchString(tenant) {
			return nil, errors.New("ENTRA_TENANT_ID must be the tenant's ID, not common or a domain")
		}
		list = append(list, signInClient{"entra", id, os.Getenv("ENTRA_CLIENT_SECRET"), tenant})
	}
	return list, nil
}

// loadProviders puts what was saved in the app in the place of the environment's.
func (a *app) loadProviders() error {
	list, err := envClients()
	if err != nil {
		return err
	}
	for id := range providerNames {
		saved, err := a.store.signInClient(id)
		if err != nil {
			slog.Error("saved sign-in not used", "provider", id, "err", err)
		} else if saved != nil {
			list = append(slices.DeleteFunc(list, func(c signInClient) bool { return c.provider == id }), *saved)
		}
	}
	slices.SortFunc(list, func(x, y signInClient) int { return strings.Compare(y.provider, x.provider) }) // Google first
	providers := make([]*provider, len(list))
	for i, c := range list {
		providers[i] = c.make(a.public)
	}
	a.providersMu.Lock()
	a.providers = providers
	a.providersMu.Unlock()
	return nil
}

func (a *app) currentProviders() []*provider {
	a.providersMu.Lock()
	defer a.providersMu.Unlock()
	return slices.Clone(a.providers)
}

type signInRow struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Source   string `json:"source"` // "" | app | server
	ClientID string `json:"clientId"`
	Tenant   string `json:"tenant"`
	Redirect string `json:"redirect"` // to paste at Google or Microsoft
	Spare    bool   `json:"spare"`    // the environment has one too
}

func (a *app) listSignIns(w http.ResponseWriter, r *request) error {
	env, err := envClients()
	if err != nil {
		return err
	}
	rows := []signInRow{}
	for _, id := range []string{"google", "entra"} {
		row := signInRow{ID: id, Name: providerNames[id], Redirect: a.public + "/auth/" + id + "/callback"}
		if i := slices.IndexFunc(env, func(c signInClient) bool { return c.provider == id }); i >= 0 {
			row.Source, row.Spare, row.ClientID, row.Tenant = "server", true, env[i].clientID, env[i].tenant
		}
		saved, err := a.store.signInClient(id)
		if err != nil {
			return err
		}
		if saved != nil {
			row.Source, row.ClientID, row.Tenant = "app", saved.clientID, saved.tenant
		}
		rows = append(rows, row)
	}
	writeJSON(w, http.StatusOK, rows)
	return nil
}

func signInRefusal(message string) error {
	return apiError{http.StatusUnprocessableEntity, "sign_in", message}
}

// trySignIn answers with the page where the admin signs in with the new client. finishTrial saves it.
func (a *app) trySignIn(w http.ResponseWriter, r *request) error {
	var in struct{ ClientID, Secret, Tenant string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	c := signInClient{r.PathValue("provider"), strings.TrimSpace(in.ClientID), strings.TrimSpace(in.Secret), strings.ToLower(strings.TrimSpace(in.Tenant))}
	if providerNames[c.provider] == "" {
		return errNotFound
	}
	if c.provider == "google" {
		c.tenant = ""
		if !strings.HasSuffix(c.clientID, ".apps.googleusercontent.com") {
			return badRequest("Client ID của Google có đuôi .apps.googleusercontent.com. Hãy sao chép lại.")
		}
	} else if !objectID.MatchString(c.tenant) || !objectID.MatchString(strings.ToLower(c.clientID)) {
		return badRequest("Hãy sao chép đúng Application (client) ID và Directory (tenant) ID, dạng 8-4-4-4-12 ký tự.")
	}
	if c.secret == "" {
		old := a.currentProviders()
		i := slices.IndexFunc(old, func(p *provider) bool { return p.ID == c.provider && p.oauth.ClientID == c.clientID })
		if i < 0 {
			return badRequest("Hãy nhập client secret.")
		}
		c.secret = old[i].oauth.ClientSecret
	}
	p := c.make(a.public)
	if _, _, err := p.connect(r.Context()); err != nil {
		slog.Warn("identity provider not reached", "provider", c.provider, "err", err)
		if c.provider == "entra" {
			return signInRefusal("Không tìm thấy tổ chức này ở Microsoft. Hãy kiểm tra lại Directory (tenant) ID và mạng của máy chủ.")
		}
		return signInRefusal("Máy chủ chưa kết nối được tới Google. Hãy kiểm tra mạng rồi thử lại.")
	}
	key := a.auth.add(a.auth.trials, &login{provider: p, trial: &trial{c, r.user.ID}, expires: time.Now().Add(loginTTL)})
	writeJSON(w, http.StatusOK, map[string]string{"url": "/auth/" + c.provider + "/start?try=" + url.QueryEscape(key)})
	return nil
}

type trial struct {
	client signInClient
	by     int64
}

// finishTrial comes after the provider has confirmed somebody through the new client, which is all it takes. Nobody is signed in.
func (a *app) finishTrial(w http.ResponseWriter, r *http.Request, l *login, key string) {
	refuse := func(status int, message string) { loginPage(w, status, page{Error: message}) }
	if a.auth.find(a.auth.logins, key, true) == nil {
		refuse(http.StatusBadRequest, "Phiên đăng nhập đã được dùng. Hãy đăng nhập lại.")
		return
	}
	if u, err := a.store.userByID(l.trial.by); err != nil || u.Role != admin {
		refuse(http.StatusForbidden, "Quyền truy cập đã thay đổi. Hãy đăng nhập lại.")
		return
	}
	if err := a.changeSignIn(l.trial.client.provider, &l.trial.client); err != nil {
		slog.Error("sign-in not saved", "err", err)
		refuse(http.StatusInternalServerError, "Máy chủ gặp lỗi. Hãy thử lại sau.")
		return
	}
	slog.Info("sign-in set up in the app", "provider", l.provider.ID, "user", l.trial.by)
	http.SetCookie(w, &http.Cookie{Name: loginCookie, Path: "/", Secure: true, HttpOnly: true, MaxAge: -1})
	if l.web {
		http.Redirect(w, r, "/?saved="+l.provider.ID+"#/settings/signin", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, appCallback+"?saved="+l.provider.ID, http.StatusSeeOther)
}

// changeSignIn saves a client, or removes it when there is none.
func (a *app) changeSignIn(id string, c *signInClient) error {
	idOf := func() string {
		for _, p := range a.currentProviders() {
			if p.ID == id {
				return p.oauth.ClientID
			}
		}
		return ""
	}
	before := idOf()
	if err := a.store.setSignInClient(id, c); err != nil {
		return err
	}
	if err := a.loadProviders(); err != nil {
		return err
	}
	if after := idOf(); id == "entra" && after != "" && before != after {
		// Microsoft calls the same person something else for every client. The object ID, which lets them in, stays.
		if _, err := a.store.db.Exec(`UPDATE users SET subject = NULL WHERE provider = 'entra'`); err != nil {
			return err
		}
	}
	return nil
}

// removeSignIn goes back to the environment's client, or to none.
func (a *app) removeSignIn(w http.ResponseWriter, r *request) error {
	id := r.PathValue("provider")
	if providerNames[id] == "" {
		return errNotFound
	}
	env, err := envClients()
	if err != nil {
		return err
	}
	if spare := slices.ContainsFunc(env, func(c signInClient) bool { return c.provider == id }); !spare {
		others := slices.DeleteFunc(a.currentProviders(), func(p *provider) bool { return p.ID == id })
		if r.user.Provider == id || len(others) == 0 && a.mail.Load() == nil {
			return signInRefusal("Bạn đang đăng nhập bằng cách này, hoặc đây là cách đăng nhập duy nhất, nên chưa gỡ được.")
		}
	}
	if err := a.changeSignIn(id, nil); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *store) signInClient(id string) (*signInClient, error) {
	c := signInClient{provider: id}
	var sealed []byte
	err := s.db.QueryRow(`SELECT client_id, secret_enc, tenant FROM sign_in WHERE provider = $1`, id).Scan(&c.clientID, &sealed, &c.tenant)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	secret, err := s.open(sealed)
	if err != nil {
		return nil, fmt.Errorf("sign-in with %s: %w", id, err)
	}
	c.secret = string(secret)
	return &c, nil
}

func (s *store) setSignInClient(id string, c *signInClient) (err error) {
	if c == nil {
		_, err = s.db.Exec(`DELETE FROM sign_in WHERE provider = $1`, id)
	} else {
		_, err = s.db.Exec(`INSERT INTO sign_in (provider, client_id, secret_enc, tenant) VALUES ($1, $2, $3, $4)
			ON CONFLICT (provider) DO UPDATE SET client_id = excluded.client_id, secret_enc = excluded.secret_enc, tenant = excluded.tenant`,
			id, c.clientID, s.seal([]byte(c.secret)), c.tenant)
	}
	return err
}
