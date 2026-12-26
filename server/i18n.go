package main

import (
	_ "embed"
	"encoding/json"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// The server writes and stores Vietnamese. en.json holds the English for each text, with {0}, {1} where a name or a
// number goes, so an alert saved before someone chose English is translated as well. The page has its own web/en.json.

//go:embed en.json
var englishTexts []byte

const languageCookie = "bv_lang" // the page reads it too

type pattern struct {
	from *regexp.Regexp
	to   string
}

var translations = sync.OnceValues(func() (exact map[string]string, patterns []pattern) {
	if err := json.Unmarshal(englishTexts, &exact); err != nil {
		panic(err)
	}
	keys := slices.SortedFunc(maps.Keys(exact), func(a, b string) int { return len(b) - len(a) }) // the most exact first
	for _, key := range keys {
		if strings.Contains(key, "{0}") {
			patterns = append(patterns, pattern{regexp.MustCompile("^" + quotedSlot.ReplaceAllString(regexp.QuoteMeta(key), "(?P<p$1>.+)") + "$"),
				slot.ReplaceAllString(exact[key], "$${p$1}")})
		}
	}
	return exact, patterns
})

var quotedSlot, slot = regexp.MustCompile(`\\\{(\d)\\\}`), regexp.MustCompile(`\{(\d)\}`)

// english translates a text the server wrote. Anything else, such as a camera's own words, stays as it is.
func english(text string) string {
	exact, patterns := translations()
	if found, ok := exact[text]; ok {
		return found
	}
	for _, p := range patterns {
		if at := p.from.FindStringSubmatchIndex(text); at != nil {
			return string(p.from.ExpandString(nil, p.to, text, at))
		}
	}
	return text
}

func inLanguage(language, text string) string {
	if language == "en" {
		return english(text)
	}
	return text
}

func languageOf(r *http.Request) string {
	if c, err := r.Cookie(languageCookie); err == nil && c.Value == "en" {
		return "en"
	}
	return "vi"
}

// said translates a text for the reader of this answer. logRequests notes their language.
func said(w http.ResponseWriter, text string) string {
	if rec, ok := w.(*statusRecorder); ok {
		return inLanguage(rec.language, text)
	}
	return text
}

// setLanguageCookie is done by the server because Safari forgets a cookie set by the page after a week.
func setLanguageCookie(w http.ResponseWriter, language string) {
	http.SetCookie(w, &http.Cookie{Name: languageCookie, Value: language, Path: "/", Secure: true, SameSite: http.SameSiteLaxMode, MaxAge: 400 * 24 * 3600})
}

// putLanguage works before signing in too. For someone signed in it also sets the language of their notifications.
func (a *app) putLanguage(w http.ResponseWriter, r *http.Request) {
	var in struct{ Language string }
	if !readJSON(w, r, &in) {
		return
	}
	if in.Language != "vi" && in.Language != "en" {
		fail(w, r, badRequest("Dữ liệu gửi lên không hợp lệ."))
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if c, err := r.Cookie(sessionCookie); !ok && err == nil && http.NewCrossOriginProtection().Check(r) == nil {
		token, ok = c.Value, true
	}
	if ok {
		if u, err := a.store.sessionUser(hashToken(token)); err == nil {
			if err := a.store.setLanguage(u.ID, in.Language); err != nil {
				fail(w, r, err)
				return
			}
		}
	}
	setLanguageCookie(w, in.Language)
	w.WriteHeader(http.StatusNoContent)
}

func (s *store) setLanguage(id int64, language string) error {
	_, err := s.db.Exec(`UPDATE users SET language = $1 WHERE id = $2`, language, id)
	return err
}
