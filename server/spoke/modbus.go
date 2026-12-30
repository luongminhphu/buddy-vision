package spoke

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Meters, inverters and machines that speak Modbus TCP tell their numbers in registers. This driver can only read: a wrong
// value written into a machine can move it, so there is no function that writes.
//
// A path is modbus:1, where 1 is the unit behind that address. A field says where in it: holding/100/f32, with /0.1 behind it
// for a factor, or /@103 for one that stands in a register as a power of ten.

const (
	modbusPrefix = "modbus:"
	modbusWait   = 3 * time.Second
	modbusRest   = 20 * time.Second // a unit that did not answer is left alone so long, or it would hold up the others
)

// ErrOddModbus is for a question that makes no sense, such as a register beyond the last one.
var ErrOddModbus = errors.New("bad modbus address")

var modbusTables = map[string]byte{"coil": 1, "discrete": 2, "holding": 3, "input": 4} // the function that reads it

// How many registers each kind of number takes. An s swaps its halves, as some makers do.
var modbusKinds = map[string]uint16{"bit": 1, "u16": 1, "i16": 1, "u32": 2, "i32": 2, "f32": 2, "u32s": 2, "i32s": 2, "f32s": 2, "u64": 4}

type modbusLine struct {
	mu   sync.Mutex // many devices can only talk with one at a time
	down map[byte]time.Time
}

var modbusLines sync.Map // by address; there are never more than a home has devices

// modbusUnit is a unit while it is being asked. It holds the line.
type modbusUnit struct {
	conn net.Conn
	unit byte
	turn uint16
}

func modbusAt(address string) (string, error) {
	if !strings.Contains(address, ":") {
		address += ":502"
	}
	to, err := netip.ParseAddrPort(address)
	if err != nil || !near(to.Addr()) {
		return "", errors.New("not on this network")
	}
	return address, nil
}

// withModbus connects, lets ask do its work and hangs up. With patience it also tries a unit that was silent a moment ago.
func withModbus(ctx context.Context, address, path string, patience bool, ask func(u *modbusUnit) error) error {
	n, err := strconv.ParseUint(path, 10, 8)
	if err != nil {
		return ErrOddModbus
	}
	if address, err = modbusAt(address); err != nil {
		return err
	}
	kept, _ := modbusLines.LoadOrStore(address, &modbusLine{down: map[byte]time.Time{}})
	line, unit := kept.(*modbusLine), byte(n)
	line.mu.Lock()
	defer line.mu.Unlock()
	if !patience && time.Since(line.down[unit]) < modbusRest {
		return errors.New("no answer a moment ago")
	}
	conn, err := (&net.Dialer{Timeout: modbusWait}).DialContext(ctx, "tcp4", address)
	if err == nil {
		defer conn.Close()
		defer context.AfterFunc(ctx, func() { conn.Close() })()
		err = ask(&modbusUnit{conn: conn, unit: unit})
	}
	// 10 and 11 are from a gateway that can't reach the unit behind it.
	if no := modbusNo(0); err != nil && (!errors.As(err, &no) || no == 10 || no == 11) && !errors.Is(err, ErrOddModbus) && ctx.Err() == nil {
		line.down[unit] = time.Now()
	} else {
		delete(line.down, unit)
	}
	return err
}

// modbusNo is the device's own refusal, such as 2: there is no such register.
type modbusNo byte

func (n modbusNo) Error() string { return fmt.Sprintf("modbus: refused with %d", byte(n)) }

