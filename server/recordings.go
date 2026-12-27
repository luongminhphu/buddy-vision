package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Playback reads what the camera's memory card or the recorder keeps: this server stores no video.
// Hikvision and Dahua hardware is asked through the maker's own API first, which is quick and exact; the rest,
// and what that API does not answer, through ONVIF Profile G.

const (
	nsSearch = "http://www.onvif.org/ver10/search/wsdl"
	nsReplay = "http://www.onvif.org/ver10/replay/wsdl"

	longestSearch = 25 * time.Hour // a day, also when clocks change
	searchPages   = 20             // at 100 results each
)

var searchWait = 7 * time.Second // for one ONVIF search; a variable for the tests

var errNoRecordings = error(apiError{http.StatusBadRequest, "no_recordings",
	"Chưa đọc được video đã ghi. Hãy kiểm tra camera có thẻ nhớ, hoặc thêm kênh của đầu ghi vào ứng dụng."})

var errClosedRecordings = error(apiError{http.StatusBadRequest, "no_recordings",
	"Camera không trả lời khi app hỏi bản ghi qua mạng nhà. Hãy xem bản ghi trong app của hãng."})

var errRecordingAuth = error(apiError{http.StatusBadGateway, "camera_auth",
	"Tài khoản này không được xem video đã ghi. Hãy cấp quyền xem lại cho tài khoản trên camera, hoặc sửa camera và nhập tài khoản quản trị."})

// span is one stretch of recorded video, in real time whatever the device's clock says.
type span struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
	Event bool  `json:"event"` // recorded because something happened
	play  func(ctx context.Context, at time.Time) (string, error)
}

// joinSpans sorts, clips to the range, and joins the files that a recorder cuts a long recording into.
func joinSpans(list []span, from, until time.Time) []span {
	slices.SortStableFunc(list, func(x, y span) int { return int(x.Start - y.Start) })
	out := []span{}
	for _, s := range list {
		s.Start, s.End = max(s.Start, from.Unix()), min(s.End, until.Unix())
		if s.End <= s.Start {
			continue
		}
		if n := len(out) - 1; n >= 0 && out[n].Event == s.Event && s.Start <= out[n].End+2 {
			out[n].End = max(out[n].End, s.End)
			continue
		}
		out = append(out, s)
	}
	return out
}

type refusedReplay camera // a key in vendorRefused beside the maker's own API

var errSlowSearch = error(apiError{http.StatusGatewayTimeout, "slow_search",
	"Camera hoặc đầu ghi tìm bản ghi quá lâu. Hãy đợi một phút rồi thử lại."})

// keptRecordings is the last list read, so that playing a moment out of it does not search the device again.
type keptRecordings struct {
	list        []span
	from, until time.Time
}

// recentRecordings returns the last list when it covers this moment, or nil. A connection lives for minutes only.
func (c *onvifConn) recentRecordings(at time.Time) []span {
	c.mu.Lock()
	defer c.mu.Unlock()
	if at.Before(c.kept.from) || !at.Before(c.kept.until) {
		return nil
	}
	return c.kept.list
}

