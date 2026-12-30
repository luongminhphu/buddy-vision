package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
	"github.com/jackc/pgx/v5"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// Two machines can be the hub. One leads: it is the whole server. The other, the second, only keeps a copy of the database
// that follows every change (second.go), and can take the lead when an admin says so. Each change of lead has a higher
// term, and a machine that finds another one leading with a higher term becomes the second. People and spokes always use
// the same address on the home's network, which the leader's machine holds (sharedaddress.go).
//
// The second calls the leader the way a spoke does. PostgreSQL has no network here, so its replication goes through that
// connection, from socket to socket.

// Tests replace these.
var (
	hubDir    = "/hub"                // what this machine alone knows about the pair
	socketDir = "/var/run/postgresql" // shared with the database
)

const (
	secondName    = "buddy-second" // the copy's name at the database
	secondLink    = time.Hour      // the link holds every key of this server
	pairEvery     = 5 * time.Second
	awayLong      = 30 * time.Minute
	kept          = "1GB" // changes kept for a second that was away; after more than that it copies everything again
	leaderAddress = "address"
)

type pairState struct {
	Key     string `json:"key"`     // of this machine, private
	Second  bool   `json:"second"`  // this one follows
	Term    int64  `json:"term"`    // grows with each change of lead
	Address string `json:"address"` // the shared one
	PeerKey string `json:"peerKey"` // of the other machine, public; "" while there is none
	PeerAt  string `json:"peerAt"`  // host:port on the home's network
	Host    string `json:"host"`    // the other machine's name
	Seen    int64  `json:"seen"`
	Code    string `json:"code"` // hash of the one in the link that adds a second
	Until   int64  `json:"until"`
	Took    bool   `json:"took"`   // it took over by itself, and the admins have not heard yet
	Own     bool   `json:"own"`    // it gave the lead away, and its database still holds everything until then
	Update  bool   `json:"update"` // the lead was given away for an update, which has not proved itself yet
}

type pair struct {
	mu      sync.Mutex
	state   pairState
	session *yamux.Session // to the other machine
	told    secondStatus
	after   atomic.Pointer[func()] // done when the server has stopped, right before it ends
}

// secondStatus is what the second says about itself.
type secondStatus struct {
	Host    string `json:"host"`
	At      string `json:"at"`
	Version string `json:"version"`
	Ready   bool   `json:"ready"` // its copy is complete, and it can lead
	HTTPS   bool   `json:"https"` // it has no proxy in front, so it needs a certificate from the database when it leads

	Update updateState `json:"update"` // how its own update goes
}

// leaderStatus is what the leader says when it asks for that.
type leaderStatus struct {
	Term    int64  `json:"term"`
	Address string `json:"address"`
	At      string `json:"at"`
	Version string `json:"version"`
}

type leadOrder struct {
	Term int64  `json:"term"`
	LSN  string `json:"lsn"` // the last change that the second must have
}

func openPair() (*pair, error) {
	p := &pair{}
	raw, err := os.ReadFile(filepath.Join(hubDir, "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &p.state)
	}
	return p, err
}

func (p *pair) now() pairState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

// change writes the state to the disk before anybody goes by it.
func (p *pair) change(f func(*pairState)) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := p.state
	f(&next)
	if next == p.state {
		return nil
	}
	raw, err := json.Marshal(next)
	if err == nil {
		err = writeSafely(filepath.Join(hubDir, "state.json"), raw, 0o600)
	}
	if err == nil {
		p.state = next
	}
	return err
}

