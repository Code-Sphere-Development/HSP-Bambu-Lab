package main

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// value is what a capability reports: Unknown/nil if the printer has not
// sent it yet.
type value struct {
	avail    pluginsdk.Availability
	reason   string // shown for an unavailable capability, "" otherwise
	reported map[string]any
}

var unknownValue = value{avail: pluginsdk.Unknown}

// with adds a further key to the reported state.
func (v value) with(key string, x any) value {
	v.reported[key] = x
	return v
}

func known(key string, v any) value {
	return value{avail: pluginsdk.Available, reported: map[string]any{key: v}}
}

// capDef is a capability with the function that reads its state from the
// merged printer state.
type capDef struct {
	cap   pluginsdk.Capability
	state func(*printState) value
}

func sensorCap(id, key, name, unit, hint string, diag bool) pluginsdk.Capability {
	c := pluginsdk.Capability{ExternalID: id, Key: key, Name: name, Type: pluginsdk.TypeSensor, DisplayHint: hint, Diagnostic: diag}
	if unit != "" {
		c.Attributes = map[string]any{"unit": unit}
	}
	return c
}

func numberState(key string, f func(float64) float64) func(*printState) value {
	return func(s *printState) value {
		v, ok := s.num(key)
		if !ok {
			return unknownValue
		}
		return known("value", f(v))
	}
}

const (
	keyCamera   = "camera"
	keyLiveview = "liveview_camera"
)

// liveviewLabel names a live-view camera id: 4 is the main camera, 5 the
// BirdsEye camera, any other id is shown by its number.
func liveviewLabel(locale string, n int) string {
	if l := text(locale, "liveview_"+strconv.Itoa(n)); l != "" && (n == 4 || n == 5) {
		return l
	}
	return textf(locale, "liveview_n", n)
}

func ident(v float64) float64 { return v }

func intVal(v float64) float64 { return math.Round(v) }

