package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	script "text/template"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
	"rsc.io/qr"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// This server is the hub. Every other home runs a spoke, which calls here over TLS and keeps that connection open.
// A camera there has an address such as 192.168.1.20.s3.spoke: its own address at home, and the number of the spoke.
// Homes may thus use the same addresses. No name server ever sees these names; dialCamera is what understands them.

var spokeName = regexp.MustCompile(`^(\d+\.\d+\.\d+\.\d+)\.s(\d+)\.spoke$`)

func spokeHost(ip string, id int64) string { return fmt.Sprintf("%s.s%d.spoke", ip, id) }

func spokeOf(host string) (id int64, far bool) {
	if m := spokeName.FindStringSubmatch(host); m != nil {
		id, _ = strconv.ParseInt(m[2], 10, 64)
	}
	return id, id != 0
}

// plainHost is the address as people know it.
func plainHost(host string) string {
	if m := spokeName.FindStringSubmatch(host); m != nil {
		return m[1]
	}
	return host
}

var errSpokeAway = errors.New("this home is not connected")

// spokeLinks are the spokes that are connected now.
// shortcut: in memory, which is right while there is one server; several replicas would have to share them.
type spokeLinks struct {
	mu    sync.Mutex
	links map[int64]*spokeLink
	fresh map[int64]bool // joined, and nobody was told yet
}

type spokeLink struct {
	id       int64
	session  *yamux.Session
	ticket   string         // lets this spoke fetch programs while it is connected
	video    *yamux.Session // a connection of its own for pictures; nil while there is none
	since    time.Time
	networks []string
	macs     map[string]string
	follows  bool // its rules, see homes.go
	ruling   sync.Mutex
	hello    spoke.Hello
	bytes    *atomic.Int64 // that came from there
	vitals   nodeVitals    // see nodes.go
	setup    setupState
	giving   sync.Mutex
	finder   *string // the sum of bv-look that it was last told of, "" for none; nil while not told
}

var hub = &spokeLinks{links: map[int64]*spokeLink{}, fresh: map[int64]bool{}}

func (h *spokeLinks) get(id int64) *spokeLink {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.links[id]
}

func (h *spokeLinks) all() (list []*spokeLink) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, l := range h.links {
		list = append(list, l)
	}
	return list
}

// drop ends a spoke's connection, if it has one. Its key decides whether it may come back.
func (h *spokeLinks) drop(id int64) {
	if l := h.get(id); l != nil {
		l.session.Close()
	}
}

// addMACs adds the network cards of the other homes under the names their cameras have here.
func (h *spokeLinks) addMACs(macs map[string]string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, l := range h.links {
		for ip, mac := range l.macs {
			macs[spokeHost(ip, l.id)] = mac
		}
	}
}

// each asks all connected homes at once.
func (h *spokeLinks) each(f func(*spokeLink)) {
	var wg spoke.Group
	for _, l := range h.all() {
		wg.Go(func() { f(l) })
	}
	wg.Wait()
}

// look learns which networks and devices each home has.
func (h *spokeLinks) look(ctx context.Context, wake bool) {
	h.each(func(l *spokeLink) { h.lookAt(ctx, l, wake) })
}

func (h *spokeLinks) lookAt(ctx context.Context, l *spokeLink, wake bool) {
	reply, err := l.ask(ctx, spoke.Call{Do: "look", Wake: wake})
	if err != nil {
		slog.Info("spoke did not say what it sees", "spoke", l.id, "err", err)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	l.networks, l.macs = reply.Networks, reply.MACs
}

type videoKey struct{}

// forVideo marks a connection that will carry pictures.
func forVideo(ctx context.Context) context.Context { return context.WithValue(ctx, videoKey{}, true) }

func (l *spokeLink) open(video bool) (net.Conn, error) {
	if video {
		hub.mu.Lock()
		session := l.video
		hub.mu.Unlock()
		if session != nil {
			if conn, err := session.OpenStream(); err == nil {
				return conn, nil
			}
		}
	}
	conn, err := l.session.OpenStream()
	if err != nil { // a nil stream must not become a connection
		return nil, err
	}
	return conn, nil
}

// stream opens one conversation inside the spoke's connection.
func (l *spokeLink) stream(ctx context.Context, call spoke.Call, limit time.Duration) (net.Conn, error) {
	conn, err := l.open(ctx.Value(videoKey{}) != nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errSpokeAway, err)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(limit))
	if err := json.NewEncoder(conn).Encode(call); err != nil {
		conn.Close()
		return nil, fmt.Errorf("%w: %v", errSpokeAway, err)
	}
	return conn, nil
}

const maxReply = 32 << 20

