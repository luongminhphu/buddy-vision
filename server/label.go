package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/aes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// The QR code on a camera's label has its serial number, which the camera also tells on the network, and with Imou and
// Ezviz the password it left the factory with. So scanning it is all it takes to add a camera. The phone only sends the
// text of the code: a new kind of label needs no new app.

type cameraLabel struct {
	brand, serial, model string
	password             string // empty when the label has none that opens the camera
}

var (
	serialAlone = regexp.MustCompile(`^[0-9A-Z]{15}$`) // Dahua and Imou
	ezvizSerial = regexp.MustCompile(`^[A-Z]{0,2}\d{7,9}$`)
	ezvizCode   = regexp.MustCompile(`^[A-Z]{6}$`)
)

// readLabel knows two kinds of label:
//
//	Imou and Dahua    {SN:7H0…,DT:IPC-C22EP-A-imou,SC:L2…,NC:005}, on some models without SC, or with PID instead of DT
//	Ezviz, Hikvision  lines: a web address, the serial number, the verification code, the model
func readLabel(text string) (cameraLabel, bool) {
	text = strings.TrimSpace(text)
	if inside, ok := strings.CutPrefix(text, "{"); ok {
		fields := map[string]string{}
		for part := range strings.SplitSeq(strings.TrimSuffix(inside, "}"), ",") {
			key, value, _ := strings.Cut(part, ":")
			fields[strings.ToUpper(strings.TrimSpace(key))] = strings.TrimSpace(value)
		}
		l := cameraLabel{brand: "imou", serial: fields["SN"], model: fields["DT"], password: fields["SC"]}
		if brandOf(l.model) == "dahua" { // the owner chose its password at the first start
			l.brand, l.password = "dahua", ""
		}
		return l, len(l.serial) >= 8
	}
	if serialAlone.MatchString(text) {
		return cameraLabel{brand: "imou", serial: text}, true
	}
	lines := strings.FieldsFunc(text, func(r rune) bool { return r == '\r' || r == '\n' })
	for i := range len(lines) - 1 {
		serial, code := strings.TrimSpace(lines[i]), strings.TrimSpace(lines[i+1])
		if !ezvizSerial.MatchString(serial) || !ezvizCode.MatchString(code) {
			continue
		}
		l := cameraLabel{brand: "ezviz", serial: serial, password: code}
		if i+2 < len(lines) {
			l.model = strings.TrimSpace(lines[i+2])
		}
		if brandOf(l.model) == "hikvision" { // there the code is only for the maker's cloud
			l.brand, l.password = "hikvision", ""
		}
		return l, true
	}
	return cameraLabel{}, false
}

func (l cameraLabel) name() string {
	model := strings.TrimPrefix(strings.TrimSuffix(l.model, "-imou"), "IPC-")
	brand := map[string]string{"imou": "Imou", "ezviz": "Ezviz", "dahua": "Dahua", "hikvision": "Hikvision"}[l.brand]
	return strings.TrimSpace(brand + " " + model)
}

// labelAnswer is what came of a label, or what it still takes.
type labelAnswer struct {
	State   string        `json:"state"` // added, here, new, password, choose, closed, away or unknown
	Message string        `json:"message"`
	Name    string        `json:"name"`
	URL     string        `json:"url"`     // where the camera is, for the next try
	Ask     bool          `json:"ask"`     // it takes a password from the person
	Choices []labelChoice `json:"choices"` // cameras it may be
	ID      string        `json:"id"`      // of the camera that was added
}

type labelChoice struct {
	URL  string `json:"url"`
	Name string `json:"name"`
	Host string `json:"host"`
}

