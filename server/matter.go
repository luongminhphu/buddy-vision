package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
	"github.com/luongminhphu/buddy-vision/server/spoke/matter"
)

// Matter devices of each home, for admins. The program at the place talks to them, see spoke/matter.go; the keys and the
// list of devices are kept here, so that a backup has them and a new spoke goes on where the old one stopped.

// fabric is that of a place whose gateway was turned on, made when there is none yet. change edits it first.
func (s *store) fabric(id int64, change func(*matter.Fabric)) (*matter.Fabric, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var sealed []byte
	if err := tx.QueryRow(`SELECT matter_enc FROM gateways WHERE spoke_id IS NOT DISTINCT FROM NULLIF($1::BIGINT, 0) FOR UPDATE`, id).Scan(&sealed); err != nil {
		return nil, err
	}
	f, err := matter.Fabric{}, error(nil)
	if sealed == nil {
		f, err = matter.NewFabric()
	} else {
		var raw []byte
		if raw, err = s.open(sealed); err == nil {
			err = json.Unmarshal(raw, &f)
		}
	}
	if err != nil {
		return nil, err
	}
	if change == nil && sealed != nil {
		return &f, nil
	}
	if change != nil {
		change(&f)
	}
	raw, err := json.Marshal(f)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE gateways SET matter_enc = $2 WHERE spoke_id IS NOT DISTINCT FROM NULLIF($1::BIGINT, 0)`, id, s.seal(raw)); err != nil {
		return nil, err
	}
	return &f, tx.Commit()
}

// matterProblem puts into words why a device was not added or removed. A spoke sends only the text of an error.
func matterProblem(err error) error {
	said := func(e error) bool { return strings.Contains(err.Error(), e.Error()) }
	known := apiError{}
	words := "Chưa ghép xong. Để thiết bị gần router, mở lại chế độ ghép nối để lấy mã mới rồi thử lại."
	switch {
	case errors.As(err, &known) || errors.Is(err, errSpokeAway):
		return err
	case said(matter.ErrCode):
		words = "Mã chưa đúng. Mã ghép nối có 11 hoặc 21 số, hoặc bắt đầu bằng MT:."
	case said(matter.ErrNobody):
		words = "Không thấy thiết bị nào đang chờ ghép với mã này. Kiểm tra thiết bị đã vào mạng nhà, và mã vừa lấy trong app của thiết bị còn hạn."
	case said(matter.ErrWrong):
		words = "Thiết bị không nhận mã này. Mở lại chế độ ghép nối để lấy mã mới rồi thử lại."
	case said(matter.ErrAlready):
		words = "Thiết bị này đã có trong app rồi."
	case said(matter.ErrFull):
		words = "Thiết bị đã nối với số app tối đa. Gỡ thiết bị khỏi một app khác rồi thử lại."
	}
	return apiError{http.StatusUnprocessableEntity, "matter", words}
}

func (a *app) addMatter(w http.ResponseWriter, r *request) error {
	var in struct{ Code string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if len(in.Code) > 100 {
		return matterProblem(matter.ErrCode)
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if password, err := a.store.gatewayPassword(id); err != nil {
		return err
	} else if password == "" {
		return apiError{http.StatusUnprocessableEntity, "matter", "Hãy bật cổng thiết bị trước."}
	}
	number, _ := json.Marshal(rand.Uint64N(1<<60) + 1<<8)                                  // never one that was there before
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 85*time.Second) // whoever closes the page still gets the device
	defer cancel()
	var node matter.Node
	if err := a.askGateway(ctx, id, spoke.Call{Do: "pair", Path: in.Code, Data: number}, &node); err != nil {
		slog.Info("a Matter device was not added", "node", id, "err", err)
		return matterProblem(err)
	}
	if _, err := a.store.fabric(id, func(f *matter.Fabric) { f.Nodes = append(f.Nodes, node) }); err != nil {
		return err
	}
	a.giveSetupTo(id)
	a.nameMatter(ctx, id, node.ID)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// nameMatter waits a moment until a new device has told who it is, and keeps its name.
func (a *app) nameMatter(ctx context.Context, id int64, node uint64) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		var there spoke.GatewayState
		if a.askGateway(ctx, id, spoke.Call{Do: "things"}, &there) != nil {
			return
		}
		for _, t := range there.Things {
			if t.ID != spoke.MatterID(node) || !t.Online {
				continue
			}
			if _, err := a.store.fabric(id, func(f *matter.Fabric) {
				for i := range f.Nodes {
					if f.Nodes[i].ID == node {
						f.Nodes[i].Name = t.Name
					}
				}
			}); err != nil {
				slog.Warn("the name of a Matter device was not kept", "err", err)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (a *app) removeMatter(w http.ResponseWriter, r *request) error {
	var in struct {
		Device string `json:"device"`
		Lost   bool   `json:"lost"` // it is broken or gone, so it can't be told
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	hex, ok := strings.CutPrefix(in.Device, "matter/")
	device, err := strconv.ParseUint(hex, 16, 64)
	if !ok || err != nil {
		return badRequest("Dữ liệu gửi lên không hợp lệ.")
	}
	if !in.Lost {
		number, _ := json.Marshal(device)
		if err := a.askGateway(r.Context(), id, spoke.Call{Do: "unpair", Data: number}, nil); err != nil {
			if known := (apiError{}); errors.As(err, &known) || errors.Is(err, errSpokeAway) {
				return err
			}
			slog.Info("a Matter device was not removed", "node", id, "err", err)
			return apiError{http.StatusConflict, "matter_away", "Thiết bị không trả lời nên chưa gỡ được."}
		}
	}
	if _, err := a.store.fabric(id, func(f *matter.Fabric) {
		f.Nodes = slices.DeleteFunc(f.Nodes, func(n matter.Node) bool { return n.ID == device })
	}); err != nil {
		return err
	}
	a.giveSetupTo(id)
	w.WriteHeader(http.StatusNoContent)
	return nil
}
