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
	"os/exec"
	"slices"
	"strconv"
	"time"
)

// Regulars who agreed to it are recognised by their face, at the cameras a flow of the counter names. bv-face (face/, in
// Rust) turns a face into numbers on this machine. Only the numbers of those who agreed are kept, sealed and without the
// picture. Everybody else is forgotten as soon as they were compared. Children, the family and events have no part in this.

const (
	faceReader = "bv-face"
	faceModels = "/usr/local/share/buddy-face"

	// Measured on 300 pairs of public pictures made as small and rough as a camera's: strangers reached 0.36, and the
	// same person fell below 0.45 in one of a hundred down to 70 pixels, in one of seven at 50.
	sameFace     = 0.45
	clearerFace  = 0.08 // than anybody else's
	leastFace    = 60   // pixels across
	enrolFace    = 100
	mostTurned   = 0.6 // see bv-face
	facesKept    = 5   // for one person
	facesAgree   = 2   // pictures that must say the same
	faceEvery    = 1500 * time.Millisecond
	regularsRest = 30 * time.Minute
)

var faceRuns = make(chan struct{}, 2) // each takes a processor and some 200 MB

type face struct {
	Width, Height, Turned float64
	Numbers               []float64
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

// openFaces starts bv-face. look may be called until stop.
func openFaces(ctx context.Context) (look func(jpeg []byte) ([]face, error), stop func(), err error) {
	if _, err := exec.LookPath(faceReader); err != nil {
		return nil, nil, apiError{http.StatusServiceUnavailable, "no_faces", "Bản máy chủ này chưa có phần nhận diện khuôn mặt. Hãy bấm Cập nhật trong Cài đặt rồi thử lại."}
	}
	select {
	case faceRuns <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, faceReader, faceModels)
	in, err := cmd.StdinPipe()
	out, err2 := cmd.StdoutPipe()
	if err = errors.Join(err, err2); err == nil {
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		<-faceRuns
		return nil, nil, err
	}
	lines := bufio.NewReader(out)
	return func(jpeg []byte) (list []face, err error) {
			if err = binary.Write(in, binary.BigEndian, uint32(len(jpeg))); err == nil {
				_, err = in.Write(jpeg)
			}
			if err != nil {
				return nil, err
			}
			line, err := lines.ReadBytes('\n')
			if err != nil {
				return nil, fmt.Errorf("%s: %w", faceReader, err)
			}
			return list, json.Unmarshal(line, &list)
		}, func() {
			cancel()
			cmd.Wait()
			<-faceRuns
		}, nil
}

/* ---------- what is kept ---------- */

type knownFace struct {
	customer customer
	numbers  []float64
}

func (s *store) knownFaces() ([]knownFace, error) {
	rows, err := s.db.Query(`SELECT c.id, c.name, c.note, f.numbers_enc FROM customer_faces f JOIN customers c ON c.id = f.customer_id WHERE c.face_agreed_at > 0 ORDER BY f.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []knownFace
	for rows.Next() {
		var k knownFace
		var sealed []byte
		if err := rows.Scan(&k.customer.ID, &k.customer.Name, &k.customer.Note, &sealed); err != nil {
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

// whose finds the one regular this can only be; nil when nobody is, or two are alike.
func whose(f face, known []knownFace) *customer {
	best := map[int64]float64{}
	for _, k := range known {
		best[k.customer.ID] = max(best[k.customer.ID], likeness(f.Numbers, k.numbers))
	}
	var found *customer
	for i, k := range known {
		if best[k.customer.ID] >= sameFace && (found == nil || best[k.customer.ID] > best[found.ID]) {
			found = &known[i].customer
		}
	}
	if found != nil {
		for id, how := range best {
			if id != found.ID && how > best[found.ID]-clearerFace {
				return nil
			}
		}
	}
	return found
}

/* ---------- agreeing ---------- */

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
	picture, err := io.ReadAll(r.Body)
	if err != nil {
		return badRequest("Ảnh quá lớn. Hãy chụp lại.")
	}
	look, stop, err := a.openFaces(r.Context())
	if err != nil {
		return err
	}
	defer stop()
	seen, err := look(picture)
	if err != nil {
		return err
	}
	switch {
	case len(seen) == 0:
		return badRequest("Chưa thấy khuôn mặt nào trong ảnh. Hãy chụp lại ở chỗ sáng, nhìn thẳng vào máy.")
	case len(seen) > 1 && seen[1].Width > seen[0].Width/2:
		return badRequest("Trong ảnh có nhiều người. Hãy chụp riêng một mình khách.")
	case seen[0].Width < enrolFace:
		return badRequest("Khuôn mặt trong ảnh còn nhỏ. Hãy đứng gần máy hơn rồi chụp lại.")
	case seen[0].Turned > mostTurned:
		return badRequest("Khuôn mặt đang quay sang bên. Hãy nhìn thẳng vào máy rồi chụp lại.")
	}
	known, err := a.store.knownFaces()
	if err != nil {
		return err
	}
	mine, own := 0, 0.0
	for _, k := range known {
		if how := likeness(seen[0].Numbers, k.numbers); k.customer.ID == id {
			mine, own = mine+1, max(own, how)
		} else if how >= sameFace {
			return badRequest(fmt.Sprintf("Khuôn mặt này giống khách đã đăng ký tên %s. Hãy kiểm tra lại trước khi thêm.", k.customer.Name))
		}
	}
	if mine > 0 && own < sameFace {
		return badRequest("Khuôn mặt này không giống ảnh đã đăng ký của khách. Hãy chụp lại, hoặc xoá khuôn mặt cũ rồi đăng ký lại.")
	}
	raw, err := json.Marshal(seen[0].Numbers)
	if err != nil {
		return err
	}
	tx, err := a.store.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE customers SET face_agreed_at = CASE face_agreed_at WHEN 0 THEN $1 ELSE face_agreed_at END, face_agreed_with = CASE face_agreed_at WHEN 0 THEN $2 ELSE face_agreed_with END WHERE id = $3`, time.Now().Unix(), r.user.Name, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 { // deleted meanwhile
		return errNotFound
	}
	if _, err := tx.Exec(`INSERT INTO customer_faces (customer_id, numbers_enc, at) VALUES ($1, $2, $3)`, id, a.store.seal(raw), time.Now().Unix()); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM customer_faces WHERE customer_id = $1 AND id NOT IN (SELECT id FROM customer_faces WHERE customer_id = $1 ORDER BY id DESC LIMIT $2)`, id, facesKept); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]int{"faces": min(mine+1, facesKept)})
	return nil
}

// removeFaces also takes back what the customer agreed to.
func (a *app) removeFaces(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if _, err := a.store.db.Exec(`WITH gone AS (DELETE FROM customer_faces WHERE customer_id = $1) UPDATE customers SET face_agreed_at = 0, face_agreed_with = '' WHERE id = $1`, id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

/* ---------- recognising ---------- */

// seekRegulars looks at who came, for as long as somebody faces the camera.
func (a *app) seekRegulars(ctx context.Context, cameraID, kind string) {
	if kind != "motion" && !slices.Contains(peopleKinds, kind) || !a.greets(cameraID) {
		return
	}
	if _, busy := a.facing.LoadOrStore(cameraID, true); busy {
		return
	}
	defer a.facing.Delete(cameraID)
	known, err := a.store.knownFaces()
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
		now := map[int64]customer{}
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

func (a *app) greet(c customer, cameraID string) {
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
