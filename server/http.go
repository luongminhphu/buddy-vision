package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

type app struct {
	store       *store
	pair        *pair // the other hub, if there is one
	auth        *auth
	live        *liveManager
	atOnce      atOnce // the flows that switch before the database is asked, see atonce.go
	providersMu sync.Mutex
	providers   []*provider            // set up with Google and Microsoft
	asker       atomic.Pointer[asker]  // nil when no AI is set up; an admin can change it while others use it
	push        *pusher                // nil only in tests
	mail        atomic.Pointer[mailer] // where alerts and sign-in codes are sent from; nil for none
	envMail     *mailer                // the one in the environment
	public      string                 // the address of the app
	passkeys    *webauthn.WebAuthn     // nil when the address can't have them
	admins      []string               // "provider:principal" from BV_ADMINS

	shrinking chan struct{} // limits how many ffmpeg run at once
	people    peopleWatch
	facing    sync.Map // cameras where bv-face is looking
	openFaces func(context.Context) (func([]byte) ([]face, error), func(), error)
	learning  chan struct{} // held by whoever works out sun hours, and guards learned
	learned   map[string]sunView

	mu           sync.Mutex
	conns        map[string]cachedConn
	address      homeAddress // has its own locks
	https        httpsDoor   // and so has this
	sendMail     func(to, code, language string) error
	channelNews  map[string]channelNews // the last message to each alert channel
	missed       map[string]int         // failed health checks in a row, by camera
	lookbacks    lookbacks
	rain         map[int64]*rainWatch // washing left outside, by watch
	silent       map[string]string    // why a camera reports no events, by camera
	shots        map[string]*shot     // latest picture, by camera and size
	monitor      monitor
	nodes        nodes
	children     childWatch
	upgrade      *upgrade    // the camera getting new firmware, nil when none is
	saving       updateState // the backup before an update: only its phase, reason and time
	backups      sync.Mutex  // held while one is made on the disk
	backupFailed bool        // the last nightly one
	restoring    sync.Mutex
	sending      sync.Mutex // held while backups go to the clouds
	xiaomi       xiaomiBridge
	imou         imouToken
	tapo         sync.Map      // camera id -> *tapoLink
	lastSeen     sync.Map      // [camera, kind of event] -> time.Time
	lenses       chan struct{} // wakes watchCovers
	restart      func()        // ends the server, which its supervisor starts again
	seen         sync.Map      // when each session last asked for something, for getPresence
}

type cachedConn struct {
	conn    *onvifConn
	expires time.Time
}

type request struct {
	*http.Request
	user    user
	session string // hash of the bearer token
	scope   scope  // the cameras this person may see
}

type handler func(http.ResponseWriter, *request) error

