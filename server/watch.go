package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// watch is something the house keeps an eye on. Doors, shutters and lights are looked at every
// few minutes and reported once they stay open or on too long. A delivery is looked for only when
// the camera sees movement. "person" needs no AI: the camera itself says someone is there.
// "route" follows someone from one camera to another. "laundry" warns when rain starts on washing left outside.
type watch struct {
	ID           int64       `json:"id"`
	Kind         string      `json:"kind"` // door | shutter | light | delivery | person | route | laundry
	Name         string      `json:"name"` // "Cổng", "Đèn sân"
	CameraID     string      `json:"cameraId"`
	FromCameraID string      `json:"fromCameraId"` // route: where the person was seen first; laundry: the camera that sees the rain, if another
	Minutes      int         `json:"minutes"`      // how long it may stay open or on; route: the longest walk between the cameras
	From         string      `json:"from"`         // "22:00"; empty From and To means all day
	To           string      `json:"to"`
	Enabled      bool        `json:"enabled"`
	Switches     []switching `json:"switches"` // lights and sirens to turn on as well; left out in a change: as before

	openSince, checkedAt int64
}

// alert goes to the whole household. The first person to take it is shown to everyone else.
type alert struct {
	ID           int64  `json:"id"`
	WatchID      int64  `json:"-"`
	Text         string `json:"text"`
	Kind         string `json:"kind"`
	CameraID     string `json:"cameraId"`
	CameraName   string `json:"cameraName"`
	FromCameraID string `json:"fromCameraId"` // route and laundry
	At           int64  `json:"at"`
	TakenBy      string `json:"takenBy"`
	Mine         bool   `json:"mine"`    // taken by whoever asked
	EndedAt      int64  `json:"endedAt"` // closed, switched off or no longer news

	takenByID int64
}

const (
	lookEvery     = 5 * time.Minute // each look costs one AI question
	deliveryEvery = 3 * time.Minute
	alertFor      = 30 * time.Minute // how long a delivery or a person stays news
)

var clockTime = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

func (w watch) looks() bool { return w.Kind == "door" || w.Kind == "shutter" || w.Kind == "light" }

// active reports whether now is inside the hours this watch keeps, which may cross midnight.
func (w watch) active(now time.Time) bool {
	if !w.Enabled {
		return false
	}
	if w.From == "" || w.From == w.To {
		return true
	}
	t := now.Format("15:04")
	if w.From < w.To {
		return t >= w.From && t < w.To
	}
	return t >= w.From || t < w.To
}

func (w watch) question() string {
	name := strconv.Quote(w.Name)
	switch w.Kind {
	case "light":
		return "The household calls a light " + name + ". Is it switched on right now? Daylight does not count."
	case "delivery":
		return "Does someone here look like they are delivering a parcel or food, for example carrying a package, wearing a courier's clothes or helmet with a delivery box, or standing by a loaded delivery bike? An ordinary visitor or passer-by is a no."
	}
	return "The household calls a door, gate or roller shutter " + name + ". Is it open right now, even partly?"
}

func (w watch) overdue(open time.Duration) string {
	minutes, state := max(int(open.Minutes()), w.Minutes), "%s đang mở"
	if w.Kind == "light" {
		state = "%s đang bật"
	}
	if minutes < 1 {
		return fmt.Sprintf(state, w.Name)
	}
	return fmt.Sprintf(state+" hơn %d phút", w.Name, minutes)
}

func (a *app) watchHouse(ctx context.Context) {
	for sleep(ctx, 20*time.Second) {
		list, err := a.store.watches()
		if err != nil {
			slog.Error("house watch", "err", err)
			continue
		}
		if err := a.store.endOldAlerts(time.Now().Add(-alertFor)); err != nil {
			slog.Error("old alerts not ended", "err", err)
		}
		for _, w := range list {
			if w.looks() {
				a.look(ctx, w, time.Now())
			}
			if w.Kind == "laundry" {
				a.lookForRain(ctx, w, time.Now())
			}
		}
	}
}