func (c *onvifConn) recordings(ctx context.Context, from, until time.Time) ([]span, error) {
	refused, empty, failure := false, false, errNoRecordings
	imou := false
	if !c.rtsp {
		info, _ := c.info(ctx) // without it only the way for Imou is lost
		imou = brandOf(info.Manufacturer) == "imou"
	}
	if imou && c.cloud != nil { // on the home network it would only keep us waiting
		c.askOtherWays()
		wall, err := c.wallAhead(ctx)
		if err != nil {
			return nil, err
		}
		list, err := c.cloud(ctx, wall, from, until)
		if err == nil {
			c.mu.Lock()
			c.kept = keptRecordings{list, from, until}
			c.mu.Unlock()
		}
		return list, err
	}
	for _, source := range []struct {
		name string
		key  any
		find func(context.Context, time.Time, time.Time) ([]span, error)
	}{{"maker", c.cam, c.vendorRecordings}, {"onvif", refusedReplay(c.cam), c.onvifRecordings}} {
		if _, known := vendorRefused.Load(source.key); known {
			refused = true
			continue
		}
		began := time.Now()
		part, cancel := context.WithTimeout(ctx, 2*searchWait) // or the first would leave no time for the second
		list, err := source.find(part, from, until)
		cancel()
		switch {
		case err == nil && len(list) > 0:
			c.mu.Lock()
			c.kept = keptRecordings{list, from, until}
			c.mu.Unlock()
			return list, nil
		case err == nil:
			empty = true
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case errors.Is(err, errCameraAuth):
			vendorRefused.Store(source.key, struct{}{}) // failed logins in a row lock the account
			refused = true
		case !errors.Is(err, errUnsupported):
			slog.Info("no recordings", "camera", c.cam.ID, "source", source.name, "ms", time.Since(began).Milliseconds(), "err", err)
			if errors.Is(err, errSlowSearch) || errors.Is(err, context.DeadlineExceeded) {
				failure = errSlowSearch
			} else if errors.Is(err, errClosedRecordings) {
				failure = err
			} else if errors.Is(err, errCameraUnreachable) && !c.rtsp { // a camera known by its stream alone may have no web port
				failure = err
			}
		}
	}
	switch {
	case empty:
		return []span{}, nil
	case refused:
		return nil, errRecordingAuth
	case imou:
		return nil, errImouNeeded
	}
	return nil, failure
}

func (c *onvifConn) onvifRecordings(ctx context.Context, from, until time.Time) ([]span, error) {
	if c.rtsp {
		return nil, errUnsupported
	}
	r, err := c.call(ctx, c.device, nsDevice, "GetServices", `<IncludeCapability>false</IncludeCapability>`)
	if err != nil {
		return nil, err
	}
	service := map[string]string{}
	for _, s := range r.all("Service") {
		service[s.text("Namespace")] = c.sameHost(s.text("XAddr"))
	}
	search, replay := service[nsSearch], service[nsReplay]
	if search == "" || replay == "" {
		return nil, errUnsupported
	}

	found, err := c.searchAll(ctx, search, "FindRecordings", `<Scope/><KeepAliveTime>PT30S</KeepAliveTime>`,
		"GetRecordingSearchResults", "RecordingInformation")
	if err != nil && (len(found) == 0 || !errors.Is(err, errSlowSearch)) {
		return nil, err
	}
	oneCamera := !slices.ContainsFunc(c.profiles, func(p profile) bool { return p.sourceToken != c.profiles[0].sourceToken })
	device := func(t time.Time) time.Time { return t.Add(c.clockOffset) }
	var list []span
	for _, rec := range found {
		// A recorder has one recording for each of its cameras; showing another one would be worse than none.
		source := rec.get("Source")
		if token := c.profiles[0].sourceToken; !oneCamera && source.text("SourceId") != token && source.text("Name") != token {
			continue
		}
		token := rec.text("RecordingToken")
		play := func(ctx context.Context, at time.Time) (string, error) {
			r, err := c.call(ctx, replay, nsReplay, "GetReplayUri", `<StreamSetup><tt:Stream>RTP-Unicast</tt:Stream><tt:Transport><tt:Protocol>RTSP</tt:Protocol></tt:Transport></StreamSetup>`+
				`<RecordingToken>`+esc(token)+`</RecordingToken>`)
			if err != nil {
				return "", err
			}
			addr := c.sameHost(r.text("Uri"))
			if !isRTSP(addr) {
				return "", errUnsupported
			}
			return replayAt(ctx, withLogin(addr, c.cam), device(at))
		}
		spans, err := c.recordedParts(ctx, search, rec, device(from), device(until))
		if err != nil {
			return nil, err
		}
		for _, s := range spans {
			list = append(list, span{Start: s[0].Add(-c.clockOffset).Unix(), End: s[1].Add(-c.clockOffset).Unix(), play: play})
		}
	}
	if len(list) == 0 && !slices.ContainsFunc(found, func(n *node) bool { return n.text("EarliestRecording") != "" }) {
		return nil, errNoRecordings // no card, or a card nothing was ever recorded on
	}
	return list, nil
}

