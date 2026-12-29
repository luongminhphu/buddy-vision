package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"runtime/pprof"
	"sync"
	"time"
)

// A server that hangs looks alive to Docker, so it has to notice by itself. Ending is enough: Docker starts it again.

const stuckAfter = 2 * time.Minute

// locks are held for a moment only. One that a failed part never gave back would stop everybody.
func (a *app) locks() map[string]sync.Locker {
	return map[string]sync.Locker{"app": &a.mu, "hub": &hub.mu, "nodes": &a.nodes.mu, "live": &a.live.mu, "auth": &a.auth.mu,
		"monitor": &a.monitor.mu, "children": &a.children.mu, "people": &a.people.count, "lookbacks": &a.lookbacks.mu, "flows": &flows}
}

// held returns the name of a lock that nobody gives back within limit.
func held(locks map[string]sync.Locker, limit time.Duration) string {
	free := make(chan string, len(locks))
	for name, l := range locks {
		go func() {
			l.Lock()
			l.Unlock()
			free <- name
		}()
	}
	late := time.After(limit)
	for len(locks) > 0 {
		select {
		case name := <-free:
			delete(locks, name)
		case <-late:
			for name := range locks {
				return name
			}
		}
	}
	return ""
}

// noConnection tells whether every connection to the database is taken and none comes back. A database that is away is
// something else: then they fail at once, and starting again would not help.
func (s *store) noConnection(ctx context.Context, limit time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	err := s.db.PingContext(ctx)
	stats := s.db.Stats()
	return errors.Is(err, context.DeadlineExceeded) && stats.InUse >= stats.MaxOpenConnections
}

func (a *app) watchStuck(ctx context.Context) {
	for sleep(ctx, 30*time.Second) {
		what := held(a.locks(), stuckAfter)
		if what == "" && a.store.noConnection(ctx, stuckAfter) {
			what = "database connections"
		}
		if what == "" || ctx.Err() != nil {
			continue
		}
		slog.Error("the server hangs and starts again", "source", what)
		pprof.Lookup("goroutine").WriteTo(os.Stderr, 1)
		os.Exit(1)
	}
}