func writeSafely(path string, raw []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path+".new", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(path+".new", path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (p *pair) config(public string) spoke.Config {
	return spoke.Config{Hub: public, Key: p.now().Key}
}

// ownAddress is this machine's on the home's network, where Caddy listens.
func ownAddress() string {
	host := os.Getenv("BV_BIND")
	if at, err := netip.ParseAddr(host); err != nil || at.IsUnspecified() {
		conn, err := net.Dial("udp4", "192.0.2.1:9") // sends nothing; the system only chooses the way
		if err != nil {
			return ""
		}
		defer conn.Close()
		host = conn.LocalAddr().(*net.UDPAddr).IP.String()
	}
	return net.JoinHostPort(host, "443")
}

// hold tells sharedaddress.go what to do with the shared address. It must hear this again and again: a server that hangs
// must not keep the address.
func hold(address, mode string) {
	raw, _ := json.Marshal(addressWish{address, mode, time.Now().Unix()})
	if err := writeSafely(filepath.Join(hubDir, leaderAddress), raw, 0o644); err != nil {
		slog.Error("shared address not kept", "err", err)
	}
}

// pairWord is what a machine tells everybody who asks: whether it leads, and since which term.
type pairWord struct {
	Leads bool  `json:"leads"`
	Term  int64 `json:"term"`
}

// peerWord asks the other machine directly. Its certificate shows that it is one of ours.
func (p *pair) peerWord(ctx context.Context, public string) (pairWord, error) {
	return askWord(ctx, public, p.now().PeerAt)
}

func askWord(ctx context.Context, public, at string) (word pairWord, err error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", public+"/hub/state", nil)
	if err != nil {
		return word, err
	}
	client := spoke.ClientAt(at)
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return word, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return word, errors.New(resp.Status)
	}
	return word, json.NewDecoder(io.LimitReader(resp.Body, 1000)).Decode(&word)
}

// outranked says whether the other machine took the lead while this one was away.
func (a *app) outranked(ctx context.Context) bool {
	s := a.pair.now()
	if s.PeerKey == "" {
		return false
	}
	word, err := a.pair.peerWord(ctx, a.public)
	return err == nil && word.Leads && word.Term > s.Term
}

// stepDown makes this machine the second. What only it knows is kept in a backup, since its database will be replaced.
func (a *app) stepDown() error {
	slog.Warn("the other hub leads now, so this one follows")
	if canSaveBackups() {
		if err := a.saveBackup(context.Background(), "undo"); err != nil {
			slog.Error("backup before following failed", "err", err)
		}
	}
	hold("", "")
	return a.pair.change(func(s *pairState) { s.Second = true })
}

/* ---------- the leader's side ---------- */

func (a *app) watchPair(ctx context.Context) {
	away, told, heard := time.Now(), false, time.Now()
	for ; ; sleep(ctx, pairEvery) {
		if ctx.Err() != nil {
			return
		}
		s := a.pair.now()
		if s.Update { // this machine still leads, or again: the other one did not run
			if err := a.pair.change(func(s *pairState) { s.Took, s.Own, s.Update = false, false, false }); err == nil {
				a.saveBeforeUpdate("failed", "second")
				a.tellAdmins(message{title: "Chưa cập nhật được", body: updateFailures["second"], link: "/#/settings/update"})
			}
		} else if s.Took {
			if err := a.pair.change(func(s *pairState) { s.Took = false }); err == nil {
				a.tellAdmins(message{title: "Hub phụ đã tự thay", body: "Hub chính không trả lời nên Hub phụ đang chạy thay. Kiểm tra điện và dây mạng của máy cũ. Bật lại thì nó tự thành Hub phụ.", link: "/#/manage"})
			}
		}
		if s.PeerKey != "" {
			if _, err := askWord(ctx, a.public, ownAddress()); err == nil {
				heard = time.Now()
			}
		}
		// While nobody gets in here, such as when Caddy is broken, the second must be free to take the address.
		if s.Address != "" && (s.PeerKey == "" || time.Since(heard) < goneAfter/2) {
			hold(s.Address, "hold")
		}
		if s.PeerKey == "" {
			continue
		}
		a.pair.mu.Lock()
		session := a.pair.session
		a.pair.mu.Unlock()
		if session != nil {
			away, told = time.Now(), false
			if err := a.askSecond(ctx, session); err != nil {
				slog.Info("the second hub does not answer", "err", err)
			}
		} else if a.outranked(ctx) {
			a.leave(func() {
				if err := a.stepDown(); err != nil {
					slog.Error("still leading", "err", err)
				}
			})
			return
		} else if !told && time.Since(away) > awayLong {
			told = true // a reserve that is silently gone is no reserve
			a.tellAdmins(message{title: "Hub phụ mất kết nối đã 30 phút", body: "Hub chính vẫn chạy, nhưng chưa có máy thay nếu nó hỏng. Kiểm tra điện và dây mạng của Hub phụ.", link: "/#/manage"})
		}
	}
}

func (a *app) askSecond(ctx context.Context, session *yamux.Session) error {
	s := a.pair.now()
	raw, err := spoke.Tell(ctx, session, "status", leaderStatus{s.Term, s.Address, ownAddress(), appVersion})
	if err != nil {
		return err
	}
	var told secondStatus
	if err := json.Unmarshal(raw, &told); err != nil {
		return err
	}
	a.pair.mu.Lock()
	a.pair.told = told
	a.pair.mu.Unlock()
	return a.pair.change(func(s *pairState) {
		if s.PeerAt, s.Host = told.At, told.Host; time.Now().Unix()-s.Seen > 600 { // the disk may be a memory card
			s.Seen = time.Now().Unix()
		}
	})
}

// leave ends the server and then does the rest.
func (a *app) leave(rest func()) {
	a.pair.after.Store(&rest)
	a.restart()
}

func (a *app) hubState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, pairWord{true, a.pair.now().Term})
}

