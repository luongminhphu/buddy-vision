package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// Regulars who agreed to it are recognised by their face, at the cameras a flow of the counter names. bv-face (face/, in
// Rust) turns a face into numbers on this machine. Only the numbers of those who agreed are kept, sealed and without the
// picture. Everybody else is forgotten as soon as they were compared. The household's own faces are kept the same way, apart
// from the customers', and a child's only when a parent agreed: people.go looks for those.

const (
	faceReader = "bv-face"
	faceModels = "/usr/local/share/buddy-face"

	// Measured on 300 pairs of public pictures made as small and rough as a camera's: strangers reached 0.36, and the
	// same person fell below 0.45 in one of a hundred down to 70 pixels, in one of seven at 50.
	sameFace     = 0.45
	clearerFace  = 0.08 // than anybody else's
	siblingFace  = 0.15 // than somebody it could be too, such as a sister; a guess, not measured
	leastFace    = 60   // pixels across
	enrolFace    = 100
	mostTurned   = 0.6 // see bv-face
	facesKept    = 5   // for one person
	facesAgree   = 2   // pictures that must say the same
	faceEvery    = 1500 * time.Millisecond
	regularsRest = 30 * time.Minute
)

var faceRuns = make(chan struct{}, 2) // each takes a processor and some 200 MB
var readerStuck = time.Minute         // longer over one picture than any machine takes

type face struct {
	X, Y, Width, Height, Turned float64
	Numbers                     []float64
}

// likeness is 1 for the same picture and about 0 for strangers.
func likeness(a, b []float64) (sum float64) {
	if len(a) != len(b) {
		return 0
	}
	for i := range a {
		sum += a[i] * b[i]
	}
	return sum
}

// startReader starts bv-face. send may be called until stop.
func startReader(ctx context.Context, args ...string) (send func(head, jpeg []byte, into any) error, stop func(), err error) {
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	in, err := cmd.StdinPipe()
	cmd.Stderr = os.Stderr // why the processor works in the place of an AI chip, for one
	out, err2 := cmd.StdoutPipe()
	if err = errors.Join(err, err2); err == nil {
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		return nil, nil, err
	}
	lines := bufio.NewReader(out)
	return func(head, jpeg []byte, into any) error {
			// One that stands still is ended, which ends the write or the read. The next picture starts another.
			stuck := time.AfterFunc(readerStuck, cancel)
			defer stuck.Stop()
			if _, err := in.Write(append(binary.BigEndian.AppendUint32(slices.Clone(head), uint32(len(jpeg))), jpeg...)); err != nil {
				return err
			}
			line, err := lines.ReadBytes('\n')
			if err != nil {
				return fmt.Errorf("%s: %w", faceReader, err)
			}
			return json.Unmarshal(line, into)
		}, func() {
			cancel()
			cmd.Wait()
		}, nil
}

