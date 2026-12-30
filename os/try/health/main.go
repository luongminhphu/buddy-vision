// Asks how the machine is doing, with the very lines of server/spoke that a Spoke does it with (try.sh puts them beside
// this file), while it keeps some processors busy and takes memory. It runs on Linux too.
//
//	health <degrees, or none> <processors that this machine gives it>
package main

import (
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

var bad int

func check(ok bool, what string, more ...any) {
	if !ok {
		bad++
		fmt.Printf("WRONG: "+what+"\n", more...)
	}
}

func near(x *float64, want, off float64) bool { return x != nil && *x > want-off && *x < want+off }

func say(x *float64) string {
	if x == nil {
		return "unknown"
	}
	return fmt.Sprintf("%.1f", *x)
}

func number(file, name string) float64 {
	raw, err := os.ReadFile(file)
	check(err == nil, "%s: %v", file, err)
	_, after, _ := strings.Cut(string(raw), name)
	x, _ := strconv.ParseFloat(strings.Fields(after + " 0")[0], 64)
	return x
}

func main() {
	degrees, processors := os.Args[1], 4.0
	if len(os.Args) > 2 {
		processors, _ = strconv.ParseFloat(os.Args[2], 64)
	}
	for _, name := range []string{"/proc/stat", "/proc/meminfo", "/proc/uptime"} {
		raw, _ := os.ReadFile(name)
		fmt.Printf("%s:\n%s", name, strings.Join(strings.SplitAfterN(string(raw), "\n", 6)[:min(5, strings.Count(string(raw), "\n"))], ""))
		_, err := os.Stat(name)
		check(err == nil, "stat %s: %v", name, err)
	}

	// Busy, one more each time.
	HealthOf("/")
	var stop atomic.Bool
	for busy := range int(processors) + 1 {
		if busy > 0 {
			go func() {
				for !stop.Load() {
				}
			}()
		}
		HealthOf("/")
		time.Sleep(700 * time.Millisecond)
		h := HealthOf("/")
		fmt.Printf("%d busy: %s%% of the processors\n", busy, say(h.CPU))
		check(near(h.CPU, 100*float64(busy)/processors, 12), "%d busy, but it says %s%%", busy, say(h.CPU))
	}
	stop.Store(true)

	// The time runs as fast as the clock, and the rest of each processor with it.
	since, up := time.Now(), number("/proc/uptime", "")
	time.Sleep(1500 * time.Millisecond)
	ran, passed := number("/proc/uptime", "")-up, time.Since(since).Seconds()
	check(ran > passed-0.05 && ran < passed+0.05, "the time went on by %.2f s in %.2f s", ran, passed)
	h := HealthOf("/")
	check(h.Uptime == int64(up+ran) || h.Uptime == int64(up+ran)+1, "it runs for %d s, or %.2f", h.Uptime, up+ran)

	// Memory: 200 MB more.
	before, whole := number("/proc/meminfo", "MemAvailable:"), number("/proc/meminfo", "MemTotal:")
	const size = 200 << 20
	taken, err := syscall.Mmap(-1, 0, size, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
	check(err == nil, "no memory: %v", err)
	for i := 0; i < size; i += 4096 {
		taken[i] = 1 // only now is it taken
	}
	after := number("/proc/meminfo", "MemAvailable:")
	check(before-after > 190<<10 && before-after < 215<<10, "took 200 MB, and %.0f kB went", before-after)
	h = HealthOf("/")
	check(near(h.Memory, 100*(whole-after)/whole, 1), "%s%% of the memory is in use, not %.1f%%", say(h.Memory), 100*(whole-after)/whole)
	syscall.Munmap(taken)
	fmt.Printf("%s%% of %.0f MB in use, %s%% of the disk, %s degrees, for %d s\n", say(h.Memory), whole/1024, say(h.Disk), say(h.Temperature), h.Uptime)

	const heat = "/sys/class/thermal/thermal_zone0/temp"
	raw, err := os.ReadFile(heat)
	switch degrees {
	case "none": // no such thing in this machine
		check(h.Temperature == nil && os.IsNotExist(err), "%s degrees, %v", say(h.Temperature), err)
	case "broken": // it is there, and does not know
		_, there := os.Stat(heat)
		check(h.Temperature == nil && there == nil && err.(*fs.PathError).Err == syscall.EIO, "%s degrees, %v, %v", say(h.Temperature), err, there)
	default:
		check(say(h.Temperature) == degrees, "%s degrees, %q", say(h.Temperature), raw)
	}
	check(os.WriteFile("/proc/uptime", []byte("1"), 0o600) != nil, "somebody may write how long it runs")

	// What it costs: a Spoke asks once a minute.
	since = time.Now()
	for range 1000 {
		HealthOf("/")
	}
	fmt.Printf("a look takes %d us\n", time.Since(since).Microseconds()/1000)
	if bad == 0 {
		fmt.Println("health: all fine")
	}
}
