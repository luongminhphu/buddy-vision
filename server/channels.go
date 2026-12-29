package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/textproto"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// Alerts can also go to email, a Teams channel and a Discord channel. Only words are sent, never pictures.
// Whoever reads a channel sees the alerts of every camera, so only admins set them up.

var channelKinds = []string{"email", "teams", "discord"}

type channel struct {
	kind, target, language string // target: email addresses joined with commas, or a webhook address, which is a secret
	on                     bool
}

type channelNews struct {
	at  time.Time
	err error
}

// tell sends one piece of news to phones, browsers and channels.
func (a *app) tell(except int64, write func(scope) message) {
	a.push.send(a.store, except, write)
	m := write(scope{all: true, admin: true}) // admins set the channels up
	list, err := a.store.channels()
	if err != nil {
		slog.Error("alert channels", "err", err)
	}
	for _, c := range list {
		if !c.on || m.title == "" {
			continue
		}
		go func() {
			defer spoke.Caught()
			err := a.deliverTo(c, m)
			for _, wait := range []time.Duration{5 * time.Second, time.Minute} {
				if err == nil {
					break
				}
				time.Sleep(wait)
				err = a.deliverTo(c, m)
			}
			if err != nil {
				slog.Warn("alert not sent", "channel", c.kind, "err", err)
			}
			a.mu.Lock()
			a.channelNews[c.kind] = channelNews{time.Now(), err}
			a.mu.Unlock()
		}()
	}
}

// deliverTo sends one message. What it returns is safe to log and to show: a webhook address never gets into it.
func (a *app) deliverTo(c channel, m message) error {
	m = m.in(c.language)
	open := inLanguage(c.language, "Mở Buddy Vision")
	switch c.kind {
	case "email":
		box := a.mail.Load()
		if box == nil {
			return channelRefusal("Chưa có hộp thư gửi. Hãy thiết lập hộp thư gửi trước.")
		}
		for to := range strings.SplitSeq(c.target, ",") {
			if err := box.write(to, m.title, m.body, "", a.public); err != nil {
				return mailRefusal(err)
			}
		}
		return nil
	case "teams":
		text := func(s, weight string) map[string]any {
			return map[string]any{"type": "TextBlock", "text": s, "wrap": true, "weight": weight}
		}
		card := map[string]any{"$schema": "http://adaptivecards.io/schemas/adaptive-card.json", "type": "AdaptiveCard", "version": "1.2",
			"body": []any{text(m.title, "Bolder"), text(m.body, "Default")}, "actions": []any{map[string]string{"type": "Action.OpenUrl", "title": open, "url": a.public}}}
		return postWebhook(c.target, map[string]any{"type": "message", "attachments": []any{map[string]any{
			"contentType": "application/vnd.microsoft.card.adaptive", "contentUrl": nil, "content": card}}})
	default:
		return postWebhook(c.target, map[string]any{"username": "Buddy Vision", "allowed_mentions": map[string]any{"parse": []string{}},
			"embeds": []any{map[string]string{"title": m.title, "description": m.body + "\n[" + open + "](" + a.public + ")"}}})
	}
}

// webhookClient can't be led into the home network: it looks at the address it really connects to, and follows nothing.
var webhookClient = &http.Client{Timeout: 20 * time.Second,
	Transport: &http.Transport{DialContext: (&net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		if to, err := netip.ParseAddrPort(address); err != nil || !isPublic(to.Addr()) {
			return errors.New("not a public address")
		}
		return nil
	}}).DialContext, TLSHandshakeTimeout: 10 * time.Second},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func postWebhook(address string, message any) error {
	raw, err := json.Marshal(message)
	if err != nil {
		return err
	}
	req, err := http.NewRequest("POST", address, bytes.NewReader(raw))
	if err != nil {
		return channelRefusal("Địa chỉ webhook không hợp lệ. Hãy sao chép lại.")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "BuddyVision (https://github.com/luongminhphu/buddy-vision, 1)")
	res, err := webhookClient.Do(req)
	if err != nil {
		var inner *url.Error
		if errors.As(err, &inner) {
			err = inner.Err // without the address
		}
		slog.Info("webhook not reached", "err", err)
		return channelRefusal("Không kết nối được tới địa chỉ này. Hãy sao chép lại từ kênh rồi dán.")
	}
	defer res.Body.Close()
	io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
	switch {
	case res.StatusCode >= 200 && res.StatusCode < 300:
		return nil
	case res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500:
		return channelRefusal("Dịch vụ nhận tin đang bận. Hãy thử lại sau ít phút.")
	}
	slog.Info("webhook refused", "status", res.StatusCode)
	return channelRefusal("Kênh này từ chối tin. Hãy tạo webhook mới rồi dán lại.")
}

func channelRefusal(message string) error {
	return apiError{http.StatusUnprocessableEntity, "channel", message}
}

