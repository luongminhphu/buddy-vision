package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// What a hub does while it is the second one, see pair.go. Its database can only be read. deploy/docker/db.sh, in the
// database's container, takes the copy when hubDir/copy asks for one.

const (
	goneAfter   = 3 * time.Minute  // longer than the leader needs to start again after an update
	brokenAfter = 10 * time.Minute // connected, and still no changes come in
	takeWithin  = 10 * time.Second // to catch up with the leader's last change
	freeFor     = 30 * time.Second // the shared address is here before this machine leads by itself
	againAfter  = time.Hour        // between two whole copies, or two updates
	provenAfter = 2 * time.Minute  // connected to the new leader, before what this machine has from its own lead goes
)

type second struct {
	*app
	leader leaderStatus

	mu      sync.Mutex
	session *yamux.Session
	since   time.Time // when that began
	removed bool      // the leader doesn't know this machine any more
	expired bool      // the code of the installation
	ready   bool      // a whole copy is here
	flowed  time.Time // when changes last came in
	ticket  string    // in the link that lets an admin take over; "" while the leader is there
	taking  sync.Mutex
}

// follows says whether this machine starts as the second.
func (p *pair) follows() bool {
	s := p.now()
	return s.Second || s.Key == "" && os.Getenv("BV_FOLLOW") != ""
}

func follow(p *pair, database, public string, key []byte) error {
	st, err := openCopy(database, key)
	if err != nil {
		return err
	}
	defer st.db.Close()
	s := &second{app: &app{store: st, pair: p, public: public}}
	a := s.app
	a.push = &pusher{}
	if a.push.apple, err = applePusherFromEnv(); err != nil {
		return err
	}
	if a.push.web, err = newWebPusher(key, public); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	a.restart = stop
	path := filepath.Join(hubDir, ".s.PGSQL.5433")
	os.Remove(path) // of the server before this one
	door, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	defer door.Close()
	if err := os.Chmod(path, 0o777); err != nil { // only the containers of this program share this folder
		return err
	}
	go spoke.Steady(ctx, func(context.Context) { s.carryCopies(door) })
	go spoke.Steady(ctx, s.keepLink)
	go spoke.Steady(ctx, s.watchCopy)
	go spoke.Steady(ctx, s.watchLeader)
	go spoke.Steady(ctx, watchSystem)
	go spoke.Steady(ctx, func(ctx context.Context) { a.watchCertificate(ctx, false) })
	srv := &http.Server{Addr: firstNonEmpty(os.Getenv("BV_LISTEN"), ":8080"), Handler: s.routes(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute}
	failed := make(chan error, 1)
	go func() { failed <- a.serve(srv) }()
	slog.Info("this is the second hub", "addr", srv.Addr)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}

// openCopy opens a database that may not be there yet, and changes nothing in it.
func openCopy(url string, key []byte) (*store, error) {
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	config, err := pgx.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	config.ConnectTimeout = 5 * time.Second
	db := stdlib.OpenDB(*config)
	db.SetMaxOpenConns(5)
	db.SetConnMaxIdleTime(time.Minute)
	return &store{db: db, key: key, aead: aead}, nil
}

/* ---------- the connection to the leader ---------- */

func (s *second) join(ctx context.Context) error {
	if s.pair.now().Key == "" { // kept first, so that a lost answer does not leave the leader with a key nobody has
		if err := s.pair.change(func(p *pairState) {
			p.Key, p.Second, p.PeerAt, p.Code = spoke.NewKey(), true, os.Getenv("BV_FOLLOW_AT"), os.Getenv("BV_FOLLOW")
		}); err != nil {
			return err
		}
	}
	mine := s.pair.now()
	host, _ := os.Hostname()
	body, _ := json.Marshal(pairJoin{Code: mine.Code, Key: s.pair.config(s.public).Public(), At: ownAddress(), Host: host})
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", s.public+"/hub/join", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := spoke.ClientAt(mine.PeerAt).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return spoke.ErrCode
	}
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	var w pairWelcome
	if err := json.NewDecoder(io.LimitReader(resp.Body, 10000)).Decode(&w); err != nil {
		return err
	}
	if !spoke.ValidKey(w.Key) {
		return errors.New("the leader has no key")
	}
	return s.pair.change(func(p *pairState) {
		p.PeerKey, p.PeerAt, p.Term, p.Address, p.Code = w.Key, w.At, w.Term, w.Address, ""
	})
}