// addByLabel finds the camera with this label in all homes and adds it. Each request tries one password at most once.
func (a *app) addByLabel(w http.ResponseWriter, r *request) error {
	var in struct {
		Text, URL, Password string
		New                 bool // the person agrees that the camera gets its first password
	}
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	l, ok := readLabel(in.Text)
	answer := labelAnswer{Name: l.name(), URL: in.URL, Choices: []labelChoice{}}
	reply := func(state, message string) error {
		answer.State, answer.Message = state, said(w, message)
		writeJSON(w, http.StatusOK, answer)
		return nil
	}
	if !ok {
		return reply("unknown", "Mã này không phải mã trên tem của Imou, Ezviz, Dahua hay Hikvision. Tem Tapo không có mật khẩu camera, hãy xem Hướng dẫn theo hãng.")
	}
	password := cmp.Or(in.Password, l.password)
	if in.URL == "" {
		here, err := a.labelHere(l)
		if err != nil {
			return err
		}
		if here != "" {
			answer.Name = here
			return reply("here", "Camera này đã có trong Buddy Vision.")
		}
		d, found := findSerial(r.Context(), l.serial)
		if !found {
			if answer.Choices, err = a.maybe(r, l); err != nil {
				return err
			}
			if len(answer.Choices) > 0 {
				return reply("choose", "Camera này không nói số sê-ri của nó trong mạng. Nó là camera nào dưới đây?")
			}
			return reply("away", "Chưa thấy camera này trong mạng nhà. Hãy cắm điện, nối camera vào cùng mạng với máy chủ rồi thử lại. Camera vừa đặt lại từ đầu cần cắm dây mạng.")
		}
		list := []discovered{d}
		if err := a.markAdded(list); err != nil {
			return err
		}
		answer.URL = d.URL
		if list[0].Added {
			return reply("here", "Camera này đã có trong Buddy Vision.")
		}
		if in.New = in.New && d.New; d.New && !in.New {
			if answer.Ask = !goodPassword(password); answer.Ask {
				return reply("new", "Camera này chưa có mật khẩu. Hãy đặt mật khẩu từ 8 đến 32 ký tự, có cả chữ và số.")
			}
			return reply("new", "Camera này chưa có mật khẩu. Buddy Vision sẽ đặt mã an toàn trên tem làm mật khẩu.")
		}
	}
	if password == "" {
		answer.Ask = true
		return reply("password", "Tem này không có mật khẩu. Hãy nhập mật khẩu của camera, tên đăng nhập là admin.")
	}
	host := hostOf(answer.URL)
	if host == "" {
		return badRequest("Địa chỉ camera không hợp lệ.")
	}
	var service string
	if in.New {
		var err error
		if service, err = setFirstPassword(r.Context(), host, password); err != nil {
			return err
		}
	} else if service, ok = findService(r.Context(), host); !ok {
		return reply("closed", "Đã thấy camera, nhưng nó chưa cho app khác xem. Hãy bật ONVIF hoặc Local Service trong app của hãng rồi thử lại.")
	}
	name, err := a.freeName(l)
	if err != nil {
		return err
	}
	cam, err := a.connect(r.Context(), camera{ID: rand.Text(), Name: name, URL: service, Username: "admin", Password: password})
	if errors.Is(err, errCameraAuth) {
		answer.Ask = true
		if in.Password != "" {
			return reply("password", "Camera không nhận mật khẩu này. Đừng thử nhiều lần, vì camera có thể tạm khoá.")
		}
		return reply("password", "Mã trên tem không còn đúng, vì mật khẩu đã được đổi. Hãy nhập mật khẩu thiết bị bạn đã đặt trong app của hãng.")
	}
	if err != nil {
		return err
	}
	answer.Name, answer.URL, answer.ID = cam.Name, cam.URL, cam.ID
	return reply("added", "Đã thêm. Camera kết nối thẳng trong mạng nhà.")
}

// labelHere returns the name of a camera that already opens with the code of this label, which no other camera has.
func (a *app) labelHere(l cameraLabel) (string, error) {
	if l.password == "" {
		return "", nil
	}
	list, err := a.store.cameras()
	if err != nil {
		return "", err
	}
	for _, c := range list {
		c, err := a.store.camera(c.ID) // with its password
		if err != nil {
			return "", err
		}
		if c.Password == l.password {
			return c.Name, nil
		}
	}
	return "", nil
}

