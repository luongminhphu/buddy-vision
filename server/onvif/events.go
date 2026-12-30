package onvif

import (
	"bufio"
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	nsEvents     = "http://www.onvif.org/ver10/events/wsdl"
	Notification = "http://docs.oasis-open.org/wsn/b-2"
	Addressing   = "http://www.w3.org/2005/08/addressing"

	longLife = 10 * time.Minute // for cameras that cannot renew
)

// Tests replace these.
var (
	shortLife = 2 * time.Minute // a subscription that the network cut off frees its place on the camera this soon
	patience  = time.Minute     // how long one is kept while the camera does not answer; less than its life
	retry     = 2 * time.Second
)

// Pull tells what the camera detects, through its event service at the given address, until something ends it. ready is
// called once it listens. After a lost answer nothing is sent, as it carries the login, until same finds the camera still
// at its address.
func (c *Client) Pull(ctx context.Context, events string, ready func(), same func(context.Context) error, found func(kind string)) error {
	if events == "" {
		return ErrUnsupported
	}
	tooShort, err := c.pull(ctx, events, shortLife, ready, same, found)
	if tooShort {
		_, err = c.pull(ctx, events, longLife, ready, same, found)
	}
	return err
}

// pull holds one subscription. tooShort tells that the camera seems unable to give or renew one with a life this short.
func (c *Client) pull(ctx context.Context, events string, life time.Duration, ready func(), same func(context.Context) error, found func(kind string)) (tooShort bool, err error) {
	created, lost := time.Now(), false
	refused := func(err error) bool {
		var fault Fault
		return life < longLife && !lost && time.Since(created) < 2*life && errors.As(err, &fault)
	}
	ends := fmt.Sprintf("PT%dS", max(1, int(life.Seconds())))
	r, err := c.eventCall(ctx, events, "", nsEvents, "EventPortType", "CreatePullPointSubscription",
		`<InitialTerminationTime>`+ends+`</InitialTerminationTime>`)
	if err != nil {
		return refused(err) && !errors.Is(err, ErrUnsupported), err
	}
	ref := r.Get("SubscriptionReference")
	addr := c.SameHost(ref.Text("Address"))
	if addr == "" {
		return false, ErrUnsupported
	}
	ready()
	// Some cameras name the subscription here instead of in the address.
	var echo strings.Builder
	if params := ref.Get("ReferenceParameters"); params != nil {
		for _, p := range params.Children {
			p.Write(&echo, "")
		}
	}
	// Cameras allow only a few subscriptions, so one is never left behind.
	away := false
	defer func() {
		if away {
			return // it ends by itself soon
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		c.eventCall(ctx, addr, echo.String(), Notification, "", "Unsubscribe", "")
	}()
	pause := func(d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	renewed, heard := time.Now(), time.Now()
	for {
		if time.Since(renewed) > life/2 {
			// Not every camera has Renew; those get a long life, and when it ends the next pull fails and we subscribe again.
			if _, err := c.eventCall(ctx, addr, echo.String(), Notification, "", "Renew", `<TerminationTime>`+ends+`</TerminationTime>`); refused(err) {
				return true, err
			}
			renewed = time.Now()
		}
		asked := time.Now()
		r, err := c.eventCall(ctx, addr, echo.String(), nsEvents, "PullPointSubscription", "PullMessages",
			`<Timeout>PT5S</Timeout><MessageLimit>50</MessageLimit>`)
		if errors.Is(err, ErrUnreachable) && ctx.Err() == nil && time.Since(heard) < patience {
			// Weak Wi-Fi. The camera keeps the subscription and what it sees meanwhile; a new one would take another place.
			for lost, away = true, true; away && time.Since(heard) < patience; away = err != nil {
				if !pause(retry) {
					return false, ctx.Err()
				}
				err = same(ctx)
			}
			if !away {
				if time.Since(renewed) > life/4 {
					renewed = time.Time{} // little of its life may be left
				}
				continue
			}
		}
		if err != nil {
			return refused(err), err
		}
		heard = time.Now()
		messages := r.All("NotificationMessage")
		for _, m := range messages {
			if kind := EventKind(m); kind != "" {
				found(kind)
			}
		}
		// A camera that ignores Timeout answers at once; do not hammer it.
		if len(messages) == 0 && time.Since(asked) < time.Second && !pause(time.Second) {
			return false, ctx.Err()
		}
	}
}

// eventCall adds the WS-Addressing headers that event services route by.
func (c *Client) eventCall(ctx context.Context, addr, echo, ns, port, op, body string) (*Node, error) {
	action := ns + "/" + port + "/" + op + "Request"
	if ns == Notification {
		action = "http://docs.oasis-open.org/wsn/bw-2/SubscriptionManager/" + op + "Request"
	}
	header := `<Action xmlns="` + Addressing + `">` + action + `</Action><To xmlns="` + Addressing + `">` + Esc(addr) + `</To>` + echo
	return c.Send(ctx, addr, ns, op, body, true, action, header)
}

// EventKind names a detection, or returns "" for one that ended, is only the state at
// subscription time, or that this app does not show.
func EventKind(notification *Node) string {
	message := notification.Get("Message", "Message")
	if message.Attr("PropertyOperation") == "Initialized" || message.Attr("PropertyOperation") == "Deleted" {
		return ""
	}
	topic := strings.ToLower(notification.Text("Topic"))
	hasState, active := false, false
	for _, item := range message.All("Data", "SimpleItem") {
		name, value := strings.ToLower(item.Attr("Name")), strings.ToLower(item.Attr("Value"))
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

var (
	dahuaEvent  = regexp.MustCompile(`^Code=(\w+);\s*action=(\w+);\s*index=(\d+)`)
	dahuaPerson = regexp.MustCompile(`"ObjectType"\s*:\s*"Human"`)

	DahuaMakers     = regexp.MustCompile(`(?i)dahua|amcrest|lorex|imou|lechange|^lc$`)
	HikvisionMakers = regexp.MustCompile(`(?i)hik|annke|hilook|hiwatch`)
)

// MakerSilence is after how long a maker's stream counts as broken: Dahua was asked for a heartbeat every 5 seconds,
// Hikvision sends one every 10.
const MakerSilence = time.Minute

// MakerStream says where a maker's cameras tell people from other movement, and how to read that. Over ONVIF it is often only
// "motion". The path is "" for all other makers.
func MakerStream(manufacturer string) (path string, listen func(from io.Reader, alive func(), found func(kind string)) error) {
	switch {
	case DahuaMakers.MatchString(manufacturer):
		return "/cgi-bin/eventManager.cgi?action=attach&codes=[All]&heartbeat=5", dahuaEvents
	case HikvisionMakers.MatchString(manufacturer):
		return "/ISAPI/Event/notification/alertStream", hikvisionEvents
	}
	return "", nil
}

func dahuaEvents(from io.Reader, alive func(), found func(kind string)) error {
	lines := bufio.NewScanner(from)
	lines.Buffer(nil, 1<<20)
	begun := false // inside an event that has just begun and has no kind yet
	for lines.Scan() {
		alive()
		line := strings.TrimSpace(lines.Text())
		if m := dahuaEvent.FindStringSubmatch(line); m != nil {
			begun = (m[2] == "Start" || m[2] == "Pulse") && m[3] == "0" // shortcut: channel 1 only, as in the options
			switch code := strings.ToLower(m[1]); {
			case begun && strings.Contains(code, "human"):
				found("person")
				begun = false
			case begun && code == "smartmotionvehicle":
				found("vehicle")
				begun = false
			}
		} else if strings.HasPrefix(line, "--") {
			begun = false
		}
		if begun && dahuaPerson.MatchString(line) { // someone crossed a line or entered an area
			found("person")
			begun = false
		}
	}
	return lines.Err()
}

// hikvisionEvents reads one XML document after another. The parts between them are left alone: cameras close the multipart
// answer after each and go on, and their stated lengths are wrong.
func hikvisionEvents(from io.Reader, alive func(), found func(kind string)) error {
	const begin, end = "<EventNotificationAlert", "</EventNotificationAlert>"
	lines := bufio.NewScanner(from)
	lines.Buffer(nil, 1<<20)
	var text strings.Builder
	for lines.Scan() {
		alive()
		line := lines.Text()
		if at := strings.Index(line, begin); at >= 0 {
			text.Reset()
			line = line[at:]
		} else if text.Len() == 0 {
			continue
		}
		text.WriteString(line + "\n")
		if text.Len() > 1<<20 {
			text.Reset()
		}
		doc, _, whole := strings.Cut(text.String(), end)
		if !whole {
			continue
		}
		text.Reset()
		var event Node
		if xml.Unmarshal([]byte(doc+end), &event) != nil || event.Text("eventState") != "active" {
			continue
		}
		if channel := cmp.Or(event.Text("dynChannelID"), event.Text("channelID")); channel != "" && channel != "1" { // shortcut: channel 1 only, as in the options
			continue
		}
		targets := append(event.All("targetType"), event.All("DetectionRegionList", "DetectionRegionEntry", "detectionTarget")...)
		for kind, target := range map[string]string{"person": "human", "vehicle": "vehicle"} {
			if slices.ContainsFunc(targets, func(n *Node) bool { return strings.EqualFold(n.Text(), target) }) {
				found(kind)
			}
		}
	}
	return lines.Err()
}

// Stream signs in like HTTP, but leaves the answer open.
func (c *Client) Stream(ctx context.Context, addr string) (*http.Response, error) {
	client := &http.Client{Transport: c.Web.Transport, CheckRedirect: c.Web.CheckRedirect} // no time limit
	authorization := ""
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
		if err != nil {
			return nil, err
		}
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		resp, err := client.Do(req)
		if err != nil || resp.StatusCode != http.StatusUnauthorized || authorization != "" {
			return resp, err
		}
		resp.Body.Close()
		if authorization = Authorization(resp.Header.Values("WWW-Authenticate"), http.MethodGet, req.URL.RequestURI(), c.Username, c.Password); authorization == "" {
			return resp, nil
		}
	}
}

// Listen reads the stream of a camera's maker until something ends it. See MakerStream.
func (c *Client) Listen(ctx context.Context, addr string, read func(from io.Reader, alive func(), found func(kind string)) error, found func(kind string)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	quiet := time.AfterFunc(MakerSilence, cancel)
	defer quiet.Stop()
	resp, err := c.Stream(ctx, addr)
	if err != nil {
		return errors.Join(ErrUnreachable, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return read(resp.Body, func() { quiet.Reset(MakerSilence) }, found)
	case http.StatusUnauthorized:
		return ErrAuth
	}
	return ErrUnsupported
}
