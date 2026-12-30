package matter

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// The interaction model: attributes are read or subscribed to, commands are invoked.

const (
	opAnswer     = 1
	opRead       = 2
	opSubscribe  = 3
	opSubscribed = 4
	opReport     = 5
	opInvoke     = 8
	opInvoked    = 9

	revisionTag = 255
	revision    = 11
)

// Attribute is where something stands in a device.
type Attribute struct {
	Endpoint uint16
	Cluster  uint32
	ID       uint32
}

// wish is what to read: an attribute of one endpoint, or of all of them.
type wish struct {
	Attribute
	everywhere bool
	everything bool
}

func (w wish) path() list {
	if w.everything {
		return list{}
	}
	p := list{{3, uint64(w.Cluster)}, {4, uint64(w.ID)}}
	if !w.everywhere {
		p = append(list{{2, uint64(w.Endpoint)}}, p...)
	}
	return p
}

// refusal is what a device says instead of an answer.
type refusal uint8

func (r refusal) Error() string { return fmt.Sprintf("the device refused with %#x", uint8(r)) }

const (
	noRoom    refusal = 0x88 // more paths than it can watch
	exhausted refusal = 0x89
)

func answered(m message, err error, op byte) (any, error) {
	if err != nil {
		return nil, err
	}
	v, err := decode(m.payload)
	if err != nil {
		return nil, err
	}
	if m.protocol == interaction && m.op == opAnswer && op != opAnswer {
		return nil, refusal(numberAt(v, 0))
	}
	if m.protocol != interaction || m.op != op {
		return nil, fmt.Errorf("unexpected answer %d/%x", m.protocol, m.op)
	}
	return v, nil
}

var fine = encode(structure{{0, uint64(0)}, {revisionTag, uint64(revision)}})

// reports takes in a report of any number of messages, the first of which is here already.
func (x *exchange) reports(ctx context.Context, m message, err error, more bool, into map[Attribute]any) error {
	for parts := 0; ; parts++ {
		v, err := answered(m, err, opReport)
		if err != nil {
			return err
		}
		if parts > 200 {
			return errors.New("the device does not stop talking")
		}
		all, _ := at(v, 1).(array)
		for _, one := range all {
			path := at(one, 1, 1)
			if path == nil {
				continue // it has no such thing
			}
			a := Attribute{uint16(numberAt(path, 2)), uint32(numberAt(path, 3)), uint32(numberAt(path, 4))}
			value := at(one, 1, 2)
			if l, ok := path.(list); ok && has(l, 5) { // one more of a long list
				if old, ok := into[a].(array); ok && len(old) < 2000 {
					into[a] = append(old, value)
				}
				continue
			}
			if len(into) < 5000 {
				into[a] = value
			}
		}
		chunked := yesAt(v, 3)
		if !chunked && !more {
			if !yesAt(v, 4) {
				x.send(interaction, opAnswer, fine)
			}
			return nil
		}
		x.send(interaction, opAnswer, fine)
		if !chunked {
			return nil
		}
		m, err = x.receive(ctx)
		if err != nil {
			return err
		}
	}
}

func has(l list, tag int) bool {
	for _, f := range l {
		if f.tag == tag {
			return true
		}
	}
	return false
}

func paths(wishes []wish) (all array) {
	for _, w := range wishes {
		all = append(all, w.path())
	}
	return all
}

func (s *session) read(ctx context.Context, wishes ...wish) (map[Attribute]any, error) {
	x, err := s.exchange()
	if err != nil {
		return nil, err
	}
	defer x.close()
	into := map[Attribute]any{}
	m, err := x.ask(ctx, interaction, opRead, encode(structure{{0, paths(wishes)}, {3, false}, {revisionTag, uint64(revision)}}))
	return into, x.reports(ctx, m, err, false, into)
}

// subscribe lets the device tell by itself what changes. The first values come at once; the longest silence is returned.
func (s *session) subscribe(ctx context.Context, wishes []wish, silence time.Duration, tell func(map[Attribute]any)) (time.Duration, error) {
	x, err := s.exchange()
	if err != nil {
		return 0, err
	}
	defer x.close()
	first := map[Attribute]any{}
	m, err := x.ask(ctx, interaction, opSubscribe, encode(structure{{0, false}, {1, uint64(0)}, {2, uint64(silence / time.Second)}, {3, paths(wishes)}, {7, false}, {revisionTag, uint64(revision)}}))
	if err := x.reports(ctx, m, err, true, first); err != nil {
		return 0, err
	}
	m, err = x.receive(ctx)
	v, err := answered(m, err, opSubscribed)
	if err != nil {
		return 0, err
	}
	tell(first)
	return time.Duration(numberAt(v, 2)) * time.Second, nil
}

// hear takes what a device tells by itself.
func hear(tell func(map[Attribute]any)) func(*exchange, message) {
	return func(x *exchange, m message) {
		defer Caught()
		defer x.close()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		news := map[Attribute]any{}
		if x.reports(ctx, m, nil, false, news) == nil && len(news) > 0 {
			tell(news)
		}
	}
}

// invoke gives a command and returns the fields of the answer, if there are any.
func (s *session) invoke(ctx context.Context, endpoint uint16, cluster, command uint32, fields structure) (any, error) {
	x, err := s.exchange()
	if err != nil {
		return nil, err
	}
	defer x.close()
	if fields == nil {
		fields = structure{}
	}
	m, err := x.ask(ctx, interaction, opInvoke, encode(structure{{0, false}, {1, false},
		{2, array{structure{{0, list{{0, uint64(endpoint)}, {1, uint64(cluster)}, {2, uint64(command)}}}, {1, fields}}}}, {revisionTag, uint64(revision)}}))
	v, err := answered(m, err, opInvoked)
	if err != nil {
		return nil, err
	}
	all, _ := at(v, 1).(array)
	if len(all) != 1 {
		return nil, errors.New("an answer without a content")
	}
	if at(all[0], 1) != nil {
		if code := numberAt(all[0], 1, 1, 0); code != 0 {
			return nil, refusal(code)
		}
		return nil, nil
	}
	return at(all[0], 0, 1), nil
}
