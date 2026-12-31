// Package matter speaks Matter with the devices of a home, straight over its network: no hub of a maker, no cloud and no
// helper program in between. It does what this app needs and no more: add a device by its pairing code, read, watch and
// switch it, and let it go again. The device must be in the network already; bringing one into the Wi-Fi or Thread needs
// Bluetooth and stays with the app that it came with.
//
// shortcut: nobody checks the maker's certificate of a device, so a counterfeit is not told apart. Whoever adds one holds
// it in their hands and types its code. Add the check against the DCL ledger before devices of strangers can join.
package matter

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"
)

var (
	// ErrNobody says that no device with this code waits to be added.
	ErrNobody = errors.New("no device waits with this code")
	// ErrAlready says that the device belongs to this fabric.
	ErrAlready = errors.New("the device was added before")
	// ErrFull says that a device is in as many apps as it can be.
	ErrFull = errors.New("the device has no room for one more app")
	// ErrAway says that there is no connection right now.
	ErrAway = errors.New("the device is not connected")
)

const (
	basic       = 0x28 // clusters
	general     = 0x30
	credentials = 0x3e

	ownerName  = "Buddy Vision"
	testVendor = 0xfff1 // for whoever is no member of the standard's alliance
	silence    = time.Minute
	grace      = 30 * time.Second
)

// Follower is told about a device.
type Follower interface {
	// Plan gets what the device is made of, and says what to watch.
	Plan(parts map[Attribute]any) []Attribute
	// Told gets the first values and then every change. The value of an attribute is a uint64, int64, float64, bool,
	// string or nil here. again: the device is made differently now, so ask it anew.
	Told(values map[Attribute]any) (again bool)
	Gone()
}

// Controller talks to the devices of one fabric.
type Controller struct {
	t    *transport
	home *identity
	few  chan struct{} // connects only so many at the same time

	mu    sync.Mutex
	nodes []Node
	live  map[uint64]*session
}

// Have says which devices are in the fabric now.
func (c *Controller) Have(nodes []Node) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nodes = slices.Clone(nodes)
}

func (c *Controller) node(id uint64) (node Node, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.IndexFunc(c.nodes, func(n Node) bool { return n.ID == id })
	if i < 0 {
		return node, false
	}
	return c.nodes[i], true
}

func Open(f Fabric) (*Controller, error) {
	home, err := f.identity()
	if err != nil {
		return nil, err
	}
	t, err := newTransport()
	if err != nil {
		return nil, err
	}
	go t.run()
	return &Controller{t: t, home: home, nodes: f.Nodes, few: make(chan struct{}, 4), live: map[uint64]*session{}}, nil
}

func (c *Controller) Close() {
	c.mu.Lock()
	all := c.live
	c.live = map[uint64]*session{}
	c.mu.Unlock()
	for _, s := range all {
		s.leave()
	}
	c.t.conn.Close()
}

// leave tells the device that it may forget the session.
func (s *session) leave() {
	s.t.mu.Lock()
	defer s.t.mu.Unlock()
	if s.closed {
		return
	}
	s.next++
	packet, _ := s.pack(fromInitiator, s.next, 0, message{secureChannel, opStatus, []byte{0, 0, 0, 0, 0, 0, 3, 0}})
	s.write(packet, s.to)
	s.end()
}

/* ---------- adding and removing ---------- */

// Add brings a device into the fabric under this number. It is ours only when there is no error.
func (c *Controller) Add(ctx context.Context, text string, id uint64) (node Node, err error) {
	what, err := parseCode(text)
	if err != nil {
		return node, err
	}
	looking, cancel := context.WithTimeout(ctx, 15*time.Second)
	found := waiting(looking, what)
	cancel()
	if err = ErrNobody; len(found) == 0 {
		return node, err
	}
	for _, p := range found { // the short code may fit two of them
		var s *session
		if s, err = c.t.withCode(ctx, p.addrs, p.pace, what.passcode); err != nil {
			continue
		}
		node, err = c.adopt(ctx, s, p, id)
		s.leave()
		break
	}
	return node, err
}

