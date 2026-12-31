package spoke

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

// A Zigbee stick in this machine is served by our own driver (zigbee_own.go), or else by a Zigbee2MQTT of our own: the service "zigbee" in deploy/docker/compose.yaml. It
// connects to the gateway like any other, and is asked here to let new devices in and to forget old ones.

const (
	HelperUser  = "zigbee"
	HelperTopic = "buddy-zigbee"
	pairFor     = 254 * time.Second // the longest that Zigbee allows
	helperWait  = 10 * time.Second
)

type zigbeeHelper struct {
	online  bool
	until   int64  // new devices may join until then
	meeting string // the address of one that is telling what it can do
	failed  bool   // the last one did not
}

// ZigbeeState is how it is going.
type ZigbeeState struct {
	Online  bool  `json:"online"`
	Until   int64 `json:"until"`   // in seconds; 0 when nobody may join
	Meeting bool  `json:"meeting"` // a new device is telling what it can do
	Failed  bool  `json:"failed"`  // the last one could not

	// only of our own driver, see zigbee_own.go
	Trouble   Trouble `json:"-"`
	Full      bool    `json:"full"`    // no more devices fit
	Counter   bool    `json:"counter"` // the stick did not take over the frame counter
	Unwilling int     `json:"-"`       // devices that would not be set up to report
	Zone      bool    `json:"-"`       // a sensor warns of something that the app does not know
}

// hear is called with the gateway's lock, and what stands after "bridge/" in the topic.
func (z *zigbeeHelper) hear(about string, payload []byte) {
	switch about {
	case "state":
		if z.online = !offline(payload); !z.online {
			*z = zigbeeHelper{}
		}
	case "info":
		var info struct {
			Joining bool  `json:"permit_join"`
			End     int64 `json:"permit_join_end"` // in milliseconds
		}
		if json.Unmarshal(payload, &info) == nil {
			if z.until = 0; info.Joining {
				z.until = info.End / 1000
			}
		}
	case "event":
		var event struct {
			Type string `json:"type"`
			Data struct {
				Address string `json:"ieee_address"`
				Status  string `json:"status"`
			} `json:"data"`
		}
		if json.Unmarshal(payload, &event) != nil {
			return
		}
		switch {
		case event.Type == "device_joined", event.Type == "device_interview" && event.Data.Status == "started":
			z.meeting, z.failed = event.Data.Address, false
		case event.Type == "device_interview" && event.Data.Address == z.meeting:
			z.meeting, z.failed = "", event.Data.Status == "failed"
		case event.Type == "device_leave" && event.Data.Address == z.meeting:
			z.meeting = ""
		}
	}
}

// Zigbee tells how the stick of this machine is doing.
func (s *Station) Zigbee() ZigbeeState {
	if s.Own != nil {
		return s.Own.state()
	}
	g := s.entrance()
	if g == nil {
		return ZigbeeState{}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	z := g.zigbee
	if z.until < time.Now().Unix() {
		z.until = 0
	}
	return ZigbeeState{Online: g.broker != nil && z.online, Until: z.until, Meeting: z.meeting != "", Failed: z.failed}
}

// askZigbee asks Zigbee2MQTT for something and waits for it to be so.
func (s *Station) askZigbee(ctx context.Context, topic string, question any, done func() bool) error {
	g := s.entrance()
	if g == nil || !s.Zigbee().Online {
		return errors.New("zigbee is not running")
	}
	raw, err := json.Marshal(question)
	if err != nil {
		return err
	}
	if err := g.say(HelperTopic+"/bridge/request/"+topic, string(raw)); err != nil {
		return err
	}
	for end := time.Now().Add(helperWait); time.Now().Before(end); {
		if done() {
			return nil
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return errors.New("zigbee2mqtt did not do it")
}

// Pair lets new Zigbee devices in for some minutes, or no longer.
func (s *Station) Pair(ctx context.Context, on bool) error {
	if s.Own != nil {
		return s.Own.pair(ctx, on)
	}
	seconds := 0
	if on {
		seconds = int(pairFor / time.Second)
	}
	return s.askZigbee(ctx, "permit_join", map[string]int{"time": seconds}, func() bool { return (s.Zigbee().Until > 0) == on })
}

// Unpair forgets a device. One that sleeps or is broken doesn't answer, and is then taken off the list without its word.
func (s *Station) Unpair(ctx context.Context, thing string) error {
	if s.Own != nil {
		return s.Own.unpair(ctx, thing)
	}
	address, ok := strings.CutPrefix(thing, "zigbee/")
	there := func() bool {
		return slices.ContainsFunc(s.Gateway().Things, func(t Thing) bool { return t.ID == thing && t.Paired })
	}
	if !ok || !there() {
		return errors.New("no such device")
	}
	gone := func() bool { return !there() }
	if err := s.askZigbee(ctx, "device/remove", map[string]any{"id": address}, gone); err == nil || ctx.Err() != nil {
		return err
	}
	return s.askZigbee(ctx, "device/remove", map[string]any{"id": address, "force": true}, gone)
}