// recordedParts finds when one recording really has video. Times are the device's own.
func (c *onvifConn) recordedParts(ctx context.Context, search string, rec *node, from, until time.Time) ([][2]time.Time, error) {
	first, okFirst := xmlTime(rec.text("EarliestRecording"))
	last, okLast := xmlTime(rec.text("LatestRecording"))
	if !okFirst || okLast && last.Before(from) || first.After(until) {
		return nil, nil
	}
	if !okLast || rec.text("RecordingStatus") == "Recording" {
		last = time.Now().Add(c.clockOffset)
	}
	first, last = later(first, from), earlier(last, until)
	video := map[string]bool{"": true}
	for _, t := range rec.all("Track") {
		if t.text("TrackType") == "Video" {
			video[t.text("TrackToken")] = true
		}
	}
	changes, err := c.searchAll(ctx, search, "FindEvents",
		`<StartPoint>`+from.UTC().Format(time.RFC3339)+`</StartPoint><EndPoint>`+until.UTC().Format(time.RFC3339)+`</EndPoint>`+
			`<Scope><tt:IncludedRecordings>`+esc(rec.text("RecordingToken"))+`</tt:IncludedRecordings></Scope>`+
			`<SearchFilter><TopicExpression xmlns="`+nsNotification+`" xmlns:tns1="http://www.onvif.org/ver10/topics" Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">tns1:RecordingHistory/Track/State</TopicExpression></SearchFilter>`+
			`<IncludeStartState>true</IncludeStartState><KeepAliveTime>PT30S</KeepAliveTime>`,
		"GetEventSearchResults", "Result")
	if err != nil {
		changes = nil // half a history would show gaps that are not there
		slog.Info("no recording history", "camera", c.cam.ID, "err", err)
	}
	type change struct {
		at time.Time
		on bool
	}
	var list []change
	for _, r := range changes {
		at, ok := xmlTime(r.text("Time"))
		if !ok || !video[r.text("TrackToken")] {
			continue
		}
		for _, item := range r.all("Event", "Message", "Message", "Data", "SimpleItem") {
			if item.attr("Name") == "IsDataPresent" {
				list = append(list, change{at, item.attr("Value") == "true" || item.attr("Value") == "1"})
			}
		}
	}
	if len(list) == 0 {
		return [][2]time.Time{{first, last}}, nil // without a history, all there is to know
	}
	slices.SortStableFunc(list, func(x, y change) int { return x.at.Compare(y.at) })
	var out [][2]time.Time
	start, on := first, !list[0].on // a first change to "off" means it was recording before
	for _, x := range list {
		if x.on && !on {
			start = x.at
		} else if !x.on && on {
			out = append(out, [2]time.Time{start, x.at})
		}
		on = x.on
	}
	if on {
		out = append(out, [2]time.Time{start, last})
	}
	return out, nil
}

// searchAll runs one ONVIF search and returns the elements called item. Some devices say "Searching" for ever:
// after searchWait it returns what came so far, with errSlowSearch.
func (c *onvifConn) searchAll(ctx context.Context, search, find, body, results, item string) ([]*node, error) {
	part, cancel := context.WithTimeout(ctx, searchWait)
	defer cancel()
	slow := func(err error) error {
		if part.Err() != nil {
			return errSlowSearch
		}
		return err
	}
	r, err := c.call(part, search, nsSearch, find, body)
	if err != nil {
		return nil, slow(err)
	}
	token := `<SearchToken>` + esc(r.text("SearchToken")) + `</SearchToken>`
	var list []*node
	for {
		r, err := c.call(part, search, nsSearch, results, token+`<MinResults>1</MinResults><MaxResults>100</MaxResults><WaitTime>PT2S</WaitTime>`)
		if err == nil {
			page := r.all("ResultList", item)
			list = append(list, page...)
			if r.text("ResultList", "SearchState") == "Completed" {
				return list, nil
			}
			if len(page) > 0 || sleep(part, 200*time.Millisecond) {
				continue
			}
		}
		// Devices keep only a few searches at once.
		end, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		c.call(end, search, nsSearch, "EndSearch", token)
		return list, slow(err)
	}
}

