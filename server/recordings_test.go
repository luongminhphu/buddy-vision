package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func soapAnswer(w io.Writer, op, inner string) bool {
	fmt.Fprintf(w, `<e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope" xmlns:tt="%s" xmlns:x="urn:x"><e:Body><x:%sResponse>%s</x:%sResponse></e:Body></e:Envelope>`, nsSchema, op, inner, op)
	return true
}

func short(list []span) string {
	var out []string
	for _, s := range list {
		out = append(out, fmt.Sprintf("%d-%d %v", s.Start, s.End, s.Event))
	}
	return strings.Join(out, ", ")
}

func TestONVIFRecordings(t *testing.T) {
	f := newFakeCamera(t, "Maker") // its clock is 3 hours slow
	from := time.Now().Add(-20 * time.Hour).Truncate(time.Second)
	until := from.Add(10 * time.Hour)
	stamp := func(after time.Duration) string { return from.Add(after + f.clock).UTC().Format(time.RFC3339) }
	history := true
	f.extra = func(w http.ResponseWriter, r *http.Request, body string) bool {
		event := func(after time.Duration, track string, on bool) string {
			return fmt.Sprintf(`<tt:Result><tt:RecordingToken>rec1</tt:RecordingToken><tt:TrackToken>%s</tt:TrackToken><tt:Time>%s</tt:Time><tt:Event><Topic>tns1:RecordingHistory/Track/State</Topic><Message><tt:Message><tt:Data><tt:SimpleItem Name="IsDataPresent" Value="%v"/></tt:Data></tt:Message></Message></tt:Event></tt:Result>`, track, stamp(after), on)
		}
		switch {
		case strings.Contains(body, "<GetServices"):
			return soapAnswer(w, "GetServices", `<x:Service><x:Namespace>`+nsSearch+`</x:Namespace><x:XAddr>http://10.9.9.9:`+strings.Split(f.URL, ":")[2]+`/search</x:XAddr></x:Service><x:Service><x:Namespace>`+nsReplay+`</x:Namespace><x:XAddr>http://10.9.9.9:`+strings.Split(f.URL, ":")[2]+`/replay</x:XAddr></x:Service>`)
		case strings.Contains(body, "<FindRecordings"):
			return soapAnswer(w, "FindRecordings", `<x:SearchToken>s1</x:SearchToken>`)
		case strings.Contains(body, "<GetRecordingSearchResults"):
			return soapAnswer(w, "GetRecordingSearchResults", `<x:ResultList><tt:SearchState>Completed</tt:SearchState><tt:RecordingInformation><tt:RecordingToken>rec1</tt:RecordingToken><tt:EarliestRecording>`+stamp(-time.Hour)+`</tt:EarliestRecording><tt:LatestRecording>`+stamp(9*time.Hour)+`</tt:LatestRecording>`+
				`<tt:Track><tt:TrackToken>v</tt:TrackToken><tt:TrackType>Video</tt:TrackType></tt:Track><tt:Track><tt:TrackToken>a</tt:TrackToken><tt:TrackType>Audio</tt:TrackType></tt:Track></tt:RecordingInformation></x:ResultList>`)
		case strings.Contains(body, "<FindEvents"):
			if !history {
				http.Error(w, "no", 500)
				return true
			}
			return soapAnswer(w, "FindEvents", `<x:SearchToken>s2</x:SearchToken>`)
		case strings.Contains(body, "<GetEventSearchResults"):
			f.pulls++
			if f.pulls == 1 { // a slow card answers in parts
				return soapAnswer(w, "GetEventSearchResults", `<x:ResultList><tt:SearchState>Searching</tt:SearchState>`+event(0, "v", true)+`</x:ResultList>`)
			}
			return soapAnswer(w, "GetEventSearchResults", `<x:ResultList><tt:SearchState>Completed</tt:SearchState>`+event(time.Hour, "v", false)+event(90*time.Minute, "a", true)+event(2*time.Hour, "v", true)+`</x:ResultList>`)
		case strings.Contains(body, "<GetReplayUri"):
			return soapAnswer(w, "GetReplayUri", `<x:Uri>rtsp://10.9.9.9:1/replay/rec1</x:Uri>`)
		}
		return false
	}
	c := mustOpen(t, f.camera())
	near := func(got int64, after time.Duration) bool {
		return max(got-from.Add(after).Unix(), from.Add(after).Unix()-got) <= 2
	}
	list, err := c.recordings(t.Context(), from, until)
	list = joinSpans(list, from, until)
	if err != nil || len(list) != 2 || !near(list[0].Start, 0) || !near(list[0].End, time.Hour) || !near(list[1].Start, 2*time.Hour) || !near(list[1].End, 9*time.Hour) {
		t.Fatalf("from %d: %s, %v", from.Unix(), short(list), err)
	}
	addr, err := list[0].play(t.Context(), from)
	if u, _ := url.Parse(addr); err != nil || u.Path != "/replay/rec1" || u.User.String() != "admin:s3cret&" || u.Hostname() != "127.0.0.1" {
		t.Errorf("replay: %s %v", addr, err)
	}
	history = false
	list, err = c.recordings(t.Context(), from, until)
	if err != nil || len(list) != 1 || !near(list[0].Start, 0) || !near(list[0].End, 9*time.Hour) {
		t.Errorf("without a history: %s, %v", short(list), err)
	}
}

