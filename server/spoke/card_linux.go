package spoke

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// The memory card of a Raspberry Pi has room for two systems. A new one goes beside the one that runs, and the Pi starts
// it once, on trial ("tryboot"): any crash, hang or power cut leads back to the old one by itself. Only when the new one
// has reached the hub does it become the one that always starts.
//
//	partition 1  what the Pi's own firmware reads: config.txt, and for each system a folder with its kernel
//	partition 2  a system
//	partition 3  the other one
//	partition 4  /perm: this program and what it keeps, which no new system touches

const (
	cardHome    = "/perm/spoke"
	systemFile  = "/buddy-system" // in the system: when it was made
	trialLasts  = 10 * time.Minute
	bootKept    = 4 << 20 // left free on the first partition
	maxOnPart   = 500 << 20
	tryboot     = "0 tryboot"
	watchdogMax = 60 // seconds that the kernel has until our side of the system must be there
)

var cardMu sync.Mutex

func systemBuilt() int64 {
	raw, _ := os.ReadFile(systemFile)
	at, _ := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	return at
}

// trial is kept beside the program while a new system has to show that it works.
type trial struct {
	Trying int64 `json:"trying,omitempty"`
	Failed int64 `json:"failed,omitempty"` // the last one that led back to the old
}

func trialPath() string { return filepath.Join(cardHome, "system.json") }

func readTrial() (t trial) {
	raw, _ := os.ReadFile(trialPath())
	json.Unmarshal(raw, &t)
	return t
}