func later(x, y time.Time) time.Time {
	if x.After(y) {
		return x
	}
	return y
}

func earlier(x, y time.Time) time.Time {
	if x.Before(y) {
		return x
	}
	return y
}

func xmlTime(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t, err = time.Parse("2006-01-02T15:04:05", s) // no zone: ONVIF times are UTC
	}
	return t, err == nil
}

// replayAt returns an address on which ffmpeg gets the recording from a moment on. ONVIF wants that moment as a
// "clock" range in PLAY, and ffmpeg can only send "npt" ranges, so a relay on this machine rewrites that one request.
func replayAt(ctx context.Context, addr string, at time.Time) (string, error) {
	u, err := url.Parse(addr)
	if err != nil {
		return "", err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	context.AfterFunc(ctx, func() { l.Close() })
	device := *u
	go func() {
		for {
			player, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				if err := relayReplay(ctx, player, &device, at); err != nil && ctx.Err() == nil {
					slog.Info("replay relay ended", "err", err)
				}
			}()
		}
	}()
	u.Scheme, u.Host = "rtsp", l.Addr().String()
	return u.String(), nil
}

func relayReplay(ctx context.Context, player net.Conn, u *url.URL, at time.Time) error {
	defer player.Close()
	port := map[string]string{"rtsp": "554", "rtsps": "322"}[u.Scheme]
	host := net.JoinHostPort(u.Hostname(), firstNonEmpty(u.Port(), port))
	device, err := dialCamera(ctx, 5*time.Second, host)
	if err != nil {
		return err
	}
	if u.Scheme == "rtsps" {
		device = tls.Client(device, cameraHTTP.Transport.(*http.Transport).TLSClientConfig)
	}
	defer device.Close()
	defer context.AfterFunc(ctx, func() { player.Close(); device.Close() })()
	go func() {
		io.Copy(player, device)
		player.Close()
	}()
	in := bufio.NewReader(player)
	for {
		first, err := in.Peek(4)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if first[0] == '$' { // an RTCP report between the requests
			if _, err := io.CopyN(device, in, 4+int64(first[2])<<8+int64(first[3])); err != nil {
				return err
			}
			continue
		}
		var request strings.Builder
		play := string(first) == "PLAY"
		for {
			line, err := in.ReadString('\n')
			if err != nil || request.Len() > 64<<10 {
				return fmt.Errorf("bad request from the player: %v", err)
			}
			if play && strings.HasPrefix(strings.ToLower(line), "range:") {
				continue
			}
			if strings.TrimSpace(line) != "" {
				request.WriteString(line)
				continue
			}
			if play {
				request.WriteString("Require: onvif-replay\r\nRange: clock=" + at.UTC().Format("20060102T150405.000Z") + "-\r\n")
			}
			request.WriteString("\r\n")
			break
		}
		if _, err := io.WriteString(device, request.String()); err != nil {
			return err
		}
	}
}

var (
	hikvisionStream = regexp.MustCompile(`(?i)(?:/streaming/(?:unicast/)?channels/(\d+?)(?:0\d)?|/h264/ch(\d+)/.*)$`)
	hikvisionPlain  = regexp.MustCompile(`(?i)/(timing|manual|cmr|alltime|continuous)$`)
	dahuaItem       = regexp.MustCompile(`(?m)^items\[(\d+)\]\.\s*(\w+)(?:\[\d+\])?\s*=\s*(.*?)\s*$`)
)

