package matter

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Devices are found with multicast DNS. A question goes out on every network, from a port of its own, to which most devices
// answer directly, and from the usual port as well, because a firewall may let in only what everybody hears.

const (
	typeA    = 1
	typePTR  = 12
	typeTXT  = 16
	typeAAAA = 28
	typeSRV  = 33
	mdnsPort = 5353

	pairable    = "_matterc._udp.local"
	operational = "_matter._tcp.local"
)

var (
	group4 = net.IPv4(224, 0, 0, 251)
	group6 = net.ParseIP("ff02::fb")
)

type record struct {
	name   string // in small letters
	kind   uint16
	target string            // of PTR and SRV
	port   uint16            // of SRV
	text   map[string]string // of TXT
	ip     netip.Addr        // of A and AAAA
}

// place is where a device answers, and how fast.
type place struct {
	addrs []netip.AddrPort
	pace  pace
	about map[string]string
}

// search asks until enough says that it is, or the time is over, and returns whatever was found.
func search(ctx context.Context, questions func(known []record) []record, enough func(known []record) bool) []record {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type ear struct {
		conn *net.UDPConn
		to   *net.UDPAddr
		via  string
	}
	var known []record
	var ears []ear
	add := func(conn *net.UDPConn, err error, to *net.UDPAddr, via string) {
		if err == nil {
			ears = append(ears, ear{conn, to, via})
		}
	}
	links, _ := net.Interfaces()
	for _, l := range links {
		if l.Flags&net.FlagUp == 0 || l.Flags&net.FlagMulticast == 0 || l.Flags&net.FlagLoopback != 0 {
			continue
		}
		to4, to6 := &net.UDPAddr{IP: group4, Port: mdnsPort}, &net.UDPAddr{IP: group6, Port: mdnsPort, Zone: l.Name}
		addrs, _ := l.Addrs()
		has4, has6 := false, false
		for _, a := range addrs {
			ip, _, _ := net.ParseCIDR(a.String())
			switch {
			case ip.To4() != nil && !has4: // an own address as the sender also chooses the network
				has4 = true
				conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
				add(conn, err, to4, l.Name)
			case ip.To4() == nil && ip.IsLinkLocalUnicast() && !has6:
				has6 = true
				conn, err := net.ListenUDP("udp6", &net.UDPAddr{IP: ip, Zone: l.Name})
				add(conn, err, to6, l.Name)
			}
		}
		if has4 {
			conn, err := net.ListenMulticastUDP("udp4", &l, to4)
			add(conn, err, to4, l.Name)
		}
		if has6 {
			conn, err := net.ListenMulticastUDP("udp6", &l, to6)
			add(conn, err, to6, l.Name)
		}
	}
	defer func() {
		for _, e := range ears {
			e.conn.Close()
		}
	}()

	var mu sync.Mutex
	heard := make(chan struct{}, 1)
	for _, e := range ears {
		go func() {
			defer Caught()
			b := make([]byte, 9000)
			for {
				n, _, err := e.conn.ReadFromUDPAddrPort(b)
				if err != nil {
					if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
						return
					}
					time.Sleep(10 * time.Millisecond)
					continue
				}
				got := answers(b[:n])
				mu.Lock()
				for _, r := range got {
					if r.ip.IsLinkLocalUnicast() && r.ip.Is6() {
						r.ip = r.ip.WithZone(e.via)
					}
					same := func(o record) bool {
						return o.name == r.name && o.kind == r.kind && o.target == r.target && o.port == r.port && o.ip == r.ip && len(o.text) == len(r.text)
					}
					if len(known) < 2000 && !slices.ContainsFunc(known, same) {
						known = append(known, r)
					}
				}
				mu.Unlock()
				if len(got) > 0 {
					select {
					case heard <- struct{}{}:
					default:
					}
				}
			}
		}()
	}
	look := func() []record {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(known)
	}
	last, wait := "", 500*time.Millisecond
	again := time.NewTimer(0)
	defer again.Stop()
	for {
		now := look()
		if enough(now) {
			return now
		}
		packet := ask(questions(now))
		select {
		case <-ctx.Done():
			return look()
		case <-again.C:
			again.Reset(wait)
			wait = min(2*wait, 8*time.Second)
		case <-heard:
			if string(packet) == last { // nothing new to ask
				continue
			}
		}
		last = string(packet)
		for _, e := range ears {
			e.conn.WriteToUDP(packet, e.to)
		}
	}
}

func ask(questions []record) []byte {
	b := make([]byte, 12)
	questions = questions[:min(len(questions), 30)]
	binary.BigEndian.PutUint16(b[4:], uint16(len(questions)))
	for _, q := range questions {
		for part := range strings.SplitSeq(q.name, ".") {
			b = append(append(b, byte(len(part))), part...)
		}
		b = binary.BigEndian.AppendUint16(append(b, 0), q.kind)
		b = binary.BigEndian.AppendUint16(b, 1)
	}
	return b
}

