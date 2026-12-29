package main

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// Who is in the picture. Whatever a camera reports, bv-face looks for people on this machine, so that cameras which only
// know movement tell about people too. The sightings of one person are put together by how they look that day, and somebody
// names them once. How the household looked is remembered for longer, as numbers, and only to suggest a name. A face is only remembered for the household: an adult who agreed, a child whose parent did. A stranger's
// face is compared and forgotten. Every name is a guess until a person confirms it.

const (
	// Measured on a public video of a street with 21 people: of two who were there at the same time none came above 0.63,
	// and the same person stayed above 0.65 in 6 of 10 pictures. One person may thus be shown twice, rarely two as one.
	sameLook = 0.65
	otherOne = 0.25 // a face this unlike the remembered ones is somebody else, whatever they wear

	looksKept   = 40                  // earlier days of one person, for each of them
	looksEach   = 3                   // of one group
	looksLong   = 90 * 24 * time.Hour // nobody dresses the same for longer
	clearerLook = 0.05                // than anybody else's

	personLeast    = 80               // pixels high, below that nobody can be told apart
	cutOff         = .02              // of the picture's height: who starts above that has the head outside, give or take what bv-face is off
	peopleLooks    = 3                // pictures after one event
	childLooks     = 8                // while a flow waits for a child there: it comes in within seconds, and rarely faces the camera at once
	peopleBusy     = 15 * time.Second // no more pictures of an event after that
	peopleQueue    = 8                // events waiting for bv-face; more are left out
	peopleRest     = 2 * time.Minute  // bv-face ends when nothing happened for so long
	peoplePictures = 3 * 24 * time.Hour
	peopleShown    = 40
	smallFace      = 40 // pixels across, enough to suggest a name; measured on 8 people, 32 of 32 right
	enrolFromSeen  = 3  // faces taken from the pictures of a camera
)

var peopleGap = 1500 * time.Millisecond // tests make it shorter

type personSeen struct {
	X, Y, Width, Height, Score float64
	Look                       []float32
}

type sceneSeen struct {
	People []personSeen
	Faces  []face
	Height float64 `json:"-"` // of the picture, 0 when it is not known
}

// partly tells whether only a part of somebody is there, most often the legs: the head is outside the picture, or what
// shows is wider than high. Such a part looks like that of anybody in similar trousers. A face says that the head is there.
func (s sceneSeen) partly(p personSeen) bool {
	if p.Y >= s.Height*cutOff && p.Height >= p.Width {
		return false
	}
	return !slices.ContainsFunc(s.Faces, func(f face) bool { return f.Width >= smallFace && p.holds(f) })
}

// holds tells whether a face is where the head of this person is.
func (p personSeen) holds(f face) bool {
	cx, cy := f.X+f.Width/2, f.Y+f.Height/2
	return cx > p.X && cx < p.X+p.Width && cy > p.Y && cy < p.Y+p.Height/2
}

// cameraLook is what others at the same camera wait for.
type cameraLook struct {
	done   chan struct{}
	last   int64 // when its latest picture was taken
	onlyMe bool
	told   bool // somebody was recognised, or the flows about strangers heard of it
}

// What to look for besides people who are clearly there.
const (
	wantFaces byte = 1
	wantFaint byte = 2 // people it is hardly sure of
)

type sceneReader = func(jpeg []byte, want byte) (sceneSeen, error)

// peopleWatch is what the server remembers between two pictures.
type peopleWatch struct {
	open      func(context.Context) (sceneReader, func(), error) // nil where bv-face is missing
	mu        sync.Mutex                                         // one picture at a time: the machine has other work too
	look      sceneReader
	stop      func()
	ends      *time.Timer
	cameras   sync.Map      // those that are being looked at
	lingering sync.Map      // those looked at again and again, see keepLooking
	waiting   chan struct{} // as many as may wait

	count         sync.Mutex
	took          time.Duration // for one picture, lately
	left          int           // events left out on that day
	day, sceneErr string
}

// prepare finds out whether this server can look for people at all.
func (p *peopleWatch) prepare() {
	p.waiting = make(chan struct{}, peopleQueue)
	if _, err := os.Stat(filepath.Join(faceModels, "person.onnx")); err == nil {
		p.open = openScenes
	}
}

func openScenes(ctx context.Context) (sceneReader, func(), error) {
	// Live video and the counter go first.
	send, stop, err := startReader(ctx, "nice", "-n", "10", faceReader, faceModels, "people")
	if err != nil {
		return nil, nil, err
	}
	return func(jpeg []byte, want byte) (got sceneSeen, err error) {
		return got, send([]byte{want}, jpeg, &got)
	}, stop, nil
}

