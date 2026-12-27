package main

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// What the server remembers about its own work since it started, for diagnose.go: problems, requests and queries.
// Only what this code says itself goes in. Whatever people or cameras wrote is left out or masked before it is kept.

const (
	keptProblems = 200
	keptQueries  = 400
	keptTimes    = 256 // of each request and query, for the median
	keptWords    = 300 // of an error
)

// shortcut: in memory, so a restart forgets it; keep it in the database when a crash has to be explained.
type notebook struct {
	mu       sync.Mutex
	problems map[problemKey]*problem
	requests map[string]*timing
	queries  map[string]*timing
}

var noted = &notebook{problems: map[problemKey]*problem{}, requests: map[string]*timing{}, queries: map[string]*timing{}}

type problemKey struct{ level, message, details, reason string }

type problem struct {
	Level   string `json:"level"`
	Message string `json:"message" jsonschema:"the log text in the server's source code"`
	Details string `json:"details,omitempty" jsonschema:"such as the camera's ID or the route"`
	Reason  string `json:"reason,omitempty" jsonschema:"the error; private parts are masked, and a camera may have written it"`
	Count   int    `json:"count"`
	First   int64  `json:"first"`
	Last    int64  `json:"last"`
}

// noteLog passes every line on, and notes those that tell of trouble.
type noteLog struct{ slog.Handler }

// Other details, such as an account or the path of a request, are not kept.
var plainDetails = []string{"camera", "provider", "route", "status", "channel", "role", "method", "watch", "source"}

func (h noteLog) Handle(ctx context.Context, r slog.Record) error {
	key, trouble := problemKey{level: r.Level.String(), message: r.Message}, r.Level >= slog.LevelWarn
	r.Attrs(func(a slog.Attr) bool {
		value := a.Value.String()
		switch {
		case a.Key == "err" || a.Key == "why":
			if value == "<nil>" {
				break
			}
			trouble, key.reason = true, mask(value)
			if err, ok := a.Value.Any().(error); ok {
				key.reason += sqlState(err)
			}
		case a.Key == "stream": // the rest of it lets its holder watch a recording
			camera, _, _ := strings.Cut(value, "/")
			key.details += "camera=" + camera + " "
		case slices.Contains(plainDetails, a.Key):
			key.details += a.Key + "=" + value + " "
		}
		return true
	})
	if trouble {
		key.details = strings.TrimSpace(key.details)
		noted.problem(key, r.Time)
	}
	return h.Handler.Handle(ctx, r)
}

func (n *notebook) problem(key problemKey, at time.Time) {
	n.mu.Lock()
	defer n.mu.Unlock()
	p := n.problems[key]
	if p == nil {
		if len(n.problems) >= keptProblems {
			var oldest problemKey
			last := int64(math.MaxInt64)
			for k, x := range n.problems {
				if x.Last < last {
					oldest, last = k, x.Last
				}
			}
			delete(n.problems, oldest)
		}
		p = &problem{Level: key.level, Message: key.message, Details: key.details, Reason: key.reason, First: at.Unix()}
		n.problems[key] = p
	}
	p.Count++
	p.Last = at.Unix()
}

// sqlState names the constraint or column at fault, which mask would hide with everything else in quotes.
func sqlState(err error) string {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return ""
	}
	return strings.TrimRight(" sqlstate="+pg.Code+" "+strings.Trim(pg.TableName+"."+cmp.Or(pg.ConstraintName, pg.ColumnName), "."), " ")
}