// vendorRecordings recognises the maker by its stream address, which also names the channel of a recorder.
func (c *onvifConn) vendorRecordings(ctx context.Context, from, until time.Time) ([]span, error) {
	addr, err := c.streamURL(ctx, c.profiles[0].Token)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(addr)
	if err != nil {
		return nil, err
	}
	if m := hikvisionStream.FindStringSubmatch(u.Path); m != nil {
		return c.hikvisionRecordings(ctx, *u, m[1]+m[2], from, until)
	}
	if strings.HasPrefix(u.Path, "/cam/realmonitor") {
		return c.dahuaRecordings(ctx, *u, firstNonEmpty(u.Query().Get("channel"), "1"), from, until)
	}
	return nil, errUnsupported
}

// wallClock is how far the device's local time, read as if it were UTC, is ahead of real UTC: its zone and
// its error together. Both makers search and play by local time.
// shortcut: one offset for all days, so days before a daylight saving change are an hour off; Vietnam has none.
func wallClock(layout, text string) (time.Duration, error) {
	t, err := time.Parse(layout, text)
	if err != nil {
		return 0, cameraFault{"clock: " + text}
	}
	return time.Until(t).Round(time.Second), nil
}

// localTime reads a Hikvision time. Its "Z" does not mean UTC, and newer devices write their zone instead.
func localTime(s string) (time.Time, error) {
	return time.Parse("2006-01-02T15:04:05", s[:min(len(s), 19)])
}

