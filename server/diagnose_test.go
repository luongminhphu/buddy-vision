package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type withKey struct {
	key string
	to  http.RoundTripper
}

func (k withKey) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+k.key)
	return k.to.RoundTrip(r)
}

// Claude reads through a real MCP client, and nothing private of the home comes out, whichever tool is asked.
func TestDiagnosis(t *testing.T) {
	noted.mu.Lock() // the other tests have filled it, and only the slowest queries are listed
	clear(noted.problems)
	clear(noted.requests)
	clear(noted.queries)
	noted.mu.Unlock()
	a, f := testApp(t), newFakeCamera(t, "Generic")
	cam := f.camera()
	cam.Name, cam.Username, cam.Password = "Phòng ngủ Lan", "chunha", "mat khau rieng"
	a.store.saveCamera(cam)
	a.store.putUser("google", "lan@gmail.com", admin)
	u, err := a.store.signIn("google", "lan@gmail.com", "g1", "Nguyễn Lan")
	if err != nil {
		t.Fatal(err)
	}
	token, _ := a.store.createSession(u.ID)
	if _, err := a.store.db.Exec(`INSERT INTO questions (text, every_minutes) VALUES ($1, 0)`, "Bé Na ngủ chưa?"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.db.Exec(`INSERT INTO subjects (kind, name, note, auto) VALUES ('person', $1, '', false)`, "Bà Tư"); err != nil {
		t.Fatal(err)
	}
	a.conn(context.Background(), cam.ID)
	a.store.keepSamples(a.measure(context.Background(), cam, true, 900*time.Millisecond, time.Now()))

	log := slog.New(noteLog{slog.NewTextHandler(io.Discard, nil)})
	log.Warn("live stream ended", "stream", cam.ID+"/main/TICKETTICKET", "err", errors.New(`rtsp://chunha:mat@192.168.1.20/s: Phòng ngủ Lan said "Bà Tư": 401, mat khau rieng`))
	log.Warn("sign-in refused: not a member", "provider", "google", "principal", "stranger@gmail.com")
	log.Warn("forbidden", "user", u.ID, "role", "viewer", "method", "GET", "path", "/api/secret-path")
	log.Info("audit", "user", u.ID)
	_, err = a.store.db.Exec(`INSERT INTO diagnosis (id, key_hash, user_id, created_at) VALUES (2, 'x', $1, 0)`, u.ID)
	log.Error("not kept", "err", err)

	p := newPhone(t, a)
	made := func() diagnosis {
		t.Helper()
		status, body := p.api("PUT", "/api/diagnosis", token, nil)
		var d diagnosis
		if err := json.Unmarshal([]byte(body), &d); status != 200 || err != nil || d.Key == "" {
			t.Fatalf("%d %s", status, body)
		}
		return d
	}
	connect := func(key string) (*mcp.ClientSession, error) {
		return mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(context.Background(),
			&mcp.StreamableClientTransport{Endpoint: p.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: withKey{key, p.srv.Client().Transport}}, MaxRetries: -1}, nil)
	}
	step := func(key, step string, want int) {
		t.Helper()
		r, _ := http.NewRequest("POST", p.srv.URL+"/mcp/step", strings.NewReader(step))
		r.Header.Set("Authorization", "Bearer "+key)
		answer, err := p.srv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		answer.Body.Close()
		if answer.StatusCode != want {
			t.Errorf("step %q: %d", step, answer.StatusCode)
		}
	}
	d := made()
	step("bvd_other", "started", 401)
	step("", "started", 401)
	step(d.Key, "<b>anything", 400)
	step(d.Key, "install", 204)
	if _, body := p.api("GET", "/api/diagnosis", token, nil); !strings.Contains(body, `"step":"install"`) || !strings.Contains(body, `"usedAt":0`) {
		t.Errorf("the page doesn't hear of the step: %s", body)
	}
	if _, body := p.api("GET", "/api/diagnosis", token, nil); strings.Contains(body, d.Key) || !strings.Contains(body, `"on":true`) {
		t.Errorf("shown afterwards: %s", body)
	}
	s, err := connect(d.Key)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tools, err := s.ListTools(context.Background(), nil)
	if err != nil || len(tools.Tools) != 5 {
		t.Fatalf("%v %v", tools, err)
	}
	all := ""
	for _, tool := range tools.Tools {
		if !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s may write", tool.Name)
		}
		got, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: tool.Name, Arguments: map[string]any{}})
		if err != nil || got.IsError {
			t.Fatalf("%s: %+v %v", tool.Name, got, err)
		}
		all += got.Content[0].(*mcp.TextContent).Text
	}
	for _, private := range []string{"Lan", "Phòng", "chunha", "rieng", "192.168", "127.0.0.1", "gmail", "Bà Tư", "Bé Na", "secret-path", "TICKET", token, hashToken(token), d.Key, hashToken(d.Key)} {
		if strings.Contains(all, private) {
			at := strings.Index(all, private)
			t.Errorf("%q came out: %s", private, all[max(0, at-80):at+20])
		}
	}
	for _, useful := range []string{"live stream ended", "camera=" + cam.ID, "sign-in refused: not a member", "sqlstate=23514 diagnosis.diagnosis_id_check", "INSERT INTO camera_samples", "PUT /api/diagnosis", "Slow to answer", `"answerMs":900`} {
		if !strings.Contains(all, useful) {
			t.Errorf("%q is missing in %s", useful, all)
		}
	}
	if strings.Contains(all, `"audit"`) {
		t.Error("an ordinary line was taken for a problem")
	}
	if _, body := p.api("GET", "/api/activity", token, nil); !strings.Contains(body, "Claude đọc số liệu chẩn đoán") {
		t.Errorf("the use is not in the activity: %s", body)
	}

	// Every way to end it.
	refused := func(what, key string) {
		t.Helper()
		if s, err := connect(key); err == nil {
			s.Close()
			t.Errorf("%s: the key still works", what)
		}
	}
	old := d.Key
	d = made()
	refused("a new key", old)
	if _, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: "overview"}); err == nil {
		t.Error("whoever was connected with the old key stays in")
	}
	a.store.db.Exec(`UPDATE diagnosis SET created_at = $1`, time.Now().Add(-diagnosisLife).Unix())
	refused("30 days", d.Key)
	d = made()
	a.store.db.Exec(`UPDATE users SET role = 'operator'`)
	refused("no admin any more", d.Key)
	refused("a session instead of a key", token)
	a.store.db.Exec(`UPDATE users SET role = 'admin'`)
	if s, err := connect(d.Key); err != nil {
		t.Error(err)
	} else {
		s.Close()
	}
	if status, _ := p.api("DELETE", "/api/diagnosis", token, nil); status != 204 {
		t.Errorf("turn off: %d", status)
	}
	refused("turned off", d.Key)
}