func (s *second) keepLink(ctx context.Context) {
	for wait, turn := time.Second, 0; ctx.Err() == nil; turn++ {
		if s.pair.now().PeerKey == "" {
			err := s.join(ctx)
			s.mu.Lock()
			s.expired = errors.Is(err, spoke.ErrCode)
			s.mu.Unlock()
			if err != nil {
				slog.Warn("not joined to the leading hub", "err", err)
				sleep(ctx, 15*time.Second)
			}
			continue
		}
		// Straight to the machine, or to whichever has the shared address, or the way from outside.
		state := s.pair.now()
		ways := []string{state.PeerAt, "", ""}
		if state.Address != "" {
			ways[1] = net.JoinHostPort(state.Address, "443")
		}
		started := time.Now()
		err := s.once(ctx, ways[turn%len(ways)])
		if errors.Is(err, spoke.ErrRemoved) {
			s.mu.Lock()
			s.removed = true
			s.mu.Unlock()
			sleep(ctx, time.Minute)
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > time.Minute {
			wait, turn = time.Second, -1
		}
		slog.Info("not connected to the leading hub", "err", err)
		sleep(ctx, wait)
		wait = min(wait*2, 15*time.Second)
	}
}

func (s *second) once(ctx context.Context, at string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	config := s.pair.config(s.public)
	session, _, err := config.Dial(ctx, "/hub/link", at, config.Headers())
	if err != nil {
		return err
	}
	defer session.Close()
	defer context.AfterFunc(ctx, func() { session.Close() })()
	slog.Info("connected to the leading hub")
	s.mu.Lock()
	s.session, s.since, s.removed = session, time.Now(), false
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.session = nil
		s.mu.Unlock()
	}()
	for {
		stream, err := session.Accept()
		if err != nil {
			return err
		}
		go s.serve(ctx, stream)
	}
}

func (s *second) serve(ctx context.Context, stream net.Conn) {
	defer spoke.Caught()
	defer stream.Close()
	call, err := spoke.ReadCall(stream)
	if err != nil {
		return
	}
	var reply spoke.Reply
	switch call.Do {
	case "status":
		reply.Data, err = s.status(call.Data)
	case "lead":
		var order leadOrder
		if err = json.Unmarshal(call.Data, &order); err == nil {
			err = s.lead(ctx, order)
		}
	case "update":
		if !readUpdate(time.Now()).Installed {
			err = errors.New("no update helper")
		} else {
			err = os.WriteFile(filepath.Join(updateDir, "ask", "update"), nil, 0o644)
		}
	default:
		err = errors.New("unknown call")
	}
	if err != nil {
		reply.Error = err.Error()
	}
	json.NewEncoder(stream).Encode(reply)
}

func (s *second) status(raw json.RawMessage) (json.RawMessage, error) {
	var leader leaderStatus
	if err := json.Unmarshal(raw, &leader); err != nil {
		return nil, err
	}
	if err := s.pair.change(func(p *pairState) { p.Term, p.Address, p.PeerAt = leader.Term, leader.Address, leader.At }); err != nil {
		return nil, err
	}
	host, _ := os.Hostname()
	s.mu.Lock()
	s.leader = leader
	ready := s.ready
	s.mu.Unlock()
	return json.Marshal(secondStatus{Host: host, At: ownAddress(), Version: appVersion, Ready: ready, HTTPS: httpsAddress() != "", Update: readUpdate(time.Now())})
}