func (c *onvifConn) hikvisionRecordings(ctx context.Context, u url.URL, channel string, from, until time.Time) ([]span, error) {
	ask := func(method, path string, body []byte) (*node, error) {
		status, data, err := c.vendorHTTP(ctx, method, path, body)
		if err != nil {
			return nil, err
		}
		var doc node
		if status != http.StatusOK || xml.Unmarshal(data, &doc) != nil {
			return nil, cameraFault{fmt.Sprintf("%s: HTTP %d", path, status)}
		}
		return &doc, nil
	}
	doc, err := ask(http.MethodGet, "/ISAPI/System/time", nil)
	if err != nil {
		return nil, err
	}
	local := doc.text("localTime")
	ahead, err := wallClock("2006-01-02T15:04:05", local[:min(len(local), 19)])
	if err != nil {
		return nil, err
	}
	track := channel + "01" // the main picture
	play := func(_ context.Context, at time.Time) (string, error) {
		u := u
		u.Path, u.RawPath = "/Streaming/tracks/"+track+"/", ""
		u.RawQuery = "starttime=" + at.Add(ahead).UTC().Format("20060102T150405Z")
		return u.String(), nil
	}
	wall := func(t time.Time) string { return t.Add(ahead).UTC().Format("2006-01-02T15:04:05Z") }
	id := make([]byte, 16)
	rand.Read(id)
	searchID := fmt.Sprintf("%X-%X-%X-%X-%X", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	var list []span
	for range searchPages {
		// "Postion" is how the devices spell it.
		doc, err := ask(http.MethodPost, "/ISAPI/ContentMgmt/search", fmt.Appendf(nil, `<?xml version="1.0" encoding="UTF-8"?><CMSearchDescription><searchID>%s</searchID>`+
			`<trackList><trackID>%s</trackID></trackList><timeSpanList><timeSpan><startTime>%s</startTime><endTime>%s</endTime></timeSpan></timeSpanList>`+
			`<maxResults>100</maxResults><searchResultPostion>%d</searchResultPostion><metadataList><metadataDescriptor>//recordType.meta.std-cgi.com</metadataDescriptor></metadataList></CMSearchDescription>`,
			searchID, track, wall(from), wall(until), len(list)))
		if err != nil {
			return nil, err
		}
		page := doc.all("matchList", "matchElement", "timeSpan")
		if len(page) == 0 {
			break
		}
		for _, m := range doc.all("matchList", "matchElement") {
			start, err1 := localTime(m.text("timeSpan", "startTime"))
			end, err2 := localTime(m.text("timeSpan", "endTime"))
			if err1 != nil || err2 != nil {
				return nil, cameraFault{"search: unreadable time"}
			}
			why := m.text("metadataMatches", "metadataDescriptor")
			list = append(list, span{start.Add(-ahead).Unix(), end.Add(-ahead).Unix(), why != "" && !hikvisionPlain.MatchString(why), play})
		}
		if !strings.EqualFold(doc.text("responseStatusStrg"), "MORE") {
			break
		}
	}
	return list, nil
}

func (c *onvifConn) dahuaRecordings(ctx context.Context, u url.URL, channel string, from, until time.Time) ([]span, error) {
	ask := func(ctx context.Context, path string) (string, error) {
		status, data, err := c.vendorHTTP(ctx, http.MethodGet, "/cgi-bin/"+path, nil)
		if err == nil && status != http.StatusOK {
			err = cameraFault{fmt.Sprintf("HTTP %d", status)}
		}
		return strings.TrimSpace(string(data)), err
	}
	result := func(answer string) string {
		_, value, _ := strings.Cut(answer, "=")
		return strings.TrimSpace(value)
	}
	now, err := ask(ctx, "global.cgi?action=getCurrentTime")
	if errors.Is(err, errCameraUnreachable) { // it has just answered over ONVIF, or is known by its stream alone
		slog.Info("the maker's API does not answer", "camera", c.cam.ID, "err", err)
		c.askOtherWays()
		return nil, errClosedRecordings
	}
	if err != nil {
		return nil, err
	}
	const layout = "2006-1-2 15:04:05"
	ahead, err := wallClock(layout, result(now))
	if err != nil {
		return nil, err
	}
	if _, err := strconv.Atoi(channel); err != nil {
		return nil, errUnsupported
	}
	play := func(_ context.Context, at time.Time) (string, error) {
		u := u
		wall := func(t time.Time) string { return t.Add(ahead).UTC().Format("2006_01_02_15_04_05") }
		u.Path, u.RawPath = "/cam/playback", ""
		u.RawQuery = "channel=" + channel + "&starttime=" + wall(at) + "&endtime=" + wall(earlier(at.Add(longestSearch), time.Now()))
		return u.String(), nil
	}
	created, err := ask(ctx, "mediaFileFind.cgi?action=factory.create")
	if err != nil {
		return nil, err
	}
	finder := "&object=" + url.QueryEscape(result(created))
	defer func() { // the camera has room for only a few
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		ask(ctx, "mediaFileFind.cgi?action=close"+finder)
		ask(ctx, "mediaFileFind.cgi?action=destroy"+finder)
	}()
	wall := func(t time.Time) string { return url.PathEscape(t.Add(ahead).UTC().Format("2006-01-02 15:04:05")) }
	// Nothing found is an error to Dahua: "Error" with any status.
	status, data, err := c.vendorHTTP(ctx, http.MethodGet, "/cgi-bin/mediaFileFind.cgi?action=findFile"+finder+"&condition.Channel="+channel+
		"&condition.StartTime="+wall(from)+"&condition.EndTime="+wall(until)+
		"&condition.Types[0]=dav&condition.Types[1]=mp4&condition.VideoStream=Main", nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(string(data)), "OK") {
		return []span{}, nil
	}
	var list []span
	for range searchPages {
		answer, err := ask(ctx, "mediaFileFind.cgi?action=findNextFile"+finder+"&count=100")
		if err != nil {
			return nil, err
		}
		page := map[string]*span{}
		for _, m := range dahuaItem.FindAllStringSubmatch(answer, -1) {
			s := page[m[1]]
			if s == nil {
				s = &span{play: play}
				page[m[1]] = s
			}
			t, timeErr := time.Parse(layout, m[3])
			switch m[2] {
			case "StartTime":
				s.Start = t.Add(-ahead).Unix()
			case "EndTime":
				s.End = t.Add(-ahead).Unix()
			case "Events":
				s.Event = true
			case "Flags":
				s.Event = s.Event || m[3] == "Event"
			}
			if (m[2] == "StartTime" || m[2] == "EndTime") && timeErr != nil {
				return nil, cameraFault{"search: unreadable time"}
			}
		}
		for _, s := range page {
			list = append(list, *s)
		}
		if len(page) < 100 {
			break
		}
	}
	return list, nil
}

var askedOtherWays sync.Map // cameras already asked since the server started

// askOtherWays does so once, and keeps nobody waiting.
func (c *onvifConn) askOtherWays() {
	if _, asked := askedOtherWays.LoadOrStore(c.cam.ID, struct{}{}); asked {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		said := "no stream address"
		if addr, err := c.streamURL(ctx, c.profiles[0].Token); err == nil {
			if u, err := url.Parse(addr); err == nil {
				said = c.otherWays(ctx, *u, firstNonEmpty(u.Query().Get("channel"), "1"))
			}
		}
		slog.Info("other ways to the recordings", "camera", c.cam.ID, "why", said)
	}()
}

// otherWays tells the measurements how else a camera with a closed API may give its recordings: whether the port of the
// maker's own apps is open, and whether it plays a past time by its address. A camera that also "plays" tomorrow
// shows live video whatever is asked. Nothing is played or changed.
func (c *onvifConn) otherWays(ctx context.Context, u url.URL, channel string) string {
	said := "app port closed"
	if conn, err := dialCamera(ctx, 3*time.Second, net.JoinHostPort(u.Hostname(), "37777")); err == nil {
		conn.Close()
		said = "app port open"
	}
	now := time.Now().Add(c.clockOffset)
	for _, x := range []struct {
		name        string
		from, until time.Duration
	}{{"last day", -24 * time.Hour, -time.Minute}, {"last hour", -time.Hour, -time.Minute}, {"tomorrow", 24 * time.Hour, 25 * time.Hour}} {
		u := u
		u.Path, u.RawPath = "/cam/playback", ""
		wall := func(after time.Duration) string { return now.Add(after).Local().Format("2006_01_02_15_04_05") }
		u.RawQuery = "channel=" + url.QueryEscape(channel) + "&starttime=" + wall(x.from) + "&endtime=" + wall(x.until)
		status, length, err := rtspDescribe(ctx, u, c.cam)
		if err != nil {
			said += ", " + x.name + " no answer"
			continue
		}
		said += fmt.Sprintf(", %s %d %s", x.name, status, length)
		if status == http.StatusUnauthorized { // cameras lock after wrong passwords
			break
		}
	}
	return said
}

// rtspDescribe asks what an RTSP address would play, and returns the status and the length the camera states.
func rtspDescribe(ctx context.Context, u url.URL, cam camera) (int, string, error) {
	port := map[string]string{"rtsp": "554", "rtsps": "322"}[u.Scheme]
	conn, err := dialCamera(ctx, 5*time.Second, net.JoinHostPort(u.Hostname(), firstNonEmpty(u.Port(), port)))
	if err != nil {
		return 0, "", err
	}
	if u.Scheme == "rtsps" {
		conn = tls.Client(conn, cameraHTTP.Transport.(*http.Transport).TLSClientConfig)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(6 * time.Second))
	u.User = nil
	in, authorization := textproto.NewReader(bufio.NewReader(io.LimitReader(conn, 64<<10))), ""
	for try := 1; ; try++ {
		request := fmt.Sprintf("DESCRIBE %s RTSP/1.0\r\nCSeq: %d\r\nAccept: application/sdp\r\n", u.String(), try)
		if authorization != "" {
			request += "Authorization: " + authorization + "\r\n"
		}
		if _, err := io.WriteString(conn, request+"\r\n"); err != nil {
			return 0, "", err
		}
		line, err := in.ReadLine()
		if err != nil {
			return 0, "", err
		}
		var status int
		if _, err := fmt.Sscanf(line, "RTSP/1.0 %d", &status); err != nil {
			return 0, "", err
		}
		head, err := in.ReadMIMEHeader()
		if err != nil {
			return 0, "", err
		}
		size, _ := strconv.ParseInt(head.Get("Content-Length"), 10, 64)
		body, err := io.ReadAll(io.LimitReader(in.R, size))
		if err != nil {
			return 0, "", err
		}
		if status == http.StatusUnauthorized && try == 1 && cam.Username != "" {
			if authorization = httpAuthorization(head.Values("WWW-Authenticate"), "DESCRIBE", u.String(), cam.Username, cam.Password); authorization != "" {
				continue
			}
		}
		if m := statedLength.FindSubmatch(body); m != nil {
			return status, string(m[1]), nil
		}
		return status, "no length", nil
	}
}

var statedLength = regexp.MustCompile(`(?m)^a=range:(npt=[\d.]*-[\d.]*)`)

func (a *app) listRecordings(w http.ResponseWriter, r *request) error {
	from, err1 := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	until, err2 := strconv.ParseInt(r.URL.Query().Get("until"), 10, 64)
	if err1 != nil || err2 != nil || from < 0 || until <= from || until-from > int64(longestSearch/time.Second) {
		return badRequest("Khoảng thời gian không hợp lệ. Mỗi lần xem được tối đa một ngày.")
	}
	conn, err := a.conn(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	list, err := conn.recordings(r.Context(), time.Unix(from, 0), time.Unix(until, 0))
	if err != nil {
		return err
	}
	covered, err := a.store.coveredParts(r.PathValue("id"), time.Unix(from, 0), time.Unix(until, 0))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"recordings": without(joinSpans(list, time.Unix(from, 0), time.Unix(until, 0)), covered), "private": covered})
	return nil
}

