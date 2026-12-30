package matter

import (
	"context"
	"encoding/binary"
	"errors"
	"math/rand/v2"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// Messages travel over UDP. What must arrive is sent again until the other side confirms it, as in the standard's message
// reliability protocol. A conversation about one thing is an exchange, and exchanges that share keys are a session.

const (
	secureChannel = 0 // protocols
	interaction   = 1

	opAck    = 0x10
	opStatus = 0x40

	fromInitiator = 1 // of an exchange's flags
	acknowledges  = 2
	needsAck      = 4
)

var (
	errSilent = errors.New("the device does not answer")
	errClosed = errors.New("the connection to the device is over")
)

const (
	tries      = 6
	ackWithin  = 100 * time.Millisecond // a real answer usually comes first and confirms along the way
	exchangeIn = 8                      // messages that may wait
)

// Caught ends each goroutine of this package, so that whoever uses it can keep a mistake here from ending the program.
var Caught = func() {}

type message struct {
	protocol uint16
	op       byte
	payload  []byte
}

type transport struct {
	conn *net.UDPConn

	mu       sync.Mutex
	sessions map[uint16]*session // by the number we gave
	guests   map[uint64]*session // without keys yet, by the name we took
}

type session struct {
	t             *transport
	local, remote uint16
	out, in       *ccm   // nil without keys
	me, them      uint64 // names that are part of the nonce
	pace          pace
	incoming      func(*exchange, message) // what the device begins itself; runs on its own goroutine

	// all of these under t.mu
	to        []netip.AddrPort // where the device may be; one, once it answered
	counter   uint32
	highest   uint32 // of what it sent
	seen      uint64 // the 64 before that
	any       bool
	heard     time.Time
	exchanges map[uint32]*exchange
	next      uint16
	over      chan struct{}
	closed    bool
}

// pace is how soon a device can be expected to answer.
type pace struct{ idle, active time.Duration }

func newTransport() (*transport, error) {
	conn, err := net.ListenUDP("udp", nil) // over IPv6 and IPv4
	if err != nil {
		return nil, err
	}
	return &transport{conn: conn, sessions: map[uint16]*session{}, guests: map[uint64]*session{}}, nil
}

func (t *transport) session(to []netip.AddrPort, p pace) *session {
	s := &session{t: t, to: to, pace: p, counter: rand.Uint32N(1<<28) + 1, exchanges: map[uint32]*exchange{}, next: uint16(rand.Uint32()), over: make(chan struct{})}
	t.mu.Lock()
	defer t.mu.Unlock()
	for { // a free number for the keys that will come
		s.local = uint16(rand.Uint32())
		if s.local != 0 && t.sessions[s.local] == nil {
			break
		}
	}
	t.sessions[s.local] = s
	return s
}

// guest is a session without keys, to agree on some.
func (t *transport) guest(to []netip.AddrPort, p pace) *session {
	s := t.session(to, p)
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.sessions, s.local)
	s.local, s.me = 0, rand.Uint64N(1<<60)+1
	t.guests[s.me] = s
	return s
}

func (s *session) close() {
	s.t.mu.Lock()
	defer s.t.mu.Unlock()
	s.end()
}

func (s *session) end() {
	if s.closed {
		return
	}
	s.closed = true
	close(s.over)
	if s.t.guests[s.me] == s {
		delete(s.t.guests, s.me)
	}
	if s.t.sessions[s.local] == s {
		delete(s.t.sessions, s.local)
	}
}

func (s *session) lastHeard() time.Time {
	s.t.mu.Lock()
	defer s.t.mu.Unlock()
	return s.heard
}

/* ---------- packets ---------- */

func nonceOf(flags byte, counter uint32, from uint64) []byte {
	return binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint32([]byte{flags}, counter), from)
}

// pack makes a packet. The caller holds the lock.
func (s *session) pack(flags byte, exchange uint16, confirms uint32, m message) (packet []byte, counter uint32) {
	counter = s.counter
	s.counter++
	head := []byte{0}
	head = binary.LittleEndian.AppendUint16(head, s.remote)
	head = binary.LittleEndian.AppendUint32(append(head, 0), counter)
	if s.out == nil {
		head[0] = 4 // says who sends it
		head = binary.LittleEndian.AppendUint64(head, s.me)
	}
	body := binary.LittleEndian.AppendUint16([]byte{flags, m.op}, exchange)
	body = binary.LittleEndian.AppendUint16(body, m.protocol)
	if flags&acknowledges != 0 {
		body = binary.LittleEndian.AppendUint32(body, confirms)
	}
	body = append(body, m.payload...)
	if s.out != nil {
		body = s.out.seal(nonceOf(0, counter, s.me), body, head)
	}
	return append(head, body...), counter
}