// learns is for what changes a flow, a gadget or a sensor. The memory has it before the answer goes out, which stays in
// the server's buffer until the handler returns.
func (a *app) learns(change handler) handler {
	return func(w http.ResponseWriter, r *request) error {
		defer a.relearn()
		return change(w, r)
	}
}

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := a.store.db.PingContext(r.Context()); err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		}
	})
	mux.HandleFunc("GET /api/info", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"providers": a.signIns()})
	})
	mux.HandleFunc("GET /auth/{provider}/start", a.startLogin)
	mux.HandleFunc("GET /auth/{provider}/callback", a.finishProvider)
	mux.HandleFunc("POST /auth/code", a.checkCode)
	mux.HandleFunc("POST /auth/passkey/check", a.checkPasskey)
	mux.HandleFunc("POST /auth/email/send", a.sendEmailCode)
	mux.HandleFunc("POST /auth/email/code", a.checkEmailCode)
	mux.HandleFunc("POST /api/session", a.createSession)
	mux.HandleFunc("POST /api/language", a.putLanguage)
	mux.HandleFunc("GET /live/{ticket}/{file}", a.serveLive) // the ticket is the permission
	diagnose := a.diagnose()                                 // asks for a key of its own
	mux.HandleFunc("POST /mcp", diagnose)
	mux.HandleFunc("GET /mcp", diagnose)
	mux.HandleFunc("POST /mcp/step", a.diagnosisStep)
	mux.HandleFunc("GET /spoke/{code}", a.spokePage) // the code in the link, or the spoke's key, is the permission
	mux.HandleFunc("GET /spoke/{code}/install.sh", a.spokeScript)
	mux.HandleFunc("GET /spoke/{code}/raspberry-pi", a.spokeCard)
	mux.HandleFunc("GET /spoke/{code}/{target}", a.spokeDownload)
	mux.HandleFunc("GET /spoke-program/{target}", a.spokeUpdate)
	mux.HandleFunc("POST /spoke/join", a.joinSpoke)
	mux.HandleFunc("GET /spoke/link", a.linkSpoke)
	mux.HandleFunc("GET /hub/state", a.hubState)
	mux.HandleFunc("GET /hub/{code}/install.sh", a.secondScript) // as with a spoke
	mux.HandleFunc("POST /hub/join", a.joinPair)
	mux.HandleFunc("GET /hub/link", a.linkPair)
	mux.HandleFunc("POST /imou/{key}", a.hookImou) // the key is the permission
	mux.HandleFunc("GET /imou/{key}", a.hookImou)
	mux.Handle("GET /", webUI())

	// Everything else names the lowest role that may call it.
	for _, rt := range []struct {
		pattern string
		min     role
		h       handler
	}{
		{"GET /api/session", viewer, a.getSession},
		{"DELETE /api/session", viewer, a.deleteSession},
		{"DELETE /api/me", viewer, a.deleteMe},
		{"GET /api/me/passkeys", viewer, a.listPasskeys},
		{"POST /api/me/passkeys/start", viewer, a.startPasskey},
		{"POST /api/me/passkeys", viewer, a.addPasskey},
		{"DELETE /api/me/passkeys/{id}", viewer, a.removePasskey},
		{"PUT /api/ai-consent", viewer, a.putConsent},
		{"GET /api/cameras", viewer, a.listCameras},
		{"GET /api/cameras/{id}", viewer, a.getCamera},
		{"GET /api/cameras/{id}/snapshot", viewer, a.getSnapshot},
		{"GET /api/cameras/{id}/sun", viewer, a.getSun},
		{"GET /api/weather", viewer, a.listSpots},
		{"PUT /api/cameras/{id}/sun", admin, a.setSun},
		{"POST /api/cameras/{id}/live", viewer, a.startLive},
		{"POST /api/cameras/{id}/warm", viewer, a.warmLive},
		{"GET /api/cameras/{id}/recordings", viewer, a.listRecordings},
		{"POST /api/cameras/{id}/playback", viewer, a.startPlayback},
		{"GET /api/events", viewer, a.listEvents},
		{"GET /api/events/{id}/picture", viewer, a.getEventPicture},
		{"GET /api/map", viewer, a.getMap},
		{"GET /api/scans/{id}", viewer, a.getScan},
		{"GET /api/subjects", viewer, a.listSubjects},
		{"GET /api/children", viewer, a.listChildren},
		{"GET /api/sightings/{id}/picture", viewer, a.getSightingPicture},
		{"GET /api/places", viewer, a.listPlaces},
		{"GET /api/homes", viewer, a.listHomes},
		{"GET /api/rhythm", viewer, a.listRhythm},
		{"PUT /api/rhythm", viewer, a.putRhythm}, // each person's own
		{"DELETE /api/rhythm", viewer, a.removeRhythm},
		{"GET /api/gadgets", viewer, a.listGadgets},
		{"GET /api/questions", viewer, a.listQuestions},
		{"GET /api/watches", viewer, a.listWatches},
		{"GET /api/alerts", viewer, a.listAlerts},
		{"POST /api/alerts/{id}/take", viewer, a.takeAlert},
		{"DELETE /api/alerts/{id}/take", viewer, a.releaseAlert},
		{"POST /api/devices", viewer, a.addDevice},
		{"POST /api/browsers", viewer, a.addBrowser},
		{"DELETE /api/browsers", viewer, a.removeBrowser},
		{"GET /api/layout", viewer, a.getLayout},
		{"PUT /api/layout", viewer, a.putLayout}, // each person's own

		{"PUT /api/cameras/{id}/privacy", operator, a.putPrivacy},
		{"DELETE /api/cameras/{id}/privacy", operator, a.removePrivacy},
		{"POST /api/cameras/{id}/move", operator, a.moveCamera},
		{"GET /api/cameras/{id}/presets", operator, a.listPresets},
		{"POST /api/cameras/{id}/presets/goto", operator, a.gotoPreset},
		{"GET /api/cameras/{id}/options", operator, a.listOptions},
		{"PUT /api/cameras/{id}/options", operator, a.setOption},
		{"POST /api/gadgets/{id}/switch", operator, a.pressGadget}, // a lock asks for an admin
		{"GET /api/counter", operator, a.getCounter},
		{"POST /api/counter/{id}/done", operator, a.endCard},
		{"POST /api/counter/checkin", operator, a.checkIn},
		{"POST /api/customers", operator, a.saveCustomer},
		{"PUT /api/customers/{id}", operator, a.saveCustomer},
		{"DELETE /api/customers/{id}", operator, a.removeCustomer},
		{"POST /api/customers/{id}/faces", operator, a.addFace},
		{"DELETE /api/customers/{id}/faces", operator, a.removeFaces},
		{"GET /api/people", viewer, a.listPeople},
		{"GET /api/people/pictures/{id}", viewer, a.getPersonPicture},
		{"PUT /api/people", admin, a.putPeople},
		{"PUT /api/people/{group}", operator, a.namePerson},
		{"DELETE /api/people/{group}", operator, a.removePeople},
		{"POST /api/subjects/{id}/faces", operator, a.addSubjectFace},
		{"DELETE /api/subjects/{id}/faces", operator, a.removeSubjectFaces},
		{"PUT /api/subjects/{id}/me", admin, a.putMe},
		{"DELETE /api/subjects/{id}/me", admin, a.removeMe},
		{"POST /api/subjects", operator, a.saveSubject},
		{"PUT /api/subjects/{id}", operator, a.saveSubject},
		{"PUT /api/events/{id}/labels/{subject}", operator, a.setLabel},
		{"DELETE /api/events/{id}/labels/{subject}", operator, a.setLabel},
		{"POST /api/sightings/{id}", operator, a.answerSighting},
		// Every question costs AI usage, so viewers only read the answers.
		{"POST /api/ask", operator, a.askOnce},
		{"POST /api/questions/{id}/refresh", operator, a.refreshQuestion},
		{"POST /api/cameras/{id}/lookback", operator, a.startLookback},
		{"GET /api/lookbacks/{id}", operator, a.getLookback},
		{"GET /api/lookbacks/{id}/pictures/{name}", operator, a.getLookbackPicture},
		{"DELETE /api/lookbacks/{id}", operator, a.stopLookback},

		{"POST /api/cameras", admin, a.saveCamera},
		{"POST /api/cameras/label", admin, a.addByLabel},
		{"PUT /api/cameras/{id}", admin, a.saveCamera},
		{"DELETE /api/cameras/{id}", admin, a.removeCamera},
		{"PUT /api/cameras/environments", admin, a.putEnvironments},
		{"PUT /api/cameras/places", admin, a.putCameraPlaces},
		{"PUT /api/cameras/{id}/place", admin, a.putCameraPlace},
		{"POST /api/children", admin, a.saveChild},
		{"DELETE /api/children/{id}", admin, a.removeChild},
		{"DELETE /api/subjects/{id}", admin, a.removeSubject},
		{"PUT /api/homes/rules", admin, a.putRules},
		{"PUT /api/homes/{id}/rules", admin, a.putRules},
		{"DELETE /api/homes/{id}/rules", admin, a.removeRules},
		{"GET /api/gadgets/found", admin, a.findGadgets},
		{"POST /api/gadgets", admin, a.learns(a.saveGadget)},
		{"PUT /api/gadgets/{id}", admin, a.learns(a.saveGadget)},
		{"DELETE /api/gadgets/{id}", admin, a.learns(a.removeGadget)},
		{"POST /api/places", admin, a.savePlace},
		{"PUT /api/places/{id}", admin, a.savePlace},
		{"DELETE /api/places/{id}", admin, a.removePlace},
		{"PUT /api/users/{id}/access", admin, a.putAccess},
		{"POST /api/discover", admin, a.discover},
		{"GET /api/nodes", admin, a.listNodes},
		{"GET /api/nodes/{id}/history", admin, a.nodeHistory},
		{"PUT /api/nodes/updates", admin, a.putUpdates},
		{"POST /api/nodes/{id}/update", admin, a.updateSpoke},
		{"POST /api/nodes/{id}/system", admin, a.updateSpoke},
		{"POST /api/nodes/{id}/finder", admin, a.retryFinder},
		{"POST /api/nodes/{id}/setup", admin, a.pushSetup},
		{"GET /api/nodes/{id}/devices", admin, a.nodeDevices},
		{"POST /api/nodes/{id}/numbers", admin, a.nodeNumbers},
		{"GET /api/gateways", admin, a.listGateways},
		{"PUT /api/nodes/{id}/gateway", admin, a.putGateway},
		{"GET /api/nodes/{id}/gateway/found", admin, a.findJoinable},
		{"POST /api/nodes/{id}/gateway/join", admin, a.joinGateway},
		{"POST /api/nodes/{id}/matter", admin, a.addMatter},
		{"POST /api/nodes/{id}/matter/remove", admin, a.removeMatter},
		{"PUT /api/zigbee", admin, a.putZigbee},
		{"PUT /api/zigbee/pairing", admin, a.pairZigbee},
		{"POST /api/zigbee/remove", admin, a.removeZigbee},
		{"POST /api/sensors", admin, a.learns(a.saveSensor)},
		{"PUT /api/sensors/{id}", admin, a.learns(a.saveSensor)},
		{"DELETE /api/sensors/{id}", admin, a.learns(a.removeSensor)},
		{"GET /api/second", admin, a.getSecond},
		{"POST /api/second", admin, a.addSecond},
		{"DELETE /api/second", admin, a.removeSecond},
		{"POST /api/second/switch", admin, a.switchHubs},
		{"GET /api/spokes", admin, a.listSpokes},
		{"POST /api/spokes", admin, a.addSpoke},
		{"PUT /api/spokes/{id}", admin, a.renameSpoke},
		{"POST /api/spokes/{id}/link", admin, a.renewSpoke},
		{"DELETE /api/spokes/{id}", admin, a.removeSpoke},
		{"POST /api/spokes/{id}/lock", admin, a.lockSpoke},
		{"DELETE /api/spokes/{id}/lock", admin, a.unlockSpoke},
		{"GET /api/firmware", admin, a.listFirmware},
		{"GET /api/firmware/upgrades", admin, a.listUpgrades},
		{"POST /api/cameras/{id}/firmware", admin, a.upgradeOnline},
		{"PUT /api/cameras/{id}/firmware", admin, a.uploadFirmware},
		{"GET /api/ai", admin, a.getAISetup},
		{"PUT /api/ai", admin, a.putAISetup},
		{"GET /api/chip", admin, a.getChip},
		{"POST /api/chip/try", admin, a.retryChip},
		{"DELETE /api/ai", admin, a.removeAISetup},
		{"GET /api/channels", admin, a.getChannels},
		{"PUT /api/channels/{kind}", admin, a.putChannel},
		{"POST /api/channels/{kind}/test", admin, a.tryChannel},
		{"DELETE /api/channels/{kind}", admin, a.removeChannel},
		{"PUT /api/mail", admin, a.putMail},
		{"DELETE /api/mail", admin, a.removeMail},
		{"GET /api/address", admin, a.getAddress},
		{"PUT /api/address", admin, a.putAddress},
		{"GET /api/backups", admin, a.listBackups},
		{"POST /api/backups", admin, a.makeBackup},
		{"PUT /api/backups/plan", admin, a.putBackupPlan},
		{"POST /api/backups/download", admin, a.downloadBackup},
		{"POST /api/backups/restore", admin, a.restoreFile},
		{"POST /api/backups/saved/{name}/restore", admin, a.restoreSaved},
		{"GET /api/backups/clouds", admin, a.listClouds},
		{"POST /api/backups/clouds", admin, a.sendCloudsNow},
		{"PUT /api/backups/clouds/password", admin, a.putCloudPassword},
		{"POST /api/backups/clouds/{kind}/connect", admin, a.connectCloud},
		{"DELETE /api/backups/clouds/{kind}", admin, a.removeCloud},
		{"GET /api/backups/clouds/{kind}/files", admin, a.listCloudFiles},
		{"POST /api/backups/clouds/{kind}/restore", admin, a.restoreCloud},
		{"GET /api/problems", admin, a.listProblems},
		{"GET /api/signin", admin, a.listSignIns},
		{"POST /api/signin/{provider}/try", admin, a.trySignIn},
		{"DELETE /api/signin/{provider}", admin, a.removeSignIn},
		{"DELETE /api/address", admin, a.removeAddressToken},
		{"POST /api/address/https", admin, a.retryCertificate},
		{"GET /api/imou", admin, a.getImou},
		{"PUT /api/imou", admin, a.putImou},
		{"DELETE /api/imou", admin, a.removeImou},
		{"POST /api/imou/check", admin, a.checkImou},
		{"PUT /api/imou/cameras", admin, a.putImouCamera},
		{"PUT /api/cameras/{id}/tapo", admin, a.putTapo},
		{"GET /api/xiaomi", admin, a.listXiaomi},
		{"POST /api/xiaomi/login", admin, a.loginXiaomi},
		{"DELETE /api/xiaomi/{account}", admin, a.removeXiaomi},
		{"POST /api/xiaomi/cameras", admin, a.addXiaomi},
		{"GET /api/update", admin, a.getUpdate},
		{"POST /api/update", admin, a.startUpdate},
		{"POST /api/update/check", admin, a.checkUpdate},
		{"GET /api/diagnosis", admin, a.getDiagnosis},
		{"PUT /api/diagnosis", admin, a.putDiagnosis},
		{"DELETE /api/diagnosis", admin, a.removeDiagnosis},
		{"GET /api/brands", admin, a.listBrands},
		{"PUT /api/map", admin, a.putMap},
		{"POST /api/scans", admin, a.addScan},
		{"POST /api/questions", admin, a.addQuestion},
		{"DELETE /api/questions/{id}", admin, a.removeQuestion},
		{"GET /api/automations", admin, a.listAutomations},
		{"GET /api/menu", viewer, a.listMenu},
		{"POST /api/automations", admin, a.learns(a.saveAutomation)},
		{"PUT /api/automations/{id}", admin, a.learns(a.saveAutomation)},
		{"DELETE /api/automations/{id}", admin, a.learns(a.removeAutomation)},
		{"PUT /api/automations/{id}/skips", operator, a.learns(a.skipAutomation)},
		{"POST /api/automations/try", admin, a.tryAutomation},
		{"POST /api/automations/draft", admin, a.draftAutomation},
		{"POST /api/automations/{id}/run", admin, a.testAutomation},
		{"GET /api/automations/{id}/runs", admin, a.listRuns},
		{"GET /api/automations/{id}/seen", admin, a.getArrivalDay},
		{"POST /api/watches", admin, a.saveWatch},
		{"PUT /api/watches/{id}", admin, a.saveWatch},
		{"DELETE /api/watches/{id}", admin, a.removeWatch},
		{"GET /api/users", admin, a.listUsers},
		{"GET /api/monitor", admin, a.getMonitor},
		{"PUT /api/cameras/{id}/snmp", admin, a.putSNMP},
		{"DELETE /api/cameras/{id}/snmp", admin, a.removeSNMP},
		{"GET /api/router", admin, a.getRouter},
		{"PUT /api/router", admin, a.putRouter},
		{"POST /api/router/test", admin, a.checkRouter},
		{"DELETE /api/router", admin, a.removeRouter},
		{"GET /api/capabilities", admin, a.listCapabilities},
		{"GET /api/flows", admin, a.getFlows},
		{"PUT /api/flows", admin, a.putFlows},
		{"DELETE /api/flows", admin, a.removeFlows},
		{"GET /api/presence", admin, a.getPresence},
		{"GET /api/activity", admin, a.listActivity},
		{"POST /api/users", admin, a.addUser},
		{"PUT /api/users/{id}", admin, a.changeUser},
		{"DELETE /api/users/{id}", admin, a.changeUser},
		{"POST /api/users/{id}/reset-mfa", admin, a.changeUser},
	} {
		mux.HandleFunc(rt.pattern, a.require(rt.min, rt.h))
	}
	return logRequests(mux)
}