func (l *spokeLink) ask(ctx context.Context, call spoke.Call) (spoke.Reply, error) {
	var reply spoke.Reply
	limit := 90 * time.Second
	if call.Do == "system" {
		limit = spoke.SystemTakes
	}
	conn, err := l.stream(ctx, call, limit)
	if err != nil {
		return reply, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	if err := json.NewDecoder(io.LimitReader(conn, maxReply)).Decode(&reply); err != nil {
		return reply, err
	}
	if reply.Error != "" {
		return reply, spokeRefusal(reply.Error)
	}
	return reply, nil
}

// spokeRefusal is what a spoke answered instead of doing it. Any other error means that it did not answer.
type spokeRefusal string

func (e spokeRefusal) Error() string { return string(e) }

// dialCamera connects to a camera, wherever it is.
func dialCamera(ctx context.Context, timeout time.Duration, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	id, far := spokeOf(host)
	if !far {
		return (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", addr)
	}
	l := hub.get(id)
	if l == nil {
		return nil, errSpokeAway
	}
	ctx, cancel := context.WithTimeout(ctx, timeout+3*time.Second) // the way there and back
	defer cancel()
	conn, err := l.stream(ctx, spoke.Call{Do: "dial", Address: net.JoinHostPort(plainHost(host), port)}, timeout+3*time.Second)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	line, err := spoke.ReadLine(conn)
	var reply spoke.Reply
	if err == nil {
		err = json.Unmarshal(line, &reply)
	}
	if err == nil && reply.Error != "" {
		err = errors.New(reply.Error)
	}
	if err != nil {
		stop()
		conn.Close()
		return nil, err
	}
	if !stop() { // it ended just now, and the connection with it
		return nil, ctx.Err()
	}
	conn.SetDeadline(time.Time{})
	return conn, nil
}

// forPlayer returns an address that ffmpeg and bv-camera can open. They know nothing of spokes, so for a camera in
// another home it is a door on this machine, open until the context ends.
func forPlayer(ctx context.Context, addr string) (string, error) {
	u, err := url.Parse(addr)
	if err != nil {
		return "", errors.New("bad stream address") // the error would show the password
	}
	id, far := spokeOf(u.Hostname())
	if !far {
		return addr, nil
	}
	if hub.get(id) == nil {
		return "", fmt.Errorf("%w: %w", errCameraUnreachable, errSpokeAway)
	}
	target := net.JoinHostPort(u.Hostname(), firstNonEmpty(u.Port(), map[string]string{"rtsp": "554", "rtsps": "322"}[u.Scheme]))
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	context.AfterFunc(ctx, func() { l.Close() })
	go func() {
		defer spoke.Caught()
		for {
			player, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer spoke.Caught()
				defer player.Close()
				device, err := dialCamera(forVideo(ctx), 5*time.Second, target)
				if err != nil {
					slog.Info("no video from another home", "err", err)
					return
				}
				defer context.AfterFunc(ctx, func() { device.Close() })()
				spoke.Carry(player, device)
			}()
		}
	}()
	u.Host = l.Addr().String()
	return u.String(), nil
}

/* ---------- cameras in other homes ---------- */

func (l *spokeLink) questions(ctx context.Context, q spoke.Question) []spoke.Answer {
	reply, err := l.ask(ctx, spoke.Call{Do: "ask", Question: &q})
	if err != nil {
		slog.Info("spoke did not ask its network", "spoke", l.id, "err", err)
	}
	return reply.Answers
}

// announced are the cameras of other homes that say who they are.
func (h *spokeLinks) announced(ctx context.Context) (list []discovered) {
	var mu sync.Mutex
	h.each(func(l *spokeLink) {
		found := l.announced(ctx)
		mu.Lock()
		defer mu.Unlock()
		list = append(list, found...)
	})
	return list
}

func (l *spokeLink) announced(ctx context.Context) (list []discovered) {
	for _, answer := range l.questions(ctx, spoke.Question{To: "239.255.255.250:3702", Payload: []byte(probe())}) {
		if net.ParseIP(answer.From).To4() == nil {
			continue
		}
		for _, d := range parseProbeMatches(answer.Data) {
			u, _ := url.Parse(d.URL) // parsed before
			// The address it answered from is right by definition; the one it reports may be an old or an inner one.
			port := u.Port()
			if u.Host = spokeHost(answer.From, l.id); port != "" && port != "80" {
				u.Host += ":" + port
			}
			d.URL, d.Spoke = u.String(), l.id
			if !slices.ContainsFunc(list, func(e discovered) bool { return hostOf(e.URL) == hostOf(d.URL) }) {
				list = append(list, d)
			}
		}
	}
	return list
}

// discover looks for cameras in all other homes and says what they are.
func (h *spokeLinks) discover(ctx context.Context) (list []discovered) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var mu sync.Mutex
	h.each(func(l *spokeLink) {
		found := h.discoverIn(ctx, l)
		mu.Lock()
		defer mu.Unlock()
		list = append(list, found...)
	})
	return list
}

