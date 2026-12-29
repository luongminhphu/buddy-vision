package spoke

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestSteady(t *testing.T) {
	defer func(was time.Duration) { steadyWait = was }(steadyWait)
	steadyWait = time.Millisecond
	runs, left := 0, make(chan struct{})
	Steady(t.Context(), func(ctx context.Context) {
		if runs++; runs == 1 {
			context.AfterFunc(ctx, func() { close(left) })
			var none map[string]int
			none["a mistake"]++
		}
	})
	if runs != 2 {
		t.Fatal("ran", runs, "times")
	}
	select {
	case <-left:
	case <-time.After(time.Second):
		t.Fatal("what the failed run started goes on")
	}

	var g Group
	ended := false
	g.Go(func() { panic("a mistake") })
	g.Go(func() { ended = true })
	g.Wait()
	if !ended {
		t.Fatal("the others did not end")
	}

	if err := Attempt(func() error { panic("a mistake") }); err == nil || err.Error() != "a mistake" {
		t.Fatal(err)
	}
	var said bytes.Buffer
	before := slog.Default()
	defer slog.SetDefault(before)
	slog.SetDefault(slog.New(slog.NewTextHandler(&said, nil)))
	Attempt(broken)
	if !strings.Contains(said.String(), "source=spoke.broken") {
		t.Fatal(said.String())
	}
}

func broken() error {
	var none map[string]int
	none["a mistake"]++
	return nil
}
