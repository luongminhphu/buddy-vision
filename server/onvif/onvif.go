// Package onvif talks to one camera: SOAP with its two ways to sign in, what it detects, and its picture. The server uses it,
// and so do the spokes, which look after the cameras of their home while the server is out of reach.
package onvif

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	ErrAuth        = errors.New("camera rejected the username or password")
	ErrUnreachable = errors.New("camera is unreachable")
	ErrNotONVIF    = errors.New("no ONVIF service at this address")
	ErrUnsupported = errors.New("camera does not support this")
)

// Fault is what a camera has to say.
type Fault struct{ Reason string }

func (f Fault) Error() string { return "camera fault: " + f.Reason }

const (
	Schema  = "http://www.onvif.org/ver10/schema"
	Device  = "http://www.onvif.org/ver10/device/wsdl"
	Media   = "http://www.onvif.org/ver10/media/wsdl"
	PTZ     = "http://www.onvif.org/ver20/ptz/wsdl"
	Imaging = "http://www.onvif.org/ver20/imaging/wsdl"
)

// Client is one camera and the account on it.
type Client struct {
	Web         *http.Client // decides which addresses may be asked at all
	Device      string       // the address of its device service
	Username    string
	Password    string
	ClockOffset time.Duration // its clock against this machine's: a digest carries the time
}

// Node is a generic XML element: ONVIF answers are read by path and, for encoder settings,
// written back whole so that fields this server does not know survive.
type Node struct {
	XMLName  xml.Name
	Attrs    []xml.Attr `xml:",any,attr"`
	Content  string     `xml:",chardata"`
	Children []*Node    `xml:",any"`
}

// All finds the elements at a path, by their names without the namespace. It may be asked of nil, and so may the others.
func (n *Node) All(path ...string) []*Node {
	if n == nil {
		return nil
	}
	if len(path) == 0 {
		return []*Node{n}
	}
	var found []*Node
	for _, c := range n.Children {
		if c.XMLName.Local == path[0] {
			found = append(found, c.All(path[1:]...)...)
		}
	}
	return found
}

func (n *Node) Get(path ...string) *Node {
	if found := n.All(path...); len(found) > 0 {
		return found[0]
	}
	return nil
}

func (n *Node) Text(path ...string) string {
	if found := n.Get(path...); found != nil {
		return strings.TrimSpace(found.Content)
	}
	return ""
}

func (n *Node) Attr(name string) string {
	if n != nil {
		for _, a := range n.Attrs {
			if a.Name.Local == name {
				return a.Value
			}
		}
	}
	return ""
}

// Write emits the element as XML; parent is the namespace already in scope.
func (n *Node) Write(b *strings.Builder, parent string) {
	b.WriteString("<" + n.XMLName.Local)
	if n.XMLName.Space != parent {
		fmt.Fprintf(b, ` xmlns="%s"`, Esc(n.XMLName.Space))
	}
	for _, a := range n.Attrs {
		if a.Name.Space == "" && a.Name.Local != "xmlns" {
			fmt.Fprintf(b, ` %s="%s"`, a.Name.Local, Esc(a.Value))
		}
	}
	b.WriteString(">")
	if len(n.Children) == 0 {
		b.WriteString(Esc(strings.TrimSpace(n.Content)))
	}
	for _, c := range n.Children {
		c.Write(b, n.XMLName.Space)
	}
	b.WriteString("</" + n.XMLName.Local + ">")
}

func Esc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// SameHost pins an address the camera reports to the host we were told to talk to: cameras
// behind NAT report their inner address, and a hostile one could point us elsewhere.
func (c *Client) SameHost(raw string) string {
	u, err := url.Parse(raw)
	base, baseErr := url.Parse(c.Device)
	if raw == "" || err != nil || baseErr != nil {
		return ""
	}
	port := u.Port()
	u.Host = base.Hostname()
	if strings.Contains(u.Host, ":") {
		u.Host = "[" + u.Host + "]"
	}
	if port != "" {
		u.Host += ":" + port
	}
	u.User = nil
	return u.String()
}

func (c *Client) Call(ctx context.Context, addr, ns, op, body string) (*Node, error) {
	return c.SOAP(ctx, addr, ns, op, body, true)
}

func (c *Client) SOAP(ctx context.Context, addr, ns, op, body string, auth bool) (*Node, error) {
	return c.Send(ctx, addr, ns, op, body, auth, ns+"/"+op, "")
}