func (t trial) save() error {
	raw, _ := json.Marshal(t)
	path := trialPath()
	if err := writeSynced(path+".new", strings.NewReader(string(raw))); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// systemState is what the hub wants to know.
func systemState() (built, failed int64) {
	built = systemBuilt()
	if built == 0 {
		return 0, 0
	}
	t := readTrial()
	if t.Trying != 0 && t.Trying != built { // this is the old one again
		t = trial{Failed: t.Trying}
		if err := t.save(); err != nil {
			slog.Error("system", "err", err)
		}
	}
	return built, t.Failed
}

// OnTrial starts the old system again when this one doesn't reach the hub in time. Call it as early as possible: what may
// be wrong with a new system is its network or its clock.
func OnTrial() {
	if built := systemBuilt(); built == 0 || readTrial().Trying != built {
		return
	}
	go func() {
		defer Caught()
		for {
			var now syscall.Sysinfo_t
			if syscall.Sysinfo(&now) == nil && time.Duration(now.Uptime)*time.Second > trialLasts {
				cardMu.Lock() // not while keepSystem writes
				if readTrial().Trying != systemBuilt() {
					cardMu.Unlock()
					return
				}
				slog.Error("this system does not reach the hub. Back to the old one")
				restart("")
			}
			time.Sleep(10 * time.Second)
		}
	}()
}

// keepSystem makes the system on trial the one that always starts. The hub has just spoken to us.
func keepSystem() error {
	built := systemBuilt()
	if built == 0 || readTrial().Trying != built {
		return nil
	}
	cardMu.Lock()
	defer cardMu.Unlock()
	if readTrial().Trying != built {
		return nil
	}
	err := onBoot(func(boot string) error {
		f, err := os.Open(filepath.Join(boot, folderOf(built), "config.txt"))
		if err != nil {
			return err
		}
		defer f.Close()
		next := filepath.Join(boot, "config.new")
		if err := writeSynced(next, f); err != nil {
			return err
		}
		return os.Rename(next, filepath.Join(boot, "config.txt"))
	})
	if err != nil {
		return err
	}
	slog.Info("this system works and stays", "built", built)
	return trial{}.save()
}

func folderOf(built int64) string { return fmt.Sprintf("s%d", built) }

func onBoot(do func(folder string) error) error {
	disk, _, err := rootPart()
	if err != nil {
		return err
	}
	folder := filepath.Join(cardHome, "boot")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	if err := syscall.Mount(disk+"1", folder, "vfat", syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, ""); err != nil {
		return fmt.Errorf("the first part of the card: %w", err)
	}
	err = do(folder)
	syscall.Sync()
	return errors.Join(err, syscall.Unmount(folder, 0))
}

// rootPart says where the running system is: "/dev/mmcblk0p" and 2 or 3.
func rootPart() (disk string, part int, err error) {
	var at syscall.Stat_t
	if err := syscall.Stat("/", &at); err != nil {
		return "", 0, err
	}
	dev := uint64(at.Dev)
	link, err := os.Readlink(fmt.Sprintf("/sys/dev/block/%d:%d", dev>>8&0xfff, dev&0xff|dev>>12&0xfff00))
	if err != nil {
		return "", 0, err
	}
	disk, number := cutPart(filepath.Base(link))
	if number != 2 && number != 3 {
		return "", 0, fmt.Errorf("not a card with two systems: %s", link)
	}
	return "/dev/" + disk, number, nil
}

func cutPart(name string) (string, int) {
	if name == "" {
		return "", 0
	}
	number, _ := strconv.Atoi(name[len(name)-1:])
	return name[:len(name)-1], number
}

// otherRoot changes the partition in the kernel's command line. Both systems of a card have the same disk in it.
func otherRoot(running, next string, part int) (string, error) {
	var root string
	for word := range strings.FieldsSeq(running) {
		if strings.HasPrefix(word, "root=") {
			root = word
		}
	}
	id, _, ok := strings.Cut(root, "/PARTNROFF=")
	if !ok {
		return "", errors.New("the kernel was started in an unusual way: " + root)
	}
	words := strings.Fields(next)
	found := false
	for i, word := range words {
		if strings.HasPrefix(word, "root=") {
			words[i], found = fmt.Sprintf("%s/PARTNROFF=%d", id, part-1), true
		}
	}
	if !found {
		return "", errors.New("the new system does not say where it starts from")
	}
	return strings.Join(words, " ") + "\n", nil
}

var (
	bootFile     = regexp.MustCompile(`^(?:vmlinuz|config\.txt|cmdline\.txt|[a-z0-9-]+\.dtb)$`)
	systemFolder = regexp.MustCompile(`^s[0-9]+$`)
)

// system puts a new system beside the running one. It returns once the next start is going to try it.
func (l *link) system(ctx context.Context, call Call) (err error) {
	r, err := call.Release.Read()
	if err != nil {
		return err
	}
	own := systemBuilt()
	if own == 0 {
		return errors.New("this machine's system is not ours to change")
	}
	if r.System.Built <= own {
		return errors.New("this system is not newer")
	}
	if !cardMu.TryLock() {
		return errors.New("a system is being put in place already")
	}
	defer cardMu.Unlock()
	if readTrial().Trying == own {
		return errors.New("the running system has yet to show that it works")
	}
	disk, part, err := rootPart()
	if err != nil {
		return err
	}
	file := filepath.Join(cardHome, "system.tar")
	defer os.Remove(file)
	if err := l.fetch(ctx, "raspberry-pi.system", file, r.System.Sum, call.Ticket); err != nil {
		return err
	}
	running, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		return err
	}
	err = onBoot(func(boot string) error {
		return layDown(ctx, file, boot, fmt.Sprint(disk, 5-part), string(running), 5-part, r.System.Built)
	})
	if err != nil {
		return err
	}
	return trial{Trying: r.System.Built}.save()
}