func (c *Controller) adopt(ctx context.Context, s *session, p place, id uint64) (node Node, err error) {
	if err := agreed(s.invoke(ctx, 0, general, 0, structure{{0, uint64(90)}, {1, uint64(1)}})); err != nil { // undone by itself if we don't finish
		return node, err
	}
	defer func() {
		if err != nil { // at once, so that it can be tried again
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			s.invoke(ctx, 0, general, 0, structure{{0, uint64(0)}, {1, uint64(0)}})
		}
	}()
	if err := c.unknownHere(ctx, s); err != nil {
		return node, err
	}
	mine := random(32)
	answer, err := s.invoke(ctx, 0, credentials, 4, structure{{0, mine}})
	if err != nil {
		return node, err
	}
	elements, err := decode(bytesAt(answer, 0))
	if err != nil {
		return node, err
	}
	request, err := x509.ParseCertificateRequest(bytesAt(elements, 1))
	if err != nil {
		return node, err
	}
	if err := request.CheckSignature(); err != nil || !bytes.Equal(bytesAt(elements, 2), mine) {
		return node, errors.Join(errors.New("the device asks for a certificate in an odd way"), err)
	}
	key, err := publicKey(request.PublicKey)
	if err != nil {
		return node, err
	}
	certificate, err := c.home.issue(id, key)
	if err != nil {
		return node, err
	}
	if _, err := s.invoke(ctx, 0, credentials, 11, structure{{0, c.home.rootCert}}); err != nil {
		if errors.Is(err, exhausted) {
			err = ErrFull
		}
		return node, err
	}
	answer, err = s.invoke(ctx, 0, credentials, 6, structure{{0, certificate}, {2, c.home.epoch}, {3, uint64(thisApp)}, {4, uint64(testVendor)}})
	if err != nil {
		return node, err
	}
	switch code := numberAt(answer, 0); code {
	case 0:
	case 5:
		return node, ErrFull
	default:
		return node, refusal(code)
	}
	public, err := key.Bytes()
	if err != nil {
		return node, err
	}
	node = Node{ID: id, Key: public, Index: uint8(numberAt(answer, 1))}

	// It is where it was a moment ago, so it is asked there before it is looked for.
	s.t.mu.Lock()
	p.addrs = slices.Clone(s.to)
	s.t.mu.Unlock()
	soon, cancel := context.WithTimeout(ctx, 10*time.Second)
	own, err := c.t.withCertificate(soon, p.addrs, p.pace, c.home, node)
	cancel()
	if err != nil {
		if own, err = c.reach(ctx, node); err != nil {
			return node, err
		}
	}
	defer own.leave()
	if err := agreed(own.invoke(ctx, 0, general, 4, nil)); err != nil {
		return node, err
	}
	own.invoke(ctx, 0, credentials, 9, structure{{0, ownerName}}) // what other apps show; not worth a failure
	return node, nil
}

// agreed is for the commands around adding, whose answer begins with a number that should be zero.
func agreed(answer any, err error) error {
	if code := numberAt(answer, 0); err == nil && code != 0 {
		return refusal(code)
	}
	return err
}

// unknownHere makes sure that the device isn't ours yet. What an earlier try or a restored backup left there is removed.
func (c *Controller) unknownHere(ctx context.Context, s *session) error {
	list := Attribute{0, credentials, 1}
	got, err := s.read(ctx, wish{Attribute: list})
	if err != nil {
		return err
	}
	all, _ := got[list].(array)
	for _, f := range all {
		if !bytes.Equal(bytesAt(f, 1), c.home.root) {
			continue
		}
		if _, ours := c.node(numberAt(f, 4)); ours {
			return ErrAlready
		}
		if _, err := s.invoke(ctx, 0, credentials, 10, structure{{0, numberAt(f, 254)}}); err != nil {
			return err
		}
	}
	return nil
}

// Remove lets a device go, which then forgets this fabric.
func (c *Controller) Remove(ctx context.Context, id uint64) error {
	node, ok := c.node(id)
	if !ok {
		return ErrAway
	}
	s := c.session(id)
	if s == nil {
		var err error
		if s, err = c.reach(ctx, node); err != nil {
			return errors.Join(ErrAway, err)
		}
		defer s.close()
	}
	c.mu.Lock()
	c.nodes = slices.DeleteFunc(c.nodes, func(n Node) bool { return n.ID == id }) // so that nobody calls it again while it forgets us
	c.mu.Unlock()
	_, err := s.invoke(ctx, 0, credentials, 10, structure{{0, uint64(node.Index)}})
	if errors.Is(err, errClosed) { // it was quicker to forget us than to say so
		return nil
	}
	if err != nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.nodes = append(c.nodes, node)
	}
	return err
}

/* ---------- staying in touch ---------- */

func (c *Controller) session(id uint64) *session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.live[id]
}

func (c *Controller) reach(ctx context.Context, node Node) (*session, error) {
	looking, cancel := context.WithTimeout(ctx, 10*time.Second)
	p, ok := locate(looking, c.home, node.ID)
	cancel()
	if !ok {
		return nil, ErrAway
	}
	return c.t.withCertificate(ctx, p.addrs, p.pace, c.home, node)
}

