package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeMail is a mail server on port 2525 that only takes the password "right".
func fakeMail(t *testing.T, cert tls.Certificate) chan string {
	l, err := net.Listen("tcp", "127.0.0.1:2525")
	if err != nil {
		t.Skip("port 2525 is taken: ", err)
	}
	t.Cleanup(func() { l.Close() })
	got := make(chan string, 10)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				say := func(s string) { io.WriteString(conn, s+"\r\n") }
				r := bufio.NewReader(conn)
				say("220 hi")
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					switch verb, _, _ := strings.Cut(strings.TrimSpace(line), " "); verb {
					case "EHLO":
						say("250-hi\r\n250-AUTH PLAIN\r\n250 STARTTLS")
					case "STARTTLS":
						say("220 go")
						conn = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}})
						r = bufio.NewReader(conn)
					case "AUTH":
						if !strings.Contains(line, "AGFAeC52bgByaWdodA==") { // \0a@x.vn\0right
							say("535 no")
							continue
						}
						say("235 ok")
					case "DATA":
						say("354 go")
						var text strings.Builder
						for {
							line, err := r.ReadString('\n')
							if err != nil || line == ".\r\n" {
								break
							}
							text.WriteString(line)
						}
						got <- text.String()
						say("250 ok")
					case "QUIT":
						say("221 bye")
						return
					default:
						say("250 ok")
					}
				}
			}()
		}
	}()
	return got
}

func TestAlertChannels(t *testing.T) {
	posts := make(chan string, 10)
	refuse := false
	hook := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if refuse {
			w.WriteHeader(404)
			return
		}
		posts <- string(raw)
		w.WriteHeader(202)
	}))
	defer hook.Close()
	mails := fakeMail(t, hook.TLS.Certificates[0])
	mailRoots = x509.NewCertPool()
	mailRoots.AddCert(hook.Certificate())
	guarded := webhookClient
	defer func() { webhookClient, mailRoots = guarded, nil }()

	a := testApp(t)
	a.sendMail, a.public = a.sendCode, "https://home.example"
	a.providers = []*provider{{ID: "google", Name: "Google"}}
	tokens := map[role]string{}
	for _, m := range []role{admin, operator} {
		a.store.putUser("google", string(m)+"@x.vn", m)
		u, _ := a.store.signIn("google", string(m)+"@x.vn", string(m), string(m))
		tokens[m], _ = a.store.createSession(u.ID)
	}
	p := newPhone(t, a)
	call := func(method, path string, body any) (int, string) { return p.api(method, path, tokens[admin], body) }
	if status, _ := p.api("PUT", "/api/channels/teams", tokens[operator], map[string]any{"target": hook.URL, "on": true}); status != 403 {
		t.Errorf("an operator set a channel: %d", status)
	}

	// The real client refuses the home network, and a name that isn't Discord's.
	if err := postWebhook(hook.URL, "x"); err == nil || len(posts) > 0 {
		t.Error("a webhook reached the home network")
	}
	for kind, target := range map[string]string{"teams": "http://example.com/x", "discord": "https://example.com/api/webhooks/1/x", "email": "nobody", "sms": "https://example.com/x"} {
		if status, _ := call("PUT", "/api/channels/"+kind, map[string]any{"target": target, "on": true}); status != 400 && status != 404 {
			t.Errorf("%s took %s: %d", kind, target, status)
		}
	}
	secret := "https://hooks.example.com/workflows/very-secret-1234"
	webhookClient = hook.Client()
	webhookClient.Transport.(*http.Transport).DialContext = (&dialTo{hook.Listener.Addr().String()}).dial
	webhookClient.Transport.(*http.Transport).TLSClientConfig.ServerName = "example.com"
	refuse = true
	if status, _ := call("PUT", "/api/channels/teams", map[string]any{"target": secret, "on": true}); status != 422 {
		t.Errorf("a refused webhook was saved: %d", status)
	}
	refuse = false
	for kind, target := range map[string]string{"teams": secret, "discord": "https://discord.com/api/webhooks/1/abcd"} {
		if status, body := call("PUT", "/api/channels/"+kind, map[string]any{"target": target, "on": true}); status != 204 {
			t.Fatalf("%s: %d %s", kind, status, body)
		}
		if got := <-posts; !json.Valid([]byte(got)) || !strings.Contains(got, "gửi thử") {
			t.Errorf("%s test: %s", kind, got)
		}
	}

	// Email needs a mailbox, and a mailbox that can't send is not saved.
	if status, _ := call("PUT", "/api/channels/email", map[string]any{"target": "b@x.vn", "on": true}); status != 422 {
		t.Errorf("email without a mailbox: %d", status)
	}
	box := map[string]string{"server": "127.0.0.1:2525", "user": "a@x.vn", "password": "wrong", "to": "b@x.vn"}
	if status, body := call("PUT", "/api/mail", box); status != 422 || !strings.Contains(body, "mật khẩu") || len(a.signIns()) != 1 {
		t.Errorf("a wrong password: %d %s", status, body)
	}
	box["password"] = "right"
	if status, body := call("PUT", "/api/mail", box); status != 204 || len(a.signIns()) != 2 {
		t.Fatalf("mailbox: %d %s", status, body)
	}
	<-mails
	box["password"] = "wrong"
	if status, _ := call("PUT", "/api/mail", box); status != 422 {
		t.Errorf("a bad change was saved: %d", status)
	}
	if err := a.sendCode("b@x.vn", "12345678", "vi"); err != nil || !strings.Contains(<-mails, "12345678") {
		t.Errorf("sign-in codes stopped after a bad change: %v", err)
	}
	if status, body := call("PUT", "/api/channels/email", map[string]any{"target": "b@x.vn, C@x.vn", "on": true}); status != 204 {
		t.Fatalf("email: %d %s", status, body)
	}
	<-mails
	<-mails

	status, shown := call("GET", "/api/channels", nil)
	if status != 200 || !strings.Contains(shown, "b@x.vn,c@x.vn") || strings.Contains(shown, "very-secret") || strings.Contains(shown, "right") {
		t.Errorf("admins see %s", shown)
	}
	call("PUT", "/api/channels/discord", map[string]any{"on": false}) // keeps the address
	a.tell(0, about("Cổng mở quá 5 phút", "Mở Buddy Vision để xem camera.", "c1"))
	if got := <-posts; !strings.Contains(got, "Cổng mở quá 5 phút") || !strings.Contains(got, "AdaptiveCard") {
		t.Errorf("Teams got %s", got)
	}
	for range 2 {
		if got := <-mails; !strings.Contains(got, "https://home.example") {
			t.Errorf("the mail is %s", got)
		}
	}
	select {
	case got := <-posts:
		t.Errorf("a channel that is off got %s", got)
	case <-time.After(200 * time.Millisecond):
	}
	if call("DELETE", "/api/mail", nil); len(a.signIns()) != 1 {
		t.Error("the mailbox was not deleted")
	}
}

// dialTo connects to one place whatever the name.
type dialTo struct{ address string }

func (d *dialTo) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	return new(net.Dialer).DialContext(ctx, "tcp", d.address)
}