// defs lists all capabilities of a printer for its current state. The list
// grows when the printer reports a chamber temperature or AMS slots.
func defs(sp spec, locale string, s *printState) []capDef {
	id := func(k string) string { return sp.Serial + "/" + k }
	t := func(k string) string { return text(locale, k) }
	var out []capDef
	add := func(c pluginsdk.Capability, f func(*printState) value) { out = append(out, capDef{c, f}) }

	// Connection (reported by the plugin itself, see printer.flush).
	add(pluginsdk.Capability{ExternalID: id("online"), Key: "online", Name: t("online"), Type: pluginsdk.TypeBinarySensor, DisplayHint: "connectivity"}, nil)

	stateCap := sensorCap(id("state"), "state", t("state"), "", "", false)
	// device_type tells the platform this is a printer; without it the type
	// would follow the work light.
	stateCap.Attributes = map[string]any{"value_labels": labels(locale, "gcode_"), "device_type": "printer"}
	add(stateCap, func(s *printState) value {
		v, ok := s.str("gcode_state")
		if !ok || v == "" {
			return unknownValue
		}
		return known("value", strings.ToLower(v))
	})

	stageCap := sensorCap(id("stage"), "stage", t("stage"), "", "", false)
	stageCap.Attributes = map[string]any{"value_labels": labels(locale, "stage_")}
	add(stageCap, func(s *printState) value {
		v, ok := s.num("stg_cur")
		if !ok {
			return unknownValue
		}
		if v < 0 {
			v = 255 // some firmware reports -1 for idle
		}
		return known("value", fmt.Sprint(int(v)))
	})

	add(sensorCap(id("progress"), "progress", t("progress"), "%", "", false), numberState("mc_percent", intVal))
	add(sensorCap(id("remaining"), "remaining", t("remaining"), "min", "", false), numberState("mc_remaining_time", intVal))
	add(sensorCap(id("layer"), "layer", t("layer"), "", "", false), numberState("layer_num", intVal))
	add(sensorCap(id("total_layers"), "total_layers", t("total_layers"), "", "", false), numberState("total_layer_num", intVal))
	add(sensorCap(id("file"), "file", t("file"), "", "", false), func(s *printState) value {
		for _, k := range []string{"subtask_name", "gcode_file"} {
			if v, ok := s.str(k); ok && v != "" {
				return known("value", v)
			}
		}
		if _, ok := s.str("gcode_file"); ok {
			return known("value", "")
		}
		return unknownValue
	})

	temp := func(key, name, field string) {
		add(sensorCap(id(key), key, t(name), "°C", "temperature", false), numberState(field, round1))
	}
	temp("nozzle", "nozzle", "nozzle_temper")
	temp("nozzle_target", "nozzle_target", "nozzle_target_temper")
	temp("bed", "bed", "bed_temper")
	temp("bed_target", "bed_target", "bed_target_temper")
	if enclosedModels[modelName(sp.Model, sp.Serial)] || s.hasChamber() {
		add(sensorCap(id("chamber"), "chamber", t("chamber"), "°C", "temperature", false), func(s *printState) value {
			v, ok := s.chamber()
			if !ok {
				return unknownValue
			}
			return known("value", round1(v))
		})
	}

	fan := func(key, name, field string, diag bool) {
		add(sensorCap(id(key), key, t(name), "%", "", diag), numberState(field, fanPercent))
	}
	fan("fan_part", "fan_part", "cooling_fan_speed", false)
	fan("fan_aux", "fan_aux", "big_fan1_speed", false)
	fan("fan_chamber", "fan_chamber", "big_fan2_speed", false)
	fan("fan_heatbreak", "fan_heatbreak", "heatbreak_fan_speed", true)

	add(sensorCap(id("wifi"), "wifi", t("wifi"), "dBm", "", true), func(s *printState) value {
		v, ok := s.str("wifi_signal")
		if !ok {
			return unknownValue
		}
		f, ok := wifiDBm(v)
		if !ok {
			return unknownValue
		}
		return known("value", f)
	})

	errCap := sensorCap(id("error"), "error", t("error"), "", "", false)
	errCap.Attributes = map[string]any{"value_labels": map[string]string{"none": t("none")}, "featured": true}
	hasErrors := func(s *printState) (bool, bool) {
		_, ok1 := s.print["hms"]
		_, ok2 := s.print["print_error"]
		return len(s.errors()) > 0, ok1 || ok2
	}
	add(errCap, func(s *printState) value {
		bad, ok := hasErrors(s)
		if !ok {
			return unknownValue
		}
		if !bad {
			return known("value", "none")
		}
		v := known("value", strings.Join(s.errors(), ", "))
		v.reported["problem"] = true
		return v
	})
	add(pluginsdk.Capability{ExternalID: id("has_error"), Key: "has_error", Name: t("has_error"), Type: pluginsdk.TypeBinarySensor, DisplayHint: "binary_sensor"},
		func(s *printState) value {
			bad, ok := hasErrors(s)
			if !ok {
				return unknownValue
			}
			return known("on", bad)
		})

	out = append(out, hmsDefs(sp, locale, s)...)

	add(pluginsdk.Capability{ExternalID: id("print_event"), Key: "print_event", Name: t("print_event"), Type: pluginsdk.TypeEvent,
		Attributes: map[string]any{"value_labels": labels(locale, "event_")}},
		func(s *printState) value {
			if s.ev.seq == 0 {
				return unknownValue
			}
			return known("event", s.ev.name).with("seq", float64(s.ev.seq))
		})

	add(pluginsdk.Capability{ExternalID: id("light"), Key: "light", Name: t("light"), Type: pluginsdk.TypeSwitch, DisplayHint: "light", ConfirmsState: true},
		func(s *printState) value {
			on, ok := s.light()
			if !ok {
				return unknownValue
			}
			return known("on", on)
		})
	for _, b := range []string{"pause", "resume", "stop"} {
		add(pluginsdk.Capability{ExternalID: id(b), Key: b, Name: t(b), Type: pluginsdk.TypeButton}, nil)
	}
	add(pluginsdk.Capability{ExternalID: id("speed"), Key: "speed", Name: t("speed"), Type: pluginsdk.TypeSelect, ConfirmsState: true,
		Attributes: map[string]any{"options": []string{"1", "2", "3", "4"}, "value_labels": labels(locale, "speed_")}},
		func(s *printState) value {
			v, ok := s.num("spd_lvl")
			if !ok || v < 1 || v > 4 {
				return unknownValue
			}
			return known("option", fmt.Sprint(int(v)))
		})

	// Camera: for printers that report an ipcam.rtsp_url, even "disable". The
	// video is fetched from the printer itself, so without local access data
	// the capability says what is missing instead of being absent.
	if _, ok := s.rtspURL(); ok {
		add(pluginsdk.Capability{ExternalID: id(keyCamera), Key: keyCamera, Name: t("camera"), Type: pluginsdk.TypeCamera},
			func(s *printState) value {
				url, ok := s.rtspURL()
				switch {
				case !ok:
					return unknownValue
				case !sp.hasLocal():
					return value{avail: pluginsdk.Unavailable, reason: text(locale, "reason_camera_cloud")}
				case url == "disable":
					return value{avail: pluginsdk.Unavailable, reason: text(locale, "reason_camera_off")}
				case !strings.HasPrefix(url, "rtsps://"):
					return value{avail: pluginsdk.Unavailable, reason: text(locale, "reason_camera_url")}
				}
				return value{avail: pluginsdk.Available}
			})
	}
	if jpegCamera(sp, s) {
		// P1/A1: still images over TCP port 6000 (jpegcam.go), shown as video.
		add(pluginsdk.Capability{ExternalID: id(keyCamera), Key: keyCamera, Name: t("camera"), Type: pluginsdk.TypeCamera},
			func(s *printState) value {
				if !sp.hasLocal() {
					return value{avail: pluginsdk.Unavailable, reason: text(locale, "reason_camera_cloud")}
				}
				return value{avail: pluginsdk.Available}
			})
	}
	if cams := s.liveviewCams(); len(cams) > 1 {
		opts := make([]string, len(cams))
		lbl := map[string]string{}
		for i, n := range cams {
			opts[i] = strconv.Itoa(n)
			lbl[opts[i]] = liveviewLabel(locale, n)
		}
		add(pluginsdk.Capability{ExternalID: id(keyLiveview), Key: keyLiveview, Name: t(keyLiveview), Type: pluginsdk.TypeSelect, ConfirmsState: true,
			Attributes: map[string]any{"options": opts, "value_labels": lbl}},
			func(s *printState) value {
				cur, ok := s.currentLiveview()
				if !ok || !slices.Contains(s.liveviewCams(), cur) {
					return unknownValue
				}
				return known("option", strconv.Itoa(cur))
			})
	}

	out = append(out, extraDefs(sp, locale, s)...)

	if s.trayNowSeen {
		activeCap := sensorCap(id("active_tray"), "active_tray", t("active_tray"), "", "", false)
		activeCap.Attributes = map[string]any{"value_labels": activeTrayLabels(locale, s)}
		add(activeCap, func(s *printState) value {
			if s.trayNow == "" {
				return unknownValue
			}
			return known("value", s.trayNow)
		})
	}

	for _, k := range s.trays() {
		model := ""
		if !k.ext {
			model = s.unitModel(s.units[k.unit])
		}
		out = append(out, trayDefs(sp.Serial, locale, k, model, s)...)
	}
	for _, uid := range s.unitIDs() {
		out = append(out, unitDefs(sp.Serial, locale, uid, s.units[uid], s.unitModel(s.units[uid]))...)
	}
	return out
}