func TestReplayRelayAsksForTheTime(t *testing.T) {
	device, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	got := make(chan string)
	go func() {
		conn, _ := device.Accept()
		data, _ := io.ReadAll(conn)
		got <- string(data)
	}()
	at := time.Date(2026, 12, 26, 8, 30, 0, 5e8, time.FixedZone("", 7*3600))
	addr, err := replayAt(t.Context(), "rtsp://u:p@"+device.Addr().String()+"/rec?x=1", at)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(addr)
	player, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	setup, report := "SETUP rtsp://h/rec RTSP/1.0\r\nCSeq: 1\r\nRange: keep\r\n\r\n", "$\x01\x00\x04PLAY"
	io.WriteString(player, setup+report+"PLAY rtsp://h/rec RTSP/1.0\r\nCSeq: 2\r\nRange: npt=0.000-\r\n\r\n")
	player.(*net.TCPConn).CloseWrite()
	want := setup + report + "PLAY rtsp://h/rec RTSP/1.0\r\nCSeq: 2\r\nRequire: onvif-replay\r\nRange: clock=20261226T013000.500Z-\r\n\r\n"
	if s := <-got; s != want {
		t.Errorf("device got %q", s)
	}
}

// Both makers answer in local time, here 7 hours ahead of UTC.
func TestMakerRecordings(t *testing.T) {
	zone := time.FixedZone("", 7*3600)
	// In the middle of a minute: the search may start a second early, and the checks below compare minutes.
	from := time.Now().Add(-10 * time.Hour).Truncate(time.Minute).Add(30 * time.Second)
	until := from.Add(5 * time.Hour)
	near := func(got int64, after time.Duration) bool {
		return max(got-from.Add(after).Unix(), from.Add(after).Unix()-got) <= 2
	}
	check := func(t *testing.T, c *onvifConn, path, query string) {
		t.Helper()
		list, err := c.recordings(t.Context(), from, until)
		list = joinSpans(list, from, until)
		if err != nil || len(list) != 2 || !near(list[0].Start, 0) || !near(list[0].End, 2*time.Hour) || list[0].Event || !near(list[1].Start, 3*time.Hour) || !list[1].Event {
			t.Fatalf("from %d: %s, %v", from.Unix(), short(list), err)
		}
		addr, err := list[1].play(t.Context(), time.Unix(list[1].Start, 0))
		u, _ := url.Parse(addr)
		if err != nil || u.Path != path || !strings.HasPrefix(u.RawQuery, query) || u.User.Username() != "admin" {
			t.Errorf("playback: %s %v", addr, err)
		}
	}
	stream := ""
	answerStream := func(w io.Writer, body string) bool {
		return strings.Contains(body, "<GetStreamUri") && soapAnswer(w, "GetStreamUri", `<x:MediaUri><tt:Uri>`+stream+`</tt:Uri></x:MediaUri>`)
	}

	t.Run("Hikvision", func(t *testing.T) {
		f := newFakeCamera(t, "ANNKE")
		stream = "rtsp://10.9.9.9:554/Streaming/Channels/1601?transportmode=unicast"
		f.extra = func(w http.ResponseWriter, r *http.Request, body string) bool {
			wall := func(after time.Duration) string { return from.Add(after).In(zone).Format("2006-01-02T15:04:05Z") }
			match := func(start, end time.Duration, why string) string {
				return `<matchElement><trackID>1601</trackID><timeSpan><startTime>` + wall(start) + `</startTime><endTime>` + wall(end) + `</endTime></timeSpan><metadataMatches><metadataDescriptor>recordType.meta.hikvision.com/` + why + `</metadataDescriptor></metadataMatches></matchElement>`
			}
			switch {
			case r.URL.Path == "/ISAPI/System/time" && f.digestOK(w, r):
				fmt.Fprintf(w, `<Time xmlns="http://www.hikvision.com/ver20/XMLSchema"><timeMode>NTP</timeMode><localTime>%s</localTime></Time>`, time.Now().In(zone).Format(time.RFC3339))
			case r.URL.Path == "/ISAPI/ContentMgmt/search" && f.digestOK(w, r):
				if !strings.Contains(body, "<trackID>1601</trackID>") || !strings.Contains(body, "<startTime>"+from.In(zone).Format("2006-01-02T15:04")) {
					t.Errorf("search: %s", body)
				}
				if strings.Contains(body, "Postion>0<") {
					fmt.Fprint(w, `<CMSearchResult><responseStatus>true</responseStatus><responseStatusStrg>MORE</responseStatusStrg><matchList>`+match(-time.Hour, time.Hour, "timing")+`</matchList></CMSearchResult>`)
				} else {
					fmt.Fprint(w, `<CMSearchResult><responseStatus>true</responseStatus><responseStatusStrg>OK</responseStatusStrg><matchList>`+match(time.Hour+time.Second, 2*time.Hour, "timing")+match(3*time.Hour, 4*time.Hour, "motion")+`</matchList></CMSearchResult>`)
				}
			case strings.HasPrefix(r.URL.Path, "/ISAPI/"):
			default:
				return answerStream(w, body)
			}
			return true
		}
		check(t, mustOpen(t, f.camera()), "/Streaming/tracks/1601/", "starttime="+from.Add(3*time.Hour).In(zone).Format("20060102T1504"))
	})

	dahua := func(f *fakeCamera, channel string) func(http.ResponseWriter, *http.Request, string) bool {
		return func(w http.ResponseWriter, r *http.Request, body string) bool {
			wall := func(after time.Duration) string { return from.Add(after).In(zone).Format("2006-1-2 15:04:05") }
			if !strings.HasPrefix(r.URL.Path, "/cgi-bin/") {
				return answerStream(w, body)
			}
			if !f.digestOK(w, r) {
				return true
			}
			switch q := r.URL.Query(); q.Get("action") {
			case "getCurrentTime":
				fmt.Fprintf(w, "result = %s\r\n", time.Now().In(zone).Format("2006-1-2 15:04:05"))
			case "factory.create":
				io.WriteString(w, "result=08137\r\n")
			case "findFile":
				if q.Get("object") != "08137" || q.Get("condition.Channel") != channel || !strings.HasPrefix(q.Get("condition.StartTime"), from.In(zone).Format("2006-01-02 15:04")) {
					t.Errorf("search: %s", r.URL)
				}
				io.WriteString(w, "OK\r\n")
			case "findNextFile":
				fmt.Fprintf(w, "found=3\r\nitems[0].Channel=1\r\nitems[0].StartTime=%s\r\nitems[0].EndTime=%s\r\nitems[0].Flags[0]=Timing\r\nitems[1].StartTime=%s\r\nitems[1].EndTime=%s\r\nitems[2].StartTime=%s\r\nitems[2].EndTime=%s\r\nitems[2].Events[0]=VideoMotion\r\n",
					wall(0), wall(time.Hour), wall(time.Hour), wall(2*time.Hour), wall(3*time.Hour), wall(4*time.Hour))
			default:
				io.WriteString(w, "OK")
			}
			return true
		}
	}
	playback := "starttime=" + from.Add(3*time.Hour).In(zone).Format("2006_01_02_15_04")
	t.Run("Dahua", func(t *testing.T) {
		f := newFakeCamera(t, "Dahua")
		stream = "rtsp://10.9.9.9:554/cam/realmonitor?channel=1&amp;subtype=0"
		f.extra = dahua(f, "1")
		check(t, mustOpen(t, f.camera()), "/cam/playback", "channel=1&"+playback)
		if !slices.ContainsFunc(f.paths, func(p string) bool { return strings.Contains(p, "action=destroy") }) {
			t.Error("a finder was left behind")
		}
	})
	t.Run("recorder channel added by its RTSP address", func(t *testing.T) {
		f := newFakeCamera(t, "Dahua")
		f.extra = dahua(f, "4")
		old := rtspWebPort
		rtspWebPort = strings.Split(f.URL, ":")[2]
		defer func() { rtspWebPort = old }()
		cam := f.camera()
		cam.URL = "rtsp://127.0.0.1:554/cam/realmonitor?channel=4&subtype=0"
		c := &onvifConn{cam: cam, rtsp: true, profiles: []profile{{Token: "main", address: withLogin(cam.URL, cam)}}}
		check(t, c, "/cam/playback", "channel=4&"+playback)
	})
}