func (s *session) throw(packet []byte) {
	s.t.mu.Lock()
	to := slices.Clone(s.to)
	s.t.mu.Unlock()
	s.write(packet, to)
}

func (s *session) write(packet []byte, to []netip.AddrPort) {
	for _, a := range to {
		s.t.conn.WriteToUDPAddrPort(packet, a) // of an address that doesn't work nothing is heard; that is noticed anyway
	}
}

// run reads until the socket is closed.
func (t *transport) run() error {
	b := make([]byte, 64<<10)
	for {
		n, from, err := t.conn.ReadFromUDPAddrPort(b)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			time.Sleep(10 * time.Millisecond) // Windows tells here that nobody listened at an address
			continue
		}
		t.take(slices.Clone(b[:n]), netip.AddrPortFrom(from.Addr().Unmap(), from.Port()))
	}
}

func (t *transport) take(b []byte, from netip.AddrPort) {
	defer Caught() // the next one may be better
	t.receive(b, from)
}

func (t *transport) receive(b []byte, from netip.AddrPort) {
	if len(b) < 8 || b[0]>>4 != 0 || b[3]&0x23 != 0 { // another version, a group, or parts that nobody uses
		return
	}
	number, flags, counter := binary.LittleEndian.Uint16(b[1:]), b[3], binary.LittleEndian.Uint32(b[4:])
	at := 8
	var to uint64
	if b[0]&4 != 0 {
		at += 8
	}
	if size := map[byte]int{1: 8, 2: 2}[b[0]&3]; size > 0 {
		if len(b) < at+size {
			return
		}
		if size == 8 {
			to = binary.LittleEndian.Uint64(b[at:])
		}
		at += size
	}
	if len(b) < at {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.sessions[number]
	if number == 0 {
		s = t.guests[to]
	}
	if s == nil || number != 0 && s.in == nil {
		return
	}
	body := b[at:]
	if s.in != nil {
		var err error
		if body, err = s.in.open(nonceOf(flags, counter, s.them), body, b[:at]); err != nil {
			return
		}
	}
	if len(body) < 6 {
		return
	}
	m := message{binary.LittleEndian.Uint16(body[4:]), body[1], body[6:]}
	about, id := body[0], binary.LittleEndian.Uint16(body[2:])
	if about&0x10 != 0 { // a maker's own protocol
		return
	}
	var confirms uint32
	if about&acknowledges != 0 {
		if len(m.payload) < 4 {
			return
		}
		confirms, m.payload = binary.LittleEndian.Uint32(m.payload), m.payload[4:]
	}
	fresh := s.isFresh(counter)
	s.to, s.heard = []netip.AddrPort{from}, time.Now()

	key := uint32(id)
	if about&fromInitiator == 0 {
		key |= 1 << 16 // one of ours
	}
	x := s.exchanges[key]
	if x == nil { // a new one, or an old one whose end the device missed
		x = &exchange{s: s, id: id, key: key, in: make(chan message, exchangeIn), failed: make(chan struct{}, 1)}
		if fresh && about&fromInitiator != 0 && s.incoming != nil && m.protocol == interaction {
			s.exchanges[key] = x
			if about&needsAck != 0 {
				x.owe(counter)
			}
			go s.incoming(x, m)
			return
		}
	}
	if x.sent != nil && about&acknowledges != 0 && confirms == x.waiting {
		close(x.sent)
		if x.sent = nil; x.ending {
			delete(s.exchanges, key)
		}
	}
	if about&needsAck != 0 {
		if x.owe(counter); !fresh || x.ending || s.exchanges[key] == nil {
			x.confirm()
		}
	}
	if !fresh || m.protocol == secureChannel && m.op == opAck {
		return
	}
	if s.in != nil && m.protocol == secureChannel && m.op == opStatus {
		if about&fromInitiator != 0 {
			s.end() // the device forgets the session
		}
		return
	}
	if s.exchanges[key] != nil {
		select {
		case x.in <- m:
		default:
		}
	}
}

// isFresh is false for what came before.
func (s *session) isFresh(counter uint32) bool {
	ahead := int32(counter - s.highest)
	switch {
	case !s.any:
		s.any, s.highest, s.seen = true, counter, 0
		return true
	case ahead > 0:
		s.highest, s.seen = counter, s.seen<<ahead|1<<(ahead-1)
		return true
	case ahead == 0 || ahead < -64:
		return false
	}
	bit := uint64(1) << (-ahead - 1)
	if s.seen&bit != 0 {
		return false
	}
	s.seen |= bit
	return true
}

/* ---------- exchanges ---------- */

type exchange struct {
	s      *session
	id     uint16
	key    uint32
	in     chan message
	failed chan struct{} // told when something was never confirmed

	// under the transport's lock
	waiting uint32        // for this one to be confirmed
	sent    chan struct{} // closed when it was
	ending  bool          // nobody listens any more
	owes    bool          // it must confirm
	owed    uint32
}

func (s *session) exchange() (*exchange, error) {
	s.t.mu.Lock()
	defer s.t.mu.Unlock()
	if s.closed {
		return nil, errClosed
	}
	s.next++
	x := &exchange{s: s, id: s.next, key: 1<<16 | uint32(s.next), in: make(chan message, exchangeIn), failed: make(chan struct{}, 1)}
	s.exchanges[x.key] = x
	return x, nil
}

func (x *exchange) flags() (flags byte) {
	if x.key>>16 != 0 {
		flags = fromInitiator
	}
	return flags
}

// owe notes what must be confirmed, by the next message or, if there is none soon, by itself.
func (x *exchange) owe(counter uint32) {
	x.owes, x.owed = true, counter
	time.AfterFunc(ackWithin, func() {
		defer Caught()
		x.s.t.mu.Lock()
		defer x.s.t.mu.Unlock()
		if x.owes && x.owed == counter {
			x.confirm()
		}
	})
}

func (x *exchange) confirm() {
	if !x.owes {
		return
	}
	x.owes = false
	packet, _ := x.s.pack(x.flags()|acknowledges, x.id, x.owed, message{secureChannel, opAck, nil})
	x.s.write(packet, x.s.to) // here and now: if the session is closed next, this must still be before it
}

// close ends it, once the last thing it sent is confirmed or given up.
func (x *exchange) close() {
	x.s.t.mu.Lock()
	defer x.s.t.mu.Unlock()
	x.confirm()
	if x.ending = true; x.sent == nil {
		delete(x.s.exchanges, x.key)
	}
}

// send sends something that must arrive, and returns at once.
func (x *exchange) send(protocol uint16, op byte, payload []byte) {
	s := x.s
	s.t.mu.Lock()
	flags := x.flags() | needsAck
	if x.owes {
		flags |= acknowledges
		x.owes = false
	}
	packet, counter := s.pack(flags, x.id, x.owed, message{protocol, op, payload})
	arrived := make(chan struct{})
	if x.sent != nil { // the talk went on, so the last one did arrive
		close(x.sent)
	}
	x.waiting, x.sent = counter, arrived
	wait := s.pace.idle
	if time.Since(s.heard) < 4*time.Second {
		wait = s.pace.active
	}
	s.t.mu.Unlock()
	go func() {
		defer Caught()
		for range tries {
			s.throw(packet)
			select {
			case <-time.After(time.Duration(float64(wait) * (1.1 + rand.Float64()/4))):
				wait = wait * 8 / 5
			case <-arrived:
				return
			case <-s.over:
				return
			}
		}
		select {
		case x.failed <- struct{}{}:
		default:
		}
		s.t.mu.Lock()
		defer s.t.mu.Unlock()
		if x.ending {
			delete(s.exchanges, x.key)
		}
	}()
}

func (x *exchange) receive(ctx context.Context) (message, error) {
	select {
	case m := <-x.in:
		return m, nil
	default:
	}
	select {
	case m := <-x.in:
		return m, nil
	case <-x.failed:
		return message{}, errSilent
	case <-x.s.over:
		return message{}, errClosed
	case <-ctx.Done():
		return message{}, ctx.Err()
	}
}

// ask sends and waits for the answer.
func (x *exchange) ask(ctx context.Context, protocol uint16, op byte, payload []byte) (message, error) {
	x.send(protocol, op, payload)
	return x.receive(ctx)
}
