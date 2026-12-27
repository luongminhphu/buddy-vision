package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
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

// noticed keeps a detection and tells whoever wants to know. Every way of hearing a camera ends here.
func (a *app) noticed(ctx context.Context, id, kind string) {
	if err := a.hidden(id); err != nil {
		if !errors.Is(err, errCovered) {
			slog.Error("event left out", "camera", id, "err", err)
		}
		return
	}
	now := time.Now()
	go a.seekChildren(ctx, id, kind) // also when repeated: it keeps its own pace
	go a.seekRegulars(ctx, id, kind)
	last, known := a.lastSeen.Swap([2]string{id, kind}, now)
	if known && now.Sub(last.(time.Time)) < sameEventWithin {
		return
	}
	if event, err := a.store.addEvent(id, kind, now); err != nil {
		slog.Error("event not saved", "camera", id, "err", err)
	} else {
		looks := (kind == "motion" || slices.Contains(peopleKinds, kind)) && a.findsPeople(id)
		saw := occurrence{kind: "seen", cameraID: id, sees: kind, eventID: event, at: now, looked: !looks}
		if looks && len(a.mes()) > 0 {
			go a.waitForMe(ctx, saw)
			return
		}
		go a.picture(ctx, id, event, kind, now, looks)
		go a.automate(saw)
	}
	go a.onEvent(ctx, id, kind, now, false)
}

func (a *app) watchCamera(ctx context.Context, id string) {
	found := func(kind string) { a.noticed(ctx, id, kind) }
	go a.watchMaker(ctx, id, found)
	for wait := 5 * time.Second; ; wait = min(wait*2, 5*time.Minute) {
		started := time.Now()
		err := a.pullEvents(ctx, id, found)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errUnsupported) {
			slog.Info("camera has no events", "camera", id)
			a.setSilent(id, "none")
			return
		}
		a.forget(id)
		if time.Since(started) > time.Minute {
			wait = 5 * time.Second
		} else {
			a.setSilent(id, "failed") // a wrong password too: the camera answers, but tells us nothing
		}
		slog.Info("event watch interrupted", "camera", id, "retry", wait, "err", err)
		if !sleep(ctx, wait) {
			return
		}
	}
}

// picture keeps what the camera saw when it reported an event, and finds out who it was. onlyMe is as in seekPeople.
func (a *app) picture(ctx context.Context, cameraID string, id int64, kind string, at time.Time, looks bool) (onlyMe bool) {
	e := event{ID: id, CameraID: cameraID, Kind: kind, At: at.Unix()}
	seen := a.keepPicture(ctx, e)
	named := false
	if looks {
		named, onlyMe = a.seekPeople(ctx, e, seen)
	}
	if seen != nil && !named { // with a name no picture has to leave the house for it
		a.suggest(context.WithoutCancel(ctx), e)
	}
	return onlyMe
}

// keepPicture returns the picture as the camera gave it, nil when there is none.
func (a *app) keepPicture(ctx context.Context, e event) []byte {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	conn, err := a.conn(ctx, e.CameraID)
	if err != nil {
		return nil // the watcher reports and retries lost cameras
	}
	whole, _, err := conn.snapshot(ctx)
	data := whole
	if err == nil {
		a.shrinking <- struct{}{}
		data, err = shrink(ctx, data, 960, 8) // kept by the thousand
		<-a.shrinking
	}
	if err == nil {
		err = a.store.addEventPicture(e.ID, data)
	}
	if err != nil {
		slog.Info("no picture for event", "camera", e.CameraID, "err", err)
		return nil
	}
	return whole
}

