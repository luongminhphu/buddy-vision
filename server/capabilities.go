package main

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// What each camera can do, for building automations. It comes from what is already known, so no camera is asked.

type capability struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Has    string `json:"has"`    // yes | no | unknown. A camera that doesn't mention something may still have it.
	On     *bool  `json:"on"`     // nil when unknown, or when it has no switch
	SeenAt int64  `json:"seenAt"` // when it last reported this, 0 for never
}

var capabilities = []struct {
	id, label string
	option    *regexp.Regexp // on the ids of Advanced options
	rule      string         // the label of rules whose id doesn't say what they are
}{
	{"person", "Nhận diện người", regexp.MustCompile(`^vigi/PeopleDetection$|^dahua/.*(?i:human|people|person)|^imou/detection\.person\.|^hikvision.*/targetType$|^tapo/people_detection$`), ""},
	{"vehicle", "Nhận diện xe", regexp.MustCompile(`^vigi/VehicleDetection$|^dahua/.*ObjectTypes\.Vehicle$|^hikvision.*/targetType$|^tapo/vehicle_detection$`), ""},
	{"motion", "Phát hiện chuyển động", regexp.MustCompile(`^hikvision.*/motionDetection$|^dahua/MotionDetect\[0\]\.Enable$|^vigi/MotionDetection$|^imou/detection\.motion\.|^tapo/motion_detection$`), ""},
	{"line", "Vượt hàng rào ảo", regexp.MustCompile(`^hikvision.*/LineDetection/1$|^vigi/CrosslineDetection$`), "Vượt hàng rào ảo"},
	{"area", "Xâm nhập vùng", regexp.MustCompile(`^hikvision.*/FieldDetection/1$|^vigi/InvasionDetection$`), "Xâm nhập vùng"},
	{"face", "Phát hiện khuôn mặt", regexp.MustCompile(`^hikvision.*/FaceDetect/1$`), "Phát hiện khuôn mặt"},
	{"sound", "Âm thanh bất thường", regexp.MustCompile(`^vigi/AudioAnomalyDetection$`), ""},
	{"speaker", "Loa", regexp.MustCompile(`(?i)/speakerVolume$`), ""},
	{"light", "Đèn", regexp.MustCompile(`/light_alarm_enabled$|/whiteLightBrightness$|^tapo/whitelamp$`), ""},
	{"siren", "Còi", regexp.MustCompile(`/sound_alarm_enabled$|^tapo/alarm$`), ""},
	{"output", "Ngõ ra nối thiết bị", regexp.MustCompile(`^relay/`), ""},
	{"turn", "Quay quét", regexp.MustCompile(`^ptz/`), ""},
	{"infrared", "Hồng ngoại", regexp.MustCompile(`/IrCutFilter$|/irLightBrightness$`), ""},
}

// Dahua's documents list motion, line crossing and zone entry for these, and no telling people or vehicles apart.
var noPeople = regexp.MustCompile(`^(DH-)?IPC-(HDW2230TP?-AS-S2|HFW2230SP?-S-S2)$`)

func capabilitiesOf(options []option, model string, turns *bool, seen map[string]int64, wired []gadget) []capability {
	list := make([]capability, 0, len(capabilities))
	smartOff := slices.ContainsFunc(options, func(o option) bool { return o.ID == "dahua/SmartMotionDetect[0].Enable" && o.Value == "false" })
	for _, k := range capabilities {
		c := capability{ID: k.id, Label: k.label, Has: "unknown", SeenAt: seen[k.id]}
		if k.id == "area" {
			c.SeenAt = seen["intrusion"]
		}
		switched := func(on bool) { // several rules: on when one of them is
			on = on || c.On != nil && *c.On
			c.Has, c.On = "yes", &on
		}
		if c.SeenAt > 0 {
			c.Has = "yes"
		}
		for _, o := range options {
			if o.Kind == "note" || !k.option.MatchString(o.ID) && (k.rule == "" || !strings.HasPrefix(o.Label, k.rule)) {
				continue
			}
			c.Has = "yes"
			if o.Kind == "toggle" {
				switched(o.Value == "true" && !(smartOff && strings.Contains(o.ID, "SmartMotionDetect")))
			}
		}
		for _, g := range wired {
			if g.Kind == k.id {
				switched(g.IsOn)
			}
		}
		if k.id == "turn" && turns != nil && c.Has == "unknown" {
			c.Has = map[bool]string{true: "yes", false: "no"}[*turns]
		}
		if (k.id == "person" || k.id == "vehicle") && c.Has == "unknown" && noPeople.MatchString(model) {
			c.Has = "no"
		}
		list = append(list, c)
	}
	return list
}

func (a *app) listCapabilities(w http.ResponseWriter, r *request) error {
	cameras, err := a.store.cameras()
	if err != nil {
		return err
	}
	checks, err := a.store.checks() // they hold the models
	if err != nil {
		return err
	}
	gadgets, err := a.store.gadgets()
	if err != nil {
		return err
	}
	seen := map[string]map[string]int64{}
	rows, err := a.store.db.Query(`SELECT camera_id, kind, max(at) FROM events GROUP BY camera_id, kind`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, kind string
		var at int64
		if err := rows.Scan(&id, &kind, &at); err != nil {
			return err
		}
		if seen[id] == nil {
			seen[id] = map[string]int64{}
		}
		seen[id][kind] = at
	}
	if err := rows.Err(); err != nil {
		return err
	}
	type row struct {
		CameraID string       `json:"cameraId"`
		ReadAt   int64        `json:"readAt"` // when its options were read, 0 for never
		Can      []capability `json:"can"`
	}
	list := []row{}
	for _, c := range cameras {
		if !r.scope.sees(c.ID) {
			continue
		}
		options, at, err := a.store.options(c.ID)
		if err != nil {
			return err
		}
		x := row{CameraID: c.ID}
		if options != nil {
			x.ReadAt = at.Unix()
		}
		var turns *bool
		a.mu.Lock()
		if conn := a.conns[c.ID].conn; conn != nil {
			if t := conn.traits.Load(); t != nil {
				turns = &t.panTilt
			}
		}
		a.mu.Unlock()
		wired := slices.DeleteFunc(slices.Clone(gadgets), func(g gadget) bool { return g.CameraID != c.ID })
		x.Can = capabilitiesOf(options, checks[c.ID].Model, turns, seen[c.ID], wired)
		if can := &x.Can[0]; can.ID == "person" && (can.Has != "yes" || can.On != nil && !*can.On) && a.findsPeople(c.ID) { // this server sees them in its pictures
			on := true
			can.Has, can.On = "yes", &on
		}
		for i := range x.Can {
			x.Can[i].Label = said(w, x.Can[i].Label)
		}
		list = append(list, x)
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}