// read gets registers as they stand, two bytes each, or bits as one register each.
func (u *modbusUnit) read(table string, from, count uint16) ([]byte, error) {
	do := modbusTables[table]
	if do == 0 || count == 0 || count > 125 || int(from)+int(count) > 1<<16 {
		return nil, ErrOddModbus
	}
	u.turn++
	ask := binary.BigEndian.AppendUint16(nil, u.turn)
	ask = append(ask, 0, 0, 0, 6, u.unit, do)
	ask = binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(ask, from), count)
	u.conn.SetDeadline(time.Now().Add(modbusWait))
	if _, err := u.conn.Write(ask); err != nil {
		return nil, err
	}
	for {
		head := make([]byte, 7)
		if _, err := io.ReadFull(u.conn, head); err != nil {
			return nil, err
		}
		size := int(binary.BigEndian.Uint16(head[4:]))
		if head[2] != 0 || head[3] != 0 || size < 3 || size > 254 {
			return nil, errors.New("this is no modbus")
		}
		body := make([]byte, size-1)
		if _, err := io.ReadFull(u.conn, body); err != nil {
			return nil, err
		}
		if binary.BigEndian.Uint16(head) != u.turn { // a gateway may bring a late one
			continue
		}
		switch {
		case head[6] != u.unit:
			return nil, errors.New("modbus: another unit answers")
		case body[0] == do|0x80:
			return nil, modbusNo(body[1])
		case body[0] != do || int(body[1]) != len(body)-2:
			return nil, errors.New("this is no modbus")
		}
		data := body[2:]
		if do <= 2 {
			if len(data) != (int(count)+7)/8 {
				return nil, io.ErrUnexpectedEOF
			}
			bits := make([]byte, 2*count)
			for i := range int(count) {
				bits[2*i+1] = data[i/8] >> (i % 8) & 1
			}
			return bits, nil
		}
		if len(data) != 2*int(count) {
			return nil, io.ErrUnexpectedEOF
		}
		return data, nil
	}
}

// modbusValue is the number in these registers. ok is false where a float is none, as devices say that they don't know.
func modbusValue(raw []byte, kind string) (v float64, ok bool) {
	if kind, swapped := strings.CutSuffix(kind, "s"); swapped {
		return modbusValue([]byte{raw[2], raw[3], raw[0], raw[1]}, kind)
	}
	switch kind {
	case "i16":
		v = float64(int16(binary.BigEndian.Uint16(raw)))
	case "u32":
		v = float64(binary.BigEndian.Uint32(raw))
	case "i32":
		v = float64(int32(binary.BigEndian.Uint32(raw)))
	case "f32":
		v = float64(math.Float32frombits(binary.BigEndian.Uint32(raw)))
	case "u64":
		v = float64(binary.BigEndian.Uint64(raw))
	default:
		v = float64(binary.BigEndian.Uint16(raw))
	}
	return v, !math.IsNaN(v) && !math.IsInf(v, 0)
}

type modbusPlace struct {
	table  string
	at     uint16
	kind   string
	factor float64
	power  int // the register with the power of ten, or -1
}

func (p modbusPlace) String() string {
	s := fmt.Sprintf("%s/%d/%s", p.table, p.at, p.kind)
	if p.power >= 0 {
		return s + "/@" + strconv.Itoa(p.power)
	}
	if p.factor != 1 {
		s += "/" + strconv.FormatFloat(p.factor, 'g', -1, 64)
	}
	return s
}

func parseModbus(field string) (p modbusPlace, err error) {
	parts := strings.Split(field, "/")
	if len(parts) < 3 || len(parts) > 4 || modbusTables[parts[0]] == 0 || modbusKinds[parts[2]] == 0 || (modbusTables[parts[0]] <= 2) != (parts[2] == "bit") {
		return p, ErrOddModbus
	}
	at, err := strconv.ParseUint(parts[1], 10, 16)
	p = modbusPlace{parts[0], uint16(at), parts[2], 1, -1}
	if err != nil {
		return p, ErrOddModbus
	}
	if len(parts) == 4 {
		if power, ok := strings.CutPrefix(parts[3], "@"); ok {
			n, err := strconv.ParseUint(power, 10, 16)
			if err != nil {
				return p, ErrOddModbus
			}
			p.power = int(n)
		} else if p.factor, err = strconv.ParseFloat(parts[3], 64); err != nil || p.factor == 0 || math.IsNaN(p.factor) || math.IsInf(p.factor, 0) {
			return p, ErrOddModbus
		}
	}
	return p, nil
}

// ModbusField says whether a sensor may keep this path and field.
func ModbusField(path, field string) bool {
	unit, ok := strings.CutPrefix(path, modbusPrefix)
	_, err := strconv.ParseUint(unit, 10, 8)
	_, odd := parseModbus(field)
	return ok && err == nil && odd == nil
}