// carryCopies takes the replication's connections, which the database makes to a socket beside its own, to the leader.
func (s *second) carryCopies(door net.Listener) {
	for {
		conn, err := door.Accept()
		if err != nil {
			return
		}
		go func() {
			defer spoke.Caught()
			defer conn.Close()
			s.mu.Lock()
			session := s.session
			s.mu.Unlock()
			if session == nil {
				return
			}
			stream, err := session.OpenStream()
			if err != nil {
				return
			}
			defer stream.Close()
			stream.SetDeadline(time.Now().Add(20 * time.Second))
			if json.NewEncoder(stream).Encode(spoke.Call{Do: "database"}) != nil {
				return
			}
			line, err := spoke.ReadLine(stream)
			var reply spoke.Reply
			if err != nil || json.Unmarshal(line, &reply) != nil || reply.Error != "" {
				slog.Warn("the leader's database is not reached", "err", firstNonEmpty(reply.Error, "no answer"))
				return
			}
			stream.SetDeadline(time.Time{})
			spoke.Carry(conn, stream)
		}()
	}
}

/* ---------- the copy ---------- */

func (s *second) watchCopy(ctx context.Context) {
	var asked, still time.Time // the last whole copy asked for; since when no changes come in
	for ; ctx.Err() == nil; sleep(ctx, 5*time.Second) {
		s.mu.Lock()
		linked, since := s.session != nil, s.since
		s.mu.Unlock()
		var copying, flowing bool
		err := s.store.db.QueryRowContext(ctx, `SELECT pg_is_in_recovery(), EXISTS (SELECT FROM pg_stat_wal_receiver WHERE status = 'streaming')`).Scan(&copying, &flowing)
		s.mu.Lock()
		if err == nil || !linked { // a database that starts again for a moment changes nothing
			s.ready = err == nil && copying
		}
		if err == nil && copying && flowing && linked {
			s.flowed = time.Now()
		}
		s.mu.Unlock()
		if err != nil || !linked {
			still = time.Time{}
			continue
		}
		if flowing {
			still = time.Time{}
			continue
		}
		if still.IsZero() {
			still = time.Now()
		}
		if copying && (time.Since(still) < brokenAfter || time.Since(asked) < againAfter) {
			continue
		}
		if s.pair.now().Own {
			if time.Since(since) < provenAfter {
				continue
			}
			if err := s.pair.change(func(p *pairState) { p.Own, p.Update = false, false }); err != nil {
				slog.Error("no copy asked for", "err", err)
				continue
			}
		}
		if asked.IsZero() || copying {
			if err := writeSafely(filepath.Join(hubDir, "copy"), []byte(rand.Text()), 0o644); err != nil {
				slog.Error("no copy asked for", "err", err)
				continue
			}
			asked = time.Now()
			slog.Info("the whole database is copied from the leading hub")
		}
		if err := s.endDatabase(ctx); err != nil {
			slog.Info("the database ends", "err", err)
		}
		sleep(ctx, 10*time.Second)
	}
}

// endDatabase: when it starts again, it looks at that file.
func (s *second) endDatabase(ctx context.Context) error {
	if onBuddyOS() {
		_, err := askInit("again buddy-db")
		return err
	}
	// Nothing here can reach its container.
	_, err := s.store.db.ExecContext(ctx, `COPY (SELECT 1) TO PROGRAM 'kill -INT $(head -n 1 "$PGDATA/postmaster.pid")'`)
	return err
}

func (s *second) lead(ctx context.Context, order leadOrder) error {
	if order.Term <= s.pair.now().Term {
		return errors.New("an old order")
	}
	s.mu.Lock()
	ready := s.ready
	s.mu.Unlock()
	if !ready {
		return errors.New("the copy is not complete")
	}
	soon, cancel := context.WithTimeout(ctx, takeWithin)
	defer cancel()
	for ; ; sleep(soon, 100*time.Millisecond) {
		var there bool
		if err := s.store.db.QueryRowContext(soon, `SELECT pg_last_wal_replay_lsn() >= $1::pg_lsn`, order.LSN).Scan(&there); err != nil {
			return err
		}
		if there {
			break
		}
	}
	return s.take(ctx, order.Term, false)
}