func (a *app) pairCode(code string) bool {
	s := a.pair.now()
	return s.Code != "" && time.Now().Unix() < s.Until && subtle.ConstantTimeCompare([]byte(s.Code), []byte(codeHash(code))) == 1
}

func codeHash(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

type pairJoin struct {
	Code string `json:"code"`
	Key  string `json:"key"`
	At   string `json:"at"`
	Host string `json:"host"`
}

type pairWelcome struct {
	Key     string `json:"key"`
	At      string `json:"at"`
	Term    int64  `json:"term"`
	Address string `json:"address"`
}

func (a *app) joinPair(w http.ResponseWriter, r *http.Request) {
	var in pairJoin
	if !readJSON(w, r, &in) {
		return
	}
	if !spoke.ValidKey(in.Key) || !a.pairCode(in.Code) {
		fail(w, r, errNotFound)
		return
	}
	if err := a.keepChanges(r.Context(), true); err != nil {
		fail(w, r, err)
		return
	}
	if len(in.Host) > 100 || len(in.At) > 100 {
		in.Host, in.At = "", ""
	}
	if err := a.pair.change(func(s *pairState) {
		if s.Key == "" {
			s.Key = spoke.NewKey()
		}
		s.PeerKey, s.PeerAt, s.Host, s.Seen, s.Code = in.Key, in.At, in.Host, time.Now().Unix(), ""
		s.Term = max(s.Term, 1)
	}); err != nil {
		fail(w, r, err)
		return
	}
	a.pair.close()
	slog.Info("a second hub joined")
	s := a.pair.now()
	writeJSON(w, http.StatusOK, pairWelcome{a.pair.config(a.public).Public(), ownAddress(), s.Term, s.Address})
}

// keepChanges lets the second be away for a while without copying everything again.
func (a *app) keepChanges(ctx context.Context, on bool) error {
	how := `ALTER SYSTEM RESET wal_keep_size`
	if on {
		how = `ALTER SYSTEM SET wal_keep_size = '` + kept + `'`
	}
	if _, err := a.store.db.ExecContext(ctx, how); err != nil {
		return err
	}
	_, err := a.store.db.ExecContext(ctx, `SELECT pg_reload_conf()`)
	return err
}

func (p *pair) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.session != nil {
		p.session.Close()
	}
	p.session, p.told = nil, secondStatus{}
}

func (a *app) linkPair(w http.ResponseWriter, r *http.Request) {
	public := r.Header.Get(spoke.KeyHeader)
	if known := a.pair.now().PeerKey; known == "" || public != known {
		writeError(w, http.StatusGone, "removed", "Không tìm thấy mục này. Có thể nó đã bị xoá.")
		return
	}
	w.Header().Set(spoke.ProveHeader, "1")
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := spoke.Proven(ctx, ws, public); err != nil {
		slog.Warn("a second hub could not prove who it is", "err", err)
		ws.CloseNow()
		return
	}
	ws.SetReadLimit(-1)
	session, err := yamux.Server(websocket.NetConn(context.Background(), ws, websocket.MessageBinary), spoke.Muxing())
	if err != nil {
		ws.CloseNow()
		return
	}
	a.pair.close()
	a.pair.mu.Lock()
	a.pair.session = session
	a.pair.mu.Unlock()
	slog.Info("second hub connected")
	go a.hearSecond(session)
}