// freeName tells cameras of one model apart by the end of their serial numbers.
func (a *app) freeName(l cameraLabel) (string, error) {
	list, err := a.store.cameras()
	if err != nil {
		return "", err
	}
	if name := l.name(); !slices.ContainsFunc(list, func(c camera) bool { return c.Name == name }) {
		return name, nil
	}
	return l.name() + " " + l.serial[len(l.serial)-4:], nil
}

// findSerial asks all homes at once which camera has this serial number.
func findSerial(ctx context.Context, serial string) (found discovered, ok bool) {
	var mu sync.Mutex
	look := func(ask netAsker, url func(ip string) string) {
		for ip, d := range askMakers(ctx, ask) {
			if d.Serial == "" || !strings.HasSuffix(strings.ToUpper(d.Serial), strings.ToUpper(serial)) {
				continue
			}
			d.URL, d.Closed = url(ip), true // only the host is sure so far
			mu.Lock()
			found, ok = d, true
			mu.Unlock()
		}
	}
	var wg spoke.Group
	wg.Go(func() { look(askHere, onvifURL) })
	wg.Go(func() {
		hub.each(func(s *spokeLink) {
			look(s.questions, func(ip string) string { return onvifURL(spokeHost(ip, s.id)) })
		})
	})
	wg.Wait()
	return found, ok
}

// maybe are the cameras of the label's brand that are not here yet and didn't tell their serial numbers.
func (a *app) maybe(r *request, l cameraLabel) ([]labelChoice, error) {
	list, err := lookAround(r.Context(), networksToScan(clientIP(r.Request), homeNetworks()), true)
	if err != nil {
		return nil, err
	}
	if err := a.markAdded(list); err != nil {
		return nil, err
	}
	choices := []labelChoice{}
	for _, d := range list {
		if !d.Added && d.Serial == "" && d.Brand == l.brand {
			choices = append(choices, labelChoice{URL: d.URL, Name: firstNonEmpty(d.Name, d.Model, d.Maker), Host: plainHost(hostOf(d.URL))})
		}
	}
	return choices, nil
}

/* ---------- the first password of a Dahua or Imou camera ---------- */

// A camera that was reset has no password, and opens nothing before it gets one. Dahua's own tool gives it over the same
// port that finds cameras. Dahua publishes nothing about it; the messages are described, with what real Imou cameras
// answered, at github.com/IFR-RFI/imou-local-control (docs/PROTOCOL.md).

var bootWait = 2 * time.Second // between questions; the camera goes silent when asked too fast

