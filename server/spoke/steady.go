package spoke

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

// Caught keeps a mistake in one part from ending the whole program. Defer it first in each goroutine.
func Caught() {
	if p := recover(); p != nil {
		failed(p)
	}
}

// Attempt is for work whose end somebody waits for: a mistake in it becomes an error.
func Attempt(work func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = failed(p)
		}
	}()
	return work()
}

func failed(p any) error {
	err := fmt.Errorf("%v", p)
	slog.Error("a part of the program failed", "source", failedIn(), "err", err)
	os.Stderr.Write(debug.Stack())
	return err
}

// failedIn is the function of ours that panicked.
func failedIn() string {
	pcs := make([]uintptr, 64)
	frames, panicked := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)]), false
	for {
		f, more := frames.Next()
		ours := strings.HasPrefix(f.Function, "main.") || strings.Contains(f.Function, "buddy-vision/server")
		if panicked && ours {
			return f.Function[strings.LastIndex(f.Function, "/")+1:]
		}
		panicked = panicked || !ours
		if !more {
			return "unknown"
		}
	}
}

var steadyWait = 10 * time.Second // tests replace it

// Steady runs work, and starts it again when it fails. Whatever it left running ends first, by its context.
func Steady(ctx context.Context, work func(context.Context)) {
	for wait := steadyWait; ; wait = min(wait*2, 30*steadyWait) {
		started, done := time.Now(), false
		func() {
			ctx, cancel := context.WithCancel(ctx)
			defer Caught()
			defer cancel()
			work(ctx)
			done = true
		}()
		if done {
			return
		}
		if time.Since(started) > time.Hour {
			wait = steadyWait
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
	}
}

// Group is a sync.WaitGroup in which one failure doesn't end the program.
type Group struct{ sync.WaitGroup }

func (g *Group) Go(f func()) {
	g.WaitGroup.Go(func() {
		defer Caught()
		f()
	})
}
