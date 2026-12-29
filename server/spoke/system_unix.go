//go:build !windows

package spoke

import (
	"context"
	"os"
	"os/exec"
	"syscall"
)

// ARP is the network card of every device this machine has just talked to, by address.
func ARP() map[string]string {
	raw, _ := os.ReadFile("/proc/net/arp")
	return parseARP(string(raw))
}

func command(ctx context.Context, program string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, program, args...)
}

// Restart runs the program at that place instead of this one.
func Restart(program string) error {
	return syscall.Exec(program, []string{program, "run"}, os.Environ())
}

func diskUsed(folder string) *float64 {
	var fs syscall.Statfs_t
	if syscall.Statfs(folder, &fs) != nil {
		return nil
	}
	return percent(float64(fs.Blocks-fs.Bfree), float64(fs.Blocks-fs.Bfree)+float64(fs.Bavail)) // as df counts it
}