// goodPassword is what these cameras accept: 8 to 32 characters of two kinds, and none that breaks their own programs.
func goodPassword(s string) bool {
	kinds := map[int]bool{}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			kinds[0] = true
		case r >= 'a' && r <= 'z':
			kinds[1] = true
		case r >= 'A' && r <= 'Z':
			kinds[2] = true
		case r <= ' ' || r > '~' || strings.ContainsRune(`'";:&\`, r):
			return false
		}
	}
	return len(s) >= 8 && len(s) <= 32 && len(kinds) >= 2
}

// setFirstPassword gives the camera at this address its password, and returns the service it then opens.
func setFirstPassword(ctx context.Context, host, password string) (string, error) {
	if !goodPassword(password) {
		return "", badRequest("Mật khẩu mới cần từ 8 đến 32 ký tự, có cả chữ và số, không có dấu cách và các dấu ' \" ; : & \\.")
	}
	ask := askHere
	if id, far := spokeOf(host); far {
		s := hub.get(id)
		if s == nil {
			return "", errSpokeAway
		}
		ask = s.questions
	}
	refused := apiError{http.StatusBadGateway, "first_password", "Camera chưa nhận mật khẩu. Hãy rút điện camera, cắm lại, đợi một phút rồi thử lại."}
	mac := ""
	for _, answer := range ask(ctx, askDahua()) {
		var m struct{ MAC string }
		if d, ok := readDahua(answer.Data); ok && d.New && answer.From == plainHost(host) && dahuaSays(answer.Data, &m) {
			mac = m.MAC
		}
	}
	if mac == "" { // never touch a camera that has a password
		return "", apiError{http.StatusConflict, "not_new", "Camera này đã có mật khẩu hoặc không còn trả lời. Hãy quét lại."}
	}
	var key *rsa.PublicKey
	for _, answer := range ask(ctx, tellDahua(jsonLine(map[string]any{"mac": mac, "method": "Security.getEncryptInfo", "params": map[string]any{"uni": 1}}))) {
		var m struct {
			MAC    string
			Params struct{ Pub string }
		}
		if dahuaSays(answer.Data, &m) && (m.MAC == "" || strings.EqualFold(m.MAC, mac)) && answer.From == plainHost(host) && m.Params.Pub != "" {
			key = dahuaKey(m.Params.Pub)
		}
	}
	if key == nil {
		return "", refused
	}
	sealed, err := sealAccount(key, password)
	if err != nil {
		slog.Error("first password", "err", err)
		return "", refused
	}
	sealed["uni"] = 1
	done := false
	for _, answer := range ask(ctx, tellDahua(jsonLine(map[string]any{"id": 1, "mac": mac, "method": "DevInit.account", "params": sealed}))) {
		var m struct {
			Method string
			Params struct{ Result bool }
			Result bool
		}
		if dahuaSays(answer.Data, &m) && answer.From == plainHost(host) && m.Method == "client.notifyDevInit" {
			done = done || m.Params.Result || m.Result
		}
	}
	if !done {
		return "", refused
	}
	for range 10 { // its services start now
		if service, ok := findService(ctx, host); ok {
			return service, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(bootWait):
		}
	}
	return "", apiError{http.StatusBadGateway, "slow_start", "Đã đặt mật khẩu, nhưng camera chưa mở kết nối. Đợi một phút rồi quét lại tem."}
}

func jsonLine(v any) string {
	body, _ := json.Marshal(v)
	return string(body) + "\x00"
}

func dahuaSays(data []byte, into any) bool {
	at := bytes.IndexByte(data, '{')
	return at >= 0 && json.NewDecoder(bytes.NewReader(data[at:])).Decode(into) == nil
}

// dahuaKey reads "N:<hex>,E:010001".
func dahuaKey(s string) *rsa.PublicKey {
	n, e, _ := strings.Cut(strings.TrimPrefix(s, "N:"), ",E:")
	modulus, ok := new(big.Int).SetString(n, 16)
	exponent, ok2 := new(big.Int).SetString(e, 16)
	if !ok || !ok2 || modulus.BitLen() < 1024 || modulus.BitLen() > 8192 || !exponent.IsInt64() || exponent.Int64() < 3 || exponent.Int64() > 1<<31-1 {
		return nil
	}
	return &rsa.PublicKey{N: modulus, E: int(exponent.Int64())}
}

// sealAccount hides the password as the camera wants it: AES in ECB, with a key of its own that RSA hides.
func sealAccount(pub *rsa.PublicKey, password string) (map[string]any, error) {
	key := make([]byte, 16)
	rand.Read(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	salt, err := rsa.EncryptPKCS1v15(rand.Reader, pub, key)
	if err != nil {
		return nil, err
	}
	text := fmt.Appendf(nil, "{ \"Mail\" : \"\", \"name\" : \"admin\", \"pwd\" : \"%s\" }\n", password)
	text = append(text, make([]byte, (aes.BlockSize-len(text)%aes.BlockSize)%aes.BlockSize)...)
	for i := 0; i < len(text); i += aes.BlockSize {
		block.Encrypt(text[i:], text[i:])
	}
	return map[string]any{"cipher": "AES-128", "content": base64.StdEncoding.EncodeToString(text), "salt": hex.EncodeToString(salt)}, nil
}
