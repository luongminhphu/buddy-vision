package spoke

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
)

// Call is what the hub asks, one on each stream, as one line of JSON. After the answer to "dial" the stream belongs to
// the connection.
type Call struct {
	Do       string          `json:"do"` // dial, ask, open, look, update, system, policy, health, setup, finder, numbers, things, joinable, join, switch, pair or unpair
	Address  string          `json:"address,omitempty"`
	Path     string          `json:"path,omitempty"` // of numbers; of join: the gateway, when it isn't this machine's own address; of pair: the code
	Question *Question       `json:"question,omitempty"`
	Ports    []uint16        `json:"ports,omitempty"`
	Wake     bool            `json:"wake,omitempty"`
	Sum      string          `json:"sum,omitempty"`     // of the program to change to
	Ticket   string          `json:"ticket,omitempty"`  // lets it fetch that program or system
	Release  *Signed         `json:"release,omitempty"` // what is being changed to
	Data     json.RawMessage `json:"data,omitempty"`    // of policy, and of what a spoke sends
}

type Reply struct {
	Error    string            `json:"error,omitempty"`
	Answers  []Answer          `json:"answers,omitempty"`
	Open     []string          `json:"open,omitempty"`
	Networks []string          `json:"networks,omitempty"`
	MACs     map[string]string `json:"macs,omitempty"`
	Data     json.RawMessage   `json:"data,omitempty"`
}

// MaxData is the most that one message with data may hold.
const MaxData = 8 << 20

// What a spoke does besides carrying bytes hangs in here.
var (
	// Policy gets the rules of this home, as the hub wrote them: after each connection and whenever they change.
	Policy = func(json.RawMessage) error { return errors.New("not supported by this spoke") }
	// Keep gets the Setup of this place, in the same way.
	Keep = func(json.RawMessage) error { return errors.New("not supported by this spoke") }
	// Finder gets or drops the helper that finds people, see Station.SetFinder.
	Finder = func(Call, Fetch) error { return errors.New("unknown call") }
	// Finding tells how that goes, for the health answer.
	HowFinding = func() *Finding { return nil }
	// Things answers the calls about the device gateway, see Station.Devices.
	Things = func(context.Context, Call) (any, error) { return nil, errors.New("unknown call") }
	// Connected runs while there is a connection. With tell it sends something to the hub and gets its answer.
	Connected = func(ctx context.Context, tell func(ctx context.Context, do string, data any) (json.RawMessage, error)) {
	}
)

// Tell sends one message with data over the connection and waits for the answer. Both sides use it.
func Tell(ctx context.Context, session *yamux.Session, do string, data any) (json.RawMessage, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	stream, err := session.OpenStream()
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	defer context.AfterFunc(ctx, func() { stream.Close() })()
	stream.SetDeadline(time.Now().Add(time.Minute))
	if err := json.NewEncoder(stream).Encode(Call{Do: do, Data: raw}); err != nil {
		return nil, err
	}
	var reply Reply
	if err := json.NewDecoder(io.LimitReader(stream, MaxData)).Decode(&reply); err != nil {
		return nil, err
	}
	if reply.Error != "" {
		return nil, errors.New(reply.Error)
	}
	return reply.Data, nil
}

// Hello is what a spoke says about itself, in the headers of its call and when it joins.
type Hello struct {
	Host string `json:"host"`
	OS   string `json:"os"`
	Arch string `json:"arch"`
	Sum  string `json:"sum"` // of its own program, which is its version

	Built  int64 `json:"built,omitempty"`  // when that was made
	System int64 `json:"system,omitempty"` // when the system on its memory card was made; 0 on any other machine
	Failed int64 `json:"failed,omitempty"` // the last system that led back to the old one
}

// Config is kept beside the program, readable only for the account that runs it.
type Config struct {
	Hub   string `json:"hub"`             // https://host:port
	Token string `json:"token,omitempty"` // from before spokes had keys; the hub forgets it once it has the key
	Key   string `json:"key,omitempty"`   // the private one, see key.go
}

// Roots is only for the tests: normally the hub must have a certificate that this machine trusts anyway.
var Roots *x509.CertPool

func client() *http.Client { return ClientAt("") }