// activeTrayLabels names the values of tray_now: 254 is the external spool,
// 255 none. 0-15 are labelled only for classic AMS units (id 0-3 with slots
// 0-3, value = unit*4 + slot); other AMS types (AMS HT, 3P ...) number their
// slots differently, so their values stay raw numbers instead of a wrong label.
func activeTrayLabels(locale string, s *printState) map[string]string {
	m := map[string]string{
		"254": text(locale, "ext"),
		"255": text(locale, "tray_none"),
	}
	for n := 0; n < 16; n++ {
		u := s.units[fmt.Sprint(n/4)]
		if u == nil {
			continue
		}
		classic := true
		for tid := range u.trays {
			if tid != "0" && tid != "1" && tid != "2" && tid != "3" {
				classic = false
			}
		}
		if classic {
			m[fmt.Sprint(n)] = textf(locale, "ams_slot", n/4+1, n%4+1)
		}
	}
	return m
}

// unitLabel names an AMS unit: built-in units (model "AMS 3P") by their type,
// the others by their number.
func unitLabel(locale, unit, model string) string {
	if model != "" {
		return model
	}
	n, err := strconv.Atoi(unit)
	if err != nil {
		return unit // unreachable: unit ids are validated in mergeAMS
	}
	if n >= 128 {
		return textf(locale, "amsht", n-127)
	}
	return textf(locale, "ams_unit", n+1)
}