// Follow stays connected to a device until the context ends.
func (c *Controller) Follow(ctx context.Context, node Node, f Follower) {
	wait := time.Second
	for ctx.Err() == nil {
		connected, err := false, ErrAway
		if _, ours := c.node(node.ID); ours {
			connected, err = c.follow(ctx, node, f)
		}
		if connected {
			wait = time.Second
			continue // at once: most often it only started again
		}
		if err != nil && ctx.Err() == nil {
			f.Gone()
		}
		select {
		case <-time.After(wait):
			wait = min(2*wait, time.Minute)
		case <-ctx.Done():
		}
	}
}

func (c *Controller) follow(ctx context.Context, node Node, f Follower) (connected bool, err error) {
	select {
	case c.few <- struct{}{}:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	free := sync.OnceFunc(func() { <-c.few })
	defer free()
	soon, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	s, err := c.reach(soon, node)
	if err != nil {
		return false, err
	}
	defer s.leave()
	parts, err := s.read(soon, everywhere(Attribute{0, 0x1d, 0}, Attribute{0, 0x1d, 1}, Attribute{0, 0x1d, 3},
		Attribute{0, basic, 1}, Attribute{0, basic, 3}, Attribute{0, basic, 5}, Attribute{0, 0x39, 1}, Attribute{0, 0x39, 3}, Attribute{0, 0x39, 5})...)
	if err != nil {
		return false, err
	}
	// What kind of covering it is is asked apart: a device need not answer more than nine questions at once.
	for a, v := range parts {
		if a.Cluster == 0x1d && a.ID == 1 && slices.Contains(Numbers(v), 0x102) {
			kinds, err := s.read(soon, everywhere(Attribute{0, 0x102, 0})...)
			if err != nil {
				return false, err
			}
			maps.Copy(parts, kinds)
			break
		}
	}
	again := make(chan struct{}, 1)
	tell := func(values map[Attribute]any) {
		if f.Told(values) {
			select {
			case again <- struct{}{}:
			default:
			}
		}
	}
	s.t.mu.Lock()
	s.incoming = hear(tell)
	s.t.mu.Unlock()
	c.mu.Lock()
	c.live[node.ID] = s
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.live[node.ID] == s {
			delete(c.live, node.ID)
		}
	}()
	wishes := everywhere(f.Plan(parts)...)
	quiet := time.Duration(0)
	if len(wishes) > 0 {
		quiet, err = s.subscribe(soon, wishes, silence, tell)
		if refused := refusal(0); errors.As(err, &refused) && (refused == noRoom || refused == exhausted) { // one question about everything is the least work for it
			quiet, err = s.subscribe(soon, []wish{{everything: true}}, silence, tell)
		}
		if err != nil {
			return false, err
		}
	} else if quiet, err = s.subscribe(soon, everywhere(Attribute{0, basic, 5}), silence, tell); err != nil { // to know that it is there
		return false, err
	}
	free()
	for {
		left := time.Until(s.lastHeard().Add(quiet + grace))
		if left <= 0 {
			return true, errSilent
		}
		select {
		case <-time.After(left):
		case <-again:
			return true, nil
		case <-s.over:
			return true, errClosed
		case <-ctx.Done():
			return true, ctx.Err()
		}
	}
}

func everywhere(all ...Attribute) (wishes []wish) {
	seen := map[Attribute]bool{}
	for _, a := range all {
		if a.Endpoint = 0; !seen[a] {
			seen[a] = true
			wishes = append(wishes, wish{Attribute: a, everywhere: true})
		}
	}
	return wishes
}

// Command tells a device to do something that needs no more words.
// The arguments are the command's fields, numbers all, in the order of the standard.
func (c *Controller) Command(ctx context.Context, id uint64, endpoint uint16, cluster, command uint32, arguments ...uint64) error {
	s := c.session(id)
	if s == nil {
		return ErrAway
	}
	var fields structure
	for i, v := range arguments {
		fields = append(fields, field{i, v})
	}
	_, err := s.invoke(ctx, endpoint, cluster, command, fields)
	if errors.Is(err, errSilent) {
		s.close() // so that it is looked for again now
	}
	return err
}

// Number, Text and Numbers read what a device is made of.
func Number(v any) (float64, bool) {
	switch v := v.(type) {
	case uint64:
		return float64(v), true
	case int64:
		return float64(v), true
	case float64:
		return v, true
	case bool:
		if v {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}

func Text(v any) string {
	s, _ := v.(string)
	return s
}

// Numbers reads a list of numbers, or the first field of each when they are structures.
func Numbers(v any) (list []uint32) {
	all, _ := v.(array)
	for _, x := range all {
		if s, ok := x.(structure); ok {
			x = at(s, 0)
		}
		if n, ok := x.(uint64); ok {
			list = append(list, uint32(n))
		}
	}
	return list
}

// First is the first field of a structure.
func First(v any) any { return at(v, 0) }
