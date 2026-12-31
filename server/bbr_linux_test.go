package main

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func TestLiveVideoAsksForBBR(t *testing.T) {
	which := "tcp_allowed_congestion_control"
	if os.Getuid() == 0 {
		which = "tcp_available_congestion_control"
	}
	if b, _ := os.ReadFile("/proc/sys/net/ipv4/" + which); !strings.Contains(string(b), "bbr") {
		t.Skip("no bbr here")
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/live" {
			forLiveVideo(r.Context())
		}
		raw, err := r.Context().Value(connKey{}).(*tls.Conn).NetConn().(syscall.Conn).SyscallConn()
		if err != nil {
			t.Error(err)
			return
		}
		raw.Control(func(fd uintptr) {
			name, err := unix.GetsockoptString(int(fd), unix.IPPROTO_TCP, unix.TCP_CONGESTION)
			if err != nil {
				t.Error(err)
			}
			io.WriteString(w, strings.TrimRight(name, "\x00"))
		})
	}))
	srv.Config.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		// A known start, as some machines use bbr for everything.
		raw, _ := c.(*tls.Conn).NetConn().(syscall.Conn).SyscallConn()
		raw.Control(func(fd uintptr) { unix.SetsockoptString(int(fd), unix.IPPROTO_TCP, unix.TCP_CONGESTION, "reno") })
		return keepConn(ctx, c)
	}
	srv.StartTLS()
	defer srv.Close()
	ask := func(path string) string {
		c := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} // a connection of its own
		defer c.CloseIdleConnections()
		r, err := c.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return string(b)
	}
	if api, live := ask("/api"), ask("/live"); api != "reno" || live != "bbr" {
		t.Fatalf("an API connection has %q, live video has %q", api, live)
	}
}