// unitDefs are the sensors of one AMS unit (humidity index, temperature),
// present only when the unit reports them.
func unitDefs(serial, locale, uid string, u *amsUnit, model string) []capDef {
	var out []capDef
	label := unitLabel(locale, uid, model)
	base := fmt.Sprintf("%s/ams%s", serial, uid)
	// Newer firmware reports the humidity in percent (humidity_raw); the
	// 1-5 index is a separate, diagnostic capability used only without it. Its
	// direction is not verified, so it has no value_labels.
	if u.hasHumidityRaw {
		c := sensorCap(base+"/humidity", "ams"+uid+"_humidity", label+": "+text(locale, "ams_humidity"), "%", "humidity", false)
		out = append(out, capDef{c, func(s *printState) value {
			u := s.units[uid]
			if u == nil || !u.hasHumidityRaw {
				return unknownValue
			}
			return known("value", math.Round(u.humidityRaw))
		}})
	} else if u.hasHumidity {
		c := sensorCap(base+"/humidity_index", "ams"+uid+"_humidity_index", label+": "+text(locale, "ams_humidity_index"), "", "", true)
		out = append(out, capDef{c, func(s *printState) value {
			u := s.units[uid]
			if u == nil || !u.hasHumidity {
				return unknownValue
			}
			return known("value", math.Round(u.humidity))
		}})
	}
	if u.hasTemp {
		c := sensorCap(base+"/temperature", "ams"+uid+"_temperature", label+": "+text(locale, "ams_temperature"), "°C", "temperature", false)
		out = append(out, capDef{c, func(s *printState) value {
			u := s.units[uid]
			if u == nil || !u.hasTemp {
				return unknownValue
			}
			return known("value", round1(u.temp))
		}})
	}
	out = append(out, zoneDefs(serial, locale, uid, u, label)...)
	return out
}

// zoneDefs are the sensors of the drying zones of one unit: humidity in
// percent, temperature and the remaining drying time, each present once the
// zone reported it. A zone is named by its id plus one, like the zone numbers
// shown for the unit.
func zoneDefs(serial, locale, uid string, u *amsUnit, label string) []capDef {
	var out []capDef
	for _, zid := range u.zoneIDs() {
		z, zid := u.zones[zid], zid
		zl := label + " " + textf(locale, "ams_zone", zid+1) + ": "
		base := fmt.Sprintf("%s/ams%s/zone%d", serial, uid, zid)
		key := fmt.Sprintf("ams%s_zone%d_", uid, zid)
		read := func(pick func(*amsZone) (float64, bool), conv func(float64) float64) func(*printState) value {
			return func(s *printState) value {
				u := s.units[uid]
				if u == nil {
					return unknownValue
				}
				z := u.zones[zid]
				if z == nil {
					return unknownValue
				}
				v, ok := pick(z)
				if !ok {
					return unknownValue
				}
				return known("value", conv(v))
			}
		}
		if z.hasHumidity {
			out = append(out, capDef{sensorCap(base+"/humidity", key+"humidity", zl+text(locale, "ams_humidity"), "%", "humidity", false),
				read(func(z *amsZone) (float64, bool) { return z.humidity, z.hasHumidity }, math.Round)})
		}
		if z.hasTemp {
			out = append(out, capDef{sensorCap(base+"/temperature", key+"temperature", zl+text(locale, "ams_temperature"), "°C", "temperature", false),
				read(func(z *amsZone) (float64, bool) { return z.temp, z.hasTemp }, round1)})
		}
		if z.hasDryTime {
			out = append(out, capDef{sensorCap(base+"/dry_time", key+"dry_time", zl+text(locale, "ams_dry_time"), "min", "", true),
				read(func(z *amsZone) (float64, bool) { return z.dryTime, z.hasDryTime }, math.Round)})
		}
	}
	return out
}

