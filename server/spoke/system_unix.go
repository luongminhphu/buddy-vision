//go:build !windows

package spoke

import (
	"os"
	"syscall"
)

// ARP is the network card of every device this machine has just talked to, by address.
func ARP() map[string]string {
	raw, _ := os.ReadFile("/proc/net/arp")
	return parseARP(string(raw))
}

// lower puts another program behind everything else.
func lower(pid int) { syscall.Setpriority(syscall.PRIO_PROCESS, pid, 19) }

// Restart runs the program at that place instead of this one.
func Restart(program string) error {
	return syscall.Exec(program, []string{program, "run"}, os.Environ())
}

// Free is how many bytes a program without root's reserve can still write there.
func Free(folder string) (int64, bool) {
	var fs syscall.Statfs_t
	if syscall.Statfs(folder, &fs) != nil {
		return 0, false
	}
	return int64(fs.Bavail) * int64(fs.Bsize), true
}

func diskUsed(folder string) *float64 {
	var fs syscall.Statfs_t
	if syscall.Statfs(folder, &fs) != nil {
		return nil
	}
	return percent(float64(fs.Blocks-fs.Bfree), float64(fs.Blocks-fs.Bfree)+float64(fs.Bavail)) // as df counts it
}