func (a *app) startPlayback(w http.ResponseWriter, r *request) error {
	var in struct{ At int64 }
	if !readJSON(w, r.Request, &in) {
		return nil
	}
	if in.At <= 0 || in.At > time.Now().Unix() {
		return badRequest("Thời điểm xem lại không hợp lệ.")
	}
	id := r.PathValue("id")
	conn, err := a.conn(r.Context(), id)
	if err != nil {
		return err
	}
	at := time.Unix(in.At, 0)
	list := joinSpans(conn.recentRecordings(at), at, at.Add(longestSearch))
	if len(list) == 0 {
		if list, err = conn.recordings(r.Context(), at, at.Add(longestSearch)); err != nil {
			return err
		}
		list = joinSpans(list, at, at.Add(longestSearch))
	}
	if len(list) == 0 {
		return apiError{http.StatusBadRequest, "no_recordings", "Không có video nào được ghi từ thời điểm này trong một ngày sau đó."}
	}
	covered, err := a.store.coveredParts(id, at, at.Add(longestSearch))
	if err != nil {
		return err
	}
	if list = without(list, covered); len(list) == 0 {
		return apiError{http.StatusLocked, "private", "Đoạn này đã che riêng tư nên không xem lại được."}
	}
	start, until := time.Unix(list[0].Start, 0), time.Time{}
	for _, c := range covered {
		if c.Start > list[0].Start { // the file goes on, the player must not
			until = time.Unix(c.Start, 0)
			break
		}
	}
	ticket := a.live.issue(r.session, id, "playback", true, source{address: func(ctx context.Context) (string, error) { return list[0].play(ctx, start) }, recorded: start, until: until})
	writeJSON(w, http.StatusCreated, map[string]any{"path": "/live/" + ticket + "/index.m3u8", "now": "/live/" + ticket + "/now.mp4", "at": start.Unix()})
	return nil
}
