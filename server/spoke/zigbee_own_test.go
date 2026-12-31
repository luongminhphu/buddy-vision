package spoke

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Which copy of a Zigbee network counts: the frame counter of a network must never go down.
func TestNewerNetwork(t *testing.T) {
	doc := func(key string, counter int, devices string) []byte {
		return fmt.Appendf(nil, `{"metadata":{"format":"zigpy/open-coordinator-backup"},"network_key":{"key":%q,"frame_counter":%d},"buddy":%q}`, key, counter, devices)
	}
	for name, c := range map[string]struct {
		file, database []byte
		changed        bool
		key            string // "" : the file stays
		counter        uint64
	}{
		"no copy yet":                      {doc("a", 5, ""), nil, true, "", 0},
		"no file":                          {nil, doc("a", 5, ""), false, "a", 5},
		"a broken file":                    {[]byte("{"), doc("a", 5, ""), false, "a", 5},
		"not stored before a power cut":    {doc("a", 9, "new"), doc("a", 5, "old"), false, "", 0},
		"another network not stored yet":   {doc("b", 0, ""), doc("a", 5, ""), false, "", 0},
		"another hub counted further":      {doc("a", 5, ""), doc("a", 9, ""), true, "a", 9},
		"an old backup of the same":        {doc("a", 900, "new"), doc("a", 5, "old"), true, "a", 900},
		"an old backup, nothing counted":   {doc("a", 5, "new"), doc("a", 5, "old"), true, "a", 5},
		"a backup of another network":      {doc("b", 900, ""), doc("a", 5, ""), true, "a", 5},
		"a copy that is no copy of a net.": {doc("a", 5, ""), []byte("{}"), true, "", 0},
	} {
		key, counter, ok := network(newer(c.file, c.database, c.changed))
		if ok != (c.key != "") || key != c.key || counter != c.counter {
			t.Errorf("%s: %q %d %v", name, key, counter, ok)
		}
	}
}

// Only a file that can't be read, with no copy anywhere, asks for a backup. What may pass is tried again.
func TestWhatIsSaidWhenTheDriverEnds(t *testing.T) {
	for name, c := range map[string]struct {
		load error
		why  string
		want Trouble
	}{
		"the database does not answer": {errors.New("down"), "", ZigbeeLater},
		"the disk is full":             {nil, "the state file can't be written: no space", ZigbeeLater},
		"damaged, and no copy":         {nil, "damaged, and it can't be taken from the stick: none", ZigbeeNoState},
	} {
		dir := t.TempDir()
		program := filepath.Join(dir, "driver")
		os.WriteFile(filepath.Join(dir, "says"), fmt.Appendf(nil, `{"e":"fatal","why":%q}`+"\n", c.why), 0o644)
		os.WriteFile(program, []byte("#!/bin/sh\ncat \""+dir+"/says\"\nexit 5\n"), 0o755)
		z := &OwnZigbee{Program: program, Dir: dir, Load: func() ([]byte, error) { return nil, c.load }}
		z.Stick = func() (ZigbeeStick, bool) { return ZigbeeStick{}, true }
		if got := z.once(context.Background(), &Station{}, ZigbeeStick{}); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// The file and the database's copy, over restore() and keep() as the driver's starts and ends run them.
func TestKeptNetwork(t *testing.T) {
	doc := func(counter int) []byte {
		return fmt.Appendf(nil, `{"metadata":{"format":"zigpy/open-coordinator-backup"},"network_key":{"key":"a","frame_counter":%d}}`, counter)
	}
	var database []byte
	var down bool
	z := &OwnZigbee{Dir: filepath.Join(t.TempDir(), "zigbee"),
		Load: func() ([]byte, error) { return database, nil },
		Store: func(was [32]byte, state []byte) error {
			if down || was != sha256.Sum256(database) {
				return errors.New("not now")
			}
			database = state
			return nil
		}}
	path := filepath.Join(z.Dir, stateFile)
	restore := func(what string, file, kept int) {
		t.Helper()
		if err := z.restore(); err != nil {
			t.Fatal(what, err)
		}
		got, _ := os.ReadFile(path)
		if _, counter, _ := network(got); counter != uint64(file) {
			t.Errorf("%s: the file counts %d", what, counter)
		}
		if _, counter, _ := network(database); counter != uint64(kept) {
			t.Errorf("%s: the database counts %d", what, counter)
		}
	}
	write := func(counter int) { os.WriteFile(path, doc(counter), 0o600) }
	restore("nothing yet", 0, 0)
	write(5)
	z.keep()
	restore("kept after a change", 5, 5)
	down = true
	write(9)
	z.keep()
	down = false
	restore("what the database never got stays, and gets there", 9, 9)
	database = doc(20)
	restore("another hub counted on", 20, 20)
	database = doc(3)
	restore("an old backup: our counter", 20, 20)
	os.Remove(path)
	restore("no file", 20, 20)
	os.WriteFile(path, []byte("{half"), 0o600)
	restore("a broken file", 20, 20)
	if bad, _ := os.ReadFile(path + ".bad"); string(bad) != "{half" {
		t.Errorf("the broken file is not set aside: %q", bad)
	}
}

// A message on the gateway can't write over a device of our own driver.
func TestMQTTLeavesOwnDevices(t *testing.T) {
	g := &gateway{things: map[string]*Thing{}, news: func(string) {}}
	g.dialects = allDialects(&g.zigbee)
	list := func(devices string) { g.hear("zigbee2mqtt/bridge/devices", []byte(devices)) }
	named := `[{"ieee_address":"0x1","friendly_name":"mine","type":"EndDevice","definition":{"model":"m","vendor":"v","exposes":[{"type":"binary","name":"contact","property":"contact","access":1}]}}]`
	// Zigbee2MQTT knew it before we took it over.
	list(named)
	s := &Station{gateway: g}
	var l driverLine
	json.Unmarshal([]byte(`{"e":"device","id":"0x1","maker":"our","model":"plug","online":true,"points":[{"id":"1/onoff","measures":"state","switch":true,"value":1}]}`), &l)
	s.zigbeeSays(&l)
	before, _ := json.Marshal(g.things["zigbee/0x1"])
	for topic, said := range map[string]string{
		"zigbee2mqtt/bridge/devices":    named,
		"zigbee2mqtt/bridge/state":      "offline",
		"zigbee2mqtt/mine/availability": "offline",
		"zigbee2mqtt/mine":              `{"contact":false,"state":"OFF"}`,
	} {
		g.hear(topic, []byte(said))
		if after, _ := json.Marshal(g.things["zigbee/0x1"]); string(after) != string(before) {
			t.Fatalf("%s wrote over it:\n%s\n%s", topic, before, after)
		}
	}
	list(named)
	list(`[]`) // gone from Zigbee2MQTT, not from our network
	if after, _ := json.Marshal(g.things["zigbee/0x1"]); string(after) != string(before) {
		t.Fatalf("the list wrote over it: %s", after)
	}
}