// layDown writes the parts of the new system to where they belong. Nothing that the running system needs is touched, and
// the file that makes the Pi try the new one comes last.
func layDown(ctx context.Context, file, boot, device, running string, part int, built int64) error {
	config, err := os.ReadFile(filepath.Join(boot, "config.txt"))
	if err != nil {
		return err
	}
	if err := clearBoot(boot, string(config)); err != nil {
		return err
	}
	folder := folderOf(built)
	if err := os.Mkdir(filepath.Join(boot, folder), 0o700); err != nil {
		return err
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	have := map[string]bool{}
	for in := tar.NewReader(f); ; {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, err := in.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		have[h.Name] = true
		path := filepath.Join(boot, folder, h.Name)
		switch {
		case h.Name == "root.squashfs":
			if h.Size > maxOnPart {
				return errors.New("the new system is too large for this card")
			}
			err = writeDevice(device, in)
		case !bootFile.MatchString(h.Name):
			return fmt.Errorf("unexpected in a system: %q", h.Name)
		case h.Name == "cmdline.txt" || h.Name == "config.txt":
			var raw []byte
			if raw, err = io.ReadAll(io.LimitReader(in, 64<<10)); err != nil {
				return err
			}
			text := strings.TrimSpace(string(raw)) + "\nos_prefix=" + folder + "/\n"
			if h.Name == "cmdline.txt" {
				if text, err = otherRoot(running, string(raw), part); err != nil {
					return err
				}
			}
			err = writeSynced(path, strings.NewReader(text))
		default:
			var fs syscall.Statfs_t
			if err := syscall.Statfs(boot, &fs); err != nil {
				return err
			}
			if h.Size+bootKept > int64(fs.Bavail)*int64(fs.Bsize) {
				return errors.New("no room for the new system on this card")
			}
			err = writeSynced(path, in)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", h.Name, err)
		}
	}
	for _, name := range []string{"root.squashfs", "vmlinuz", "cmdline.txt", "config.txt"} {
		if !have[name] {
			return errors.New("the new system lacks " + name)
		}
	}
	next, err := os.ReadFile(filepath.Join(boot, folder, "config.txt"))
	if err != nil {
		return err
	}
	return writeSynced(filepath.Join(boot, "tryboot.txt"), strings.NewReader(fmt.Sprintf("%skernel_watchdog_timeout=%d\n", next, watchdogMax)))
}

// clearBoot makes room: it removes every system but the one that runs. The first one came without a folder.
func clearBoot(boot, config string) error {
	keep := ""
	for line := range strings.Lines(config) {
		if folder, ok := strings.CutPrefix(strings.TrimSpace(line), "os_prefix="); ok {
			keep = strings.TrimSuffix(folder, "/")
		}
	}
	entries, err := os.ReadDir(boot)
	if err != nil {
		return err
	}
	os.Remove(filepath.Join(boot, "tryboot.txt"))
	for _, e := range entries {
		name := e.Name()
		old := e.IsDir() && systemFolder.MatchString(name) && name != keep
		first := keep != "" && !e.IsDir() && (name == "vmlinuz" || name == "cmdline.txt" || strings.HasSuffix(name, ".dtb"))
		if old || first {
			if err := os.RemoveAll(filepath.Join(boot, name)); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeSynced(path string, from io.Reader) error {
	return writeTo(path, os.O_CREATE|os.O_TRUNC, from)
}

func writeDevice(path string, from io.Reader) error { return writeTo(path, 0, from) }

func writeTo(path string, flags int, from io.Reader) error {
	f, err := os.OpenFile(path, os.O_WRONLY|flags, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, from)
	return errors.Join(err, f.Sync(), f.Close())
}

// restart starts the Pi again. The Pi's firmware takes note of "0 tryboot".
func restart(how string) {
	syscall.Sync()
	time.Sleep(time.Second) // for the answer to the hub and the last lines of the log
	command, err := syscall.BytePtrFromString(how)
	if err != nil {
		return
	}
	_, _, no := syscall.Syscall6(syscall.SYS_REBOOT, syscall.LINUX_REBOOT_MAGIC1, syscall.LINUX_REBOOT_MAGIC2, syscall.LINUX_REBOOT_CMD_RESTART2, uintptr(unsafe.Pointer(command)), 0, 0)
	slog.Error("could not restart", "err", no)
}

func trySystem() { restart(tryboot) }
