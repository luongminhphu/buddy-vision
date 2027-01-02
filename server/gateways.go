package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// The device gateway of each home, for admins: smart devices of any make connect to it inside their own network, and
// become sensors and gadgets like all others. The gateway itself is spoke/gateway.go, on this server and on every spoke.

// gatewayPassword is what the devices of a place sign in with, or "" while its gateway is off.
func (s *store) gatewayPassword(id int64) (string, error) {
	var sealed []byte
	err := s.db.QueryRow(`SELECT password_enc FROM gateways WHERE spoke_id IS NOT DISTINCT FROM NULLIF($1::BIGINT, 0) AND is_on`, id).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	password, err := s.open(sealed)
	return string(password), err
}

// askGateway asks the station of a place, here or far away.
func (a *app) askGateway(ctx context.Context, id int64, call spoke.Call, into any) error {
	var raw json.RawMessage
	if id == 0 {
		got, err := a.nodes.station.Devices(ctx, call)
		if err != nil {
			return err
		}
		raw, _ = json.Marshal(got)
	} else {
		l := hub.get(id)
		if l == nil {
			return errSpokeAway
		}
		reply, err := l.ask(ctx, call)
		if err != nil {
			if err == error(spokeRefusal("unknown call")) {
				return apiError{http.StatusConflict, "old_spoke", "Spoke ở nhà này đang chạy bản cũ. Hãy cập nhật nó ở trang Quản trị rồi thử lại."}
			}
			return err
		}
		raw = reply.Data
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(raw, into)
}

type gatewayView struct {
	Node    int64       `json:"node"` // 0: this server
	On      bool        `json:"on"`
	Online  bool        `json:"online"` // the place answers
	User    string      `json:"user"`
	Port    int         `json:"port"`
	Problem string      `json:"problem"` // why nothing is known of it
	Zigbee  *zigbeeView `json:"zigbee"`  // of the stick in this server; null where there can be none
	spoke.GatewayState
}

// sharedAddress is where the devices find this server when two take turns, or "".
func (a *app) sharedAddress(id int64) string {
	if id != 0 || a.pair == nil {
		return ""
	}
	return a.pair.now().Address
}

func (a *app) listGateways(w http.ResponseWriter, r *request) error {
	on := map[int64]bool{}
	rows, err := a.store.db.Query(`SELECT COALESCE(spoke_id, 0) FROM gateways WHERE is_on`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		on[id] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	spokes, err := a.spokeList()
	if err != nil {
		return err
	}
	list := []gatewayView{{}}
	for _, s := range spokes {
		if s.JoinedAt > 0 && s.LockedAt == 0 {
			list = append(list, gatewayView{Node: s.ID})
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var wg spoke.Group
	for i := range list {
		v := &list[i]
		v.On, v.User, v.Port, v.Things = on[v.Node], spoke.GatewayUser, int(spoke.GatewayPort), []spoke.Thing{}
		wg.Go(func() {
			err := a.askGateway(ctx, v.Node, spoke.Call{Do: "things"}, &v.GatewayState)
			known := apiError{}
			switch {
			case err == nil:
				v.Online, v.Address = true, cmp.Or(a.sharedAddress(v.Node), v.Address)
			case errors.As(err, &known):
				v.Online, v.Problem = true, said(w, known.message)
			}
		})
	}
	wg.Wait()
	list[0].Zigbee = a.zigbeeNow(w, time.Now())
	writeJSON(w, http.StatusOK, list)
	return nil
}

// putGateway turns one on or off. A new password is told this once: afterwards only a new one can be had.
func (a *app) putGateway(w http.ResponseWriter, r *request) error {
	var in struct {
		On    bool `json:"on"`
		Renew bool `json:"renew"` // whoever uses the old password is out
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id != 0 && in.On { // an old program would take the setup and do nothing
		if err := a.askGateway(r.Context(), id, spoke.Call{Do: "things"}, nil); err != nil {
			return err
		}
	}
	tx, err := a.store.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE gateways SET is_on = $2 WHERE spoke_id IS NOT DISTINCT FROM NULLIF($1::BIGINT, 0)`, id, in.On)
	if err != nil {
		return err
	}
	password := ""
	if n, _ := res.RowsAffected(); in.On && (n == 0 || in.Renew) {
		password = strings.ToLower(rand.Text()[:16]) // no sign that a device or its page could read as something else
		sealed := a.store.seal([]byte(password))
		if n == 0 {
			_, err = tx.Exec(`INSERT INTO gateways (spoke_id, is_on, password_enc) VALUES (NULLIF($1::BIGINT, 0), TRUE, $2)`, id, sealed)
		} else {
			_, err = tx.Exec(`UPDATE gateways SET password_enc = $2 WHERE spoke_id IS NOT DISTINCT FROM NULLIF($1::BIGINT, 0)`, id, sealed)
		}
		if err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	a.giveSetupTo(id)
	writeJSON(w, http.StatusOK, map[string]string{"password": password})
	return nil
}

// findJoinable looks for Shelly and Tasmota devices in the network of a place. It takes some seconds.
func (a *app) findJoinable(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	list := []spoke.Joinable{}
	if err := a.askGateway(r.Context(), id, spoke.Call{Do: "joinable", Path: a.sharedAddress(id)}, &list); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

func (a *app) joinGateway(w http.ResponseWriter, r *request) error {
	var in struct{ Address string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if !sensorAddress(in.Address) {
		return badRequest("Dữ liệu gửi lên không hợp lệ.")
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	err := a.askGateway(r.Context(), id, spoke.Call{Do: "join", Address: in.Address, Path: a.sharedAddress(id)}, nil)
	if known := (apiError{}); err != nil && !errors.As(err, &known) && !errors.Is(err, errSpokeAway) {
		slog.Info("a device did not join the gateway", "node", id, "err", err)
		err = apiError{http.StatusBadGateway, "join", "Thiết bị chưa nhận cài đặt. Kiểm tra cổng thiết bị đang bật và thiết bị còn điện, rồi thử lại."}
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) atGateway(id int64) bool {
	g, err := a.store.gadget(id)
	return err == nil && g.Device != ""
}

// addDeviceGadget adds what the gateway of a place can switch.
func (a *app) addDeviceGadget(ctx context.Context, in gadget) error {
	var there spoke.GatewayState
	if err := a.askGateway(ctx, in.Node, spoke.Call{Do: "things"}, &there); err != nil {
		return err
	}
	var found *spoke.Point
	for _, t := range there.Things {
		for _, p := range t.Points {
			if t.ID == in.Device && p.ID == in.Option && (in.Kind == "curtain" && p.Measures == spoke.Position && (p.Set || p.Ask) || in.Kind != "curtain" && p.Switch) {
				found = &p
			}
		}
	}
	if found == nil {
		return badRequest("Thiết bị này không còn ở cổng thiết bị. Hãy tải lại trang rồi thử lại.")
	}
	if found.Ask && !in.Sure {
		return badRequest("Hãy xác nhận đây là rèm, không phải cửa hay cổng.")
	}
	_, err := a.store.db.Exec(`INSERT INTO gadgets (name, kind, spoke_id, device, option_id, on_value, off_value, sure) VALUES ($1, $2, NULLIF($3::BIGINT, 0), $4, $5, 'on', 'off', $6) ON CONFLICT DO NOTHING`,
		in.Name, in.Kind, in.Node, in.Device, in.Option, found.Ask)
	if err == nil {
		go a.giveSetupTo(in.Node)
	}
	return err
}