// answers reads a packet, and nothing of one that is damaged.
func answers(b []byte) (list []record) {
	if len(b) < 12 || b[2]&0x80 == 0 {
		return nil
	}
	count := func(i int) int { return int(binary.BigEndian.Uint16(b[i:])) }
	asked, told := count(4), count(6)+count(8)+count(10)
	at := 12
	for range asked {
		_, next, ok := dnsName(b, at)
		if !ok {
			return nil
		}
		at = next + 4
	}
	for range told {
		name, next, ok := dnsName(b, at)
		if !ok || len(b) < next+10 {
			return nil
		}
		r := record{name: name, kind: binary.BigEndian.Uint16(b[next:])}
		from, size := next+10, int(binary.BigEndian.Uint16(b[next+8:]))
		if at = from + size; len(b) < at {
			return nil
		}
		data := b[from:at]
		switch r.kind {
		case typePTR:
			r.target, _, ok = dnsName(b, from)
		case typeSRV:
			if ok = size > 6; ok {
				r.port = binary.BigEndian.Uint16(data[4:])
				r.target, _, ok = dnsName(b, from+6)
			}
		case typeA, typeAAAA:
			r.ip, ok = netip.AddrFromSlice(data)
		case typeTXT:
			r.text = map[string]string{}
			for len(data) > 0 && len(data) > int(data[0]) {
				k, v, _ := strings.Cut(string(data[1:1+data[0]]), "=")
				r.text[strings.ToUpper(k)] = v
				data = data[1+data[0]:]
			}
		default:
			continue
		}
		if ok {
			list = append(list, r)
		}
	}
	return list
}

func dnsName(b []byte, at int) (name string, next int, ok bool) {
	var parts []string
	for jumps := 0; at < len(b); {
		n := int(b[at])
		switch {
		case n == 0:
			if next == 0 {
				next = at + 1
			}
			return strings.ToLower(strings.Join(parts, ".")), next, true
		case n&0xc0 == 0xc0:
			if at+1 >= len(b) || jumps > 20 {
				return "", 0, false
			}
			if next == 0 {
				next = at + 2
			}
			at = n&0x3f<<8 | int(b[at+1])
			jumps++
		case n > 63 || at+1+n > len(b) || len(parts) > 60:
			return "", 0, false
		default:
			parts = append(parts, string(b[at+1:at+1+n]))
			at += 1 + n
		}
	}
	return "", 0, false
}

// placeOf puts together what is known of one device.
func placeOf(known []record, instance string) (p place, ok bool) {
	p.pace, p.about = pace{500 * time.Millisecond, 300 * time.Millisecond}, map[string]string{}
	for _, r := range known {
		if r.name != instance {
			continue
		}
		if r.kind == typeTXT {
			p.about = r.text
			usual := func(key string, d *time.Duration) {
				if ms, err := strconv.Atoi(r.text[key]); err == nil && ms > 0 {
					*d = min(time.Duration(ms)*time.Millisecond, 5*time.Second)
				}
			}
			usual("SII", &p.pace.idle)
			usual("SAI", &p.pace.active)
		}
		if r.kind == typeSRV {
			for _, a := range known {
				if a.name == r.target && a.ip.IsValid() && !a.ip.IsLoopback() && !a.ip.IsMulticast() && !a.ip.IsUnspecified() && len(p.addrs) < 8 {
					if to := netip.AddrPortFrom(a.ip.Unmap(), r.port); !slices.Contains(p.addrs, to) {
						p.addrs = append(p.addrs, to)
					}
				}
			}
		}
	}
	return p, len(p.addrs) > 0
}

// missing are the questions about a device that are still open.
func missing(known []record, instance string) (q []record) {
	has := func(name string, kinds ...uint16) bool {
		return slices.ContainsFunc(known, func(r record) bool { return r.name == name && slices.Contains(kinds, r.kind) })
	}
	for _, kind := range []uint16{typeSRV, typeTXT} {
		if !has(instance, kind) {
			q = append(q, record{name: instance, kind: kind})
		}
	}
	for _, r := range known {
		if r.name == instance && r.kind == typeSRV && !has(r.target, typeA, typeAAAA) {
			q = append(q, record{name: r.target, kind: typeAAAA}, record{name: r.target, kind: typeA})
		}
	}
	return q
}

// locate finds a device of the fabric.
func locate(ctx context.Context, h *identity, node uint64) (place, bool) {
	instance := strings.ToLower(name(h.short) + "-" + name(node) + "." + operational)
	known := search(ctx, func(known []record) []record { return missing(known, instance) }, func(known []record) bool {
		_, ok := placeOf(known, instance)
		return ok
	})
	return placeOf(known, instance)
}

// waiting finds the devices that wait to be added and could be the one with this code.
func waiting(ctx context.Context, c code) (list []place) {
	gather := func(known []record) (list []place, open []record) {
		for _, r := range known {
			if r.kind != typePTR || r.name != pairable {
				continue
			}
			p, ok := placeOf(known, r.target)
			d, err := strconv.ParseUint(p.about["D"], 10, 12)
			switch {
			case !ok || p.about["D"] == "":
				open = append(open, missing(known, r.target)...)
			case err == nil && p.about["CM"] != "0" && c.finds(uint16(d)):
				list = append(list, p)
			}
		}
		return list, open
	}
	known := search(ctx, func(known []record) []record {
		_, open := gather(known)
		return append([]record{{name: pairable, kind: typePTR}}, open...)
	}, func(known []record) bool {
		list, _ := gather(known)
		return len(list) > 0
	})
	list, _ = gather(known)
	return list
}
