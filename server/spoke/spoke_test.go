package spoke

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

func TestTables(t *testing.T) {
	windows := "\r\nInterface: 192.168.1.10 --- 0x7\r\n  Internet Address      Physical Address      Type\r\n  192.168.1.20          aa-bb-cc-dd-ee-0f     dynamic\r\n  192.168.1.255         ff-ff-ff-ff-ff-ff     static\r\n  224.0.0.22            01-00-5e-00-00-16     static\r\n"
	if got := parseWindowsARP(windows); len(got) != 1 || got["192.168.1.20"] != "aa:bb:cc:dd:ee:0f" {
		t.Error(got)
	}
	linux := "IP address       HW type     Flags       HW address            Mask     Device\n192.168.1.20     0x1         0x2         AA:bb:cc:dd:ee:0f     *        eth0\n192.168.1.21     0x1         0x0         00:00:00:00:00:00     *        eth0\n"
	if got := parseARP(linux); len(got) != 1 || got["192.168.1.20"] != "aa:bb:cc:dd:ee:0f" {
		t.Error(got)
	}
	if got := last(netip.MustParsePrefix("192.168.0.7/23")).String(); got != "192.168.1.255" {
		t.Error(got)
	}
}

func TestReplaceAndConfig(t *testing.T) {
	dir := t.TempDir()
	path, next := filepath.Join(dir, "a"), filepath.Join(dir, "a.new")
	os.WriteFile(next, []byte("1"), 0o700)
	if err := Replace(next, path); err != nil { // nothing there yet
		t.Fatal(err)
	}
	os.WriteFile(next, []byte("2"), 0o700)
	if err := Replace(next, path); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "2" {
		t.Errorf("%s", got)
	}
	c := Config{Hub: "https://a", Token: "t"}
	file := filepath.Join(dir, "spoke.json")
	if err := c.Save(file); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(file); err != nil || got != c {
		t.Error(got, err)
	}
	if info, _ := os.Stat(file); info.Mode().Perm()&0o077 != 0 {
		t.Error("others can read the key")
	}
}
