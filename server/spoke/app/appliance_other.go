//go:build !linux

package main

import (
	"context"
	"errors"
)

func appliance(context.Context) error { return errors.New("only for the Raspberry Pi image") }
