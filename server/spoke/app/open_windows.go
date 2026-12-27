package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// opened installs the program for the person who double-clicked it: a copy in their own folder that starts with their
// session. That needs no administrator, and nothing is left to choose.
func opened() {
	path, err := os.Executable()
	if err != nil {
		say(true, err.Error())
		return
	}
	hub, code, ok := fromName(filepath.Base(path))
	if !ok {
		say(true, "Hãy tải lại chương trình từ liên kết mà Buddy Vision đưa, và đừng đổi tên file.\n\nDownload it again from the link in Buddy Vision, and keep the file name.")
		return
	}
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "BuddyVision")
	home := filepath.Join(dir, "buddy-spoke.exe")
	err = os.MkdirAll(dir, 0o700)
	if err == nil {
		err = copyFile(path, filepath.Join(dir, "buddy-spoke.new.exe"))
	}
	if err == nil {
		err = join(context.Background(), hub, code, filepath.Join(dir, "spoke.json"))
	}
	if errors.Is(err, spoke.ErrCode) {
		say(true, "Liên kết này đã được dùng hoặc đã hết hạn. Hãy tạo liên kết mới trong Buddy Vision.\n\nThis link was used or has expired. Make a new one in Buddy Vision.")
		return
	}
	if err == nil {
		err = spoke.Replace(filepath.Join(dir, "buddy-spoke.new.exe"), home)
	}
	if err == nil {
		err = atSignIn(home)
	}
	if err != nil {
		say(true, "Chưa cài được. Kiểm tra máy có mạng rồi mở lại file này.\n\nNot installed. Check the network and open this file again.\n\n"+err.Error())
		return
	}
	say(false, "Đã xong. Camera ở đây sẽ hiện trong Buddy Vision. Hãy để máy này bật và đừng cho ngủ.\n\nDone. The cameras here will show in Buddy Vision. Leave this computer on and awake.")
	spoke.Restart(home)
}

func atSignIn(program string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue("BuddyVisionSpoke", `"`+program+`" run`)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

func say(wrong bool, text string) {
	kind := uint32(windows.MB_OK | windows.MB_ICONINFORMATION)
	if wrong {
		kind = windows.MB_OK | windows.MB_ICONWARNING
	}
	body, _ := windows.UTF16PtrFromString(text)
	title, _ := windows.UTF16PtrFromString("Buddy Vision")
	windows.MessageBox(0, body, title, kind)
}