var masks = []struct {
	from *regexp.Regexp
	to   string
}{
	{regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://\S+`), "[url]"},
	{regexp.MustCompile(`(?i)\S*(?:passw|pwd|token|secret|api.?key)\w*["']?\s*[=:]\s*\S+`), "[secret]"},
	{regexp.MustCompile(`"[^"]*"|“[^”]*”|'[^']*'`), "[text]"},
	{regexp.MustCompile(`\S+@\S+`), "[email]"},
	{regexp.MustCompile(`0x[0-9a-fA-F]+`), "0x"},
	{regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b`), "[address]"},
	{regexp.MustCompile(`\[?[0-9a-fA-F]*:[0-9a-fA-F]*:[0-9a-fA-F:.]*(?:%\w+)?(?:\]:\d+)?`), "[address]"},
	{regexp.MustCompile(`\blookup \S+`), "lookup [host]"},
	{regexp.MustCompile(`\b(?:[a-zA-Z0-9-]+\.)+[a-z]{2,}\b`), "[host]"},
	{regexp.MustCompile(`[A-Za-z0-9+/_=-]{24,}`), "[token]"},
}

// mask takes out of an error whatever may tell who, where or how to get in.
func mask(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	for _, m := range masks {
		text = m.from.ReplaceAllLiteralString(text, m.to)
	}
	if words := []rune(text); len(words) > keptWords {
		text = string(words[:keptWords]) + "…"
	}
	return text
}

type timing struct {
	count, failed, refused int
	total, longest         time.Duration
	times                  []time.Duration // the latest ones
}

type timed struct {
	What    string  `json:"what" jsonschema:"the route or the SQL"`
	Count   int     `json:"count"`
	Failed  int     `json:"failed" jsonschema:"server errors"`
	Refused int     `json:"refused,omitempty" jsonschema:"answers of 400 to 499"`
	TotalMS float64 `json:"totalMs"`
	P50     float64 `json:"p50Ms" jsonschema:"of the latest 256"`
	P95     float64 `json:"p95Ms" jsonschema:"of the latest 256"`
	MaxMS   float64 `json:"maxMs"`
}

func (n *notebook) time(list map[string]*timing, what string, took time.Duration, failed, refused bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	t := list[what]
	if t == nil {
		if len(list) >= keptQueries {
			return
		}
		t = &timing{}
		list[what] = t
	}
	if len(t.times) < keptTimes {
		t.times = append(t.times, took)
	} else {
		t.times[t.count%keptTimes] = took
	}
	t.count++
	t.total += took
	t.longest = max(t.longest, took)
	if failed {
		t.failed++
	}
	if refused {
		t.refused++
	}
}

func (n *notebook) request(route string, status int, took time.Duration) {
	if strings.HasPrefix(route, "GET /live/") {
		took = 0 // such an answer waits for the video on purpose
	}
	n.time(n.requests, cmp.Or(route, "no such route"), took, status >= 500, status >= 400 && status < 500)
}

// timings lists what took the most time first.
func (n *notebook) timings(list map[string]*timing, limit int) []timed {
	ms := func(d time.Duration) float64 { return math.Round(float64(d.Microseconds())/10) / 100 }
	n.mu.Lock()
	defer n.mu.Unlock()
	out := []timed{}
	for what, t := range list {
		times := slices.Sorted(slices.Values(t.times))
		out = append(out, timed{what, t.count, t.failed, t.refused, ms(t.total), ms(times[len(times)/2]), ms(times[len(times)*95/100]), ms(t.longest)})
	}
	slices.SortFunc(out, func(a, b timed) int {
		return cmp.Or(cmp.Compare(b.TotalMS, a.TotalMS), cmp.Compare(b.Count, a.Count), cmp.Compare(a.What, b.What))
	})
	return out[:min(limit, len(out))]
}

// queryTimer notes how long the database takes. It keeps the SQL, which this code wrote, and never the values.
type queryTimer struct{}

type queryStart struct {
	at  time.Time
	sql string
}

func (queryTimer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, queryTimer{}, queryStart{time.Now(), q.SQL})
}

func (queryTimer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryEndData) {
	start, ok := ctx.Value(queryTimer{}).(queryStart)
	if !ok || len(start.sql) > 4000 { // the schema
		return
	}
	sql := strings.Join(strings.Fields(start.sql), " ")
	noted.time(noted.queries, sql, time.Since(start.at), q.Err != nil && !errors.Is(q.Err, context.Canceled), false)
}
