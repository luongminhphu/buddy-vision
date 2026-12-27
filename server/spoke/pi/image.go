//go:build image

// Package image pins what goes on the memory card besides our own program: a Linux that only runs Go programs.
package image

import (
	_ "github.com/gokrazy/firmware"
	_ "github.com/gokrazy/gokrazy"
	_ "github.com/gokrazy/gokrazy/cmd/dhcp"
	_ "github.com/gokrazy/gokrazy/cmd/heartbeat"
	_ "github.com/gokrazy/gokrazy/cmd/ntp"
	_ "github.com/gokrazy/gokrazy/cmd/randomd"
	_ "github.com/gokrazy/kernel.rpi"
	_ "github.com/gokrazy/mkfs"
	_ "github.com/gokrazy/tools/cmd/gok"
	_ "github.com/luongminhphu/buddy-vision/server/spoke/app"
)
