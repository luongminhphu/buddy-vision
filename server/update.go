package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// An admin updates the server from the app. The server only asks, by leaving an empty file: deploy/docker/updater.sh on the
// machine itself does the work, installs nothing but the main branch, and tells here how it goes.

const (
	updateSilence = 2 * time.Minute   // to begin with what was asked
	updateLimit   = 190 * time.Minute // the helper itself stops after 3 hours, which a Raspberry Pi may need to build one
	helperSilence = 3 * time.Hour     // it looks for a new version every hour
	releasesShown = 18                // this version and those before it; what is new in a later one is always told in full
)

// Tests replace it. ask is the only folder the server can write to.
var updateDir = "/update"

type updateState struct {
	Possible  bool     `json:"possible"` // false in Kubernetes, which has its own way
	Installed bool     `json:"installed"`
	Silent    bool     `json:"silent"`   // the helper stopped reporting
	Phase     string   `json:"phase"`    // "" | saving | asked | fetching | building | trying | restarting | done | failed
	Reason    string   `json:"reason"`   // why it failed, in words
	Progress  int64    `json:"progress"` // of the download, in percent; 0 when it isn't known
	At        int64    `json:"at"`
	Running   int64    `json:"running"` // when that version was written
	Latest    int64    `json:"latest"`
	CheckedAt int64    `json:"checkedAt"`
	Changes   []string `json:"changes"` // in the latest and not in the running one
	detail    string   // more about why it failed

	Version  string         `json:"version"`
	Next     string         `json:"next"`     // of the latest; the same number when nothing changed for the people who use it
	News     []releaseNotes `json:"news"`     // of the versions after this one
	Releases []releaseNotes `json:"releases"` // of this one and those before
}

var updateFailures = map[string]string{
	"backup":  "Chưa sao lưu được dữ liệu hiện tại, nên chưa cập nhật. Có thể ổ đĩa của máy chủ đã đầy.",
	"network": "Máy chủ chưa tải được bản mới. Hãy kiểm tra Internet rồi thử lại. Bản hiện tại vẫn chạy.",
	"changed": "Code trên máy chủ đã bị sửa tay nên không ghép được bản mới. Bản hiện tại vẫn chạy.",
	"build":   "Chưa dựng được bản mới. Bản hiện tại vẫn chạy.",
	"room":    "Ổ đĩa của máy chủ không đủ chỗ trống cho bản mới. Bản hiện tại vẫn chạy.",
	"back":    "Bản mới không chạy được, nên máy chủ đã tự quay lại bản cũ.",
	"down":    "Bản mới không chạy được, và chưa quay lại được bản cũ.",
	"stopped": "Việc cập nhật dừng giữa chừng. Hãy thử lại.",
	"kept":    "Hub phụ chưa cập nhật được, nên Hub này giữ bản cũ và vẫn chạy.",
	"silent":  "Hub phụ không trả lời trong lúc cập nhật, nên Hub này giữ bản cũ và vẫn chạy.",
	"second":  "Bản mới không chạy được trên Hub phụ, nên Hub này chạy lại bằng bản cũ.",
	"unheard": "Bộ cập nhật trên máy chủ không trả lời.",
}

// readFacts reads key=value lines. A key may come several times.
func readFacts(name string) map[string][]string {
	return factsIn(filepath.Join(updateDir, "state", name))
}

func factsIn(path string) map[string][]string {
	facts := map[string][]string{}
	raw, err := os.ReadFile(path)
	if err != nil {
		return facts
	}
	for line := range strings.Lines(string(raw)) {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			facts[key] = append(facts[key], value)
		}
	}
	return facts
}

func fact(facts map[string][]string, key string) string {
	if len(facts[key]) == 0 {
		return ""
	}
	return facts[key][0]
}

func factTime(text string) int64 {
	n, _ := strconv.ParseInt(text[strings.LastIndex(text, " ")+1:], 10, 64)
	return n
}

func readUpdate(now time.Time) updateState {
	asked, unasked := os.Stat(filepath.Join(updateDir, "ask", "update")) // before the status, which the helper writes before it takes this away
	status, versions := readFacts("status"), readFacts("versions")
	s := updateState{Possible: os.Getenv("KUBERNETES_SERVICE_HOST") == "", Installed: len(versions) > 0, Phase: fact(status, "phase"), Progress: factTime(fact(status, "progress")), At: factTime(fact(status, "at")),
		Running: factTime(fact(versions, "running")), Latest: factTime(fact(versions, "latest")), CheckedAt: factTime(fact(versions, "checked")), Changes: append([]string{}, versions["change"]...)}
	reason := fact(status, "reason")
	if unasked == nil {
		s.Phase, s.At = "asked", asked.ModTime().Unix()
		if now.Sub(asked.ModTime()) > updateSilence {
			s.Phase, reason = "failed", "unheard"
		}
	} else if s.running() && now.Sub(time.Unix(s.At, 0)) > updateLimit {
		s.Phase, reason = "failed", "stopped"
	}
	if s.Phase == "failed" {
		reason, missing, _ := strings.Cut(reason, " ")
		s.Reason = updateFailures[firstNonEmpty(reason, "stopped")]
		if reason == "room" {
			s.detail = "Còn thiếu " + missing + " MB."
		}
	}
	s.Silent = s.Installed && !s.running() && now.Sub(time.Unix(s.CheckedAt, 0)) > helperSilence
	return s
}

