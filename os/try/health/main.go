// Asks how the machine is doing, with the very lines of server/spoke that a Spoke does it with (try.sh puts them beside
// this file), while it keeps some processors busy and takes memory. It runs on Linux too.
//
//	health <degrees, or none> <MB of memory in this machine> <processors in it>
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

// numbers looks at what the Spoke does not: that no number ever goes back, and that all of them say the same.
func numbers(processors int) {
	var before [][]float64
	for look := range 1500 {
		raw, _ := os.ReadFile("/proc/stat")
		var now [][]float64
		for line := range strings.Lines(string(raw)) {
			f := strings.Fields(line)
			if !strings.HasPrefix(f[0], "cpu") {
				break
			}
			var n []float64
			for _, x := range f[1:] {
				x, _ := strconv.ParseFloat(x, 64)
				n = append(n, x)
			}
			now = append(now, n)
		}
		if len(now) != processors+1 || len(now[0]) != 10 {
			check(false, "%d processors in %q", len(now)-1, raw)
			return
		}
		for i := range before {
			for j := range before[i] {
				check(now[i][j] >= before[i][j], "number %d of line %d goes back from %.0f to %.0f", j, i, before[i][j], now[i][j])
			}
		}
		before = now
		if look%50 == 0 {
			time.Sleep(3 * time.Millisecond)
		}
	}
	for j, whole := range before[0] {
		sum := 0.0
		for _, one := range before[1:] {
			sum += one[j]
		}
		check(whole >= sum && whole <= sum+float64(processors), "number %d is %.0f, and %.0f for all processors", j, whole, sum)
	}
	raw, _ := os.ReadFile("/proc/uptime")
	f := strings.Fields(string(raw))
	up, _ := strconv.ParseFloat(f[0], 64)
	rested, _ := strconv.ParseFloat(f[1], 64)
	check(rested*100 > before[0][3]-1 && rested*100 < before[0][3]+50, "%.2f s without work, and %.0f hundredths", rested, before[0][3])
	check(up*100*float64(processors) < before[0][0]+before[0][3]+50, "%.2f s, but %.0f and %.0f hundredths", up, before[0][0], before[0][3])
}

func main() {
	degrees, mb, processors := os.Args[1], os.Args[2], 4.0
	if len(os.Args) > 3 {
		processors, _ = strconv.ParseFloat(os.Args[3], 64)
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
		// The emulator's processors may have to wait for the real ones, which looks like work: then it is asked again.
		var h Health
		for look := 0; look < 10 && !near(h.CPU, 100*float64(busy)/processors, 6); look++ {
			HealthOf("/")
			time.Sleep(700 * time.Millisecond)
			h = HealthOf("/")
			fmt.Printf("%d busy: %s%% of the processors\n", busy, say(h.CPU))
		}
		check(near(h.CPU, 100*float64(busy)/processors, 6), "%d busy, but it says %s%%", busy, say(h.CPU))
	}
	stop.Store(true)
	numbers(int(processors))

	// The time runs as fast as the clock, and the rest of each processor with it.
	since, up := time.Now(), number("/proc/uptime", "")
	time.Sleep(1500 * time.Millisecond)
	ran, passed := number("/proc/uptime", "")-up, time.Since(since).Seconds()
	check(ran > passed-0.1 && ran < passed+0.1, "the time went on by %.2f s in %.2f s", ran, passed)
	h := HealthOf("/")
	check(h.Uptime == int64(up+ran) || h.Uptime == int64(up+ran)+1, "it runs for %d s, or %.2f", h.Uptime, up+ran)

	// Memory: 200 MB more.
	before, whole := number("/proc/meminfo", "MemAvailable:"), number("/proc/meminfo", "MemTotal:")
	check(mb == fmt.Sprintf("%.0f", whole/1024), "%.0f kB of memory, not %s MB", whole, mb)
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
