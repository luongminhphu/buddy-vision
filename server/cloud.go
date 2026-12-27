package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/endpoints"
)

// A backup on the server is lost with its disk, so each planned one can go to Google Drive, OneDrive or S3 storage too.
// Those are encrypted with a password that an admin chose, not with the server's key: a new server needs only the password.

var cloudNames = map[string]string{"google": "Google Drive", "onedrive": "OneDrive", "s3": "S3"}

const (
	cloudPause = time.Hour     // after a failure
	cloudLate  = 6 * time.Hour // then admins are told
	maxAnswer  = 4 << 20
)

// A cloudFault says why a cloud didn't do it. The app shows cloudReason of it.
type cloudFault string

const (
	faultSignIn  cloudFault = "signin"  // it no longer lets this server in
	faultSecret  cloudFault = "secret"  // the client's secret is wrong or too old
	faultAPI     cloudFault = "api"     // Google Drive isn't turned on in the Google project
	faultFull    cloudFault = "full"    // no room
	faultRefused cloudFault = "refused" // not allowed
	faultBucket  cloudFault = "bucket"
	faultGone    cloudFault = "gone" // there is no such file
	faultBusy    cloudFault = "busy"
	faultOffline cloudFault = "offline"
	faultCut     cloudFault = "cut" // the file there isn't whole
)

func (f cloudFault) Error() string { return "cloud: " + string(f) }

func cloudReason(kind string, f cloudFault) string {
	switch f {
	case faultSignIn:
		if kind == "google" {
			return "Kết nối đã hết hạn hoặc bị gỡ. Hãy kết nối lại. Nếu cứ một tuần lại hết hạn, hãy bấm Publish app ở trang Audience của Google."
		}
		return "Kết nối đã hết hạn hoặc bị gỡ. Hãy kết nối lại."
	case faultSecret:
		return "Client secret chưa đúng hoặc đã hết hạn. Hãy kết nối lại với secret mới."
	case faultAPI:
		return "Google Drive API chưa được bật trong dự án Google của bạn. Hãy mở trang của Google, bấm Enable, chờ một phút rồi thử lại."
	case faultFull:
		return "Nơi lưu đã hết dung lượng. Hãy dọn bớt rồi thử lại."
	case faultRefused:
		if kind == "s3" {
			return "Nơi lưu từ chối khoá này. Hãy kiểm tra Access key, Secret key và quyền đọc, ghi, xoá của khoá."
		}
		return "Nơi lưu từ chối yêu cầu. Hãy kết nối lại và cho phép Buddy Vision lưu file."
	case faultBucket:
		return "Không tìm thấy bucket này. Hãy kiểm tra tên bucket và địa chỉ."
	case faultGone:
		return "File này không còn trên cloud."
	case faultBusy:
		return "Nơi lưu đang bận. Hãy thử lại sau ít phút."
	case faultCut:
		return "File gửi lên chưa trọn vẹn. Hãy thử lại."
	}
	return "Máy chủ chưa kết nối được tới nơi lưu này. Hãy kiểm tra mạng rồi thử lại."
}

func cloudRefusal(message string) error {
	return apiError{http.StatusUnprocessableEntity, "cloud", message}
}

// faultOf names any error, and keeps in the log only what holds no secret.
func faultOf(err error) cloudFault {
	var f cloudFault
	if errors.As(err, &f) {
		return f
	}
	var refused *oauth2.RetrieveError
	if errors.As(err, &refused) {
		slog.Info("cloud sign-in refused", "code", refused.ErrorCode, "status", refused.Response.StatusCode)
		switch {
		case refused.ErrorCode == "invalid_client" || refused.ErrorCode == "unauthorized_client":
			return faultSecret
		case refused.Response.StatusCode >= 500 || refused.Response.StatusCode == http.StatusTooManyRequests:
			return faultBusy
		}
		return faultSignIn
	}
	var inner *url.Error
	if errors.As(err, &inner) {
		err = inner.Err // an address can hold a permission
	}
	slog.Info("cloud not reached", "err", err)
	return faultOffline
}

// cloudClient has no limit of its own, because a slow line may take long to send a backup. It can't be led into the home network. Tests replace it.
var cloudClient = &http.Client{Transport: &http.Transport{
	DialContext: (&net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		if to, err := netip.ParseAddrPort(address); err != nil || !isPublic(to.Addr()) {
			return errors.New("not a public address")
		}
		return nil
	}}).DialContext, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 2 * time.Minute, ForceAttemptHTTP2: true}}

/* ---------- what is kept about each ---------- */

// cloudSettings hold what lets the server in, so they are encrypted as a whole.
type cloudSettings struct {
	ClientID, Secret string // of the OAuth client, or the S3 key
	Authority        string `json:",omitempty"` // Microsoft: the tenant, or consumers
	Refresh          string `json:",omitempty"`
	Address, Bucket  string `json:",omitempty"` // S3
}

type cloud struct {
	kind, account string // account: whose, to show
	cloudSettings
	sentAt, failedAt int64
	fault            cloudFault // of the last try; "" when it went well
	told             bool       // admins know of it
}