// knownReleases lists those of the latest version, which updater.sh takes from the repository. A helper from before 1.16.0 leaves none.
func knownReleases() []release {
	file, err := os.Open(filepath.Join(updateDir, "state", "releases"))
	if err != nil {
		return nil
	}
	defer file.Close()
	list, err := readReleases(file)
	if err != nil {
		slog.Error("release notes not read", "err", err)
		return nil
	}
	return newestFirst(list)
}

func (s updateState) running() bool {
	return slices.Contains([]string{"saving", "asked", "fetching", "building", "trying", "restarting"}, s.Phase)
}

func updateRefusal(message string) error {
	return apiError{http.StatusUnprocessableEntity, "update", message}
}

func (a *app) getUpdate(w http.ResponseWriter, r *request) error {
	s := a.updateNow()
	s.Reason = said(w, s.Reason)
	if s.detail != "" {
		s.Reason += " " + said(w, s.detail)
	}
	s.Version, s.News, s.Releases = appVersion, notesIn(w, nil), notesIn(w, releases[:min(len(releases), releasesShown)])
	if known := knownReleases(); len(known) > 0 {
		s.Next = known[0].Version
		s.News = notesIn(w, slices.DeleteFunc(known, func(r release) bool { return compareVersions(r.Version, appVersion) <= 0 }))
	}
	writeJSON(w, http.StatusOK, s)
	return nil
}

// updateNow also knows of the backup before the update, which this server makes itself.
func (a *app) updateNow() updateState {
	a.mu.Lock()
	saving := a.saving // first, since it ends when the helper has been asked
	a.mu.Unlock()
	s := readUpdate(time.Now())
	if saving.Phase != "" {
		s.Phase, s.Reason, s.detail, s.Progress, s.At = saving.Phase, saving.Reason, saving.detail, saving.Progress, saving.At
	}
	return s
}

func (a *app) saveBeforeUpdate(phase, reason string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.saving = updateState{Phase: phase, Reason: updateFailures[reason], At: time.Now().Unix()}
}

// startUpdate keeps the data of now first, in case the new version spoils something.
func (a *app) startUpdate(w http.ResponseWriter, r *request) error {
	s := a.updateNow()
	if !s.Installed {
		return updateRefusal("Máy chủ chưa có bộ cập nhật.")
	}
	if s.running() {
		return updateRefusal("Máy chủ đang cập nhật.")
	}
	a.mu.Lock()
	flashing, twice := a.upgrade != nil, a.saving.Phase == "saving"
	if !flashing && !twice {
		a.saving = updateState{Phase: "saving", At: time.Now().Unix()}
	}
	a.mu.Unlock()
	if flashing {
		return updateRefusal("Đang nâng cấp firmware một camera. Hãy chờ xong rồi làm tiếp.")
	}
	if twice {
		return updateRefusal("Máy chủ đang cập nhật.")
	}
	if canSaveBackups() {
		if err := a.saveBackup(context.WithoutCancel(r.Context()), "undo"); err != nil { // the page may be closed meanwhile
			slog.Error("backup before updating failed", "err", err)
			a.saveBeforeUpdate("failed", "backup")
			return updateRefusal(updateFailures["backup"])
		}
	}
	if a.updateSecond(r.Context()) {
		a.saveBeforeUpdate("asked", "")
		go a.followUpdate(context.WithoutCancel(r.Context())) // ends with the server
		w.WriteHeader(http.StatusAccepted)
		return nil
	}
	err := askHelper(w, "update")
	a.saveBeforeUpdate("", "")
	return err
}

func (a *app) checkUpdate(w http.ResponseWriter, r *request) error {
	return askHelper(w, "check")
}

func askHelper(w http.ResponseWriter, what string) error {
	if err := os.WriteFile(filepath.Join(updateDir, "ask", what), nil, 0o644); err != nil {
		slog.Error("update helper not asked", "err", err)
		return updateRefusal("Chưa gửi được yêu cầu tới bộ cập nhật trên máy chủ. Hãy cài lại bộ cập nhật.")
	}
	w.WriteHeader(http.StatusAccepted)
	return nil
}