func (a *app) require(min role, h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if c, err := r.Cookie(sessionCookie); !ok && err == nil {
			// A browser sends the cookie by itself, so other sites must not be able to use it.
			if err := new(http.CrossOriginProtection).Check(r); err != nil {
				writeError(w, http.StatusForbidden, "forbidden", "Yêu cầu đến từ một trang khác.")
				return
			}
			token, ok = c.Value, true
		}
		if !ok {
			writeError(w, http.StatusUnauthorized, "signed_out", "Bạn cần đăng nhập.")
			return
		}
		session := hashToken(token)
		u, err := a.store.sessionUser(session)
		if errors.Is(err, errNotFound) {
			writeError(w, http.StatusUnauthorized, "signed_out", "Phiên đăng nhập đã hết hạn. Hãy đăng nhập lại.")
			return
		}
		if err != nil {
			fail(w, r, err)
			return
		}
		a.seen.Store(session, time.Now())
		if !u.Role.allows(min) {
			slog.Warn("forbidden", "user", u.ID, "role", u.Role, "method", r.Method, "path", r.URL.Path)
			writeError(w, http.StatusForbidden, "forbidden", "Vai trò của bạn không được làm việc này.")
			return
		}
		sees, err := a.store.scopeOf(u)
		if err != nil {
			fail(w, r, err)
			return
		}
		// One gate for every route about one camera.
		if strings.Contains(r.Pattern, " /api/cameras/{id}") && !sees.sees(r.PathValue("id")) {
			fail(w, r, errNotFound)
			return
		}
		limit := 30 * time.Second
		if strings.HasPrefix(r.URL.Path, "/api/ask") || strings.HasPrefix(r.URL.Path, "/api/automations/") || strings.HasPrefix(r.URL.Path, "/api/questions") || r.URL.Path == "/api/ai" || r.URL.Path == "/api/address" || r.URL.Path == "/api/mail" || strings.HasPrefix(r.URL.Path, "/api/xiaomi") || strings.HasPrefix(r.URL.Path, "/api/imou") || strings.HasPrefix(r.URL.Path, "/api/channels") {
			limit = askTimeout
		} else if strings.HasPrefix(r.URL.Path, "/api/backups") || r.URL.Path == "/api/update" {
			limit = 2 * backupWait
		}
		ctx, cancel := context.WithTimeout(r.Context(), limit)
		defer cancel()
		kept, about := deeds[r.Pattern] != "", ""
		if kept {
			about = a.aboutOf(r)
		}
		if err := h(w, &request{r.WithContext(ctx), u, session, sees}); err != nil {
			fail(w, r, err)
			return
		}
		if kept {
			a.store.did(u.ID, r.Pattern, about, time.Now())
		}
		if r.Method != http.MethodGet {
			slog.Info("audit", "user", u.ID, "role", u.Role, "method", r.Method, "path", r.URL.Path)
		}
	}
}

