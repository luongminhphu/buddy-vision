package spoke

import (
	"archive/tar"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const kernelLine = "8250.nr_uarts=1 root=PARTUUID=60c24cc1-0001/PARTNROFF=1 init=/gokrazy/init console=tty1"

func TestNewSystemGoesBesideTheOldOne(t *testing.T) {
	boot, device := t.TempDir(), filepath.Join(t.TempDir(), "p3")
	put := func(name, text string) {
		os.MkdirAll(filepath.Dir(filepath.Join(boot, name)), 0o700)
		if err := os.WriteFile(filepath.Join(boot, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		raw, _ := os.ReadFile(filepath.Join(boot, name))
		return string(raw)
	}
	system := func(files map[string]string) string {
		path := filepath.Join(t.TempDir(), "system.tar")
		f, _ := os.Create(path)
		w := tar.NewWriter(f)
		for name, text := range files {
			w.WriteHeader(&tar.Header{Name: name, Size: int64(len(text)), Mode: 0o600})
			w.Write([]byte(text))
		}
		w.Close()
		f.Close()
		return path
	}
	files := func() map[string]string {
		return map[string]string{"root.squashfs": "ROOT", "vmlinuz": "KERNEL", "bcm2711-rpi-4-b.dtb": "TREE", "config.txt": "kernel=vmlinuz\n", "cmdline.txt": "console=serial0 root=PARTUUID=x/PARTNROFF=1 init=/gokrazy/init\n"}
	}
	os.WriteFile(device, nil, 0o600)
	put("config.txt", "kernel=vmlinuz\n")
	put("vmlinuz", "FIRST")
	put("cmdline.txt", "first")
	put("start4.elf", "FIRMWARE")
	if err := layDown(t.Context(), system(files()), boot, device, kernelLine, 3, 200); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(device); string(raw) != "ROOT" || read("config.txt") != "kernel=vmlinuz\n" || read("vmlinuz") != "FIRST" || read("s200/vmlinuz") != "KERNEL" {
		t.Error("the old system was touched, or the new one is not there")
	}
	if got := read("s200/cmdline.txt"); got != "console=serial0 root=PARTUUID=60c24cc1-0001/PARTNROFF=2 init=/gokrazy/init\n" {
		t.Error(got)
	}
	if got := read("tryboot.txt"); got != "kernel=vmlinuz\nos_prefix=s200/\nkernel_watchdog_timeout=60\n" {
		t.Error(got)
	}

	// s200 has shown that it works. The next one takes the place of the first.
	put("config.txt", read("s200/config.txt"))
	if err := layDown(t.Context(), system(files()), boot, device, strings.Replace(kernelLine, "OFF=1", "OFF=2", 1), 2, 300); err != nil {
		t.Fatal(err)
	}
	if read("vmlinuz") != "" || read("s200/vmlinuz") != "KERNEL" || !strings.Contains(read("s300/cmdline.txt"), "PARTNROFF=1 ") || read("start4.elf") == "" {
		t.Error("wrong files removed or kept")
	}

	// One that is not whole must never be tried.
	for name, change := range map[string]func(map[string]string){
		"no kernel": func(f map[string]string) { delete(f, "vmlinuz") },
		"no root":   func(f map[string]string) { f["cmdline.txt"] = "console=tty1" },
		"a path":    func(f map[string]string) { f["../config.txt"] = "x" },
		"firmware":  func(f map[string]string) { f["start4.elf"] = "x" },
	} {
		f := files()
		change(f)
		if err := layDown(t.Context(), system(f), boot, device, kernelLine, 3, 400); err == nil || read("tryboot.txt") != "" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if disk, part := cutPart("mmcblk0p2"); disk != "mmcblk0p" || part != 2 {
		t.Error(disk, part)
	}
}