func (s *store) clouds() ([]cloud, error) {
	rows, err := s.db.Query(`SELECT kind, account, settings_enc, sent_at, failed_at, fault, told FROM cloud ORDER BY kind`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []cloud
	for rows.Next() {
		var c cloud
		var sealed []byte
		if err := rows.Scan(&c.kind, &c.account, &sealed, &c.sentAt, &c.failedAt, &c.fault, &c.told); err != nil {
			return nil, err
		}
		raw, err := s.open(sealed)
		if err != nil {
			return nil, fmt.Errorf("cloud %s: %w", c.kind, err)
		}
		if err := json.Unmarshal(raw, &c.cloudSettings); err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

func (s *store) cloud(kind string) (cloud, error) {
	list, err := s.clouds()
	if i := slices.IndexFunc(list, func(c cloud) bool { return c.kind == kind }); err == nil && i >= 0 {
		return list[i], nil
	}
	return cloud{}, firstError(err, errNotFound)
}

func firstError(list ...error) error {
	for _, err := range list {
		if err != nil {
			return err
		}
	}
	return nil
}

// saveCloud starts with a clean record: what failed before may work now. When it last got a backup stays, for the same account.
func (s *store) saveCloud(c cloud) error {
	raw, _ := json.Marshal(c.cloudSettings)
	_, err := s.db.Exec(`INSERT INTO cloud (kind, account, settings_enc) VALUES ($1, $2, $3) ON CONFLICT (kind) DO UPDATE SET
		sent_at = CASE WHEN cloud.account = excluded.account THEN cloud.sent_at ELSE 0 END,
		account = excluded.account, settings_enc = excluded.settings_enc, failed_at = 0, fault = '', told = false`, c.kind, c.account, s.seal(raw))
	return err
}

// cloudPassword is "" when none was chosen.
func (s *store) cloudPassword() (string, error) {
	var sealed []byte
	err := s.db.QueryRow(`SELECT password_enc FROM cloud_password`).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	raw, err := s.open(sealed)
	return string(raw), err
}

/* ---------- the files there ---------- */

// Files say which server they are from, so that two homes can share an account and each drops only its own old ones.
var cloudFileName = regexp.MustCompile(`^buddy-vision_([a-z0-9.-]+)_(\d{4}-\d{2}-\d{2}-\d{6})\.bvbackup$`)

const cloudTime = "2006-01-02-150405"

func (a *app) cloudHost() string {
	if u, err := url.Parse(a.public); err == nil && u.Hostname() != "" {
		return strings.ToLower(u.Hostname())
	}
	return "home"
}

type cloudFile struct {
	ID   string `json:"id"`
	Name string `json:"-"`
	Home string `json:"home"` // the address of the server that made it
	Mine bool   `json:"mine"` // of this server
	At   int64  `json:"at"`
	Size int64  `json:"size"`
}

type cloudStore interface {
	list(ctx context.Context) ([]cloudFile, error) // only ID, Name and Size
	put(ctx context.Context, name string, file io.ReaderAt, size int64) error
	get(ctx context.Context, id string) (io.ReadCloser, error)
	remove(ctx context.Context, id string) error
}

// cloudFiles lists the backups there, newest first.
func (a *app) cloudFiles(ctx context.Context, at cloudStore) ([]cloudFile, error) {
	all, err := at.list(ctx)
	if err != nil {
		return nil, err
	}
	list := []cloudFile{}
	for _, f := range all {
		m := cloudFileName.FindStringSubmatch(f.Name)
		if m == nil {
			continue
		}
		made, err := time.ParseInLocation(cloudTime, m[2], time.Local)
		if err != nil {
			continue
		}
		f.Home, f.Mine, f.At = m[1], m[1] == a.cloudHost(), made.Unix()
		list = append(list, f)
	}
	slices.SortStableFunc(list, func(x, y cloudFile) int { return int(y.At - x.At) })
	return list, nil
}

// openCloud gets a fresh access token where one is needed.
func (a *app) openCloud(ctx context.Context, c cloud) (cloudStore, error) {
	if c.kind == "s3" {
		return s3Store{c.cloudSettings}, nil
	}
	cfg := c.oauth(a.public)
	token, err := cfg.TokenSource(context.WithValue(ctx, oauth2.HTTPClient, cloudClient), &oauth2.Token{RefreshToken: c.Refresh}).Token()
	if err != nil {
		return nil, err
	}
	if token.RefreshToken != c.Refresh { // Microsoft gives a new one each time, and the old one ends some day
		c.Refresh = token.RefreshToken
		raw, _ := json.Marshal(c.cloudSettings)
		if _, err := a.store.db.ExecContext(ctx, `UPDATE cloud SET settings_enc = $2 WHERE kind = $1`, c.kind, a.store.seal(raw)); err != nil {
			return nil, err
		}
	}
	if c.kind == "google" {
		return googleDrive{token.AccessToken}, nil
	}
	return oneDrive{token.AccessToken}, nil
}

// oauth asks only for a corner of its own: Buddy Vision can't see any other file.
func (c cloud) oauth(public string) *oauth2.Config {
	cfg := &oauth2.Config{ClientID: c.ClientID, ClientSecret: c.Secret, RedirectURL: public + "/auth/" + c.signIn() + "/callback"}
	if c.kind == "google" {
		cfg.Endpoint, cfg.Scopes = endpoints.Google, []string{"openid", "email", "https://www.googleapis.com/auth/drive.file"}
	} else {
		cfg.Endpoint, cfg.Scopes = endpoints.AzureAD(c.Authority), []string{"openid", "email", "profile", "offline_access", "https://graph.microsoft.com/Files.ReadWrite.AppFolder"}
	}
	return cfg
}

// signIn is the way of signing in whose return address is used again, so there is no second one to enter there.
func (c cloud) signIn() string {
	if c.kind == "google" {
		return "google"
	}
	return "entra"
}

// webCall sends one request and names what went wrong. The caller closes the body.
func webCall(ctx context.Context, method, address, token string, header map[string]string, body io.Reader, size int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = size
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return cloudAnswer(cloudClient.Do(req))
}

func cloudAnswer(res *http.Response, err error) (*http.Response, error) {
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 300 {
		return res, nil
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	says := func(words ...string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return bytes.Contains(raw, []byte(w)) })
	}
	fault := faultRefused
	switch {
	case says("accessNotConfigured", "SERVICE_DISABLED"):
		fault = faultAPI
	case res.StatusCode == http.StatusInsufficientStorage || says("storageQuotaExceeded", "quotaLimitReached"):
		fault = faultFull
	case says("NoSuchBucket"):
		fault = faultBucket
	case res.StatusCode == http.StatusUnauthorized:
		fault = faultSignIn
	case res.StatusCode == http.StatusNotFound:
		fault = faultGone
	case res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 || says("rateLimitExceeded", "userRateLimitExceeded"):
		fault = faultBusy
	}
	slog.Info("cloud refused", "host", res.Request.URL.Hostname(), "status", res.StatusCode, "fault", string(fault))
	return nil, fault
}

func webJSON(ctx context.Context, method, address, token string, in, out any) error {
	var body io.Reader
	var size int64
	header := map[string]string{}
	if in != nil {
		raw, _ := json.Marshal(in)
		body, size = bytes.NewReader(raw), int64(len(raw))
		header["Content-Type"] = "application/json"
	}
	res, err := webCall(ctx, method, address, token, header, body, size)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(out)
}

// googleDrive holds an access token. It sees only what Buddy Vision made.
type googleDrive struct{ token string }

const (
	driveFiles   = "https://www.googleapis.com/drive/v3/files"
	driveFolder  = "application/vnd.google-apps.folder"
	cloudFolder  = "Buddy Vision"
	graphFolder  = "https://graph.microsoft.com/v1.0/me/drive/special/approot"
	graphItems   = "https://graph.microsoft.com/v1.0/me/drive/items/"
	oneDrivePart = 32 * 320 << 10 // OneDrive wants multiples of 320 KiB, under 60 MiB
)

func (d googleDrive) find(ctx context.Context, q string) ([]cloudFile, error) {
	var out struct {
		Files []struct {
			ID, Name string
			Size     int64 `json:",string"`
		}
	}
	// shortcut: one page, enough for 1000 files. Follow nextPageToken when homes together keep more.
	err := webJSON(ctx, "GET", driveFiles+"?"+url.Values{"q": {q}, "pageSize": {"1000"}, "orderBy": {"createdTime desc"}, "fields": {"files(id,name,size)"}}.Encode(), d.token, nil, &out)
	list := make([]cloudFile, len(out.Files))
	for i, f := range out.Files {
		list[i] = cloudFile{ID: f.ID, Name: f.Name, Size: f.Size}
	}
	return list, err
}

func (d googleDrive) list(ctx context.Context) ([]cloudFile, error) {
	return d.find(ctx, "trashed = false and mimeType != '"+driveFolder+"'")
}

func (d googleDrive) put(ctx context.Context, name string, file io.ReaderAt, size int64) error {
	folders, err := d.find(ctx, "trashed = false and mimeType = '"+driveFolder+"' and name = '"+cloudFolder+"'")
	if err != nil {
		return err
	}
	var folder struct{ ID string }
	if len(folders) > 0 {
		folder.ID = folders[0].ID
	} else if err := webJSON(ctx, "POST", driveFiles+"?fields=id", d.token, map[string]string{"name": cloudFolder, "mimeType": driveFolder}, &folder); err != nil {
		return err
	}
	raw, _ := json.Marshal(map[string]any{"name": name, "parents": []string{folder.ID}})
	res, err := webCall(ctx, "POST", "https://www.googleapis.com/upload/drive/v3/files?uploadType=resumable", d.token,
		map[string]string{"Content-Type": "application/json; charset=UTF-8", "X-Upload-Content-Type": "application/octet-stream", "X-Upload-Content-Length": fmt.Sprint(size)}, bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return err
	}
	res.Body.Close()
	// shortcut: a line that breaks starts over an hour later. Resume the session when backups grow to hundreds of MB.
	if res, err = webCall(ctx, "PUT", res.Header.Get("Location"), "", nil, io.NewSectionReader(file, 0, size), size); err == nil {
		res.Body.Close()
	}
	return err
}

func (d googleDrive) get(ctx context.Context, id string) (io.ReadCloser, error) {
	return bodyOf(webCall(ctx, "GET", driveFiles+"/"+url.PathEscape(id)+"?alt=media", d.token, nil, nil, 0))
}

func (d googleDrive) remove(ctx context.Context, id string) error {
	return webJSON(ctx, "DELETE", driveFiles+"/"+url.PathEscape(id), d.token, nil, nil)
}

func bodyOf(res *http.Response, err error) (io.ReadCloser, error) {
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

// oneDrive holds an access token for the folder that Microsoft gives to each app.
type oneDrive struct{ token string }

func (d oneDrive) list(ctx context.Context) ([]cloudFile, error) {
	var list []cloudFile
	for next := graphFolder + "/children?$select=id,name,size&$top=200"; next != ""; {
		var out struct {
			Value []struct {
				ID, Name string
				Size     int64
			}
			Next string `json:"@odata.nextLink"`
		}
		if err := webJSON(ctx, "GET", next, d.token, nil, &out); err != nil {
			return nil, err
		}
		for _, f := range out.Value {
			list = append(list, cloudFile{ID: f.ID, Name: f.Name, Size: f.Size})
		}
		if next = out.Next; next != "" && !strings.HasPrefix(next, "https://graph.microsoft.com/") {
			return nil, faultRefused // the token goes nowhere else
		}
	}
	return list, nil
}

func (d oneDrive) put(ctx context.Context, name string, file io.ReaderAt, size int64) error {
	var session struct{ UploadURL string }
	if err := webJSON(ctx, "POST", graphFolder+":/"+name+":/createUploadSession", d.token, map[string]any{"item": map[string]string{"@microsoft.graph.conflictBehavior": "replace"}}, &session); err != nil {
		return err
	}
	for from := int64(0); from < size; from += oneDrivePart {
		n := min(oneDrivePart, size-from)
		res, err := webCall(ctx, "PUT", session.UploadURL, "", map[string]string{"Content-Range": fmt.Sprintf("bytes %d-%d/%d", from, from+n-1, size)}, io.NewSectionReader(file, from, n), n)
		if err != nil {
			return err
		}
		io.Copy(io.Discard, io.LimitReader(res.Body, maxAnswer)) // so that the connection is used again
		res.Body.Close()
	}
	return nil
}

func (d oneDrive) get(ctx context.Context, id string) (io.ReadCloser, error) {
	return bodyOf(webCall(ctx, "GET", graphItems+url.PathEscape(id)+"/content", d.token, nil, nil, 0))
}

func (d oneDrive) remove(ctx context.Context, id string) error {
	return webJSON(ctx, "DELETE", graphItems+url.PathEscape(id), d.token, nil, nil)
}

// s3Store is any storage that speaks Amazon's S3: Cloudflare R2, Backblaze B2, Wasabi, Amazon itself.
type s3Store struct{ cloudSettings }

var (
	bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	s3Region   = regexp.MustCompile(`^s3[.-]([a-z]+-[a-z0-9-]+)\.`)
)

// regionOf reads the region from the address, so nobody has to look it up.
func regionOf(host string) string {
	if strings.HasSuffix(host, ".r2.cloudflarestorage.com") {
		return "auto"
	}
	if m := s3Region.FindStringSubmatch(host); m != nil {
		return m[1]
	}
	return "us-east-1"
}

const s3Empty = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" // SHA-256 of nothing

// signS3 is Amazon's Signature Version 4. Paths and queries here hold nothing that needs special escaping.
func signS3(req *http.Request, keyID, secret, payload string, now time.Time) {
	stamp, region := now.UTC().Format("20060102T150405Z"), regionOf(req.URL.Hostname())
	scope := stamp[:8] + "/" + region + "/s3/aws4_request"
	req.Header.Set("X-Amz-Date", stamp)
	req.Header.Set("X-Amz-Content-Sha256", payload)
	const signed = "host;x-amz-content-sha256;x-amz-date"
	asked := strings.Join([]string{req.Method, req.URL.EscapedPath(), req.URL.Query().Encode(),
		"host:" + req.URL.Host, "x-amz-content-sha256:" + payload, "x-amz-date:" + stamp, "", signed, payload}, "\n")
	sum := sha256.Sum256([]byte(asked))
	mac := func(key []byte, text string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(text))
		return h.Sum(nil)
	}
	key := []byte("AWS4" + secret)
	for _, part := range []string{stamp[:8], region, "s3", "aws4_request"} {
		key = mac(key, part)
	}
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+keyID+"/"+scope+",SignedHeaders="+signed+",Signature="+
		hex.EncodeToString(mac(key, "AWS4-HMAC-SHA256\n"+stamp+"\n"+scope+"\n"+hex.EncodeToString(sum[:]))))
}

func (s s3Store) call(ctx context.Context, method, path string, body io.Reader, size int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.Address+"/"+s.Bucket+path, body)
	if err != nil {
		return nil, err
	}
	payload := s3Empty
	if body != nil {
		req.ContentLength, payload = size, "UNSIGNED-PAYLOAD" // TLS and the check of the size after it guard the way
	}
	signS3(req, s.ClientID, s.Secret, payload, time.Now())
	res, err := cloudAnswer(cloudClient.Do(req))
	if fault := faultGone; errors.As(err, &fault) && fault == faultSignIn {
		err = faultRefused // there is no sign-in here, only a key
	}
	return res, err
}