// ClientAt goes to that machine whatever the address says, which still has to fit its certificate. "" follows the address.
func ClientAt(at string) *http.Client {
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 15 * time.Second}
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 15 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, cmp.Or(at, address))
		},
		// The certificate is always checked. There is no way to switch that off, nor to use an older TLS.
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: Roots}},
		// The code and the key are for this hub alone.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func Muxing() *yamux.Config {
	c := yamux.DefaultConfig()
	c.AcceptBacklog = 1024
	c.KeepAliveInterval = 15 * time.Second // also keeps routers and proxies from dropping a quiet connection
	c.MaxStreamWindowSize = 2 << 20        // enough for a 4K camera on the other side of the world
	c.LogOutput = io.Discard
	return c
}

func me() Hello {
	host, _ := os.Hostname()
	h := Hello{Host: host, OS: runtime.GOOS, Arch: runtime.GOARCH, Built: Built()}
	h.System, h.Failed = systemState()
	if path, err := os.Executable(); err == nil {
		h.Sum, _ = Sum(path)
	}
	return h
}

func Sum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	_, err = io.Copy(sum, f)
	return hex.EncodeToString(sum.Sum(nil)), err
}

// ErrCode means that the code was used before, is too old, or never existed.
var ErrCode = errors.New("the code is no longer valid")

func secure(hub string) error {
	if !strings.HasPrefix(hub, "https://") {
		return errors.New("the hub must have an https:// address")
	}
	return nil
}

// Join makes a key that only this spoke has, and gives the hub its public half with the code, which works once.
func Join(ctx context.Context, hub, code string) (Config, error) {
	c := Config{Hub: strings.TrimSuffix(hub, "/"), Key: NewKey()}
	if err := secure(c.Hub); err != nil {
		return c, err
	}
	body, _ := json.Marshal(struct {
		Code string `json:"code"`
		Key  string `json:"key"`
		Hello
	}{code, c.Public(), me()})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Hub+"/spoke/join", bytes.NewReader(body))
	if err != nil {
		return c, err
	}
	resp, err := client().Do(req)
	if err != nil {
		return c, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return c, ErrCode
	}
	if resp.StatusCode != http.StatusOK {
		return c, fmt.Errorf("the hub answered %s", resp.Status)
	}
	return c, nil
}

// Reach says whether this program can talk to the hub at all. A new version must be able to before it takes over.
func (c Config) Reach(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Hub+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := client().Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	return nil
}

var (
	ErrRemoved = errors.New("the hub no longer knows this spoke")
	ErrUpdated = errors.New("a new version is in place")
)

// Run keeps the connection to the hub until the context ends. It returns ErrUpdated when the program should start again,
// and ErrRemoved when the hub does not know its key.
func (c Config) Run(ctx context.Context) error {
	if err := secure(c.Hub); err != nil {
		return err
	}
	l := &link{Config: c, hello: me(), updated: make(chan struct{})}
	wait := time.Second
	for {
		started := time.Now()
		err := l.once(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, ErrRemoved) || errors.Is(err, ErrUpdated) {
			return err
		}
		if time.Since(started) > time.Minute {
			wait = time.Second
		}
		slog.Info("not connected to the hub", "err", err, "again", wait)
		select {
		case <-time.After(wait/2 + rand.N(wait)): // spread, or all homes would call at once after the hub restarts
		case <-ctx.Done():
			return ctx.Err()
		}
		wait = min(wait*2, 30*time.Second)
	}
}

// SystemTakes is the most that a new system may take until it is in place.
const SystemTakes = 30 * time.Minute

type link struct {
	Config
	hello   Hello
	updated chan struct{}
	refused string // the version that did not work here
	proven  sync.Once
}

// call opens one connection to the hub. The first of them has part "".
func (l *link) call(ctx context.Context, part string) (session *yamux.Session, answer http.Header, err error) {
	header := l.Headers()
	about, _ := json.Marshal(l.hello)
	header.Set("X-Spoke", string(about))
	if part != "" {
		header.Set(PartHeader, part)
	}
	return l.Dial(ctx, "/spoke/link", "", header)
}

// Dial opens a connection to the hub, in which both sides can ask, and proves the key.
func (c Config) Dial(ctx context.Context, path, at string, header http.Header) (session *yamux.Session, answer http.Header, err error) {
	dial, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	ws, resp, err := websocket.Dial(dial, c.Hub+path, &websocket.DialOptions{HTTPClient: ClientAt(at), HTTPHeader: header})
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusGone {
			err = ErrRemoved
		}
		return nil, nil, err
	}
	if resp.Header.Get(ProveHeader) != "" {
		if err := c.prove(dial, ws); err != nil {
			ws.CloseNow()
			return nil, nil, err
		}
	}
	ws.SetReadLimit(-1)
	session, err = yamux.Client(websocket.NetConn(ctx, ws, websocket.MessageBinary), Muxing())
	return session, resp.Header, err
}

