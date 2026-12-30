package spoke

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Health is how a machine is doing. What it can't tell is null, as most is on Windows.
type Health struct {
	CPU         *float64 `json:"cpu"`         // percent, since the last time somebody asked
	Memory      *float64 `json:"memory"`      // percent in use
	Disk        *float64 `json:"disk"`        // percent in use, where the program keeps its things
	Temperature *float64 `json:"temperature"` // °C of the processor
	Uptime      int64    `json:"uptime"`      // seconds since the machine started, 0 while unknown
	At          int64    `json:"at"`          // by its own clock
}

var cpu struct {
	sync.Mutex
	busy, all float64
}

// HealthOf measures this machine. The folder is on the disk to look at.
func HealthOf(folder string) Health {
	h := Health{Disk: diskUsed(folder), At: time.Now().Unix()}
	if raw, err := os.ReadFile("/proc/stat"); err == nil {
		if busy, all, ok := parseCPU(string(raw)); ok {
			cpu.Lock()
			if all > cpu.all {
				h.CPU = percent(busy-cpu.busy, all-cpu.all)
			}
			cpu.busy, cpu.all = busy, all
			cpu.Unlock()
		}
	}
	if raw, err := os.ReadFile("/proc/meminfo"); err == nil {
		h.Memory = parseMemory(string(raw))
	}
	if raw, err := os.ReadFile("/proc/uptime"); err == nil {
		first, _, _ := strings.Cut(string(raw), " ")
		up, _ := strconv.ParseFloat(first, 64)
		h.Uptime = int64(up)
	}
	zones, _ := filepath.Glob("/sys/class/thermal/thermal_zone*/temp")
	if len(zones) == 0 {
		zones = []string{"/sys/class/thermal/thermal_zone0/temp"} // Buddy OS has the file, but no folder to look through
	}
	for _, zone := range zones {
		raw, _ := os.ReadFile(zone)
		if n, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64); err == nil && n > 1000 && n < 130000 && (h.Temperature == nil || n/1000 > *h.Temperature) {
			n /= 1000
			h.Temperature = &n
		}
	}
	return h
}

func percent(part, all float64) *float64 {
	if all <= 0 {
		return nil
	}
	x := min(100, max(0, part/all*100))
	return &x
}

// parseCPU reads the first line of /proc/stat: user nice system idle iowait irq softirq steal, and guests, who are in user.
func parseCPU(stat string) (busy, all float64, ok bool) {
	line, _, _ := strings.Cut(stat, "\n")
	f := strings.Fields(line)
	if len(f) < 9 || f[0] != "cpu" {
		return 0, 0, false
	}
	for i, x := range f[1:9] {
		n, _ := strconv.ParseFloat(x, 64)
		if all += n; i != 3 && i != 4 {
			busy += n
		}
	}
	return busy, all, true
}

func parseMemory(info string) *float64 {
	value := map[string]float64{}
	for line := range strings.Lines(info) {
		if f := strings.Fields(line); len(f) >= 2 {
			value[f[0]], _ = strconv.ParseFloat(f[1], 64)
		}
	}
	if value["MemAvailable:"] == 0 {
		return nil
	}
	return percent(value["MemTotal:"]-value["MemAvailable:"], value["MemTotal:"])
}