func (h *spokeLinks) discoverIn(ctx context.Context, l *spokeLink) []discovered {
	var wg spoke.Group
	var list, scanned []discovered
	var makers map[string]discovered
	wg.Go(func() { list = l.announced(ctx) })
	wg.Go(func() { makers = askMakers(ctx, l.questions) })
	wg.Go(func() { scanned = l.scan(ctx) })
	wg.Wait()
	h.lookAt(ctx, l, false) // the scan has just filled its table
	for _, d := range scanned {
		if !slices.ContainsFunc(list, func(e discovered) bool { return hostOf(e.URL) == hostOf(d.URL) }) {
			list = append(list, d)
		}
	}
	h.mu.Lock()
	macs := l.macs
	h.mu.Unlock()
	list = describe(ctx, list, makers, macs, func(ip string) string { return onvifURL(spokeHost(ip, l.id)) })
	for i := range list {
		list[i].Spoke = l.id
	}
	return list
}

// scan lets the spoke find out where something listens, which is quick there, and asks only those what they are.
func (l *spokeLink) scan(ctx context.Context) (list []discovered) {
	ports := []uint16{554}
	for _, p := range onvifPorts {
		n, _ := strconv.Atoi(p)
		ports = append(ports, uint16(n))
	}
	reply, err := l.ask(ctx, spoke.Call{Do: "open", Ports: ports})
	if err != nil {
		slog.Info("spoke did not scan its network", "spoke", l.id, "err", err)
		return nil
	}
	hosts := map[string]bool{}
	for _, addr := range reply.Open {
		if host, _, err := net.SplitHostPort(addr); err == nil && net.ParseIP(host).To4() != nil {
			hosts[host] = true
		}
	}
	var mu sync.Mutex
	var wg spoke.Group
	slots := make(chan struct{}, 24)
	for host := range hosts {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if service, ok := findService(ctx, spokeHost(host, l.id)); ok {
				mu.Lock()
				defer mu.Unlock()
				list = append(list, discovered{URL: service})
			}
		})
	}
	wg.Wait()
	return list
}

/* ---------- the spokes themselves ---------- */

const linkLife = 30 * 24 * time.Hour // a memory card may have to go by post

type spokeInfo struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	Online   bool     `json:"online"`
	Host     string   `json:"host"` // the machine it runs on
	OS       string   `json:"os"`
	Networks []string `json:"networks"`
	Cameras  int      `json:"cameras"`
	JoinedAt int64    `json:"joinedAt"` // 0 until it was installed
	LastSeen int64    `json:"lastSeen"`
	Waiting  bool     `json:"waiting"` // a link was made and not used yet
	Until    int64    `json:"until"`   // when that link ends
	Link     string   `json:"link"`    // shown once, when it is made
	QR       []byte   `json:"qr"`      // of the link, as a PNG
	PlaceID  int64    `json:"placeId"` // the site its cameras are put in
	Since    int64    `json:"onlineSince"`
	Card     bool     `json:"card"`     // the server can make a memory card for a Raspberry Pi
	LockedAt int64    `json:"lockedAt"` // 0 unless its machine is shut out, see lockSpoke
}