// see looks at one picture, and leaves bv-face running for the next.
func (p *peopleWatch) see(picture []byte, want byte) (sceneSeen, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.look == nil {
		look, stop, err := p.open(context.Background())
		if err != nil {
			p.note(0, err)
			return sceneSeen{}, err
		}
		p.look, p.stop = look, stop
	} else {
		p.ends.Stop()
	}
	end := func() {
		if p.look != nil {
			p.stop()
			p.look, p.stop = nil, nil
		}
	}
	started := time.Now()
	stuck := time.AfterFunc(time.Minute, p.stop) // ends the read below
	got, err := p.look(picture, want)
	stuck.Stop()
	p.note(time.Since(started), err)
	if err != nil {
		end()
		return got, err
	}
	if size, err := jpeg.DecodeConfig(bytes.NewReader(picture)); err == nil {
		got.Height = float64(size.Height)
	}
	var timer *time.Timer
	timer = time.AfterFunc(peopleRest, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.ends == timer { // else it was used again meanwhile
			end()
		}
	})
	p.ends = timer
	return got, nil
}

func (p *peopleWatch) note(took time.Duration, err error) {
	p.count.Lock()
	defer p.count.Unlock()
	if p.sceneErr = ""; err != nil {
		p.sceneErr = err.Error()
		slog.Error("looking for people", "err", err)
		return
	}
	if p.took == 0 {
		p.took = took
	}
	p.took += (took - p.took) / 8
}

func (p *peopleWatch) leftOut() {
	p.count.Lock()
	defer p.count.Unlock()
	if day := time.Now().Format(time.DateOnly); p.day != day {
		p.day, p.left = day, 0
	}
	p.left++
}

/* ---------- what is kept ---------- */

type peopleSetup struct {
	On  bool     `json:"on"`
	Off []string `json:"off"` // cameras left alone
}

func (s *store) peopleSetup() (x peopleSetup, err error) {
	var off string
	err = s.db.QueryRow(`SELECT COALESCE((SELECT is_on FROM people_setup), TRUE), COALESCE((SELECT string_agg(id, ' ' ORDER BY id) FROM cameras WHERE NOT finds_people), '')`).Scan(&x.On, &off)
	x.Off = orEmpty(strings.Fields(off))
	return x, err
}

func (s *store) putPeopleSetup(x peopleSetup) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO people_setup (id, is_on) VALUES (1, $1) ON CONFLICT (id) DO UPDATE SET is_on = excluded.is_on`, x.On); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE cameras SET finds_people = NOT id = ANY($1)`, orEmpty(x.Off)); err != nil {
		return err
	}
	return tx.Commit()
}

// findsPeople tells whether this server looks for people at a camera.
func (a *app) findsPeople(cameraID string) bool {
	if a.people.open == nil {
		return false
	}
	x, err := a.store.peopleSetup()
	if err != nil {
		slog.Error("people", "err", err)
		return false
	}
	return x.On && !slices.Contains(x.Off, cameraID)
}

// lookSeen is how somebody looked at a sighting of the last hours.
type lookSeen struct {
	group, subject int64
	numbers        []float32
}

// looks is asked for at every picture. How somebody looked never changes once it is kept, so it is read and opened only once;
// who it was may change at any time.
func (s *store) looks(now time.Time) ([]lookSeen, error) {
	s.lookLock.Lock()
	defer s.lookLock.Unlock()
	ids, list, err := s.recentPeople(now)
	if err != nil {
		return nil, err
	}
	kept, missing := make(map[int64][]float32, len(ids)), []int64{}
	for _, id := range ids {
		if numbers, ok := s.lookOf[id]; ok {
			kept[id] = numbers
		} else {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		if err := s.openLooks(missing, kept); err != nil {
			return nil, err
		}
	}
	s.lookOf = kept // the others are too old or were removed
	there := list[:0]
	for i, x := range list {
		if x.numbers = kept[ids[i]]; x.numbers != nil { // else it was removed just now
			there = append(there, x)
		}
	}
	return there, nil
}

// recentPeople leaves out how they looked.
func (s *store) recentPeople(now time.Time) (ids []int64, list []lookSeen, err error) {
	rows, err := s.db.Query(`SELECT id, group_id, COALESCE(subject_id, 0) FROM people WHERE at > $1 AND look_enc IS NOT NULL ORDER BY at DESC, id DESC LIMIT 600`, now.Add(-samplesFresh).Unix())
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var x lookSeen
		if err := rows.Scan(&id, &x.group, &x.subject); err != nil {
			return nil, nil, err
		}
		ids, list = append(ids, id), append(list, x)
	}
	return ids, list, rows.Err()
}

