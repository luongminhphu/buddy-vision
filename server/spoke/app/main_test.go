package main

import "testing"

func TestFileName(t *testing.T) {
	const code = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	for name, want := range map[string]string{
		"BuddyVision-Spoke~cam.example.com_1443~" + code + ".exe": "https://cam.example.com:1443",
		"BuddyVision-Spoke~cam.example.com~" + code + " (1).exe":  "https://cam.example.com",
		"BuddyVision-Spoke~cam.example.com~" + code[:20] + ".exe": "",
		"BuddyVision-Spoke.exe":                                   "",
	} {
		if hub, got, ok := fromName(name); hub != want || ok != (want != "") || ok && got != code {
			t.Errorf("%s: %s %s", name, hub, got)
		}
	}
}
