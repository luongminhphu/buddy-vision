package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
	aioption "github.com/anthropics/anthropic-sdk-go/v2/option"
)

func TestHouseMap(t *testing.T) {
	a := testApp(t)
	a.store.saveCamera(camera{ID: "c1", Name: "n", URL: "http://x/", Username: "u"})
	a.store.putUser("google", "boss@gmail.com", admin)
	u, _ := a.store.signIn("google", "boss@gmail.com", "1", "x")
	token, _ := a.store.createSession(u.ID)
	p := newPhone(t, a)

	if status, body := p.api("GET", "/api/map", token, nil); status != 200 || strings.TrimSpace(body) != `{"surfaces":[],"pins":[]}` {
		t.Errorf("empty map: %d %s", status, body)
	}
	good := houseMap{Surfaces: []surface{{Kind: "wall", Size: [3]float64{4, 2.5, 0}}},
		Pins: []pin{{CameraID: "c1", Y: 2, View: 90, Range: 6}, {CameraID: "gone", View: 90, Range: 6}}}
	if status, body := p.api("PUT", "/api/map", token, good); status != 204 {
		t.Fatalf("save: %d %s", status, body)
	}
	_, body := p.api("GET", "/api/map", token, nil)
	if !strings.Contains(body, `"c1"`) || strings.Contains(body, `"gone"`) {
		t.Errorf("a removed camera is still on the map: %s", body)
	}
	good.Surfaces[0].Kind = "script"
	if status, _ := p.api("PUT", "/api/map", token, good); status != 400 {
		t.Errorf("bad map accepted: %d", status)
	}
}

func TestParseAnswer(t *testing.T) {
	got, err := parseAnswer("```json\n{\"answer\":\"Cổng đã đóng.\",\"state\":\"yes\"}\n```")
	if err != nil || got != (answer{"Cổng đã đóng.", "yes"}) {
		t.Errorf("%+v %v", got, err)
	}
	for _, bad := range []string{"", "xin lỗi", `{"answer":""}`, "}{"} {
		if _, err := parseAnswer(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSavedQuestionSendsASmallPicture(t *testing.T) {
	big, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=3840x2160", "-frames:v", "1", "-f", "mjpeg", "pipe:1").Output()
	if err != nil {
		t.Fatal("ffmpeg is needed: ", err)
	}
	reply := `{"id":"m","type":"message","role":"assistant","model":"x","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1},"content":[{"type":"text","text":"{\"answer\":\"Cổng đã đóng.\",\"state\":\"yes\"}"}]}`
	var sent struct {
		Messages []struct {
			Content []struct {
				Type, Text string
				Source     struct{ Data string }
			}
		}
	}
	ai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&sent)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, reply)
	}))
	defer ai.Close()

	f, a := newFakeCamera(t, "Generic"), testApp(t)
	f.snapshot = big
	a.asker = &asker{anthropic.NewClient(aioption.WithBaseURL(ai.URL), aioption.WithAPIKey("k"), aioption.WithMaxRetries(0)), "m"}
	allowAI(t, a)
	a.store.saveCamera(f.camera())
	if err := a.store.addQuestion(question{Text: "Cổng đóng chưa?", CameraID: "cam"}); err != nil {
		t.Fatal(err)
	}
	list, _ := a.store.questions()
	if _, err := a.answerSaved(t.Context(), list[0]); err != nil {
		t.Fatal(err)
	}
	list, _ = a.store.questions()
	if q := list[0]; q.Answer != "Cổng đã đóng." || q.State != "yes" || q.AnsweredAt == 0 {
		t.Errorf("saved = %+v", q)
	}
	content := sent.Messages[0].Content
	small, _ := base64.StdEncoding.DecodeString(content[1].Source.Data)
	if content[0].Text != "Camera: Cổng" || len(small) == 0 || len(small) >= len(big) {
		t.Errorf("picture went from %d to %d bytes, label %q", len(big), len(small), content[0].Text)
	}

	reply = `{"id":"m","type":"message","role":"assistant","model":"x","stop_reason":"refusal","usage":{"input_tokens":1,"output_tokens":1},"content":[]}`
	if _, err := a.answerSaved(t.Context(), list[0]); err == nil {
		t.Error("a refusal passed as an answer")
	}
	if list, _ = a.store.questions(); list[0].State != "error" {
		t.Errorf("an old answer still shows after a failure: %+v", list[0])
	}
}
