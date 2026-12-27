package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDahua is the port of the maker's apps on a camera with two recordings, one right after the other.
type fakeDahua struct {
	t        *testing.T
	password string
	texts    bool
	files    [2][2]time.Time // the camera's own time
	noPlace  bool            // its list does not say where on the card a recording is
	video    []byte

	mu     sync.Mutex
	logins int
	played []string
	screen map[uint32]*dahuaConn // the second connections
}

func (f *fakeDahua) start() {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		f.t.Fatal(err)
	}
	old := dahuaPort
	_, dahuaPort, _ = net.SplitHostPort(l.Addr().String())
	f.t.Cleanup(func() { l.Close(); dahuaPort = old })
	f.screen = map[uint32]*dahuaConn{}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go f.talk(&dahuaConn{Conn: conn, in: bufio.NewReader(conn)})
		}
	}()
}

func (f *fakeDahua) talk(d *dahuaConn) {
	const session = 77
	show := func(what string) {
		f.mu.Lock()
		f.played = append(f.played, what)
		video := f.screen[session]
		f.mu.Unlock()
		for part := f.video; len(part) > 0; part = part[min(len(part), 1000):] { // pictures don't end where packets do
			video.send(dahuaHead{0: dahuaPlayed}, part[:min(len(part), 1000)])
		}
		video.send(dahuaHead{0: dahuaPlayed}, nil)
	}
	for {
		head, body, err := d.next()
		if err != nil {
			return
		}
		switch head[0] {
		case dahuaLogin:
			if len(body) == 0 {
				d.send(dahuaHead{0: 0xb0, 8: 1}, []byte("Realm:Login to X\r\nRandom:123\r\n\r\n"))
				continue
			}
			f.mu.Lock()
			f.logins++
			f.mu.Unlock()
			answer := dahuaHead{0: 0xb0, 8: 1}
			if string(body) == dahuaPassword(camera{Username: "admin", Password: f.password}, "Login to X", "123") {
				answer = dahuaHead{0: 0xb0, 9: 8, 10: 1, 16: session}
				if f.texts {
					answer[3] = 0x60
				}
			}
			d.send(answer, nil)
		case dahuaJSON:
			var q struct {
				ID      int
				Method  string
				Session uint32
				Object  int
				Params  struct{ Condition map[string]any }
			}
			json.Unmarshal(body, &q)
			if q.Session != session || strings.HasPrefix(q.Method, "mediaFileFind.") != (q.Object == 9) && q.Method != "mediaFileFind.factory.create" {
				f.t.Errorf("asked %s", body)
			}
			answer := `"result":true`
			switch q.Method {
			case "global.getCurrentTime":
				if answer = `"result":false`; f.texts {
					answer = `"result":true,"params":{"time":"` + time.Now().UTC().Add(7*time.Hour+500*time.Millisecond).Format(imouTime) + `"}`
				}
			case "mediaFileFind.factory.create":
				answer = `"result":9`
			case "mediaFileFind.findFile":
				if q.Params.Condition["Channel"] != 0.0 {
					f.t.Errorf("searched %s", body)
				}
			case "mediaFileFind.findNextFile":
				var infos []string
				for i, x := range f.files {
					infos = append(infos, fmt.Sprintf(`{"Channel":0,"StartTime":"%s","EndTime":"%s","Disk":0,"Cluster":%d,"Partition":0,"Events":[%s]}`,
						x[0].Format(imouTime), x[1].Format(imouTime), 40+i, []string{``, `"VideoMotion"`}[i]))
				}
				if f.noPlace {
					infos[1] = strings.Replace(infos[1], `"Cluster":41,`, "", 1)
				}
				answer += `,"params":{"found":2,"infos":[` + strings.Join(infos, ",") + `]}`
			}
			whole := fmt.Appendf(nil, `{%s,"id":%d,"session":77}`+"\n\x00", answer, q.ID)
			d.send(dahuaHead{0: dahuaJSON, 8: 200}, []byte(`{"method":"client.notify"}`))
			part := dahuaHead{0: dahuaJSON}
			binary.LittleEndian.PutUint32(part[8:], uint32(q.ID))
			binary.LittleEndian.PutUint32(part[16:], uint32(len(whole)))
			d.send(part, whole[:10])
			d.send(part, whole[10:])
		case dahuaText:
			said := dahuaLines(body)
			answer := "TransactionID:" + said["TransactionID"] + "\r\nFaultCode:OK\r\n"
			name := strings.TrimPrefix(said["ParameterName"], "Dahua.Device.Network.")
			switch {
			case said["Method"] == "AddObject":
				answer += "ConnectionID:5\r\n"
			case name == "ControlConnection.AckSubChannel" && said["SessionID"] == "77" && said["ConnectionID"] == "5":
				f.mu.Lock()
				f.screen[session] = d
				f.mu.Unlock()
			}
			d.send(dahuaHead{0: dahuaText}, []byte(answer+"\r\n"))
			if name == "PlayBack.General" {
				show(fmt.Sprint(said["channel"], " ", said["ClusterNo"], " ", said["StartTime"], " ", said["EndTime"]))
			}
		case dahuaBind:
			f.mu.Lock()
			f.screen[binary.LittleEndian.Uint32(head[8:])] = d
			f.mu.Unlock()
			d.send(head, nil)
		case dahuaPlay:
			end := binary.LittleEndian.Uint32(head[28:])
			show(fmt.Sprintf("%d %d %d&%d&%d&%d&%d&%d %d&%d&%d&%d&%d&%d", head[8], binary.LittleEndian.Uint32(head[17:]), binary.LittleEndian.Uint16(head[9:]), head[11], head[12], head[13], head[14], head[15],
				2000+end>>26, end>>22&15, end>>17&31, end>>12&31, end>>6&63, end&63))
		}
	}
}

