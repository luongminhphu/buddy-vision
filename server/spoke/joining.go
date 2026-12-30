package spoke

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Shelly and Tasmota devices let their MQTT be set over HTTP, so nobody has to open the page of each one and type an
// address there. They are looked for only when an admin asks.

// Joinable is a device in the network that can be told to use the gateway.
type Joinable struct {
	Address string `json:"address"`
	Name    string `json:"name"`
	Make    string `json:"make"`  // Shelly | Tasmota
	State   string `json:"state"` // free | here | elsewhere: it uses another MQTT server | locked: it has a password | old: no such MQTT
	Server  string `json:"server"`
}

// Order is the data of a switch call.
type Order struct {
	Thing string `json:"thing"`
	Point string `json:"point"`
	On    bool   `json:"on"`
}

// Devices answers what the hub asks about the gateway here.
func (s *Station) Devices(ctx context.Context, call Call) (any, error) {
	switch call.Do {
	case "things":
		return s.Gateway(), nil
	case "joinable":
		return s.joinable(ctx, call.Path), nil
	case "join":
		return nil, s.join(ctx, call.Address, call.Path)
	case "switch":
		var o Order
		if err := json.Unmarshal(call.Data, &o); err != nil {
			return nil, err
		}
		return nil, s.Order(ctx, o.Thing, o.Point, o.On)
	case "pair", "unpair":
		var id uint64
		if err := json.Unmarshal(call.Data, &id); err != nil {
			return nil, err
		}
		if call.Do == "pair" {
			return s.PairMatter(ctx, call.Path, id)
		}
		return nil, s.UnpairMatter(ctx, id)
	}
	return nil, errors.New("unknown call")
}

// quick asks devices that answer at once or never.
var quick = nearby(4*time.Second, 0)

func fetch(ctx context.Context, method, address, path string, body []byte, into any) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://"+address+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := quick.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(into)
}

// server is where the device at that address reaches the gateway.
func server(device, given string) (host, port string) {
	host, _, _ = net.SplitHostPort(device)
	to, _ := netip.ParseAddr(cmp.Or(host, device))
	return cmp.Or(given, ownAddress(to)), strconv.Itoa(int(GatewayPort))
}

// silent reports whether a device can't be reached or keeps quiet, so that asking it something else is no use.
func silent(err error) bool {
	var slow net.Error
	var op *net.OpError
	return errors.As(err, &slow) && slow.Timeout() || errors.As(err, &op) && op.Op == "dial"
}

// inspect finds out what is at an address. ok is false for anything that is neither of the two.
func inspect(ctx context.Context, address, given string) (d Joinable, ok bool) {
	host, port := server(address, given)
	d = Joinable{Address: address, State: "free"}
	var about struct {
		Name, ID, App, Type string
		Gen                 int
		Auth                bool `json:"auth_en"`
	}
	err := fetch(ctx, http.MethodGet, address, "/shelly", nil, &about)
	if silent(err) {
		return d, false // most of what is in a home is no web server, and each question takes seconds to go unanswered
	}
	if err == nil && (about.ID != "" || about.Type != "") {
		d.Make, d.Name = "Shelly", cmp.Or(about.Name, about.ID, "Shelly "+about.Type)
		var now struct {
			Enable bool
			Server string
		}
		switch {
		case about.Gen < 2:
			d.State = "old"
		case about.Auth:
			d.State = "locked"
		case fetch(ctx, http.MethodGet, address, "/rpc/Mqtt.GetConfig", nil, &now) != nil:
			return d, false
		case now.Enable && now.Server == host+":"+port:
			d.State = "here"
		case now.Enable && now.Server != "":
			d.State, d.Server = "elsewhere", now.Server
		}
		return d, true
	}
	var said struct {
		Warning string `json:"WARNING"`
		MQTT    *struct {
			Host   string `json:"MqttHost"`
			Port   int    `json:"MqttPort"`
			Client string `json:"MqttClient"`
		} `json:"StatusMQT"`
	}
	if fetch(ctx, http.MethodGet, address, "/cm?cmnd=Status%206", nil, &said) != nil || said.MQTT == nil && !strings.Contains(said.Warning, "user=") {
		return d, false
	}
	if d.Make, d.Name = "Tasmota", "Tasmota"; said.MQTT == nil {
		d.State = "locked"
		return d, true
	}
	d.Name = cmp.Or(said.MQTT.Client, d.Name)
	if said.MQTT.Host == host && strconv.Itoa(said.MQTT.Port) == port {
		d.State = "here"
	} else if said.MQTT.Host != "" {
		d.State, d.Server = "elsewhere", said.MQTT.Host
	}
	return d, true
}

func (s *Station) joinable(ctx context.Context, given string) []Joinable {
	list := []Joinable{}
	var mu sync.Mutex
	var wg Group
	slots := make(chan struct{}, 32)
	asked := map[string]bool{}
	ask := func() {
		for address := range s.cards() {
			if asked[address] {
				continue
			}
			asked[address] = true
			slots <- struct{}{}
			wg.Go(func() {
				defer func() { <-slots }()
				if d, ok := inspect(ctx, address, given); ok {
					mu.Lock()
					defer mu.Unlock()
					list = append(list, d)
				}
			})
		}
	}
	if s.Table == nil && Wake() {
		woken := time.After(3 * time.Second)
		ask() // those already known needn't wait for the others to wake up
		select {
		case <-woken:
		case <-ctx.Done():
		}
	}
	ask()
	wg.Wait()
	slices.SortFunc(list, func(a, b Joinable) int { return strings.Compare(a.Name+a.Address, b.Name+b.Address) })
	return list
}

// join tells one device to use the gateway from now on. It starts again for that, which takes some seconds.
func (s *Station) join(ctx context.Context, address, given string) error {
	g := s.entrance()
	if g == nil {
		return errors.New("the gateway is off")
	}
	d, ok := inspect(ctx, address, given)
	if !ok || d.State == "locked" || d.State == "old" {
		return errors.New("this device can't be set from here")
	}
	host, port := server(address, given)
	if host == "" {
		return errors.New("this machine has no address there")
	}
	if d.Make == "Tasmota" {
		order := fmt.Sprintf("Backlog MqttHost %s;MqttPort %s;MqttUser %s;MqttPassword %s;SetOption3 1", host, port, GatewayUser, g.password)
		var said map[string]any
		return fetch(ctx, http.MethodGet, address, "/cm?cmnd="+strings.ReplaceAll(url.QueryEscape(order), "+", "%20"), nil, &said)
	}
	for _, step := range []map[string]any{
		{"id": 1, "method": "Mqtt.SetConfig", "params": map[string]any{"config": map[string]any{"enable": true, "server": host + ":" + port, "user": GatewayUser, "pass": g.password, "ssl_ca": nil, "rpc_ntf": true, "enable_rpc": true, "enable_control": true}}},
		{"id": 2, "method": "Shelly.Reboot"}} {
		body, _ := json.Marshal(step)
		var said struct{ Error *struct{ Message string } }
		if err := fetch(ctx, http.MethodPost, address, "/rpc", body, &said); err != nil {
			return err
		}
		if said.Error != nil {
			return errors.New(said.Error.Message)
		}
	}
	return nil
}