// take makes this machine the leader. It starts again as one right after.
func (s *second) take(ctx context.Context, term int64, alone bool) error {
	s.taking.Lock()
	defer s.taking.Unlock()
	if !s.pair.now().Second {
		return nil
	}
	if ctx.Err() != nil { // the leader is gone meanwhile, and goes on by itself
		return ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	var done bool
	if err := s.store.db.QueryRowContext(ctx, `SELECT CASE WHEN pg_is_in_recovery() THEN pg_promote(true, 15) ELSE true END`).Scan(&done); err != nil {
		return err
	}
	if !done {
		return errors.New("the database does not open")
	}
	if err := s.pair.change(func(p *pairState) { p.Second, p.Term, p.Took, p.Own = false, term, alone, false }); err != nil {
		return err
	}
	slog.Info("this hub leads now", "term", term)
	time.AfterFunc(time.Second, s.restart) // the answer goes out first
	return nil
}

/* ---------- when the leader is gone ---------- */

func (s *second) watchLeader(ctx context.Context) {
	last := time.Now()
	var updated, free time.Time
	for ; ctx.Err() == nil; sleep(ctx, pairEvery) {
		s.mu.Lock()
		linked, since, removed, ready, ticket, leader, flowed := s.session != nil, s.since, s.removed, s.ready, s.ticket, s.leader, s.flowed
		if linked && ticket != "" {
			s.ticket = ""
		}
		s.mu.Unlock()
		// On Buddy OS a restart throws away a copy that is under way.
		if linked && (ready || !onBuddyOS()) && leader.Version != "" && compareVersions(leader.Version, appVersion) > 0 && time.Since(since) > provenAfter && time.Since(updated) > againAfter {
			updated = time.Now()
			if err := os.WriteFile(filepath.Join(updateDir, "ask", "update"), []byte(askedByItself), 0o644); err != nil {
				slog.Error("update helper not asked", "err", err)
			}
		}
		state := s.pair.now()
		if linked || removed || !ready && !state.Own || state.PeerKey == "" || state.Address == "" {
			free = time.Time{}
			last = time.Now()
			hold("", "")
			continue
		}
		if ticket == "" {
			if time.Since(last) < goneAfter {
				continue
			}
			if _, err := s.pair.peerWord(ctx, s.public); err == nil { // it is there, only the connection isn't
				last = time.Now()
				continue
			}
			ticket = rand.Text()
			s.mu.Lock()
			s.ticket = ticket
			s.mu.Unlock()
			slog.Warn("the leading hub is gone", "since", last)
			go s.askAdmins(ctx, "/hub/take/"+ticket)
		}
		// The address is only taken when nobody answers there. People then reach this machine.
		hold(state.Address, "spare")
		if !state.Own && flowed.Before(last.Add(-time.Minute)) || !holds(state.Address) || !alive(ctx) {
			free = time.Time{} // the copy may be old, the leader may still be there, or this machine is the one that is cut off
			continue
		}
		if free.IsZero() {
			free = time.Now()
		}
		if time.Since(free) < freeFor {
			continue
		}
		if err := s.take(ctx, state.Term+1, true); err != nil {
			slog.Error("not taken over", "err", err)
			free = time.Time{}
		}
	}
}

// holds says whether this machine has that address, which sharedaddress.go takes only when nobody answers there. Two
// machines at the same home that can't see each other but both see the network would need a switch that hides them.
func holds(address string) bool {
	list, _ := net.InterfaceAddrs()
	return slices.ContainsFunc(list, func(a net.Addr) bool { return strings.HasPrefix(a.String(), address+"/") })
}

// alive says whether this machine is on the network: the router answers, even if only with a refusal, or the Internet.
func alive(ctx context.Context) bool {
	for _, at := range append(routerDoors(), "1.1.1.1:443") {
		conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", at)
		if err == nil {
			conn.Close()
			return true
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			return true
		}
	}
	return false
}

func routerDoors() []string {
	raw, _ := os.ReadFile("/proc/net/route")
	for line := range strings.Lines(string(raw)) {
		f := strings.Fields(line)
		if len(f) < 3 || f[1] != "00000000" {
			continue
		}
		var ip [4]byte
		if n, err := fmt.Sscanf(f[2], "%02x%02x%02x%02x", &ip[3], &ip[2], &ip[1], &ip[0]); err == nil && n == 4 {
			host := netip.AddrFrom4(ip).String()
			return []string{host + ":443", host + ":80", host + ":53"}
		}
	}
	return nil
}

// askAdmins is for when this machine doesn't take over by itself.
func (s *second) askAdmins(ctx context.Context, link string) {
	defer spoke.Caught()
	sleep(ctx, 2*time.Minute)
	s.mu.Lock()
	still := s.ticket != ""
	s.mu.Unlock()
	if ctx.Err() != nil || !still || !s.pair.now().Second {
		return
	}
	if err := s.loadMail(); err != nil { // the mailbox is in the copy
		slog.Error("no mailbox", "err", err)
	}
	s.tellAdmins(message{title: "Hub chính không trả lời", body: "Hub phụ có đủ dữ liệu và sẵn sàng thay. Bấm để chuyển sang Hub phụ.", link: link})
}

// tellAdmins reaches them by notification and by mail.
func (a *app) tellAdmins(m message) {
	a.push.send(a.store, 0, func(s scope) message {
		if !s.admin {
			return message{}
		}
		return m
	})
	box := a.mail.Load()
	users, err := a.store.users()
	if box == nil || err != nil {
		return
	}
	for _, u := range users {
		if u.Role != admin || !strings.Contains(u.Principal, "@") {
			continue
		}
		said := m.in(u.Language)
		if err := box.write(u.Principal, "Buddy Vision: "+said.title, said.body, "", a.public+m.link); err != nil {
			slog.Warn("mail to an admin not sent", "err", err)
		}
	}
}

/* ---------- the few pages of the second ---------- */

func (s *second) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(http.ResponseWriter, *http.Request) {}) // the database is away while it is copied
	mux.HandleFunc("GET /hub/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, pairWord{false, s.pair.now().Term})
	})
	mux.HandleFunc("GET /hub/take/{ticket}", func(w http.ResponseWriter, r *http.Request) {
		if s.ticketFits(r) {
			s.page(w, r, http.StatusOK, secondPage{"Chuyển sang Hub phụ?", "Hub chính không trả lời. Hub phụ có dữ liệu tới lúc Hub chính ngừng chạy. Khi Hub chính chạy lại, nó tự trở thành Hub phụ.", true})
			return
		}
		s.page(w, r, http.StatusNotFound, secondPage{"Không cần chuyển nữa", "Hub chính đã trả lời, hoặc liên kết này đã cũ. Hãy mở lại Buddy Vision.", false})
	})
	mux.HandleFunc("POST /hub/take/{ticket}", func(w http.ResponseWriter, r *http.Request) {
		if !s.ticketFits(r) {
			http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
			return
		}
		if err := s.take(r.Context(), s.pair.now().Term+1, false); err != nil {
			slog.Error("not taken over", "err", err)
			s.page(w, r, http.StatusServiceUnavailable, secondPage{"Chưa chuyển được", "Dữ liệu trên Hub phụ chưa mở được. Hãy thử lại sau một phút.", true})
			return
		}
		s.page(w, r, http.StatusOK, secondPage{"Đã chuyển", "Hub phụ đang khởi động thành Hub chính. Khoảng một phút nữa hãy mở lại Buddy Vision.", false})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if slices.ContainsFunc([]string{"/api/", "/auth/", "/spoke", "/hub/"}, func(start string) bool { return strings.HasPrefix(r.URL.Path, start) }) {
			writeError(w, http.StatusServiceUnavailable, "second", "Máy này là Hub phụ. Hãy chờ Hub chính.")
			return
		}
		s.mu.Lock()
		p := secondPage{"Đây là Hub phụ", "Máy này đang giữ một bản sao luôn mới của Hub chính.", false}
		switch {
		case s.removed:
			p.Text = "Hub chính đã gỡ máy này. Nó không còn nhận dữ liệu mới."
		case s.expired:
			p.Text = "Lệnh cài đã hết hạn. Hãy tạo lệnh mới trong Quản trị rồi chạy lại trên máy này."
		case s.ticket != "":
			p = secondPage{"Hub chính không trả lời", "Hub phụ đang kiểm tra để tự thay. Nếu nó không tự thay, quản trị viên nhận liên kết qua thông báo và email.", false}
		case !s.ready:
			p.Text = "Máy này đang chép dữ liệu từ Hub chính."
		}
		s.mu.Unlock()
		s.page(w, r, http.StatusOK, p)
	})
	return logRequests(mux)
}

