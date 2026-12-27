package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestSignInSetUpInTheApp(t *testing.T) {
	a := testApp(t)
	idp := newFakeIDP(t)
	real := issuerOf
	issuerOf = func(signInClient) string { return idp.URL }
	t.Cleanup(func() { issuerOf = real })
	a.public = "https://bv.example"
	const tenant, first, second = "11111111-2222-3333-4444-555555555555", "aaaaaaaa-2222-3333-4444-555555555555", "bbbbbbbb-2222-3333-4444-555555555555"
	t.Setenv("ENTRA_CLIENT_ID", first)
	t.Setenv("ENTRA_TENANT_ID", tenant)
	if err := a.loadProviders(); err != nil {
		t.Fatal(err)
	}
	a.store.putUser("google", "chu@nha.vn", admin)
	a.store.putUser("entra", "cccccccc-2222-3333-4444-555555555555", viewer)
	boss, _ := a.store.signIn("google", "chu@nha.vn", "g", "Chủ nhà")
	a.store.signIn("entra", "cccccccc-2222-3333-4444-555555555555", "old subject", "Con")
	token, _ := a.store.createSession(boss.ID)
	p := newPhone(t, a)
	try := func(provider string, in map[string]string) (int, string) {
		status, body := p.api("POST", "/api/signin/"+provider+"/try", token, in)
		var out struct{ URL string }
		json.Unmarshal([]byte(body), &out)
		_, key, _ := strings.Cut(out.URL, "?")
		return status, key
	}
	if status, _ := try("google", map[string]string{"clientId": "nonsense", "secret": "x"}); status != 400 {
		t.Errorf("a wrong client ID: %d", status)
	}
	if status, _ := try("entra", map[string]string{"clientId": second, "tenant": tenant}); status != 400 {
		t.Errorf("a new client without its secret: %d", status)
	}
	good := map[string]string{"clientId": second, "tenant": tenant, "secret": "very secret"}

	// Microsoft refuses: nothing changes.
	_, key := try("entra", good)
	idp.claims = map[string]any{"aud": "someone else"}
	if resp, _ := p.signInWith(idp, "entra", key+"&web"); resp.StatusCode != http.StatusForbidden || a.currentProviders()[0].oauth.ClientID != first {
		t.Errorf("a refused trial: %d", resp.StatusCode)
	}
	// Anybody the provider confirms is enough, and nobody gets signed in.
	_, key = try("entra", good)
	idp.claims = map[string]any{"aud": second, "sub": "s", "oid": "dddddddd-2222-3333-4444-555555555555"}
	resp, _ := p.signInWith(idp, "entra", key+"&web")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/?saved=entra#/settings/signin" || strings.Contains(strings.Join(resp.Header.Values("Set-Cookie"), ""), sessionCookie) {
		t.Errorf("trial: %d %v", resp.StatusCode, resp.Header)
	}
	if got := a.currentProviders()[0]; got.oauth.ClientID != second || got.oauth.ClientSecret != "very secret" {
		t.Errorf("not in use: %s", got.oauth.ClientID)
	}
	if resp, _ := p.do(must(http.NewRequest("GET", p.srv.URL+"/auth/entra/start?"+key, nil))); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a trial started twice: %d", resp.StatusCode)
	}
	// Microsoft names people anew for each client, so the member must still get in.
	if _, err := a.store.signIn("entra", "cccccccc-2222-3333-4444-555555555555", "new subject", "Con"); err != nil {
		t.Errorf("the member is locked out: %v", err)
	}
	if _, body := p.api("GET", "/api/signin", token, nil); strings.Contains(body, "very secret") || !strings.Contains(body, `"source":"app"`) || !strings.Contains(body, "https://bv.example/auth/google/callback") {
		t.Errorf("list: %s", body)
	}
	// The saved secret serves for a change of something else, and survives a restart.
	if status, _ := try("entra", map[string]string{"clientId": second, "tenant": tenant}); status != 200 {
		t.Errorf("the same client without its secret: %d", status)
	}
	a.loadProviders()
	if a.currentProviders()[0].oauth.ClientID != second {
		t.Error("forgotten after a restart")
	}
	if status, _ := p.api("DELETE", "/api/signin/entra", token, nil); status != 204 || a.currentProviders()[0].oauth.ClientID != first {
		t.Errorf("back to the environment: %d", status)
	}
	// The only way in can't be taken away.
	a.store.setSignInClient("google", &signInClient{"google", "x", "y", ""})
	t.Setenv("ENTRA_CLIENT_ID", "")
	a.loadProviders()
	if status, _ := p.api("DELETE", "/api/signin/google", token, nil); status != 422 {
		t.Errorf("locked out: %d", status)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
