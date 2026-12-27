package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	nsDevice  = "http://www.onvif.org/ver10/device/wsdl"
	nsMedia   = "http://www.onvif.org/ver10/media/wsdl"
	nsPTZ     = "http://www.onvif.org/ver20/ptz/wsdl"
	nsImaging = "http://www.onvif.org/ver20/imaging/wsdl"
	nsSchema  = "http://www.onvif.org/ver10/schema"
)

var (
	errCameraAuth        = errors.New("camera rejected the username or password")
	errCameraUnreachable = errors.New("camera is unreachable")
	errNotONVIF          = errors.New("no ONVIF service at this address")
	errUnsupported       = errors.New("camera does not support this")
)

type cameraFault struct{ reason string }

func (f cameraFault) Error() string { return "camera fault: " + f.reason }

// node is a generic XML element: ONVIF answers are read by path and, for encoder settings,
// written back whole so that fields this server does not know survive.
type node struct {
	XMLName  xml.Name
	Attrs    []xml.Attr `xml:",any,attr"`
	Text     string     `xml:",chardata"`
	Children []*node    `xml:",any"`
}

func (n *node) all(path ...string) []*node {
	if n == nil {
		return nil
	}
	if len(path) == 0 {
		return []*node{n}
	}
	var found []*node
	for _, c := range n.Children {
		if c.XMLName.Local == path[0] {
			found = append(found, c.all(path[1:]...)...)
		}
	}
	return found
}

func (n *node) get(path ...string) *node {
	if found := n.all(path...); len(found) > 0 {
		return found[0]
	}
	return nil
}

func (n *node) text(path ...string) string {
	if found := n.get(path...); found != nil {
		return strings.TrimSpace(found.Text)
	}
	return ""
}

func (n *node) attr(name string) string {
	if n != nil {
		for _, a := range n.Attrs {
			if a.Name.Local == name {
				return a.Value
			}
		}
	}
	return ""
}

// write emits the element as XML; parent is the namespace already in scope.
func (n *node) write(b *strings.Builder, parent string) {
	b.WriteString("<" + n.XMLName.Local)
	if n.XMLName.Space != parent {
		fmt.Fprintf(b, ` xmlns="%s"`, esc(n.XMLName.Space))
	}
	for _, a := range n.Attrs {
		if a.Name.Space == "" && a.Name.Local != "xmlns" {
			fmt.Fprintf(b, ` %s="%s"`, a.Name.Local, esc(a.Value))
		}
	}
	b.WriteString(">")
	if len(n.Children) == 0 {
		b.WriteString(esc(strings.TrimSpace(n.Text)))
	}
	for _, c := range n.Children {
		c.write(b, n.XMLName.Space)
	}
	b.WriteString("</" + n.XMLName.Local + ">")
}

func esc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// bareHost returns the host when that is all the person typed, with no port or path.
func bareHost(address string) (string, bool) {
	address = strings.TrimSpace(address)
	if strings.Contains(address, "://") || strings.ContainsAny(address, "/:@ ") {
		return "", false
	}
	return address, address != ""
}

