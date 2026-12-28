package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/luongminhphu/buddy-vision/server/onvif"
)

// For Imou cameras whose memory card can't be read on the home network (dahuaport.go). Imou's service lists what is on it and gives an address
// to play it from, so the video comes back over the internet and counts towards the traffic Imou allows.

const imouTime = "2006-01-02 15:04:05"

var errImouNeeded = error(apiError{422, "imou_needed",
	"Chưa đọc được bản ghi của camera Imou qua mạng nhà. Nếu camera đang nằm trong app Imou, quản trị viên kết nối Imou trong Cài đặt để xem lại tại đây."})

// imouRecordings returns nil for a camera that is not linked to Imou.
func (a *app) imouRecordings(id string) (func(ctx context.Context, wall time.Duration, from, until time.Time) ([]span, error), error) {
	device, x, err := a.imouLink(id)
	if err != nil || device == "" {
		return nil, err
	}
	return func(ctx context.Context, wall time.Duration, from, until time.Time) ([]span, error) {
		clock := func(t time.Time) string { return t.Add(wall).UTC().Format(imouTime) }
		var list []span
		for page := range searchPages {
			var got struct {
				Records []struct{ BeginTime, EndTime, Type string }
			}
			err := a.imouCall(ctx, x, "queryLocalRecords", map[string]any{"deviceId": device, "channelId": "0", "beginTime": clock(from), "endTime": clock(until),
				"type": "All", "queryRange": fmt.Sprintf("%d-%d", page*100+1, page*100+100)}, &got)
			if errors.Is(err, imouFault("OP1019")) { // nothing in that time
				break
			}
			if err != nil {
				return nil, imouRefusal(err)
			}
			for _, r := range got.Records {
				begin, err1 := time.Parse(imouTime, r.BeginTime)
				end, err2 := time.Parse(imouTime, r.EndTime)
				if err1 != nil || err2 != nil {
					return nil, cameraFault{Reason: "search: unreadable time"}
				}
				list = append(list, span{Start: begin.Add(-wall).Unix(), End: end.Add(-wall).Unix(), Event: strings.EqualFold(r.Type, "Event")})
			}
			if len(got.Records) < 100 {
				break
			}
		}
		slices.SortFunc(list, func(x, y span) int { return int(x.Start - y.Start) })
		play := func(ctx context.Context, at time.Time) (string, error) {
			end := at.Unix()
			for _, s := range list { // as far as it goes without a gap
				if s.Start <= end+2 {
					end = max(end, s.End)
				}
			}
			params := map[string]any{"deviceId": device, "channelId": "0", "businessType": "localRecord", "streamType": "0", "beginTime": clock(at), "endTime": clock(time.Unix(end, 0))}
			var got struct{ URL string }
			if err := a.imouCall(ctx, x, "createVideoDownloadStreamUrl", params, &got); err != nil {
				return "", imouRefusal(err)
			}
			return imouAddress(got.URL, params["token"].(string))
		}
		for i := range list {
			list[i].play = play
		}
		return list, nil
	}, nil
}

// imouAddress opens the address, which comes sealed with the token that asked for it.
func imouAddress(sealed, token string) (string, error) {
	if strings.HasPrefix(sealed, "rtsp") {
		return sealed, nil
	}
	data, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return "", cameraFault{Reason: "imou: unreadable address"}
	}
	key := sha256.Sum256([]byte(token + "ENCRYPTKEY"))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	box, err := cipher.NewGCMWithRandomNonce(block) // the nonce is in front
	if err != nil {
		return "", err
	}
	plain, err := box.Open(nil, nil, data, nil)
	if err != nil {
		return "", cameraFault{Reason: "imou: unreadable address"}
	}
	return string(plain), nil
}

// wallAhead is wallClock by what the camera says over ONVIF.
// shortcut: a camera that tells only UTC is taken to be in this server's zone; ask for its zone when a home is in another.
func (c *onvifConn) wallAhead(ctx context.Context) (time.Duration, error) {
	r, err := c.client().SOAP(ctx, c.device, nsDevice, "GetSystemDateAndTime", "", false)
	if err != nil {
		return 0, err
	}
	t, ok := onvif.ParseUTC(r.Get("SystemDateAndTime", "LocalDateTime"))
	if !ok {
		_, zone := time.Now().Zone()
		return c.clockOffset + time.Duration(zone)*time.Second, nil
	}
	return time.Until(t).Round(time.Second), nil
}
