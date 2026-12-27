package main

import (
	"net/http"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// A camera is indoor, outdoor or "" while nobody has said. Rain and sun hours are only for the other two than indoor.
const (
	indoor  = "indoor"
	outdoor = "outdoor"
)

var (
	outdoorWords = []string{"san", "vuon", "cong", "ngo", "hem", "hien", "ban cong", "mai nha", "ngoai troi", "ngoai san", "ngoai ngo", "duong", "via he", "ho boi", "be boi",
		"outdoor", "outside", "yard", "backyard", "frontyard", "garden", "gate", "balcony", "street", "driveway", "porch", "patio", "terrace", "rooftop", "pool"}
	indoorWords = []string{"phong", "bep", "cau thang", "hanh lang", "trong nha", "nha kho", "ham", "wc", "nha tam",
		"indoor", "inside", "room", "living", "livingroom", "bedroom", "bathroom", "kitchen", "hallway", "corridor", "stairs", "office", "basement"}
)

// environmentOf guesses from a name. A name that fits both, such as a room looking at the yard, tells nothing.
func environmentOf(name string) string {
	plain := plainWords(name)
	has := func(word string) bool { return strings.Contains(plain, " "+word+" ") }
	in, out := slices.ContainsFunc(indoorWords, has), slices.ContainsFunc(outdoorWords, has)
	switch {
	case in == out:
		return ""
	case in:
		return indoor
	}
	return outdoor
}

// plainWords is a name without accents, capitals or digits, with a space around every word.
func plainWords(name string) string {
	plain := strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Mn, r):
			return -1
		case r == 'đ':
			return 'd'
		case unicode.IsLetter(r):
			return r
		}
		return ' ' // digits too: "san2"
	}, norm.NFD.String(strings.ToLower(name)))
	return " " + strings.Join(strings.Fields(plain), " ") + " "
}

// guessEnvironment goes by the camera's name, then by the areas around it from the smallest up.
func guessEnvironment(c camera, places []place) string {
	if got := environmentOf(c.Name); got != "" {
		return got
	}
	for id := c.PlaceID; id != 0; {
		i := slices.IndexFunc(places, func(p place) bool { return p.ID == id })
		if i < 0 {
			break
		}
		p := places[i]
		if got := environmentOf(p.Name); got != "" {
			return got
		}
		switch p.Kind {
		case "room":
			return indoor
		case "open":
			return outdoor
		}
		id = p.ParentID
	}
	return ""
}

// putEnvironments sorts one or many cameras at once. What stops with it is told first, and only done when confirmed.
func (a *app) putEnvironments(w http.ResponseWriter, r *request) error {
	var in struct {
		Cameras   map[string]string
		Confirmed bool
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	list, err := a.store.cameras()
	if err != nil {
		return err
	}
	known := map[string]string{}
	for _, c := range list {
		known[c.ID] = c.Name
	}
	var inside []string
	for id, environment := range in.Cameras {
		if environment != "" && environment != indoor && environment != outdoor {
			return badRequest("Dữ liệu gửi lên không hợp lệ.")
		}
		if _, ok := known[id]; !ok {
			return errNotFound
		}
		if environment == indoor {
			inside = append(inside, id)
		}
	}
	if !in.Confirmed && len(inside) > 0 {
		var rain, sun []string
		watches, err := a.store.watches()
		if err != nil {
			return err
		}
		for _, x := range watches {
			if x.Kind == "laundry" && x.Enabled && (slices.Contains(inside, x.CameraID) || slices.Contains(inside, x.FromCameraID)) {
				rain = append(rain, x.Name)
			}
		}
		drawn, err := a.store.sunCameras()
		if err != nil {
			return err
		}
		for _, id := range drawn {
			if slices.Contains(inside, id) {
				sun = append(sun, known[id])
			}
		}
		var stops []string
		if len(rain) > 0 {
			stops = append(stops, said(w, "Lời nhắc mưa sẽ tắt: "+strings.Join(rain, ", ")+"."))
		}
		if len(sun) > 0 {
			stops = append(stops, said(w, "Vùng nắng sẽ ẩn và ngừng theo dõi ở: "+strings.Join(sun, ", ")+"."))
		}
		if len(stops) > 0 {
			return apiError{http.StatusConflict, "stops", strings.Join(stops, " ")}
		}
	}
	if err := a.store.setEnvironments(in.Cameras); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// setEnvironments also turns off the rain reminders that need a camera now indoors. Drawn sun areas stay for when it goes back out.
func (s *store) setEnvironments(cameras map[string]string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, environment := range cameras {
		if _, err := tx.Exec(`UPDATE cameras SET environment = $1 WHERE id = $2`, environment, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE watches SET enabled = FALSE WHERE kind = 'laundry' AND enabled
		AND EXISTS (SELECT 1 FROM cameras c WHERE c.id IN (camera_id, from_camera_id) AND c.environment = 'indoor')`); err != nil {
		return err
	}
	return tx.Commit()
}