func (s s3Store) list(ctx context.Context) ([]cloudFile, error) {
	res, err := s.call(ctx, "GET", "?list-type=2&prefix=buddy-vision_", nil, 0)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var out struct {
		XMLName  xml.Name `xml:"ListBucketResult"` // anything else that answers isn't S3
		Contents []struct {
			Key  string
			Size int64
		}
	}
	if err := xml.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(&out); err != nil {
		return nil, faultBucket
	}
	list := make([]cloudFile, len(out.Contents))
	for i, f := range out.Contents {
		list[i] = cloudFile{ID: f.Key, Name: f.Key, Size: f.Size}
	}
	return list, nil
}

func (s s3Store) put(ctx context.Context, name string, file io.ReaderAt, size int64) error {
	res, err := s.call(ctx, "PUT", "/"+name, io.NewSectionReader(file, 0, size), size)
	if err == nil {
		res.Body.Close()
	}
	return err
}

func (s s3Store) get(ctx context.Context, id string) (io.ReadCloser, error) {
	return bodyOf(s.call(ctx, "GET", "/"+id, nil, 0))
}

func (s s3Store) remove(ctx context.Context, id string) error {
	res, err := s.call(ctx, "DELETE", "/"+id, nil, 0)
	if err == nil {
		res.Body.Close()
	}
	return err
}

