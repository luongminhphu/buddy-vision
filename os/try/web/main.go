// Uses the network the way Buddy Vision's server and spoke do, through Go's own library: names, HTTPS, many connections
// at once, limits of time, calls to the whole house, and what the machine's interfaces are.
package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"sync"
	"syscall"
	"time"
)

func must(err error) {
	if err != nil {
		fmt.Println("FAILED:", err)
		os.Exit(1)
	}
}

func check(ok bool, what string, more ...any) {
	if !ok {
		must(fmt.Errorf(what, more...))
	}
}

func main() {
	start := time.Now()
	interfaces()
	names()
	secure()
	limits()
	house()
	fmt.Printf("web: all fine after %d ms\n", time.Since(start).Milliseconds())
}

func interfaces() {
	for range 200 { // until the router has given an address
		all, err := net.Interfaces()
		must(err)
		for _, i := range all {
			addresses, err := i.Addrs()
			must(err)
			if i.Name == "eth0" && len(addresses) == 1 && addresses[0].String() == "10.9.0.2/24" {
				check(i.Flags&(net.FlagUp|net.FlagRunning|net.FlagMulticast|net.FlagBroadcast) == net.FlagUp|net.FlagRunning|net.FlagMulticast|net.FlagBroadcast && len(i.HardwareAddr) == 6 && i.MTU == 1500, "eth0 is %+v", i)
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	check(false, "no address")
}

func names() {
	c, err := net.DialTimeout("tcp", "house.test:7", 20*time.Second)
	must(err)
	defer c.Close()
	check(c.RemoteAddr().String() == "10.9.0.1:7", "house.test is %v", c.RemoteAddr())
	big := bytes.Repeat([]byte("0123456789abcdef"), 1<<15)
	go c.Write(big)
	back := make([]byte, len(big))
	_, err = io.ReadFull(c, back)
	must(err)
	check(bytes.Equal(big, back), "other bytes came back")
	_, err = net.LookupHost("nobody.test")
	var no *net.DNSError
	check(errors.As(err, &no) && no.IsNotFound, "nobody.test: %v", err)
}

// secure serves pages over TLS to 100 who ask at once, again and again.
func secure() {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	about := x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{{127, 0, 0, 1}, {10, 9, 0, 2}}}
	signed, err := x509.CreateCertificate(rand.Reader, &about, &about, &key.PublicKey, key)
	must(err)
	l, err := net.Listen("tcp", ":443") // both kinds of address, if there were both
	must(err)
	page := bytes.Repeat([]byte("page"), 5000)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err == nil && r.URL.Path == "/echo" {
			w.Write(b)
			return
		}
		http.ServeContent(w, r, "page", time.Time{}, bytes.NewReader(page))
	}), TLSConfig: &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{signed}, PrivateKey: key}}, MinVersion: tls.VersionTLS13}}
	go server.ServeTLS(l, "", "")
	mine, err := x509.ParseCertificate(signed)
	must(err)
	pool := x509.NewCertPool()
	pool.AddCert(mine)
	for _, h2 := range []bool{false, true} {
		client := &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}, ForceAttemptHTTP2: h2, MaxIdleConnsPerHost: 100, MaxConnsPerHost: 80}}
		var all sync.WaitGroup
		for i := range 100 {
			all.Go(func() {
				for k := range 3 {
					where := []string{"127.0.0.1", "10.9.0.2"}[(i+k)%2]
					r, err := client.Get("https://" + where + "/page")
					must(err)
					b, err := io.ReadAll(r.Body)
					must(err)
					r.Body.Close()
					check(bytes.Equal(b, page), "another page of %d", len(b))
					sent := bytes.Repeat([]byte{byte(i)}, 100*i)
					r, err = client.Post("https://"+where+"/echo", "text/plain", bytes.NewReader(sent))
					must(err)
					b, err = io.ReadAll(r.Body)
					must(err)
					r.Body.Close()
					check(bytes.Equal(b, sent), "other bytes came back")
				}
			})
		}
		all.Wait()
		client.CloseIdleConnections()
	}
	soon, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	must(server.Shutdown(soon))
	_, err = net.Dial("tcp", "127.0.0.1:443")
	check(errors.Is(err, syscall.ECONNREFUSED), "after the end: %v", err)
}

func limits() {
	c, err := net.Dial("tcp", "10.9.0.1:21") // says nothing
	must(err)
	since := time.Now()
	c.SetReadDeadline(since.Add(100 * time.Millisecond))
	_, err = c.Read(make([]byte, 1))
	check(errors.Is(err, os.ErrDeadlineExceeded) && time.Since(since) < 5*time.Second, "a read with a limit: %v", err)
	go func() { time.Sleep(50 * time.Millisecond); c.Close() }()
	c.SetReadDeadline(time.Time{})
	_, err = c.Read(make([]byte, 1))
	check(errors.Is(err, net.ErrClosed), "a read of what is closed: %v", err)
	_, err = net.DialTimeout("tcp", "10.9.0.77:80", 300*time.Millisecond) // nobody
	var late net.Error
	check(errors.As(err, &late) && late.Timeout(), "nobody there: %v", err)
	_, err = net.Dial("tcp", "10.9.0.1:1")
	check(errors.Is(err, syscall.ECONNREFUSED), "a closed door: %v", err)
}

// house calls everyone, as when cameras are looked for, and hears the group.
func house() {
	group := &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 3702}
	hears, err := net.ListenMulticastUDP("udp4", nil, group)
	must(err)
	defer hears.Close()
	b := make([]byte, 100)
	for k := 0; ; k++ {
		_, err = hears.WriteToUDP([]byte("to all"), &net.UDPAddr{IP: group.IP, Port: 7})
		must(err)
		hears.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		n, from, err := hears.ReadFromUDP(b)
		if err == nil {
			check(string(b[:n]) == "to all" && from.IP.String() == "10.9.0.1", "%q from %v", b[:n], from)
			return
		}
		check(k < 20, "nobody hears: %v", err)
	}
}
