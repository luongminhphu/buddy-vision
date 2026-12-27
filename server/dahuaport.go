package main

import (
	"bufio"
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Imou cameras refuse their recordings over ONVIF, RTSP and Dahua's HTTP API, but the port that the maker's own apps use
// is open. Dahua publishes nothing about it. The packets here have the values that open clients checked on real devices
// (BetterNVR, DahuaSharp); a wrong value is said to have restarted a recorder, so send nothing else.
//
// A packet is a head of 32 bytes, with the length of what follows at 4, little-endian.

const (
	dahuaLogin  = 0xa0
	dahuaAlive  = 0xa1
	dahuaText   = 0xf4
	dahuaJSON   = 0xf6
	dahuaBind   = 0xf1
	dahuaPlay   = 0xc2
	dahuaStop   = 0xc9
	dahuaPlayed = 0xbb
	dahuaLive   = 0xbc

	dahuaLongest = 16 << 20 // of one packet, or of one answer in parts
)

var dahuaPort = "37777" // a variable for the tests

type refusedPort camera // a key in vendorRefused beside the maker's own API

type dahuaHead [32]byte

type dahuaConn struct {
	net.Conn
	in      *bufio.Reader
	session uint32
	texts   bool // newer devices play by lines of text, older ones by bytes
	asked   int
}

func dialDahua(ctx context.Context, host string) (*dahuaConn, error) {
	conn, err := dialCamera(ctx, 5*time.Second, net.JoinHostPort(host, dahuaPort))
	if err != nil {
		return nil, err
	}
	context.AfterFunc(ctx, func() { conn.Close() })
	return &dahuaConn{Conn: conn, in: bufio.NewReader(conn)}, nil
}

func (d *dahuaConn) send(head dahuaHead, body []byte) error {
	binary.LittleEndian.PutUint32(head[4:], uint32(len(body)))
	d.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := d.Write(append(head[:], body...)) // in one piece: the heartbeat writes too
	return err
}

func (d *dahuaConn) next() (dahuaHead, []byte, error) {
	var head dahuaHead
	d.SetReadDeadline(time.Now().Add(15 * time.Second))
	if _, err := io.ReadFull(d.in, head[:]); err != nil {
		return head, nil, err
	}
	n := binary.LittleEndian.Uint32(head[4:])
	if n > dahuaLongest {
		return head, nil, cameraFault{"app port: a packet too long"}
	}
	body := make([]byte, n)
	_, err := io.ReadFull(d.in, body)
	return head, body, err
}

// dahuaLines reads "Key:Value" lines.
func dahuaLines(text []byte) map[string]string {
	out := map[string]string{}
	for line := range strings.Lines(string(text)) {
		if key, value, ok := strings.Cut(line, ":"); ok {
			out[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	return out
}

func dahuaHash(s string) string { return fmt.Sprintf("%X", md5.Sum([]byte(s))) }

// dahuaOldHash is the form in which older devices keep a password.
func dahuaOldHash(password string) string {
	const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	sum, out := md5.Sum([]byte(password)), ""
	for i := 0; i < len(sum); i += 2 {
		out += string(digits[(int(sum[i])+int(sum[i+1]))%len(digits)])
	}
	return out
}

func dahuaPassword(cam camera, realm, random string) string {
	return cam.Username + "&&" + dahuaHash(cam.Username+":"+random+":"+dahuaHash(cam.Username+":"+realm+":"+cam.Password)) + dahuaHash(dahuaOldHash(cam.Password))
}

// openDahua logs in once. After a refusal it does not try again, because cameras lock.
func openDahua(ctx context.Context, host string, cam camera) (*dahuaConn, error) {
	if _, refused := vendorRefused.Load(refusedPort(cam)); refused {
		return nil, errCameraAuth
	}
	d, err := dialDahua(ctx, host)
	if err != nil {
		return nil, err
	}
	if err := d.login(cam); err != nil {
		d.Close()
		if errors.Is(err, errCameraAuth) {
			vendorRefused.Store(refusedPort(cam), struct{}{})
		}
		return nil, err
	}
	return d, nil
}

func (d *dahuaConn) login(cam camera) error {
	ask := func(head dahuaHead, body string) (dahuaHead, []byte, error) {
		if err := d.send(head, []byte(body)); err != nil {
			return head, nil, err
		}
		return d.next()
	}
	_, body, err := ask(dahuaHead{0: dahuaLogin, 1: 1, 24: 5, 25: 2, 26: 1, 27: 1, 30: 0xa1, 31: 0xaa}, "")
	if err != nil {
		return fmt.Errorf("app port, before the login: %w", err)
	}
	said := dahuaLines(body)
	if said["Realm"] == "" || said["Random"] == "" {
		return cameraFault{"app port: another kind of login"}
	}
	head, _, err := ask(dahuaHead{0: dahuaLogin, 1: 5, 24: 5, 25: 2, 27: 8, 30: 0xa1, 31: 0xaa}, dahuaPassword(cam, said["Realm"], said["Random"]))
	if err != nil {
		return fmt.Errorf("app port, login: %w", err)
	}
	switch result := binary.BigEndian.Uint16(head[8:]); result {
	case 0x0008:
	case 0x0303: // this account is logged in already, which passes
		return cameraFault{"app port: the account is in use"}
	default:
		return fmt.Errorf("%w: app port, login 0x%04x", errCameraAuth, result)
	}
	d.session, d.texts, d.asked = binary.LittleEndian.Uint32(head[16:]), head[3]>>4 > 5, 1
	return nil
}

type dahuaAnswer struct {
	ID     int
	Result json.RawMessage
	Params json.RawMessage
	Error  struct {
		Code    int64
		Message string
	}
}

func (r dahuaAnswer) no() bool { return len(r.Result) == 0 || string(r.Result) == "false" }

func (d *dahuaConn) call(method string, params any, object json.RawMessage) (dahuaAnswer, error) {
	var out dahuaAnswer
	id := d.asked
	d.asked++
	question := map[string]any{"method": method, "params": params, "id": id, "session": d.session}
	if object != nil {
		question["object"] = object
	}
	body, err := json.Marshal(question)
	if err != nil {
		return out, err
	}
	head := dahuaHead{0: dahuaJSON}
	binary.LittleEndian.PutUint32(head[8:], uint32(id))
	binary.LittleEndian.PutUint32(head[16:], uint32(len(body)))
	binary.LittleEndian.PutUint32(head[24:], d.session)
	if err := d.send(head, body); err != nil {
		return out, err
	}
	parts := map[uint32][]byte{}
	for { // a long answer comes in parts, and the camera also says things nobody asked for
		head, part, err := d.next()
		if err != nil {
			return out, fmt.Errorf("app port, %s: %w", method, err)
		}
		if head[0] != dahuaJSON {
			continue
		}
		of := binary.LittleEndian.Uint32(head[8:])
		whole := append(parts[of], part...)
		if parts[of] = whole; len(whole) > dahuaLongest {
			return out, cameraFault{"app port: an answer too long"}
		}
		if len(whole) < int(binary.LittleEndian.Uint32(head[16:])) {
			continue
		}
		delete(parts, of)
		out = dahuaAnswer{}
		if err := json.Unmarshal([]byte(strings.TrimRight(string(whole), "\x00\r\n ")), &out); err != nil {
			return out, cameraFault{"app port: unreadable answer to " + method}
		}
		if out.ID == id {
			return out, nil
		}
	}
}

// text sends one command in lines and returns the answer when the camera agrees.
func (d *dahuaConn) text(lines string) (map[string]string, error) {
	id := strconv.Itoa(d.asked)
	if err := d.tell(lines); err != nil {
		return nil, err
	}
	for {
		head, body, err := d.next()
		if err != nil {
			return nil, fmt.Errorf("app port, playing: %w", err)
		}
		said := dahuaLines(body)
		if other, ok := said["TransactionID"]; head[0] != dahuaText || ok && other != id {
			continue
		}
		if said["FaultCode"] != "OK" {
			_, name, _ := strings.Cut(lines, "ParameterName:Dahua.Device.Network.")
			name, _, _ = strings.Cut(name, "\r\n")
			return nil, cameraFault{fmt.Sprintf("app port, %s: %q", name, said["FaultCode"])}
		}
		return said, nil
	}
}

// tell does not wait for the answer.
func (d *dahuaConn) tell(lines string) error {
	id := d.asked
	d.asked++
	return d.send(dahuaHead{0: dahuaText}, fmt.Appendf(nil, "TransactionID:%d\r\n%s\r\n", id, lines))
}

// wallAhead is wallClock by what this port says. Not every camera tells its local time over ONVIF.
func (d *dahuaConn) wallAhead() (time.Duration, error) {
	answer, err := d.call("global.getCurrentTime", nil, nil)
	if err != nil {
		return 0, err
	}
	var now struct{ Time string }
	if answer.no() || json.Unmarshal(answer.Params, &now) != nil {
		return 0, cameraFault{"app port: no clock"}
	}
	return wallClock(imouTime, now.Time)
}

// dahuaFile is a recording on the card. Times are the camera's own, read as if they were UTC.
type dahuaFile struct {
	StartTime, EndTime string
	Disk, Cluster      *int64
	Partition          int64
	Flags, Events      []string
	start, end         time.Time
}

func (d *dahuaConn) files(channel int, from, until time.Time) ([]dahuaFile, error) {
	made, err := d.call("mediaFileFind.factory.create", nil, nil)
	if err == nil && made.no() {
		err = cameraFault{fmt.Sprintf("app port, no search: %d %s", made.Error.Code, made.Error.Message)}
	}
	if err != nil {
		return nil, err
	}
	defer func() { // the camera has room for only a few
		d.call("mediaFileFind.close", nil, made.Result)
		d.call("mediaFileFind.destroy", nil, made.Result)
	}()
	found, err := d.call("mediaFileFind.findFile", map[string]any{"condition": map[string]any{"Channel": channel,
		"StartTime": from.Format(imouTime), "EndTime": until.Format(imouTime), "Types": []string{"dav"}}}, made.Result)
	if err != nil {
		return nil, err
	}
	if found.no() { // Dahua's way to say that there is nothing, and maybe also something else
		slog.Info("the app port found nothing", "code", found.Error.Code, "why", found.Error.Message)
		return nil, nil
	}
	var list []dahuaFile
	for range searchPages {
		answer, err := d.call("mediaFileFind.findNextFile", map[string]any{"count": 100}, made.Result)
		if err != nil {
			return nil, err
		}
		var page struct{ Infos []dahuaFile }
		if len(answer.Params) > 0 && json.Unmarshal(answer.Params, &page) != nil {
			return nil, cameraFault{"app port: unreadable list"}
		}
		for _, f := range page.Infos {
			var err1, err2 error
			f.start, err1 = time.Parse(imouTime, f.StartTime)
			f.end, err2 = time.Parse(imouTime, f.EndTime)
			if err1 != nil || err2 != nil {
				return nil, cameraFault{"app port: unreadable time"}
			}
			// They go back to the camera when it plays, so a made-up one must never take their place.
			if f.Disk == nil || f.Cluster == nil || min(*f.Disk, *f.Cluster, f.Partition) < 0 || *f.Disk > math.MaxUint16 || max(*f.Cluster, f.Partition) > math.MaxUint32 {
				return nil, cameraFault{"app port: a recording without its place on the card"}
			}
			list = append(list, f)
		}
		if len(page.Infos) < 100 {
			break
		}
	}
	slices.SortFunc(list, func(x, y dahuaFile) int { return x.start.Compare(y.start) })
	return list, nil
}

func (c *onvifConn) portRecordings(ctx context.Context, from, until time.Time) ([]span, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*searchWait)
	defer cancel()
	addr, err := c.streamURL(ctx, c.profiles[0].Token)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(addr)
	if err != nil {
		return nil, errUnsupported // the error would show the password
	}
	channel, err := strconv.Atoi(firstNonEmpty(u.Query().Get("channel"), "1"))
	if err != nil || channel < 1 || channel > 255 {
		return nil, errUnsupported
	}
	d, err := openDahua(ctx, u.Hostname(), c.cam)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	wall, err := d.wallAhead()
	if errors.As(err, new(cameraFault)) {
		wall, err = c.wallAhead(ctx)
	}
	if err != nil {
		return nil, err
	}
	files, err := d.files(channel-1, from.Add(wall).UTC(), until.Add(wall).UTC())
	if err != nil {
		return nil, err
	}
	play := func(ctx context.Context, at time.Time) (string, error) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", err
		}
		context.AfterFunc(ctx, func() { l.Close() })
		go func() {
			for {
				player, err := l.Accept()
				if err != nil {
					return
				}
				go func() {
					defer player.Close()
					if err := playDahua(ctx, player, u.Hostname(), c.cam, channel, files, at.Add(wall).UTC()); err != nil && ctx.Err() == nil {
						slog.Info("the app port stopped playing", "camera", c.cam.ID, "err", err)
					}
				}()
			}
		}()
		return "tcp://" + l.Addr().String(), nil
	}
	var list []span
	for _, f := range files {
		list = append(list, span{f.start.Add(-wall).Unix(), f.end.Add(-wall).Unix(), len(f.Events) > 0 || slices.Contains(f.Flags, "Event"), play})
	}
	return list, nil
}

// playDahua writes the recording from a moment on, as far as it goes without a gap, in Dahua's own format, which ffmpeg reads.
func playDahua(ctx context.Context, player io.Writer, host string, cam camera, channel int, files []dahuaFile, at time.Time) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d, err := openDahua(ctx, host, cam)
	if err != nil {
		return err
	}
	defer d.Close()
	go func() {
		for sleep(ctx, 20*time.Second) {
			d.send(dahuaHead{0: dahuaAlive}, nil)
		}
	}()
	for {
		i := slices.IndexFunc(files, func(f dahuaFile) bool { return !f.start.After(at.Add(2*time.Second)) && f.end.After(at) })
		if i < 0 {
			return nil
		}
		if err := d.play(ctx, player, host, channel, files[i], later(at, files[i].start)); err != nil {
			return err
		}
		at = files[i].end
	}
}

