package main

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// How each camera is doing, for admins: does it answer, how fast, how much it sends. Measured with every health check.

const (
	sampleRetention = 7 * 24 * time.Hour
	monitorPoints   = 96                     // in a chart
	slowAnswer      = 500 * time.Millisecond // at home a camera answers within a few
	troubleFor      = 10 * time.Minute
)

// monitor holds what the next measurement is compared with. Its zero value is ready.
type monitor struct {
	mu      sync.Mutex
	cameras map[string]*vitals
	router  routerState
	flows   flowState
}

type vitals struct {
	at     time.Time // of the last measurement
	answer float64   // milliseconds, smoothed, so that one slow answer is no trouble
	video  *int64    // bits a second, like all rates here; nil while unknown
	bytes  int64     // of video since the server started
	snmp   snmpState
}

// sample is one line about a camera.
type sample struct {
	camera                    string
	at                        int64
	ms, video, sent, received *int64
}

// measure takes one sample of a camera. Only a camera that was just recognised is asked by SNMP.
func (a *app) measure(ctx context.Context, c camera, answered bool, took time.Duration, now time.Time) *sample {
	bytes, _ := a.live.traffic(c.ID)
	a.monitor.mu.Lock()
	if a.monitor.cameras == nil {
		a.monitor.cameras = map[string]*vitals{}
	}
	v := a.monitor.cameras[c.ID]
	if v == nil {
		v = &vitals{}
		a.monitor.cameras[c.ID] = v
	}
	var ms *int64
	if answered {
		x := took.Milliseconds()
		if ms = &x; v.answer == 0 {
			v.answer = float64(x)
		}
		v.answer = .7*v.answer + .3*float64(x)
	}
	if !v.at.IsZero() {
		v.video = rate(bytes-v.bytes, now.Sub(v.at))
	}
	v.at, v.bytes = now, bytes
	video := v.video
	a.monitor.mu.Unlock()

	var sent, received *int64
	if answered {
		var asked bool
		if sent, received, asked = a.askSNMP(ctx, c, v); !asked {
			d, _ := a.monitor.onNetwork(c)
			sent, received = d.sent, d.received
		}
	}
	return &sample{c.ID, now.Unix(), ms, video, sent, received}
}

// keepSamples writes a whole round at once: each write wakes the disk, and memory cards wear out. It skips nil.
func (s *store) keepSamples(list ...*sample) {
	var ids []string
	var at []int64
	var ms, video, sent, received []*int64
	for _, x := range list {
		if x != nil {
			ids, at, ms = append(ids, x.camera), append(at, x.at), append(ms, x.ms)
			video, sent, received = append(video, x.video), append(sent, x.sent), append(received, x.received)
		}
	}
	if len(ids) == 0 {
		return
	}
	if _, err := s.db.Exec(`INSERT INTO camera_samples (camera_id, at, ms, video, sent, received) SELECT c.id, x.at, x.ms, x.video, x.sent, x.received
		FROM unnest($1::TEXT[], $2::BIGINT[], $3::BIGINT[], $4::BIGINT[], $5::BIGINT[], $6::BIGINT[]) AS x(id, at, ms, video, sent, received)
		JOIN cameras c ON c.id = x.id`, ids, at, ms, video, sent, received); err != nil {
		slog.Error("measurements not kept", "err", err)
	}
}

func (s *store) forgetSamples(now time.Time) {
	if _, err := s.db.Exec(`DELETE FROM camera_samples WHERE at < $1`, now.Add(-sampleRetention).Unix()); err != nil {
		slog.Error("old measurements not deleted", "err", err)
	}
	for _, table := range []string{"flows", "flow_hours"} {
		if _, err := s.db.Exec(`DELETE FROM `+table+` WHERE hour < $1`, now.Add(-sampleRetention).Unix()/3600); err != nil {
			slog.Error("old reports not deleted", "err", err)
		}
	}
}

func rate(bytes int64, over time.Duration) *int64 {
	if bytes < 0 || over <= 0 {
		return nil
	}
	x := int64(float64(bytes) * 8 / over.Seconds())
	return &x
}

type point struct {
	At       int64    `json:"at"`
	Up       float64  `json:"up"`       // share of the checks that the camera answered
	Answer   *float64 `json:"answer"`   // milliseconds
	Video    *float64 `json:"video"`    // bits a second that this server took from the camera
	Sent     *float64 `json:"sent"`     // bits a second out of the camera, to anywhere
	Received *float64 `json:"received"` // bits a second into the camera
}

type monitored struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Host     string    `json:"host"`
	Node     int64     `json:"node"`    // the spoke it is behind, 0 for this server's own network
	State    string    `json:"state"`   // good, trouble, lost, or unknown before the first check
	Reasons  []string  `json:"reasons"` // what is wrong, in words
	Bridged  bool      `json:"bridged"` // reached through a program on the server, so that is what was measured
	Checked  int64     `json:"checked"`
	Answer   *float64  `json:"answer"`
	Up       *float64  `json:"up"` // over the whole time asked for
	Video    *int64    `json:"video"`
	Sent     *int64    `json:"sent"`
	Received *int64    `json:"received"`
	Source   string    `json:"source"` // of the two above: snmp, unifi, or empty while nobody counts
	Signal   *int64    `json:"signal"` // of the Wi-Fi in dBm; null by cable or while unknown
	SNMP     *snmpView `json:"snmp"`   // null while off
	Points   []point   `json:"points"`
	// Where it sends to on the internet, as far as the router told. Empty is not the same as nowhere: see flowsView.
	Destinations []destination `json:"destinations"`
	Tracked      bool          `json:"tracked"` // recognised well enough to match it with the router's reports
}

