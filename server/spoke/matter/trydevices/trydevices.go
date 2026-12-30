// Package trydevices starts Matter devices for the tests, made with matter.js, an implementation of the standard by others.
// They need Node and `npm ci` in this folder, which GitHub Actions does.
package trydevices

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type Devices struct {
	Codes map[string]string // by kind, see devices.mjs
	Said  chan string       // what happens to them
	in    io.Writer
}

// Tell changes something about a device.
func (d Devices) Tell(v any) { json.NewEncoder(d.in).Encode(v) }

// Wait waits until they said that.
func (d Devices) Wait(t *testing.T, what string) {
	t.Helper()
	for end := time.After(20 * time.Second); ; {
		select {
		case s := <-d.Said:
			if s == what {
				return
			}
		case <-end:
			t.Fatal("the devices never said:", what)
		}
	}
}

func Start(t *testing.T, kinds ...string) Devices {
	_, here, _, _ := runtime.Caller(0)
	dir := filepath.Dir(here)
	if _, err := os.Stat(filepath.Join(dir, "node_modules")); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("no Matter devices to try with")
		}
		t.Skip("no Matter devices to try with: run npm ci in " + dir)
	}
	args := append([]string{"devices.mjs"}, kinds...)
	if _, err := os.Stat("/proc/net/if_inet6"); err != nil {
		args = append([]string{"-r", "./v4.cjs"}, args...)
	}
	node := exec.Command("node", args...)
	node.Dir, node.Env, node.Stderr = dir, append(os.Environ(), "MATTER_STORAGE_PATH="+t.TempDir()), os.Stderr
	in, _ := node.StdinPipe()
	out, _ := node.StdoutPipe()
	if err := node.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		in.Close()
		node.Wait()
	})
	d := Devices{map[string]string{}, make(chan string, 1000), in}
	lines := bufio.NewScanner(out)
	for len(d.Codes) < len(kinds) && lines.Scan() {
		if f := strings.Fields(lines.Text()); len(f) == 3 && f[0] == "ready" {
			d.Codes[f[1]] = f[2]
		}
	}
	if len(d.Codes) < len(kinds) {
		t.Fatal("the devices did not start")
	}
	go func() {
		for lines.Scan() {
			if os.Getenv("LOG") != "" {
				os.Stderr.WriteString(lines.Text() + "\n")
			}
			select {
			case d.Said <- lines.Text():
			default:
			}
		}
	}()
	return d
}
