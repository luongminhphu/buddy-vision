package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// Lights, sirens and locks: what one camera sees can switch something on in another home. Some are wired to a camera or
// built into it, and its own commands reach them. A camera can't say what hangs on its output, so an admin does. The others
// are lights, sockets, sirens and curtains at the device gateway of a place, see gateways.go. No lock is among those.

type gadget struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"` // light | siren | lock | curtain
	CameraID   string `json:"cameraId"`
	Node       int64  `json:"node"`   // the home where it is, 0 for this server's
	Device     string `json:"device"` // at the gateway there, when CameraID is ""
	Option     string `json:"option"` // one of the camera's Advanced commands, or what the device calls it
	On         string `json:"on"`     // its values
	Off        string `json:"off"`
	IsOn       bool   `json:"isOn"`  // as this server left it: a camera doesn't say
	OffAt      int64  `json:"offAt"` // 0: until somebody switches it off
	SwitchedAt int64  `json:"switchedAt"`
	Problem    string `json:"problem"` // of the last try

	Level *float64 `json:"level"` // brightness of a light or how far a curtain is open, as the device says
	Dims  bool     `json:"dims"`  // a light that can be set to a brightness
	Stops bool     `json:"stops"` // a curtain that can be stopped on its way
	Sure  bool     `json:"sure"`  // the admin said that it is a curtain, where the device doesn't

	set  *float64 // the level that the next order carries
	stop bool     // the next order stops a curtain
}

// switching is what a watch does besides telling the family.
type switching struct {
	Gadget  int64 `json:"gadget"`
	Seconds int64 `json:"seconds"`
}

const (
	maxSiren     = 5 * 60
	maxLight     = 12 * 3600
	gadgetWait   = 25 * time.Second
	gadgetsEvery = 5 * time.Second
)

const gadgetColumns = `SELECT g.id, g.name, g.kind, COALESCE(g.camera_id, ''), COALESCE(g.spoke_id, c.spoke_id, 0), g.device, g.option_id, g.on_value, g.off_value, g.is_on, g.off_at, g.switched_at, g.problem, g.sure
	FROM gadgets g LEFT JOIN cameras c ON c.id = g.camera_id`