var notImplemented = regexp.MustCompile(`(?i)ActionNotSupported|not (been )?implemented`)

// Send makes one SOAP request. body holds the operation's children, in the operation's namespace.
func (c *Client) Send(ctx context.Context, addr, ns, op, body string, auth bool, action, header string) (*Node, error) {
	if addr == "" {
		return nil, ErrUnsupported
	}
	if auth && c.Username != "" {
		header += c.securityHeader()
	}
	envelope := `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:tt="` + Schema + `">` +
		`<s:Header>` + header + `</s:Header><s:Body><` + op + ` xmlns="` + ns + `">` + body + `</` + op + `></s:Body></s:Envelope>`
	status, _, data, err := c.HTTP(ctx, http.MethodPost, addr, []byte(envelope),
		`application/soap+xml; charset=utf-8; action="`+action+`"`, 4<<20)
	if err != nil {
		return nil, err
	}
	var env Node
	if err := xml.Unmarshal(data, &env); err != nil || env.XMLName.Local != "Envelope" {
		if status == http.StatusUnauthorized {
			return nil, ErrAuth
		}
		return nil, fmt.Errorf("%w: %s got HTTP %d", ErrNotONVIF, op, status)
	}
	if fault := env.Get("Body", "Fault"); fault != nil {
		codes := fault.Text("Code", "Subcode", "Value") + fault.Text("Code", "Subcode", "Subcode", "Value") + fault.Text("faultcode")
		if strings.Contains(codes, "NotAuthorized") || strings.Contains(codes, "FailedAuthentication") || status == http.StatusUnauthorized {
			return nil, ErrAuth
		}
		reason := fault.Text("Reason", "Text")
		if reason == "" {
			reason = fault.Text("faultstring")
		}
		if notImplemented.MatchString(codes + " " + reason) {
			return nil, fmt.Errorf("%w: %w", ErrUnsupported, Fault{Reason: op + ": " + reason})
		}
		return nil, Fault{Reason: op + ": " + reason}
	}
	resp := env.Get("Body", op+"Response")
	if resp == nil {
		return nil, Fault{Reason: op + ": empty answer"}
	}
	return resp, nil
}

func (c *Client) securityHeader() string {
	nonce := make([]byte, 16)
	rand.Read(nonce)
	created := time.Now().Add(c.ClockOffset).UTC().Format("2006-01-02T15:04:05.000Z")
	h := sha1.New() // fixed by the WS-UsernameToken profile
	h.Write(nonce)
	io.WriteString(h, created+c.Password)
	const wsse = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-"
	return `<Security s:mustUnderstand="1" xmlns="` + wsse + `wssecurity-secext-1.0.xsd"><UsernameToken><Username>` + Esc(c.Username) +
		`</Username><Password Type="` + wsse + `username-token-profile-1.0#PasswordDigest">` + base64.StdEncoding.EncodeToString(h.Sum(nil)) +
		`</Password><Nonce EncodingType="` + wsse + `soap-message-security-1.0#Base64Binary">` + base64.StdEncoding.EncodeToString(nonce) +
		`</Nonce><Created xmlns="` + wsse + `wssecurity-utility-1.0.xsd">` + created + `</Created></UsernameToken></Security>`
}

// HTTP sends a request and, on a 401 challenge, repeats it once with HTTP Digest or Basic.
func (c *Client) HTTP(ctx context.Context, method, addr string, body []byte, contentType string, limit int64) (int, string, []byte, error) {
	authorization := ""
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, addr, bytes.NewReader(body))
		if err != nil {
			return 0, "", nil, err
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		resp, err := c.Web.Do(req)
		if err != nil {
			return 0, "", nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, limit))
		resp.Body.Close()
		if err != nil {
			return 0, "", nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 && c.Username != "" {
			authorization = Authorization(resp.Header.Values("WWW-Authenticate"), method, req.URL.RequestURI(), c.Username, c.Password)
			if authorization != "" {
				continue
			}
		}
		return resp.StatusCode, resp.Header.Get("Content-Type"), data, nil
	}
}

var challengeParam = regexp.MustCompile(`(\w+)=(?:"([^"]*)"|([^\s,]+))`)

