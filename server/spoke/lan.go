// Package spoke is the small program that runs in another home. It calls the server (the hub) over TLS, and the server
// reaches the cameras of that home through that one connection. It knows nothing about cameras, so it rarely changes:
// it finds what answers on its own network and carries bytes. The server uses the same functions for the network it is on.
package spoke

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

// Networks are the private networks this machine is on, with its own address in each. Docker's own are too large to
// count. A variable for the tests.
var Networks = func() (list []netip.Prefix) {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Is4() && p.Addr().IsPrivate() && p.Bits() >= 22 {
			list = append(list, p)
		}
	}
	return list
}

// near says whether an address is another device on one of the networks. Nothing else is ever connected to.
func near(ip netip.Addr) bool {
	networks := Networks()
	return slices.ContainsFunc(networks, func(p netip.Prefix) bool { return p.Contains(ip) }) &&
		!slices.ContainsFunc(networks, func(p netip.Prefix) bool { return p.Addr() == ip })
}

// Question is a packet for every device on the network.
type Question struct {
	To      string `json:"to"` // the maker's address and port; 255.255.255.255 means the broadcast address of each network
	Payload []byte `json:"payload"`
	Join    bool   `json:"join"` // the answers go to everybody too
}

type Answer struct {
	From string `json:"from"`
	Data []byte `json:"data"`
}

// The ports on which cameras are asked who they are: ONVIF, Hikvision, Dahua and TP-Link.
var askPorts = []uint16{3702, 37020, 37810, 20002}

const (
	listen     = 3 * time.Second
	maxAnswers = 1024
)

// Ask sends the question on every network and collects the answers for 3 seconds.
func Ask(ctx context.Context, q Question) []Answer {
	to, err := netip.ParseAddrPort(q.To)
	broadcast := to.Addr() == netip.AddrFrom4([4]byte{255, 255, 255, 255})
	if err != nil || !slices.Contains(askPorts, to.Port()) || !broadcast && !to.Addr().Is4() || !broadcast && !to.Addr().IsMulticast() {
		return nil
	}
	deadline := time.Now().Add(listen)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var list []Answer
	hear := func(conn *net.UDPConn) {
		defer conn.Close()
		conn.SetDeadline(deadline)
		buf := make([]byte, 64<<10)
		for {
			n, from, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			mu.Lock()
			if len(list) < maxAnswers {
				list = append(list, Answer{From: from.Addr().Unmap().String(), Data: slices.Clone(buf[:n])})
			}
			mu.Unlock()
		}
	}
	interfaces, _ := net.Interfaces()
	for _, i := range interfaces {
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			own, err := netip.ParsePrefix(a.String())
			if err != nil || !own.Addr().Is4() || own.Addr().IsLoopback() {
				continue
			}
			target := to
			if broadcast {
				if own.Bits() < 22 || own.Bits() > 30 {
					continue
				}
				target = netip.AddrPortFrom(last(own), to.Port())
			}
			conn, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(own.Addr(), 0)))
			if err != nil {
				continue
			}
			if q.Join {
				if group, err := net.ListenMulticastUDP("udp4", &i, net.UDPAddrFromAddrPort(to)); err == nil {
					wg.Go(func() { hear(group) })
				}
			}
			wg.Go(func() { hear(conn) })
			wg.Go(func() {
				for range 2 { // Wi-Fi loses some
					conn.WriteToUDPAddrPort(q.Payload, target)
					select {
					case <-time.After(500 * time.Millisecond):
					case <-ctx.Done():
					}
				}
			})
		}
	}
	wg.Wait()
	return list
}

func last(p netip.Prefix) netip.Addr {
	ip := p.Masked().Addr().As4()
	n := binary.BigEndian.Uint32(ip[:]) | 1<<(32-p.Bits()) - 1
	binary.BigEndian.PutUint32(ip[:], n)
	return netip.AddrFrom4(ip)
}

// Open lists the addresses and ports that accept a connection.
func Open(ctx context.Context, ports []uint16) []string {
	var wg sync.WaitGroup
	var mu sync.Mutex
	list := []string{}
	slots := make(chan struct{}, 256)
	for _, own := range Networks() {
		for ip := own.Masked().Addr(); own.Contains(ip) && ctx.Err() == nil; ip = ip.Next() {
			if ip == own.Addr() {
				continue
			}
			for _, port := range ports {
				slots <- struct{}{}
				wg.Go(func() {
					defer func() { <-slots }()
					addr := netip.AddrPortFrom(ip, port).String()
					conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", addr)
					if err != nil {
						return
					}
					conn.Close()
					mu.Lock()
					list = append(list, addr)
					mu.Unlock()
				})
			}
		}
	}
	wg.Wait()
	slices.Sort(list)
	return list
}

// Wake sends one tiny packet to every address, so that this machine learns which device is where.
func Wake() (sent bool) {
	for _, own := range Networks() {
		for ip := own.Masked().Addr(); own.Contains(ip); ip = ip.Next() {
			if conn, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, 9))); err == nil {
				conn.Write([]byte{0})
				conn.Close()
				sent = true
			}
		}
	}
	return sent
}

// parseARP reads the table that Linux keeps in /proc/net/arp.
func parseARP(table string) map[string]string {
	macs := map[string]string{}
	for line := range strings.Lines(table) {
		if f := strings.Fields(line); len(f) >= 6 && f[2] != "0x0" && strings.Count(f[3], ":") == 5 && f[3] != "00:00:00:00:00:00" {
			macs[f[0]] = strings.ToLower(f[3])
		}
	}
	return macs
}

// parseWindowsARP reads what "arp -a" prints, in any language: an address, a card, and a word for the kind.
func parseWindowsARP(table string) map[string]string {
	macs := map[string]string{}
	for line := range strings.Lines(table) {
		f := strings.Fields(line)
		if len(f) < 2 || strings.Count(f[1], "-") != 5 || len(f[1]) != 17 || f[1] == "ff-ff-ff-ff-ff-ff" {
			continue
		}
		if ip, err := netip.ParseAddr(f[0]); err == nil && ip.IsPrivate() {
			macs[f[0]] = strings.ReplaceAll(strings.ToLower(f[1]), "-", ":")
		}
	}
	return macs
}