func (s *second) ticketFits(r *http.Request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ticket != "" && subtle.ConstantTimeCompare([]byte(s.ticket), []byte(r.PathValue("ticket"))) == 1
}

type secondPage struct {
	Title, Text string
	Button      bool
}

func (s *second) page(w http.ResponseWriter, r *http.Request, status int, p secondPage) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src data:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	w.WriteHeader(status)
	if err := secondTemplates[languageOf(r)].Execute(w, p); err != nil {
		slog.Error("page of the second hub", "err", err)
	}
}

var secondTemplates = map[string]*template.Template{"vi": secondTemplate("vi"), "en": secondTemplate("en")}

func secondTemplate(language string) *template.Template {
	return template.Must(template.Must(loginTemplates[language].Clone()).New("second").Parse(`<!DOCTYPE html>
<html lang="` + language + `"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Buddy Vision</title>
<style>
:root{color-scheme:light dark;--bg:light-dark(#faf8f4,#161a22);--ink:light-dark(#1f2a40,#eef0f4);--accent:light-dark(#305390,#a9c1ec)}
body{font:16px/1.5 -apple-system,system-ui,sans-serif;max-width:30rem;margin:0 auto;padding:2.5rem 1.25rem;background:var(--bg);color:var(--ink)}
h1{font-size:24px;line-height:1.2}
button{display:block;width:100%;min-height:44px;margin:1.25rem 0;padding:.9rem;border:0;border-radius:12px;background:var(--accent);color:light-dark(#fff,#101a2c);font:inherit;font-weight:600;cursor:pointer}
.logo{width:4rem}
</style>
<img class="logo" src="{{logo}}" alt="">
<h1>{{t .Title}}</h1>
<p>{{t .Text}}</p>
{{if .Button}}<form method="post"><button>{{t "Chuyển sang Hub phụ"}}</button></form>{{end}}
</html>`))
}

