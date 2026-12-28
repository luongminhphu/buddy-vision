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
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Imou cameras refuse their recordings over ONVIF, RTSP and Dahua's HTTP API, but the port that the maker's own apps use
// is open. Dahua publishes nothing about it. The packets here have the values that open clients checked on real devices
// (BetterNVR, DahuaSharp); a wrong value is said to have restarted a recorder, so send nothing else. The port only lists
// the recordings: over RTSP the camera plays a file of its card by the path in that list (seen in cartao-camera).
//
// A packet is a head of 32 bytes, with the length of what follows at 4, little-endian.

const (
	dahuaLogin = 0xa0
	dahuaJSON  = 0xf6

	dahuaLongest = 16 << 20 // of one packet, or of one answer in parts
)

var dahuaPort = "37777" // a variable for the tests

type refusedPort camera // a key in vendorRefused beside the maker's own API

type dahuaHead [32]byte

type dahuaConn struct {
	net.Conn
	in      *bufio.Reader
	session uint32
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
	_, err := d.Write(append(head[:], body...))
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
		return head, nil, cameraFault{Reason: "app port: a packet too long"}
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
		return cameraFault{Reason: "app port: another kind of login"}
	}
	head, _, err := ask(dahuaHead{0: dahuaLogin, 1: 5, 24: 5, 25: 2, 27: 8, 30: 0xa1, 31: 0xaa}, dahuaPassword(cam, said["Realm"], said["Random"]))
	if err != nil {
		return fmt.Errorf("app port, login: %w", err)
	}
	switch result := binary.BigEndian.Uint16(head[8:]); result {
	case 0x0008:
	case 0x0303: // this account is logged in already, which passes
		return cameraFault{Reason: "app port: the account is in use"}
	default:
		return fmt.Errorf("%w: app port, login 0x%04x", errCameraAuth, result)
	}
	d.session, d.asked = binary.LittleEndian.Uint32(head[16:]), 1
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
			return out, cameraFault{Reason: "app port: an answer too long"}
		}
		if len(whole) < int(binary.LittleEndian.Uint32(head[16:])) {
			continue
		}
		delete(parts, of)
		out = dahuaAnswer{}
		if err := json.Unmarshal([]byte(strings.TrimRight(string(whole), "\x00\r\n ")), &out); err != nil {
			return out, cameraFault{Reason: "app port: unreadable answer to " + method}
		}
		if out.ID == id {
			return out, nil
		}
	}
}

// wallAhead is wallClock by what this port says. Not every camera tells its local time over ONVIF.
func (d *dahuaConn) wallAhead() (time.Duration, error) {
	answer, err := d.call("global.getCurrentTime", nil, nil)
	if err != nil {
		return 0, err
	}
	var now struct{ Time string }
	if answer.no() || json.Unmarshal(answer.Params, &now) != nil {
		return 0, cameraFault{Reason: "app port: no clock"}
	}
	return wallClock(imouTime, now.Time)
}

// dahuaFile is a recording on the card. Times are the camera's own, read as if they were UTC.
type dahuaFile struct {
	StartTime, EndTime string
	FilePath           string
	Flags, Events      []string
	start, end         time.Time
}

func (d *dahuaConn) files(channel int, from, until time.Time) ([]dahuaFile, error) {
	made, err := d.call("mediaFileFind.factory.create", nil, nil)
	if err == nil && made.no() {
		err = cameraFault{Reason: fmt.Sprintf("app port, no search: %d %s", made.Error.Code, made.Error.Message)}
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
			return nil, cameraFault{Reason: "app port: unreadable list"}
		}
		for _, f := range page.Infos {
			var err1, err2 error
			f.start, err1 = time.Parse(imouTime, f.StartTime)
			f.end, err2 = time.Parse(imouTime, f.EndTime)
			if err1 != nil || err2 != nil {
				return nil, cameraFault{Reason: "app port: unreadable time"}
			}
			if !strings.HasPrefix(f.FilePath, "/") {
				return nil, cameraFault{Reason: "app port: a recording without its path"}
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
		at = at.Add(wall).UTC()
		i := slices.IndexFunc(files, func(f dahuaFile) bool { return f.end.After(at.Add(2 * time.Second)) }) // the last moment of a file shows nothing
		if i < 0 {
			i = len(files) - 1
		}
		u, f := *u, files[i]
		at = later(at, f.start)
		u.Path, u.RawPath, u.RawQuery = f.FilePath, f.FilePath, ""
		// Some cameras say nothing at the end of a file, so the relay ends it.
		return replayAt(ctx, u.String(), fmt.Sprintf("Range: npt=%.3f-\r\n", at.Sub(f.start).Seconds()), f.end.Sub(at)+2*time.Second)
	}
	var list []span
	for _, f := range files {
		list = append(list, span{f.start.Add(-wall).Unix(), f.end.Add(-wall).Unix(), len(f.Events) > 0 || slices.Contains(f.Flags, "Event"), play})
	}
	return list, nil
}
