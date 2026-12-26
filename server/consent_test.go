package main

import (
	"crypto/aes"
	"crypto/cipher"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// allowAI stands for an admin who has agreed to send pictures.
func allowAI(t *testing.T, a *app) {
	t.Helper()
	if err := a.store.putUser("google", "agreed@example.com", admin); err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.db.Exec(`UPDATE users SET ai_allowed = TRUE WHERE principal = 'agreed@example.com'`); err != nil {
		t.Fatal(err)
	}
}

func TestConsentAndLeaving(t *testing.T) {
	a := testApp(t)
	a.asker.Store(&asker{})
	a.admins = []string{"google:boss@example.com"}
	srv := httptest.NewServer(a.routes())
	defer srv.Close()
	call := func(token, method, path, body string) int {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	join := func(name string, r role) string {
		a.store.putUser("google", name, r)
		u, err := a.store.signIn("google", name, name, name)
		if err != nil {
			t.Fatal(err)
		}
		token, err := a.store.createSession(u.ID)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	boss, op := join("boss@example.com", admin), join("op@example.com", operator)

	ask := `{"text":"Cổng đóng chưa?"}`
	if got := call(op, "POST", "/api/ask", ask); got != 403 {
		t.Errorf("asked without consent: %d", got)
	}
	if got := call(op, "PUT", "/api/ai-consent", `{"allowed":true}`); got != 204 {
		t.Fatalf("consent: %d", got)
	}
	if got := call(op, "POST", "/api/ask", ask); got != 404 { // no camera to look through
		t.Errorf("asked with consent: %d", got)
	}
	if a.mayLook() {
		t.Error("the server looks by itself though no admin agreed")
	}
	call(boss, "PUT", "/api/ai-consent", `{"allowed":true}`)
	if !a.mayLook() {
		t.Error("the server does not look though an admin agreed")
	}
	call(boss, "PUT", "/api/ai-consent", `{"allowed":false}`)
	if a.mayLook() {
		t.Error("the server still looks after the admin took it back")
	}

	if got := call(boss, "DELETE", "/api/me", ""); got != 403 {
		t.Errorf("an admin from the settings left: %d", got)
	}
	if got := call(op, "DELETE", "/api/me", ""); got != 204 {
		t.Errorf("leaving: %d", got)
	}
	if got := call(op, "GET", "/api/session", ""); got != 401 {
		t.Errorf("still signed in after leaving: %d", got)
	}
}

func TestWrongKeyStopsTheServer(t *testing.T) {
	st := testStore(t)
	st.putUser("google", "a@example.com", admin)
	if _, err := st.signIn("google", "a@example.com", "a", "a"); err != nil {
		t.Fatal(err)
	}
	if err := st.checkKey(); err != nil {
		t.Errorf("the right key: %v", err)
	}
	block, _ := aes.NewCipher([]byte(strings.Repeat("k", 32)))
	st.aead, _ = cipher.NewGCM(block)
	if st.checkKey() == nil {
		t.Error("a wrong key went unnoticed")
	}
}
