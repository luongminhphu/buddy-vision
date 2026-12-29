package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// A "laundry" watch looks for washing hung outside, and only while there is some, for rain. openSince is when the
// washing was first seen. Its alert stands until the washing is gone or the watched hours end.

const (
	washingEvery = 15 * time.Minute
	rainEvery    = 3 * time.Minute
	savedEvery   = 2 * time.Minute // while the alert stands: has someone brought it in?
	rainAskLimit = 250             // AI questions a day for one watch: a little over ten hours with washing out
)

var rainPictureGap = 4 * time.Second // drops and ripples differ between two pictures, wet walls do not

type rainWatch struct {
	day             string
	asked           int
	washing, rained time.Time // when each was last looked at
	earlier         []byte    // the place some minutes ago
}

const rainQuestion = `These pictures show the same place outdoors, oldest first. Is it raining there right now?
Look for streaks of falling rain, splashes or ripples in puddles, dry ground that turned wet, raincoats and open umbrellas.
Watering plants, washing the yard, old drops on the lens, insects and noise in a dark picture are not rain.
Use "unknown" if you cannot tell.`

func washingQuestion(name string) string {
	return "The household dries washing at a place it calls " + fmt.Sprintf("%q", name) + `. Are clothes, blankets or other washing hanging or lying there in the open, where rain would reach them?
An empty line, rack or hangers are a no. Washing under a roof or indoors is a no.`
}

// lookForRain is only called from the one loop in watchHouse, which owns a.rain.
func (a *app) lookForRain(ctx context.Context, w watch, now time.Time) {
	if !w.active(now) {
		delete(a.rain, w.ID)
		if w.openSince != 0 {
			a.settle(w, 0, now)
		}
		return
	}
	if !a.mayLook() {
		return
	}
	s := a.rain[w.ID]
	if s == nil || w.checkedAt == 0 { // new or just changed
		s = &rainWatch{}
		a.rain[w.ID] = s
		if _, err := a.store.claimLook(w.ID, now, 0); err != nil {
			slog.Error("rain watch", "watch", w.ID, "err", err)
		}
	}
	if day := now.Format(time.DateOnly); s.day != day {
		s.day, s.asked = day, 0
	}
	standing, err := a.store.alertStands(w.ID)
	if err != nil {
		slog.Error("rain watch", "watch", w.ID, "err", err)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()

	every := washingEvery
	if standing {
		every = savedEvery
	}
	if now.Sub(s.washing) >= every && a.mayAskAboutRain(w, s) {
		s.washing = now
		w.openSince = a.washingSince(ctx, w, now)
	}
	if w.openSince == 0 || standing {
		s.earlier = nil
		return
	}
	if now.Sub(s.rained) < rainEvery || !a.mayAskAboutRain(w, s) {
		return
	}
	s.rained = now
	raining, err := a.raining(ctx, firstNonEmpty(w.FromCameraID, w.CameraID), s, now)
	if err != nil {
		slog.Info("rain watch could not look", "watch", w.ID, "err", err)
		return
	}
	if !raining {
		return
	}
	s.washing = now
	s.asked++
	if a.washingSince(ctx, w, now) != 0 { // it may have been brought in since the last look
		a.raise(w, "Có vẻ đang mưa, đồ còn phơi ở "+w.Name, now)
		go a.automate(occurrence{kind: "weather", cameraID: w.CameraID, spot: rainSpot(w.ID), becomes: rainComes, name: w.Name, at: now})
	}
}

// washingSince keeps the last answer when the picture tells nothing: a dark picture is not an empty line.
func (a *app) washingSince(ctx context.Context, w watch, now time.Time) int64 {
	got, err := a.answer(ctx, washingQuestion(w.Name), w.CameraID, scope{all: true})
	switch {
	case err != nil:
		slog.Info("rain watch could not look", "watch", w.ID, "err", err)
	case got.State == "no":
		a.settle(w, 0, now)
		return 0
	case got.State == "yes" && w.openSince == 0:
		a.settle(w, now.Unix(), now)
		return now.Unix()
	}
	return w.openSince
}

func (a *app) raining(ctx context.Context, cameraID string, s *rainWatch, now time.Time) (bool, error) {
	var pictures []picture
	if s.earlier != nil {
		pictures = append(pictures, picture{"some minutes ago", s.earlier})
	}
	for i, title := range []string{"now", "a few seconds later"} {
		if i > 0 && !sleep(ctx, rainPictureGap) {
			return false, ctx.Err()
		}
		shot := a.shot(cameraID, true)
		<-shot.done // bounded by its own timeout
		if shot.err != nil {
			return false, shot.err
		}
		pictures = append(pictures, picture{title, shot.data})
	}
	s.earlier = pictures[len(pictures)-1].jpeg
	got, err := a.asker.Load().ask(ctx, askSystem, rainQuestion, now, pictures)
	return got.State == "yes", err
}

// mayAskAboutRain counts the questions of a day. The household is told once when watching stops for the day.
func (a *app) mayAskAboutRain(w watch, s *rainWatch) bool {
	s.asked++
	if s.asked == rainAskLimit+1 {
		text := "Hôm nay đã ngừng canh mưa cho " + w.Name
		slog.Warn("rain watch reached its daily limit", "watch", w.ID)
		a.tell(0, about(text, "Đã hết số lần hỏi AI trong ngày. Ngày mai sẽ canh lại.", w.CameraID, w.FromCameraID))
	}
	return s.asked <= rainAskLimit
}

func (s *store) alertStands(watchID int64) (stands bool, err error) {
	err = s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM alerts WHERE watch_id = $1 AND ended_at = 0)`, watchID).Scan(&stands)
	return stands, err
}