// play asks on this connection for a part of a file, which comes on a second one.
func (d *dahuaConn) play(ctx context.Context, player io.Writer, host string, channel int, f dahuaFile, at time.Time) error {
	video, err := dialDahua(ctx, host)
	if err != nil {
		return err
	}
	defer video.Close()
	if d.texts {
		const get = "Method:GetParameterNames\r\nParameterName:Dahua.Device.Network."
		const passive = "ParameterName:Dahua.Device.Network.ControlConnection.Passive\r\n"
		made, err := d.text("Method:AddObject\r\n" + passive + "ConnectProtocol:0\r\n")
		if err != nil {
			return err
		}
		id, err := strconv.Atoi(made["ConnectionID"])
		if err != nil {
			return cameraFault{"app port: no connection to play on"}
		}
		defer func() {
			d.tell(fmt.Sprintf(get+"PlayBack.Stop\r\nchannel:%d\r\nConnectionID:%d\r\n", channel, id))
			d.tell(fmt.Sprintf("Method:DeleteObject\r\n"+passive+"ConnectionID:%d\r\n", id))
		}()
		if _, err := video.text(fmt.Sprintf(get+"ControlConnection.AckSubChannel\r\nSessionID:%d\r\nConnectionID:%d\r\nEncrypt:0\r\n", d.session, id)); err != nil {
			return err
		}
		clock := func(t time.Time) string { // Go has no layout for an hour of one digit
			return fmt.Sprintf("%d&%d&%d&%d&%d&%d", t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second())
		}
		if _, err := d.text(fmt.Sprintf(get+"PlayBack.General\r\nchannel:%d\r\nConnectionID:%d\r\nStartTime:%s\r\nEndTime:%s\r\nDriveNo:%d\r\nClusterNo:%d\r\nHint:%d\r\n"+
			"Type:0\r\nIFrames:0\r\nIsTime:1\r\nOffLength:0\r\nDirection:0\r\nRecordStream:0\r\n",
			channel, id, clock(at), clock(f.end), *f.Disk, *f.Cluster, max(f.Partition, 1))); err != nil {
			return err
		}
	} else {
		bind := dahuaHead{0: dahuaBind, 12: 2, 13: byte(channel)}
		binary.LittleEndian.PutUint32(bind[8:], d.session)
		if err := video.send(bind, nil); err != nil {
			return err
		}
		if head, _, err := video.next(); err != nil || head[0] != dahuaBind {
			return cameraFault{fmt.Sprintf("app port: no second connection, 0x%02x %v", head[0], err)}
		}
		ask := dahuaHead{0: dahuaPlay, 8: byte(channel), 11: byte(at.Month()), 12: byte(at.Day()), 13: byte(at.Hour()), 14: byte(at.Minute()), 15: byte(at.Second()),
			16: byte(*f.Disk), 26: byte(*f.Disk >> 8), 27: 1}
		binary.LittleEndian.PutUint16(ask[9:], uint16(at.Year()))
		binary.LittleEndian.PutUint32(ask[17:], uint32(*f.Cluster))
		binary.LittleEndian.PutUint32(ask[28:], dahuaClock(f.end))
		if err := d.send(ask, nil); err != nil {
			return err
		}
		defer d.send(dahuaHead{0: dahuaStop, 8: byte(channel)}, nil)
	}
	for {
		head, part, err := video.next()
		if err != nil {
			return fmt.Errorf("app port, video: %w", err)
		}
		if head[0] == dahuaPlayed && len(part) == 0 {
			return nil // the end of what was asked for
		}
		if head[0] == dahuaPlayed || head[0] == dahuaLive {
			if _, err := player.Write(part); err != nil {
				return nil // the player has left
			}
		}
	}
}

// dahuaClock packs a time into 32 bits.
func dahuaClock(t time.Time) uint32 {
	return uint32(t.Year()-2000)<<26 | uint32(t.Month())<<22 | uint32(t.Day())<<17 | uint32(t.Hour())<<12 | uint32(t.Minute())<<6 | uint32(t.Second())
}
