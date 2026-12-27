package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// A passkey signs a person in with the face, finger or PIN check of their own device. That check counts as both
// steps, so adding one asks for the authenticator code, and a passkey without the check is refused.

const (
	maxPasskeys  = 20
	freshSession = 15 * time.Minute
)

type passkey struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
	UsedAt    int64  `json:"usedAt"` // 0: not yet
}

// newRelyingParty returns nil when the app's address can't have passkeys: browsers want a name, not an IP address.
// The name goes without the port, the origin with it.
func newRelyingParty(public string) *webauthn.WebAuthn {
	u, err := url.Parse(public)
	if err != nil || net.ParseIP(u.Hostname()) != nil {
		return nil
	}
	rp, err := webauthn.New(&webauthn.Config{RPID: u.Hostname(), RPDisplayName: "Buddy Vision", RPOrigins: []string{u.Scheme + "://" + u.Host},
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{ResidentKey: protocol.ResidentKeyRequirementRequired,
			UserVerification: protocol.VerificationRequired}})
	if err != nil {
		slog.Warn("no passkeys at this address", "err", err)
		return nil
	}
	return rp
}

// keyHolder is a person as the passkey library sees them.
type keyHolder struct {
	user
	keys []webauthn.Credential
}

func (k keyHolder) WebAuthnID() []byte                         { return binary.BigEndian.AppendUint64(nil, uint64(k.ID)) }
func (k keyHolder) WebAuthnName() string                       { return k.Name }
func (k keyHolder) WebAuthnDisplayName() string                { return k.Name }
func (k keyHolder) WebAuthnCredentials() []webauthn.Credential { return k.keys }

func (a *app) listPasskeys(w http.ResponseWriter, r *request) error {
	list, err := a.store.passkeys(r.user.ID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"possible": a.passkeys != nil, "needsCode": r.user.TOTPLastStep > 0, "passkeys": list})
	return nil
}