/* ---------- sending ---------- */

// sendToClouds makes one backup under the chosen password and sends it to each of them. What goes wrong with one is kept with it.
func (a *app) sendToClouds(ctx context.Context, list []cloud, password string) error {
	plan, err := a.store.backupPlan()
	if err != nil {
		return err
	}
	folder := ""
	if canSaveBackups() {
		folder = backupDir
	}
	temp, err := os.CreateTemp(folder, "new-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := a.store.backup(ctx, temp, password); err != nil {
		return err
	}
	info, err := temp.Stat()
	if err != nil {
		return err
	}
	name := "buddy-vision_" + a.cloudHost() + "_" + time.Now().Format(cloudTime) + backupEnding
	for _, c := range list {
		if err := a.sendTo(ctx, c, name, temp, info.Size(), plan.Keep); err != nil {
			fault := faultOf(err)
			slog.Warn("backup not sent", "cloud", c.kind, "fault", string(fault))
			due, late := plan.lastDue(time.Now()).Unix(), time.Now().Add(-cloudLate).Unix()
			tell := !c.told && (fault != faultBusy && fault != faultOffline || c.sentAt < due && due < late)
			if _, err := a.store.db.Exec(`UPDATE cloud SET failed_at = $2, fault = $3, told = told OR $4 WHERE kind = $1`, c.kind, time.Now().Unix(), fault, tell); err != nil {
				return err
			}
			if tell {
				a.tell(0, func(s scope) message {
					if !s.admin {
						return message{}
					}
					return message{title: "Bản sao lưu chưa lên được " + cloudNames[c.kind], body: cloudReason(c.kind, fault)}
				})
			}
			continue
		}
		if _, err := a.store.db.Exec(`UPDATE cloud SET sent_at = $2, failed_at = 0, fault = '', told = false WHERE kind = $1`, c.kind, time.Now().Unix()); err != nil {
			return err
		}
		slog.Info("backup sent", "cloud", c.kind, "bytes", info.Size())
	}
	return nil
}

