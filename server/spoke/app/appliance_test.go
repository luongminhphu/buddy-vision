//go:build linux

package main

import (
	"bytes"
	"testing"
)

func TestSeed(t *testing.T) {
	card := make([]byte, seedAt+4096)
	if got := readSeed(bytes.NewReader(card)); got != "" {
		t.Errorf("an empty card has %q", got)
	}
	copy(card[seedAt:], seedMagic+"https://cam.example.com:1443/spoke/ABC\n")
	if got := readSeed(bytes.NewReader(card)); got != "https://cam.example.com:1443/spoke/ABC" {
		t.Errorf("%q", got)
	}
}
