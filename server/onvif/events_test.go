package onvif

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"sync"
	"testing"
	"time"
)

var operation = regexp.MustCompile(`<s:Body><(\w+)`)

// flaky is a camera whose answers a test chooses: "" is a good one, "cut" none at all, anything else a fault.
type flaky struct {
	*httptest.Server
	mu   sync.Mutex
	asks []string
}

func newFlaky(t *testing.T, answer func(op string, nth int, body string) string) (*flaky, *Client) {
	f := &flaky{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		op := operation.FindStringSubmatch(string(body))[1]
		f.mu.Lock()
		f.asks = append(f.asks, op)
		f.mu.Unlock()
		nth := f.count(op)
		inner := ""
		switch said := answer(op, nth, string(body)); {
		case said == "cut":
			panic(http.ErrAbortHandler)
		case said != "":
			fmt.Fprintf(w, `<Envelope><Body><Fault><Reason><Text>%s</Text></Reason></Fault></Body></Envelope>`, said)
			return
		case op == "CreatePullPointSubscription":
			inner = `<SubscriptionReference><Address>` + f.URL + `/sub</Address></SubscriptionReference>`
		case op == "PullMessages":
			inner = `<NotificationMessage><Topic>People</Topic></NotificationMessage>`
			time.Sleep(5 * time.Millisecond)
		}
		fmt.Fprintf(w, `<Envelope><Body><%sResponse>%s</%sResponse></Body></Envelope>`, op, inner, op)
	}))
	t.Cleanup(f.Close)
	return f, &Client{Web: f.Client(), Device: f.URL}
}

// asked is safe while the camera still answers: a cut connection ends the call before the handler.
func (f *flaky) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asks)
}

func (f *flaky) count(op string) (n int) {
	for _, x := range f.asked() {
		if x == op {
			n++
		}
	}
	return n
}

func quickly(t *testing.T, life, wait time.Duration) {
	a, b, c := shortLife, patience, retry
	shortLife, patience, retry = life, wait, time.Millisecond
	t.Cleanup(func() { shortLife, patience, retry = a, b, c })
}

func here(context.Context) error { return nil }

func TestPullKeepsSubscription(t *testing.T) {
	quickly(t, time.Minute, 10*time.Second)
	f, c := newFlaky(t, func(op string, nth int, _ string) string {
		if op == "PullMessages" && nth >= 2 && nth <= 4 {
			return "cut"
		}
		return ""
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	seen, checks := 0, 0
	c.Pull(ctx, f.URL, func() {}, func(context.Context) error { checks++; return nil }, func(string) {
		if seen++; seen == 3 {
			cancel()
		}
	})
	if n := f.count("CreatePullPointSubscription"); seen != 3 || n != 1 || checks != 3 {
		t.Errorf("%d events, %d subscriptions, %d checks of the address", seen, n, checks)
	}
	if f.count("Unsubscribe") != 1 {
		t.Error("the subscription was left behind")
	}
}

func TestPullSendsNothingToAnotherDevice(t *testing.T) {
	quickly(t, time.Minute, 50*time.Millisecond)
	f, c := newFlaky(t, func(op string, _ int, _ string) string {
		if op == "PullMessages" {
			return "cut"
		}
		return ""
	})
	other := fmt.Errorf("%w: another device", ErrUnreachable)
	err := c.Pull(t.Context(), f.URL, func() {}, func(context.Context) error { return other }, func(string) {})
	if want := []string{"CreatePullPointSubscription", "PullMessages"}; !errors.Is(err, other) || !slices.Equal(f.asked(), want) {
		t.Errorf("%v after %v", err, f.asked())
	}
}

func TestPullLives(t *testing.T) {
	long := regexp.MustCompile(`PT600S`)
	for _, x := range []struct {
		name     string
		refuses  func(op, body string) bool
		creates  int
		longOnes int
	}{
		{"renews", func(string, string) bool { return false }, 1, 0},
		{"cannot renew", func(op, _ string) bool { return op == "Renew" }, 2, 1},
		{"takes no short one", func(op, body string) bool {
			return op == "CreatePullPointSubscription" && !long.MatchString(body)
		}, 2, 1},
	} {
		t.Run(x.name, func(t *testing.T) {
			quickly(t, 100*time.Millisecond, time.Second)
			var mu sync.Mutex
			longOnes := 0
			f, c := newFlaky(t, func(op string, _ int, body string) string {
				mu.Lock()
				defer mu.Unlock()
				if op == "CreatePullPointSubscription" && long.MatchString(body) {
					longOnes++
				}
				if x.refuses(op, body) {
					return "Failed"
				}
				return ""
			})
			ctx, cancel := context.WithTimeout(t.Context(), 400*time.Millisecond)
			defer cancel()
			c.Pull(ctx, f.URL, func() {}, here, func(string) {})
			mu.Lock()
			defer mu.Unlock()
			if n := f.count("CreatePullPointSubscription"); n != x.creates || longOnes != x.longOnes {
				t.Errorf("%d subscriptions, %d of them long", n, longOnes)
			}
			if x.creates == 1 && f.count("Renew") < 2 {
				t.Errorf("renewed %d times", f.count("Renew"))
			}
		})
	}
}
