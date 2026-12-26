package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	aioption "github.com/anthropics/anthropic-sdk-go/v2/option"
)

func TestRainOnWashing(t *testing.T) {
	rainPictureGap = 0
	washing, rain, askedAboutRain := "no", "yes", 0
	ai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		state := washing
		if strings.Contains(string(body), "Is it raining there") {
			state = rain
			askedAboutRain++
		}
		text, _ := json.Marshal(fmt.Sprintf(`{"answer":"x","state":"%s"}`, state))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"m","type":"message","role":"assistant","model":"x","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1},"content":[{"type":"text","text":%s}]}`, text)
	}))
	defer ai.Close()
	f, a := newFakeCamera(t, "Generic"), testApp(t)
	f.snapshot = paint(true)
	a.asker.Store(&asker{anthropic.NewClient(aioption.WithBaseURL(ai.URL), aioption.WithAPIKey("k"), aioption.WithMaxRetries(0)), "m"})
	allowAI(t, a)
	a.store.saveCamera(f.camera())
	if err := a.store.saveWatch(watch{Kind: "laundry", Name: "Dây phơi", CameraID: "cam", From: "08:00", To: "18:00", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 6, 1, 0, 0, 0, 0, time.Local)
	look := func(hour, minute int) (standing, all int) {
		t.Helper()
		list, err := a.store.watches()
		if err != nil {
			t.Fatal(err)
		}
		a.lookForRain(t.Context(), list[0], day.Add(time.Duration(hour*60+minute)*time.Minute))
		alerts, err := a.store.alerts()
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range alerts {
			if x.EndedAt == 0 {
				standing++
			}
		}
		return standing, len(alerts)
	}
	step := func(what string, hour, minute, standing, all int) {
		t.Helper()
		if s, n := look(hour, minute); s != standing || n != all {
			t.Errorf("%s: %d standing of %d alerts, want %d of %d", what, s, n, standing, all)
		}
	}
	step("before the hours", 7, 0, 0, 0)
	step("rain on an empty line", 9, 0, 0, 0)
	if askedAboutRain != 0 {
		t.Error("asked about rain with nothing outside")
	}
	washing, rain = "yes", "no"
	step("washing out, dry", 9, 15, 0, 0)
	rain = "unknown"
	step("cannot tell", 9, 18, 0, 0)
	washing, rain = "unknown", "yes"
	step("too soon to ask again", 9, 19, 0, 0)
	step("rain, the line hard to see", 9, 21, 1, 1)
	step("no second alert", 9, 23, 1, 1)
	washing = "no"
	step("brought in", 9, 25, 0, 1)
	washing = "yes"
	step("hung out again in the rain", 9, 40, 1, 2)
	step("the hours end", 18, 0, 0, 2)

	step("next morning", 24+8, 0, 1, 3)
	a.rain[1].asked = rainAskLimit
	washing = "no"
	step("past the daily limit nothing is asked", 24+8, 30, 1, 3)
}