func (u *modbusUnit) number(p modbusPlace) (float64, error) {
	raw, err := u.read(p.table, p.at, modbusKinds[p.kind])
	if err != nil {
		return 0, err
	}
	if p.power >= 0 {
		tens, err := u.read(p.table, uint16(p.power), 1)
		if err != nil {
			return 0, err
		}
		n := int16(binary.BigEndian.Uint16(tens))
		none := p.kind == "i16" && raw[0] == 0x80 && raw[1] == 0 || p.kind == "u16" && raw[0] == 0xff && raw[1] == 0xff
		if none || n < -10 || n > 10 { // SunSpec's words for: not here
			return 0, errors.New("modbus: the device doesn't know this one")
		}
		p.factor = math.Pow10(int(n))
	}
	v, ok := modbusValue(raw, p.kind)
	if !ok {
		return 0, errors.New("modbus: the device doesn't know this one")
	}
	return trim(v*p.factor, p.kind), nil
}

// trim takes off what counting in twos adds: 230.10000000000002.
func trim(v float64, kind string) float64 {
	digits := 12
	if strings.HasPrefix(kind, "f32") {
		digits = 7
	}
	v, _ = strconv.ParseFloat(strconv.FormatFloat(v, 'g', digits, 64), 64)
	return v
}

func modbusNumber(ctx context.Context, address, unit, field string) (v float64, err error) {
	p, err := parseModbus(field)
	if err != nil {
		return 0, err
	}
	err = withModbus(ctx, address, unit, false, func(u *modbusUnit) error {
		v, err = u.number(p)
		return err
	})
	return v, err
}

/* ---------- finding what there is ---------- */

type modbusPoint struct{ field, measures, unit string }

// Meters that say what they measure in the same place on every one of them. They have no name to ask for, so one is known by
// a voltage and a frequency that fit. The registers come from the makers' manuals.
var modbusMeters = []struct {
	volts, hertz string
	points       []modbusPoint
}{
	{"input/0/f32", "input/70/f32", []modbusPoint{ // Eastron SDM
		{"input/52/f32", "power", "W"}, {"input/72/f32", "energy", "kWh"}, {"input/74/f32", "energyOut", "kWh"}, {"input/0/f32", "voltage1", "V"}, {"input/2/f32", "voltage2", "V"}, {"input/4/f32", "voltage3", "V"},
		{"input/6/f32", "current1", "A"}, {"input/8/f32", "current2", "A"}, {"input/10/f32", "current3", "A"}, {"input/70/f32", "frequency", "Hz"}}},
	{"holding/8198/f32/0.1", "holding/8260/f32/0.01", []modbusPoint{ // Chint DTSU666
		{"holding/8210/f32/0.1", "power", "W"}, {"holding/4126/f32", "energy", "kWh"}, {"holding/4136/f32", "energyOut", "kWh"}, {"holding/8198/f32/0.1", "voltage1", "V"}, {"holding/8200/f32/0.1", "voltage2", "V"}, {"holding/8202/f32/0.1", "voltage3", "V"},
		{"holding/8204/f32/0.001", "current1", "A"}, {"holding/8206/f32/0.001", "current2", "A"}, {"holding/8208/f32/0.001", "current3", "A"}, {"holding/8260/f32/0.01", "frequency", "Hz"}}},
	{"holding/23296/u32/0.1", "holding/23340/u16/0.01", []modbusPoint{ // ABB A and B
		{"holding/23316/i32/0.01", "power", "W"}, {"holding/20480/u64/0.01", "energy", "kWh"}, {"holding/20484/u64/0.01", "energyOut", "kWh"}, {"holding/23296/u32/0.1", "voltage1", "V"}, {"holding/23298/u32/0.1", "voltage2", "V"}, {"holding/23300/u32/0.1", "voltage3", "V"},
		{"holding/23308/u32/0.01", "current1", "A"}, {"holding/23310/u32/0.01", "current2", "A"}, {"holding/23312/u32/0.01", "current3", "A"}, {"holding/23340/u16/0.01", "frequency", "Hz"}}},
	{"holding/14/f32", "holding/20/f32", []modbusPoint{ // Orno WE-516 and WE-517
		{"holding/28/f32/1000", "power", "W"}, {"holding/264/f32", "energy", "kWh"}, {"holding/272/f32", "energyOut", "kWh"}, {"holding/14/f32", "voltage1", "V"}, {"holding/16/f32", "voltage2", "V"}, {"holding/18/f32", "voltage3", "V"},
		{"holding/22/f32", "current1", "A"}, {"holding/24/f32", "current2", "A"}, {"holding/26/f32", "current3", "A"}, {"holding/20/f32", "frequency", "Hz"}}},
}