func mailRefusal(err error) error {
	slog.Info("mail not sent", "err", err)
	var refused *textproto.Error
	if errors.As(err, &refused) {
		if refused.Code == 534 || refused.Code == 535 {
			return apiError{http.StatusUnprocessableEntity, "account", "Máy chủ thư không nhận tên đăng nhập hoặc mật khẩu. Hãy thử mật khẩu ứng dụng. Nếu dùng Zoho, hãy xem lại loại tài khoản đã chọn."}
		}
		return channelRefusal("Máy chủ thư từ chối gửi. Hãy kiểm tra địa chỉ gửi và địa chỉ nhận.")
	}
	return channelRefusal("Không kết nối được tới máy chủ thư. Hãy kiểm tra tên máy chủ và cổng.")
}

// checkTarget cleans what an admin typed.
func checkTarget(kind, target string) (string, error) {
	target = strings.TrimSpace(target)
	if kind == "email" {
		list := strings.FieldsFunc(target, func(r rune) bool { return strings.ContainsRune(",; \n\t", r) })
		if len(list) == 0 || len(list) > 10 {
			return "", badRequest("Hãy nhập từ 1 đến 10 địa chỉ email.")
		}
		for i := range list {
			var err error
			if list[i], err = checkPrincipal("email", list[i]); err != nil {
				return "", err
			}
		}
		return strings.Join(slices.Compact(list), ","), nil
	}
	u, err := url.Parse(target)
	if err != nil || len(target) > 2000 || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Port() != "" && u.Port() != "443" {
		return "", badRequest("Địa chỉ webhook không hợp lệ. Hãy sao chép lại.")
	}
	if kind == "discord" {
		if u.Host != "discord.com" && !strings.HasSuffix(u.Host, ".discord.com") && u.Host != "discordapp.com" || !strings.Contains(u.Path, "/webhooks/") {
			return "", badRequest("Đây không phải địa chỉ webhook của Discord.")
		}
	}
	return target, nil
}