// watchHealth finds cameras that lost power or network, so that silence is not taken for calm.
// It only opens a connection: signing in every time could lock the account.
func (a *app) watchHealth(ctx context.Context) {
	losses := lossNews{out: map[string]bool{}, told: map[string]time.Time{}}
	for round := 0; ; round++ {
		list, err := a.store.cameras()
		if err != nil {
			slog.Error("camera health", "err", err)
		}
		hub.look(ctx, false)
		var wg sync.WaitGroup
		samples := make([]*sample, len(list))
		for i, c := range list {
			if !a.upgrading(c.ID) { // it restarts on purpose
				wg.Go(func() { samples[i] = a.checkHealth(ctx, c) })
			}
		}
		wg.Wait()
		a.store.keepSamples(samples...)
		a.store.forgetSamples(time.Now())
		if round%120 == 1 { // every hour, and soon after the start, when the cameras have been opened
			a.learnIDs(ctx)
		}
		a.mu.Lock()
		missed := maps.Clone(a.missed)
		a.mu.Unlock()
		a.findMoved(ctx, slices.DeleteFunc(slices.Clone(list), func(c camera) bool { return !searchNow(missed[c.ID]) }))
		a.mu.Lock()
		missed = maps.Clone(a.missed)
		a.mu.Unlock()
		// A camera in a home that is cut off is no news of its own: watchHomes tells about the home.
		list = slices.DeleteFunc(list, func(c camera) bool { home := homeOf(c); return home != 0 && hub.get(home) == nil })
		for _, news := range losses.next(list, missed, time.Now()) {
			a.tell(0, news.text)
		}
		if !sleep(ctx, 30*time.Second) {
			return
		}
	}
}

const (
	lostAfter = 4         // failed checks, about two minutes: a camera that restarts is no news
	lostEvery = time.Hour // so that a camera on weak Wi-Fi does not ring all day
)

// lossNews remembers which cameras the phones were told about.
type lossNews struct {
	out  map[string]bool
	told map[string]time.Time
}

type news struct {
	lost    bool
	cameras []camera
}

// text tells one person about the cameras they may see.
func (n news) text(sees scope) message {
	var names []string
	camera := "" // only news about one camera opens it
	for _, c := range n.cameras {
		if sees.sees(c.ID) {
			names, camera = append(names, c.Name), c.ID
		}
	}
	switch {
	case len(names) == 0:
		return message{}
	case len(names) == 1 && n.lost:
		return message{title: names[0] + " mất kết nối", body: "Kiểm tra camera còn điện và còn mạng không.", camera: camera}
	case len(names) == 1:
		return message{title: names[0] + " đã kết nối lại", body: "Camera hoạt động bình thường.", camera: camera}
	case n.lost:
		return message{title: fmt.Sprintf("%d camera mất kết nối", len(names)), body: strings.Join(names, ", ") + ". Kiểm tra điện và mạng trong nhà."}
	}
	return message{title: fmt.Sprintf("%d camera đã kết nối lại", len(names)), body: strings.Join(names, ", ") + "."}
}

// next returns at most two messages, however many cameras a power cut takes: one for those lost, one for those back.
func (l lossNews) next(list []camera, missed map[string]int, now time.Time) []news {
	var lost, back []camera
	for _, c := range list {
		switch {
		case missed[c.ID] >= lostAfter && !l.out[c.ID] && now.Sub(l.told[c.ID]) >= lostEvery:
			l.out[c.ID], l.told[c.ID] = true, now
			lost = append(lost, c)
		case missed[c.ID] == 0 && l.out[c.ID]:
			delete(l.out, c.ID)
			back = append(back, c)
		}
	}
	var out []news
	if len(lost) > 0 {
		out = append(out, news{true, lost})
	}
	if len(back) > 0 {
		out = append(out, news{false, back})
	}
	return out
}

// checkHealth returns what it measured, or nil when the server stops.
func (a *app) checkHealth(ctx context.Context, c camera) *sample {
	started := time.Now()
	err := c.reach(ctx)
	took := time.Since(started)
	if errors.Is(err, errOtherDevice) { // nothing meant for the camera may go there
		a.live.drop(c.ID)
		a.forget(c.ID)
	}
	a.mu.Lock()
	if err == nil {
		delete(a.missed, c.ID)
	} else if ctx.Err() == nil {
		a.missed[c.ID]++
	}
	a.mu.Unlock()
	if ctx.Err() != nil {
		return nil
	}
	return a.measure(ctx, c, err == nil, took, started)
}

// health needs two misses in a row, so one lost packet does not alarm anyone.
func (a *app) health(id string) (offline bool, events string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.missed[id] >= 2, a.silent[id]
}

func (a *app) setSilent(id, why string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.silent[id] = why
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
	a.setSilent(id, "")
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