func (s *store) openLooks(ids []int64, into map[int64][]float32) error {
	rows, err := s.db.Query(`SELECT id, look_enc FROM people WHERE id = ANY($1) AND look_enc IS NOT NULL`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var sealed []byte
		if err := rows.Scan(&id, &sealed); err != nil {
			return err
		}
		if into[id], err = s.openLook(sealed); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *store) openLook(sealed []byte) ([]float32, error) {
	plain, err := s.open(sealed)
	if err != nil {
		return nil, err
	}
	numbers := make([]float32, len(plain)/4)
	_, err = binary.Decode(plain, binary.LittleEndian, numbers)
	return numbers, err
}

// certainPerson holds for people p whose name comes from the face or from a person.
const certainPerson = `p.subject_id IS NOT NULL AND (p.by_face OR EXISTS (SELECT 1 FROM people q WHERE q.group_id = p.group_id AND q.subject_id = p.subject_id AND q.sure))`

// oldLooks is how the household looked on earlier days. The last three can still be corrected.
func (s *store) oldLooks(now time.Time) ([]lookSeen, error) {
	return s.readLooks(`SELECT group_id, subject_id, look_enc FROM subject_looks UNION ALL
		SELECT group_id, subject_id, look_enc FROM people p WHERE look_enc IS NOT NULL AND at <= $1 AND `+certainPerson, now.Add(-samplesFresh).Unix())
}

func (s *store) readLooks(query string, args ...any) ([]lookSeen, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []lookSeen
	for rows.Next() {
		var x lookSeen
		var sealed []byte
		if err := rows.Scan(&x.group, &x.subject, &sealed); err != nil {
			return nil, err
		}
		if x.numbers, err = s.openLook(sealed); err != nil {
			return nil, err
		}
		list = append(list, x)
	}
	return list, rows.Err()
}

func alike(a, b []float32) (sum float64) {
	if len(a) != len(b) {
		return 0
	}
	for i := range a {
		sum += float64(a[i]) * float64(b[i])
	}
	return sum
}

// spotted is one person in one picture, and who it seems to be.
type spotted struct {
	personSeen
	group   int64 // 0: not seen before today
	subject int64 // 0: nobody the household named
	maybe   int64 // who looked like this on an earlier day, when there is no name
	name    string
	face    bool      // the name comes from the face
	clear   bool      // the face was seen well
	how     string    // where the name comes from: face, alike, clothes or earlier; see learn.go
	match   float64   // how alike it was
	numbers []float64 // of that face; only kept for somebody who agreed
}

// tellApart finds out who the people in a picture are. Two of them are never the same person. Those who are too far away or
// only partly there are left out: a wrong name would also be passed on to everybody who looks like them later that day.
func tellApart(got sceneSeen, known []knownFace, looks, old []lookSeen) []spotted {
	list := []spotted{}
	groups, names := map[int64]bool{}, map[int64]bool{}
	for _, p := range got.People {
		if p.Height < personLeast || got.partly(p) {
			continue
		}
		x := spotted{personSeen: p}
		var mine, small *face
		for i, f := range got.Faces { // from large to small
			if f.Width < smallFace || f.Turned > mostTurned || !p.holds(f) {
				continue
			}
			if f.Width < leastFace {
				small = &got.Faces[i]
				break
			}
			mine = &got.Faces[i]
			break
		}
		like := map[int64]float64{}
		if mine != nil {
			x.clear, x.numbers = true, mine.Numbers
			for _, k := range known {
				like[k.ID] = max(like[k.ID], likeness(mine.Numbers, k.numbers))
			}
			if who := whose(*mine, known); who != nil && !names[who.ID] {
				x.subject, x.name, x.face, x.how, x.match = who.ID, who.Name, true, byFace, like[who.ID]
			}
		}
		best := sameLook
		for _, l := range looks {
			how := alike(p.Look, l.numbers)
			if how <= best || groups[l.group] || l.subject != 0 && names[l.subject] {
				continue
			}
			if x.face && l.subject != 0 && l.subject != x.subject { // the face knows better than the clothes
				continue
			}
			if face, ok := like[l.subject]; ok && !x.face && face < otherOne {
				continue
			}
			best, x.group = how, l.group
			if !x.face {
				x.subject, x.how, x.match = l.subject, byClothes, how
			}
		}
		if x.group != 0 {
			groups[x.group] = true
		}
		if x.subject != 0 {
			names[x.subject] = true
		}
		if x.group == 0 && x.subject == 0 {
			x.maybe, x.match = lookedLike(p.Look, old, like)
			x.how = byEarlier
			// A small face, or one that two people of the household share, only suggests.
			if f := cmp.Or(mine, small); f != nil {
				if id, how := likeliest(*f, known); id != 0 {
					x.maybe, x.how, x.match = id, byAlike, how
				}
			}
		}
		list = append(list, x)
	}
	return list
}

// lookedLike finds the one person who looked like this on an earlier day, 0 when nobody did or two are alike. like is how
// near the face comes to those that are remembered.
func lookedLike(look []float32, old []lookSeen, like map[int64]float64) (who int64, match float64) {
	best := map[int64]float64{}
	for _, l := range old {
		if face, ok := like[l.subject]; !ok || face >= otherOne {
			best[l.subject] = max(best[l.subject], alike(look, l.numbers))
		}
	}
	for id, how := range best {
		if how > sameLook && (who == 0 || how > best[who]) {
			who = id
		}
	}
	for id, how := range best {
		if id != who && how > best[who]-clearerLook {
			return 0, 0
		}
	}
	return who, best[who]
}

// addPerson keeps a sighting. The same person in a later picture of the event only makes it better.
func (s *store) addPerson(e event, x spotted, picture []byte) (group int64, err error) {
	raw, err := binary.Append(nil, binary.LittleEndian, x.Look)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	err = tx.QueryRow(`INSERT INTO people (event_id, camera_id, at, group_id, subject_id, by_face, clear, size, look_enc, picture, maybe_id, how, match)
		VALUES ($1, $2, $3, COALESCE(NULLIF($4::BIGINT, 0), nextval('people_groups')), NULLIF($5::BIGINT, 0), $6, $7, $8, $9, $10, NULLIF($11::BIGINT, 0), $12, $13)
		ON CONFLICT (event_id, group_id) DO UPDATE SET subject_id = COALESCE(excluded.subject_id, people.subject_id), by_face = people.by_face OR excluded.by_face, clear = people.clear OR excluded.clear,
		how = CASE WHEN people.by_face THEN people.how ELSE excluded.how END, match = CASE WHEN people.by_face = excluded.by_face THEN GREATEST(people.match, excluded.match) WHEN people.by_face THEN people.match ELSE excluded.match END,
		size = GREATEST(people.size, excluded.size), picture = CASE WHEN (excluded.clear, excluded.size) > (people.clear, people.size) THEN excluded.picture ELSE people.picture END RETURNING group_id`,
		e.ID, e.CameraID, e.At, x.group, x.subject, x.face, x.clear, int64(x.Width*x.Height), s.seal(raw), picture, x.maybe, x.how, x.match).Scan(&group)
	if err != nil {
		return 0, err
	}
	if x.face { // the face gives a name to those who looked the same today
		if _, err := tx.Exec(`UPDATE people SET subject_id = $1 WHERE group_id = $2 AND subject_id IS NULL`, x.subject, group); err != nil {
			return 0, err
		}
	}
	return group, tx.Commit()
}

// forgetPeople ends what is only kept for a while. How the household looked outlives the pictures, when the face or a person said who
// it was; by then there was time to correct a name.
func (s *store) forgetPeople(now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	day := now.Add(-peoplePictures).Unix()
	for _, q := range []struct {
		text string
		args []any
	}{
		{`INSERT INTO subject_looks (subject_id, group_id, at, size, look_enc) SELECT subject_id, group_id, at, size, look_enc FROM people p WHERE look_enc IS NOT NULL AND at < $1 AND ` + certainPerson, []any{day}},
		{`UPDATE people SET look_enc = NULL WHERE look_enc IS NOT NULL AND at < $1`, []any{day}},
		{`DELETE FROM people_answers WHERE at < $1`, []any{now.AddDate(-1, 0, 0).Unix()}},
		{`DELETE FROM subject_looks WHERE at < $1 OR id IN (SELECT id FROM (SELECT id, row_number() OVER (PARTITION BY subject_id, group_id ORDER BY size DESC, id) n FROM subject_looks) x WHERE n > $2)`, []any{now.Add(-looksLong).Unix(), looksEach}},
		{`DELETE FROM subject_looks WHERE id IN (SELECT id FROM (SELECT id, row_number() OVER (PARTITION BY subject_id ORDER BY at DESC, id DESC) n FROM subject_looks) x WHERE n > $1)`, []any{looksKept}},
	} {
		if _, err := tx.Exec(q.text, q.args...); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE people SET picture = NULL WHERE picture IS NOT NULL AND at < $1`, now.Add(-peoplePictures).Unix())
	return err
}

func (a *app) watchPeople(ctx context.Context) {
	for {
		if err := a.store.forgetPeople(time.Now()); err != nil {
			slog.Error("people", "err", err)
		}
		if !sleep(ctx, 10*time.Minute) {
			return
		}
	}
}

/* ---------- looking ---------- */

// seekPeople looks for people after an event and for their names, in a few pictures. It reports whether somebody has a name,
// and always ends by starting the flows that waited for it.
// onlyMe says that nobody was there but admins who marked themselves, and that this is certain.
func (a *app) seekPeople(ctx context.Context, e event, first []byte) (named, onlyMe bool) {
	reported, mes := e.Kind, a.mes()
	somebody, settled := slices.Contains([]string{"person", "face"}, reported), false
	defer func() {
		if somebody && !settled { // there, but too far away, too dark, or the server had no time: that is no reason to be silent
			go a.unknownPerson(ctx, e, false)
		}
	}()
	defer func() {
		if onlyMe {
			if _, err := a.store.db.Exec(`UPDATE events SET only_me = TRUE WHERE id = $1`, e.ID); err != nil {
				slog.Error("event not saved", "err", err)
			}
		}
		if e.Kind != reported && len(mes) > 0 { // it waited for the answer
			go a.onEvent(ctx, e.CameraID, e.Kind, time.Now(), onlyMe)
		}
		for _, kind := range slices.Compact([]string{reported, e.Kind}) { // one event starts a flow only once
			a.automate(occurrence{kind: "seen", cameraID: e.CameraID, sees: kind, eventID: e.ID, at: time.Unix(e.At, 0), looked: true, me: onlyMe})
		}
	}()
	if first == nil {
		return false, false
	}
	mine := &cameraLook{done: make(chan struct{})}
	for {
		was, busy := a.people.cameras.LoadOrStore(e.CameraID, mine)
		if !busy {
			break
		}
		other := was.(*cameraLook)
		if len(mes) == 0 { // the same people, most likely
			if somebody {
				go func() {
					defer spoke.Caught()
					if <-other.done; !other.told {
						a.unknownPerson(ctx, e, false)
					}
				}()
			}
			settled = true
			return false, false
		}
		<-other.done
		if other.last >= e.At {
			settled = other.told
			return false, other.onlyMe
		}
	}
	mine.last = e.At
	defer func() {
		mine.onlyMe, mine.told = onlyMe, settled || somebody
		a.people.cameras.Delete(e.CameraID)
		close(mine.done)
	}()
	select {
	case a.people.waiting <- struct{}{}:
		defer func() { <-a.people.waiting }()
	default:
		a.people.leftOut()
		return false, false
	}
	known, err := a.store.knownFaces(household)
	if err != nil {
		slog.Error("faces", "err", err)
		return false, false
	}
	old, err := a.store.oldLooks(time.Now())
	if err != nil {
		slog.Error("people", "err", err)
		return false, false
	}
	want := byte(0)
	if len(known) > 0 {
		want = wantFaces
	}
	told := map[int64]string{}      // by subject
	unnamed := map[int64]*spotted{} // by group
	certain, doubt, broken := map[int64]bool{}, false, false
	started := time.Now()
	picture := first
	most, waited := peopleLooks, a.waitedAt(e.CameraID, time.Unix(e.At, 0))
	if len(waited) > 0 && len(known) > 0 {
		most = childLooks
	}
	for n := range most {
		if n > 0 {
			if time.Since(started) > peopleBusy || !sleep(ctx, peopleGap) {
				break
			}
			conn, err := a.conn(ctx, e.CameraID)
			if err == nil {
				now := time.Now().Unix()
				if picture, _, err = conn.snapshot(ctx); err == nil { // refuses a covered camera
					mine.last = now
				}
			}
			if err != nil {
				break
			}
		}
		got, err := a.people.see(picture, want)
		if err != nil {
			broken = true
			break
		}
		if a.hidden(e.CameraID) != nil { // covered meanwhile
			return false, false
		}
		looks, err := a.store.looks(time.Now())
		if err != nil {
			slog.Error("people", "err", err)
			broken = true
			break
		}
		somebody = somebody || len(got.People) > 0
		list := tellApart(got, known, looks, old)
		doubt = doubt || len(list) < len(got.People) // somebody too far away to tell, or only partly there
		legs := slices.ContainsFunc(got.People, func(p personSeen) bool { return p.Height >= personLeast && got.partly(p) })
		if e.Kind == "motion" && (len(list) > 0 || legs) {
			a.foundPerson(ctx, &e, len(mes) > 0)
		}
		if len(list) == 0 {
			continue
		}
		whole, err := jpeg.Decode(bytes.NewReader(picture))
		if err != nil {
			slog.Info("picture not cut", "camera", e.CameraID, "err", err)
			broken = true
			break
		}
		for _, x := range list {
			group, err := a.store.addPerson(e, x, a.cutPerson(ctx, whole, x.personSeen))
			if err != nil {
				slog.Error("person not saved", "err", err)
				broken = true
				continue
			}
			if x.face && teaches(x.numbers, x.subject, known, learned) {
				if err := a.store.learnFace(x.subject, group, x.numbers, learned, time.Now()); err != nil {
					slog.Error("face not learned", "err", err)
				}
			}
			if m, ok := mes[x.subject]; !ok {
				doubt = doubt || x.subject != 0
			} else if !certain[x.subject] {
				certain[x.subject] = a.surelyMe(x, m, e.At)
			}
			if x.subject == 0 {
				if old := unnamed[group]; old != nil {
					x.clear = x.clear || old.clear
				}
				unnamed[group] = &x
				continue
			}
			delete(unnamed, group)
			if _, again := told[x.subject]; again {
				continue
			}
			told[x.subject] = x.name
			if err := a.store.addLabel(e, x.subject, true); err != nil {
				slog.Error("label not saved", "event", e.ID, "err", err)
				continue
			}
			go a.recognised(e, x.subject, true)
		}
		sure := doubt || !slices.Contains(slices.Collect(maps.Values(certain)), false)
		waited = slices.DeleteFunc(waited, func(id int64) bool { _, ok := told[id]; return ok })
		if len(unnamed) == 0 && sure && len(waited) == 0 || len(known) == 0 { // nothing more to learn
			break
		}
	}
	settled = len(told)+len(unnamed) > 0
	for id := range told { // now that everybody in the pictures is known
		go a.cameBySight(e, id)
	}
	if len(unnamed) > 0 {
		clear := false
		for _, x := range unnamed {
			clear = clear || x.clear
		}
		go a.unknownPerson(ctx, e, clear)
	}
	onlyMe = len(certain) > 0 && len(unnamed) == 0 && !doubt && !broken && !slices.Contains(slices.Collect(maps.Values(certain)), false)
	return len(told) > 0, onlyMe
}

// foundPerson makes a movement into somebody seen, unless the camera said so itself.
// waits leaves telling it to the caller.
func (a *app) foundPerson(ctx context.Context, e *event, waits bool) {
	now := time.Now()
	last, told := a.lastSeen.Swap([2]string{e.CameraID, "person"}, now)
	if told && now.Sub(last.(time.Time)) < sameEventWithin {
		return
	}
	if _, err := a.store.db.Exec(`UPDATE events SET kind = 'person' WHERE id = $1`, e.ID); err != nil {
		slog.Error("event not saved", "err", err)
		return
	}
	e.Kind = "person"
	if !waits {
		go a.onEvent(ctx, e.CameraID, "person", now, false)
	}
}

// cutPerson returns the picture of one person, with a little around them; nil when that fails.
func (a *app) cutPerson(ctx context.Context, whole image.Image, p personSeen) []byte {
	edge := p.Width * .1
	r := image.Rect(int(p.X-edge), int(p.Y-edge), int(p.X+p.Width+edge), int(p.Y+p.Height+edge)).Add(whole.Bounds().Min).Intersect(whole.Bounds())
	if r.Empty() {
		return nil
	}
	cut := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(cut, cut.Bounds(), whole, r.Min, draw.Src)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, cut, &jpeg.Options{Quality: 88}); err != nil {
		return nil
	}
	if r.Dx() <= 480 {
		return out.Bytes()
	}
	a.shrinking <- struct{}{}
	defer func() { <-a.shrinking }()
	small, err := shrink(ctx, out.Bytes(), 480, 4)
	if err != nil {
		return out.Bytes()
	}
	return small
}

/* ---------- naming ---------- */

type peopleGroup struct {
	ID        int64    `json:"id"`
	SubjectID int64    `json:"subjectId"` // 0: nobody named them
	Name      string   `json:"name"`
	Face      bool     `json:"face"`  // known by the face
	Clear     bool     `json:"clear"` // there is a picture that shows the face well
	Count     int      `json:"count"`
	At        int64    `json:"at"`
	Since     int64    `json:"since"`
	Cameras   []string `json:"cameras"`
	Pictures  []int64  `json:"pictures"` // the best ones
	Sure      bool     `json:"sure"`     // somebody confirmed the name
	MaybeID   int64    `json:"maybeId"`  // who looked like this on an earlier day, only a suggestion; 0 with a name
	Maybe     string   `json:"maybe"`
	Percent   int      `json:"percent"` // how often such a guess was right, 0 when too few were answered
}

func (a *app) listPeople(w http.ResponseWriter, r *request) error {
	setup, err := a.store.peopleSetup()
	if err != nil {
		return err
	}
	from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64) // without both: the latest
	to, err := strconv.ParseInt(r.URL.Query().Get("to"), 10, 64)
	if err != nil {
		to = math.MaxInt64
	}
	rows, err := a.store.db.Query(`SELECT p.group_id, COALESCE(max(p.subject_id), 0), COALESCE(max(s.name), ''), bool_or(p.by_face), bool_or(p.clear), count(*), max(p.at), min(p.at), bool_or(p.sure),
		CASE WHEN max(p.subject_id) IS NULL THEN COALESCE(max(m.id), 0) ELSE 0 END, CASE WHEN max(p.subject_id) IS NULL THEN COALESCE(max(m.name), '') ELSE '' END,
		`+guessedBy+`, COALESCE(max(p.match) FILTER (WHERE p.by_face), max(p.match), 0), string_agg(DISTINCT p.camera_id, ' '), COALESCE(string_agg(p.id::TEXT, ' ' ORDER BY p.clear DESC, p.size DESC) FILTER (WHERE p.picture IS NOT NULL), '')
		FROM people p LEFT JOIN subjects s ON s.id = p.subject_id LEFT JOIN subjects m ON m.id = p.maybe_id WHERE p.at > $1 AND p.at < $5 AND ($2 OR p.camera_id = ANY($3)) GROUP BY p.group_id ORDER BY max(p.at) DESC LIMIT $4`,
		max(from, time.Now().Add(-peoplePictures).Unix()), r.scope.all, r.scope.list(), peopleShown, to)
	if err != nil {
		return err
	}
	defer rows.Close()
	answers, err := a.store.answers()
	if err != nil {
		return err
	}
	list := []peopleGroup{}
	for rows.Next() {
		var g peopleGroup
		var cameras, pictures, how string
		var match float64
		if err := rows.Scan(&g.ID, &g.SubjectID, &g.Name, &g.Face, &g.Clear, &g.Count, &g.At, &g.Since, &g.Sure, &g.MaybeID, &g.Maybe, &how, &match, &cameras, &pictures); err != nil {
			return err
		}
		g.Cameras, g.Pictures = strings.Fields(cameras), idsOf(pictures)
		g.Pictures = g.Pictures[:min(4, len(g.Pictures))]
		if !g.Sure && g.SubjectID+g.MaybeID != 0 {
			g.Percent = answers.chance(how, match)
		}
		list = append(list, g)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	weeks, err := a.store.weeks(time.Now())
	if err != nil {
		return err
	}
	p := &a.people
	p.count.Lock()
	defer p.count.Unlock()
	left := 0
	if p.day == time.Now().Format(time.DateOnly) {
		left = p.left
	}
	setup.Off = slices.DeleteFunc(setup.Off, func(id string) bool { return !r.scope.sees(id) })
	writeJSON(w, http.StatusOK, map[string]any{"ready": p.open != nil, "on": setup.On, "off": setup.Off, "failed": p.sceneErr != "", "tookMs": p.took.Milliseconds(), "leftOut": left, "groups": list, "weeks": weeks, "needed": answers.needed()})
	return nil
}

// idsOf reads what is separated by spaces.
func idsOf(text string) []int64 {
	list := []int64{}
	for _, word := range strings.Fields(text) {
		if n, err := strconv.ParseInt(word, 10, 64); err == nil {
			list = append(list, n)
		}
	}
	return list
}

func (a *app) getPersonPicture(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var picture []byte
	var cameraID string
	err := a.store.db.QueryRow(`SELECT picture, camera_id FROM people WHERE id = $1 AND picture IS NOT NULL`, id).Scan(&picture, &cameraID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !r.scope.sees(cameraID) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Write(picture)
	return nil
}

// sightingsOf returns the events of a group, as far as this person may see their cameras.
func (s *store) sightingsOf(group int64, sees scope) (events []event, subject int64, err error) {
	rows, err := s.db.Query(`SELECT e.id, e.camera_id, e.kind, e.at, COALESCE(p.subject_id, 0) FROM people p JOIN events e ON e.id = p.event_id WHERE p.group_id = $1 AND ($2 OR p.camera_id = ANY($3)) ORDER BY e.at`, group, sees.all, sees.list())
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var e event
		if err := rows.Scan(&e.ID, &e.CameraID, &e.Kind, &e.At, &subject); err != nil {
			return nil, 0, err
		}
		events = append(events, e)
	}
	if err == nil && len(events) == 0 {
		err = errNotFound
	}
	return events, subject, errors.Join(err, rows.Err())
}

// namePerson says who a group is, or with 0 that it isn't who the app thought.
func (a *app) namePerson(w http.ResponseWriter, r *request) error {
	group, _ := strconv.ParseInt(r.PathValue("group"), 10, 64)
	var in struct{ SubjectID int64 }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if in.SubjectID != 0 {
		x, err := a.store.subject(in.SubjectID)
		if err != nil {
			return err
		}
		if x.Kind != "person" {
			return badRequest("Hãy chọn tên của một người.")
		}
		if err := x.guarded(r); err != nil {
			return err
		}
	}
	events, old, err := a.store.sightingsOf(group, r.scope)
	if err != nil {
		return err
	}
	for _, e := range events {
		if old != 0 && old != in.SubjectID {
			if err := a.store.removeLabel(e.ID, old); err != nil {
				return err
			}
		}
		if in.SubjectID != 0 && slices.Contains(labelKinds(e.Kind), "person") {
			if err := a.store.addLabel(e, in.SubjectID, false); err != nil {
				return err
			}
		}
	}
	if err := a.store.answered(group, in.SubjectID, time.Now()); err != nil {
		return err
	}
	if _, err := a.store.db.Exec(`UPDATE people SET subject_id = $1, sure = $2, by_face = FALSE, maybe_id = NULL WHERE group_id = $3 AND ($4 OR camera_id = ANY($5))`, orNull(in.SubjectID), in.SubjectID != 0, group, r.scope.all, r.scope.list()); err != nil {
		return err
	}
	if in.SubjectID != 0 {
		go a.learnConfirmed(context.WithoutCancel(r.Context()), group, in.SubjectID)
		go a.recognised(events[len(events)-1], in.SubjectID, false)
		go a.cameBySight(events[len(events)-1], in.SubjectID)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// removePeople forgets a group: a stranger, or no person at all. The events stay.
func (a *app) removePeople(w http.ResponseWriter, r *request) error {
	group, _ := strconv.ParseInt(r.PathValue("group"), 10, 64)
	res, err := a.store.db.Exec(`DELETE FROM people WHERE group_id = $1 AND ($2 OR camera_id = ANY($3))`, group, r.scope.all, r.scope.list())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) putPeople(w http.ResponseWriter, r *request) error {
	var in peopleSetup
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if err := a.store.putPeopleSetup(in); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

/* ---------- the household's faces ---------- */

// addSubjectFace remembers the face of somebody in the household, from a picture that is sent or from those of a group.
func (a *app) addSubjectFace(w http.ResponseWriter, r *request) (err error) {
	defer func() {
		if why := (apiError{}); errors.As(err, &why) {
			slog.Info("face refused", "reason", why.code)
		}
	}()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	x, err := a.store.subject(id)
	if err != nil {
		return err
	}
	if x.Kind != "person" {
		return badRequest("Hãy chọn tên của một người.")
	}
	if err := x.guarded(r); err != nil {
		return err
	}
	var agreed int64
	var child bool
	if err := a.store.db.QueryRow(`SELECT face_agreed_at, EXISTS (SELECT 1 FROM children WHERE subject_id = s.id) FROM subjects s WHERE id = $1`, id).Scan(&agreed, &child); err != nil {
		return err
	}
	switch by := r.URL.Query().Get("agreed"); {
	case agreed != 0:
	case child && by != "guardian":
		return badRequest("Đây là trẻ em. Bố mẹ hoặc người giám hộ cần đánh dấu đồng ý trước.")
	case by != "guardian" && by != "self":
		return badRequest("Người này cần đồng ý riêng cho việc nhớ khuôn mặt. Hãy hỏi rồi đánh dấu vào ô đồng ý.")
	}
	var faces []face
	group, _ := strconv.ParseInt(r.URL.Query().Get("group"), 10, 64)
	if pictures := idsOf(r.URL.Query().Get("pictures")); group != 0 || len(pictures) > 0 {
		faces, err = a.facesOf(r.Context(), r.scope, group, id, pictures)
	} else {
		faces = make([]face, 1)
		faces[0], err = a.sentFace(r)
	}
	if err != nil {
		return err
	}
	kept := 0
	for i, f := range faces {
		n, err := a.store.addFace(household, id, f, r.user.Name, r.URL.Query().Get("other") == "1")
		if err != nil && i == 0 {
			return err
		}
		if err == nil { // a later one that doesn't match the first is left out
			kept = n
		}
	}
	writeJSON(w, http.StatusOK, map[string]int{"faces": kept})
	return nil
}

// facesOf reads the faces in the pictures of a group, or in those that somebody picked for a person, the clearest first.
// Before the first face is remembered nobody looked how clear they are.
func (a *app) facesOf(ctx context.Context, sees scope, group, subject int64, picked []int64) ([]face, error) {
	rows, err := a.store.db.Query(`SELECT picture FROM people WHERE (group_id = $1 OR subject_id = $2 AND id = ANY($3)) AND picture IS NOT NULL AND ($4 OR camera_id = ANY($5)) ORDER BY clear DESC, size DESC LIMIT 8`, group, subject, orEmpty(picked), sees.all, sees.list())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pictures [][]byte
	for rows.Next() {
		var p []byte
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		pictures = append(pictures, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var list []face
	if len(pictures) > 0 {
		look, stop, err := a.openFaces(ctx)
		if err != nil {
			return nil, err
		}
		defer stop()
		for _, p := range pictures {
			seen, err := look(p)
			if err != nil {
				return nil, err
			}
			// Two faces in the picture of one person: whose it is can't be told.
			if len(seen) == 1 && seen[0].Width >= leastFace && seen[0].Turned <= mostTurned && len(list) < enrolFromSeen {
				list = append(list, seen[0])
			}
		}
	}
	if len(list) == 0 {
		return nil, badFace("face_unclear", "Ảnh từ camera chưa đủ rõ mặt. Hãy chụp một ảnh bằng điện thoại, nhìn thẳng vào máy.")
	}
	return list, nil
}

func (a *app) removeSubjectFaces(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	x, err := a.store.subject(id)
	if err == nil {
		err = x.guarded(r)
	}
	if err != nil {
		return err
	}
	if err := a.store.removeFaces(household, id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

/* ---------- for the flows ---------- */

// whoHolds tells whether somebody was seen in the minutes before, or for certain was not. A covered camera makes "not seen"
// unknown, and that never counts as true.
func (a *app) whoHolds(c condition, at time.Time, cameraID string) (bool, error) {
	from := at.Add(-time.Duration(c.Minutes) * time.Minute)
	if !c.Here {
		cameraID = ""
	}
	var seen bool
	err := a.store.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM labels l JOIN events e ON e.id = l.event_id JOIN subjects s ON s.id = l.subject_id WHERE e.at BETWEEN $1 AND $2 AND s.kind = 'person' AND (cardinality($3::BIGINT[]) = 0 OR s.id = ANY($3)) AND ($4 = '' OR e.camera_id = $4))
		OR EXISTS (SELECT 1 FROM child_sightings WHERE sure AND until >= $1 AND at <= $2 AND (cardinality($3::BIGINT[]) = 0 OR subject_id = ANY($3)) AND ($4 = '' OR camera_id = $4))`, from.Unix(), at.Unix(), orEmpty(c.Subjects), cameraID).Scan(&seen)
	if err != nil || !c.Not {
		return seen, err
	}
	if seen {
		return false, nil
	}
	if len(c.Subjects) > 0 { // somebody the app can't recognise isn't missing
		h, err := a.flowHome()
		if err != nil || h.cantTell(c.Subjects, true) != "" {
			return false, err
		}
	}
	cameras, err := a.store.cameras()
	if err != nil {
		return false, err
	}
	ids := make([]string, len(cameras))
	for i, x := range cameras {
		ids[i] = x.ID
	}
	covered, err := a.store.coveredLong(ids, from, at, 0)
	return !covered, err
}
