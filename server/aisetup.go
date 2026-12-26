package main

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	aioption "github.com/anthropics/anthropic-sdk-go/v2/option"
)

// The AI service can be set in .env or by an admin in the app. What was set in the app wins.

const defaultModel = "claude-opus-5-6"

var (
	aiKey   = regexp.MustCompile(`^[!-~]{20,500}$`)
	aiModel = regexp.MustCompile(`^[\w.:/@-]{1,100}$`)
)

// newAsker takes from the environment what is empty here. It returns nil without any key.
func newAsker(key, model string) *asker {
	if key == "" && os.Getenv("ANTHROPIC_API_KEY") == "" && os.Getenv("ANTHROPIC_AUTH_TOKEN") == "" {
		return nil
	}
	options := []aioption.RequestOption{aioption.WithRequestTimeout(askTimeout)}
	if key != "" {
		options = append(options, aioption.WithAPIKey(key))
	}
	return &asker{anthropic.NewClient(options...), firstNonEmpty(model, os.Getenv("BV_AI_MODEL"), defaultModel)}
}

// loadAI applies what is saved. A key that cannot be read leaves the environment's, so the cameras still start.
func (a *app) loadAI() {
	key, model, err := a.store.aiSetup()
	if err != nil {
		slog.Error("saved AI key not used", "err", err)
	}
	a.asker.Store(newAsker(key, model))
}

func (a *app) getAISetup(w http.ResponseWriter, r *request) error {
	key, _, err := a.store.aiSetup()
	if err != nil {
		slog.Error("saved AI key not read", "err", err)
	}
	k, out := a.asker.Load(), struct {
		Model  string `json:"model"`
		Source string `json:"source"` // app | server | "" without a key
		Ending string `json:"ending"` // to recognise the key; the key itself never leaves the server
	}{Model: defaultModel}
	if k != nil {
		out.Model, out.Source = k.model, "server"
		if key != "" {
			out.Source, out.Ending = "app", key[len(key)-4:]
		}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// putAISetup saves a model and a key once they have answered. An empty key keeps the one in use.
func (a *app) putAISetup(w http.ResponseWriter, r *request) error {
	var in struct{ Key, Model string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	in.Key, in.Model = strings.TrimSpace(in.Key), strings.TrimSpace(in.Model)
	if in.Key != "" && !aiKey.MatchString(in.Key) || !aiModel.MatchString(in.Model) {
		return badRequest("API key hoặc tên model không hợp lệ. Hãy sao chép lại API key.")
	}
	if in.Key == "" {
		var err error
		if in.Key, _, err = a.store.aiSetup(); err != nil {
			return apiError{http.StatusUnprocessableEntity, "no_ai", "Không đọc được API key đã lưu. Hãy nhập lại."}
		}
	}
	k := newAsker(in.Key, in.Model)
	if k == nil {
		return badRequest("Hãy nhập API key.")
	}
	if _, err := k.ask(r.Context(), askSystem, "This is a connection test without pictures. Answer with the word ok and the state yes.", time.Now(), nil); err != nil {
		slog.Warn("AI setup refused", "model", in.Model, "err", err)
		return aiRefusal(err)
	}
	if err := a.store.saveAISetup(in.Key, in.Model); err != nil {
		return err
	}
	a.asker.Store(k)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func aiRefusal(err error) error {
	message := "Dịch vụ AI chưa trả lời được yêu cầu thử. Hãy kiểm tra Internet của máy chủ rồi thử lại."
	var status aiStatus
	if errors.As(err, &status) {
		switch status {
		case http.StatusUnauthorized, http.StatusForbidden:
			message = "Dịch vụ AI không nhận API key này. Hãy kiểm tra lại API key."
		case http.StatusNotFound:
			message = "API key này không dùng được model đã chọn. Hãy chọn model khác."
		case http.StatusBadRequest, http.StatusPaymentRequired:
			message = "Dịch vụ AI từ chối yêu cầu thử. Hãy kiểm tra số dư tài khoản hoặc chọn model khác."
		default:
			message = "Dịch vụ AI đang bận. Hãy thử lại sau ít phút."
		}
	}
	return apiError{http.StatusUnprocessableEntity, "ai_setup", message}
}

// removeAISetup goes back to the server's own configuration, or to no AI.
func (a *app) removeAISetup(w http.ResponseWriter, r *request) error {
	if err := a.store.removeAISetup(); err != nil {
		return err
	}
	a.asker.Store(newAsker("", ""))
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *store) aiSetup() (key, model string, err error) {
	var sealed []byte
	err = s.db.QueryRow(`SELECT key_enc, model FROM ai`).Scan(&sealed, &model)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil || sealed == nil {
		return "", model, err
	}
	raw, err := s.open(sealed)
	return string(raw), model, err
}

func (s *store) saveAISetup(key, model string) error {
	var sealed []byte // stays NULL while the key comes from the environment
	if key != "" {
		sealed = s.seal([]byte(key))
	}
	_, err := s.db.Exec(`INSERT INTO ai (id, key_enc, model) VALUES (1, $1, $2) ON CONFLICT (id) DO UPDATE SET key_enc = excluded.key_enc, model = excluded.model`, sealed, model)
	return err
}

func (s *store) removeAISetup() error {
	_, err := s.db.Exec(`DELETE FROM ai`)
	return err
}
