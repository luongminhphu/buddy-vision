package spoke

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Our own Zigbee2MQTT has a password of its own and hears and says nothing but its own.
func TestZigbeeHelperAtTheDoor(t *testing.T) {
	key := ""
	s := stationWith(t, Setup{Gateway: "p"}, func() string { return key })
	if _, ok := connectAs(t, HelperUser, "", "a", ""); ok {
		t.Error("let in without a key while Zigbee is off")
	}
	if _, ok := connectAs(t, HelperUser, "p", "a", ""); ok {
		t.Error("the password of the devices works for the helper")
	}
	key = "k"
	if _, ok := connect(t, "k", "a", ""); ok {
		t.Error("the key of the helper works for devices")
	}
	other, _ := connect(t, "p", "#", "")
	z, ok := connectAs(t, HelperUser, "k", "+/#", "") // not "#" again: the filter is also the name of the client
	if !ok {
		t.Fatal("the helper is not let in")
	}
	z.say("zigbee2mqtt/Ổ cắm quạt/set", `{"state":"ON"}`)
	z.say(HelperTopic+"/bridge/state", `{"state":"online"}`)
	until(t, "online", func() bool { return s.Zigbee().Online })
	other.say("secret", "x")
	until(t, "what the other says", func() bool {
		other.mu.Lock()
		defer other.mu.Unlock()
		return len(other.got) > 0 && other.got[len(other.got)-1][0] == "secret"
	})
	other.mu.Lock()
	defer other.mu.Unlock()
	for _, m := range other.got {
		if strings.HasPrefix(m[0], "zigbee2mqtt/") {
			t.Error("the helper gives orders to devices that aren't its own")
		}
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	if len(z.got) > 0 {
		t.Error("the helper hears others:", z.got)
	}
}

func TestZigbeePairing(t *testing.T) {
	s := stationWith(t, Setup{Gateway: "p"}, func() string { return "k" })
	if err := s.Pair(t.Context(), true); err == nil {
		t.Error("pairing without Zigbee2MQTT")
	}
	raw, err := os.ReadFile("testdata/zigbee2mqtt-devices.json")
	if err != nil {
		t.Fatal(err)
	}
	const door = "0x00158d0000000001"
	list := strings.Replace(string(raw), `"Cửa chính"`, `"`+door+`"`, 1) // as it is called before anybody names it
	z, _ := connectAs(t, HelperUser, "k", HelperTopic+"/bridge/request/#", "")
	z.when(func(topic, payload string) {
		switch _, request, _ := strings.Cut(topic, "/request/"); {
		case request == "permit_join" && payload == `{"time":254}`:
			z.say(HelperTopic+"/bridge/info", `{"permit_join":true,"permit_join_end":`+strconv.FormatInt(time.Now().Add(pairFor).UnixMilli(), 10)+`}`)
		case request == "permit_join":
			z.say(HelperTopic+"/bridge/info", `{"permit_join":false}`)
		case request == "device/remove" && payload == `{"id":"`+door+`"}`:
			z.say(HelperTopic+"/bridge/devices", `[]`)
		}
	})
	z.say(HelperTopic+"/bridge/state", `{"state":"online"}`)
	until(t, "online", func() bool { return s.Zigbee().Online })
	if err := s.Pair(t.Context(), true); err != nil || s.Zigbee().Until < time.Now().Unix()+200 {
		t.Error(err, s.Zigbee())
	}
	event := func(kind, status string) {
		z.say(HelperTopic+"/bridge/event", `{"type":"`+kind+`","data":{"ieee_address":"`+door+`","status":"`+status+`"}}`)
	}
	event("device_joined", "")
	until(t, "meeting", func() bool { return s.Zigbee().Meeting })
	event("device_interview", "failed")
	until(t, "failed", func() bool { z := s.Zigbee(); return z.Failed && !z.Meeting })
	event("device_interview", "started")
	event("device_interview", "successful")
	until(t, "met", func() bool { z := s.Zigbee(); return !z.Failed && !z.Meeting })
	if err := s.Pair(t.Context(), false); err != nil || s.Zigbee().Until != 0 {
		t.Error(err, s.Zigbee())
	}

	z.say(HelperTopic+"/bridge/devices", list)
	until(t, "the door", func() bool { return len(s.Gateway().Things) == 8 })
	for _, thing := range s.Gateway().Things {
		if !thing.Paired || thing.Name == "" || strings.HasPrefix(thing.Name, "0x") {
			t.Errorf("%+v", thing)
		}
	}
	for _, wrong := range []string{door, "zigbee/0x1", "shelly/1", `zigbee/x","force":true`} {
		if err := s.Unpair(t.Context(), wrong); err == nil {
			t.Error("removed", wrong)
		}
	}
	if err := s.Unpair(t.Context(), "zigbee/"+door); err != nil {
		t.Error(err)
	}
	z.say(HelperTopic+"/bridge/state", `{"state":"offline"}`)
	until(t, "offline", func() bool { return s.Zigbee() == ZigbeeState{} })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Pair(ctx, true); err == nil {
		t.Error("pairing while it is offline")
	}
}