type profile struct {
	Token        string `json:"token"`
	Name         string `json:"name"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	sourceToken  string
	encoderToken string
	address      string // RTSP cameras only, with the login in it
	ptz          bool
	ptzToken     string
}

// onvifConn is an opened camera: its service addresses, clock offset and profiles.
type onvifConn struct {
	cam                         camera
	device, media, ptz, imaging string
	events                      string
	rtsp                        bool // video only, no ONVIF
	clockOffset                 time.Duration
	profiles                    []profile

	mu       sync.Mutex
	stopMove *time.Timer
	kept     keptRecordings

	hidden func() error                                                                         // refuses pictures while the camera is private; nil while it is being added
	cloud  func(ctx context.Context, wall time.Duration, from, until time.Time) ([]span, error) // recordings at Imou, nil for most
	tapo   *tapoLink                                                                            // signs in at a Tapo camera
	more   func(context.Context) []option                                                       // what its maker's cloud adds, nil for most
	traits atomic.Pointer[traits]                                                               // does not change while the camera stays open
	noTile atomic.Bool                                                                          // its light profile gave no good picture

	pictures sync.Map // profile token -> address of its snapshot: asking for it takes as long as a move
}

type traits struct {
	info          deviceInfo
	panTilt, zoom bool
}

var cameraHTTP = &http.Client{
	Timeout: 10 * time.Second,
	Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dialCamera(ctx, 5*time.Second, addr)
		},
		MaxIdleConnsPerHost: 2,
		IdleConnTimeout:     30 * time.Second,
		// Cameras ship self-signed certificates; there is no CA to check them against.
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// deviceURL turns what a person types (host, host:port or a full URL) into the device service URL.
func deviceURL(address string) (string, error) {
	address = strings.TrimSpace(address)
	if !strings.Contains(address, "://") {
		address = "http://" + address
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https" && !isRTSP(address)) || u.User != nil {
		return "", errors.New("invalid camera address")
	}
	if isRTSP(address) {
		return address, nil
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/onvif/device_service"
	}
	return u.String(), nil
}

func openCamera(ctx context.Context, cam camera) (*onvifConn, error) {
	if isRTSP(cam.URL) {
		return openRTSP(ctx, cam)
	}
	c := &onvifConn{cam: cam, device: cam.URL}

	// WS-Security digests carry a timestamp, and cameras often have a wrong clock.
	if r, err := c.soap(ctx, c.device, nsDevice, "GetSystemDateAndTime", "", false); err == nil {
		if t, ok := parseUTC(r.get("SystemDateAndTime", "UTCDateTime")); ok {
			c.clockOffset = time.Until(t)
		}
	} else if errors.Is(err, errCameraUnreachable) || errors.Is(err, errNotONVIF) {
		return nil, err
	}

	r, err := c.call(ctx, c.device, nsDevice, "GetCapabilities", `<Category>All</Category>`)
	if err != nil {
		return nil, err
	}
	caps := r.get("Capabilities")
	c.media = c.sameHost(caps.text("Media", "XAddr"))
	c.ptz = c.sameHost(caps.text("PTZ", "XAddr"))
	c.imaging = c.sameHost(caps.text("Imaging", "XAddr"))
	c.events = c.sameHost(caps.text("Events", "XAddr"))
	if c.media == "" {
		// shortcut: ver10 media only; add ver20 when a camera turns up without it.
		return nil, fmt.Errorf("%w: no ONVIF media service", errUnsupported)
	}

	r, err = c.call(ctx, c.media, nsMedia, "GetProfiles", "")
	if err != nil {
		return nil, err
	}
	for _, p := range r.all("Profiles") {
		enc := p.get("VideoEncoderConfiguration")
		if enc == nil {
			continue
		}
		w, _ := strconv.Atoi(enc.text("Resolution", "Width"))
		h, _ := strconv.Atoi(enc.text("Resolution", "Height"))
		c.profiles = append(c.profiles, profile{
			Token: p.attr("token"), Name: p.text("Name"), Width: w, Height: h,
			sourceToken:  p.text("VideoSourceConfiguration", "SourceToken"),
			encoderToken: enc.attr("token"),
			ptz:          c.ptz != "" && p.get("PTZConfiguration") != nil,
			ptzToken:     p.get("PTZConfiguration").attr("token"),
		})
	}
	if len(c.profiles) == 0 {
		return nil, fmt.Errorf("%w: no video profile", errUnsupported)
	}
	return c, nil
}

// sameHost pins an address the camera reports to the host we were told to talk to: cameras
// behind NAT report their inner address, and a hostile one could point us elsewhere.
func (c *onvifConn) sameHost(raw string) string {
	u, err := url.Parse(raw)
	base, baseErr := url.Parse(c.device)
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

func (c *onvifConn) profile(token string) (profile, error) {
	for _, p := range c.profiles {
		if p.Token == token || token == "" {
			return p, nil
		}
	}
	return profile{}, errNotFound
}

func (c *onvifConn) ptzProfile() (profile, error) {
	for _, p := range c.profiles {
		if p.ptz {
			return p, nil
		}
	}
	return profile{}, errUnsupported
}

// describe asks once: every visit to the camera's screen waits for it.
func (c *onvifConn) describe(ctx context.Context) (traits, error) {
	if known := c.traits.Load(); known != nil {
		return *known, nil
	}
	var d traits
	var err error
	done := make(chan struct{})
	go func() { defer close(done); d.panTilt, d.zoom = c.movement(ctx) }()
	d.info, err = c.info(ctx)
	<-done
	if err == nil && ctx.Err() == nil {
		c.traits.Store(&d)
	}
	return d, err
}

// movement tells which ways the camera moves: some only turn, others only have a motorised lens.
func (c *onvifConn) movement(ctx context.Context) (panTilt, zoom bool) {
	p, err := c.ptzProfile()
	if err != nil {
		return false, false
	}
	r, err := c.call(ctx, c.ptz, nsPTZ, "GetConfigurationOptions", `<ConfigurationToken>`+esc(p.ptzToken)+`</ConfigurationToken>`)
	if err != nil {
		return true, true // it does move, so a button too many beats one too few
	}
	panTilt = r.get("PTZConfigurationOptions", "Spaces", "ContinuousPanTiltVelocitySpace") != nil
	zoom = r.get("PTZConfigurationOptions", "Spaces", "ContinuousZoomVelocitySpace") != nil
	if !panTilt && !zoom {
		return true, true
	}
	return panTilt, zoom
}

func (c *onvifConn) call(ctx context.Context, addr, ns, op, body string) (*node, error) {
	return c.soap(ctx, addr, ns, op, body, true)
}

func (c *onvifConn) soap(ctx context.Context, addr, ns, op, body string, auth bool) (*node, error) {
	return c.send(ctx, addr, ns, op, body, auth, ns+"/"+op, "")
}

var notImplemented = regexp.MustCompile(`(?i)ActionNotSupported|not (been )?implemented`)

// send makes one SOAP request. body holds the operation's children, in the operation's namespace.
func (c *onvifConn) send(ctx context.Context, addr, ns, op, body string, auth bool, action, header string) (*node, error) {
	if addr == "" {
		return nil, errUnsupported
	}
	if auth && c.cam.Username != "" {
		header += c.securityHeader()
	}
	envelope := `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:tt="` + nsSchema + `">` +
		`<s:Header>` + header + `</s:Header><s:Body><` + op + ` xmlns="` + ns + `">` + body + `</` + op + `></s:Body></s:Envelope>`
	status, _, data, err := c.http(ctx, http.MethodPost, addr, []byte(envelope),
		`application/soap+xml; charset=utf-8; action="`+action+`"`, 4<<20)
	if err != nil {
		return nil, err
	}
	var env node
	if err := xml.Unmarshal(data, &env); err != nil || env.XMLName.Local != "Envelope" {
		if status == http.StatusUnauthorized {
			return nil, errCameraAuth
		}
		return nil, fmt.Errorf("%w: %s got HTTP %d", errNotONVIF, op, status)
	}
	if fault := env.get("Body", "Fault"); fault != nil {
		codes := fault.text("Code", "Subcode", "Value") + fault.text("Code", "Subcode", "Subcode", "Value") + fault.text("faultcode")
		if strings.Contains(codes, "NotAuthorized") || strings.Contains(codes, "FailedAuthentication") || status == http.StatusUnauthorized {
			return nil, errCameraAuth
		}
		reason := fault.text("Reason", "Text")
		if reason == "" {
			reason = fault.text("faultstring")
		}
		if notImplemented.MatchString(codes + " " + reason) {
			return nil, fmt.Errorf("%w: %w", errUnsupported, cameraFault{op + ": " + reason})
		}
		return nil, cameraFault{op + ": " + reason}
	}
	resp := env.get("Body", op+"Response")
	if resp == nil {
		return nil, cameraFault{op + ": empty answer"}
	}
	return resp, nil
}

func (c *onvifConn) securityHeader() string {
	nonce := make([]byte, 16)
	rand.Read(nonce)
	created := time.Now().Add(c.clockOffset).UTC().Format("2006-01-02T15:04:05.000Z")
	h := sha1.New() // fixed by the WS-UsernameToken profile
	h.Write(nonce)
	io.WriteString(h, created+c.cam.Password)
	const wsse = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-"
	return `<Security s:mustUnderstand="1" xmlns="` + wsse + `wssecurity-secext-1.0.xsd"><UsernameToken><Username>` + esc(c.cam.Username) +
		`</Username><Password Type="` + wsse + `username-token-profile-1.0#PasswordDigest">` + base64.StdEncoding.EncodeToString(h.Sum(nil)) +
		`</Password><Nonce EncodingType="` + wsse + `soap-message-security-1.0#Base64Binary">` + base64.StdEncoding.EncodeToString(nonce) +
		`</Nonce><Created xmlns="` + wsse + `wssecurity-utility-1.0.xsd">` + created + `</Created></UsernameToken></Security>`
}

// http sends a request and, on a 401 challenge, repeats it once with HTTP Digest or Basic.
func (c *onvifConn) http(ctx context.Context, method, addr string, body []byte, contentType string, limit int64) (int, string, []byte, error) {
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
		resp, err := cameraHTTP.Do(req)
		if err != nil {
			return 0, "", nil, fmt.Errorf("%w: %w", errCameraUnreachable, err)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, limit))
		resp.Body.Close()
		if err != nil {
			return 0, "", nil, fmt.Errorf("%w: %w", errCameraUnreachable, err)
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 && c.cam.Username != "" {
			authorization = httpAuthorization(resp.Header.Values("WWW-Authenticate"), method, req.URL.RequestURI(), c.cam.Username, c.cam.Password)
			if authorization != "" {
				continue
			}
		}
		return resp.StatusCode, resp.Header.Get("Content-Type"), data, nil
	}
}

var challengeParam = regexp.MustCompile(`(\w+)=(?:"([^"]*)"|([^\s,]+))`)

