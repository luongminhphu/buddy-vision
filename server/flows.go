package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/netsampler/goflow2/v2/decoders/netflow"
	"github.com/netsampler/goflow2/v2/decoders/sflow"
	"github.com/phuslu/iploc"
)

// Which addresses on the internet a camera talks to: only the router sees that. It reports connections as NetFlow 9, IPFIX
// or sFlow to a port that is open only while an admin has named the router, and only to that router, on the home network.
// The country comes from a table inside this program, so no address is ever sent to anyone to look it up.

const (
	flowsQuiet  = 15 * time.Minute // a router sends templates every few minutes even in a quiet home
	flowsChecks = 30 * time.Second
	flowsWrites = 30 * time.Second // a router can report every second, and each write wakes the disk
	addressesOf = 20               // shown per country
)

type flowSettings struct {
	Address string // of the router, as the reports come from it
	Port    uint16
	Country string // where the home is, two letters
	MAC     string // of the router, learned from its first report
}

// flowState is guarded by the monitor's lock.
type flowState struct {
	set     *flowSettings // nil while off
	failed  string
	last    time.Time // of the last report that could be read
	home    time.Time // of the last one that named a device at home
	sampled int64     // the router reports 1 in so many connections; 0 when it does not say
	other   string    // who else sends reports here
}

type flowsView struct {
	Address string `json:"address"`
	Port    uint16 `json:"port"`
	Country string `json:"country"`
	Last    int64  `json:"last"`    // 0 before the first report
	Hours   int    `json:"hours"`   // with reports, in the time asked for
	Sampled int64  `json:"sampled"` // 1 in so many connections; 0 when the router does not say
	Error   string `json:"error"`
}

type remote struct {
	IP       string `json:"ip"`
	Sent     int64  `json:"sent"` // bytes from the camera
	Received int64  `json:"received"`
	Last     int64  `json:"last"`
}

type destination struct {
	Country   string   `json:"country"` // two letters, or empty when the table does not know
	Abroad    bool     `json:"abroad"`
	Sent      int64    `json:"sent"`
	Received  int64    `json:"received"`
	Addresses int      `json:"addresses"`
	Top       []remote `json:"top"`
}

// passed is one report: so many bytes from one address to another.
type passed struct {
	from, to, inside netip.Addr // inside is the receiver behind the router's address translation, when that is told
	bytes            int64
}

