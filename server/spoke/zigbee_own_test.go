package spoke

import (
	"fmt"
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