func Authorization(challenges []string, method, uri, username, password string) string {
	basic := ""
	for _, ch := range challenges {
		scheme, rest, _ := strings.Cut(ch, " ")
		if strings.EqualFold(scheme, "Basic") {
			basic = "Basic " + base64.StdEncoding.EncodeToString([]byte(username+":"+password))
		}
		if !strings.EqualFold(scheme, "Digest") {
			continue
		}
		p := map[string]string{}
		for _, m := range challengeParam.FindAllStringSubmatch(rest, -1) {
			p[strings.ToLower(m[1])] = m[2] + m[3]
		}
		var newHash func() hash.Hash
		switch strings.ToUpper(p["algorithm"]) {
		case "", "MD5":
			newHash = md5.New
		case "SHA-256":
			newHash = sha256.New
		default:
			continue
		}
		sum := func(s string) string {
			h := newHash()
			io.WriteString(h, s)
			return hex.EncodeToString(h.Sum(nil))
		}
		ha1, ha2 := sum(username+":"+p["realm"]+":"+password), sum(method+":"+uri)
		out := fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s"`, username, p["realm"], p["nonce"], uri)
		if p["qop"] != "" {
			cnonce := rand.Text()
			out += fmt.Sprintf(`, qop=auth, nc=00000001, cnonce="%s", response="%s"`, cnonce,
				sum(ha1+":"+p["nonce"]+":00000001:"+cnonce+":auth:"+ha2))
		} else {
			out += fmt.Sprintf(`, response="%s"`, sum(ha1+":"+p["nonce"]+":"+ha2))
		}
		if p["algorithm"] != "" {
			out += ", algorithm=" + p["algorithm"]
		}
		if p["opaque"] != "" {
			out += fmt.Sprintf(`, opaque="%s"`, p["opaque"])
		}
		return out
	}
	return basic
}

func ParseUTC(n *Node) (time.Time, bool) {
	var v [6]int
	for i, path := range [][]string{{"Date", "Year"}, {"Date", "Month"}, {"Date", "Day"}, {"Time", "Hour"}, {"Time", "Minute"}, {"Time", "Second"}} {
		x, err := strconv.Atoi(n.Text(path...))
		if err != nil {
			return time.Time{}, false
		}
		v[i] = x
	}
	return time.Date(v[0], time.Month(v[1]), v[2], v[3], v[4], v[5], 0, time.UTC), true
}

// Picture fetches a snapshot from the address that the camera gave for it.
func (c *Client) Picture(ctx context.Context, addr string) ([]byte, string, error) {
	status, _, data, err := c.HTTP(ctx, http.MethodGet, addr, nil, "", 10<<20)
	if err != nil {
		return nil, "", err
	}
	if status == http.StatusUnauthorized {
		return nil, "", ErrAuth
	}
	// Trust the bytes, not the camera's header: this is served from our own origin.
	kind := http.DetectContentType(data)
	if status != http.StatusOK || !strings.HasPrefix(kind, "image/") {
		return nil, "", Fault{Reason: fmt.Sprintf("snapshot: HTTP %d, %s", status, kind)}
	}
	return data, kind, nil
}

// Clock says how far the camera's clock is ahead of this machine's. It needs no password.
func (c *Client) Clock(ctx context.Context) (ahead time.Duration, err error) {
	r, err := c.SOAP(ctx, c.Device, Device, "GetSystemDateAndTime", "", false)
	if err != nil {
		return 0, err
	}
	t, ok := ParseUTC(r.Get("SystemDateAndTime", "UTCDateTime"))
	if !ok {
		return 0, ErrUnsupported
	}
	return time.Until(t), nil
}

// Order gives one of the commands that switch what hangs on a camera: relay/<token>, device/aux, or ptz/aux, which also needs
// the address of the PTZ service and the element with the token of a profile that moves.
func (c *Client) Order(ctx context.Context, option, value, ptz, profile string) error {
	var err error
	if relay, ok := strings.CutPrefix(option, "relay/"); ok {
		_, err = c.Call(ctx, c.Device, Device, "SetRelayOutputState", `<RelayOutputToken>`+Esc(relay)+`</RelayOutputToken><LogicalState>`+Esc(value)+`</LogicalState>`)
	} else if option == "device/aux" {
		_, err = c.Call(ctx, c.Device, Device, "SendAuxiliaryCommand", `<AuxiliaryCommand>`+Esc(value)+`</AuxiliaryCommand>`)
	} else if option == "ptz/aux" {
		_, err = c.Call(ctx, ptz, PTZ, "SendAuxiliaryCommand", profile+`<AuxiliaryData>`+Esc(value)+`</AuxiliaryData>`)
	} else {
		err = ErrUnsupported
	}
	return err
}
