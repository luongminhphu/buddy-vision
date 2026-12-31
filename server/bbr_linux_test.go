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

// The three lines of ../os/try/measure.py, played with what cubic sent once more on each in the run on KVM: of the 14,000
// segments that one line saw, 15 with 0.1 % lost, 141 with 1 %, and 21 behind a queue of 20 packets.
func TestOnlyALossyLineChanges(t *testing.T) {
	const all, step = 14000, 500 // the app looks every now and then
	even := func(resent int) func(int) int { return func(sent int) int { return resent * sent / all } }
	for _, c := range []struct {
		name   string
		resent func(sent int) int
		bbr    bool
	}{
		{"0.1 % lost", even(15), false},
		{"1 % lost", even(141), true},
		{"short queue, spread", even(21), false},
		{"short queue, all while looking for the speed", func(int) int { return 21 }, false},
		{"no loss", even(0), false},
		{"good at first, then 1 % lost", func(sent int) int { return max(0, sent-8000) / 100 }, true},
	} {
		l, at := &line{}, 0
		for sent := step; sent <= all && at == 0; sent += step {
			if l.lost(uint32(sent), uint32(c.resent(sent))) {
				at = sent
			}
		}
		if (at > 0) != c.bbr {
			t.Errorf("%s: changed after %d segments", c.name, at)
		}
	}
}

// As browsers do it: HTTP/2, where the video and the API share one connection.
func TestLiveVideoAsksForBBR(t *testing.T) {
	which := "tcp_allowed_congestion_control"
	if os.Getuid() == 0 {
		which = "tcp_available_congestion_control"
	}
	if b, _ := os.ReadFile("/proc/sys/net/ipv4/" + which); !strings.Contains(string(b), "bbr") {
		t.Skip("no bbr here")
	}
	var sent, resent uint32
	counts := tcpCounts
	t.Cleanup(func() { tcpCounts = counts })
	tcpCounts = func(int) (uint32, uint32, error) { return sent, resent, nil }
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/live" {
			forLiveVideo(r.Context())
		}
		raw, err := r.Context().Value(connKey{}).(*line).conn.(*tls.Conn).NetConn().(syscall.Conn).SyscallConn()
		if err != nil {
			t.Error(err)
			return
		}
		raw.Control(func(fd uintptr) {
			name, err := unix.GetsockoptString(int(fd), unix.IPPROTO_TCP, unix.TCP_CONGESTION)
			if err != nil {
				t.Error(err)
			}
			io.WriteString(w, r.Proto+" "+r.RemoteAddr+" "+strings.TrimRight(name, "\x00"))
		})
	}))
	srv.Config.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		// A known start, as some machines use bbr for everything.
		raw, _ := c.(*tls.Conn).NetConn().(syscall.Conn).SyscallConn()
		raw.Control(func(fd uintptr) { unix.SetsockoptString(int(fd), unix.IPPROTO_TCP, unix.TCP_CONGESTION, "reno") })
		return keepConn(ctx, c)
	}
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	var first string
	ask := func(path, want string) {
		t.Helper()
		r, err := srv.Client().Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		said := strings.Fields(string(b)) // protocol, the other end, the kernel's way
		if first == "" {
			first = said[1]
		}
		if said[0] != "HTTP/2.0" || said[1] != first || said[2] != want {
			t.Fatalf("%s: %q, want %s on the one connection from %s", path, b, want, first)
		}
	}
	ask("/api", "reno")
	sent = lossWindow
	ask("/live", "reno") // the first stretch
	sent = 2 * lossWindow
	ask("/live", "reno") // nothing lost
	sent, resent = 3*lossWindow, lossWindow/100
	ask("/api", "reno") // only live video looks
	ask("/live", "bbr")
	ask("/api", "bbr") // the same connection, so it goes along
}