// video keeps a second connection while the first one is there. Video goes through it, so on a slow or lossy line a
// command to a camera never waits behind pictures. Without it everything goes through the first, as before.
func (l *link) video(ctx context.Context) {
	defer Caught()
	for wait := time.Second; ctx.Err() == nil; wait = min(wait*2, time.Minute) {
		session, _, err := l.call(ctx, PartVideo)
		if err == nil {
			wait = time.Second
			stop := context.AfterFunc(ctx, func() { session.Close() })
			for {
				var stream net.Conn
				if stream, err = session.Accept(); err != nil {
					break
				}
				go l.serve(ctx, stream, session)
			}
			stop()
			session.Close()
		}
		select {
		case <-time.After(wait/2 + rand.N(wait)):
		case <-ctx.Done():
		}
	}
}

func (l *link) once(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	session, answer, err := l.call(ctx, "")
	if err != nil {
		return err
	}
	defer session.Close()
	if strings.Contains(answer.Get(PartHeader), PartVideo) {
		go l.video(ctx)
	}
	defer context.AfterFunc(ctx, func() { session.Close() })()
	slog.Info("connected to the hub", "hub", l.Hub)
	go Steady(ctx, func(ctx context.Context) {
		Connected(ctx, func(ctx context.Context, do string, data any) (json.RawMessage, error) {
			return Tell(ctx, session, do, data)
		})
	})
	for {
		stream, err := session.Accept()
		if err != nil {
			select {
			case <-l.updated:
				return ErrUpdated
			default:
				return err
			}
		}
		go l.serve(ctx, stream, session)
	}
}

