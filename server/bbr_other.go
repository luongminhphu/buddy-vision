//go:build !linux

package main

import (
	"context"
	"net"
)

func keepConn(ctx context.Context, _ net.Conn) context.Context { return ctx }

func forLiveVideo(context.Context) {}