// startPasskey checks once more who is asking, then says what the browser should make.
func (a *app) startPasskey(w http.ResponseWriter, r *request) error {
	var in struct{ Code string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if a.passkeys == nil {
		return badRequest("Passkey cần một tên miền. Địa chỉ của máy chủ này chưa dùng được.")
	}
	if err := a.sureItIs(r, in.Code); err != nil {
		return err
	}
	holder, err := a.store.keyHolder(r.user.ID)
	if err != nil {
		return err
	}
	if len(holder.keys) >= maxPasskeys {
		return badRequest("Bạn đã có quá nhiều passkey. Hãy xoá bớt cái không dùng.")
	}
	options, session, err := a.passkeys.BeginRegistration(holder, webauthn.WithExclusions(webauthn.Credentials(holder.keys).CredentialDescriptors()))
	if err != nil {
		return err
	}
	session.Expires = time.Now().Add(loginTTL)
	a.auth.mu.Lock()
	a.auth.adding[r.user.ID] = session
	a.auth.mu.Unlock()
	writeJSON(w, http.StatusOK, options.Response)
	return nil
}

// sureItIs keeps a borrowed or stolen session from leaving a key behind that outlives it, and from taking or replacing all data.
func (a *app) sureItIs(r *request, code string) error {
	if r.user.TOTPLastStep == 0 { // their provider does the second step, so this server has nothing to ask for
		fresh, err := a.store.sessionYounger(r.session, freshSession)
		if err == nil && !fresh {
			err = apiError{http.StatusForbidden, "sign_in_again", "Để an toàn, hãy đăng xuất, đăng nhập lại rồi làm tiếp trong 15 phút."}
		}
		return err
	}
	if !a.auth.tryCode(r.user.ID) {
		return apiError{http.StatusTooManyRequests, "busy", "Bạn đã nhập sai quá nhiều lần. Hãy thử lại sau 15 phút."}
	}
	step := matchTOTP(r.user.TOTPSecret, strings.ReplaceAll(code, " ", ""), time.Now())
	if step > 0 {
		if fresh, err := a.store.useTOTPStep(r.user.ID, step); err != nil {
			return err
		} else if fresh {
			a.auth.codeAccepted(r.user.ID)
			return nil
		}
	}
	return apiError{http.StatusForbidden, "code", "Mã chưa đúng hoặc đã dùng. Hãy nhập mã mới nhất trong ứng dụng xác thực."}
}

func (a *app) addPasskey(w http.ResponseWriter, r *request) error {
	var in struct {
		Name       string
		Credential json.RawMessage
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > 60 {
		return badRequest("Hãy đặt tên từ 1 đến 60 ký tự.")
	}
	a.auth.mu.Lock()
	session := a.auth.adding[r.user.ID]
	delete(a.auth.adding, r.user.ID)
	a.auth.mu.Unlock()
	refused := badRequest("Chưa tạo được passkey. Hãy thử lại.")
	if session == nil || a.passkeys == nil {
		return refused
	}
	answer, err := protocol.ParseCredentialCreationResponseBytes(in.Credential)
	if err != nil {
		return refused
	}
	key, err := a.passkeys.CreateCredential(keyHolder{user: r.user}, *session, answer)
	if err != nil {
		slog.Warn("passkey refused", "user", r.user.ID, "err", err)
		return refused
	}
	if err := a.store.addPasskey(r.user.ID, in.Name, key); err != nil {
		return err
	}
	slog.Info("passkey added", "user", r.user.ID)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) removePasskey(w http.ResponseWriter, r *request) error {
	id, err := base64.RawURLEncoding.DecodeString(r.PathValue("id"))
	if err != nil {
		return errNotFound
	}
	if _, err := a.store.db.Exec(`DELETE FROM passkeys WHERE id = $1 AND user_id = $2`, id, r.user.ID); err != nil {
		return err
	}
	slog.Info("passkey removed", "user", r.user.ID)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// askPasskey is the sign-in page of the passkey way. The browser shows which passkeys it has.
func (a *app) askPasskey(w http.ResponseWriter, l *login) {
	options, session, err := a.passkeys.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	var raw []byte
	if err == nil {
		raw, err = json.Marshal(options.Response)
	}
	if err != nil {
		slog.Error("sign-in failed", "err", err)
		loginPage(w, http.StatusInternalServerError, page{Error: "Máy chủ gặp lỗi. Hãy thử lại sau."})
		return
	}
	a.auth.mu.Lock()
	l.passkey = session
	a.auth.mu.Unlock()
	loginPage(w, http.StatusOK, page{Passkey: string(raw), Nonce: rand.Text()})
}

func (a *app) checkPasskey(w http.ResponseWriter, r *http.Request) {
	l, key := a.loginFromCookie(r)
	var session *webauthn.SessionData
	if l != nil {
		a.auth.mu.Lock()
		session, l.passkey = l.passkey, nil // answers one question, once
		a.auth.mu.Unlock()
	}
	if session == nil || a.passkeys == nil {
		loginPage(w, http.StatusBadRequest, page{Error: "Phiên đăng nhập đã hết hạn. Hãy đăng nhập lại."})
		return
	}
	u, err := a.passkeyUser(r.FormValue("credential"), *session)
	if err != nil {
		slog.Warn("sign-in refused", "provider", "passkey", "err", err)
		loginPage(w, http.StatusForbidden, page{Error: "Passkey này không dùng được nữa. Hãy đăng nhập bằng cách khác, rồi thêm lại trong Cài đặt."})
		return
	}
	a.auth.mu.Lock()
	l.user = &u
	a.auth.mu.Unlock()
	a.finishLogin(w, r, l, key)
}

func (a *app) passkeyUser(answer string, session webauthn.SessionData) (user, error) {
	parsed, err := protocol.ParseCredentialRequestResponseBytes([]byte(answer))
	if err != nil {
		return user{}, err
	}
	var holder keyHolder
	_, key, err := a.passkeys.ValidatePasskeyLogin(func(_, handle []byte) (_ webauthn.User, err error) {
		if len(handle) != 8 {
			return nil, errNotFound
		}
		holder, err = a.store.keyHolder(int64(binary.BigEndian.Uint64(handle)))
		return holder, err
	}, session, parsed)
	if err != nil {
		return user{}, err
	}
	if key.Authenticator.CloneWarning {
		return user{}, errors.New("the passkey may have been copied")
	}
	return holder.user, a.store.usedPasskey(key)
}

func (s *store) keyHolder(userID int64) (keyHolder, error) {
	u, err := s.userByID(userID)
	if err != nil {
		return keyHolder{}, err
	}
	rows, err := s.db.Query(`SELECT credential FROM passkeys WHERE user_id = $1`, userID)
	if err != nil {
		return keyHolder{}, err
	}
	defer rows.Close()
	k := keyHolder{user: u}
	for rows.Next() {
		var raw []byte
		var c webauthn.Credential
		if err := rows.Scan(&raw); err != nil {
			return k, err
		}
		if err := json.Unmarshal(raw, &c); err != nil {
			return k, err
		}
		k.keys = append(k.keys, c)
	}
	return k, rows.Err()
}

func (s *store) passkeys(userID int64) ([]passkey, error) {
	rows, err := s.db.Query(`SELECT id, name, created_at, used_at FROM passkeys WHERE user_id = $1 ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []passkey{}
	for rows.Next() {
		var id []byte
		var p passkey
		if err := rows.Scan(&id, &p.Name, &p.CreatedAt, &p.UsedAt); err != nil {
			return nil, err
		}
		p.ID = base64.RawURLEncoding.EncodeToString(id)
		list = append(list, p)
	}
	return list, rows.Err()
}

func (s *store) addPasskey(userID int64, name string, key *webauthn.Credential) error {
	raw, err := json.Marshal(key)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO passkeys (id, user_id, name, credential, created_at) VALUES ($1, $2, $3, $4, $5)`,
		key.ID, userID, name, string(raw), time.Now().Unix())
	return err
}

// usedPasskey keeps the counter that gives copies away. A key removed a moment ago no longer signs anybody in.
func (s *store) usedPasskey(key *webauthn.Credential) error {
	raw, err := json.Marshal(key)
	if err != nil {
		return err
	}
	res, err := s.db.Exec(`UPDATE passkeys SET credential = $1, used_at = $2 WHERE id = $3`, string(raw), time.Now().Unix(), key.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return nil
}

func (s *store) anyPasskey() bool {
	var yes bool
	if err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM passkeys)`).Scan(&yes); err != nil {
		slog.Error("passkeys not read", "err", err)
	}
	return yes
}

func (s *store) sessionYounger(hash string, than time.Duration) (yes bool, err error) {
	err = s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM sessions WHERE token_hash = $1 AND created_at > $2)`, hash, time.Now().Add(-than).Unix()).Scan(&yes)
	return yes, err
}