// localClock makes a fake camera also tell its own time, 7 hours ahead.
func localClock(w io.Writer, body string) bool {
	if !strings.Contains(body, "GetSystemDateAndTime") {
		return false
	}
	for time.Now().Nanosecond() > 2e8 { // its clock has whole seconds
		time.Sleep(10 * time.Millisecond)
	}
	part := func(name string, t time.Time) string {
		return fmt.Sprintf(`<tt:%s><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:%s>`,
			name, t.Hour(), t.Minute(), t.Second(), t.Year(), t.Month(), t.Day(), name)
	}
	now := time.Now().UTC()
	return soapAnswer(w, "GetSystemDateAndTime", `<x:SystemDateAndTime>`+part("UTCDateTime", now)+part("LocalDateTime", now.Add(7*time.Hour))+`</x:SystemDateAndTime>`)
}

func TestRecordingsFromTheAppPort(t *testing.T) {
	from := time.Date(2026, 12, 20, 1, 0, 0, 0, time.UTC) // 8 in the morning there
	wall := func(minutes int) time.Time { return from.Add(7*time.Hour + time.Duration(minutes)*time.Minute) }
	for _, texts := range []bool{true, false} {
		t.Run(fmt.Sprint("by text ", texts), func(t *testing.T) {
			port := &fakeDahua{t: t, password: "s3cret&", texts: texts, files: [2][2]time.Time{{wall(0), wall(30)}, {wall(30), wall(60)}}, video: bytes.Repeat([]byte("DHAV"), 700)}
			port.start()
			f := newFakeCamera(t, "LC")
			f.clock = 0
			f.extra = func(w http.ResponseWriter, r *http.Request, body string) bool {
				return !texts && localClock(w, body) || strings.Contains(body, "<GetStreamUri") &&
					soapAnswer(w, "GetStreamUri", `<x:MediaUri><tt:Uri>rtsp://127.0.0.1:554/cam/realmonitor?channel=1&amp;subtype=0</tt:Uri></x:MediaUri>`)
			}
			list, err := mustOpen(t, f.camera()).recordings(t.Context(), from, from.Add(2*time.Hour))
			if err != nil || len(list) != 2 || list[0].Start != from.Unix() || list[1].End != from.Add(time.Hour).Unix() || list[0].Event || !list[1].Event {
				t.Fatalf("%s, %v", short(list), err)
			}
			addr, err := list[0].play(t.Context(), from.Add(10*time.Minute))
			if err != nil {
				t.Fatal(err)
			}
			player, err := net.Dial("tcp", strings.TrimPrefix(addr, "tcp://"))
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(player)
			if err != nil || !bytes.Equal(got, bytes.Repeat(port.video, 2)) {
				t.Errorf("played %d bytes, %v", len(got), err)
			}
			port.mu.Lock()
			defer port.mu.Unlock()
			if want := "1 40 2026&12&20&8&10&0 2026&12&20&8&30&0, 1 41 2026&12&20&8&30&0 2026&12&20&9&0&0"; strings.Join(port.played, ", ") != want {
				t.Errorf("asked to play %q", port.played)
			}
		})
	}
}