func (a *app) look(ctx context.Context, w watch, now time.Time) {
	if !w.active(now) {
		if w.openSince != 0 {
			a.settle(w, 0, now)
		}
		return
	}
	if now.Unix() < w.checkedAt+int64(lookEvery.Seconds()) || !a.mayLook() {
		return
	}
	if ok, err := a.store.claimLook(w.ID, now, lookEvery); !ok || err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	got, err := a.answer(ctx, w.question(), w.CameraID, scope{all: true})
	if err != nil {
		slog.Info("house watch could not look", "watch", w.ID, "err", err)
		return
	}
	a.judge(w, got.State, now)
}

// judge acts on what the AI saw. "unknown" changes nothing: a dark picture is not a closed door.
func (a *app) judge(w watch, state string, now time.Time) {
	switch state {
	case "no":
		a.settle(w, 0, now)
	case "yes":
		if w.openSince == 0 {
			w.openSince = now.Unix()
		}
		a.settle(w, w.openSince, now)
		if open := now.Sub(time.Unix(w.openSince, 0)); open >= time.Duration(w.Minutes)*time.Minute {
			a.raise(w, w.overdue(open), now)
		}
	}
}

func (a *app) settle(w watch, openSince int64, now time.Time) {
	if err := a.store.setOpenSince(w.ID, openSince, now); err != nil {
		slog.Error("house watch not saved", "watch", w.ID, "err", err)
	}
}

// raise tells the household, unless this watch already has an alert that still stands.
func (a *app) raise(w watch, text string, now time.Time) {
	id, err := a.store.addAlert(w, text, now)
	if err != nil {
		slog.Error("alert not saved", "watch", w.ID, "err", err)
		return
	}
	// Someone who comes back within the same alert still gets light. A door that stays open rings once.
	if id != 0 || w.Kind == "person" || w.Kind == "delivery" || w.Kind == "route" {
		go a.react(w, "light", "siren")
	}
	if id != 0 {
		a.tell(0, func(s scope) message {
			m := about(text, "Mở Buddy Vision để xem camera.", w.CameraID, w.FromCameraID)(s)
			if w.Kind == "route" && m.title != "" {
				m.from = w.FromCameraID
			}
			m.alert = id
			return m
		})
	}
}

// onEvent runs the watches that wait for a camera to see something.
// onlyMe: nobody but an admin who marked themselves, so nobody is told and only lights go on.
func (a *app) onEvent(ctx context.Context, cameraID, kind string, now time.Time, onlyMe bool) {
	list, err := a.store.watches()
	if err != nil {
		slog.Error("house watch", "err", err)
		return
	}
	for _, w := range list {
		if w.CameraID != cameraID || !w.active(now) {
			continue
		}
		if onlyMe {
			if w.Kind == "person" && slices.Contains(peopleKinds, kind) {
				a.react(w, "light")
			}
			continue
		}
		if w.Kind == "route" {
			a.follow(ctx, w, kind, now)
		}
		if w.Kind == "person" && slices.Contains(peopleKinds, kind) {
			a.raise(w, "Có người ở "+w.Name, now)
		}
		if w.Kind == "delivery" && (kind == "person" || kind == "vehicle" || kind == "motion") && a.mayLook() {
			if ok, err := a.store.claimLook(w.ID, now, deliveryEvery); !ok || err != nil {
				continue
			}
			ctx, cancel := context.WithTimeout(ctx, askTimeout)
			got, err := a.answer(ctx, w.question(), cameraID, scope{all: true})
			cancel()
			if err != nil {
				slog.Info("house watch could not look", "watch", w.ID, "err", err)
			} else if got.State == "yes" {
				a.raise(w, "Có thể là người giao hàng ở "+w.Name, now)
			}
		}
	}
}

// peopleKinds are the detections that mean a person, without asking anyone.
var peopleKinds = []string{"person", "face", "intrusion", "line"}

const sameQuestion = "The first picture is from one camera, the second from another camera in the same home a little later. Could the person in both be the same one, going by clothes, build and what they carry? Do not judge by the face. Answer yes if clothes and build match, no if they clearly differ or if either picture shows nobody, unknown if you cannot tell."

