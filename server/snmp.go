package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
)

// SNMP tells how much a camera sends and receives in all, to anywhere, but not to whom. It is off until an admin sets it
// up for a camera, and only ever reads.

const (
	oidUptime    = ".1.3.6.1.2.1.1.3.0"
	oidType      = ".1.3.6.1.2.1.2.2.1.3"
	oidReceived  = ".1.3.6.1.2.1.2.2.1.10"
	oidSent      = ".1.3.6.1.2.1.2.2.1.16"
	oidReceivedX = ".1.3.6.1.2.1.31.1.1.1.6" // the same in 64 bits, where there is
	oidSentX     = ".1.3.6.1.2.1.31.1.1.1.10"

	loopbackType = 24
	snmpTimeout  = 10 * time.Second
)

// snmpSettings are kept encrypted. Version 2c has no password worth the name: its community crosses the network in clear.
type snmpSettings struct {
	Version   string // 3 | 2c
	Port      uint16
	Community string
	Username  string
	Auth      string // SHA | SHA256 | MD5
	AuthKey   string
	Privacy   string // AES | DES
	PrivKey   string
}

var (
	snmpAuths     = map[string]gosnmp.SnmpV3AuthProtocol{"SHA": gosnmp.SHA, "SHA256": gosnmp.SHA256, "MD5": gosnmp.MD5}
	snmpPrivacies = map[string]gosnmp.SnmpV3PrivProtocol{"AES": gosnmp.AES, "DES": gosnmp.DES}
)

type counters struct {
	at             time.Time
	uptime         uint32 // hundredths of a second
	port           string // the network port counted
	wide           bool   // 64 bits
	sent, received uint64
}

type snmpState struct {
	last           *counters
	sent, received *int64
	failed         string
}

type snmpView struct {
	Version  string `json:"version"`
	Port     uint16 `json:"port"`
	Username string `json:"username"`
	Auth     string `json:"auth"`
	Privacy  string `json:"privacy"`
	Uptime   int64  `json:"uptime"` // seconds since the camera started; 0 while unknown
	Error    string `json:"error"`
}

func (s snmpState) view(set snmpSettings) *snmpView {
	v := &snmpView{Version: set.Version, Port: set.Port, Username: set.Username, Auth: set.Auth, Privacy: set.Privacy, Error: s.failed}
	if s.last != nil {
		v.Uptime = int64(s.last.uptime / 100)
	}
	return v
}

// readSNMP asks a device for the counters of its busiest network port. A bridge counts the same bytes again, so they are not added up.
func readSNMP(ctx context.Context, host string, set snmpSettings) (*counters, error) {
	ctx, cancel := context.WithTimeout(ctx, snmpTimeout)
	defer cancel()
	g := &gosnmp.GoSNMP{Target: host, Port: set.Port, Context: ctx, Timeout: 2 * time.Second, Retries: 1, MaxOids: gosnmp.MaxOids,
		Version: gosnmp.Version2c, Community: set.Community}
	if set.Version == "3" {
		g.Version, g.SecurityModel, g.MsgFlags = gosnmp.Version3, gosnmp.UserSecurityModel, gosnmp.AuthPriv
		g.SecurityParameters = &gosnmp.UsmSecurityParameters{UserName: set.Username, AuthenticationProtocol: snmpAuths[set.Auth],
			AuthenticationPassphrase: set.AuthKey, PrivacyProtocol: snmpPrivacies[set.Privacy], PrivacyPassphrase: set.PrivKey}
	}
	if err := g.Connect(); err != nil {
		return nil, err
	}
	defer g.Conn.Close()
	got, err := g.Get([]string{oidUptime})
	if err != nil {
		return nil, err
	}
	if len(got.Variables) == 0 || got.Variables[0].Type != gosnmp.TimeTicks {
		return nil, errUnsupported
	}
	c := &counters{at: time.Now(), uptime: uint32(gosnmp.ToBigInt(got.Variables[0].Value).Uint64())}
	column := func(oid string) (map[string]uint64, error) {
		list, err := g.WalkAll(oid)
		values := map[string]uint64{}
		for _, x := range list {
			values[strings.TrimPrefix(x.Name, oid)] = gosnmp.ToBigInt(x.Value).Uint64()
		}
		return values, err
	}
	types, err := column(oidType)
	if err != nil {
		return nil, err
	}
	received, err := column(oidReceivedX)
	if err != nil {
		return nil, err
	}
	sentOID := oidSentX
	if c.wide = len(received) > 0; !c.wide {
		if received, err = column(oidReceived); err != nil {
			return nil, err
		}
		sentOID = oidSent
	}
	sent, err := column(sentOID)
	if err != nil {
		return nil, err
	}
	for port, in := range received {
		if types[port] != loopbackType && (c.port == "" || in+sent[port] > c.sent+c.received || in+sent[port] == c.sent+c.received && port < c.port) {
			c.port, c.received, c.sent = port, in, sent[port]
		}
	}
	if c.port == "" {
		return nil, errUnsupported
	}
	return c, nil
}

// since turns two readings into rates. After a restart, or when another port became the busiest, there is nothing to compare.
func (c *counters) since(old *counters) (sent, received *int64) {
	if old == nil || c.port != old.port || c.wide != old.wide || c.uptime < old.uptime {
		return nil, nil
	}
	grown := func(now, before uint64) int64 {
		if !c.wide {
			return int64(uint32(now) - uint32(before)) // starts again from 0 every 4 GB
		}
		return int64(now - before)
	}
	return rate(grown(c.sent, old.sent), c.at.Sub(old.at)), rate(grown(c.received, old.received), c.at.Sub(old.at))
}

