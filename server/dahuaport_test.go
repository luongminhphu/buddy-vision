package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDahua is the port of the maker's apps on a camera with two recordings, one right after the other.
type fakeDahua struct {
	t        *testing.T
	password string
	clock    bool            // it tells its time
	files    [2][2]time.Time // the camera's own time

	mu     sync.Mutex
	logins int
}

func (f *fakeDahua) start() {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		f.t.Fatal(err)
	}
	old := dahuaPort
	_, dahuaPort, _ = net.SplitHostPort(l.Addr().String())
	f.t.Cleanup(func() { l.Close(); dahuaPort = old })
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
				if answer = `"result":false`; f.clock {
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
					infos = append(infos, fmt.Sprintf(`{"Channel":0,"StartTime":"%s","EndTime":"%s","FilePath":"/mnt/sd/%d[M][0@0][0].dav","Events":[%s]}`,
						x[0].Format(imouTime), x[1].Format(imouTime), i, []string{``, `"VideoMotion"`}[i]))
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
	for _, clock := range []bool{true, false} {
		t.Run(fmt.Sprint("clock ", clock), func(t *testing.T) {
			device, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer device.Close()
			port := &fakeDahua{t: t, password: "s3cret&", clock: clock, files: [2][2]time.Time{{wall(0), wall(30)}, {wall(30), wall(60)}}}
			port.start()
			f := newFakeCamera(t, "LC")
			f.clock = 0
			f.extra = func(w http.ResponseWriter, r *http.Request, body string) bool {
				return !clock && localClock(w, body) || strings.Contains(body, "<GetStreamUri") &&
					soapAnswer(w, "GetStreamUri", `<x:MediaUri><tt:Uri>rtsp://`+device.Addr().String()+`/cam/realmonitor?channel=1&amp;subtype=0</tt:Uri></x:MediaUri>`)
			}
			list, err := mustOpen(t, f.camera()).recordings(t.Context(), from, from.Add(2*time.Hour))
			if err != nil || len(list) != 2 || list[0].Start != from.Unix() || list[1].End != from.Add(time.Hour).Unix() || list[0].Event || !list[1].Event {
				t.Fatalf("%s, %v", short(list), err)
			}
			for _, x := range []struct {
				after      time.Duration
				path, want string
			}{
				{10 * time.Minute, "/mnt/sd/0[M][0@0][0].dav", "600.000"},
				{30*time.Minute - time.Second, "/mnt/sd/1[M][0@0][0].dav", "0.000"}, // where the player stands when the first file ends
			} {
				addr, err := list[0].play(t.Context(), from.Add(x.after))
				u, _ := url.Parse(addr)
				if err != nil || !strings.HasSuffix(addr, x.path) || u.User.Username() != "admin" {
					t.Fatalf("plays %s, %v", addr, err)
				}
				player, err := net.Dial("tcp", u.Host)
				if err != nil {
					t.Fatal(err)
				}
				io.WriteString(player, "PLAY rtsp://h/x RTSP/1.0\r\nRange: npt=0.000-\r\n\r\n")
				player.(*net.TCPConn).CloseWrite()
				conn, err := device.Accept()
				if err != nil {
					t.Fatal(err)
				}
				if got, _ := io.ReadAll(conn); string(got) != "PLAY rtsp://h/x RTSP/1.0\r\nRange: npt="+x.want+"-\r\n\r\n" {
					t.Errorf("asked %q", got)
				}
			}
		})
	}
}

// Some cameras send nothing more at the end of a file and keep the player waiting.
func TestReplayRelayEnds(t *testing.T) {
	device, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	addr, err := replayAt(t.Context(), "rtsp://"+device.Addr().String()+"/rec", "", 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(addr)
	player, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	player.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(player, "PLAY rtsp://h/x RTSP/1.0\r\n\r\n")
	if _, err := player.Read(make([]byte, 1)); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("still waiting")
	}
}

func TestClockOfACameraThatTellsOnlyUTC(t *testing.T) {
	_, zone := time.Now().Zone()
	want := time.Duration(zone)*time.Second - 3*time.Hour // the fake camera is 3 hours behind
	if got, err := mustOpen(t, newFakeCamera(t, "LC").camera()).wallAhead(t.Context()); err != nil || (got-want).Abs() > 2*time.Second {
		t.Errorf("%v instead of %v, %v", got, want, err)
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
