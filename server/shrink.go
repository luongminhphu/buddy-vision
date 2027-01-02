package main

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strconv"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// shrink bounds what is sent: camera pictures reach 4K, which costs more and can pass API limits.
// A higher quality number makes a smaller and rougher picture, as ffmpeg counts it.
func shrink(ctx context.Context, picture []byte, width, quality int) ([]byte, error) {
	if small := spoke.ShrinkHere(picture, width, quality); small != nil {
		return small, nil
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", "pipe:0", "-vf", fmt.Sprintf("scale='min(%d,iw)':-2", width), "-frames:v", "1", "-q:v", strconv.Itoa(quality), "-f", "mjpeg", "pipe:1")
	cmd.Stdin = bytes.NewReader(picture)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("shrink picture: %w: %s", err, stderr.String())
	}
	return out.Bytes(), nil
}