func (a *app) hearSecond(session *yamux.Session) {
	defer spoke.Caught()
	defer func() {
		a.pair.mu.Lock()
		last := a.pair.session == session
		if last {
			a.pair.session, a.pair.told = nil, secondStatus{}
		}
		a.pair.mu.Unlock()
		if last {
			a.pair.change(func(s *pairState) { s.Seen = time.Now().Unix() })
		}
	}()
	for {
		stream, err := session.Accept()
		if err != nil {
			return
		}
		go func() {
			defer spoke.Caught()
			defer stream.Close()
			call, err := spoke.ReadCall(stream)
			if err != nil {
				return
			}
			if call.Do != "database" {
				json.NewEncoder(stream).Encode(spoke.Reply{Error: "unknown call"})
				return
			}
			database, err := net.Dial("unix", filepath.Join(socketDir, ".s.PGSQL.5432"))
			if err != nil {
				json.NewEncoder(stream).Encode(spoke.Reply{Error: err.Error()})
				return
			}
			if json.NewEncoder(stream).Encode(spoke.Reply{}) != nil {
				database.Close()
				return
			}
			spoke.Carry(stream, database)
		}()
	}
}

// handOver gives the lead away: this server has stopped, so nothing changes any more. If anything fails here it simply
// starts again, and asks the other one who leads.
func (a *app) handOver(session *yamux.Session) error {
	a.store.db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second) // more than the other one takes in lead
	defer cancel()
	conn, err := pgx.Connect(ctx, os.Getenv("BV_DATABASE_URL"))
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	order := leadOrder{Term: a.pair.now().Term + 1}
	if err := conn.QueryRow(ctx, `SELECT pg_current_wal_flush_lsn()::TEXT`).Scan(&order.LSN); err != nil {
		return err
	}
	hold("", "")
	if _, err := spoke.Tell(ctx, session, "lead", order); err != nil {
		// It may have done it, and only the answer is lost. It gives up by itself before this wait ends.
		for ctx.Err() == nil {
			if word, wrong := a.pair.peerWord(ctx, a.public); wrong == nil && word.Leads && word.Term == order.Term {
				return a.stepAside(order.Term)
			}
			sleep(ctx, 2*time.Second)
		}
		return err
	}
	return a.stepAside(order.Term)
}

func (a *app) stepAside(term int64) error {
	return a.pair.change(func(s *pairState) { s.Second, s.Term, s.Own = true, term, true })
}

/* ---------- for the admin ---------- */

type secondView struct {
	Possible bool    `json:"possible"`
	State    string  `json:"state"` // none | waiting | copying | ready | behind | away
	Address  string  `json:"address"`
	Suggest  string  `json:"suggest"`
	Machine  string  `json:"machine"` // this one's address now
	Port     string  `json:"port"`    // people come in by this one
	Host     string  `json:"host"`
	At       string  `json:"at"`
	Percent  int64   `json:"percent"` // of the first copy
	Behind   float64 `json:"behind"`  // seconds
	Version  string  `json:"version"`
	Current  bool    `json:"current"` // the same version as here
	Seen     int64   `json:"seen"`
	Until    int64   `json:"until"`
	Command  string  `json:"command,omitempty"`
}

// canPair: only the usual installation has the parts that this needs.
func canPair() bool {
	if info, err := os.Stat(hubDir); err != nil || !info.IsDir() || os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		return false
	}
	if os.Getenv("BV_BIND") == "" || os.Getenv("CLOUDFLARE_API_TOKEN") == "" {
		return false // the second could not get a certificate for the domain before it leads
	}
	config, err := pgx.ParseConfig(os.Getenv("BV_DATABASE_URL"))
	return err == nil && config.Host == socketDir
}