// sendTo sends one, looks whether all of it arrived, and only then drops this server's oldest.
func (a *app) sendTo(ctx context.Context, c cloud, name string, file io.ReaderAt, size int64, keep int) error {
	at, err := a.openCloud(ctx, c)
	if err != nil {
		return err
	}
	if err := at.put(ctx, name, file, size); err != nil {
		return err
	}
	list, err := a.cloudFiles(ctx, at)
	if err != nil {
		return err
	}
	if i := slices.IndexFunc(list, func(f cloudFile) bool { return f.Name == name }); i < 0 || list[i].Size != size {
		if i >= 0 { // otherwise it would count as one of those that are kept
			at.remove(ctx, list[i].ID)
		}
		return faultCut
	}
	for _, f := range list {
		if !f.Mine {
			continue
		}
		if keep--; keep < 0 {
			if err := at.remove(ctx, f.ID); err != nil { // it is tried again next time
				slog.Warn("old backup not removed", "cloud", c.kind, "fault", string(faultOf(err)))
			}
		}
	}
	return nil
}

// watchClouds sends what is due, also when the server or the line was down at that hour.
func (a *app) watchClouds(ctx context.Context) {
	for sleep(ctx, time.Minute) {
		if err := a.sendDue(ctx, time.Now()); err != nil {
			slog.Error("backup for the cloud failed", "err", err)
			sleep(ctx, cloudPause)
		}
	}
}

