package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"image/jpeg"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luongminhphu/buddy-vision/server/onvif"
)

const (
	nsDevice  = onvif.Device
	nsMedia   = onvif.Media
	nsPTZ     = onvif.PTZ
	nsImaging = onvif.Imaging
	nsSchema  = onvif.Schema
)

var (
	errCameraAuth        = onvif.ErrAuth
	errCameraUnreachable = onvif.ErrUnreachable
	errNotONVIF          = onvif.ErrNotONVIF
	errUnsupported       = onvif.ErrUnsupported
)

type (
	node        = onvif.Node
	cameraFault = onvif.Fault
)

func esc(s string) string { return onvif.Esc(s) }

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
	if ahead, err := c.client().Clock(ctx); err == nil {
		c.clockOffset = ahead
	} else if errors.Is(err, errCameraUnreachable) || errors.Is(err, errNotONVIF) {
		return nil, err
	}

	r, err := c.call(ctx, c.device, nsDevice, "GetCapabilities", `<Category>All</Category>`)
	if err != nil {
		return nil, err
	}
	caps := r.Get("Capabilities")
	c.media = c.sameHost(caps.Text("Media", "XAddr"))
	c.ptz = c.sameHost(caps.Text("PTZ", "XAddr"))
	c.imaging = c.sameHost(caps.Text("Imaging", "XAddr"))
	c.events = c.sameHost(caps.Text("Events", "XAddr"))
	if c.media == "" {
		// shortcut: ver10 media only; add ver20 when a camera turns up without it.
		return nil, fmt.Errorf("%w: no ONVIF media service", errUnsupported)
	}

	r, err = c.call(ctx, c.media, nsMedia, "GetProfiles", "")
	if err != nil {
		return nil, err
	}
	for _, p := range r.All("Profiles") {
		enc := p.Get("VideoEncoderConfiguration")
		if enc == nil {
			continue
		}
		w, _ := strconv.Atoi(enc.Text("Resolution", "Width"))
		h, _ := strconv.Atoi(enc.Text("Resolution", "Height"))
		c.profiles = append(c.profiles, profile{
			Token: p.Attr("token"), Name: p.Text("Name"), Width: w, Height: h,
			sourceToken:  p.Text("VideoSourceConfiguration", "SourceToken"),
			encoderToken: enc.Attr("token"),
			ptz:          c.ptz != "" && p.Get("PTZConfiguration") != nil,
			ptzToken:     p.Get("PTZConfiguration").Attr("token"),
		})
	}
	if len(c.profiles) == 0 {
		return nil, fmt.Errorf("%w: no video profile", errUnsupported)
	}
	return c, nil
}

func (c *onvifConn) client() *onvif.Client {
	return &onvif.Client{Web: cameraHTTP, Device: c.device, Username: c.cam.Username, Password: c.cam.Password, ClockOffset: c.clockOffset}
}

func (c *onvifConn) sameHost(raw string) string { return c.client().SameHost(raw) }

func (c *onvifConn) call(ctx context.Context, addr, ns, op, body string) (*node, error) {
	return c.client().Call(ctx, addr, ns, op, body)
}

func (c *onvifConn) http(ctx context.Context, method, addr string, body []byte, contentType string, limit int64) (int, string, []byte, error) {
	return c.client().HTTP(ctx, method, addr, body, contentType, limit)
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
	panTilt = r.Get("PTZConfigurationOptions", "Spaces", "ContinuousPanTiltVelocitySpace") != nil
	zoom = r.Get("PTZConfigurationOptions", "Spaces", "ContinuousZoomVelocitySpace") != nil
	if !panTilt && !zoom {
		return true, true
	}
	return panTilt, zoom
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
	return deviceInfo{r.Text("Manufacturer"), r.Text("Model"), r.Text("FirmwareVersion"), r.Text("SerialNumber"), r.Text("HardwareId")}, err
}

func (c *onvifConn) snapshot(ctx context.Context) ([]byte, string, error) {
	return c.snapshotOf(ctx, c.profiles[0])
}

const tileWidth = 640 // at least, for a picture in a list

// noTile remembers until when the light profile of a camera is not asked for a picture again, as it gave no good one.
var noTile sync.Map // camera -> time.Time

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
	until, _ := noTile.Load(c.cam)
	if again, known := until.(time.Time); light.Token == first.Token || known && time.Now().Before(again) {
		return c.snapshotOf(ctx, first)
	}
	data, kind, err := c.snapshotOf(ctx, light)
	rest := connLife // whatever went wrong, the first profile is asked for a while
	if err == nil {
		size, bad := jpeg.DecodeConfig(bytes.NewReader(data))
		if bad == nil && size.Width >= tileWidth && sameShape(first.Width, first.Height, size.Width, size.Height) {
			return data, kind, nil
		}
		rest = 24 * time.Hour // it is made that way, and only new firmware may change it
	}
	noTile.Store(c.cam, time.Now().Add(rest))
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
		data, kind, err := c.client().Picture(ctx, addr.(string))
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
	addr := c.sameHost(r.Text("MediaUri", "Uri"))
	if addr == "" {
		return nil, "", errUnsupported
	}
	data, kind, err := c.client().Picture(ctx, addr)
	if err == nil {
		c.pictures.Store(p.Token, addr)
	}
	return data, kind, err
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
	u, err := url.Parse(c.sameHost(r.Text("MediaUri", "Uri")))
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
	for _, n := range r.All("Preset") {
		label := n.Text("Name")
		if label == "" {
			label = "Vị trí " + n.Attr("token")
		}
		list = append(list, choice{n.Attr("token"), label})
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
