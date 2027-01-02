package spoke

import (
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

// Restart runs the program at that place instead of this one.
func Restart(program string) error {
	cmd := exec.Command(program, "run")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	os.Exit(0)
	return nil
}

// Free is not known here, and nothing here asks.
func Free(string) (int64, bool) { return 0, false }

func diskUsed(string) *float64 { return nil }

func lower(int) {} // bv-look is not built for Windows
