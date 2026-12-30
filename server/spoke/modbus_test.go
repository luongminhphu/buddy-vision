package spoke

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeModbus is a machine with these registers in each table, by its function. It refuses what it doesn't have.
type fakeModbus struct {
	tables map[byte]map[int]uint16
	asked  atomic.Int64
	wrote  atomic.Bool
	mute   atomic.Bool
}

func (f *fakeModbus) float(table byte, at int, v float32) {
	n := math.Float32bits(v)
	f.set(table, at, uint16(n>>16), uint16(n))
}

func (f *fakeModbus) set(table byte, at int, values ...uint16) {
	if f.tables == nil {
		f.tables = map[byte]map[int]uint16{}
	}
	if f.tables[table] == nil {
		f.tables[table] = map[int]uint16{}
	}
	for i, v := range values {
		f.tables[table][at+i] = v
	}
}

func (f *fakeModbus) start(t *testing.T) (address string) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	onLoopback(t)
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				for {
					ask := make([]byte, 12)
					if _, err := io.ReadFull(conn, ask); err != nil {
						return
					}
					f.asked.Add(1)
					if f.mute.Load() {
						continue
					}
					do, from, count := ask[7], int(binary.BigEndian.Uint16(ask[8:])), int(binary.BigEndian.Uint16(ask[10:]))
					if do > 4 {
						f.wrote.Store(true)
					}
					var data []byte
					bits := make([]byte, (count+7)/8)
					for i := range count {
						v, ok := f.tables[do][from+i]
						if !ok {
							data = nil
							break
						}
						bits[i/8] |= byte(v) << (i % 8)
						data = binary.BigEndian.AppendUint16(data, v)
					}
					if data != nil && do <= 2 {
						data = bits
					}
					body := append([]byte{ask[6], do, byte(len(data))}, data...)
					if data == nil {
						body = []byte{ask[6], do | 0x80, 2}
					}
					late := []byte{0xff, 0xff, 0, 0, 0, 3, ask[6], do | 0x80, 6} // of an older question: to be passed over
					conn.Write(append(late, append([]byte{ask[0], ask[1], 0, 0, 0, byte(len(body))}, body...)...))
				}
			}()
		}
	}()
	return l.Addr().String()
}

func TestModbusMeters(t *testing.T) {
	var f fakeModbus
	at := f.start(t)
	f.set(3, 0, 0)
	if got, err := Numbers(t.Context(), at, "modbus:1"); err != nil || len(got) != 0 {
		t.Error("an unknown one:", got, err)
	}
	f.float(4, 0, 231.5)
	f.float(4, 70, 50.02)
	f.float(4, 52, -1200)
	f.float(4, 72, 4321.25)
	got, err := Numbers(t.Context(), at, "modbus:1")
	if err != nil || len(got) != 4 || got[0] != (Number{"modbus:1", "input/52/f32", -1200, "power", "W"}) || got[1].Value != 4321.25 || got[1].Unit != "kWh" {
		t.Fatal(got, err)
	}
	if v, err := number(t.Context(), at, got[0].Path, got[0].Field); v != -1200 || err != nil {
		t.Error(v, err)
	}
	s, zero := Station{Table: func() map[string]string { return nil }}, 0.0
	raw, _ := json.Marshal(Setup{Sensors: []Sensor{{ID: 5, Kind: "number", Address: at, Path: got[0].Path, Field: got[0].Field, Low: &zero}}})
	if err := s.Set(raw); err != nil {
		t.Fatal(err)
	}
	if s.Look(t.Context(), time.Now()); len(s.kept) != 1 || s.kept[0].State != "low" || *s.kept[0].Value != -1200 {
		t.Errorf("%+v", s.kept)
	}
	for _, m := range modbusMeters { // what is written down here can be read
		for _, x := range m.points {
			if !ModbusField("modbus:1", x.field) {
				t.Error(x)
			}
		}
	}
	if f.wrote.Load() {
		t.Error("it wrote")
	}
}