// follow raises an alert when someone was at the first camera shortly before the second one saw somebody.
// With AI the two pictures are compared by clothes, so that two different people do not count as one walk.
func (a *app) follow(ctx context.Context, w watch, kind string, now time.Time) {
	ai := a.mayLook()
	counts := func(kind string) bool {
		return slices.Contains(peopleKinds, kind) || ai && kind == "motion" // the AI sees whether it was a person
	}
	if !counts(kind) {
		return
	}
	list, err := a.store.events(eventFilter{before: math.MaxInt64, until: now.Unix() + 1, camera: w.FromCameraID, scope: scope{all: true}})
	if err != nil {
		slog.Error("route watch", "err", err)
		return
	}
	i := slices.IndexFunc(list, func(e event) bool { return counts(e.Kind) }) // the newest
	if i < 0 || now.Unix()-list[i].At > int64(w.Minutes)*60 {
		return
	}
	first, sure, same := list[i], kind != "motion" && list[i].Kind != "motion", "unknown"
	if ai && first.Picture {
		if ok, err := a.store.claimLook(w.ID, now, time.Minute); !ok || err != nil {
			return
		}
		if same, err = a.samePerson(ctx, first, w); err != nil {
			slog.Info("route watch could not compare", "watch", w.ID, "err", err)
			same = "unknown"
		}
	}
	if same == "no" || same != "yes" && !sure {
		return
	}
	second, err := a.store.camera(w.CameraID)
	if err != nil {
		return
	}
	text := fmt.Sprintf("Có người đi từ %s tới %s", first.CameraName, second.Name)
	if same == "yes" {
		text = fmt.Sprintf("Có vẻ cùng một người đi từ %s tới %s", first.CameraName, second.Name)
	}
	after := ", ngay sau đó"
	if m := (now.Unix() - first.At + 30) / 60; m > 0 {
		after = fmt.Sprintf(", sau khoảng %d phút", m)
	}
	a.raise(w, text+after, now)
}

func (a *app) samePerson(ctx context.Context, first event, w watch) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	before, _, err := a.store.eventPicture(first.ID)
	if err != nil {
		return "", err
	}
	s := a.shot(w.CameraID, true)
	<-s.done // bounded by its own timeout
	if s.err != nil {
		return "", s.err
	}
	got, err := a.asker.Load().ask(ctx, askSystem, sameQuestion, time.Now(), []picture{{"first", before}, {"second", s.data}})
	return got.State, err
}