func (a *app) sendDue(ctx context.Context, now time.Time) error {
	plan, err := a.store.backupPlan()
	if err != nil || !plan.On {
		return err
	}
	password, err := a.store.cloudPassword()
	if err != nil || password == "" {
		return err
	}
	list, err := a.store.clouds()
	if err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(c cloud) bool {
		return c.sentAt >= plan.lastDue(now).Unix() || now.Sub(time.Unix(c.failedAt, 0)) < cloudPause
	})
	if len(list) == 0 || !a.sending.TryLock() {
		return nil
	}
	defer a.sending.Unlock()
	work, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	return a.sendToClouds(work, list, password)
}

/* ---------- for admins ---------- */

type cloudRow struct {
	Kind      string     `json:"kind"`
	Name      string     `json:"name"`
	Connected bool       `json:"connected"`
	Account   string     `json:"account"`
	SentAt    int64      `json:"sentAt"` // 0: never yet
	FailedAt  int64      `json:"failedAt"`
	Fault     cloudFault `json:"fault"`
	Reason    string     `json:"reason"`   // the fault in words
	ClientID  string     `json:"clientId"` // of the connection, otherwise of signing in
	Ready     bool       `json:"ready"`    // the client of signing in can be used
	Redirect  string     `json:"redirect"` // to paste at Google or Microsoft
	Address   string     `json:"address"`
	Bucket    string     `json:"bucket"`
	Personal  bool       `json:"personal"` // OneDrive of a person, not of an organisation
}

func (a *app) listClouds(w http.ResponseWriter, r *request) error {
	password, err := a.store.cloudPassword()
	if err != nil {
		return err
	}
	list, err := a.store.clouds()
	if err != nil {
		return err
	}
	plan, err := a.store.backupPlan()
	if err != nil {
		return err
	}
	rows := []cloudRow{}
	for _, kind := range []string{"google", "onedrive", "s3"} {
		row := cloudRow{Kind: kind, Name: cloudNames[kind]}
		if kind != "s3" {
			row.Redirect = a.public + "/auth/" + cloud{kind: kind}.signIn() + "/callback"
			if p := a.providerFor(kind); p != nil {
				row.Ready, row.ClientID = true, p.oauth.ClientID
			}
		}
		if i := slices.IndexFunc(list, func(c cloud) bool { return c.kind == kind }); i >= 0 {
			c := list[i]
			row.Connected, row.Account, row.SentAt, row.FailedAt, row.Fault = true, c.account, c.sentAt, c.failedAt, c.fault
			row.ClientID, row.Address, row.Bucket, row.Personal = c.ClientID, c.Address, c.Bucket, c.Authority == "consumers"
			if c.fault != "" {
				row.Reason = said(w, cloudReason(kind, c.fault))
			}
		}
		rows = append(rows, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"askCode": r.user.TOTPLastStep > 0, "password": password != "", "plan": plan, "clouds": rows})
	return nil
}

// providerFor is the way of signing in that has a client this cloud can use too.
func (a *app) providerFor(kind string) *provider {
	list := a.currentProviders()
	if i := slices.IndexFunc(list, func(p *provider) bool { return p.ID == (cloud{kind: kind}).signIn() }); i >= 0 {
		return list[i]
	}
	return nil
}