// openFaces starts bv-face for faces only. look may be called until stop.
func openFaces(ctx context.Context) (look func(jpeg []byte) ([]face, error), stop func(), err error) {
	if _, err := exec.LookPath(faceReader); err != nil {
		return nil, nil, apiError{http.StatusServiceUnavailable, "no_faces", "Bản máy chủ này chưa có phần nhận diện khuôn mặt. Hãy bấm Cập nhật trong Cài đặt rồi thử lại."}
	}
	select {
	case faceRuns <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	send, end, err := startReader(ctx, faceReader, faceModels)
	if err != nil {
		<-faceRuns
		return nil, nil, err
	}
	return func(jpeg []byte) (list []face, err error) { return list, send(nil, jpeg, &list) }, func() { end(); <-faceRuns }, nil
}

/* ---------- what is kept ---------- */

// faceOwner is whose faces a table keeps.
type faceOwner struct{ faces, owners, column string }

var (
	regulars  = faceOwner{"customer_faces", "customers", "customer_id"}
	household = faceOwner{"subject_faces", "subjects", "subject_id"}
)

type named struct {
	ID         int64
	Name, Note string
}

type knownFace struct {
	named
	numbers []float64
	source  string // taken, confirmed or learned, see learn.go
}

func (s *store) knownFaces(of faceOwner) ([]knownFace, error) {
	rows, err := s.db.Query(`SELECT c.id, c.name, c.note, f.numbers_enc, f.source FROM ` + of.faces + ` f JOIN ` + of.owners + ` c ON c.id = f.` + of.column + ` WHERE c.face_agreed_at > 0 ORDER BY f.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []knownFace
	for rows.Next() {
		var k knownFace
		var sealed []byte
		if err := rows.Scan(&k.ID, &k.Name, &k.Note, &sealed, &k.source); err != nil {
			return nil, err
		}
		plain, err := s.open(sealed)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(plain, &k.numbers); err != nil {
			return nil, err
		}
		list = append(list, k)
	}
	return list, rows.Err()
}

// likeliest finds who a face is most like, though it may be somebody who looks alike; 0 when it is like nobody.
func likeliest(f face, known []knownFace) (id int64, match float64) {
	match = sameFace
	for _, k := range known {
		if how := likeness(f.Numbers, k.numbers); how >= match {
			match, id = how, k.ID
		}
	}
	return id, match
}

// whose finds the one person this can only be; nil when nobody is, or two are alike.
func whose(f face, known []knownFace) *named {
	best := map[int64]float64{}
	for _, k := range known {
		best[k.ID] = max(best[k.ID], likeness(f.Numbers, k.numbers))
	}
	var found *named
	for i, k := range known {
		if best[k.ID] >= sameFace && (found == nil || best[k.ID] > best[found.ID]) {
			found = &known[i].named
		}
	}
	if found != nil {
		for id, how := range best {
			if id != found.ID && (how > best[found.ID]-clearerFace || how >= sameFace && how > best[found.ID]-siblingFace) {
				return nil
			}
		}
	}
	return found
}

/* ---------- agreeing ---------- */

// badFace refuses a picture. The code goes into the log; the message may not, as others hold a name.
func badFace(code, message string) error { return apiError{http.StatusBadRequest, code, message} }

// goodFace finds the one face of a picture taken to be remembered.
func goodFace(seen []face) (face, error) {
	switch {
	case len(seen) == 0:
		return face{}, badFace("face_none", "Chưa thấy khuôn mặt nào trong ảnh. Hãy chụp lại ở chỗ sáng, nhìn thẳng vào máy.")
	case len(seen) > 1 && seen[1].Width > seen[0].Width/2:
		return face{}, badFace("face_several", "Trong ảnh có nhiều người. Hãy chụp riêng một người.")
	case seen[0].Width < enrolFace:
		return face{}, badFace("face_small", "Khuôn mặt trong ảnh còn nhỏ. Hãy đứng gần máy hơn rồi chụp lại.")
	case seen[0].Turned > mostTurned:
		return face{}, badFace("face_turned", "Khuôn mặt đang quay sang bên. Hãy nhìn thẳng vào máy rồi chụp lại.")
	}
	return seen[0], nil
}

// addFace keeps one more face of somebody who agreed, and returns how many were taken like this. other says that a person
// looked at it: this is not whom it looks like.
func (s *store) addFace(of faceOwner, id int64, f face, by string, other bool) (int, error) {
	known, err := s.knownFaces(of)
	if err != nil {
		return 0, err
	}
	mine, own, before := 0, 0.0, false
	alike, name := sameFace, ""
	for _, k := range known {
		if how := likeness(f.Numbers, k.numbers); k.ID == id {
			own, before = max(own, how), true
			if k.source == taken {
				mine++
			}
		} else if how >= alike {
			alike, name = how, k.Name
		}
	}
	if name != "" && alike >= own && !other {
		return 0, apiError{http.StatusConflict, "looks_like", fmt.Sprintf("Khuôn mặt này giống %s, người đã đăng ký. Anh chị em ruột có thể giống nhau.", name)}
	}
	if before && own < sameFace {
		return 0, badFace("face_differs", "Khuôn mặt này không giống ảnh đã đăng ký của người này. Hãy chụp lại, hoặc xoá khuôn mặt cũ rồi đăng ký lại.")
	}
	raw, err := json.Marshal(f.Numbers)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	res, err := tx.Exec(`UPDATE `+of.owners+` SET face_agreed_at = CASE face_agreed_at WHEN 0 THEN $1 ELSE face_agreed_at END, face_agreed_with = CASE face_agreed_at WHEN 0 THEN $2 ELSE face_agreed_with END WHERE id = $3`, now, by, id)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 { // deleted meanwhile
		return 0, errNotFound
	}
	if _, err := tx.Exec(`INSERT INTO `+of.faces+` (`+of.column+`, numbers_enc, at) VALUES ($1, $2, $3)`, id, s.seal(raw), now); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM `+of.faces+` WHERE `+of.column+` = $1 AND source = 'taken' AND id NOT IN (SELECT id FROM `+of.faces+` WHERE `+of.column+` = $1 AND source = 'taken' ORDER BY id DESC LIMIT $2)`, id, facesKept); err != nil {
		return 0, err
	}
	return min(mine+1, facesKept), tx.Commit()
}

// removeFaces also takes back what was agreed to.
func (s *store) removeFaces(of faceOwner, id int64) error {
	_, err := s.db.Exec(`WITH gone AS (DELETE FROM `+of.faces+` WHERE `+of.column+` = $1) UPDATE `+of.owners+` SET face_agreed_at = 0, face_agreed_with = '' WHERE id = $1`, id)
	return err
}

func (a *app) addFace(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var agreed int64
	err := a.store.db.QueryRow(`SELECT face_agreed_at FROM customers WHERE id = $1`, id).Scan(&agreed)
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	if agreed == 0 && r.URL.Query().Get("agreed") != "1" {
		return badRequest("Khách cần đồng ý riêng cho việc nhận diện khuôn mặt. Hãy hỏi khách rồi đánh dấu vào ô đồng ý.")
	}
	f, err := a.sentFace(r)
	if err != nil {
		return err
	}
	n, err := a.store.addFace(regulars, id, f, r.user.Name, r.URL.Query().Get("other") == "1")
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]int{"faces": n})
	return nil
}

