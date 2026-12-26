package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAISetupInTheApp(t *testing.T) {
	const good, second = "sk-ant-good-key-000000001234", "sk-ant-good-key-000000005678"
	var models []string
	ai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if got := r.Header.Get("Authorization") + r.Header.Get("X-Api-Key"); !strings.Contains(got, good) && !strings.Contains(got, second) {
			w.WriteHeader(401)
			io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"no"}}`)
			return
		}
		for _, m := range []string{"claude-opus-5-6", "claude-haiku-5-5"} {
			if strings.Contains(string(body), m) {
				models = append(models, m)
			}
		}
		io.WriteString(w, `{"id":"m","type":"message","role":"assistant","model":"x","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1},"content":[{"type":"text","text":"{\"answer\":\"ok\",\"state\":\"yes\"}"}]}`)
	}))
	defer ai.Close()
	t.Setenv("ANTHROPIC_BASE_URL", ai.URL)
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")

	a := testApp(t)
	tokens := map[role]string{}
	for _, m := range []role{admin, operator} {
		a.store.putUser("google", string(m)+"@x.vn", m)
		u, err := a.store.signIn("google", string(m)+"@x.vn", string(m), string(m))
		if err != nil {
			t.Fatal(err)
		}
		tokens[m], _ = a.store.createSession(u.ID)
	}
	p := newPhone(t, a)
	put := func(who role, key, model string) int {
		status, _ := p.api("PUT", "/api/ai", tokens[who], map[string]string{"key": key, "model": model})
		return status
	}
	if status := put(operator, good, "claude-opus-5-6"); status != 403 {
		t.Errorf("an operator set the key: %d", status)
	}
	for _, key := range []string{"", "short", "sk-ant-wrong-key-00000009999"} {
		if status := put(admin, key, "claude-opus-5-6"); status == 204 || a.asker.Load() != nil {
			t.Errorf("key %q was saved: %d", key, status)
		}
	}
	if status := put(admin, good, "claude-opus-5-6"); status != 204 {
		t.Fatalf("good key: %d", status)
	}
	if status := put(admin, "", "claude-haiku-5-5"); status != 204 || models[len(models)-1] != "claude-haiku-5-5" {
		t.Errorf("changing only the model: %d %v", status, models)
	}
	// A refused change leaves the working setup alone.
	if put(admin, "sk-ant-wrong-key-00000009999", "claude-opus-5-6"); a.asker.Load().model != "claude-haiku-5-5" {
		t.Error("a refused key replaced the working one")
	}
	show := func() (body map[string]string) {
		_, raw := p.api("GET", "/api/ai", tokens[admin], nil)
		json.Unmarshal([]byte(raw), &body)
		return body
	}
	body := show()
	if body["ending"] != "1234" || body["source"] != "app" || body["model"] != "claude-haiku-5-5" || len(body) != 3 {
		t.Errorf("setup shown as %v", body)
	}
	var sealed []byte
	if a.store.db.QueryRow(`SELECT key_enc FROM ai`).Scan(&sealed); len(sealed) == 0 || strings.Contains(string(sealed), "sk-ant") {
		t.Error("the key is not encrypted in the database")
	}
	a.asker.Store(nil)
	if a.loadAI(); a.asker.Load() == nil || a.asker.Load().model != "claude-haiku-5-5" {
		t.Error("the setup is gone after a restart")
	}
	if status, _ := p.api("DELETE", "/api/ai", tokens[admin], nil); status != 204 || a.asker.Load() != nil {
		t.Errorf("AI still on after deleting the key: %d", status)
	}
	// A key in the environment works without anything saved, and only the model may be chosen here.
	t.Setenv("ANTHROPIC_API_KEY", second)
	if status := put(admin, "", "claude-haiku-5-5"); status != 204 {
		t.Errorf("model with the server's key: %d", status)
	}
	if body := show(); body["source"] != "server" || body["ending"] != "" {
		t.Errorf("setup shown as %v", body)
	}
}
