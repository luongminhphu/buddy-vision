package main

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

//go:embed web
var webFiles embed.FS

// webUI serves the browser version of the app. It holds no data: everything comes from /api.
func webUI() http.Handler {
	files, err := fs.Sub(webFiles, "web")
	if err != nil {
		panic(err)
	}
	sum := sha256.New()
	fs.WalkDir(files, ".", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			var raw []byte
			raw, err = fs.ReadFile(files, path)
			sum.Write(raw)
		}
		return err
	})
	// Embedded files have no date, so browsers check this instead of downloading them again.
	version := base64.RawURLEncoding.EncodeToString(sum.Sum(nil)[:12])
	tag := `W/"` + version + `"` // weak: the same for a packed file and a plain one
	// The page knows its own version, also when a browser shows an old copy, so that it can see that there is a newer one.
	index, err := fs.ReadFile(files, "index.html")
	if err != nil {
		panic(err)
	}
	index = []byte(strings.ReplaceAll(string(index), "VERSION", version))
	mime.AddExtensionType(".webmanifest", "application/manifest+json")
	serve := http.FileServerFS(files)
	packed := sync.OnceValue(func() map[string][]byte { // text, a quarter of the size on its way
		all := map[string][]byte{}
		fs.WalkDir(files, ".", func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !slices.Contains([]string{".js", ".css", ".json", ".svg", ".html"}, filepath.Ext(path)) {
				return err
			}
			raw, err := fs.ReadFile(files, path)
			if path == "index.html" {
				path, raw = "", index
			}
			var b bytes.Buffer
			z := gzip.NewWriter(&b)
			z.Write(raw)
			z.Close()
			all["/"+path] = b.Bytes()
			return err
		})
		return all
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("ETag", tag)
		h.Set("Cache-Control", "no-cache")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob: data:; media-src 'self' blob:; worker-src 'self' blob:; connect-src 'self' blob:; "+
			"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Vary", "Accept-Encoding")
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") && r.Header.Get("Range") == "" {
			if raw := packed()[r.URL.Path]; raw != nil {
				h.Set("Content-Encoding", "gzip")
				http.ServeContent(w, r, cmp.Or(r.URL.Path[1:], "index.html"), time.Time{}, bytes.NewReader(raw))
				return
			}
		}
		if r.URL.Path == "/" {
			http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(index))
			return
		}
		serve.ServeHTTP(w, r)
	})
}

// clientIP trusts the last proxy entry only. It picks which private network an admin scans, and
// an admin may scan any of them, so a forged value gains nothing.
func clientIP(r *http.Request) string {
	if list := r.Header.Get("X-Forwarded-For"); list != "" && r.TLS == nil { // with TLS here there is no proxy
		return strings.TrimSpace(list[strings.LastIndex(list, ",")+1:])
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

// layout is how one person arranged the app. It follows them from the phone to the browser.
type layout struct {
	Home    []string `json:"home"`   // sections of the home screen, in order
	Tabs    []string `json:"tabs"`   // screens, in order; the first one opens at start
	Hidden  []string `json:"hidden"` // home sections and tabs switched off
	Cameras []string `json:"cameras"`
	Tile    string   `json:"tile"`
	Theme   string   `json:"theme"`
	Accent  string   `json:"accent"`
	Logo    []byte   `json:"logo,omitempty"` // a small PNG shown in place of the app's own
	Since   int      `json:"since"`          // which default order it was saved under, set by clean
}

// firstHome was the default order before the cameras moved up under the map. It was saved with any other choice, such as
// the theme, so finding it does not mean that somebody chose it.
var firstHome = []string{"map", "assistant", "cameras", "events"}

var defaultLayout = layout{Home: []string{"map", "cameras", "assistant", "events"}, Tabs: []string{"home", "cameras", "events"},
	Hidden: []string{}, Cameras: []string{}, Tile: "large", Theme: "system", Accent: "blue"}

// clean drops unknown and repeated names and adds the ones that are missing, so a layout saved
// by an older version still shows everything.
func (l layout) clean() layout {
	order := func(saved, known []string) []string {
		list := []string{}
		for _, v := range append(slices.Clone(saved), known...) {
			if slices.Contains(known, v) && !slices.Contains(list, v) {
				list = append(list, v)
			}
		}
		return list
	}
	pick := func(v string, known ...string) string {
		if slices.Contains(known, v) {
			return v
		}
		return known[0]
	}
	l.Home, l.Tabs = order(l.Home, defaultLayout.Home), order(l.Tabs, defaultLayout.Tabs)
	hidden := []string{}
	for _, v := range l.Hidden {
		// "home:cameras" is a section, "tab:cameras" a screen.
		area, name, _ := strings.Cut(v, ":")
		if (area == "home" && slices.Contains(l.Home, name) || area == "tab" && slices.Contains(l.Tabs, name)) && !slices.Contains(hidden, v) {
			hidden = append(hidden, v)
		}
	}
	l.Hidden, l.Since = hidden, 2
	if l.Cameras == nil {
		l.Cameras = []string{}
	}
	l.Tile = pick(l.Tile, "large", "compact")
	l.Theme = pick(l.Theme, "system", "light", "dark")
	l.Accent = pick(l.Accent, "blue", "green", "clay", "brown", "graphite")
	return l
}

func (a *app) getLayout(w http.ResponseWriter, r *request) error {
	l, err := a.store.layout(r.user.ID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, l.clean())
	return nil
}

func (a *app) putLayout(w http.ResponseWriter, r *request) error {
	var l layout
	if !readJSON(w, r.Request, &l) {
		return nil
	}
	if size, err := png.DecodeConfig(bytes.NewReader(l.Logo)); len(l.Logo) > 0 && (err != nil || size.Width > 512 || size.Height > 512) {
		return apiError{http.StatusBadRequest, "logo", "Logo phải là ảnh PNG không quá 512 điểm ảnh mỗi cạnh."}
	}
	l = l.clean()
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if err := a.store.saveLayout(r.user.ID, raw); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, l)
	return nil
}
