//go:build !linux

package main

import (
	"context"
	"errors"
	"time"
)

var setClock func(now time.Time) error // these machines have a clock of their own

func appliance(context.Context) error { return errors.New("only for the Raspberry Pi image") }