func TestModbusSunSpec(t *testing.T) {
	var f fakeModbus
	at := f.start(t)
	f.set(3, 40000, 0x5375, 0x6e53, 1, 66)
	f.set(3, 40004, make([]uint16, 66)...)
	inverter := make([]uint16, 52)
	inverter[0], inverter[1] = 103, 50
	inverter[14], inverter[15] = 5123, 0xffff // 512.3 W
	inverter[24], inverter[25], inverter[26] = 1, 0, 1
	inverter[33], inverter[37] = 0x8000, 0 // no thermometer
	inverter[16], inverter[17] = 5001, 0xfffe
	f.set(3, 40070, inverter...)
	f.set(3, 40122, 802, 62)
	battery := make([]uint16, 62)
	battery[9], battery[54] = 87, 0
	f.set(3, 40124, battery...)
	f.set(3, 40186, 0xffff, 0)
	got, err := Numbers(t.Context(), at, "modbus:126")
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]float64{}
	for _, n := range got {
		have[n.Measures] += n.Value
		if v, err := number(t.Context(), at, n.Path, n.Field); v != n.Value || err != nil {
			t.Error(n, v, err)
		}
	}
	if _, ok := have["temperature"]; ok || have["power"] != 512.3 || have["energyOut"] != 655360 || have["frequency"] != 50.01 || have["battery"] != 87 {
		t.Error(got)
	}
}

func TestModbusRegister(t *testing.T) {
	var f fakeModbus
	at := f.start(t)
	f.set(3, 100, 0xfff6, 0x4366, 0x8000)
	f.set(4, 100, 2301)
	f.set(2, 5, 1)
	fields := func(path string) string {
		got, err := Numbers(t.Context(), at, "modbus:3"+path)
		if err != nil {
			return err.Error()
		}
		var s []string
		for _, n := range got {
			s = append(s, n.Field+"="+strconv.FormatFloat(n.Value, 'f', -1, 64))
		}
		return strings.Join(s, " ")
	}
	for path, want := range map[string]string{
		"/holding/100": "holding/100/u16=65526 holding/100/i16=-10 holding/100/f32s=230.9998 holding/100/i32=-638106 holding/100/u32=4294329190 holding/100/i32s=1130823670",
		"/40102":       "holding/101/u16=17254 holding/101/f32=230.5 holding/101/i32=1130790912 holding/101/f32s=0",
		"/30101":       "input/100/u16=2301",
		"/10006":       "discrete/5/bit=1",
		"/input/7":     "modbus: refused with 2",
		"/70000":       ErrOddModbus.Error(),
		"/motor/1":     ErrOddModbus.Error(),
		"/x":           ErrOddModbus.Error(),
	} {
		if got := fields(path); got != want && path != "/40102" || path == "/40102" && !strings.Contains(got, "holding/101/f32=230.5") {
			t.Errorf("%s: %s", path, got)
		}
	}
	if v, err := number(t.Context(), at, "modbus:3", "input/100/u16/0.1"); v != 230.1 || err != nil {
		t.Error(v, err)
	}
	for _, wrong := range [][2]string{{"modbus:256", "input/1/u16"}, {"modbus:1", "input/1/bit"}, {"modbus:1", "coil/1/u16"}, {"modbus:1", "input/65536/u16"}, {"modbus:1", "input/1/u16/0"}, {"modbus:1", "input/1/u16/NaN"}, {"modbus:1", "input/1/u16/1/2"}, {"/x", "input/1/u16"}} {
		if ModbusField(wrong[0], wrong[1]) {
			t.Error("kept", wrong)
		}
	}
	for _, far := range []string{"8.8.8.8", "127.0.0.9:502", "example.com"} {
		if _, err := Numbers(t.Context(), far, "modbus:1"); err == nil {
			t.Error("asked", far)
		}
	}
}

// A unit that is silent holds up the others once, not every time.
func TestModbusSilent(t *testing.T) {
	var f fakeModbus
	at := f.start(t)
	f.set(3, 0, 7)
	f.mute.Store(true)
	begin := time.Now()
	for range 5 {
		if _, err := number(t.Context(), at, "modbus:9", "holding/0/u16"); err == nil {
			t.Fatal("a number from nobody")
		}
	}
	if took := time.Since(begin); took > modbusWait+time.Second || f.asked.Load() != 1 {
		t.Error(took, f.asked.Load())
	}
	f.mute.Store(false)
	if v, err := number(t.Context(), at, "modbus:8", "holding/0/u16"); v != 7 || err != nil {
		t.Error("the unit beside it:", v, err)
	}
	if _, err := Numbers(t.Context(), at, "modbus:9/holding/0"); err != nil { // an admin who asks is not told to wait
		t.Error(err)
	}
	if v, err := number(t.Context(), at, "modbus:9", "holding/0/u16"); v != 7 || err != nil {
		t.Error("it is back:", v, err)
	}
}