func (a *app) secondNow(ctx context.Context) (v secondView, err error) {
	s := a.pair.now()
	a.pair.mu.Lock()
	linked, told := a.pair.session != nil, a.pair.told
	a.pair.mu.Unlock()
	v = secondView{Possible: canPair(), State: "none", Address: s.Address, Host: s.Host, At: hostOnly(s.PeerAt), Seen: s.Seen, Machine: hostOnly(ownAddress()), Port: "443",
		Version: told.Version, Current: told.Version == appVersion}
	if u, err := url.Parse(a.public); err == nil {
		v.Port = firstNonEmpty(u.Port(), "443")
	}
	switch {
	case s.PeerKey == "" && time.Now().Unix() < s.Until && s.Code != "":
		v.State, v.Until = "waiting", s.Until
	case s.PeerKey == "":
	case !linked:
		v.State = "away"
	default:
		v.State, v.Seen = "copying", time.Now().Unix()
		var state string
		err = a.store.db.QueryRowContext(ctx, `SELECT state, COALESCE(EXTRACT(EPOCH FROM replay_lag), 0) FROM pg_stat_replication WHERE application_name = $1 AND state IN ('streaming', 'catchup') ORDER BY state DESC LIMIT 1`, secondName).Scan(&state, &v.Behind)
		if err == nil && told.Ready {
			if v.State = "ready"; state != "streaming" || v.Behind > 30 {
				v.State = "behind"
			}
		} else {
			a.store.db.QueryRowContext(ctx, `SELECT COALESCE(max(backup_streamed * 100 / NULLIF(backup_total, 0)), 0) FROM pg_stat_progress_basebackup`).Scan(&v.Percent)
			v.Percent = min(v.Percent, 99)
		}
	}
	if v.State == "none" && v.Possible && v.Address == "" {
		v.Suggest = freeAddress(v.Machine)
	}
	return v, nil
}

func hostOnly(at string) string {
	host, _, _ := net.SplitHostPort(at)
	return host
}

// freeAddress looks from the top of the home's network for one that nothing has answered from. Routers hand theirs out
// from lower down.
func freeAddress(mine string) string {
	at, err := netip.ParseAddr(mine)
	if err != nil {
		return ""
	}
	taken := spoke.ARP()
	for _, network := range spoke.Networks() {
		if !network.Contains(at) || network.Bits() > 29 {
			continue
		}
		four := at.As4()
		for last := byte(250); last > 200; last-- { // near this machine, and no broadcast address of any usual network
			four[3] = last
			if x := netip.AddrFrom4(four); network.Contains(x) && x != at && taken[x.String()] == "" {
				return x.String()
			}
		}
	}
	return ""
}

func (a *app) getSecond(w http.ResponseWriter, r *request) error {
	v, err := a.secondNow(r.Context())
	if err == nil {
		writeJSON(w, http.StatusOK, v)
	}
	return err
}

func pairRefusal(message string) error {
	return apiError{http.StatusUnprocessableEntity, "second", message}
}

