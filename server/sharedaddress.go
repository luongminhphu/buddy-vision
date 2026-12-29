package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

// The address that people and spokes use belongs to whichever hub leads. This small program, "buddy-vision address", puts
// it on the machine's network card and takes it away again. It is the only part that may change the network, so it runs
// apart from the server, reads one file, and accepts nothing in it but a private address of its own network.

type addressWish struct {
	Address string `json:"address"`
	Mode    string `json:"mode"` // hold: this machine leads | spare: only while nobody else has it | "": let go
	At      int64  `json:"at"`
}

const (
	wishLasts   = 20 * time.Second
	forceAfter  = time.Minute // the leader takes it even if another machine still answers there
	announceFor = 30 * time.Second
)

// sharable says whether that address can be shared by machines of the network that mine is in.
func sharable(address, mine string) bool {
	at, err := netip.ParseAddr(address)
	own, wrong := netip.ParseAddr(mine)
	if err != nil || wrong != nil || !at.Is4() || !at.IsPrivate() || at == own {
		return false
	}
	return cardOf(at) != ""
}

// cardOf is the network card whose network has that address.
func cardOf(at netip.Addr) string {
	cards, _ := net.Interfaces()
	for _, card := range cards {
		if card.Flags&net.FlagUp == 0 || card.Flags&net.FlagLoopback != 0 {
			continue
		}
		list, _ := card.Addrs()
		for _, a := range list {
			p, err := netip.ParsePrefix(a.String())
			if err != nil || !p.Addr().Is4() || p.Bits() == 32 {
				continue
			}
			first := p.Masked().Addr()
			if p.Contains(at) && at != first && p.Addr() != at && p.Contains(at.Next()) {
				return card.Name
			}
		}
	}
	return ""
}

func keepAddress() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	run := func(name string, args ...string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return exec.CommandContext(ctx, name, args...).Run()
	}
	bind := os.Getenv("BV_BIND")
	if at, err := netip.ParseAddr(bind); err != nil || at.IsUnspecified() {
		bind = "" // Caddy listens on every address already
	}
	forward := func(how, address string) error {
		if bind == "" {
			return nil
		}
		return run("iptables", "-w", "-t", "nat", how, "PREROUTING", "-d", address+"/32", "-p", "tcp", "--dport", "443", "-j", "DNAT", "--to-destination", bind+":443")
	}
	var held, card string
	var announced, wanted time.Time
	drop := func() {
		if held != "" {
			slog.Info("shared address let go", "address", held)
			run("ip", "addr", "del", held+"/32", "dev", card)
			for forward("-D", held) == nil && bind != "" {
			}
			held = ""
		}
	}
	defer drop()
	for ; ctx.Err() == nil; sleep(ctx, 2*time.Second) {
		var wish addressWish
		raw, err := os.ReadFile(filepath.Join(hubDir, leaderAddress))
		if err != nil || json.Unmarshal(raw, &wish) != nil || time.Since(time.Unix(wish.At, 0)).Abs() > wishLasts {
			wish = addressWish{}
		}
		at, err := netip.ParseAddr(wish.Address)
		if err != nil || !at.Is4() || !at.IsPrivate() || wish.Mode == "" {
			drop()
			wanted = time.Time{}
			continue
		}
		if held == at.String() {
			if time.Since(announced) > announceFor {
				announced = time.Now()
				run("arping", "-U", "-c", "2", "-I", card, held) // others must not keep the old machine in mind
			}
			continue
		}
		drop()
		if wanted.IsZero() {
			wanted = time.Now()
		}
		name := cardOf(at)
		if name == "" {
			continue
		}
		free := run("arping", "-D", "-q", "-c", "2", "-w", "3", "-I", name, at.String()) == nil
		if !free && (wish.Mode != "hold" || time.Since(wanted) < forceAfter) {
			continue
		}
		run("ip", "addr", "del", at.String()+"/32", "dev", name) // left by one that was killed
		if err := run("ip", "addr", "add", at.String()+"/32", "dev", name); err != nil {
			slog.Error("shared address not taken", "err", err)
			continue
		}
		held, card, announced = at.String(), name, time.Time{}
		if forward("-C", held) != nil {
			if err := forward("-A", held); err != nil {
				slog.Error("shared address leads nowhere", "err", err)
			}
		}
		slog.Info("shared address taken", "address", held, "card", card)
	}
	return nil
}