// putCloudPassword concerns only backups sent from now on.
func (a *app) putCloudPassword(w http.ResponseWriter, r *request) error {
	var in struct{ Password, Code string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if len([]rune(in.Password)) < minPassword {
		return badRequest("Mật khẩu của file cần ít nhất 10 ký tự.")
	}
	if err := a.sureItIs(r, in.Code); err != nil {
		return err
	}
	if _, err := a.store.db.ExecContext(r.Context(), `INSERT INTO cloud_password VALUES (1, $1) ON CONFLICT (id) DO UPDATE SET password_enc = excluded.password_enc`, a.store.seal([]byte(in.Password))); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// connectCloud answers with the page where the admin lets the server in. S3 has no such page, so its key is tried and saved at once.
func (a *app) connectCloud(w http.ResponseWriter, r *request) error {
	var in struct {
		ClientID, Secret, Address, Bucket, Code string
		Personal                                bool
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	c := cloud{kind: r.PathValue("kind"), cloudSettings: cloudSettings{ClientID: strings.TrimSpace(in.ClientID), Secret: strings.TrimSpace(in.Secret)}}
	if cloudNames[c.kind] == "" {
		return errNotFound
	}
	old, err := a.store.cloud(c.kind)
	if err != nil && !errors.Is(err, errNotFound) {
		return err
	}
	if c.kind == "s3" {
		return a.connectS3(w, r, c, old, in.Address, in.Bucket, in.Code)
	}
	p := a.providerFor(c.kind)
	if c.kind == "onedrive" {
		c.Authority = "consumers"
		if !in.Personal {
			if p == nil {
				return cloudRefusal("OneDrive của công ty dùng chung cài đặt với Đăng nhập Microsoft. Hãy thiết lập Đăng nhập Microsoft trước.")
			}
			c.ClientID, c.Authority = "", strings.TrimSuffix(strings.TrimPrefix(p.issuer, "https://login.microsoftonline.com/"), "/v2.0")
		} else {
			p = nil // the client of signing in belongs to an organisation
		}
	}
	switch {
	case c.ClientID == "" && p != nil:
		c.ClientID, c.Secret = p.oauth.ClientID, p.oauth.ClientSecret
	case c.ClientID == "" && old.ClientID != "" && old.Authority == c.Authority:
		c.ClientID, c.Secret = old.ClientID, old.Secret
	case c.Secret == "" && c.ClientID == old.ClientID:
		c.Secret = old.Secret
	}
	if c.kind == "google" && !strings.HasSuffix(c.ClientID, ".apps.googleusercontent.com") {
		return badRequest("Client ID của Google có đuôi .apps.googleusercontent.com. Hãy sao chép lại.")
	}
	if c.kind == "onedrive" && !objectID.MatchString(strings.ToLower(c.ClientID)) {
		return badRequest("Hãy sao chép đúng Application (client) ID, dạng 8-4-4-4-12 ký tự.")
	}
	if c.Secret == "" {
		return badRequest("Hãy nhập client secret.")
	}
	if err := a.sureItIs(r, in.Code); err != nil {
		return err
	}
	key := a.auth.add(a.auth.trials, &login{provider: &provider{ID: c.signIn(), Name: cloudNames[c.kind], oauth: *c.oauth(a.public)}, cloud: &cloudTrial{c, r.user.ID}, expires: time.Now().Add(loginTTL)})
	writeJSON(w, http.StatusOK, map[string]string{"url": "/auth/" + c.signIn() + "/start?try=" + url.QueryEscape(key)})
	return nil
}

func (a *app) connectS3(w http.ResponseWriter, r *request, c, old cloud, address, bucket, code string) error {
	at, err := url.Parse(strings.TrimSpace(address))
	if err != nil || at.Scheme != "https" || at.Host == "" || at.User != nil {
		return badRequest("Địa chỉ cần bắt đầu bằng https://, ví dụ https://s3.us-west-004.backblazeb2.com.")
	}
	c.Address, c.Bucket = "https://"+strings.ToLower(at.Host), firstNonEmpty(strings.TrimSpace(bucket), strings.Trim(at.Path, "/")) // Cloudflare shows both as one address
	if !bucketName.MatchString(c.Bucket) {
		return badRequest("Hãy nhập đúng tên bucket, chỉ gồm chữ thường, số, dấu chấm và gạch ngang.")
	}
	if c.ClientID == "" {
		return badRequest("Hãy nhập Access key và Secret key.")
	}
	if c.Secret == "" && c.ClientID == old.ClientID && c.Address == old.Address { // never sent to another address
		c.Secret = old.Secret
	}
	if c.Secret == "" {
		return badRequest("Hãy nhập Access key và Secret key.")
	}
	c.account = c.Bucket + ", " + at.Hostname()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if _, err := (s3Store{c.cloudSettings}).list(ctx); err != nil {
		return cloudRefusal(cloudReason(c.kind, faultOf(err)))
	}
	if err := a.sureItIs(r, code); err != nil {
		return err
	}
	if err := a.store.saveCloud(c); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type cloudTrial struct {
	cloud cloud
	by    int64
}

// finishCloud comes after the admin has let the server in at Google or Microsoft. Nobody is signed in.
func (a *app) finishCloud(w http.ResponseWriter, r *http.Request, l *login, key string) {
	refuse := func(status int, message string) { loginPage(w, status, page{Error: message}) }
	if a.auth.find(a.auth.logins, key, true) == nil {
		refuse(http.StatusBadRequest, "Phiên kết nối đã được dùng. Hãy kết nối lại từ Cài đặt.")
		return
	}
	if u, err := a.store.userByID(l.cloud.by); err != nil || u.Role != admin {
		refuse(http.StatusForbidden, "Quyền truy cập đã thay đổi. Hãy đăng nhập lại.")
		return
	}
	c := l.cloud.cloud
	if r.URL.Query().Get("code") == "" {
		slog.Warn("cloud not connected", "cloud", c.kind, "said", r.URL.Query().Get("error"))
		refuse(http.StatusForbidden, "Chưa kết nối vì bạn chưa cho phép Buddy Vision lưu file. Hãy quay lại Cài đặt và thử lại.")
		return
	}
	ctx, cancel := context.WithTimeout(context.WithValue(r.Context(), oauth2.HTTPClient, cloudClient), 30*time.Second)
	defer cancel()
	token, err := l.provider.oauth.Exchange(ctx, r.URL.Query().Get("code"), oauth2.VerifierOption(l.verifier))
	if err != nil {
		refuse(http.StatusForbidden, cloudReason(c.kind, faultOf(err)))
		return
	}
	granted, _ := token.Extra("scope").(string)
	if token.RefreshToken == "" || c.kind == "google" && !strings.Contains(granted, "drive.file") {
		refuse(http.StatusForbidden, "Chưa kết nối vì bạn chưa cho phép Buddy Vision lưu file. Hãy quay lại Cài đặt và thử lại.")
		return
	}
	c.Refresh = token.RefreshToken
	c.account = accountOf(token)
	if err := a.store.saveCloud(c); err != nil {
		slog.Error("cloud not saved", "err", err)
		refuse(http.StatusInternalServerError, "Máy chủ gặp lỗi. Hãy thử lại sau.")
		return
	}
	slog.Info("cloud connected", "cloud", c.kind, "user", l.cloud.by)
	http.SetCookie(w, &http.Cookie{Name: loginCookie, Path: "/", Secure: true, HttpOnly: true, MaxAge: -1})
	to := appCallback + "?saved=cloud"
	if l.web {
		to = "/?saved=cloud#/settings/backup"
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// accountOf reads whose account it is, only to show it. It came straight from Google or Microsoft, so the signature isn't checked.
func accountOf(token *oauth2.Token) string {
	raw, _ := token.Extra("id_token").(string)
	var claims struct {
		Email    string `json:"email"`
		Username string `json:"preferred_username"`
	}
	if parts := strings.Split(raw, "."); len(parts) == 3 {
		body, _ := base64.RawURLEncoding.DecodeString(parts[1])
		json.Unmarshal(body, &claims)
	}
	return firstNonEmpty(claims.Email, claims.Username)
}

// removeCloud only forgets it. The backups there stay.
func (a *app) removeCloud(w http.ResponseWriter, r *request) error {
	res, err := a.store.db.ExecContext(r.Context(), `DELETE FROM cloud WHERE kind = $1`, r.PathValue("kind"))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// sendCloudsNow answers 204 when it tried them all. How each went is in the list.
func (a *app) sendCloudsNow(w http.ResponseWriter, r *request) error {
	password, err := a.store.cloudPassword()
	if err != nil {
		return err
	}
	list, err := a.store.clouds()
	if err != nil {
		return err
	}
	if password == "" || len(list) == 0 {
		return cloudRefusal("Hãy kết nối một nơi lưu và đặt mật khẩu trước.")
	}
	if !a.sending.TryLock() {
		return cloudRefusal("Máy chủ đang gửi một bản lên cloud. Hãy chờ xong rồi thử lại.")
	}
	defer a.sending.Unlock()
	if err := a.sendToClouds(context.WithoutCancel(r.Context()), list, password); err != nil {
		slog.Error("backup for the cloud failed", "err", err)
		return backupRefusal("Chưa sao lưu được. Có thể ổ đĩa của máy chủ đã đầy.")
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) listCloudFiles(w http.ResponseWriter, r *request) error {
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	_, list, err := a.lookInCloud(ctx, r.PathValue("kind"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

func (a *app) lookInCloud(ctx context.Context, kind string) (cloudStore, []cloudFile, error) {
	c, err := a.store.cloud(kind)
	if err != nil {
		return nil, nil, err
	}
	at, err := a.openCloud(ctx, c)
	if err != nil {
		return nil, nil, cloudRefusal(cloudReason(kind, faultOf(err)))
	}
	list, err := a.cloudFiles(ctx, at)
	if err != nil {
		return nil, nil, cloudRefusal(cloudReason(kind, faultOf(err)))
	}
	return at, list, nil
}

// restoreCloud brings a backup back from there. Without a password it tries the one in use.
func (a *app) restoreCloud(w http.ResponseWriter, r *request) error {
	var in struct{ File, Password, Code string }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	kind := r.PathValue("kind")
	if in.Password == "" {
		var err error
		if in.Password, err = a.store.cloudPassword(); err != nil {
			return err
		}
		if in.Password == "" {
			return badRequest("Hãy nhập mật khẩu của file sao lưu.")
		}
	}
	at, list, err := a.lookInCloud(r.Context(), kind)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(f cloudFile) bool { return f.ID == in.File })
	if i < 0 {
		return cloudRefusal(cloudReason(kind, faultGone))
	}
	if err := a.sureItIs(r, in.Code); err != nil {
		return err
	}
	folder := ""
	if canSaveBackups() {
		folder = backupDir
	}
	temp, err := os.CreateTemp(folder, "new-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	body, err := at.get(r.Context(), in.File)
	if err != nil {
		return cloudRefusal(cloudReason(kind, faultOf(err)))
	}
	defer body.Close()
	if n, err := io.Copy(temp, io.LimitReader(body, maxBackupSize)); err != nil || n != list[i].Size {
		slog.Warn("backup not received", "cloud", kind, "bytes", n, "of", list[i].Size)
		return backupRefusal("Chưa nhận được trọn file. Hãy thử lại.")
	}
	if _, err := temp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return a.goBack(w, r, temp, in.Password)
}