func (s *store) gadgets() ([]gadget, error) {
	rows, err := s.db.Query(gadgetColumns + ` ORDER BY g.name, g.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []gadget{}
	for rows.Next() {
		g, err := scanGadget(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, g)
	}
	return list, rows.Err()
}

func scanGadget(row interface{ Scan(...any) error }) (g gadget, err error) {
	err = row.Scan(&g.ID, &g.Name, &g.Kind, &g.CameraID, &g.Node, &g.Device, &g.Option, &g.On, &g.Off, &g.IsOn, &g.OffAt, &g.SwitchedAt, &g.Problem, &g.Sure)
	if errors.Is(err, sql.ErrNoRows) {
		err = errNotFound
	}
	return g, err
}

func (s *store) gadget(id int64) (gadget, error) {
	return scanGadget(s.db.QueryRow(gadgetColumns+` WHERE g.id = $1`, id))
}

// seesGadget: a camera's gadget goes with the camera. One at a gateway is in no area, so it is for those who see everything.
func (s scope) seesGadget(g gadget) bool { return s.all || g.CameraID != "" && s.sees(g.CameraID) }

// What a gateway refuses, in words for the person. A spoke says it as text.
var (
	errNoLevel    = apiError{http.StatusBadRequest, "no_level", "Đèn đang bật nhưng không trả lời lệnh chỉnh độ sáng."}
	errNotCurtain = apiError{http.StatusBadRequest, "not_curtain", "Cổng thiết bị không còn coi thiết bị này là rèm nên app không mở đóng nó. Gỡ rèm này rồi thêm lại. Nếu tên thiết bị có chữ cửa hay cổng thì đổi tên trước."}
)

// send gives the camera or the gateway one command. Only the part of its options that holds the command is asked for: a siren should not
// wait for the picture settings.
func (a *app) send(ctx context.Context, g gadget, value string) error {
	if g.Device != "" {
		o := spoke.Order{Thing: g.Device, Point: g.Option, On: value == g.On, Stop: g.stop, Sure: g.Sure}
		if o.On {
			o.Value = g.set
		}
		order, _ := json.Marshal(o)
		err := a.askGateway(ctx, g.Node, spoke.Call{Do: "switch", Data: order}, nil)
		switch {
		case err == nil:
		case err.Error() == spoke.ErrNoLevel.Error():
			return errNoLevel
		case err.Error() == spoke.ErrNotCurtain.Error():
			return errNotCurtain
		}
		return err
	}
	conn, err := a.conn(ctx, g.CameraID)
	if err != nil {
		return err
	}
	ask := conn.relayOptions
	switch g.Option {
	case "ptz/aux":
		ask = conn.ptzOptions
	case "device/aux":
		ask = conn.deviceOptions
	}
	list, err := ask(ctx)
	for _, o := range list {
		if o.ID == g.Option && slices.ContainsFunc(o.Choices, func(c choice) bool { return c.Value == value }) {
			return o.apply(ctx, value)
		}
	}
	if err == nil {
		err = errUnsupported
	}
	return err
}

// turn switches a gadget. The time to switch it off is saved first, so that a restart in between leaves no siren on.
func (a *app) turn(ctx context.Context, g gadget, on bool, seconds int64, now time.Time) error {
	defer a.tellHome(g.Node)        // it switches off what is still on when the connection breaks
	if g.Kind == "curtain" && !on { // nothing to switch off: a curtain only goes where somebody sends it
		_, err := a.store.db.Exec(`UPDATE gadgets SET is_on = FALSE, off_at = 0 WHERE id = $1`, g.ID)
		return err
	}
	// A curtain moves, and a light that is on only gets brighter or darker: a failure must not end in a switch-off.
	if g.Kind == "curtain" || on && g.set != nil && g.IsOn && seconds == 0 {
		return a.adjust(ctx, g, now)
	}
	offAt, value := int64(0), g.Off
	if on {
		value = g.On
		if seconds > 0 {
			offAt = now.Unix() + seconds
		}
		if _, err := a.store.db.Exec(`UPDATE gadgets SET off_at = $1, is_on = TRUE, switched_at = $2 WHERE id = $3`, offAt, now.Unix(), g.ID); err != nil {
			return err
		}
	}
	err := a.send(ctx, g, value)
	return errors.Join(err, a.switched(g, on, err, now))
}

// adjust sends an order that neither starts nor ends a time limit, and keeps what came of it.
func (a *app) adjust(ctx context.Context, g gadget, now time.Time) error {
	err := a.send(ctx, g, g.On)
	problem := ""
	if err != nil {
		slog.Warn("gadget not set", "gadget", g.ID, "err", err)
		problem = "Lần bấm gần nhất không tới được thiết bị."
		if known := (apiError{}); errors.As(err, &known) && (known == errNoLevel || known == errNotCurtain) {
			problem = known.message
		}
	}
	_, saved := a.store.db.Exec(`UPDATE gadgets SET switched_at = $1, problem = $2 WHERE id = $3`, now.Unix(), problem, g.ID)
	return errors.Join(err, saved)
}

// switched keeps what came of a command that was sent: err is what sending it said.
func (a *app) switched(g gadget, on bool, err error, now time.Time) error {
	problem := ""
	if err != nil {
		slog.Warn("gadget not switched", "gadget", g.ID, "camera", g.CameraID, "err", err)
		if problem = "Lần bấm gần nhất không tới được camera."; g.Device != "" {
			problem = "Lần bấm gần nhất không tới được thiết bị."
		}
	}
	var saved error
	switch {
	case err == nil && on:
		_, saved = a.store.db.Exec(`UPDATE gadgets SET problem = '' WHERE id = $1`, g.ID)
	case err == nil:
		_, saved = a.store.db.Exec(`UPDATE gadgets SET is_on = FALSE, off_at = 0, switched_at = $1, problem = '' WHERE id = $2`, now.Unix(), g.ID)
	case on && errors.Is(err, errNoLevel): // the lamp was on by itself: no reason to switch it off
		_, saved = a.store.db.Exec(`UPDATE gadgets SET problem = $1 WHERE id = $2`, errNoLevel.message, g.ID)
	case on: // the command may have arrived and only the answer been lost, so it is switched off soon in any case
		_, saved = a.store.db.Exec(`UPDATE gadgets SET off_at = $1, problem = $2 WHERE id = $3`, now.Add(10*time.Second).Unix(), problem, g.ID)
	default: // tried again until it is off, slowly when a wrong password could lock the account
		wait := 30 * time.Second
		if errors.Is(err, errCameraAuth) {
			wait = 5 * time.Minute
		}
		_, saved = a.store.db.Exec(`UPDATE gadgets SET off_at = $1, problem = $2 WHERE id = $3`, now.Add(wait).Unix(), problem, g.ID)
	}
	return saved
}

// tellHome gives another home what changed there.
func (a *app) tellHome(id int64) {
	if l := hub.get(id); l != nil {
		go a.giveSetup(context.Background(), l, false)
	}
}

// watchGadgets switches off what has been on long enough.
func (a *app) watchGadgets(ctx context.Context) {
	for sleep(ctx, gadgetsEvery) {
		a.switchOffDue(ctx, time.Now())
	}
}

func (a *app) switchOffDue(ctx context.Context, now time.Time) {
	list, err := a.store.gadgets()
	if err != nil {
		slog.Error("gadgets", "err", err)
		return
	}
	var wg spoke.Group
	for _, g := range list {
		if g.OffAt != 0 && g.OffAt <= now.Unix() {
			wg.Go(func() {
				ctx, cancel := context.WithTimeout(ctx, gadgetWait)
				defer cancel()
				a.turn(ctx, g, false, 0, now) // it notes and logs what went wrong
			})
		}
	}
	wg.Wait()
}

// react switches on what a watch asks for.
func (a *app) react(w watch, kinds ...string) {
	defer spoke.Caught()
	for _, x := range w.Switches {
		g, err := a.store.gadget(x.Gadget)
		if err != nil || !slices.Contains(kinds, g.Kind) || g.IsOn && g.OffAt == 0 { // somebody wants it on for longer
			continue
		}
		go func() {
			defer spoke.Caught()
			ctx, cancel := context.WithTimeout(context.Background(), gadgetWait)
			defer cancel()
			a.turn(ctx, g, true, x.Seconds, time.Now())
		}()
	}
}

func (a *app) checkSwitches(list []switching) error {
	for _, x := range list {
		g, err := a.store.gadget(x.Gadget)
		if err != nil {
			return err
		}
		if g.Kind == "lock" {
			return badRequest("Khoá cửa không tự mở được. Chỉ quản trị viên bấm bằng tay.")
		}
		if g.Kind == "curtain" {
			return badRequest("Rèm không bật theo giờ được. Hãy dùng Tự động hoá.")
		}
		if x.Seconds < 5 || x.Seconds > maxLight || g.Kind == "siren" && x.Seconds > maxSiren {
			return badRequest("Đèn bật được từ 5 giây đến 12 giờ, còi nhiều nhất 5 phút.")
		}
	}
	return nil
}

func (a *app) listGadgets(w http.ResponseWriter, r *request) error {
	list, err := a.store.gadgets()
	if err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(g gadget) bool { return !r.scope.seesGadget(g) })
	a.readLevels(r.Context(), list)
	for i := range list {
		list[i].Problem = said(w, list[i].Problem)
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

// readLevels asks each gateway what its lights and curtains can be set to and how they are now. One that does not answer
// in a moment leaves them as plain switches.
func (a *app) readLevels(ctx context.Context, list []gadget) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	homes := map[int64][]*gadget{}
	for i := range list {
		if g := &list[i]; g.Device != "" && (g.Kind == "light" || g.Kind == "curtain") {
			homes[g.Node] = append(homes[g.Node], g)
		}
	}
	var wg spoke.Group
	for node, gadgets := range homes {
		wg.Go(func() {
			var there spoke.GatewayState
			if a.askGateway(ctx, node, spoke.Call{Do: "things"}, &there) != nil {
				return
			}
			for _, g := range gadgets {
				i := slices.IndexFunc(there.Things, func(t spoke.Thing) bool { return t.ID == g.Device && t.Online })
				if i < 0 {
					continue
				}
				t := &there.Things[i]
				if d := t.Dimmer(g.Option); d != nil && g.Kind == "light" {
					g.Dims, g.Level = true, d.Value
				}
				for _, p := range t.Points {
					if g.Kind == "curtain" && p.ID == g.Option && p.Measures == spoke.Position {
						g.Level, g.Stops = p.Value, p.Stop
						if !p.Set && !(p.Ask && g.Sure) {
							g.Stops, g.Problem = false, errNotCurtain.message
						}
					}
				}
			}
		})
	}
	wg.Wait()
}

// switchable finds commands with an on and an off among a camera's options.
func switchable(cameraID string, options []option) (list []gadget) {
	for _, o := range options {
		if strings.HasPrefix(o.ID, "relay/") {
			list = append(list, gadget{Name: strings.TrimPrefix(o.ID, "relay/"), CameraID: cameraID, Option: o.ID, On: "active", Off: "inactive"})
		}
		if o.ID != "ptz/aux" && o.ID != "device/aux" {
			continue
		}
		for _, c := range o.Choices {
			name, on := strings.CutSuffix(c.Value, "|On")
			if off := name + "|Off"; on && slices.ContainsFunc(o.Choices, func(c choice) bool { return c.Value == off }) {
				list = append(list, gadget{Name: strings.TrimPrefix(name, "tt:"), CameraID: cameraID, Option: o.ID, On: c.Value, Off: off})
			}
		}
	}
	return list
}

// findGadgets offers what the cameras can switch and nobody added yet. A camera that was never asked is asked now.
func (a *app) findGadgets(w http.ResponseWriter, r *request) error {
	known, err := a.store.gadgets()
	if err != nil {
		return err
	}
	cameras, err := a.store.cameras()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), gadgetWait)
	defer cancel()
	found, silent := []gadget{}, []string{}
	var mu sync.Mutex
	var wg spoke.Group
	slots := make(chan struct{}, 8)
	for _, c := range cameras {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			options, err := a.optionsOf(ctx, c.ID)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				silent = append(silent, c.ID)
			}
			found = append(found, switchable(c.ID, options)...)
		})
	}
	wg.Wait()
	found = slices.DeleteFunc(found, func(g gadget) bool {
		return slices.ContainsFunc(known, func(k gadget) bool { return k.CameraID == g.CameraID && k.Option == g.Option && k.On == g.On })
	})
	slices.SortFunc(found, func(a, b gadget) int { return strings.Compare(a.CameraID+a.Option+a.On, b.CameraID+b.Option+b.On) })
	writeJSON(w, http.StatusOK, map[string]any{"found": found, "silent": silent})
	return nil
}

// optionsOf returns what a camera can do, asking it only if nobody has.
func (a *app) optionsOf(ctx context.Context, id string) ([]option, error) {
	list, _, err := a.store.options(id)
	if err != nil || list != nil {
		return list, err
	}
	conn, err := a.conn(ctx, id)
	if err != nil {
		return nil, err
	}
	if list, err = conn.options(ctx); err != nil {
		return nil, err
	}
	return list, a.store.saveOptions(id, list, time.Now())
}

func (a *app) saveGadget(w http.ResponseWriter, r *request) error {
	var in gadget
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	in.ID, _ = strconv.ParseInt(r.PathValue("id"), 10, 64)
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len([]rune(in.Name)) > 60 {
		return badRequest("Tên cần có từ 1 đến 60 ký tự.")
	}
	if !slices.Contains([]string{"light", "siren", "lock", "curtain"}, in.Kind) || in.Kind == "curtain" && in.ID == 0 && in.Device == "" {
		return badRequest("Hãy chọn đây là đèn, còi hay khoá cửa.")
	}
	if in.Kind == "lock" && (in.Device != "" || in.ID != 0 && a.atGateway(in.ID)) {
		return badRequest("Khoá cửa qua cổng thiết bị chưa dùng được. Hãy chọn đèn hoặc còi.")
	}
	if in.ID != 0 { // which command it is never changes
		if was, err := a.store.gadget(in.ID); err != nil {
			return err
		} else if (was.Kind == "curtain") != (in.Kind == "curtain") {
			return badRequest("Rèm chỉ là rèm. Muốn đổi loại thì gỡ rồi thêm lại.")
		}
		tx, err := a.store.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var id int64
		err = tx.QueryRow(`UPDATE gadgets SET name = $1, kind = $2 WHERE id = $3 RETURNING id`, in.Name, in.Kind, in.ID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err == nil && in.Kind == "lock" { // no watch may open it
			_, err = tx.Exec(`DELETE FROM watch_gadgets WHERE gadget_id = $1`, id)
		} else if err == nil && in.Kind == "siren" {
			_, err = tx.Exec(`UPDATE watch_gadgets SET seconds = LEAST(seconds, $1) WHERE gadget_id = $2`, maxSiren, id)
		}
		if err == nil {
			err = tx.Commit()
		}
		if err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	if in.Device != "" {
		if err := a.addDeviceGadget(r.Context(), in); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	if _, err := a.store.camera(in.CameraID); err != nil {
		return err
	}
	options, err := a.optionsOf(r.Context(), in.CameraID)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(switchable(in.CameraID, options), func(g gadget) bool { return g.Option == in.Option && g.On == in.On && g.Off == in.Off }) {
		return errUnsupported
	}
	if _, err := a.store.db.Exec(`INSERT INTO gadgets (name, kind, camera_id, option_id, on_value, off_value) VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`,
		in.Name, in.Kind, in.CameraID, in.Option, in.On, in.Off); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// removeGadget switches it off first: afterwards nothing would.
func (a *app) removeGadget(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	g, err := a.store.gadget(id)
	if err != nil {
		return err
	}
	if g.IsOn {
		if err := a.turn(r.Context(), g, false, 0, time.Now()); err != nil {
			return err
		}
	}
	if _, err := a.store.db.Exec(`DELETE FROM gadgets WHERE id = $1`, id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// pressGadget is a person's own tap.
func (a *app) pressGadget(w http.ResponseWriter, r *request) error {
	var in struct {
		On      bool
		Seconds int64    // 0: until switched off
		Level   *float64 // brightness of a light, or how far a curtain is open
		Stop    bool     // a curtain on its way
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	g, err := a.store.gadget(id)
	if err == nil && !r.scope.seesGadget(g) {
		err = errNotFound
	}
	if err != nil {
		return err
	}
	if g.Kind == "lock" && !r.user.Role.allows(admin) {
		return apiError{http.StatusForbidden, "forbidden", "Vai trò của bạn không được làm việc này."}
	}
	if in.Seconds < 0 || in.Seconds > maxLight {
		return badRequest("Dữ liệu gửi lên không hợp lệ.")
	}
	if in.Level != nil && (*in.Level < 0 || *in.Level > 100) || in.Stop && g.Kind != "curtain" {
		return badRequest("Dữ liệu gửi lên không hợp lệ.")
	}
	if g.Kind == "curtain" { // on opens and off closes, for those that only know switching
		g.set, g.stop = in.Level, in.Stop
		if g.set == nil {
			level := 0.0
			if in.On {
				level = 100
			}
			g.set = &level
		}
		in.On, in.Seconds = true, 0
	} else if in.Level != nil {
		if !in.On || g.Kind != "light" || g.Device == "" || *in.Level < 1 {
			return badRequest("Dữ liệu gửi lên không hợp lệ.")
		}
		g.set = in.Level
	}
	if in.On && g.Kind != "light" && g.Kind != "curtain" { // nobody forgets a siren, and no door stays open
		most := int64(maxSiren)
		if g.Kind == "lock" {
			most = 10
		}
		if in.Seconds == 0 || in.Seconds > most {
			in.Seconds = min(most, 60)
		}
	}
	if err := a.turn(r.Context(), g, in.On, in.Seconds, time.Now()); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