type sunPoint struct {
	at, power      int // from the start of the model; power -1: a float without one
	kind           string
	measures, unit string
}

// sunSpec models that inverters, meters and batteries of many makers have in common. The offsets are from github.com/sunspec/models.
func sunSpecPoints(model uint16) []sunPoint {
	switch model {
	case 101, 102, 103:
		return []sunPoint{{at: 14, power: 15, kind: "i16", measures: "power", unit: "W"}, {at: 24, power: 26, kind: "u32", measures: "energyOut", unit: "Wh"}, {at: 33, power: 37, kind: "i16", measures: "temperature", unit: "°C"}, {at: 10, power: 13, kind: "u16", measures: "voltage1", unit: "V"}, {at: 2, power: 6, kind: "u16", measures: "current", unit: "A"}, {at: 16, power: 17, kind: "u16", measures: "frequency", unit: "Hz"}}
	case 111, 112, 113:
		return []sunPoint{{at: 22, power: -1, kind: "f32", measures: "power", unit: "W"}, {at: 32, power: -1, kind: "f32", measures: "energyOut", unit: "Wh"}, {at: 40, power: -1, kind: "f32", measures: "temperature", unit: "°C"}, {at: 16, power: -1, kind: "f32", measures: "voltage1", unit: "V"}, {at: 2, power: -1, kind: "f32", measures: "current", unit: "A"}, {at: 24, power: -1, kind: "f32", measures: "frequency", unit: "Hz"}}
	case 201, 202, 203, 204:
		return []sunPoint{{at: 18, power: 22, kind: "i16", measures: "power", unit: "W"}, {at: 46, power: 54, kind: "u32", measures: "energy", unit: "Wh"}, {at: 38, power: 54, kind: "u32", measures: "energyOut", unit: "Wh"}, {at: 8, power: 15, kind: "i16", measures: "voltage1", unit: "V"}, {at: 2, power: 6, kind: "i16", measures: "current", unit: "A"}, {at: 16, power: 17, kind: "i16", measures: "frequency", unit: "Hz"}}
	case 802:
		return []sunPoint{{at: 11, power: 56, kind: "u16", measures: "battery", unit: "%"}, {at: 13, power: 58, kind: "u16", measures: "health", unit: "%"}, {at: 47, power: 63, kind: "i16", measures: "power", unit: "W"}}
	}
	return nil
}

func (u *modbusUnit) sunSpec() (list []Number) {
	for _, start := range []uint16{40000, 0, 50000} {
		if raw, err := u.read("holding", start, 2); err != nil || string(raw) != "SunS" {
			if err != nil && !errors.As(err, new(modbusNo)) {
				return nil
			}
			continue
		}
		at := int(start) + 2
		for range 40 {
			head, err := u.read("holding", uint16(at), 2)
			if err != nil {
				break
			}
			model, size := binary.BigEndian.Uint16(head), int(binary.BigEndian.Uint16(head[2:]))
			if model == 0xffff || at+size+4 > 1<<16 {
				break
			}
			for _, x := range sunSpecPoints(model) {
				if x.at+int(modbusKinds[x.kind]) > size+2 || x.power >= size+2 {
					continue
				}
				p := modbusPlace{"holding", uint16(at + x.at), x.kind, 1, -1}
				if x.power >= 0 {
					p.power = at + x.power
				}
				if v, err := u.number(p); err == nil {
					list = append(list, Number{Field: p.String(), Value: v, Measures: x.measures, Unit: x.unit})
				}
			}
			at += size + 2
		}
		return list
	}
	return nil
}

