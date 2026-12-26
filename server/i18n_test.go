package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Every Vietnamese text in the code must be part of a text that has an English version.
func TestEnglishIsComplete(t *testing.T) {
	exact, _ := translations()
	var all strings.Builder
	gaps := regexp.MustCompile(`\{\d\}|%0?2?[sd]`)
	for key, value := range exact {
		all.WriteString(gaps.ReplaceAllString(key, "{}") + "\n")
		if value == "" || len(gaps.FindAllString(key, -1)) != len(gaps.FindAllString(value, -1)) {
			t.Errorf("%q: %q does not fit", key, value)
		}
	}
	vietnamese := regexp.MustCompile(`[ăâđêôơưĂÂĐÊÔƠƯ\x{e0}-\x{fd}\x{1ea0}-\x{1ef9}]`)
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
			continue
		}
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, f.Name(), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			text, _ := strconv.Unquote(lit.Value)
			parts := []string{text}
			if strings.HasPrefix(lit.Value, "`") { // the sign-in page
				parts = nil
				for _, m := range regexp.MustCompile(`\{\{t (?:\(printf )?"([^"]+)"`).FindAllStringSubmatch(text, -1) {
					parts = append(parts, m[1])
				}
				if rest := regexp.MustCompile(`\{\{.*?\}\}`).ReplaceAllString(text, ""); vietnamese.MatchString(rest) {
					t.Errorf("%s: a text on the page is not translated", set.Position(lit.Pos()))
				}
			}
			for _, part := range parts {
				if vietnamese.MatchString(part) && !strings.Contains(all.String(), strings.TrimSpace(gaps.ReplaceAllString(part, "{}"))) {
					t.Errorf("%s: no English for %q", set.Position(lit.Pos()), part)
				}
			}
			return true
		})
	}
}

func TestEnglish(t *testing.T) {
	noon := time.Date(2026, 12, 26, 12, 0, 0, 0, time.Local)
	lost, _ := news{lost: true, cameras: []camera{{ID: "a", Name: "Cổng"}, {ID: "b", Name: "Sân"}}}.text(scope{all: true})
	for vietnamese, want := range map[string]string{
		watch{Name: "Cổng", Kind: "door", Minutes: 5}.overdue(6 * time.Minute): "Cổng has been open for over 6 min",
		watch{Name: "Đèn sân", Kind: "light"}.overdue(0):                       "Đèn sân is on",
		"Có vẻ cùng một người đi từ Cổng tới Sân, sau khoảng 2 phút":           "It looks like the same person went from Cổng to Sân, about 2 min later",
		"Có người ở Bếp": "Someone at Bếp",
		lost:             "2 cameras are offline",
		sunText([]sunHours{{11 * 60, 14 * 60}}, sunDays, "sun", noon): "Sun for about 2 more h",
		"Camera báo lỗi: login: mã lỗi 7":                             "The camera reported a problem: login: error code 7",
		"Front ${p0}":                                                 "Front ${p0}",
	} {
		if got := english(vietnamese); got != want {
			t.Errorf("%q became %q, want %q", vietnamese, got, want)
		}
	}
}

func TestLanguageFollowsThePerson(t *testing.T) {
	a := testApp(t)
	h := a.routes()
	send := func(method, path, body, cookie string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if cookie != "" {
			r.Header.Set("Cookie", cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	chosen := send("POST", "/api/language", `{"language":"en"}`, "")
	if chosen.Code != http.StatusNoContent || !strings.HasPrefix(chosen.Header().Get("Set-Cookie"), "bv_lang=en;") {
		t.Fatalf("got %d %q", chosen.Code, chosen.Header())
	}
	if got := send("GET", "/api/cameras", "", "bv_lang=en").Body.String(); !strings.Contains(got, "You need to sign in.") {
		t.Errorf("an error in English is %s", got)
	}
	if got := send("GET", "/api/cameras", "", "").Body.String(); !strings.Contains(got, "Bạn cần đăng nhập.") {
		t.Errorf("an error in Vietnamese is %s", got)
	}
	if got := send("GET", "/auth/nobody/start", "", "bv_lang=en").Body.String(); !strings.Contains(got, `<html lang="en">`) || !strings.Contains(got, "Sign in again") {
		t.Errorf("the sign-in page is %s", got)
	}
	if got := send("POST", "/api/language", `{"language":"xx"}`, ""); got.Code != http.StatusBadRequest {
		t.Errorf("an unknown language gave %d", got.Code)
	}

	a.store.putUser("google", "admin@example.com", viewer)
	u, err := a.store.signIn("google", "admin@example.com", "g-1", "Lan")
	if err != nil {
		t.Fatal(err)
	}
	token, _ := a.store.createSession(u.ID)
	if got := send("POST", "/api/language", `{"language":"en"}`, sessionCookie+"="+token); got.Code != http.StatusNoContent {
		t.Fatalf("signed in: got %d", got.Code)
	}
	if u, _ = a.store.userByID(u.ID); u.Language != "en" {
		t.Errorf("notifications would be in %q", u.Language)
	}

	// The iPhone app has no cookies of its own.
	r := httptest.NewRequest("POST", "/api/language", strings.NewReader(`{"language":"vi"}`))
	r.Header.Set("Authorization", "Bearer "+token)
	h.ServeHTTP(httptest.NewRecorder(), r)
	if u, _ = a.store.userByID(u.ID); u.Language != "vi" {
		t.Errorf("from the app, notifications would be in %q", u.Language)
	}
	page := send("GET", "/auth/nobody/start?lang=en", "", "")
	if !strings.HasPrefix(page.Header().Get("Set-Cookie"), "bv_lang=en;") || !strings.Contains(page.Body.String(), `<html lang="en">`) {
		t.Errorf("the app's sign-in page is %q %s", page.Header(), page.Body)
	}
}