/* ---------- the installation ---------- */

// hubEnv is what the second gets of this server's .env: everything that the example in deploy/docker names, except what
// belongs to one machine.
var hubEnv = []string{"BV_DOMAIN", "BV_PUBLIC_URL", "COMPOSE_FILE", "CLOUDFLARE_API_TOKEN", "BV_SECRET_KEY", "BV_ADMINS",
	"GOOGLE_CLIENT_ID", "GOOGLE_CLIENT_SECRET", "ENTRA_TENANT_ID", "ENTRA_CLIENT_ID", "ENTRA_CLIENT_SECRET",
	"BV_SMTP_HOST", "BV_SMTP_USER", "BV_SMTP_PASSWORD", "BV_SMTP_FROM",
	"ANTHROPIC_API_KEY", "BV_AI_MODEL", "ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN",
	"BV_APNS_KEY", "BV_APNS_KEY_ID", "BV_APNS_TEAM_ID", "BV_APNS_TOPIC", "TZ"}

func (a *app) secondScript(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if !a.pairCode(code) {
		http.NotFound(w, r)
		return
	}
	var env strings.Builder
	for _, name := range hubEnv {
		if value := os.Getenv(name); value != "" && !strings.ContainsAny(value, "\r\n") {
			fmt.Fprintf(&env, "%s='%s'\n", name, strings.ReplaceAll(value, "'", `\'`))
		}
	}
	at := ownAddress()
	fmt.Fprintf(&env, "BV_FOLLOW=%s\nBV_FOLLOW_AT=%s\n", code, at)
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	secondInstall.Execute(w, map[string]string{"Env": env.String(), "End": "END" + rand.Text(), "Leader": hostOnly(at), "Machine": machineKind()})
}