// Live segments and moves come many times a second, so only slow or failed requests are logged.
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started, rec := time.Now(), &statusRecorder{ResponseWriter: w, status: http.StatusOK, language: languageOf(r)}
		limit := int64(2 << 20) // the largest honest body is the house map
		if r.URL.Path == "/api/scans" {
			limit = maxScanSize
		} else if r.URL.Path == "/api/backups/restore" {
			limit = maxBackupSize
		} else if r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/cameras/") && strings.HasSuffix(r.URL.Path, "/firmware") {
			limit = maxFirmwareSize
		}
		r.Body = http.MaxBytesReader(rec, r.Body, limit)
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		next.ServeHTTP(rec, r)
		took := time.Since(started)
		noted.request(r.Pattern, rec.status, took)
		if rec.status >= 500 || took > 5*time.Second && !strings.HasSuffix(r.URL.Path, "/now.mp4") {
			// r.Pattern, not the path: a live path holds a ticket.
			slog.Warn("request", "route", r.Pattern, "status", rec.status, "ms", took.Milliseconds())
		}
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status   int
	language string
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Unwrap lets the live stream send each frame at once.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

type apiError struct {
	status        int
	code, message string
}

func (e apiError) Error() string { return e.message }

func badRequest(message string) error {
	return apiError{http.StatusBadRequest, "invalid", message}
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	var known apiError
	var fault cameraFault
	switch {
	case r.Context().Err() != nil && errors.Is(err, context.Canceled):
		w.WriteHeader(499) // the page was closed or loaded again: nobody reads this, and nothing failed
	case errors.As(err, &known):
		writeError(w, known.status, known.code, known.message)
	case errors.Is(err, errNotFound):
		writeError(w, http.StatusNotFound, "not_found", "Không tìm thấy mục này. Có thể nó đã bị xoá.")
	case errors.Is(err, errInvalidValue):
		writeError(w, http.StatusBadRequest, "invalid", "Camera không nhận giá trị này.")
	case errors.Is(err, errCameraAuth):
		writeError(w, http.StatusBadGateway, "camera_auth", "Camera từ chối tên đăng nhập hoặc mật khẩu. Hãy kiểm tra tài khoản ONVIF trên camera.")
	case errors.Is(err, errSpokeAway):
		writeError(w, http.StatusBadGateway, "spoke_away", "Nhà này đang mất kết nối với máy chủ. Hãy kiểm tra máy chạy Spoke ở đó còn bật và còn mạng không.")
	case errors.Is(err, errCameraUnreachable), errors.Is(err, context.DeadlineExceeded):
		slog.Info("camera unreachable", "route", r.Pattern, "err", err)
		writeError(w, http.StatusBadGateway, "camera_unreachable", "Không kết nối được tới camera. Hãy kiểm tra nguồn, mạng và địa chỉ.")
	case errors.Is(err, errNotONVIF):
		writeError(w, http.StatusBadGateway, "not_onvif", "Thiết bị ở địa chỉ này chưa bật ONVIF. Hãy xem hướng dẫn theo hãng.")
	case errors.Is(err, errNoVideo):
		writeError(w, http.StatusUnprocessableEntity, "no_video", "Có thiết bị ở địa chỉ này nhưng chưa thấy đường hình. Hãy bật RTSP trên camera, hoặc nhập cả địa chỉ rtsp:// theo hướng dẫn của hãng.")
	case errors.Is(err, errUnsupported):
		writeError(w, http.StatusUnprocessableEntity, "unsupported", "Camera không hỗ trợ chức năng này.")
	case errors.As(err, &fault):
		slog.Info("camera fault", "route", r.Pattern, "err", err)
		writeError(w, http.StatusBadGateway, "camera_fault", "Camera báo lỗi: "+fault.Reason)
	default:
		slog.Error("request failed", "route", r.Pattern, "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "Máy chủ gặp lỗi. Hãy thử lại sau.")
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"code": code, "message": said(w, message)})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10)).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid", "Dữ liệu gửi lên không hợp lệ.")
		return false
	}
	return true
}