// sentFace reads the face in the picture that came with a request.
func (a *app) sentFace(r *request) (face, error) {
	picture, err := io.ReadAll(r.Body)
	if err != nil {
		return face{}, badRequest("Ảnh quá lớn. Hãy chụp lại.")
	}
	look, stop, err := a.openFaces(r.Context())
	if err != nil {
		return face{}, err
	}
	defer stop()
	seen, err := look(picture)
	if err != nil {
		return face{}, err
	}
	return goodFace(seen)
}

func (a *app) removeFaces(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := a.store.removeFaces(regulars, id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

/* ---------- recognising ---------- */

// seekRegulars looks at who came, for as long as somebody faces the camera.
func (a *app) seekRegulars(ctx context.Context, cameraID, kind string) {
	defer spoke.Caught()
	if kind != "motion" && !slices.Contains(peopleKinds, kind) || !a.greets(cameraID) {
		return
	}
	if _, busy := a.facing.LoadOrStore(cameraID, true); busy {
		return
	}
	defer a.facing.Delete(cameraID)
	known, err := a.store.knownFaces(regulars)
	if err != nil {
		slog.Error("faces", "err", err)
		return
	}
	if len(known) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	look, stop, err := a.openFaces(ctx)
	if err != nil {
		slog.Error("faces", "err", err)
		return
	}
	defer stop()
	votes := map[int64]int{}
	for quiet := 0; quiet < 4; quiet++ {
		conn, err := a.conn(ctx, cameraID)
		var picture []byte
		if err == nil {
			picture, _, err = conn.snapshot(ctx) // refuses a covered camera
		}
		var seen []face
		if err == nil {
			seen, err = look(picture)
		}
		if err != nil {
			slog.Info("no picture to look for regulars", "camera", cameraID, "err", err)
			return
		}
		now := map[int64]named{}
		for _, f := range seen {
			if f.Width < leastFace || f.Turned > mostTurned {
				continue
			}
			if c := whose(f, known); c == nil {
				quiet = -1 // someone is there, perhaps not seen well yet
			} else if now[c.ID] = *c; votes[c.ID] < facesAgree {
				quiet = -1
			}
		}
		for id, c := range now {
			if votes[id]++; votes[id] == facesAgree {
				a.greet(c, cameraID)
			}
		}
		if !sleep(ctx, faceEvery) {
			return
		}
	}
}

// greets tells whether a flow of the counter looks for faces at a camera.
func (a *app) greets(cameraID string) (yes bool) {
	err := a.store.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM automations WHERE enabled AND body->'when'->>'kind' = 'checkin' AND body->'when'->'cameras' ? $1)`, cameraID).Scan(&yes)
	if err != nil {
		slog.Error("faces", "err", err)
	}
	return yes
}

func (a *app) greet(c named, cameraID string) {
	var lately bool // also when staff tapped the name
	now := time.Now()
	if err := a.store.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM automation_runs WHERE customer_id = $1 AND NOT test AND at > $2)`, c.ID, now.Add(-regularsRest).Unix()).Scan(&lately); err != nil || lately {
		if err != nil {
			slog.Error("faces", "err", err)
		}
		return
	}
	a.automate(occurrence{kind: "checkin", cameraID: cameraID, customerID: c.ID, name: c.Name, note: c.Note, guess: true, at: now})
}