// addSecond makes the command that turns another machine into the second.
func (a *app) addSecond(w http.ResponseWriter, r *request) error {
	var in struct{ Address string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if !canPair() {
		return pairRefusal("Cách cài máy chủ này chưa dùng được Hub phụ.")
	}
	mine := hostOnly(ownAddress())
	if a.pair.now().PeerKey != "" {
		return pairRefusal("Đã có Hub phụ. Gỡ máy đó trước khi thêm máy khác.")
	}
	in.Address = strings.TrimSpace(in.Address)
	if !sharable(in.Address, mine) {
		return pairRefusal("Địa chỉ dùng chung phải nằm trong mạng của Hub và chưa có máy nào dùng.")
	}
	code, until := rand.Text(), time.Now().Add(secondLink).Unix()
	if err := a.pair.change(func(s *pairState) { s.Address, s.Code, s.Until = in.Address, codeHash(code), until }); err != nil {
		return err
	}
	hold(in.Address, "hold")
	slog.Info("a second hub is expected", "by", r.user.ID)
	v, err := a.secondNow(r.Context())
	if err != nil {
		return err
	}
	u, _ := url.Parse(a.public)
	v.Command = "curl -fsSL --connect-to " + net.JoinHostPort(u.Hostname(), v.Port) + ":" + ownAddress() + " " + a.public + "/hub/" + code + "/install.sh | sudo sh"
	writeJSON(w, http.StatusCreated, v)
	return nil
}

func (a *app) removeSecond(w http.ResponseWriter, r *request) error {
	if err := a.keepChanges(r.Context(), false); err != nil {
		return err
	}
	// The shared address stays: the router already leads to it.
	if err := a.pair.change(func(s *pairState) { s.PeerKey, s.PeerAt, s.Host, s.Seen, s.Code, s.Until = "", "", "", 0, "", 0 }); err != nil {
		return err
	}
	a.pair.close()
	slog.Info("second hub removed", "by", r.user.ID)
	return a.getSecond(w, r)
}

func (a *app) switchHubs(w http.ResponseWriter, r *request) error {
	v, err := a.secondNow(r.Context())
	if err != nil {
		return err
	}
	a.pair.mu.Lock()
	session := a.pair.session
	a.pair.mu.Unlock()
	if v.State != "ready" || session == nil {
		return pairRefusal("Hub phụ chưa sẵn sàng. Chờ bản sao đầy đủ rồi thử lại.")
	}
	if a.updateNow().running() {
		return updateRefusal("Máy chủ đang cập nhật.")
	}
	a.mu.Lock()
	busy := a.upgrade != nil
	a.mu.Unlock()
	if busy {
		return updateRefusal("Đang nâng cấp firmware một camera. Hãy chờ xong rồi làm tiếp.")
	}
	soon, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := a.askSecond(soon, session); err != nil {
		return pairRefusal("Hub phụ không trả lời nên chưa chuyển. Hub này vẫn chạy.")
	}
	slog.Info("the second hub takes over", "by", r.user.ID)
	w.WriteHeader(http.StatusAccepted)
	time.AfterFunc(time.Second, func() { a.giveLead(session, false) })
	return nil
}

func (a *app) giveLead(session *yamux.Session, update bool) {
	a.leave(func() {
		err := a.pair.change(func(s *pairState) { s.Update = update })
		if err == nil {
			err = a.handOver(session)
		}
		if err != nil {
			slog.Error("the lead was not handed over", "err", err)
		}
	})
}

/* ---------- updates ---------- */

// With a second that is ready, the new version is first tried there. That one then takes the lead, and this machine updates
// itself once it follows. If the new version does not run as the leader, this one leads again, see watchLeader.

// updateSecond says whether the second began to update. It doesn't when it can't, and then this machine updates as if it were alone.
func (a *app) updateSecond(ctx context.Context) bool {
	v, err := a.secondNow(ctx)
	a.pair.mu.Lock()
	session := a.pair.session
	a.pair.mu.Unlock()
	if err != nil || v.State != "ready" || session == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := spoke.Tell(ctx, session, "update", nil); err != nil {
		slog.Warn("the second hub does not update", "err", err)
		return false
	}
	return true
}

func (a *app) followUpdate(ctx context.Context) {
	defer spoke.Caught()
	began, heard := time.Now(), time.Now()
	for ; ; sleep(ctx, 3*time.Second) {
		if ctx.Err() != nil {
			return
		}
		if time.Since(heard) > brokenAfter || time.Since(began) > updateLimit {
			a.saveBeforeUpdate("failed", "silent")
			return
		}
		a.pair.mu.Lock()
		session := a.pair.session
		a.pair.mu.Unlock()
		if session == nil { // it starts again with the new version
			continue
		}
		soon, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := a.askSecond(soon, session)
		cancel()
		if err != nil {
			continue
		}
		a.pair.mu.Lock()
		u := a.pair.told.Update
		a.pair.mu.Unlock()
		switch u.Phase {
		case "failed":
			a.saveBeforeUpdate("failed", "kept")
			a.mu.Lock()
			a.saving.detail = u.Reason
			a.mu.Unlock()
			return
		case "done":
			a.mu.Lock()
			busy := a.upgrade != nil
			a.saving.Phase = "trying"
			a.mu.Unlock()
			if v, err := a.secondNow(ctx); err != nil || v.State != "ready" || busy {
				if busy {
					heard = time.Now()
				}
				continue
			}
			a.saveBeforeUpdate("restarting", "")
			sleep(ctx, 3*time.Second) // so that open pages hear it before the server is gone
			a.giveLead(session, true)
			return
		}
		heard = time.Now()
		if u.Phase == "restarting" {
			u.Phase = "trying" // only there; the cameras go on here
		}
		a.mu.Lock()
		a.saving.Phase, a.saving.Progress = u.Phase, u.Progress
		a.mu.Unlock()
	}
}