func (a *app) spokeList() ([]spokeInfo, error) {
	_, noCard := os.Stat(filepath.Join(spokeDir, "raspberry-pi.rest.gz"))
	rows, err := a.store.db.Query(`SELECT s.id, s.name, COALESCE(s.place_id, 0), s.about, s.joined_at, s.last_seen,
		s.code_hash IS NOT NULL AND s.code_until > $1, s.code_until, s.locked_at,
		(SELECT count(*) FROM cameras c WHERE c.spoke_id = s.id)
		FROM spokes s ORDER BY s.name, s.id`, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []spokeInfo{}
	for rows.Next() {
		s, about, hello := spokeInfo{Networks: []string{}, Card: noCard == nil}, []byte{}, spoke.Hello{}
		if err := rows.Scan(&s.ID, &s.Name, &s.PlaceID, &about, &s.JoinedAt, &s.LastSeen, &s.Waiting, &s.Until, &s.LockedAt, &s.Cameras); err != nil {
			return nil, err
		}
		json.Unmarshal(about, &hello)
		s.Host, s.OS = hello.Host, hello.OS
		if l := hub.get(s.ID); l != nil && s.LockedAt == 0 { // a locked one is on its way out
			hub.mu.Lock()
			s.Online, s.Since, s.LastSeen = true, l.since.Unix(), time.Now().Unix()
			if l.networks != nil {
				s.Networks = l.networks
			}
			hub.mu.Unlock()
		}
		list = append(list, s)
	}
	return list, rows.Err()
}

func (a *app) listSpokes(w http.ResponseWriter, r *request) error {
	list, err := a.spokeList()
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

func (a *app) oneSpoke(w http.ResponseWriter, status int, id int64, code string) error {
	list, err := a.spokeList()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(s spokeInfo) bool { return s.ID == id })
	if i < 0 {
		return errNotFound
	}
	if s := &list[i]; code != "" {
		s.Link = a.public + "/spoke/" + code
		if picture, err := qr.Encode(s.Link, qr.M); err == nil {
			s.QR = picture.PNG()
		}
	}
	writeJSON(w, status, list[i])
	return nil
}

func spokeNameIn(w http.ResponseWriter, r *request) (string, error) {
	var in struct{ Name string }
	if !readJSON(w, r.Request, &in) {
		return "", nil
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 200 {
		return "", badRequest("Hãy đặt tên cho nhà này.")
	}
	return in.Name, nil
}

// addSpoke makes a home and the link that joins it. The home also becomes a site, so its cameras have their place.
func (a *app) addSpoke(w http.ResponseWriter, r *request) error {
	name, err := spokeNameIn(w, r)
	if name == "" {
		return err
	}
	tx, err := a.store.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	code, now := rand.Text(), time.Now()
	var id, site int64
	if err := tx.QueryRow(`SELECT id FROM places WHERE kind = 'site' AND lower(name) = lower($1) ORDER BY id LIMIT 1`, name).Scan(&site); errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRow(`INSERT INTO places (kind, name, address) VALUES ('site', $1, '') RETURNING id`, name).Scan(&site)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := tx.QueryRow(`INSERT INTO spokes (name, place_id, code_hash, code_until, created_at) VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		name, site, hashToken(code), now.Add(linkLife).Unix(), now.Unix()).Scan(&id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	slog.Info("spoke added", "by", r.user.ID, "spoke", id)
	return a.oneSpoke(w, http.StatusCreated, id, code)
}

func (a *app) renameSpoke(w http.ResponseWriter, r *request) error {
	name, err := spokeNameIn(w, r)
	if name == "" {
		return err
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if _, err := a.store.db.Exec(`UPDATE spokes SET name = $1 WHERE id = $2`, name, id); err != nil {
		return err
	}
	return a.oneSpoke(w, http.StatusOK, id, "")
}

// renewSpoke makes a new link for a home, for a first one that ran out or a new machine there. The machine that is
// connected now goes on until the link is used.
func (a *app) renewSpoke(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	code := rand.Text()
	if _, err := a.store.db.Exec(`UPDATE spokes SET code_hash = $1, code_until = $2 WHERE id = $3`, hashToken(code), time.Now().Add(linkLife).Unix(), id); err != nil {
		return err
	}
	return a.oneSpoke(w, http.StatusOK, id, code)
}

// removeSpoke ends the link to a home for good, together with its cameras, which nothing could reach any more.
func (a *app) removeSpoke(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	res, err := a.store.db.Exec(`DELETE FROM spokes WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	hub.drop(id)
	list, err := a.store.cameras()
	if err != nil {
		return err
	}
	for _, c := range list {
		if home, _ := spokeOf(hostOf(c.URL)); home == id {
			if err := a.store.deleteCamera(c.ID); err != nil && !errors.Is(err, errNotFound) {
				return err
			}
			a.forget(c.ID)
			a.live.drop(c.ID)
		}
	}
	slog.Info("spoke removed", "by", r.user.ID, "spoke", id)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// lockSpoke shuts out the machine in a home, for one that was stolen, and keeps the home with its cameras and events. The
// machine is told the same as after a removal, so also an older program forgets the passwords of the cameras when it calls.
// A link that nobody used yet ends too: it may have been on that machine.
func (a *app) lockSpoke(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	res, err := a.store.db.Exec(`UPDATE spokes SET locked_at = $1, code_hash = NULL WHERE id = $2 AND joined_at > 0`, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	hub.drop(id) // after the change: whoever connects in between is seen by keepSpoke
	slog.Info("spoke locked", "by", r.user.ID, "spoke", id)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// unlockSpoke lets the same machine in again. It asks every ten minutes and then gets everything it needs once more.
func (a *app) unlockSpoke(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	res, err := a.store.db.Exec(`UPDATE spokes SET locked_at = 0 WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	slog.Info("spoke unlocked", "by", r.user.ID, "spoke", id)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// joinSpoke trades the code in the link for a key. The code works once, and an older machine's key ends with it.
func (a *app) joinSpoke(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string
		Key  string // the public one
		spoke.Hello
	}
	if !readJSON(w, r, &in) {
		return
	}
	about, _ := json.Marshal(trimmed(in.Hello))
	// A card or a program from before spokes had keys gets a token instead.
	var token string
	var key, hash any
	if spoke.ValidKey(in.Key) {
		key = in.Key
	} else {
		token = rand.Text() + rand.Text()
		hash = hashToken(token)
	}
	var id int64
	now := time.Now().Unix()
	err := a.store.db.QueryRow(`UPDATE spokes SET code_hash = NULL, token_hash = $1, public_key = $5, about = $2, joined_at = $3, last_seen = $3, locked_at = 0
		WHERE code_hash = $4 AND code_until > $3 RETURNING id`, hash, string(about), now, hashToken(in.Code), key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, r, errNotFound)
		return
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	hub.drop(id)
	hub.mu.Lock()
	hub.fresh[id] = true
	hub.mu.Unlock()
	slog.Info("spoke joined", "spoke", id)
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

func trimmed(h spoke.Hello) spoke.Hello {
	for _, s := range []*string{&h.Host, &h.OS, &h.Arch, &h.Sum} {
		if len(*s) > 100 {
			*s = strings.ToValidUTF8((*s)[:100], "")
		}
		*s = strings.ReplaceAll(*s, "\x00", "")
	}
	return h
}

// spokeKey returns the spoke that the request says it comes from. With a public key it still has to be proven.
func (a *app) spokeKey(r *http.Request) (id int64, public string, err error) {
	if public = r.Header.Get(spoke.KeyHeader); !spoke.ValidKey(public) {
		public = ""
	}
	if public != "" {
		err = a.store.db.QueryRow(`SELECT id FROM spokes WHERE public_key = $1 AND locked_at = 0`, public).Scan(&id)
		if !errors.Is(err, sql.ErrNoRows) {
			return id, public, err
		}
	}
	id, err = a.spokeToken(r)
	return id, public, err
}

func (a *app) spokeToken(r *http.Request) (id int64, err error) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return 0, errNotFound
	}
	err = a.store.db.QueryRow(`SELECT id FROM spokes WHERE token_hash = $1 AND locked_at = 0`, hashToken(token)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = errNotFound
	}
	return id, err
}

// linkSpoke takes a spoke's call. From then on this server asks and the spoke answers, all inside that connection.
func (a *app) linkSpoke(w http.ResponseWriter, r *http.Request) {
	id, public, err := a.spokeKey(r)
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusGone, "removed", "Không tìm thấy mục này. Có thể nó đã bị xoá.")
		return
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	var hello spoke.Hello
	json.Unmarshal([]byte(r.Header.Get("X-Spoke")), &hello)
	hello = trimmed(hello)
	w.Header().Set(spoke.PartHeader, spoke.PartVideo)
	if public != "" {
		w.Header().Set(spoke.ProveHeader, "1")
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		slog.Info("spoke did not connect", "spoke", id, "err", err)
		return
	}
	if public != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		if err := spoke.Proven(ctx, ws, public); err != nil {
			slog.Warn("a spoke could not prove who it is", "spoke", id, "err", err)
			ws.Close(websocket.StatusPolicyViolation, "")
			return
		}
		// One that came with a token gets in by its key alone from now on.
		if _, err := a.store.db.Exec(`UPDATE spokes SET public_key = $1, token_hash = NULL WHERE id = $2 AND public_key IS NULL AND token_hash IS NOT NULL`, public, id); err != nil {
			slog.Error("spoke key not kept", "spoke", id, "err", err)
		}
	}
	ws.SetReadLimit(-1) // yamux has its own limits
	l, read := (*spokeLink)(nil), new(atomic.Int64)
	if r.Header.Get(spoke.PartHeader) == spoke.PartVideo {
		if l = hub.get(id); l == nil { // the first connection has just ended
			ws.CloseNow()
			return
		}
		read = l.bytes
	}
	session, err := yamux.Server(&countedConn{websocket.NetConn(context.Background(), ws, websocket.MessageBinary), read}, spoke.Muxing())
	if err != nil {
		ws.CloseNow()
		return
	}
	if l != nil {
		go hub.keepVideo(l, session)
		return
	}
	go a.keepSpoke(id, hello, session, read)
}

// keepVideo makes that the way for pictures as long as both connections last.
func (h *spokeLinks) keepVideo(l *spokeLink, session *yamux.Session) {
	defer spoke.Caught()
	h.mu.Lock()
	old := l.video
	l.video = session
	h.mu.Unlock()
	if old != nil {
		old.Close()
	}
	select {
	case <-session.CloseChan():
	case <-l.session.CloseChan():
		session.Close()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if l.video == session {
		l.video = nil
	}
}

type countedConn struct {
	net.Conn
	read *atomic.Int64
}

func (c *countedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.read.Add(int64(n))
	return n, err
}

func (a *app) keepSpoke(id int64, hello spoke.Hello, session *yamux.Session, bytes *atomic.Int64) {
	defer spoke.Caught()
	defer session.Close()
	l := &spokeLink{id: id, session: session, ticket: rand.Text(), since: time.Now(), hello: hello, bytes: bytes}
	hub.mu.Lock()
	old := hub.links[id]
	hub.links[id] = l
	fresh := hub.fresh[id]
	delete(hub.fresh, id)
	hub.mu.Unlock()
	if old != nil {
		old.session.Close()
	}
	// Its key may have been taken back since it was checked.
	var known bool
	about, _ := json.Marshal(hello)
	err := a.store.db.QueryRow(`UPDATE spokes SET last_seen = $1, about = $2 WHERE id = $3 AND locked_at = 0 RETURNING TRUE`, time.Now().Unix(), string(about), id).Scan(&known)
	if errors.Is(err, sql.ErrNoRows) {
		session.Close()
	}
	slog.Info("spoke connected", "spoke", id)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		defer spoke.Caught()
		hub.lookAt(ctx, l, false)
		a.giveRules(ctx, l)
		a.giveSetup(ctx, l, true)
		a.giveFinder(ctx, l, false)
		a.measureSpoke(ctx, l)
		if fresh {
			a.welcome(ctx, l)
		}
	}() // a new version comes from watchNodes, one home after the other
	go a.hearSpoke(ctx, l)
	<-session.CloseChan()
	hub.mu.Lock()
	if hub.links[id] == l {
		delete(hub.links, id)
	}
	hub.mu.Unlock()
	a.store.db.Exec(`UPDATE spokes SET last_seen = $1 WHERE id = $2`, time.Now().Unix(), id)
	slog.Info("spoke disconnected", "spoke", id)
}

// spokeCalls are the messages with data that a spoke may send, by name. Whatever it sends is only about its own home.
var spokeCalls = map[string]func(a *app, ctx context.Context, spokeID int64, data json.RawMessage) (any, error){}

func (a *app) hearSpoke(ctx context.Context, l *spokeLink) {
	defer spoke.Caught()
	slots := make(chan struct{}, 4) // a spoke gone mad must not take all the memory
	for {
		stream, err := l.session.Accept()
		if err != nil {
			return
		}
		slots <- struct{}{}
		go func() {
			defer spoke.Caught()
			defer func() { stream.Close(); <-slots }()
			call, err := spoke.ReadCall(stream)
			if err != nil {
				return
			}
			var reply spoke.Reply
			if f := spokeCalls[call.Do]; f == nil {
				reply.Error = "unknown call"
			} else if out, err := f(a, ctx, l.id, call.Data); err != nil {
				slog.Warn("message from a spoke refused", "source", call.Do, "err", err)
				reply.Error = "refused"
			} else {
				reply.Data, _ = json.Marshal(out)
			}
			stream.SetWriteDeadline(time.Now().Add(30 * time.Second))
			json.NewEncoder(stream).Encode(reply)
		}()
	}
}

// sendPolicy gives a home its rules, if it is connected. It gets them again after each connection.
func (h *spokeLinks) sendPolicy(ctx context.Context, id int64, policy any) error {
	l := h.get(id)
	if l == nil {
		return errSpokeAway
	}
	_, err := spoke.Tell(ctx, l.session, "policy", policy)
	return err
}

// welcome tells the household that a home was linked, and what is there. Whoever made the link need not wait beside it.
func (a *app) welcome(ctx context.Context, l *spokeLink) {
	var name string
	if a.store.db.QueryRow(`SELECT name FROM spokes WHERE id = $1`, l.id).Scan(&name) != nil {
		return
	}
	found := len(hub.discoverIn(ctx, l))
	body := "Chưa thấy camera nào ở đó. Kiểm tra camera đã bật và cùng mạng với thiết bị vừa cắm."
	if found > 0 {
		body = fmt.Sprintf("Thấy %d camera. Mở Buddy Vision để thêm.", found)
	}
	a.tell(0, func(sees scope) message {
		if !sees.all { // only those who may see every home
			return message{}
		}
		return message{title: name + " đã nối với Buddy Vision", body: body}
	})
}

/* ---------- installing one ---------- */

// The programs come with the server, so a spoke always fits it.
var spokeDir = firstNonEmpty(os.Getenv("BV_SPOKE_DIR"), "/usr/local/share/buddy-spoke")

var spokeTarget = regexp.MustCompile(`^(?:(?:look-)?linux-(?:amd64|arm64)|linux-arm|windows-amd64|raspberry-pi\.system)$`)

var spokeSums sync.Map // the programs never change while the server runs

// spokeRelease is what this server has for its spokes, with the signature that they check. It is nil in a server that somebody
// built on their own computer: such a one gives new programs, but no new systems.
func spokeRelease() (*spoke.Signed, spoke.Release) {
	var s spoke.Signed
	var r spoke.Release
	var err error
	if s.Release, err = os.ReadFile(filepath.Join(spokeDir, "release.json")); err != nil || json.Unmarshal(s.Release, &r) != nil {
		return nil, r
	}
	s.Bundle, _ = os.ReadFile(filepath.Join(spokeDir, "release.bundle"))
	return &s, r
}

// spokeProgram is the checksum of the program for a kind of machine, or "" when there is none.
func spokeProgram(target string) string {
	if !spokeTarget.MatchString(target) {
		return ""
	}
	if sum, ok := spokeSums.Load(target); ok {
		return sum.(string)
	}
	sum, err := spoke.Sum(filepath.Join(spokeDir, target))
	if err != nil {
		return ""
	}
	spokeSums.Store(target, sum)
	return sum
}

func (a *app) codeWorks(r *http.Request) (name string, ok bool) {
	err := a.store.db.QueryRow(`SELECT name FROM spokes WHERE code_hash = $1 AND code_until > $2`, hashToken(r.PathValue("code")), time.Now().Unix()).Scan(&name)
	return name, err == nil
}

func (a *app) spokeDownload(w http.ResponseWriter, r *http.Request) {
	target := r.PathValue("target")
	if _, ok := a.codeWorks(r); !ok || spokeProgram(target) == "" {
		http.NotFound(w, r)
		return
	}
	if target == "windows-amd64" {
		// The name tells the program which hub to join: a double click is all it takes.
		host := strings.ReplaceAll(strings.TrimPrefix(a.public, "https://"), ":", "_")
		w.Header().Set("Content-Disposition", `attachment; filename="BuddyVision-Spoke~`+host+`~`+r.PathValue("code")+`.exe"`)
	}
	sendProgram(w, r, target)
}

const (
	seedAt    = 1 << 20 // an empty place before the first partition
	seedMagic = "BUDDY-SPOKE-LINK\n"
)

// writeSeed puts the link of a home into the first part of the card. The program reads it there: see appliance.
func writeSeed(start []byte, link string) error {
	line := seedMagic + link + "\n"
	if len(start) < seedAt+512 || len(line) > 512 {
		return errors.New("no room for the link")
	}
	copy(start[seedAt:], line)
	return nil
}

// spokeCard sends the memory card for a Raspberry Pi, made for this one home: whoever plugs it in has nothing to set.
func (a *app) spokeCard(w http.ResponseWriter, r *http.Request) {
	name, ok := a.codeWorks(r)
	start, err := os.ReadFile(filepath.Join(spokeDir, "raspberry-pi.start"))
	if !ok || err != nil {
		http.NotFound(w, r)
		return
	}
	rest, err := os.Open(filepath.Join(spokeDir, "raspberry-pi.rest.gz"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer rest.Close()
	var head bytes.Buffer
	if err = writeSeed(start, a.public+"/spoke/"+r.PathValue("code")); err == nil {
		zip := gzip.NewWriter(&head)
		zip.Write(start)
		err = zip.Close()
	}
	info, statErr := rest.Stat()
	if err = errors.Join(err, statErr); err != nil {
		fail(w, r, err)
		return
	}
	// Two compressed files one after the other are one compressed file.
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Length", strconv.FormatInt(int64(head.Len())+info.Size(), 10))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "BuddyVision " + strings.Map(fileSafe, name) + ".img.gz"}))
	w.Write(head.Bytes())
	io.Copy(w, rest)
}

func fileSafe(r rune) rune {
	if strings.ContainsRune(`/\:*?"<>|`, r) || r < ' ' {
		return '-'
	}
	return r
}

func (a *app) spokeUpdate(w http.ResponseWriter, r *http.Request) {
	target := r.PathValue("target")
	if spokeProgram(target) == "" {
		http.NotFound(w, r)
		return
	}
	ticket := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	invited := slices.ContainsFunc(hub.all(), func(l *spokeLink) bool {
		return subtle.ConstantTimeCompare([]byte(l.ticket), []byte(ticket)) == 1
	})
	if !invited { // programs from before there were tickets send their token
		_, err := a.spokeToken(r)
		invited = err == nil
	}
	if !invited {
		http.NotFound(w, r)
		return
	}
	sendProgram(w, r, target)
}

func sendProgram(w http.ResponseWriter, r *http.Request, target string) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, filepath.Join(spokeDir, target))
}

var installScript = script.Must(script.New("").Parse(`#!/bin/sh
# Links the cameras of this home to Buddy Vision. Run as root on a machine that is always on.
set -eu
link='{{.Link}}'
fail() { echo "$1" >&2; exit 1; }
[ "$(id -u)" = 0 ] || fail "Run this with sudo."
command -v systemctl >/dev/null || fail "This machine has no systemd."
case "$(uname -m)" in
  x86_64) target=linux-amd64;;
  aarch64|arm64) target=linux-arm64;;
  armv6l|armv7l) target=linux-arm;;
  *) fail "This kind of machine is not supported: $(uname -m)";;
esac
dir=/opt/buddy-spoke
id buddy-spoke >/dev/null 2>&1 || useradd --system --no-create-home --home-dir $dir --shell /usr/sbin/nologin buddy-spoke
mkdir -p $dir
curl --proto '=https' --tlsv1.3 -fsSL "$link/$target" -o $dir/buddy-spoke.new
chmod 755 $dir/buddy-spoke.new
mv $dir/buddy-spoke.new $dir/buddy-spoke
$dir/buddy-spoke join "$link"
chown -R buddy-spoke: $dir
cat > /etc/systemd/system/buddy-spoke.service <<'UNIT'
[Unit]
Description=Buddy Vision spoke
Wants=network-online.target
After=network-online.target
[Service]
User=buddy-spoke
ExecStart=/opt/buddy-spoke/buddy-spoke run
Restart=always
RestartSec=5
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
ReadWritePaths=/opt/buddy-spoke
CapabilityBoundingSet=
[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable buddy-spoke >/dev/null 2>&1
systemctl restart buddy-spoke
echo "{{.Done}}"
`))

func (a *app) spokeScript(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.codeWorks(r); !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	done := "Đã nối. Camera ở đây sẽ hiện trong Buddy Vision."
	installScript.Execute(w, map[string]string{"Link": a.public + "/spoke/" + r.PathValue("code"), "Done": done + " " + english(done)})
}

type spokePage struct {
	Name, System, Command, Download, Link string
}

// spokePage is what somebody in the other home sees when they open the link. Opening it does not use it up: chat apps
// open links by themselves.
func (a *app) spokePage(w http.ResponseWriter, r *http.Request) {
	name, ok := a.codeWorks(r)
	p, status := spokePage{}, http.StatusNotFound
	if ok {
		link := a.public + "/spoke/" + r.PathValue("code")
		p, status = spokePage{Name: name, System: deviceOf(r), Link: link, Download: link + "/windows-amd64", Command: "curl -fsSL " + link + "/install.sh | sudo sh"}, http.StatusOK
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer") // the address is the permission
	w.Header().Set("X-Robots-Tag", "noindex")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src data:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.WriteHeader(status)
	if err := spokeTemplates[languageOf(r)].Execute(w, p); err != nil {
		slog.Error("spoke page", "err", err)
	}
}

var spokeTemplates = map[string]*template.Template{"vi": spokeTemplate("vi"), "en": spokeTemplate("en")}

func spokeTemplate(language string) *template.Template {
	return template.Must(template.Must(loginTemplates[language].Clone()).New("spoke").Parse(`<!DOCTYPE html>
<html lang="` + language + `"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Buddy Vision</title>
<style>
:root{color-scheme:light dark;--bg:light-dark(#faf8f4,#161a22);--card:light-dark(#fff,#1f2530);--ink:light-dark(#1f2a40,#eef0f4);--muted:light-dark(#5b6375,#b0b7c5);--line:light-dark(#868b98,#7c8596);--accent:light-dark(#305390,#a9c1ec)}
body{font:17px/1.5 -apple-system,system-ui,sans-serif;max-width:30rem;margin:0 auto;padding:2.5rem 1.25rem;background:var(--bg);color:var(--ink)}
h1{font-size:1.5rem;line-height:1.2}
code{display:block;font:1rem/1.6 ui-monospace,monospace;overflow-wrap:anywhere;user-select:all;padding:.75rem;border:1px solid var(--line);border-radius:12px;background:var(--card)}
.button{display:block;margin:1.25rem 0;padding:.9rem;border-radius:12px;background:var(--accent);color:light-dark(#fff,#101a2c);font-weight:600;text-align:center;text-decoration:none}
li{margin:.5rem 0}
summary{padding:.6rem 0;color:var(--accent);cursor:pointer}
small{color:var(--muted);font-size:.95rem}
.logo{width:4rem}
</style>
<img class="logo" src="{{logo}}" alt="">
{{if not .Link}}<h1>{{t "Liên kết này đã được dùng hoặc đã hết hạn"}}</h1>
<p>{{t "Hãy nhờ người quản trị Buddy Vision gửi liên kết mới."}}</p>
{{else}}<h1>{{t (printf "Nối camera của %s với Buddy Vision" .Name)}}</h1>
{{if eq .System "Windows"}}<p>{{t "Làm một lần trên máy tính này. Máy cần luôn bật và dùng chung mạng với camera."}}</p>
<a class="button" href="{{.Download}}">{{t "Tải về"}}</a>
<ol><li>{{t "Mở file vừa tải."}}</li><li>{{t "Nếu Windows hỏi, bấm Thông tin thêm rồi Vẫn chạy. Windows hỏi vì chương trình này chưa mua chữ ký số."}}</li><li>{{t "Khi thấy chữ Đã xong là được. Không phải đặt gì thêm."}}</li></ol>
{{else if eq .System "Linux"}}<p>{{t "Dán lệnh này vào máy Linux hoặc Raspberry Pi luôn bật, dùng chung mạng với camera."}}</p><code>{{.Command}}</code>
{{else}}<p>{{t "Hãy mở liên kết này trên một máy tính Windows luôn bật, dùng chung mạng với camera. Điện thoại và máy Mac chưa dùng được."}}</p><code>{{.Link}}</code>{{end}}
{{if ne .System "Windows"}}<details><summary>{{t "Máy ở đó chạy Windows"}}</summary><a class="button" href="{{.Download}}">{{t "Tải về cho Windows"}}</a></details>{{end}}
{{if ne .System "Linux"}}<details><summary>{{t "Máy ở đó chạy Linux hoặc Raspberry Pi"}}</summary><code>{{.Command}}</code></details>{{end}}
<p><small>{{t "Kết nối được mã hoá TLS và chỉ đi từ nhà bạn ra. Không phải mở cổng router. Liên kết chỉ dùng được một lần, đừng gửi cho người lạ."}}</small></p>{{end}}
</html>`))
}