func (l *link) serve(ctx context.Context, stream net.Conn, session *yamux.Session) {
	defer Caught()
	defer stream.Close()
	call, err := ReadCall(stream)
	if err != nil {
		return
	}
	l.proven.Do(func() { // the hub knows us and asks for something: this system does its work
		go func() {
			defer Caught()
			if err := keepSystem(); err != nil {
				slog.Error("the new system is not kept", "err", err)
			}
		}()
	})
	limit := 2 * time.Minute
	if call.Do == "system" {
		limit = SystemTakes
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var reply Reply
	switch call.Do {
	case "dial":
		to, err := netip.ParseAddrPort(call.Address)
		if err != nil || !near(to.Addr()) {
			json.NewEncoder(stream).Encode(Reply{Error: "not on this network"})
			return
		}
		device, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", to.String())
		if err != nil {
			json.NewEncoder(stream).Encode(Reply{Error: err.Error()})
			return
		}
		defer device.Close()
		if json.NewEncoder(stream).Encode(Reply{}) != nil {
			return
		}
		Carry(stream, device)
		return
	case "ask":
		if call.Question != nil {
			reply.Answers = Ask(ctx, *call.Question)
		}
	case "open":
		reply.Open = Open(ctx, call.Ports)
	case "look":
		if call.Wake && Wake() {
			select {
			case <-time.After(9 * time.Second): // an address left behind takes Linux 8 seconds to forget
			case <-ctx.Done():
			}
		}
		reply.MACs = ARP()
		for _, p := range Networks() {
			reply.Networks = append(reply.Networks, p.Masked().String())
		}
	case "policy":
		if err := Policy(call.Data); err != nil {
			reply.Error = err.Error()
		}
	case "setup":
		if err := Keep(call.Data); err != nil {
			reply.Error = err.Error()
		}
	case "health":
		h := HealthOf(filepath.Dir(ConfigPath()))
		h.Finder = HowFinding()
		reply.Data, _ = json.Marshal(h)
	case "finder":
		if err := Finder(call, l.fetch); err != nil {
			reply.Error = err.Error()
		}
	case "numbers":
		found, err := Numbers(ctx, call.Address, call.Path)
		if err != nil {
			reply.Error = err.Error()
		}
		reply.Data, _ = json.Marshal(found)
	case "things", "joinable", "join", "switch", "pair", "unpair":
		found, err := Things(ctx, call)
		if err != nil {
			reply.Error = err.Error()
		}
		reply.Data, _ = json.Marshal(found)
	case "update":
		if err := l.update(ctx, call); err != nil {
			slog.Warn("not updated", "err", err)
			reply.Error = err.Error()
			break
		}
		json.NewEncoder(stream).Encode(reply)
		close(l.updated)
		session.Close()
		return
	case "system":
		if err := l.system(ctx, call); err != nil {
			slog.Warn("no new system", "err", err)
			reply.Error = err.Error()
			break
		}
		json.NewEncoder(stream).Encode(reply)
		trySystem()
		return
	default:
		reply.Error = "unknown call" // from a newer hub
	}
	json.NewEncoder(stream).Encode(reply)
}

func ReadCall(stream net.Conn) (call Call, err error) {
	stream.SetReadDeadline(time.Now().Add(30 * time.Second))
	defer stream.SetReadDeadline(time.Time{})
	line, err := ReadLine(stream)
	if err == nil {
		err = json.Unmarshal(line, &call)
	}
	return call, err
}

// Carry carries bytes both ways until one side is done.
func Carry(a, b net.Conn) {
	done := make(chan struct{}, 2)
	carry := func(to, from net.Conn) {
		io.Copy(to, from)
		done <- struct{}{}
	}
	go carry(a, b)
	go carry(b, a)
	<-done
	a.Close()
	b.Close()
	<-done
}

// ReadLine takes no byte beyond the line, since what follows may belong to somebody else.
func ReadLine(r io.Reader) ([]byte, error) {
	var line []byte
	for one := make([]byte, 1); len(line) < MaxData; {
		if _, err := io.ReadFull(r, one); err != nil {
			return nil, err
		}
		if one[0] == '\n' {
			return line, nil
		}
		line = append(line, one[0])
	}
	return nil, errors.New("line too long")
}

const maxProgram = 256 << 20

// update fetches the program that belongs to this hub, tries it, and puts it in the place of this one.
func (l *link) update(ctx context.Context, call Call) error {
	sum, target := call.Sum, runtime.GOOS+"-"+runtime.GOARCH
	select {
	case <-l.updated:
		return errors.New("already updated")
	default:
	}
	if sum == "" || sum == l.refused {
		return errors.New("this version did not work here before")
	}
	if official != "" || call.Release != nil {
		r, err := call.Release.Read()
		if err != nil {
			return err
		}
		if r.Programs[target] != sum {
			return errors.New("this program is not part of its release")
		}
		if r.Built < Built() { // an old one may have a hole that is known by now
			return errors.New("this version is older than the one here")
		}
	}
	path, err := os.Executable()
	if err != nil {
		return err
	}
	if _, err := os.Stat(ConfigPath()); err != nil {
		return errors.New("not installed by the usual way")
	}
	next := path + ".new"
	if runtime.GOOS == "windows" {
		next = strings.TrimSuffix(path, ".exe") + ".new.exe"
	}
	defer os.Remove(next) // nothing left to remove when all goes well
	if err := l.fetch(ctx, target, next, sum, call.Ticket); err != nil {
		return err
	}
	if out, err := exec.CommandContext(ctx, next, "check").CombinedOutput(); err != nil {
		l.refused = sum
		return fmt.Errorf("the new version cannot reach the hub from here: %v %s", err, out)
	}
	return Replace(next, path)
}

func (l *link) fetch(ctx context.Context, what, to, sum, ticket string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.Hub+"/spoke-program/"+what, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+ticket)
	resp, err := client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	f, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.LimitReader(resp.Body, maxProgram))
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if got, err := Sum(to); err != nil || got != sum {
		return fmt.Errorf("the download is damaged: %v", err)
	}
	return nil
}

// Replace puts one program in the place of another, which may be running: Windows lets that one be renamed only.
func Replace(next, path string) error {
	old := path + ".old"
	os.Remove(old)
	if err := os.Rename(path, old); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(next, path); err != nil {
		os.Rename(old, path)
		return err
	}
	os.Remove(old) // fails on Windows while it runs; the next time does it
	return nil
}

func ConfigPath() string {
	path, _ := os.Executable()
	return filepath.Join(filepath.Dir(path), "spoke.json")
}

func Load(path string) (c Config, err error) {
	raw, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	return c, err
}

func (c Config) Save(path string) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".new", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}