func TestNoRecordings(t *testing.T) {
	a := testApp(t)
	f := newFakeCamera(t, "Hikvision")
	cam := f.camera()
	cam.ID = "norec"
	a.store.saveCamera(cam)
	a.store.putUser("google", "v@x.vn", viewer)
	u, _ := a.store.signIn("google", "v@x.vn", "v", "v")
	token, _ := a.store.createSession(u.ID)
	p := newPhone(t, a)
	now := time.Now().Unix()
	if status, body := p.api("GET", fmt.Sprintf("/api/cameras/norec/recordings?from=%d&until=%d", now-3600, now), token, nil); status != 400 || !strings.Contains(body, `"no_recordings"`) {
		t.Errorf("plain camera: %d %s", status, body)
	}
	for _, q := range []string{"", "?from=5&until=4", fmt.Sprintf("?from=%d&until=%d", now-26*3600, now)} {
		if status, body := p.api("GET", "/api/cameras/norec/recordings"+q, token, nil); status != 400 || !strings.Contains(body, `"invalid"`) {
			t.Errorf("%q: %d %s", q, status, body)
		}
	}
	if status, _ := p.api("POST", "/api/cameras/norec/playback", token, map[string]int64{"at": now + 100}); status != 400 {
		t.Errorf("played the future: %d", status)
	}

	// The maker's API refuses this account: ask once, then say so without trying again.
	calls := 0
	f.extra = func(w http.ResponseWriter, r *http.Request, body string) bool {
		if strings.HasPrefix(r.URL.Path, "/ISAPI/") {
			calls++
			w.WriteHeader(http.StatusUnauthorized)
			return true
		}
		return strings.Contains(body, "<GetStreamUri") && soapAnswer(w, "GetStreamUri", `<x:MediaUri><tt:Uri>rtsp://h/Streaming/Channels/101</tt:Uri></x:MediaUri>`)
	}
	for range 3 {
		if status, body := p.api("GET", fmt.Sprintf("/api/cameras/norec/recordings?from=%d&until=%d", now-3600, now), token, nil); status != 502 || !strings.Contains(body, "camera_auth") {
			t.Errorf("refused: %d %s", status, body)
		}
	}
	if calls != 1 {
		t.Errorf("tried the login %d times", calls)
	}
}

