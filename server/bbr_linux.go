package main

import (
	"context"
	"crypto/tls"
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

type connKey struct{}

// keepConn lets a request find the connection that it came on.
func keepConn(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, connKey{}, c)
}

// forLiveVideo asks for BBR on the connection to the phone: where packets get lost, cubic slows down and live video falls
// seconds behind. Elsewhere cubic waits less, so only these connections ask. A kernel that refuses keeps its own choice.
func forLiveVideo(ctx context.Context) {
	c, _ := ctx.Value(connKey{}).(*tls.Conn) // only where the app speaks to the phone itself, never to a proxy before it
	if c == nil {
		return
	}
	s, ok := c.NetConn().(syscall.Conn)
	if !ok {
		return
	}
	if raw, err := s.SyscallConn(); err == nil {
		raw.Control(func(fd uintptr) { unix.SetsockoptString(int(fd), unix.IPPROTO_TCP, unix.TCP_CONGESTION, "bbr") })
	}
}