func (a *app) getChannels(w http.ResponseWriter, r *request) error {
	list, err := a.store.channels()
	if err != nil {
		return err
	}
	type shown struct {
		Kind   string `json:"kind"`
		On     bool   `json:"on"`
		Target string `json:"target"` // the addresses, or enough of a webhook to recognise it; "" when not set up
		SentAt int64  `json:"sentAt"` // 0: nothing since the server started
		Error  string `json:"error"`
	}
	out := []shown{}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, kind := range channelKinds {
		s := shown{Kind: kind}
		if i := slices.IndexFunc(list, func(c channel) bool { return c.kind == kind }); i >= 0 {
			s.On, s.Target = list[i].on, list[i].target
			if kind != "email" {
				s.Target = hostOf(s.Target) + "/…" + s.Target[len(s.Target)-4:]
			}
			if news := a.channelNews[kind]; !news.at.IsZero() {
				s.SentAt = news.at.Unix()
				if refused := (apiError{}); errors.As(news.err, &refused) {
					s.Error = said(w, refused.message)
				}
			}
		}
		out = append(out, s)
	}
	m, source := a.mail.Load(), ""
	account := map[string]string{}
	if m != nil {
		source = "server"
		if m != a.envMail {
			source = "app"
		}
		account = map[string]string{"server": m.addr, "user": m.user, "from": m.from}
	}
	account["source"] = source
	if a.envMail != nil {
		account["spare"] = "server" // what is used once the app's own mailbox is removed
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": out, "mail": account})
	return nil
}

// putChannel saves a new target only after a test message has arrived there.
func (a *app) putChannel(w http.ResponseWriter, r *request) error {
	var in struct {
		Target string
		On     bool
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	c, err := a.channelByPath(r)
	if err != nil && !(errors.Is(err, errNotFound) && in.Target != "" && slices.Contains(channelKinds, r.PathValue("kind"))) {
		return err
	}
	c.kind, c.on, c.language = r.PathValue("kind"), in.On, languageOf(r.Request)
	if in.Target != "" {
		if c.target, err = checkTarget(c.kind, in.Target); err != nil {
			return err
		}
		if err := a.testChannel(c); err != nil {
			return err
		}
	}
	if err := a.store.saveChannel(c); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) testChannel(c channel) error {
	return a.deliverTo(c, message{title: "Buddy Vision gửi thử", body: "Kênh này sẽ nhận cảnh báo của cả nhà."})
}

func (a *app) tryChannel(w http.ResponseWriter, r *request) error {
	c, err := a.channelByPath(r)
	if err != nil {
		return err
	}
	if err := a.testChannel(c); err != nil {
		return err
	}
	a.mu.Lock()
	a.channelNews[c.kind] = channelNews{time.Now(), nil}
	a.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) channelByPath(r *request) (channel, error) {
	list, err := a.store.channels()
	if err != nil {
		return channel{}, err
	}
	i := slices.IndexFunc(list, func(c channel) bool { return c.kind == r.PathValue("kind") })
	if i < 0 {
		return channel{}, errNotFound
	}
	return list[i], nil
}

func (a *app) removeChannel(w http.ResponseWriter, r *request) error {
	if _, err := a.store.db.Exec(`DELETE FROM channels WHERE kind = $1`, r.PathValue("kind")); err != nil {
		return err
	}
	a.mu.Lock()
	delete(a.channelNews, r.PathValue("kind"))
	a.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *store) channels() ([]channel, error) {
	rows, err := s.db.Query(`SELECT kind, target_enc, is_on, language FROM channels ORDER BY kind`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []channel
	for rows.Next() {
		var c channel
		var sealed []byte
		if err := rows.Scan(&c.kind, &sealed, &c.on, &c.language); err != nil {
			return nil, err
		}
		raw, err := s.open(sealed)
		if err != nil {
			slog.Error("alert channel not read", "channel", c.kind, "err", err)
			continue // it can be set up again
		}
		c.target = string(raw)
		list = append(list, c)
	}
	return list, rows.Err()
}

func (s *store) saveChannel(c channel) error {
	_, err := s.db.Exec(`INSERT INTO channels (kind, target_enc, is_on, language) VALUES ($1, $2, $3, $4)
		ON CONFLICT (kind) DO UPDATE SET target_enc = excluded.target_enc, is_on = excluded.is_on, language = excluded.language`, c.kind, s.seal([]byte(c.target)), c.on, c.language)
	return err
}

// The mailbox that alerts and sign-in codes are sent from can be set in the app too, which wins over .env.

// loadMail applies what is saved. What can't be read leaves the environment's, so that sign-in codes still go out.
func (a *app) loadMail() (err error) {
	if a.envMail, err = mailerFromEnv(); err != nil {
		return err
	}
	a.mail.Store(a.envMail)
	m, err := a.store.mailbox()
	if err != nil {
		slog.Error("saved mailbox not used", "err", err)
	} else if m != nil {
		a.mail.Store(m)
	}
	return nil
}

// sendCode falls back to the environment's mailbox, so one that stopped working in the app locks nobody out.
func (a *app) sendCode(to, code, language string) error {
	m := a.mail.Load()
	if m == nil {
		return errors.New("no mailbox")
	}
	err := m.send(to, code, language)
	if err != nil && a.envMail != nil && a.envMail != m {
		slog.Warn("sign-in code sent from the other mailbox", "err", err)
		err = a.envMail.send(to, code, language)
	}
	return err
}

// signIns are the ways to sign in now. The one by email comes and goes with the mailbox.
func (a *app) signIns() []*provider {
	ways := a.currentProviders()
	if a.mail.Load() != nil {
		ways = append(ways, &provider{ID: "email", Name: "email"})
	}
	if a.passkeys != nil && a.store.anyPasskey() {
		ways = append([]*provider{{ID: "passkey", Name: "passkey"}}, ways...)
	}
	return ways
}

// putMail saves a mailbox only after it has sent a test message.
func (a *app) putMail(w http.ResponseWriter, r *request) error {
	var in struct{ Server, User, Password, From, To string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	old := a.mail.Load()
	m, err := newMailer(strings.TrimSpace(in.Server), strings.TrimSpace(in.User), in.Password, strings.TrimSpace(in.From))
	if err != nil {
		return badRequest("Hãy nhập máy chủ thư dạng smtp.gmail.com:587 và địa chỉ gửi đúng.")
	}
	if _, port, _ := net.SplitHostPort(m.addr); !slices.Contains([]string{"25", "465", "587", "2525"}, port) {
		return badRequest("Máy chủ thư dùng cổng 587 hoặc 465.")
	}
	if in.Password == "" && old != nil && old.addr == m.addr && old.user == m.user { // never send a saved password to another server
		m.password = old.password
	}
	to, err := checkPrincipal("email", in.To)
	if err != nil {
		return err
	}
	language := languageOf(r.Request)
	if err := m.write(to, inLanguage(language, "Buddy Vision gửi thử"), inLanguage(language, "Hộp thư này gửi được cảnh báo và mã đăng nhập."), "", a.public); err != nil {
		return mailRefusal(err)
	}
	if err := a.store.saveMailbox(m); err != nil {
		return err
	}
	a.mail.Store(m)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// removeMail goes back to the environment's mailbox, or to none.
func (a *app) removeMail(w http.ResponseWriter, r *request) error {
	if a.envMail == nil && (len(a.currentProviders()) == 0 || r.user.Provider == "email") {
		return channelRefusal("Bạn đang đăng nhập bằng mã gửi từ hộp thư này, nên chưa xoá được.")
	}
	if _, err := a.store.db.Exec(`DELETE FROM mailbox`); err != nil {
		return err
	}
	a.mail.Store(a.envMail)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *store) mailbox() (*mailer, error) {
	var server, username, sender string
	var sealed []byte
	err := s.db.QueryRow(`SELECT server, username, password_enc, sender FROM mailbox`).Scan(&server, &username, &sealed, &sender)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	password, err := s.open(sealed)
	if err != nil {
		return nil, err
	}
	return newMailer(server, username, string(password), sender)
}

func (s *store) saveMailbox(m *mailer) error {
	_, err := s.db.Exec(`INSERT INTO mailbox (id, server, username, password_enc, sender) VALUES (1, $1, $2, $3, $4)
		ON CONFLICT (id) DO UPDATE SET server = excluded.server, username = excluded.username, password_enc = excluded.password_enc, sender = excluded.sender`,
		m.addr, m.user, s.seal([]byte(m.password)), m.from)
	return err
}
