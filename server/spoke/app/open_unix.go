//go:build !windows

package main

import (
	"fmt"
	"os"
)

func opened() {
	fmt.Fprintln(os.Stderr, "usage: buddy-spoke run | join <link>")
	os.Exit(1)
}