// localAddress is the server's own address on the way to another one. Nothing is sent to find out.
func localAddress(to string) string {
	conn, err := net.Dial("udp4", net.JoinHostPort(to, "9"))
	if err != nil {
		return ""
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String()
}

// watchFlows listens while there is a router to listen to.
func (a *app) watchFlows(ctx context.Context) {
	set, err := a.store.flowSource()
	if err != nil && !errors.Is(err, errNotFound) {
		slog.Error("flow settings", "err", err)
	}
	if err == nil {
		a.monitor.mu.Lock()
		a.monitor.flows.set = &set
		a.monitor.mu.Unlock()
	}
	for sleep(ctx, time.Second) {
		a.monitor.mu.Lock()
		now := a.monitor.flows.set
		a.monitor.mu.Unlock()
		if now == nil {
			continue
		}
		if err := a.listenFlows(ctx, now); err != nil {
			slog.Warn("reports from the router not received", "err", err)
			a.monitor.mu.Lock()
			if a.monitor.flows.set == now {
				a.monitor.flows.failed = "Máy chủ chưa mở được cổng này để nhận dữ liệu. Có thể một chương trình khác đang dùng cổng, hãy chọn cổng khác."
			}
			a.monitor.mu.Unlock()
			sleep(ctx, flowsChecks)
		}
	}
}

// listenFlows returns when the settings change.
func (a *app) listenFlows(ctx context.Context, set *flowSettings) error {
	router, err := netip.ParseAddr(set.Address)
	if err != nil {
		return err
	}
	conn, err := net.ListenPacket("udp4", net.JoinHostPort(localAddress(set.Address), strconv.Itoa(int(set.Port))))
	if err != nil {
		return err
	}
	defer conn.Close()
	slog.Info("receiving reports from the router", "router", set.Address, "at", conn.LocalAddr())
	var (
		buf       = make([]byte, 65535)
		templates = netflow.CreateTemplateSystem()
		cameras   map[netip.Addr]string
		checked   time.Time
		trusted   bool
		hour      int64
		waiting   = traffic{}
		written   time.Time // zero, so that the first report shows at once
	)
	write := func() {
		written = time.Now()
		if err := a.store.keepFlows(waiting); err != nil {
			slog.Error("reports not kept", "err", err) // they wait for the next time
			return
		}
		clear(waiting)
	}
	defer write()
	for ctx.Err() == nil {
		if len(waiting) > 0 && time.Since(written) > flowsWrites {
			write()
		}
		a.monitor.mu.Lock()
		current := a.monitor.flows.set == set
		a.monitor.mu.Unlock()
		if !current {
			return nil
		}
		conn.SetReadDeadline(time.Now().Add(time.Second))
		n, from, err := conn.ReadFrom(buf)
		if errors.Is(err, context.DeadlineExceeded) || isTimeout(err) {
			continue
		}
		if err != nil {
			return err
		}
		now := time.Now()
		if sender := from.(*net.UDPAddr).AddrPort().Addr().Unmap(); sender != router {
			if sender.IsPrivate() {
				a.monitor.mu.Lock()
				a.monitor.flows.other = sender.String()
				a.monitor.mu.Unlock()
			}
			continue
		}
		if now.Sub(checked) > flowsChecks {
			checked = now
			trusted = a.sameRouter(set)
			if cameras, err = a.cameraAddresses(); err != nil {
				slog.Error("cameras for the router's reports", "err", err)
			}
		}
		if !trusted {
			continue
		}
		list, sampled, err := readFlows(buf[:n], templates)
		problem := ""
		if errors.Is(err, errOldNetFlow) {
			problem = "Router đang gửi NetFlow phiên bản cũ. Hãy chọn phiên bản 9 hoặc 10 (IPFIX) trong router."
		} else if err != nil && !errors.Is(err, netflow.ErrorTemplateNotFound) { // which comes a few minutes later
			slog.Debug("a report from the router could not be read", "err", err)
			problem = "Dữ liệu router gửi tới không đọc được. Hãy chọn NetFlow 9, IPFIX hoặc sFlow 5 trong router."
		}
		home := false
		for _, p := range list {
			home = home || p.from.IsPrivate() && isPublic(p.to) || isPublic(p.from) && (p.to.IsPrivate() || p.inside.IsPrivate())
		}
		a.monitor.mu.Lock()
		f := &a.monitor.flows
		if f.failed = problem; problem == "" {
			f.last = now
		}
		if sampled > 0 {
			f.sampled = sampled
		}
		if home {
			f.home = now
		}
		a.monitor.mu.Unlock()
		if this := now.Unix() / 3600; home && this != hour {
			if _, err := a.store.db.Exec(`INSERT INTO flow_hours (hour) VALUES ($1) ON CONFLICT DO NOTHING`, this); err != nil {
				slog.Error("reports not noted", "err", err)
			} else {
				hour = this
			}
		}
		waiting.add(list, cameras, now)
	}
	return nil
}

func isTimeout(err error) bool {
	var n net.Error
	return errors.As(err, &n) && n.Timeout()
}

// sameRouter tells the router from another device that took its address, by its network card where that can be seen.
func (a *app) sameRouter(set *flowSettings) bool {
	mac := arpTable()[set.Address]
	if mac == "" || mac == set.MAC {
		return true
	}
	known := set.MAC != ""
	if !known {
		set.MAC = mac // only the listener and a new save touch it
		if err := a.store.saveFlowSource(*set); err != nil {
			slog.Error("router not remembered", "err", err)
		}
		return true
	}
	a.monitor.mu.Lock()
	defer a.monitor.mu.Unlock()
	if a.monitor.flows.set == set {
		a.monitor.flows.failed = "Một thiết bị khác đang dùng địa chỉ của router, nên dữ liệu từ đó bị bỏ qua. Nếu bạn vừa thay router, hãy lưu lại kết nối này."
	}
	return false
}

// cameraAddresses are those of the cameras that are certainly there now: the last health check found the same network card.
func (a *app) cameraAddresses() (map[netip.Addr]string, error) {
	list, err := a.store.cameras()
	if err != nil {
		return nil, err
	}
	at := map[netip.Addr]string{}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, c := range list {
		if ip, err := netip.ParseAddr(hostOf(c.URL)); err == nil && c.MAC != "" && a.missed[c.ID] == 0 {
			at[ip] = c.ID
		}
	}
	return at, nil
}

var errOldNetFlow = errors.New("this is an old version of NetFlow")

// readFlows understands NetFlow 9, IPFIX and sFlow 5. Reports whose template has not come yet are left out.
func readFlows(raw []byte, templates netflow.NetFlowTemplateSystem) (list []passed, sampled int64, err error) {
	defer func() { // what a device on the network sends must not stop the server
		if p := recover(); p != nil {
			list, err = nil, fmt.Errorf("broken report: %v", p)
		}
	}()
	if len(raw) < 4 {
		return nil, 0, errors.New("too short")
	}
	switch version := binary.BigEndian.Uint16(raw); {
	case version == 0:
		list, sampled, err = readSFlow(raw)
		return list, sampled, err
	case version < 9:
		return nil, 0, errOldNetFlow
	}
	var v9 netflow.NFv9Packet
	var ipfix netflow.IPFIXPacket
	err = netflow.DecodeMessageVersion(bytes.NewBuffer(raw), templates, &v9, &ipfix)
	for _, set := range append(v9.FlowSets, ipfix.FlowSets...) {
		switch set := set.(type) {
		case netflow.DataFlowSet:
			for _, r := range set.Records {
				v := fieldsOf(r.Values)
				p := passed{from: v.address(8), to: v.address(12), inside: v.address(226), bytes: v.number(1)}
				if p.bytes == 0 {
					p.bytes = v.number(85) // where only the total is told
				}
				if p.from.IsValid() && p.to.IsValid() && p.bytes > 0 {
					list = append(list, p)
				}
			}
		case netflow.OptionsDataFlowSet:
			for _, r := range set.Records {
				sampled = max(sampled, fieldsOf(r.OptionsValues).sampling())
			}
		}
	}
	return list, sampled, err
}

// fields are the values of a report by their number in the IPFIX registry, which NetFlow 9 shares.
type fields map[uint16][]byte

func fieldsOf(values []netflow.DataField) fields {
	f := fields{}
	for _, v := range values {
		if raw, ok := v.Value.([]byte); ok && !v.PenProvided {
			f[v.Type] = raw
		}
	}
	return f
}

func (f fields) address(id uint16) netip.Addr {
	ip, _ := netip.AddrFromSlice(f[id])
	return ip
}

func (f fields) number(id uint16) (n int64) {
	if len(f[id]) > 8 {
		return 0
	}
	for _, b := range f[id] {
		n = n<<8 | int64(b)
	}
	return max(n, 0)
}

// sampling is N when 1 in N connections or packets is reported. Every maker has its own way to say it.
func (f fields) sampling() int64 {
	if one := f.number(309); one > 0 {
		return f.number(310) / one
	}
	for _, id := range []uint16{305, 396} { // so many taken, then so many left out
		if taken := f.number(id); taken > 0 {
			return (taken + f.number(id+1)) / taken
		}
	}
	return max(f.number(34), f.number(50))
}

// readSFlow makes an estimate: a switch sends the start of 1 in N packets.
func readSFlow(raw []byte) (list []passed, sampled int64, err error) {
	var packet sflow.Packet
	err = sflow.DecodeMessageVersion(bytes.NewBuffer(raw), &packet)
	for _, s := range packet.Samples {
		var records []sflow.FlowRecord
		var one int64
		switch s := s.(type) {
		case sflow.FlowSample:
			records, one = s.Records, int64(s.SamplingRate)
		case sflow.ExpandedFlowSample:
			records, one = s.Records, int64(s.SamplingRate)
		}
		sampled = max(sampled, one)
		for _, r := range records {
			if h, ok := r.Data.(sflow.SampledHeader); ok && h.Protocol == 1 {
				if from, to, ok := addressesIn(h.HeaderData); ok {
					list = append(list, passed{from: from, to: to, bytes: int64(h.FrameLength) * one})
				}
				break // the other records describe the same packet
			}
		}
	}
	return list, sampled, err
}

// addressesIn reads the IPv4 addresses of an Ethernet frame.
func addressesIn(frame []byte) (from, to netip.Addr, ok bool) {
	at := 12
	for len(frame) >= at+4 && (binary.BigEndian.Uint16(frame[at:]) == 0x8100 || binary.BigEndian.Uint16(frame[at:]) == 0x88a8) {
		at += 4 // a VLAN
	}
	if len(frame) < at+22 || binary.BigEndian.Uint16(frame[at:]) != 0x0800 {
		return
	}
	from, _ = netip.AddrFromSlice(frame[at+14 : at+18])
	to, _ = netip.AddrFromSlice(frame[at+18 : at+22])
	return from, to, true
}

// traffic is what cameras exchanged with the internet, by the hour.
type traffic map[talk]amount

type talk struct {
	camera string
	hour   int64
	other  netip.Addr
}

type amount struct{ sent, received, last int64 }

// add leaves other devices out: they are nobody's business here.
func (t traffic) add(list []passed, cameras map[netip.Addr]string, now time.Time) {
	for _, p := range list {
		id, sent, received, other := cameras[p.from], p.bytes, int64(0), p.to
		if id == "" {
			if id = cameras[p.to]; id == "" {
				id = cameras[p.inside]
			}
			sent, received, other = 0, p.bytes, p.from
		}
		if id == "" || !isPublic(other) {
			continue
		}
		k := talk{id, now.Unix() / 3600, other}
		t[k] = amount{t[k].sent + sent, t[k].received + received, now.Unix()}
	}
}

func (s *store) keepFlows(t traffic) error {
	if len(t) == 0 {
		return nil
	}
	tx, err := s.db.Begin() // all or nothing, so that trying again counts nothing twice
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, x := range t {
		if _, err := tx.Exec(`INSERT INTO flows (camera_id, hour, address, sent, received, last) SELECT id, $2, $3, $4, $5, $6 FROM cameras WHERE id = $1
			ON CONFLICT (camera_id, hour, address) DO UPDATE SET sent = flows.sent + excluded.sent, received = flows.received + excluded.received, last = excluded.last`,
			k.camera, k.hour, k.other.String(), x.sent, x.received, x.last); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// destinations sums up by camera and country, the most sent first.
func (s *store) destinations(ctx context.Context, since time.Time, home string) (map[string][]destination, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT camera_id, address, sum(sent)::BIGINT, sum(received)::BIGINT, max(last) FROM flows WHERE hour >= $1
		GROUP BY 1, 2 ORDER BY 3 DESC, 4 DESC, 2`, since.Unix()/3600)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := map[string][]destination{}
	for rows.Next() {
		var id string
		var r remote
		if err := rows.Scan(&id, &r.IP, &r.Sent, &r.Received, &r.Last); err != nil {
			return nil, err
		}
		ip, _ := netip.ParseAddr(r.IP)
		country := strings.ToUpper(iploc.IPCountry(ip))
		if len(country) != 2 || country == "ZZ" {
			country = ""
		}
		i := slices.IndexFunc(all[id], func(d destination) bool { return d.Country == country })
		if i < 0 {
			i = len(all[id])
			all[id] = append(all[id], destination{Country: country, Abroad: country != "" && country != home})
		}
		d := &all[id][i]
		d.Sent, d.Received, d.Addresses = d.Sent+r.Sent, d.Received+r.Received, d.Addresses+1
		if len(d.Top) < addressesOf {
			d.Top = append(d.Top, r)
		}
	}
	for _, list := range all {
		slices.SortStableFunc(list, func(x, y destination) int { return int(max(min(y.Sent-x.Sent, 1), -1)) })
	}
	return all, rows.Err()
}

// flowsView is nil while no router is named.
func (a *app) flowsView(ctx context.Context, w http.ResponseWriter, since, now time.Time) (*flowsView, error) {
	a.monitor.mu.Lock()
	f := a.monitor.flows
	a.monitor.mu.Unlock()
	if f.set == nil {
		return nil, nil
	}
	v := &flowsView{Address: f.set.Address, Port: f.set.Port, Country: f.set.Country, Sampled: f.sampled, Error: said(w, f.failed)}
	if err := a.store.db.QueryRowContext(ctx, `SELECT count(*) FROM flow_hours WHERE hour > $1`, since.Unix()/3600).Scan(&v.Hours); err != nil {
		return nil, err
	}
	if !f.last.IsZero() {
		v.Last = f.last.Unix()
	}
	switch {
	case v.Error != "":
	case f.last.IsZero() && f.other != "":
		v.Error = said(w, fmt.Sprintf("Có dữ liệu gửi tới từ %s, không phải từ địa chỉ đã nhập. Nếu đó là router của bạn, hãy nhập địa chỉ này.", f.other))
	case !f.last.IsZero() && now.Sub(f.last) > flowsQuiet:
		v.Error = said(w, "Router đã ngừng gửi dữ liệu. Hãy kiểm tra cài đặt trong router.")
	case !f.last.IsZero() && f.home.IsZero():
		v.Error = said(w, "Router có gửi dữ liệu nhưng chưa có kết nối nào của thiết bị trong nhà. Nếu vẫn vậy sau vài phút, hãy bật cho đúng mạng có camera.")
	}
	return v, nil
}

func (s *store) flowSource() (set flowSettings, err error) {
	var raw []byte
	err = s.db.QueryRow(`SELECT settings FROM flow_source`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return set, errNotFound
	}
	if err != nil {
		return set, err
	}
	return set, json.Unmarshal(raw, &set)
}

func (s *store) saveFlowSource(set flowSettings) error {
	raw, err := json.Marshal(set)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO flow_source (id, settings) VALUES (1, $1) ON CONFLICT (id) DO UPDATE SET settings = excluded.settings`, string(raw))
	return err
}

func (a *app) getFlows(w http.ResponseWriter, r *request) error {
	now := time.Now()
	v, err := a.flowsView(r.Context(), w, now.Add(-24*time.Hour), now)
	if err != nil {
		return err
	}
	toward := "192.0.2.1" // anywhere: the way out of the home network
	if v != nil {
		toward = v.Address
	}
	writeJSON(w, http.StatusOK, map[string]any{"flows": v, "collector": localAddress(toward)})
	return nil
}

var countryCode = regexp.MustCompile(`^[A-Z]{2}$`)

func (a *app) putFlows(w http.ResponseWriter, r *request) error {
	set := flowSettings{Port: 2055}
	if !readJSON(w, r.Request, &set) {
		return nil
	}
	set.MAC = ""
	ip, err := netip.ParseAddr(strings.TrimSpace(set.Address))
	if err != nil || !ip.Is4() || !ip.IsPrivate() && !ip.IsLoopback() {
		return badRequest("Hãy nhập địa chỉ IP của router trong mạng nhà, như 192.168.0.1.")
	}
	if set.Port < 1024 {
		return badRequest("Hãy chọn cổng từ 1024 tới 65535.")
	}
	if !countryCode.MatchString(set.Country) {
		return errInvalidValue
	}
	set.Address = ip.String()
	if err := a.store.saveFlowSource(set); err != nil {
		return err
	}
	a.monitor.mu.Lock()
	a.monitor.flows = flowState{set: &set}
	a.monitor.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) removeFlows(w http.ResponseWriter, _ *request) error {
	if _, err := a.store.db.Exec(`DELETE FROM flow_source`); err != nil {
		return err
	}
	a.monitor.mu.Lock()
	a.monitor.flows = flowState{}
	a.monitor.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
	return nil
}