func (a *app) getSession(w http.ResponseWriter, r *request) error {
	ai := ""
	if a.asker.Load() != nil {
		ai = receiver()
	}
	key, phones := "", false
	if a.push != nil {
		key, phones = a.push.web.public, a.push.apple != nil
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": r.user, "ai": ai, "pushKey": key, "push": phones})
	return nil
}

func (a *app) deleteSession(w http.ResponseWriter, r *request) error {
	if err := a.store.deleteSession(r.session); err != nil {
		return err
	}
	setSessionCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// conn returns an opened camera, reused for a few minutes so that moves feel immediate.
func (a *app) conn(ctx context.Context, id string) (*onvifConn, error) {
	a.mu.Lock()
	cached, ok := a.conns[id]
	if a.upgrade != nil && a.upgrade.CameraID == id {
		a.mu.Unlock()
		return nil, errUpgrading
	}
	late := ok && time.Now().After(cached.expires)
	if late && time.Since(cached.expires) < connLife {
		// Opening takes five questions, so whoever comes now uses the old one while the next is prepared.
		late = false
		a.conns[id] = cachedConn{cached.conn, time.Now().Add(time.Minute)} // one at a time
		go func() {
			defer spoke.Caught()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := a.open(ctx, id); err != nil {
				a.lose(id, err) // the next one asks the camera itself, and hears what is wrong
			}
		}()
	}
	a.mu.Unlock()
	if ok && !late {
		return cached.conn, nil
	}
	return a.open(ctx, id)
}

const connLife = 5 * time.Minute

func (a *app) open(ctx context.Context, id string) (*onvifConn, error) {
	cam, err := a.store.camera(id)
	if err != nil {
		return nil, err
	}
	if cam.MAC != "" {
		if err := cam.reach(ctx); err != nil { // before the password goes out
			return nil, err
		}
	}
	conn, err := openCamera(ctx, cam)
	if err != nil {
		return nil, err
	}
	if conn.more, err = a.imouOptions(id); err != nil {
		return nil, err
	}
	if conn.cloud, err = a.imouRecordings(id); err != nil {
		return nil, err
	}
	if !conn.rtsp {
		if conn.tapo, err = a.tapoLink(conn); err != nil {
			return nil, err
		}
	}
	if cam.MAC == "" {
		a.remember(cam)
	}
	a.keep(conn)
	return conn, nil
}

func (a *app) keep(conn *onvifConn) {
	a.mu.Lock()
	defer a.mu.Unlock()
	conn.hidden = func() error { return a.hidden(conn.cam.ID) }
	a.conns[conn.cam.ID] = cachedConn{conn, time.Now().Add(connLife)}
}

func (a *app) forget(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.conns, id)
	delete(a.shots, id)
	delete(a.shots, id+"/small")
}

// lose drops the connection to a camera that failed. Its last picture stays for whoever opens the app meanwhile, unless the
// camera is gone or another device has its address.
func (a *app) lose(id string, err error) {
	if errors.Is(err, errOtherDevice) || errors.Is(err, errNotFound) {
		a.forget(id)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.conns, id)
}

// forRole hides how a camera is reached from anyone who does not manage it.
func (c camera) forRole(r role) camera {
	if !r.allows(admin) {
		c.URL, c.Username = "", ""
	}
	return c
}

func (a *app) listCameras(w http.ResponseWriter, r *request) error {
	list, err := a.store.cameras()
	if err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(c camera) bool { return !r.scope.sees(c.ID) })
	places, err := a.store.places()
	if err != nil {
		return err
	}
	covers, err := a.store.covers(time.Now())
	if err != nil {
		return err
	}
	for i := range list {
		list[i].Private = covers[list[i].ID]
		if list[i].Environment == "" {
			list[i].EnvironmentGuess = guessEnvironment(list[i], places)
		}
		list[i] = list[i].forRole(r.user.Role)
		list[i].Offline, list[i].Events = a.health(list[i].ID)
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

func (a *app) getCamera(w http.ResponseWriter, r *request) error {
	conn, err := a.conn(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	d, err := conn.describe(r.Context())
	if err != nil {
		return err
	}
	profiles := slices.Clone(conn.profiles)
	for i := range profiles {
		profiles[i].Name = said(w, profiles[i].Name)
	}
	writeJSON(w, http.StatusOK, map[string]any{"info": d.info, "profiles": profiles, "panTilt": d.panTilt, "zoom": d.zoom})
	return nil
}

func (a *app) saveCamera(w http.ResponseWriter, r *request) error {
	var in struct {
		Name, URL, Username, Password string
		New                           bool // the camera has no password yet and gets this one
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	// An address copied from a guide often has the login in it.
	if u, err := url.Parse(strings.TrimSpace(in.URL)); err == nil && isRTSP(in.URL) && u.User != nil {
		if in.Username == "" {
			in.Username = u.User.Username()
			in.Password, _ = u.User.Password()
		}
		u.User = nil
		in.URL = u.String()
	}
	addr, err := deviceURL(in.URL)
	if err != nil {
		return badRequest("Địa chỉ camera không hợp lệ.")
	}
	if host, ok := bareHost(in.URL); ok {
		if service, found := findService(r.Context(), host); found {
			addr = service
		}
	}
	cam := camera{ID: r.PathValue("id"), Name: strings.TrimSpace(in.Name), URL: addr, Username: in.Username, Password: in.Password}
	if cam.Name == "" {
		return badRequest("Hãy đặt tên cho camera.")
	}
	status := http.StatusOK
	if cam.ID == "" {
		cam.ID, status = rand.Text(), http.StatusCreated
	} else {
		old, err := a.store.camera(cam.ID)
		if err != nil {
			return err
		}
		if cam.Password == "" {
			if old.Password != "" && hostOf(cam.URL) != hostOf(old.URL) {
				return badRequest("Địa chỉ camera đã đổi. Hãy nhập lại mật khẩu.") // a saved password goes to no other device
			}
			cam.Password = old.Password
		}
		cam.PlaceID, cam.Environment = old.PlaceID, old.Environment
	}
	if in.New && status == http.StatusCreated {
		if cam.URL, err = setFirstPassword(r.Context(), hostOf(cam.URL), cam.Password); err != nil {
			return err
		}
		cam.Username = "admin"
	}
	if cam, err = a.connect(r.Context(), cam); err != nil {
		return err
	}
	writeJSON(w, status, cam)
	return nil
}

// connect saves a camera, new or changed, once it answers with its account.
func (a *app) connect(ctx context.Context, cam camera) (camera, error) {
	var err error
	if isRTSP(cam.URL) {
		if cam.URL, err = findVideo(ctx, cam); err != nil {
			return cam, err
		}
	}
	existing, err := a.store.cameras()
	if err != nil {
		return cam, err
	}
	if slices.ContainsFunc(existing, func(c camera) bool { return c.URL == cam.URL && c.ID != cam.ID }) {
		return cam, badRequest("Camera ở địa chỉ này đã có trong danh sách.")
	}
	conn, err := openCamera(ctx, cam) // saved only if it answers
	if err != nil {
		return cam, err
	}
	if err := a.store.saveCamera(cam); err != nil {
		return cam, err
	}
	if home, far := spokeOf(hostOf(cam.URL)); far && !slices.ContainsFunc(existing, func(c camera) bool { return c.ID == cam.ID }) {
		if _, err := a.store.db.Exec(`UPDATE cameras SET place_id = (SELECT place_id FROM spokes WHERE id = $1) WHERE id = $2`, home, cam.ID); err != nil {
			slog.Error("camera not put in its home", "camera", cam.ID, "err", err)
		}
	}
	if slices.ContainsFunc(existing, func(c camera) bool { return c.ID == cam.ID && hostOf(c.URL) != hostOf(cam.URL) }) {
		if err := a.store.deleteSNMP(cam.ID); err != nil { // like the password, for no other device
			return cam, err
		}
	}
	if slices.ContainsFunc(existing, func(c camera) bool {
		return c.ID == cam.ID && (c.URL != cam.URL || c.Username != cam.Username || c.Password != cam.Password)
	}) {
		if err := errors.Join(a.store.forgetOptions(cam.ID), a.store.forgetCheck(cam.ID)); err != nil {
			return cam, err
		}
	}
	a.remember(cam)
	a.live.drop(cam.ID)
	a.keep(conn)
	return cam, nil
}

func (a *app) removeCamera(w http.ResponseWriter, r *request) error {
	id := r.PathValue("id")
	if err := a.store.deleteCamera(id); err != nil {
		return err
	}
	a.forget(id)
	a.live.drop(id)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) listEvents(w http.ResponseWriter, r *request) error {
	q := r.URL.Query()
	f := eventFilter{before: math.MaxInt64, until: math.MaxInt64, camera: q.Get("camera"), kind: q.Get("kind"), scope: r.scope}
	for name, into := range map[string]*int64{"before": &f.before, "until": &f.until, "subject": &f.subject, "id": &f.id} {
		if v := q.Get(name); v != "" {
			var err error
			if *into, err = strconv.ParseInt(v, 10, 64); err != nil {
				return badRequest("Dữ liệu gửi lên không hợp lệ.")
			}
		}
	}
	list, err := a.store.events(f)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

func (a *app) getEventPicture(w http.ResponseWriter, r *request) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	picture, cameraID, err := a.store.eventPicture(id)
	if err == nil && !r.scope.sees(cameraID) {
		err = errNotFound
	}
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Write(picture)
	return nil
}

// discover finds cameras by multicast and by scanning the network the phone says it is on.
func (a *app) discover(w http.ResponseWriter, r *request) error {
	var in struct {
		Network string
		Spoke   *int64 // only that home; 0 is the server's own; without it all of them
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if in.Spoke != nil && *in.Spoke != 0 {
		l := hub.get(*in.Spoke)
		if l == nil {
			return apiError{http.StatusConflict, "spoke_offline", "Nhà này đang mất kết nối. Kiểm tra thiết bị ở đó còn điện và còn mạng, rồi thử lại."}
		}
		return a.sendFound(w, hub.discoverIn(r.Context(), l))
	}
	var networks []netip.Prefix
	if in.Network == "" { // a browser cannot tell
		networks = networksToScan(clientIP(r.Request), homeNetworks())
	} else if network, ok := parseNetwork(in.Network); ok {
		networks = append(networks, network)
	}
	list, err := lookAround(r.Context(), networks, in.Spoke == nil)
	if err != nil {
		return err
	}
	return a.sendFound(w, list)
}

// lookAround finds the cameras on these networks of the server, and in the other homes too if asked.
func lookAround(ctx context.Context, networks []netip.Prefix, everywhere bool) ([]discovered, error) {
	scanned := make(chan []discovered, 1)
	go func() {
		defer spoke.Caught()
		defer close(scanned)
		var all []discovered
		for _, network := range networks {
			all = append(all, scanNetwork(ctx, network)...)
		}
		scanned <- all
	}()
	makers := make(chan map[string]discovered, 1)
	go func() {
		defer spoke.Caught()
		defer close(makers)
		makers <- askMakers(ctx, askHere)
	}()
	elsewhere := make(chan []discovered, 1)
	go func() {
		defer spoke.Caught()
		defer close(elsewhere)
		if !everywhere {
			elsewhere <- nil
			return
		}
		elsewhere <- hub.discover(ctx)
	}()
	list, err := discover(ctx)
	extra := <-scanned
	if err != nil {
		return nil, err
	}
	// The camera's own announcement has its name, so it wins over a scan of the same host.
	for _, d := range extra {
		if !slices.ContainsFunc(list, func(e discovered) bool { return hostOf(e.URL) == hostOf(d.URL) }) {
			list = append(list, d)
		}
	}
	near := map[string]string{} // only this network's cards
	for ip, mac := range spoke.ARP() {
		if addr, err := netip.ParseAddr(ip); err == nil && slices.ContainsFunc(networks, func(p netip.Prefix) bool { return p.Contains(addr) }) {
			near[ip] = mac
		}
	}
	list = describe(ctx, list, <-makers, near, onvifURL)
	return append(list, <-elsewhere...), nil
}

// sendFound marks the cameras that are here already.
func (a *app) sendFound(w http.ResponseWriter, list []discovered) error {
	if err := a.markAdded(list); err != nil {
		return err
	}
	slices.SortFunc(list, func(x, y discovered) int { return strings.Compare(x.URL, y.URL) })
	writeJSON(w, http.StatusOK, list)
	return nil
}

func (a *app) markAdded(list []discovered) error {
	saved, err := a.store.cameras()
	if err != nil {
		return err
	}
	for i := range list {
		d := &list[i]
		d.Added = slices.ContainsFunc(saved, func(c camera) bool {
			return c.URL == d.URL || hostOf(c.URL) == hostOf(d.URL) && (d.Closed || isRTSP(c.URL))
		})
	}
	return nil
}

func (a *app) listBrands(w http.ResponseWriter, r *request) error {
	list := slices.Clone(brands)
	for i := range list {
		b := &list[i]
		b.Name, b.Account, b.Extras, b.Steps = said(w, b.Name), said(w, b.Account), said(w, b.Extras), slices.Clone(b.Steps)
		for j := range b.Steps {
			b.Steps[j] = said(w, b.Steps[j])
		}
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

func (a *app) getSnapshot(w http.ResponseWriter, r *request) error {
	id := r.PathValue("id")
	if r.URL.Query().Has("last") {
		return a.sendLastShot(w, id)
	}
	s := a.shot(id, r.URL.Query().Has("small"))
	select {
	case <-s.done:
	case <-r.Context().Done():
		return r.Context().Err()
	}
	if s.err != nil {
		return s.err
	}
	w.Header().Set("Content-Type", s.kind)
	w.Header().Set("Cache-Control", "no-store")
	w.Write(s.data)
	return nil
}

// sendLastShot gives the small picture that is here already, and how many seconds old it is, without asking the camera.
// Someone who opens the app then sees something while the camera takes a new one.
func (a *app) sendLastShot(w http.ResponseWriter, id string) error {
	s := a.lastShot(id)
	if err := a.hidden(id); err != nil { // last, as it may be covered just now
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	if s == nil {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	w.Header().Set("Content-Type", s.kind)
	w.Header().Set("X-Picture-Age", strconv.Itoa(int(time.Since(s.started).Seconds())))
	w.Write(s.data)
	return nil
}

// lastShot is nil without a picture from the last twelve hours: the app says only the time of day of a picture.
func (a *app) lastShot(id string) *shot {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.shots[id+"/small"]
	if s != nil && !s.good() {
		s = s.last
	}
	if s == nil || time.Since(s.started) > 12*time.Hour {
		return nil
	}
	return s
}

// warmLive is told that someone points at this camera, so its video is likely next. Ready beforehand, it opens at once.
func (a *app) warmLive(w http.ResponseWriter, r *request) error {
	id := r.PathValue("id")
	if err := a.hidden(id); err != nil {
		return err
	}
	conn, err := a.conn(r.Context(), id)
	if err != nil {
		return err
	}
	a.live.warm(id, conn.profiles[0].Token, a.liveSource(id, conn.profiles[0].Token))
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type shot struct {
	started time.Time
	done    chan struct{} // closed once the rest is set
	data    []byte
	kind    string
	err     error
	last    *shot // the good one before it, until this one is good; under app.mu
}

// good tells whether there is a picture by now.
func (s *shot) good() bool {
	select {
	case <-s.done:
		return s.err == nil
	default:
		return false
	}
}

// shot returns a picture at most shotAge old. However many people look, the camera is asked once.
func (a *app) shot(id string, small bool) *shot {
	const shotAge = 3 * time.Second
	key := id
	if small {
		key += "/small"
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.shots[key]; s != nil {
		select {
		case <-s.done:
			if time.Since(s.started) < shotAge {
				return s
			}
		default:
			return s
		}
	}
	s := &shot{started: time.Now(), done: make(chan struct{})}
	if before := a.shots[key]; before != nil && small {
		if before.good() {
			before.last = nil // one is enough
			s.last = before
		} else {
			s.last = before.last
		}
	}
	a.shots[key] = s
	go func() {
		defer spoke.Caught()
		defer close(s.done)
		// Not the request's context: others wait for the same picture.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		defer func() { // it may have been covered meanwhile
			if err := a.hidden(id); err != nil && s.err == nil {
				s.data, s.err = nil, err
			}
		}()
		conn, err := a.conn(ctx, id)
		if err != nil {
			s.err = err
			if errors.Is(err, errNotFound) {
				a.forget(id) // made-up ids must not fill the memory
			}
			return
		}
		started := time.Now()
		if key := a.live.lastKeyframe(id + "/" + conn.profiles[0].Token); conn.rtsp && key != nil {
			// Its video is here already. Many of these cameras let only one or two in at a time.
			s.data, s.err = decode(ctx, key)
			s.kind = "image/jpeg"
		} else if small {
			s.data, s.kind, s.err = conn.tilePicture(ctx)
		} else {
			s.data, s.kind, s.err = conn.snapshot(ctx)
		}
		noted.time(noted.requests, "(part of a snapshot) picture from the camera", time.Since(started), s.err != nil, false)
		if s.err != nil || !small || len(s.data) < 100<<10 {
			return
		}
		started = time.Now()
		a.shrinking <- struct{}{}
		defer func() { <-a.shrinking }()
		data, err := shrink(ctx, s.data, 960, 4)
		if err == nil { // else the full picture will do
			s.data, s.kind = data, "image/jpeg"
		}
		noted.time(noted.requests, "(part of a snapshot) making it small", time.Since(started), err != nil, false)
	}()
	return s
}

func (a *app) startLive(w http.ResponseWriter, r *request) error {
	var in struct {
		Profile string
		Light   bool // the smallest picture, for a weak network
		Plain   bool // as H.264, for a browser that cannot decode what the camera sends
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	id := r.PathValue("id")
	if err := a.hidden(id); err != nil {
		return err
	}
	conn, err := a.conn(r.Context(), id)
	if err != nil {
		return err
	}
	p, err := conn.profile(in.Profile)
	if err != nil {
		return err
	}
	small, first := p, conn.profiles[slices.IndexFunc(conn.profiles, func(x profile) bool { return x.sourceToken == p.sourceToken })]
	for _, x := range conn.profiles {
		if x.sourceToken == p.sourceToken && x.Width*x.Height < small.Width*small.Height { // a camera with two lenses has a light profile for each
			small = x
		}
	}
	if in.Light {
		p = small
	}
	key, from := p.Token, a.liveSource(id, p.Token)
	if in.Plain {
		slog.Warn("a browser cannot play this camera", "stream", id+"/"+p.Token, "format", a.live.format(id+"/"+p.Token))
		if key, from.plain = plainKey(p.Token), true; a.live.plainFull(id + "/" + key) {
			return errPlainBusy
		}
	}
	ticket := a.live.issue(r.session, id, key, false, from)
	writeJSON(w, http.StatusCreated, map[string]any{"path": "/live/" + ticket + "/index.m3u8", "now": "/live/" + ticket + "/now.mp4", "lightest": p.Token == small.Token,
		"wide": sameShape(16, 9, first.Width, first.Height)}) // many light profiles squeeze a wide picture into 704 by 576
	return nil
}

func (a *app) liveSource(id, token string) source {
	return source{
		address: func(ctx context.Context) (string, error) {
			conn, err := a.conn(ctx, id)
			if err != nil {
				return "", err
			}
			if err := a.hidden(id); err != nil { // last, as opening the camera takes a while
				return "", err
			}
			return conn.streamURL(ctx, token)
		},
		keyframe: func(ctx context.Context) {
			if conn, err := a.conn(ctx, id); err == nil {
				conn.keyframe(ctx, token)
			}
		},
	}
}

func (a *app) moveCamera(w http.ResponseWriter, r *request) error {
	var in struct{ Pan, Tilt, Zoom float64 }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	for _, v := range []float64{in.Pan, in.Tilt, in.Zoom} {
		if v < -1 || v > 1 {
			return errInvalidValue
		}
	}
	conn, err := a.conn(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if err := conn.move(r.Context(), in.Pan, in.Tilt, in.Zoom); err != nil {
		return err
	}
	if err := a.store.forgetSun(r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) listPresets(w http.ResponseWriter, r *request) error {
	conn, err := a.conn(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	list, err := conn.presets(r.Context())
	if err != nil {
		return err
	}
	for i := range list {
		list[i].Label = said(w, list[i].Label)
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

func (a *app) gotoPreset(w http.ResponseWriter, r *request) error {
	var in struct{ Token string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	conn, err := a.conn(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if err := conn.gotoPreset(r.Context(), in.Token); err != nil {
		return err
	}
	if err := a.store.forgetSun(r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) listOptions(w http.ResponseWriter, r *request) error {
	id := r.PathValue("id")
	list, at, err := a.store.options(id)
	if err != nil {
		return err
	}
	scan := r.URL.Query().Has("scan")
	if scan { // there may be another camera at this address now
		a.forget(id)
		a.tapo.Delete(id)
	}
	if scan || list == nil {
		conn, err := a.conn(r.Context(), id)
		if err != nil {
			return err
		}
		if scan { // a person asks for one more try of a login the maker's API refused
			vendorRefused.Delete(conn.cam)
			vendorRefused.Delete(refusedPort(conn.cam))
			makerClosed.Delete(conn.cam)
			noTile.Delete(conn.cam)
		}
		at = time.Now()
		if list, err = conn.options(r.Context()); err != nil {
			return err
		}
		if err := a.store.saveOptions(id, list, at); err != nil {
			return err
		}
	} else if old, err := a.store.oldOptions(id); err != nil {
		return err
	} else if old {
		go a.renewOptions(context.WithoutCancel(r.Context()), id, at)
	}
	list = forRole(list, r.user.Role)
	w.Header().Set("Last-Modified", at.UTC().Format(http.TimeFormat))
	w.Header().Set("Cache-Control", "no-store")
	for i := range list {
		o := &list[i]
		if o.Group, o.Label = said(w, o.Group), said(w, o.Label); o.Kind == "note" {
			o.Value = said(w, o.Value)
		}
		for j := range o.Choices {
			o.Choices[j].Label = said(w, o.Choices[j].Label)
		}
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

func (a *app) setOption(w http.ResponseWriter, r *request) error {
	var in struct {
		ID, Value string
		Was       *string // what the person saw
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	conn, err := a.conn(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	saved, _, err := a.store.options(conn.cam.ID)
	if err != nil {
		return err
	}
	err = conn.setOption(r.Context(), r.user.Role, in.ID, in.Value, in.Was)
	// One setting can change others, so the next look asks the camera. Moving it or a relay changes none.
	if !slices.ContainsFunc(saved, func(o option) bool { return o.ID == in.ID && o.Kind == "action" }) {
		if err := a.store.forgetOptions(conn.cam.ID); err != nil {
			return err
		}
	}
	if err != nil {
		return err
	}
	slog.Info("camera option set", "user", r.user.ID, "camera", conn.cam.ID, "option", in.ID, "value", in.Value)
	// The clock, resolution or the whole camera may have changed.
	a.forget(conn.cam.ID)
	if in.ID == "ptz/home" {
		if err := a.store.forgetSun(conn.cam.ID); err != nil {
			return err
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) listUsers(w http.ResponseWriter, r *request) error {
	list, err := a.store.users()
	if err != nil {
		return err
	}
	type row struct {
		user
		Access access `json:"access"`
	}
	rows := []row{}
	for _, u := range list {
		u.Protected = a.protected(u)
		got, err := a.store.accessOf(u)
		if err != nil {
			return err
		}
		rows = append(rows, row{u, got})
	}
	writeJSON(w, http.StatusOK, rows)
	return nil
}

func (a *app) protected(u user) bool {
	return slices.Contains(a.admins, u.Provider+":"+u.Principal)
}

var objectID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// checkPrincipal returns the form a sign-in is matched against.
func checkPrincipal(provider, principal string) (string, error) {
	principal = strings.ToLower(strings.TrimSpace(principal))
	switch provider {
	case "google", "email":
		if parsed, err := mail.ParseAddress(principal); err != nil || parsed.Address != principal {
			return "", badRequest("Hãy nhập đúng địa chỉ email.")
		}
	case "entra":
		if !objectID.MatchString(principal) {
			return "", badRequest("Hãy nhập Object ID của người dùng trong Entra ID.")
		}
	default:
		return "", badRequest("Nhà cung cấp đăng nhập không hợp lệ.")
	}
	return principal, nil
}

func (a *app) addUser(w http.ResponseWriter, r *request) error {
	var in struct {
		Provider, Principal string
		Role                role
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	principal, err := checkPrincipal(in.Provider, in.Principal)
	if err != nil {
		return err
	}
	if roleRank[in.Role] == 0 {
		return badRequest("Vai trò không hợp lệ.")
	}
	list, err := a.store.users()
	if err != nil {
		return err
	}
	if slices.ContainsFunc(list, func(u user) bool { return u.Provider == in.Provider && u.Principal == principal }) {
		return badRequest("Người này đã có trong danh sách.")
	}
	if err := a.store.putUser(in.Provider, principal, in.Role); err != nil {
		return err
	}
	slog.Info("user added", "by", r.user.ID, "provider", in.Provider, "principal", principal, "role", in.Role)
	w.WriteHeader(http.StatusCreated)
	return nil
}

// changeUser sets a role, resets MFA or removes a person.
func (a *app) changeUser(w http.ResponseWriter, r *request) error {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return errNotFound
	}
	u, err := a.store.userByID(id)
	if err != nil {
		return err
	}
	// Someone in BV_ADMINS always remains, so the app cannot lock every admin out.
	if a.protected(u) {
		return apiError{http.StatusForbidden, "forbidden", "Quản trị viên này được đặt trong cấu hình máy chủ nên không sửa được ở đây."}
	}
	switch r.Method {
	case http.MethodPut:
		var in struct{ Role role }
		if !readJSON(w, r.Request, &in) {
			return nil
		}
		if roleRank[in.Role] == 0 {
			return badRequest("Vai trò không hợp lệ.")
		}
		err = a.store.putUser(u.Provider, u.Principal, in.Role)
		slog.Info("role changed", "by", r.user.ID, "user", id, "from", u.Role, "to", in.Role, "err", err)
	case http.MethodPost:
		err = a.store.resetMFA(id)
	case http.MethodDelete:
		err = a.store.deleteUser(id)
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// hostOf is for addresses that were checked before.
func hostOf(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return u.Hostname()
}