func (a *app) listWatches(w http.ResponseWriter, r *request) error {
	list, err := a.store.watches()
	if err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(w watch) bool {
		return !r.scope.sees(w.CameraID) || w.FromCameraID != "" && !r.scope.sees(w.FromCameraID)
	})
	gadgets, err := a.store.gadgets()
	if err != nil {
		return err
	}
	for i := range list { // one beside a camera that this person may not see stays unmentioned
		list[i].Switches = slices.DeleteFunc(list[i].Switches, func(s switching) bool {
			return !slices.ContainsFunc(gadgets, func(g gadget) bool { return g.ID == s.Gadget && r.scope.sees(g.CameraID) })
		})
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

func (a *app) saveWatch(w http.ResponseWriter, r *request) error {
	var in watch
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	in.ID, _ = strconv.ParseInt(r.PathValue("id"), 10, 64)
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len([]rune(in.Name)) > 60 {
		return badRequest("Tên cần có từ 1 đến 60 ký tự.")
	}
	if !in.looks() && in.Kind != "delivery" && in.Kind != "person" && in.Kind != "route" && in.Kind != "laundry" {
		return badRequest("Loại nhắc nhở không hợp lệ.")
	}
	if in.Minutes < 0 || in.Minutes > 24*60 {
		return badRequest("Thời gian chờ cần từ 0 đến 1440 phút.")
	}
	if (in.From != "" || in.To != "") && (!clockTime.MatchString(in.From) || !clockTime.MatchString(in.To)) {
		return badRequest("Hãy nhập đủ giờ bắt đầu và giờ kết thúc.")
	}
	if in.Kind == "laundry" {
		if in.FromCameraID == in.CameraID {
			in.FromCameraID = ""
		} else if in.FromCameraID != "" {
			if _, err := a.store.camera(in.FromCameraID); err != nil {
				return err
			}
		}
	} else if in.Kind != "route" {
		in.FromCameraID = ""
	} else if in.Minutes < 1 || in.Minutes > 60 {
		return badRequest("Khoảng thời gian giữa hai camera cần từ 1 đến 60 phút.")
	} else if in.FromCameraID == in.CameraID {
		return badRequest("Hãy chọn hai camera khác nhau.")
	} else if _, err := a.store.camera(in.FromCameraID); err != nil {
		return err
	}
	if in.Kind == "laundry" && in.Enabled {
		for _, id := range []string{in.CameraID, in.FromCameraID} {
			if c, err := a.store.camera(id); err == nil && c.Environment == indoor {
				return badRequest(c.Name + " là camera trong nhà nên không nhắc mưa được. Hãy chọn camera ngoài trời.")
			}
		}
	}
	if in.Enabled && in.asksAI() {
		if err := a.consented(r); err != nil {
			return err
		}
	}
	if _, err := a.store.camera(in.CameraID); err != nil {
		return err
	}
	if err := a.checkSwitches(in.Switches); err != nil {
		return err
	}
	if err := a.store.saveWatch(in); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) removeWatch(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := a.store.deleteWatch(id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) visibleAlerts(r *request) ([]alert, error) {
	list, err := a.store.alerts()
	return slices.DeleteFunc(list, func(x alert) bool {
		return !r.scope.sees(x.CameraID) || x.FromCameraID != "" && !r.scope.sees(x.FromCameraID)
	}), err
}

// alertByPath refuses alerts about cameras this person may not see.
func (a *app) alertByPath(r *request) (int64, error) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	list, err := a.visibleAlerts(r)
	if err == nil && !slices.ContainsFunc(list, func(x alert) bool { return x.ID == id }) {
		err = errNotFound
	}
	return id, err
}

func (a *app) listAlerts(w http.ResponseWriter, r *request) error {
	list, err := a.visibleAlerts(r)
	if err != nil {
		return err
	}
	for i := range list {
		list[i].Mine, list[i].Text = list[i].takenByID == r.user.ID, said(w, list[i].Text)
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

// takeAlert is open to viewers too: it changes nothing about the house, it only tells the others.
func (a *app) takeAlert(w http.ResponseWriter, r *request) error {
	id, err := a.alertByPath(r)
	if err != nil {
		return err
	}
	got, err := a.store.takeAlert(id, r.user.ID)
	if errors.Is(err, errTaken) {
		return apiError{http.StatusConflict, "taken", got.TakenBy + " đã nhận việc này rồi."}
	}
	if err != nil {
		return err
	}
	got.Mine = true
	a.tell(r.user.ID, about(got.TakenBy+" đang lo việc này", got.Text, got.CameraID, got.FromCameraID))
	got.Text = said(w, got.Text)
	writeJSON(w, http.StatusOK, got)
	return nil
}

func (a *app) releaseAlert(w http.ResponseWriter, r *request) error {
	id, err := a.alertByPath(r)
	if err != nil {
		return err
	}
	got, err := a.store.releaseAlert(id, r.user.ID)
	if err != nil {
		return err
	}
	if got.EndedAt == 0 {
		a.tell(r.user.ID, about("Việc này chưa có ai lo", got.Text, got.CameraID, got.FromCameraID))
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) addDevice(w http.ResponseWriter, r *request) error {
	var in struct {
		Token   string
		Sandbox bool
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if !deviceToken.MatchString(in.Token) {
		return badRequest("Dữ liệu gửi lên không hợp lệ.")
	}
	if err := a.store.addDevice(device{token: in.Token, sandbox: in.Sandbox}, r.session); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]bool{"push": a.push != nil && a.push.apple != nil})
	return nil
}