// getMonitor answers with every camera: this is for admins, who see them all.
func (a *app) getMonitor(w http.ResponseWriter, r *request) error {
	period := 24 * time.Hour
	if r.URL.Query().Get("days") == "7" {
		period = sampleRetention
	}
	now := time.Now()
	out, flows, err := a.monitored(r.Context(), w, now, period)
	if err != nil {
		return err
	}
	router, err := a.routerView(w)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"router": router, "flows": flows, "from": now.Add(-period).Unix(), "until": now.Unix(), "cameras": out})
	return nil
}

// monitored tells how every camera is doing, in the language of the reader of w, or in Vietnamese without one.
func (a *app) monitored(ctx context.Context, w http.ResponseWriter, now time.Time, period time.Duration) ([]monitored, *flowsView, error) {
	list, err := a.store.cameras()
	if err != nil {
		return nil, nil, err
	}
	points, up, err := a.store.points(ctx, now, period)
	if err != nil {
		return nil, nil, err
	}
	snmp, err := a.store.snmpAll()
	if err != nil {
		return nil, nil, err
	}
	since := now.Add(-period)
	flows, err := a.flowsView(ctx, w, since, now)
	if err != nil {
		return nil, nil, err
	}
	destinations := map[string][]destination{}
	if flows != nil {
		if destinations, err = a.store.destinations(ctx, since, flows.Country); err != nil {
			return nil, nil, err
		}
	}
	out := []monitored{}
	for _, c := range list {
		m := monitored{ID: c.ID, Name: c.Name, Host: plainHost(hostOf(c.URL)), Node: homeOf(c), Points: points[c.ID], Reasons: []string{}}
		if m.Points == nil {
			m.Points = []point{}
		}
		if m.Destinations = destinations[c.ID]; m.Destinations == nil {
			m.Destinations = []destination{}
		}
		m.Tracked = c.MAC != ""
		if share, ok := up[c.ID]; ok {
			m.Up = &share
		}
		if ip, err := netip.ParseAddr(m.Host); err == nil {
			m.Bridged = ip.IsLoopback()
		}
		offline, events := a.health(c.ID)
		_, failed := a.live.traffic(c.ID)
		a.monitor.mu.Lock()
		var v vitals
		if known := a.monitor.cameras[c.ID]; known != nil {
			v = *known
		}
		a.monitor.mu.Unlock()
		if d, ok := a.monitor.onNetwork(c); ok {
			if m.Source = "unifi"; !offline {
				m.Sent, m.Received, m.Signal = d.sent, d.received, d.signal
			}
		}
		if set, ok := snmp[c.ID]; ok {
			m.Source, m.Sent, m.Received = "snmp", nil, nil
			m.SNMP = v.snmp.view(set)
			m.SNMP.Error = said(w, m.SNMP.Error)
			if !offline {
				m.Sent, m.Received = v.snmp.sent, v.snmp.received
			}
		}
		if !v.at.IsZero() {
			m.Checked = v.at.Unix()
			if m.State = "good"; !offline {
				m.Video = v.video
				if v.answer > 0 || m.Up != nil && *m.Up > 0 {
					m.Answer = &v.answer
				}
			}
			for _, x := range []struct {
				is   bool
				text string
			}{
				{events == "failed", "Không báo sự kiện"},
				{v.answer > float64(slowAnswer.Milliseconds()), "Trả lời chậm"},
				{now.Sub(failed) < troubleFor && (v.video == nil || *v.video == 0), "Hình trực tiếp vừa bị ngắt"},
				{m.Up != nil && *m.Up < .99, "Có lúc mất kết nối"},
				{m.Signal != nil && *m.Signal < weakSignal, "Sóng Wi-Fi yếu"},
				{m.SNMP != nil && m.SNMP.Error != "", "SNMP không trả lời"},
			} {
				if x.is && !offline {
					m.State = "trouble"
					m.Reasons = append(m.Reasons, said(w, x.text))
				}
			}
			if offline {
				m.State, m.Reasons = "lost", []string{said(w, "Mất kết nối")}
			}
		} else {
			m.State = "unknown"
		}
		out = append(out, m)
	}
	return out, flows, nil
}

// points sums up the measurements of every camera, and tells what share of all checks each one answered.
func (s *store) points(ctx context.Context, now time.Time, period time.Duration) (map[string][]point, map[string]float64, error) {
	step := int64(period.Seconds()) / monitorPoints
	from := now.Unix() - int64(period.Seconds())
	rows, err := s.db.QueryContext(ctx, `SELECT camera_id, (at - $1) / $2, count(*), count(ms), avg(ms)::FLOAT8, avg(video)::FLOAT8, avg(sent)::FLOAT8, avg(received)::FLOAT8
		FROM camera_samples WHERE at > $1 GROUP BY 1, 2 ORDER BY 1, 2`, from, step)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	list, up, checks := map[string][]point{}, map[string]float64{}, map[string]float64{}
	for rows.Next() {
		var id string
		var i int64
		var all, answered float64
		var p point
		if err := rows.Scan(&id, &i, &all, &answered, &p.Answer, &p.Video, &p.Sent, &p.Received); err != nil {
			return nil, nil, err
		}
		p.At, p.Up = from+i*step, answered/all
		list[id] = append(list[id], p)
		up[id], checks[id] = up[id]+answered, checks[id]+all
	}
	for id := range up {
		up[id] = math.Floor(up[id]/checks[id]*1e4) / 1e4 // 99.99 % is not rounded up to never lost
	}
	return list, up, rows.Err()
}
