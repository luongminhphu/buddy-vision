package spoke

import (
	"context"
	"os"
	"os/exec"
	"syscall"
)

// ARP is the network card of every device this machine has just talked to, by address.
func ARP() map[string]string {
	cmd := exec.Command("arp", "-a")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, _ := cmd.Output()
	return parseWindowsARP(string(out))
}

// command opens no window.
func command(ctx context.Context, program string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd
}

// Restart runs the program at that place instead of this one.
func Restart(program string) error {
	if err := command(context.Background(), program, "run").Start(); err != nil {
		return err
	}
	os.Exit(0)
	return nil
}

func diskUsed(string) *float64 { return nil }
