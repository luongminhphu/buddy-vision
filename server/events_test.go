package main

import (
	"errors"
	"fmt"
	"net"
	"testing"
	"time"
)

func TestLongestWait(t *testing.T) {
	for _, x := range []struct {
		err  error
		want time.Duration
	}{
		{fmt.Errorf("%w: %w", errCameraUnreachable, &net.OpError{Op: "dial", Err: errors.New("no route to host")}), 10 * time.Second},
		{fmt.Errorf("%w: awaiting headers", errCameraUnreachable), 30 * time.Second},
		{errors.New("a fault"), 5 * time.Minute},
	} {
		if got := longestWait(x.err); got != x.want {
			t.Errorf("%v: %v, not %v", x.err, got, x.want)
		}
	}
}

func TestLastPictureStaysWhenCameraIsLost(t *testing.T) {
	for _, x := range []struct {
		err  error
		stay bool
	}{{errCameraUnreachable, true}, {errors.New("a fault"), true}, {errOtherDevice, false}, {errNotFound, false}} {
		s := &shot{started: time.Now(), done: make(chan struct{}), data: []byte("x")}
		close(s.done)
		a := &app{conns: map[string]cachedConn{"cam": {}}, shots: map[string]*shot{"cam/small": s}}
		a.lose("cam", x.err)
		if _, open := a.conns["cam"]; open || (a.lastShot("cam") != nil) != x.stay {
			t.Errorf("%v: connection open %v, picture there %v", x.err, open, a.lastShot("cam") != nil)
		}
	}
}