func trayID(serial string, k trayKey) string {
	if k.ext {
		return serial + "/ext"
	}
	return fmt.Sprintf("%s/ams%s_%s", serial, k.unit, k.tray)
}

func trayLabel(locale string, k trayKey, model string) string {
	if k.ext {
		return text(locale, "ext")
	}
	if model != "" {
		slot, _ := strconv.Atoi(k.tray)
		return textf(locale, "ams_model_slot", model, slot+1)
	}
	slot, _ := strconv.Atoi(k.tray) // ids are validated in mergeAMS
	unit, _ := strconv.Atoi(k.unit)
	if unit >= 128 { // AMS HT has one slot
		return textf(locale, "amsht", unit-127)
	}
	return textf(locale, "ams", fmt.Sprint(unit+1), slot+1)
}

// trayDefs are the sensors of one filament slot: material, remaining
// percentage and color, plus the remaining weight and the product line once
// the slot reported them.
func trayDefs(serial, locale string, k trayKey, model string, st *printState) []capDef {
	base := trayID(serial, k)
	label := trayLabel(locale, k, model)
	t := func(key string) string { return label + ": " + text(locale, key) }
	list := []capDef{
		{sensorCap(base+"/material", "tray_material_"+traySuffix(k), t("material"), "", "", false), func(s *printState) value {
			m := s.trayData(k)
			if m == nil {
				return unknownValue
			}
			v, _ := m["tray_type"].(string)
			if _, ok := m["tray_type"]; !ok {
				return unknownValue
			}
			return known("value", v)
		}},
		{sensorCap(base+"/remaining", "tray_remaining_"+traySuffix(k), t("tray_remaining"), "%", "", false), func(s *printState) value {
			m := s.trayData(k)
			v, ok := toFloat(m["remain"])
			if m == nil || !ok || v < 0 || v > 100 {
				return unknownValue // -1: the AMS does not know (non-Bambu spool)
			}
			return known("value", math.Round(v))
		}},
		{sensorCap(base+"/color", "tray_color_"+traySuffix(k), t("color"), "", "", false), func(s *printState) value {
			m := s.trayData(k)
			if m == nil {
				return unknownValue
			}
			if _, ok := m["tray_color"]; !ok {
				return unknownValue
			}
			return known("value", trayColor(m["tray_color"]))
		}},
	}
	if st.trayHasField(k, "remain_g") {
		list = append(list, capDef{sensorCap(base+"/remaining_g", "tray_remaining_g_"+traySuffix(k), t("tray_remaining_g"), "g", "", false), func(s *printState) value {
			v, ok := toFloat(s.trayData(k)["remain_g"])
			if !ok || v < 0 {
				return unknownValue // -1: the AMS does not know
			}
			return known("value", math.Round(v))
		}})
	}
	if st.trayHasField(k, "sub_brands") {
		list = append(list, capDef{sensorCap(base+"/sub_brand", "tray_sub_brand_"+traySuffix(k), t("tray_sub_brand"), "", "", false), func(s *printState) value {
			v, _ := s.trayData(k)["tray_sub_brands"].(string)
			if strings.TrimSpace(v) == "" {
				return unknownValue
			}
			return known("value", strings.TrimSpace(v))
		}})
	}
	return list
}

func traySuffix(k trayKey) string {
	if k.ext {
		return "ext"
	}
	return k.unit + "_" + k.tray
}

// signature identifies the capability list (IDs and names); a change needs a
// new UpsertDevice.
func signature(d []capDef) string {
	ids := make([]string, len(d))
	for i, c := range d {
		ids[i] = c.cap.ExternalID + "=" + c.cap.Name
	}
	return strings.Join(ids, "|")
}
