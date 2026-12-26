package main

import (
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
)

// Camera pictures go to an AI service only after a person has agreed to it by name. What the server asks by itself,
// such as whether a door is open, needs an admin who has agreed.

// receiver is where pictures go, in words the person can judge.
func receiver() string {
	if u, err := url.Parse(os.Getenv("ANTHROPIC_BASE_URL")); err == nil && u.Hostname() != "" && u.Hostname() != "api.anthropic.com" {
		return u.Hostname()
	}
	return "Anthropic (Claude)"
}

func (a *app) consented(r *request) error {
	if a.asker.Load() == nil {
		return errNoAI
	}
	if !r.user.AIAllowed {
		return apiError{http.StatusForbidden, "ai_consent", "Để làm việc này, máy chủ của bạn gửi hình từ camera và câu hỏi tới " + receiver() + ". Trong hình có thể có người trong nhà. Bạn đổi ý lúc nào cũng được trong Cài đặt."}
	}
	return nil
}

// useAI is for what a person asks for with a tap.
func (a *app) useAI(r *request) error {
	if err := a.consented(r); err != nil {
		return err
	}
	return a.auth.mayAsk(r.user.ID)
}

// mayLook is for what the server asks by itself.
func (a *app) mayLook() bool {
	if a.asker.Load() == nil {
		return false
	}
	ok, err := a.store.adminAllowsAI()
	if err != nil {
		slog.Error("AI consent", "err", err)
	}
	return ok
}

func (a *app) putConsent(w http.ResponseWriter, r *request) error {
	var in struct{ Allowed bool }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if err := a.store.setAIAllowed(r.user.ID, in.Allowed); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// deleteMe removes the person who asks, with their sessions, phones and arrangement.
func (a *app) deleteMe(w http.ResponseWriter, r *request) error {
	if a.protected(r.user) {
		return apiError{http.StatusForbidden, "forbidden", "Tài khoản này được đặt trong BV_ADMINS trên máy chủ. Hãy xoá nó khỏi BV_ADMINS và khởi động lại máy chủ, rồi bấm xoá lần nữa."}
	}
	if err := a.store.deleteUser(r.user.ID); err != nil {
		return err
	}
	setSessionCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *store) adminAllowsAI() (ok bool, err error) {
	err = s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM users WHERE ai_allowed AND role = 'admin')`).Scan(&ok)
	return ok, err
}

func (s *store) setAIAllowed(id int64, on bool) error {
	_, err := s.db.Exec(`UPDATE users SET ai_allowed = $1 WHERE id = $2`, on, id)
	return err
}

// asksAI tells whether a reminder sends pictures. Routes do without, by time alone.
func (w watch) asksAI() bool {
	return w.looks() || slices.Contains([]string{"delivery", "laundry"}, w.Kind)
}