func TestClockOfACameraThatTellsOnlyUTC(t *testing.T) {
	_, zone := time.Now().Zone()
	want := time.Duration(zone)*time.Second - 3*time.Hour // the fake camera is 3 hours behind
	if got, err := mustOpen(t, newFakeCamera(t, "LC").camera()).wallAhead(t.Context()); err != nil || (got-want).Abs() > 2*time.Second {
		t.Errorf("%v instead of %v, %v", got, want, err)
	}
}

// A wrong value is said to have restarted a recorder, so without the right one nothing may be played.
func TestAppPortPlaysNothingWithoutItsPlace(t *testing.T) {
	port := &fakeDahua{t: t, password: "s3cret", texts: true, noPlace: true}
	port.start()
	d, err := openDahua(t.Context(), "127.0.0.1", camera{ID: "cam", Username: "admin", Password: "s3cret"})
	if err != nil {
		t.Fatal(err)
	}
	if list, err := d.files(0, time.Now().Add(-time.Hour), time.Now()); err == nil {
		t.Errorf("listed %v", list)
	}
}

// Cameras lock after wrong passwords.
func TestAppPortTriesAPasswordOnce(t *testing.T) {
	port := &fakeDahua{t: t, password: "another"}
	port.start()
	cam := camera{ID: "locked", Username: "admin", Password: "s3cret"}
	t.Cleanup(func() { vendorRefused.Delete(refusedPort(cam)) })
	for range 3 {
		if _, err := openDahua(t.Context(), "127.0.0.1", cam); !errors.Is(err, errCameraAuth) {
			t.Errorf("logged in: %v", err)
		}
	}
	port.mu.Lock()
	defer port.mu.Unlock()
	if port.logins != 1 {
		t.Errorf("tried %d times", port.logins)
	}
}

func TestDahuaVideoPlays(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	raw, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=15", "-t", "8", "-pix_fmt", "yuv420p",
		"-c:v", "libx264", "-bf", "0", "-g", "15", "-x264-params", "repeat-headers=1:aud=1:slices=1", "-f", "h264", "pipe:1").Output()
	if err != nil {
		t.Fatal(err)
	}
	var video []byte
	began := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	mark := []byte{0, 0, 0, 1, 9} // what each picture begins with
	for i, picture := range bytes.Split(raw, mark)[1:] {
		at := began.Add(time.Duration(i) * time.Second / 15)
		kind := byte(0xfc)
		if i%15 == 0 {
			kind = 0xfd
		}
		size := uint32(24 + 4 + len(mark) + len(picture) + 8)
		frame := append([]byte("DHAV"), kind, 0, 0, 0)
		frame = binary.LittleEndian.AppendUint32(frame, uint32(i))
		frame = binary.LittleEndian.AppendUint32(frame, size)
		frame = binary.LittleEndian.AppendUint32(frame, dahuaClock(at))
		frame = binary.LittleEndian.AppendUint16(frame, uint16(at.Sub(began).Milliseconds()))
		frame = append(frame, 4, 0, 0x81, 0, 2, 15) // H.264, 15 pictures a second
		frame = append(append(frame, mark...), picture...)
		video = binary.LittleEndian.AppendUint32(append(append(video, frame...), "dhav"...), size)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		if conn, err := l.Accept(); err == nil {
			conn.Write(video)
			conn.Close()
		}
	}()
	s := &stream{ready: make(chan struct{}), tally: &tally{}, began: time.Now().Add(-time.Hour)}
	ended := make(chan error, 1)
	go func() { ended <- s.read(t.Context(), false, "tcp://"+l.Addr().String()) }()
	select {
	case <-s.ready:
	case err := <-ended:
		t.Fatalf("ended: %v", err)
	case <-time.After(15 * time.Second):
		t.Fatal("no picture")
	}
	time.Sleep(3 * time.Second)
	if s.now.keyframe() == nil {
		t.Error("no picture to show at once")
	}
	select {
	case err := <-ended:
		t.Errorf("8 s of video were over after 3: %v", err)
	default:
	}
}
