//go:build !linux

package spoke

import (
	"context"
	"errors"
)

// Only the card for a Raspberry Pi has a system of ours.

func systemState() (built, failed int64) { return 0, 0 }

func OnTrial() {}

func keepSystem() error { return nil }

func trySystem() {}

func (l *link) system(context.Context, Call) error {
	return errors.New("this machine's system is not ours to change")
}
