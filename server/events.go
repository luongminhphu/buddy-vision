package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"
)

const (
	nsEvents       = "http://www.onvif.org/ver10/events/wsdl"
	nsNotification = "http://docs.oasis-open.org/wsn/b-2"
	nsAddressing   = "http://www.w3.org/2005/08/addressing"

	subscriptionLife = "PT10M"
	renewEvery       = 8 * time.Minute
	sameEventWithin  = 15 * time.Second // cameras repeat a detection while it lasts
)

// watchEvents keeps one ONVIF event subscription per camera, following the camera list.
func (a *app) watchEvents(ctx context.Context) {
	type watcher struct {
		cam    camera
		cancel context.CancelFunc
	}
	running := map[string]watcher{}
	for {
		list, err := a.store.cameras()
		if err != nil {
			slog.Error("event watch: list cameras", "err", err)
		}
		seen := map[string]bool{}
		for _, c := range list {
			cam, err := a.store.camera(c.ID)
			if err != nil {
				slog.Error("event watch: read camera", "camera", c.ID, "err", err)
				continue
			}
			seen[cam.ID] = true
			if w, ok := running[cam.ID]; ok {
				if w.cam == cam {
					continue
				}
				w.cancel()
			}
			camCtx, cancel := context.WithCancel(ctx)
			running[cam.ID] = watcher{cam, cancel}
			go a.watchCamera(camCtx, cam.ID)
		}
		for id, w := range running {
			if !seen[id] && err == nil {
				w.cancel()
				delete(running, id)
			}
		}
		if !sleep(ctx, 10*time.Second) {
			return
		}
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func (a *app) watchCamera(ctx context.Context, id string) {
	last := map[string]time.Time{}
	for wait := 5 * time.Second; ; wait = min(wait*2, 5*time.Minute) {
		started := time.Now()
		err := a.pullEvents(ctx, id, func(kind string) {
			now := time.Now()
			repeated := now.Sub(last[kind]) < sameEventWithin
			last[kind] = now
			if repeated {
				return
			}
			if err := a.store.addEvent(id, kind, now); err != nil {
				slog.Error("event not saved", "camera", id, "err", err)
			}
			go a.onEvent(ctx, id, kind, now)
		})
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errUnsupported) {
			slog.Info("camera has no events", "camera", id)
			return
		}
		a.forget(id)
		if time.Since(started) > time.Minute {
			wait = 5 * time.Second
		}
		slog.Info("event watch interrupted", "camera", id, "retry", wait, "err", err)
		if !sleep(ctx, wait) {
			return
		}
	}
}

func (a *app) pullEvents(ctx context.Context, id string, found func(kind string)) error {
	conn, err := a.conn(ctx, id)
	if err != nil {
		return err
	}
	if conn.events == "" {
		return errUnsupported
	}
	r, err := conn.eventCall(ctx, conn.events, "", nsEvents, "EventPortType", "CreatePullPointSubscription",
		`<InitialTerminationTime>`+subscriptionLife+`</InitialTerminationTime>`)
	if err != nil {
		return err
	}
	ref := r.get("SubscriptionReference")
	addr := conn.sameHost(ref.text("Address"))
	if addr == "" {
		return errUnsupported
	}
	// Some cameras name the subscription here instead of in the address.
	var echo strings.Builder
	if params := ref.get("ReferenceParameters"); params != nil {
		for _, p := range params.Children {
			p.write(&echo, "")
		}
	}
	// Cameras allow only a few subscriptions, so one is never left behind.
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		conn.eventCall(ctx, addr, echo.String(), nsNotification, "", "Unsubscribe", "")
	}()
	renewed := time.Now()
	for {
		if time.Since(renewed) > renewEvery {
			// Not every camera has Renew; for those the next pull fails and we subscribe again.
			conn.eventCall(ctx, addr, echo.String(), nsNotification, "", "Renew", `<TerminationTime>`+subscriptionLife+`</TerminationTime>`)
			renewed = time.Now()
		}
		asked := time.Now()
		r, err := conn.eventCall(ctx, addr, echo.String(), nsEvents, "PullPointSubscription", "PullMessages",
			`<Timeout>PT5S</Timeout><MessageLimit>50</MessageLimit>`)
		if err != nil {
			return err
		}
		messages := r.all("NotificationMessage")
		for _, m := range messages {
			if kind := eventKind(m); kind != "" {
				found(kind)
			}
		}
		// A camera that ignores Timeout answers at once; do not hammer it.
		if len(messages) == 0 && time.Since(asked) < time.Second && !sleep(ctx, time.Second) {
			return ctx.Err()
		}
	}
}

// eventCall adds the WS-Addressing headers that event services route by.
func (c *onvifConn) eventCall(ctx context.Context, addr, echo, ns, port, op, body string) (*node, error) {
	action := ns + "/" + port + "/" + op + "Request"
	if ns == nsNotification {
		action = "http://docs.oasis-open.org/wsn/bw-2/SubscriptionManager/" + op + "Request"
	}
	header := `<Action xmlns="` + nsAddressing + `">` + action + `</Action><To xmlns="` + nsAddressing + `">` + esc(addr) + `</To>` + echo
	return c.send(ctx, addr, ns, op, body, true, action, header)
}

// eventKind names a detection, or returns "" for one that ended, is only the state at
// subscription time, or that this app does not show.
func eventKind(notification *node) string {
	message := notification.get("Message", "Message")
	if message.attr("PropertyOperation") == "Initialized" || message.attr("PropertyOperation") == "Deleted" {
		return ""
	}
	topic := strings.ToLower(notification.text("Topic"))
	hasState, active := false, false
	for _, item := range message.all("Data", "SimpleItem") {
		name, value := strings.ToLower(item.attr("Name")), strings.ToLower(item.attr("Value"))
		if value != "true" && value != "false" && !((name == "state" || strings.HasPrefix(name, "is")) && (value == "1" || value == "0")) {
			continue
		}
		hasState = true
		if value == "true" || value == "1" {
			active = true
			topic += "/" + name // Tapo tells people, pets and vehicles apart by this name
		}
	}
	if hasState && !active {
		return ""
	}
	for _, k := range [][2]string{
		{"people", "person"}, {"human", "person"}, {"person", "person"}, {"vehicle", "vehicle"}, {"ispet", "pet"},
		{"face", "face"}, {"tamper", "tamper"}, {"line", "line"}, {"fielddetector", "intrusion"}, {"intrusion", "intrusion"},
		{"motion", "motion"},
	} {
		if strings.Contains(topic, k[0]) {
			return k[1]
		}
	}
	return ""
}