func TestMask(t *testing.T) {
	for in, want := range map[string]string{
		`Get "https://api.cloudflare.com/x?token=1": dial tcp 104.16.1.2:443: i/o timeout`: `Get "[url] dial tcp [address]: i/o timeout`,
		`dial tcp: lookup cam-ngu on 127.0.0.11:53: no such host`:                          `dial tcp: lookup [host] on [address]: no such host`,
		`user=admin_password=tlJwpbo6_channel=1.sdp: Invalid data`:                         `[secret] Invalid data`,
		`[rtsp @ 0x7f3a9c] method DESCRIBE failed: 401 Unauthorized`:                       `[rtsp @ 0x] method DESCRIBE failed: 401 Unauthorized`,
		`mail to ba@nha.vn refused by smtp.nha.vn`:                                         `mail to [email] refused by [host]`,
		`no route to [fe80::1%eth0]:554 or aa:bb:cc:dd:ee:ff`:                              `no route to [address] or [address]`,
		`context deadline exceeded`:                                                        `context deadline exceeded`,
		`key abcdefghij0123456789ABCDEFGHIJ refused`:                                       `key [token] refused`,
	} {
		if got := mask(in); got != want {
			t.Errorf("%s\n got %s\nwant %s", in, got, want)
		}
	}
}

func TestCancelledRequestIsNoFailure(t *testing.T) {
	gone, leave := context.WithCancel(t.Context())
	leave()
	for _, x := range []struct {
		name string
		ctx  context.Context
		err  error
		want int
	}{
		{"the page was closed", gone, context.Canceled, 499},
		{"closed while the camera was asked", gone, fmt.Errorf("%w: %w", errCameraUnreachable, context.Canceled), 499},
		{"the camera failed as well", gone, cameraFault{Reason: "broken"}, http.StatusBadGateway},
		{"the camera is away", t.Context(), errCameraUnreachable, http.StatusBadGateway},
		{"stopped by the server itself", t.Context(), context.Canceled, http.StatusInternalServerError},
	} {
		w := httptest.NewRecorder()
		fail(w, httptest.NewRequestWithContext(x.ctx, "GET", "/", nil), x.err)
		if w.Code != x.want {
			t.Errorf("%s: %d, want %d", x.name, w.Code, x.want)
		}
	}
}