// askSNMP reads a camera, if it is set up for that.
func (a *app) askSNMP(ctx context.Context, c camera, v *vitals) (sent, received *int64, asked bool) {
	set, err := a.store.snmp(c.ID)
	if errors.Is(err, errNotFound) {
		a.monitor.mu.Lock()
		v.snmp = snmpState{}
		a.monitor.mu.Unlock()
		return nil, nil, false
	}
	var now *counters
	if err == nil {
		now, err = readSNMP(ctx, hostOf(c.URL), set)
	}
	if ctx.Err() != nil {
		return nil, nil, true
	}
	a.monitor.mu.Lock()
	defer a.monitor.mu.Unlock()
	if err != nil {
		if v.snmp.failed == "" {
			slog.Info("no answer by SNMP", "camera", c.ID, "err", err)
		}
		v.snmp.failed, v.snmp.sent, v.snmp.received = snmpProblem(err), nil, nil
		return nil, nil, true
	}
	sent, received = now.since(v.snmp.last)
	v.snmp = snmpState{last: now, sent: sent, received: received}
	return sent, received, true
}

func snmpProblem(err error) string {
	switch {
	case errors.Is(err, gosnmp.ErrUnknownUsername), errors.Is(err, gosnmp.ErrWrongDigest), errors.Is(err, gosnmp.ErrDecryption), errors.Is(err, gosnmp.ErrUnknownSecurityLevel),
		strings.Contains(err.Error(), "not authentic"): // the library has no name for this one
		return "Camera từ chối tài khoản SNMP. Hãy kiểm tra tên, mật khẩu và kiểu mã hoá."
	case errors.Is(err, errUnsupported):
		return "Camera có trả lời SNMP nhưng không cho biết lưu lượng mạng."
	}
	return "Camera không trả lời SNMP. Hãy kiểm tra SNMP đã bật trên camera, đúng phiên bản, cổng và tài khoản."
}

func (s *store) snmp(cameraID string) (snmpSettings, error) {
	var set snmpSettings
	var sealed []byte
	err := s.db.QueryRow(`SELECT settings_enc FROM snmp WHERE camera_id = $1`, cameraID).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return set, errNotFound
	}
	if err != nil {
		return set, err
	}
	return set, s.unseal(sealed, &set)
}

func (s *store) unseal(sealed []byte, into any) error {
	plain, err := s.open(sealed)
	if err != nil {
		return err
	}
	return json.Unmarshal(plain, into)
}

func (s *store) snmpAll() (map[string]snmpSettings, error) {
	rows, err := s.db.Query(`SELECT camera_id, settings_enc FROM snmp`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := map[string]snmpSettings{}
	for rows.Next() {
		var id string
		var sealed []byte
		var set snmpSettings
		if err := rows.Scan(&id, &sealed); err != nil {
			return nil, err
		}
		if err := s.unseal(sealed, &set); err != nil {
			return nil, err
		}
		all[id] = set
	}
	return all, rows.Err()
}

func (s *store) deleteSNMP(cameraID string) error {
	_, err := s.db.Exec(`DELETE FROM snmp WHERE camera_id = $1`, cameraID)
	return err
}

// putSNMP saves the settings only if the camera answers to them. Empty passwords keep the ones saved before.
func (a *app) putSNMP(w http.ResponseWriter, r *request) error {
	set := snmpSettings{Port: 161}
	if !readJSON(w, r.Request, &set) {
		return nil
	}
	cam, err := a.store.camera(r.PathValue("id"))
	if err != nil {
		return err
	}
	old, err := a.store.snmp(cam.ID)
	if err != nil && !errors.Is(err, errNotFound) {
		return err
	}
	if set.Version == old.Version && set.Username == old.Username {
		set.Community = firstNonEmpty(set.Community, old.Community)
		set.AuthKey, set.PrivKey = firstNonEmpty(set.AuthKey, old.AuthKey), firstNonEmpty(set.PrivKey, old.PrivKey)
	}
	switch set.Version {
	case "3":
		set.Community = ""
		if set.Username == "" || len(set.AuthKey) < 8 || len(set.PrivKey) < 8 {
			return badRequest("Hãy nhập tên người dùng và hai mật khẩu SNMP, mỗi mật khẩu ít nhất 8 ký tự.")
		}
		if _, ok := snmpAuths[set.Auth]; !ok {
			return errInvalidValue
		}
		if _, ok := snmpPrivacies[set.Privacy]; !ok {
			return errInvalidValue
		}
	case "2c":
		set = snmpSettings{Version: "2c", Port: set.Port, Community: set.Community}
		if set.Community == "" {
			return badRequest("Hãy nhập community của SNMP.")
		}
	default:
		return errInvalidValue
	}
	if set.Port == 0 {
		return errInvalidValue
	}
	if _, far := spokeOf(hostOf(cam.URL)); far {
		return badRequest("Camera ở nhà khác chưa dùng được SNMP.")
	}
	if err := cam.reach(r.Context()); err != nil { // before the password goes out
		return err
	}
	if _, err := readSNMP(r.Context(), hostOf(cam.URL), set); err != nil {
		slog.Info("no answer by SNMP", "camera", cam.ID, "err", err)
		return badRequest(snmpProblem(err))
	}
	plain, err := json.Marshal(set)
	if err != nil {
		return err
	}
	if _, err := a.store.db.Exec(`INSERT INTO snmp (camera_id, settings_enc) VALUES ($1, $2)
		ON CONFLICT (camera_id) DO UPDATE SET settings_enc = excluded.settings_enc`, cam.ID, a.store.seal(plain)); err != nil {
		return err
	}
	a.monitor.mu.Lock()
	if v := a.monitor.cameras[cam.ID]; v != nil {
		v.snmp = snmpState{}
	}
	a.monitor.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) removeSNMP(w http.ResponseWriter, r *request) error {
	if err := a.store.deleteSNMP(r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