func httpAuthorization(challenges []string, method, uri, username, password string) string {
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

func parseUTC(n *node) (time.Time, bool) {
	var v [6]int
	for i, path := range [][]string{{"Date", "Year"}, {"Date", "Month"}, {"Date", "Day"}, {"Time", "Hour"}, {"Time", "Minute"}, {"Time", "Second"}} {
		x, err := strconv.Atoi(n.text(path...))
		if err != nil {
			return time.Time{}, false
		}
		v[i] = x
	}
	return time.Date(v[0], time.Month(v[1]), v[2], v[3], v[4], v[5], 0, time.UTC), true
}

type deviceInfo struct {
	Manufacturer string `json:"manufacturer"`
	Model        string `json:"model"`
	Firmware     string `json:"firmware"`
	Serial       string `json:"serial"`
	Hardware     string `json:"hardware"`
}

func (c *onvifConn) info(ctx context.Context) (deviceInfo, error) {
	if c.rtsp {
		return deviceInfo{}, nil
	}
	r, err := c.call(ctx, c.device, nsDevice, "GetDeviceInformation", "")
	return deviceInfo{r.text("Manufacturer"), r.text("Model"), r.text("FirmwareVersion"), r.text("SerialNumber"), r.text("HardwareId")}, err
}

func (c *onvifConn) snapshot(ctx context.Context) ([]byte, string, error) {
	return c.snapshotOf(ctx, c.profiles[0])
}

const tileWidth = 640 // at least, for a picture in a list

// sameShape allows for sizes that are rounded to what a video encoder takes.
func sameShape(w, h, w2, h2 int) bool {
	return w > 0 && h > 0 && max(w*h2-w2*h, w2*h-w*h2)*33 <= w*h2
}

// tilePicture is for a list of cameras: a light profile's picture comes sooner and needs no shrinking.
// Not every camera has a good one, and then it is the same as snapshot.
func (c *onvifConn) tilePicture(ctx context.Context) ([]byte, string, error) {
	first := c.profiles[0]
	light := first
	for _, p := range c.profiles[1:] {
		// Another source is another lens, and another shape is a squeezed picture.
		if p.sourceToken == first.sourceToken && p.Width >= tileWidth && p.Width < light.Width && sameShape(first.Width, first.Height, p.Width, p.Height) {
			light = p
		}
	}
	if light.Token == first.Token || c.noTile.Load() {
		return c.snapshotOf(ctx, first)
	}
	data, kind, err := c.snapshotOf(ctx, light)
	if err == nil {
		size, bad := jpeg.DecodeConfig(bytes.NewReader(data))
		if bad == nil && size.Width >= tileWidth && sameShape(first.Width, first.Height, size.Width, size.Height) {
			return data, kind, nil
		}
	}
	c.noTile.Store(true) // whatever went wrong, the first profile is asked from now on
	if errors.Is(err, errCameraUnreachable) {
		return nil, "", err // waiting for it twice would not help
	}
	return c.snapshotOf(ctx, first)
}

func (c *onvifConn) snapshotOf(ctx context.Context, p profile) ([]byte, string, error) {
	if c.hidden != nil {
		if err := c.hidden(); err != nil {
			return nil, "", err
		}
	}
	if c.rtsp {
		data, err := frame(ctx, p.address)
		return data, "image/jpeg", err
	}
	if addr, ok := c.pictures.Load(p.Token); ok {
		data, kind, err := c.fetchPicture(ctx, addr.(string))
		if err == nil {
			return data, kind, nil
		}
		c.pictures.Delete(p.Token)
		if errors.Is(err, errCameraUnreachable) {
			return nil, "", err
		}
		// Some cameras give an address that works only for a while.
	}
	r, err := c.call(ctx, c.media, nsMedia, "GetSnapshotUri", `<ProfileToken>`+esc(p.Token)+`</ProfileToken>`)
	if err != nil {
		return nil, "", err
	}
	addr := c.sameHost(r.text("MediaUri", "Uri"))
	if addr == "" {
		return nil, "", errUnsupported
	}
	data, kind, err := c.fetchPicture(ctx, addr)
	if err == nil {
		c.pictures.Store(p.Token, addr)
	}
	return data, kind, err
}

func (c *onvifConn) fetchPicture(ctx context.Context, addr string) ([]byte, string, error) {
	status, _, data, err := c.http(ctx, http.MethodGet, addr, nil, "", 10<<20)
	if err != nil {
		return nil, "", err
	}
	if status == http.StatusUnauthorized {
		return nil, "", errCameraAuth
	}
	// Trust the bytes, not the camera's header: this is served from our own origin.
	kind := http.DetectContentType(data)
	if status != http.StatusOK || !strings.HasPrefix(kind, "image/") {
		return nil, "", cameraFault{fmt.Sprintf("snapshot: HTTP %d, %s", status, kind)}
	}
	return data, kind, nil
}

// streamURL returns the RTSP address of a profile with the credentials in it. Never log it.
func (c *onvifConn) streamURL(ctx context.Context, token string) (string, error) {
	if c.rtsp {
		p, err := c.profile(token)
		return p.address, err
	}
	r, err := c.call(ctx, c.media, nsMedia, "GetStreamUri",
		`<StreamSetup><tt:Stream>RTP-Unicast</tt:Stream><tt:Transport><tt:Protocol>RTSP</tt:Protocol></tt:Transport></StreamSetup>`+
			`<ProfileToken>`+esc(token)+`</ProfileToken>`)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(c.sameHost(r.text("MediaUri", "Uri")))
	if err != nil || (u.Scheme != "rtsp" && u.Scheme != "rtsps") {
		return "", errUnsupported
	}
	if c.cam.Username != "" {
		u.User = url.UserPassword(c.cam.Username, c.cam.Password)
	}
	return u.String(), nil
}

// keyframe asks for a whole picture now. Cameras that do not know the question just go on.
func (c *onvifConn) keyframe(ctx context.Context, token string) {
	if !c.rtsp {
		c.call(ctx, c.media, nsMedia, "SetSynchronizationPoint", `<ProfileToken>`+esc(token)+`</ProfileToken>`)
	}
}

// moveTimeout stops a camera whose controlling phone went silent mid-move.
const moveTimeout = 5 * time.Second

func (c *onvifConn) move(ctx context.Context, pan, tilt, zoom float64) error {
	p, err := c.ptzProfile()
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopMove != nil {
		c.stopMove.Stop()
	}
	token := `<ProfileToken>` + esc(p.Token) + `</ProfileToken>`
	stop := func(ctx context.Context) error {
		_, err := c.call(ctx, c.ptz, nsPTZ, "Stop", token+`<PanTilt>true</PanTilt><Zoom>true</Zoom>`)
		return err
	}
	if pan == 0 && tilt == 0 && zoom == 0 {
		return stop(ctx)
	}
	// Axes that stay still are left out: fixed-lens cameras reject any Zoom element.
	velocity := ""
	if pan != 0 || tilt != 0 {
		velocity += fmt.Sprintf(`<tt:PanTilt x="%.2f" y="%.2f"/>`, pan, tilt)
	}
	if zoom != 0 {
		velocity += fmt.Sprintf(`<tt:Zoom x="%.2f"/>`, zoom)
	}
	c.stopMove = time.AfterFunc(moveTimeout, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		stop(ctx)
	})
	_, err = c.call(ctx, c.ptz, nsPTZ, "ContinuousMove", token+`<Velocity>`+velocity+`</Velocity>`)
	return err
}

type choice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

func (c *onvifConn) presets(ctx context.Context) ([]choice, error) {
	p, err := c.ptzProfile()
	if err != nil {
		return nil, err
	}
	r, err := c.call(ctx, c.ptz, nsPTZ, "GetPresets", `<ProfileToken>`+esc(p.Token)+`</ProfileToken>`)
	list := []choice{}
	if errors.Is(err, errUnsupported) { // it moves, but keeps no places
		return list, nil
	}
	for _, n := range r.all("Preset") {
		label := n.text("Name")
		if label == "" {
			label = "Vị trí " + n.attr("token")
		}
		list = append(list, choice{n.attr("token"), label})
	}
	return list, err
}

func (c *onvifConn) gotoPreset(ctx context.Context, token string) error {
	p, err := c.ptzProfile()
	if err != nil {
		return err
	}
	_, err = c.call(ctx, c.ptz, nsPTZ, "GotoPreset", `<ProfileToken>`+esc(p.Token)+`</ProfileToken><PresetToken>`+esc(token)+`</PresetToken>`)
	return err
}