func (u *modbusUnit) meter() (list []Number) {
	value := func(field string) (float64, error) {
		p, err := parseModbus(field)
		if err != nil {
			return 0, err
		}
		return u.number(p)
	}
	for _, m := range modbusMeters {
		volts, err := value(m.volts)
		if err != nil || volts < 80 || volts > 500 {
			continue
		}
		if hertz, err := value(m.hertz); err != nil || hertz < 45 || hertz > 65 {
			continue
		}
		for _, x := range m.points {
			if v, err := value(x.field); err == nil {
				list = append(list, Number{Field: x.field, Value: v, Measures: x.measures, Unit: x.unit})
			}
		}
		return list
	}
	return nil
}

// registerOf finds the table and the register that people mean. A number from 10001 on is meant as in most manuals, where its
// first digit is the table, unless the table is given.
func registerOf(table, digits string) (string, int, error) {
	n, err := strconv.Atoi(digits)
	if table == "" {
		table = "holding"
		for _, x := range []struct {
			from, to int
			table    string
		}{{10001, 19999, "discrete"}, {30001, 39999, "input"}, {40001, 49999, "holding"}, {300001, 365536, "input"}, {400001, 465536, "holding"}} {
			if n >= x.from && n <= x.to {
				table, n = x.table, n-x.from
				break
			}
		}
	}
	if err != nil || modbusTables[table] == 0 || n < 0 || n >= 1<<16 {
		return "", 0, ErrOddModbus
	}
	return table, n, nil
}

// register gives everything that one register can mean, so that people choose the one that their device shows.
func (u *modbusUnit) register(table string, n int) (list []Number, err error) {
	raw := []byte(nil)
	for _, count := range []int{4, 2, 1} { // the last ones of a device have nothing behind them
		if modbusTables[table] <= 2 {
			count = 1
		}
		if n+count > 1<<16 {
			continue
		}
		if raw, err = u.read(table, uint16(n), uint16(count)); err == nil || !errors.As(err, new(modbusNo)) {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	kinds := []string{"u16", "i16", "f32", "f32s", "i32", "u32", "i32s", "u32s", "u64"}
	if modbusTables[table] <= 2 {
		kinds = []string{"bit"}
	}
	for _, kind := range kinds {
		if int(modbusKinds[kind])*2 > len(raw) {
			continue
		}
		v, ok := modbusValue(raw, kind)
		if size := math.Abs(v); !ok || strings.HasPrefix(kind, "f32") && (size < 1e-4 || size > 1e9) {
			continue // what makes no sense as a measured float
		}
		if kind[0] == 'i' && slices.ContainsFunc(list, func(x Number) bool { return x.Value == v }) || kind == "u32" && raw[0] < 0x80 || kind == "u32s" && raw[2] < 0x80 {
			continue // the same with or without a sign
		}
		list = append(list, Number{Field: modbusPlace{table, uint16(n), kind, 1, -1}.String(), Value: trim(v, kind)})
	}
	return list, nil
}

// modbusNumbers lists what a unit tells: 1 for what is found by itself, 1/holding/100 or 1/40101 for a register.
func modbusNumbers(ctx context.Context, address, path string) (list []Number, err error) {
	unit, rest, one := strings.Cut(path, "/")
	table, digits, given := strings.Cut(rest, "/")
	if !given {
		table, digits = "", rest
	}
	n := 0
	if one {
		if table, n, err = registerOf(table, digits); err != nil {
			return nil, err
		}
	}
	err = withModbus(ctx, address, unit, true, func(u *modbusUnit) error {
		if one {
			list, err = u.register(table, n)
			return err
		}
		if _, err := u.read("holding", 0, 1); err != nil && !errors.As(err, new(modbusNo)) { // does it answer at all?
			return err
		}
		if list = u.sunSpec(); len(list) == 0 {
			list = u.meter()
		}
		return nil
	})
	for i := range list {
		list[i].Path = modbusPrefix + unit
	}
	return list, err
}
