package main

import (
	"context"
	"crypto/tls"
	"net"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

// Where packets get lost, cubic slows down and live video falls further and further behind; on a good line, or behind a
// short queue, cubic keeps video sooner than BBR does. So the connection to the phone changes only once it shows loss: over
// 0.5 % of at least lossWindow segments sent once more. ../os/kernel/TUNING.md says how the two numbers were chosen.
// Over HTTP/2 the whole connection changes, API answers and downloads on it included, which BBR carries as fast or faster.
const lossWindow = 2000

type connKey struct{}

// line is what one connection has shown so far.
type line struct {
	conn         net.Conn
	mu           sync.Mutex
	sent, resent uint32 // segments, when last judged
	bbr          bool
}

// lost takes the segments sent and sent once more since the connection began. The first stretch is not judged: every
// connection loses some there, while it looks for how fast the line is.
func (l *line) lost(sent, resent uint32) bool {
	if sent-l.sent < lossWindow {
		return false
	}
	bad := l.sent > 0 && (resent-l.resent)*200 > sent-l.sent
	l.sent, l.resent = sent, resent
	return bad
}

// tcpCounts asks the kernel how a connection has done. Tests replace it.
var tcpCounts = func(fd int) (sent, resent uint32, err error) {
	i, err := unix.GetsockoptTCPInfo(fd, unix.IPPROTO_TCP, unix.TCP_INFO)
	if err != nil {
		return 0, 0, err
	}
	return i.Data_segs_out, i.Total_retrans, nil
}

// keepConn lets a request find the connection that it came on.
func keepConn(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, connKey{}, &line{conn: c})
}

// forLiveVideo is called again and again while a connection carries live video, and asks for BBR once that one loses
// packets. It then stays. A kernel without BBR keeps its own choice.
func forLiveVideo(ctx context.Context) {
	l, _ := ctx.Value(connKey{}).(*line) // only where the app speaks to the phone itself, never to a proxy before it
	if l == nil {
		return
	}
	c := l.conn
	if t, ok := c.(*tls.Conn); ok {
		c = t.NetConn()
	}
	s, ok := c.(syscall.Conn)
	if !ok {
		return
	}
	raw, err := s.SyscallConn()
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.bbr {
		return
	}
	raw.Control(func(fd uintptr) {
		if sent, resent, err := tcpCounts(int(fd)); err == nil && l.lost(sent, resent) {
			l.bbr = unix.SetsockoptString(int(fd), unix.IPPROTO_TCP, unix.TCP_CONGESTION, "bbr") == nil
		}
	})
}