func TestHikvisionChannel(t *testing.T) {
	for path, want := range map[string]string{"/Streaming/Channels/101": "1", "/Streaming/channels/1602": "16", "/Streaming/Unicast/channels/201": "2",
		"/ISAPI/Streaming/channels/1001": "10", "/Streaming/Channels/1": "1", "/h264/ch3/main/av_stream": "3", "/onvif1": ""} {
		got := ""
		if m := hikvisionStream.FindStringSubmatch(path); m != nil {
			got = m[1] + m[2]
		}
		if got != want {
			t.Errorf("%s: channel %q, want %q", path, got, want)
		}
	}
}

func TestPlaybackBelongsToOneViewer(t *testing.T) {
	m := newLiveManager()
	defer m.close()
	stopped := make(chan string, 9)
	play := func(session, name string) string {
		return m.issue(session, "cam", "playback", true, source{address: func(ctx context.Context) (string, error) {
			<-ctx.Done()
			stopped <- name
			return "", ctx.Err()
		}})
	}
	play("s1", "first")
	other := play("s2", "other")
	last := play("s1", "last") // a seek ends the viewer's own earlier stream only
	select {
	case name := <-stopped:
		if name != "first" {
			t.Errorf("stopped %s", name)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the earlier place kept playing")
	}
	m.reap(time.Now())
	if len(m.tickets) != 2 || m.tickets[other] == nil || m.tickets[last] == nil {
		t.Errorf("tickets: %v", m.tickets)
	}
	m.reap(time.Now().Add(streamIdle + time.Second))
	if len(m.tickets)+len(m.streams) != 0 {
		t.Error("an idle recording could start over")
	}
}

// ffmpegVideo returns a few seconds of MPEG-TS as the live pipeline gets it from ffmpeg.
func ffmpegVideo(t *testing.T, codec ...string) []byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	args := append([]string{"-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=15", "-f", "lavfi", "-i", "sine", "-t", "6"}, codec...)
	out, err := exec.Command("ffmpeg", append(args, "-c:a", "aac", "-f", "mpegts", "pipe:1")...).Output()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestServeStream(t *testing.T) {
	video := ffmpegVideo(t, "-c:v", "libx264", "-g", "15", "-pix_fmt", "yuv420p")
	r, w := io.Pipe()
	s := &stream{ready: make(chan struct{})}
	ended := make(chan error, 1)
	go func() { ended <- s.serve(bufio.NewReader(r)) }()
	go w.Write(video)
	select {
	case <-s.ready:
	case <-time.After(10 * time.Second):
		t.Fatal("no stream")
	}
	get := func(name string) string {
		rec := httptest.NewRecorder()
		s.muxer.Handle(rec, httptest.NewRequest("GET", "/"+name, nil))
		return rec.Body.String()
	}
	if list := get("index.m3u8"); !strings.Contains(list, "avc1") || !strings.Contains(list, "mp4a") {
		t.Errorf("playlist: %s", list)
	}
	w.Close()
	if err := <-ended; !errors.Is(err, io.EOF) {
		t.Errorf("ended with %v", err)
	}
	for _, old := range []string{"mpeg4", "mjpeg"} { // these make pull start over with an encoder
		if err := new(stream).serve(bytes.NewReader(ffmpegVideo(t, "-c:v", old))); !errors.Is(err, errOldFormat) {
			t.Errorf("%s: %v", old, err)
		}
	}
}

// Some devices answer "Searching" for as long as they are asked.
func TestSearchThatNeverEnds(t *testing.T) {
	from, until := time.Now().Add(-10*time.Hour).Truncate(time.Second), time.Now().Add(-time.Hour)
	ended := false // guarded by the fake's lock
	open := func(t *testing.T, stream string) (*onvifConn, *fakeCamera) {
		f := newFakeCamera(t, "ANNKE")
		f.clock = 0
		stamp := func(at time.Time) string { return at.UTC().Format("2006-01-02T15:04:05Z") }
		service := func(ns, path string) string {
			return `<x:Service><x:Namespace>` + ns + `</x:Namespace><x:XAddr>` + f.URL + path + `</x:XAddr></x:Service>`
		}
		found := `<tt:RecordingInformation><tt:RecordingToken>rec1</tt:RecordingToken><tt:EarliestRecording>` + stamp(from) + `</tt:EarliestRecording><tt:LatestRecording>` + stamp(until) + `</tt:LatestRecording></tt:RecordingInformation>`
		f.extra = func(w http.ResponseWriter, r *http.Request, body string) bool {
			results := func(op, list string) bool {
				time.Sleep(50 * time.Millisecond)
				return soapAnswer(w, op, `<x:ResultList><tt:SearchState>Searching</tt:SearchState>`+list+`</x:ResultList>`)
			}
			switch {
			case strings.Contains(body, "<GetServices"):
				return soapAnswer(w, "GetServices", service(nsSearch, "/search")+service(nsReplay, "/replay"))
			case strings.Contains(body, "<FindRecordings"):
				return soapAnswer(w, "FindRecordings", `<x:SearchToken>s1</x:SearchToken>`)
			case strings.Contains(body, "<FindEvents"):
				return soapAnswer(w, "FindEvents", `<x:SearchToken>s2</x:SearchToken>`)
			case strings.Contains(body, "<GetRecordingSearchResults"):
				list := found
				found = ""
				return results("GetRecordingSearchResults", list)
			case strings.Contains(body, "<GetEventSearchResults"):
				return results("GetEventSearchResults", "")
			case strings.Contains(body, "<EndSearch"):
				ended = true
				return soapAnswer(w, "EndSearch", "")
			case strings.Contains(body, "<GetStreamUri"):
				return soapAnswer(w, "GetStreamUri", `<x:MediaUri><tt:Uri>rtsp://10.9.9.9:554`+stream+`</tt:Uri></x:MediaUri>`)
			case r.URL.Path == "/ISAPI/System/time" && f.digestOK(w, r):
				fmt.Fprintf(w, `<Time><localTime>%s</localTime></Time>`, stamp(time.Now()))
			case r.URL.Path == "/ISAPI/ContentMgmt/search" && f.digestOK(w, r):
				fmt.Fprintf(w, `<CMSearchResult><responseStatusStrg>OK</responseStatusStrg><matchList><matchElement><timeSpan><startTime>%s</startTime><endTime>%s</endTime></timeSpan></matchElement></matchList></CMSearchResult>`, stamp(from), stamp(until))
			case strings.HasPrefix(r.URL.Path, "/ISAPI/"):
			default:
				return false
			}
			return true
		}
		return mustOpen(t, f.camera()), f
	}
	old := searchWait
	searchWait = time.Second
	defer func() { searchWait = old }()
	for name, stream := range map[string]string{"maker's own API": "/Streaming/Channels/101", "ONVIF alone": "/live"} {
		t.Run(name, func(t *testing.T) {
			c, f := open(t, stream)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			list, err := c.recordings(ctx, from, until)
			if err != nil || len(list) != 1 || max(list[0].Start-from.Unix(), from.Unix()-list[0].Start) > 2 {
				t.Fatalf("%s, %v", short(list), err)
			}
			if stream == "/live" {
				f.mu.Lock()
				if !ended {
					t.Error("a search was left behind: devices have room for only a few")
				}
				f.mu.Unlock()
			}
			// A seek within the day just listed asks the device nothing.
			f.Close()
			if got := c.recentRecordings(from.Add(time.Hour)); len(got) != 1 {
				t.Errorf("kept %s", short(got))
			}
		})
	}
}

// Some cameras answer ONVIF, but leave every question to Dahua's API waiting. Trying again would not help.
func TestRecordingsOfAClosedCamera(t *testing.T) {
	f := newFakeCamera(t, "Dahua")
	f.extra = func(w http.ResponseWriter, r *http.Request, body string) bool {
		if strings.HasPrefix(r.URL.Path, "/cgi-bin/") {
			panic(http.ErrAbortHandler)
		}
		return strings.Contains(body, "<GetStreamUri") &&
			soapAnswer(w, "GetStreamUri", `<x:MediaUri><tt:Uri>rtsp://10.9.9.9:554/cam/realmonitor?channel=1&amp;subtype=0</tt:Uri></x:MediaUri>`)
	}
	until := time.Now()
	if list, err := mustOpen(t, f.camera()).recordings(t.Context(), until.Add(-time.Hour), until); !errors.Is(err, errClosedRecordings) {
		t.Errorf("%s, %v", short(list), err)
	}
}

func TestOtherWaysToTheRecordings(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				in := bufio.NewReader(conn)
				for {
					r, err := in.ReadString('\n')
					if err != nil {
						return
					}
					signed := false
					for line := r; strings.TrimSpace(line) != ""; line, _ = in.ReadString('\n') {
						signed = signed || strings.HasPrefix(line, "Authorization: Digest") && strings.Contains(line, `uri="rtsp://127.0.0.1:`) && !strings.Contains(line, "s3cret")
					}
					body := "v=0\r\na=range:npt=0-3540\r\n"
					switch {
					case !signed:
						io.WriteString(conn, "RTSP/1.0 401 Unauthorized\r\nCSeq: 1\r\nWWW-Authenticate: Digest realm=\"x\", nonce=\"y\"\r\n\r\n")
					case strings.Contains(r, "starttime="+time.Now().Add(24*time.Hour).Format("2006_01_02")):
						io.WriteString(conn, "RTSP/1.0 404 Not Found\r\nCSeq: 2\r\n\r\n")
					default:
						fmt.Fprintf(conn, "RTSP/1.0 200 OK\r\nCSeq: 2\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
					}
				}
			}()
		}
	}()
	u, _ := url.Parse("rtsp://admin:s3cret@" + l.Addr().String() + "/cam/realmonitor?channel=1&subtype=0")
	c := &onvifConn{cam: camera{ID: "cam", Username: "admin", Password: "s3cret"}}
	said := c.otherWays(t.Context(), *u, "1")
	if want := ", last day 200 npt=0-3540, last hour 200 npt=0-3540, tomorrow 404 no length"; !strings.HasSuffix(said, want) || mask(said) != said {
		t.Errorf("said %q, shown as %q", said, mask(said))
	}
}
