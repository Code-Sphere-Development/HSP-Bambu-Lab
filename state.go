package main

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// maxReport is the largest MQTT payload that is parsed.
const maxReport = 1 << 20

// printState is the merged "print" object of a printer's reports. The P1 and
// A1 series send only what changed, so reports are merged, never replaced.
type printState struct {
	print   map[string]any
	units   map[string]*amsUnit // AMS units by id ("0".."3", "128"...)
	trayNow string              // validated integer 0-255 as text, "" if invalid
	// trayNowSeen is set once the printer sent tray_now, valid or not.
	trayNowSeen bool

	// trayHas remembers which optional tray fields were valid once ("unit/tray/remain_g"),
	// so the capability does not come and go with the spool.
	trayHas map[string]bool

	// Hotend rack (device.nozzle.info, see hotend.go). The entries arrive as
	// partial updates, so they are kept per slot instead of as a replaced list.
	hot      map[int]map[string]any
	vortek   bool // an entry with id >= 16 was reported
	mounted  int  // slot of the mounted tool (entries with addr_id), -1 if none/unknown
	addrSeen bool

	// version is the last get_version answer (its "info" object); firmware and
	// product are the last non-empty values of the "ota" module.
	version  map[string]any
	firmware string
	product  string
}

type amsUnit struct {
	id    string
	trays map[string]map[string]any // by tray id "0".."3"

	// humidity is the index 1-5 ("humidity"), humidityRaw the relative
	// humidity in percent ("humidity_raw", newer firmware); temp is in °C
	// and only kept when positive (0 means no sensor/heater).
	humidity, humidityRaw, temp          float64
	hasHumidity, hasHumidityRaw, hasTemp bool

	// model is the built-in unit type of the printer (AMS 3P ...) taken from
	// the low nibble of the unit's "info", "" for all other units.
	model string

	// zones are the drying zones of newer units (AMS 3P, 3H ...), by zone_id.
	// A report may name only some zones and only some of their fields, so
	// every field is taken on its own and a zone is never dropped.
	zones map[int]*amsZone
}

// amsZone is one entry of an AMS unit's zone_info (ha-bambulab models.py,
// AMSInstance.zones): humidity_raw is the relative humidity in percent, temp
// is in °C and dry_time the remaining drying time in minutes; all three
// arrive as numbers or numeric strings.
type amsZone struct {
	humidity, temp, dryTime          float64
	hasHumidity, hasTemp, hasDryTime bool
}

// maxZones bounds the zone ids (0..maxZones-1) taken per unit.
const maxZones = 8

func newPrintState() *printState {
	return &printState{print: map[string]any{}, units: map[string]*amsUnit{}, trayHas: map[string]bool{}, hot: map[int]map[string]any{}, mounted: -1}
}

// apply merges one MQTT payload. It reports whether the payload was a
// status report ({"print": {"command": "push_status", ...}}); anything else
// (command acknowledgements, version info) is ignored.
func (s *printState) apply(payload []byte) bool {
	if len(payload) == 0 || len(payload) > maxReport {
		return false
	}
	var msg struct {
		Print map[string]any `json:"print"`
	}
	if json.Unmarshal(payload, &msg) != nil || msg.Print == nil {
		return false
	}
	if c, _ := msg.Print["command"].(string); c != "push_status" {
		return false
	}
	for k, v := range msg.Print {
		switch k {
		case "ams":
			if m, ok := v.(map[string]any); ok {
				s.mergeAMS(m)
			}
		case "vt_tray", "ipcam":
			// Only objects are taken for these.
			if nv, ok := v.(map[string]any); ok {
				s.mergeObject(k, nv)
			}
			if k == "vt_tray" {
				if m, ok := s.print[k].(map[string]any); ok {
					s.noteTray(trayKey{ext: true}, m)
				}
			}
		default:
			if k == "device" {
				if dev, ok := v.(map[string]any); ok {
					s.noteDevice(dev)
				}
			}
			if nv, ok := v.(map[string]any); ok {
				s.mergeObject(k, nv)
			} else {
				s.print[k] = v
			}
		}
	}
	return true
}

// mergeObject merges a nested object into print[k]: partial updates must not
// drop the fields they do not mention. Objects are merged recursively, lists
// and scalars are replaced.
func (s *printState) mergeObject(k string, nv map[string]any) {
	if cur, ok := s.print[k].(map[string]any); ok {
		mergeMaps(cur, nv)
		return
	}
	s.print[k] = nv
}

func mergeMaps(dst, src map[string]any) {
	for k, v := range src {
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				mergeMaps(dm, sm)
				continue
			}
		}
		dst[k] = v
	}
}

// applyVersion takes the answer to get_version ({"info": {"command":
// "get_version", "module": [...]}}). It reports whether the payload was one.
func (s *printState) applyVersion(payload []byte) bool {
	if len(payload) == 0 || len(payload) > maxReport || !bytesContains(payload, `"get_version"`) {
		return false
	}
	var msg struct {
		Info map[string]any `json:"info"`
	}
	if json.Unmarshal(payload, &msg) != nil || msg.Info == nil {
		return false
	}
	if c, _ := msg.Info["command"].(string); c != "get_version" {
		return false
	}
	mods, _ := msg.Info["module"].([]any)
	if len(mods) == 0 {
		return false
	}
	s.version = msg.Info
	if ota := s.module("ota"); ota != nil {
		if v, _ := ota["sw_ver"].(string); strings.TrimSpace(v) != "" {
			s.firmware = strings.TrimSpace(v)
		}
		if v, _ := ota["product_name"].(string); strings.TrimSpace(v) != "" {
			s.product = strings.TrimSpace(v)
		}
	}
	return true
}

func bytesContains(b []byte, sub string) bool { return strings.Contains(string(b), sub) }

// module returns the first version module with the given name, nil if none.
func (s *printState) module(name string) map[string]any {
	for _, e := range s.modules() {
		if n, _ := e["name"].(string); n == name {
			return e
		}
	}
	return nil
}

func (s *printState) modules() []map[string]any {
	list, _ := s.version["module"].([]any)
	var out []map[string]any
	for _, e := range list {
		if m, ok := e.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// path reads a nested value of the merged report ("device", "ctc", "info").
func (s *printState) path(keys ...string) any {
	var cur any = s.print
	for _, k := range keys {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[k]
	}
	return cur
}

// intOf reads a whole number from a JSON value (number or numeric string).
func intOf(v any) (int, bool) {
	f, ok := toFloat(v)
	if !ok || f != math.Trunc(f) || f < math.MinInt32 || f > math.MaxInt32 {
		return 0, false
	}
	return int(f), true
}

// noteTray remembers which optional fields of a slot were valid once.
func (s *printState) noteTray(k trayKey, m map[string]any) {
	pre := k.unit + "/" + k.tray + "/"
	if k.ext {
		pre = "ext/"
	}
	if f, ok := toFloat(m["remain_g"]); ok && f >= 0 {
		s.trayHas[pre+"remain_g"] = true
	}
	if v, _ := m["tray_sub_brands"].(string); strings.TrimSpace(v) != "" {
		s.trayHas[pre+"sub_brands"] = true
	}
}

func (s *printState) trayHasField(k trayKey, field string) bool {
	if k.ext {
		return s.trayHas["ext/"+field]
	}
	return s.trayHas[k.unit+"/"+k.tray+"/"+field]
}

// validID accepts 1-3 digits with a value of 0-255 and returns it in
// canonical form; anything else (printer input ends up in IDs and keys) is
// rejected.
func validID(v string) (string, bool) {
	if len(v) == 0 || len(v) > 3 {
		return "", false
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return "", false
		}
	}
	n, err := strconv.Atoi(v)
	if err != nil || n > 255 {
		return "", false
	}
	return strconv.Itoa(n), true
}

func asString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}

func (s *printState) mergeAMS(m map[string]any) {
	if v, ok := m["tray_now"]; ok {
		s.trayNowSeen = true
		s.trayNow, _ = validID(asString(v))
	}
	list, _ := m["ams"].([]any)
	for _, e := range list {
		um, ok := e.(map[string]any)
		if !ok {
			continue
		}
		id, ok := validID(asString(um["id"]))
		if !ok || len(s.units) >= 16 && s.units[id] == nil {
			continue
		}
		u := s.units[id]
		if u == nil {
			u = &amsUnit{id: id, trays: map[string]map[string]any{}}
			s.units[id] = u
		}
		if f, ok := toFloat(um["humidity"]); ok {
			u.humidity, u.hasHumidity = f, true
		}
		if f, ok := toFloat(um["humidity_raw"]); ok && f >= 0 && f <= 100 {
			u.humidityRaw, u.hasHumidityRaw = f, true
		}
		if f, ok := toFloat(um["temp"]); ok {
			u.temp, u.hasTemp = f, f > 0
		}
		u.mergeZones(um["zone_info"])
		trays, _ := um["tray"].([]any)
		for _, te := range trays {
			tm, ok := te.(map[string]any)
			if !ok {
				continue
			}
			tid, ok := validID(asString(tm["id"]))
			if !ok || len(u.trays) >= maxTrays && u.trays[tid] == nil {
				continue
			}
			cur := u.trays[tid]
			if cur == nil {
				cur = map[string]any{}
				u.trays[tid] = cur
			}
			for k, v := range tm {
				cur[k] = v
			}
			s.noteTray(trayKey{unit: id, tray: tid}, cur)
		}
		if v, ok := um["info"]; ok {
			if n, ok := amsInfo(v); ok {
				u.model = rackAMSTypes[n&0xF]
			}
		}
	}
	// ams_exist_bits is a hex bit mask of the connected AMS units 0-3.
	if bits, ok := m["ams_exist_bits"].(string); ok {
		if mask, err := strconv.ParseUint(strings.TrimSpace(bits), 16, 16); err == nil {
			for id := range s.units {
				if n, err := strconv.Atoi(id); err == nil && n >= 0 && n < 4 && mask&(1<<uint(n)) == 0 {
					delete(s.units, id)
				}
			}
		}
	}
}

// mergeZones takes the zone_info list of one unit report. The list is a
// partial report: zones and fields that are absent keep their last value.
func (u *amsUnit) mergeZones(v any) {
	list, _ := v.([]any)
	for _, e := range list {
		zm, ok := e.(map[string]any)
		if !ok {
			continue
		}
		f, ok := toFloat(zm["zone_id"])
		if !ok || f < 0 || f >= maxZones || f != math.Trunc(f) {
			continue
		}
		id := int(f)
		z := u.zones[id]
		if z == nil {
			z = &amsZone{}
			if u.zones == nil {
				u.zones = map[int]*amsZone{}
			}
			u.zones[id] = z
		}
		if f, ok := toFloat(zm["humidity_raw"]); ok && f >= 0 && f <= 100 {
			z.humidity, z.hasHumidity = f, true
		}
		if f, ok := toFloat(zm["temp"]); ok && f > 0 && f <= 100 {
			z.temp, z.hasTemp = f, true
		}
		if f, ok := toFloat(zm["dry_time"]); ok && f >= 0 {
			z.dryTime, z.hasDryTime = f, true
		}
	}
}

// zoneIDs lists the unit's zones in ascending order.
func (u *amsUnit) zoneIDs() []int {
	ids := make([]int, 0, len(u.zones))
	for id := range u.zones {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

// num reads a number that may be a JSON number or a numeric string.
func (s *printState) num(key string) (float64, bool) {
	return toFloat(s.print[key])
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, false
		}
		return x, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	}
	return 0, false
}

func (s *printState) str(key string) (string, bool) {
	v, ok := s.print[key].(string)
	return v, ok
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }

// fanPercent converts the printer's fan scale (0-15) to percent.
func fanPercent(v float64) float64 {
	p := math.Round(v / 15 * 100)
	return math.Max(0, math.Min(100, p))
}

// wifiDBm parses "-45dBm".
func wifiDBm(v string) (float64, bool) {
	return toFloat(strings.TrimSuffix(strings.TrimSpace(v), "dBm"))
}

// light reports the chamber light: on, and whether it was reported at all.
func (s *printState) light() (on, known bool) {
	list, _ := s.print["lights_report"].([]any)
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if m["node"] == "chamber_light" {
			mode, _ := m["mode"].(string)
			return mode == "on", mode != ""
		}
	}
	return false, false
}

// errors lists the active error codes: HMS entries and print_error, as
// upper-case hex groups ("0300_0100_0001_0001"), sorted and without repeats.
// Bambu Lab's wiki explains codes in this form.
func (s *printState) errors() []string {
	seen := map[string]bool{}
	var out []string
	add := func(c string) {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	if list, ok := s.print["hms"].([]any); ok {
		for _, e := range list {
			m, ok := e.(map[string]any)
			if !ok {
				continue
			}
			attr, ok1 := toFloat(m["attr"])
			code, ok2 := toFloat(m["code"])
			if !ok1 || !ok2 || attr < 0 || code < 0 || attr > math.MaxUint32 || code > math.MaxUint32 {
				continue
			}
			a, c := uint32(attr), uint32(code)
			add(fmt.Sprintf("%04X_%04X_%04X_%04X", a>>16, a&0xffff, c>>16, c&0xffff))
		}
	}
	if pe, ok := s.num("print_error"); ok && pe > 0 && pe <= math.MaxUint32 {
		e := uint32(pe)
		add(fmt.Sprintf("%04X_%04X", e>>16, e&0xffff))
	}
	sort.Strings(out)
	return out
}

// hasChamber says whether the report carries a chamber temperature.
func (s *printState) hasChamber() bool {
	_, ok := s.chamber()
	return ok
}

// trayKey identifies one filament slot; ext is the external spool.
type trayKey struct {
	unit, tray string
	ext        bool
}

// trays lists the known slots: AMS units ordered by id, slots by id, then the
// external spool.
func (s *printState) trays() []trayKey {
	var out []trayKey
	ids := make([]string, 0, len(s.units))
	for id := range s.units {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return numLess(ids[i], ids[j]) })
	for _, id := range ids {
		tids := make([]string, 0, len(s.units[id].trays))
		for t := range s.units[id].trays {
			tids = append(tids, t)
		}
		sort.Slice(tids, func(i, j int) bool { return numLess(tids[i], tids[j]) })
		for _, t := range tids {
			out = append(out, trayKey{unit: id, tray: t})
		}
	}
	if _, ok := s.print["vt_tray"].(map[string]any); ok {
		out = append(out, trayKey{ext: true})
	}
	return out
}

// unitIDs lists the AMS unit ids in order.
func (s *printState) unitIDs() []string {
	ids := make([]string, 0, len(s.units))
	for id := range s.units {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return numLess(ids[i], ids[j]) })
	return ids
}

func numLess(a, b string) bool {
	x, e1 := strconv.Atoi(a)
	y, e2 := strconv.Atoi(b)
	if e1 == nil && e2 == nil {
		return x < y
	}
	return a < b
}

func (s *printState) trayData(k trayKey) map[string]any {
	if k.ext {
		m, _ := s.print["vt_tray"].(map[string]any)
		return m
	}
	if u := s.units[k.unit]; u != nil {
		return u.trays[k.tray]
	}
	return nil
}

// trayColor turns "RRGGBBAA" into "#rrggbb"; empty or invalid gives "".
func trayColor(v any) string {
	c, _ := v.(string)
	if len(c) != 6 && len(c) != 8 {
		return ""
	}
	if _, err := strconv.ParseUint(c, 16, 32); err != nil {
		return ""
	}
	if len(c) == 8 && c[6:] == "00" {
		return "" // fully transparent: no spool
	}
	return "#" + strings.ToLower(c[:6])
}

const (
	funSignatureRequired = 0x20000000 // print.fun: MQTT commands must be signed
	flag3AuthControl     = 0x10       // print.flag3: authorization control is on
)

// signatureRequired says whether the printer demands signed commands (Bambu's
// "authorization control"). Commands without a signature are ignored then;
// reading works. print.fun is authoritative when the printer sends it, newer
// firmware with an empty fun signals it through flag3 (ha-bambulab pybambu
// models.py PrintFun, const.py Print_Fun_Values / Print_Flag3_Values). The
// plugin does not sign.
func (s *printState) signatureRequired() bool {
	if fun, ok := s.print["fun"].(string); ok && strings.TrimSpace(fun) != "" {
		n, err := strconv.ParseUint(strings.TrimSpace(fun), 16, 64)
		return err == nil && n&funSignatureRequired != 0
	}
	if f, ok := toFloat(s.print["flag3"]); ok && f >= 0 && f < 1<<53 {
		return uint64(f)&flag3AuthControl != 0
	}
	return false
}

// ipcamField reads a field of the merged print.ipcam object.
func (s *printState) ipcamField(key string) (any, bool) {
	m, _ := s.print["ipcam"].(map[string]any)
	v, ok := m[key]
	return v, ok
}

// rtspURL returns print.ipcam.rtsp_url; ok is false if the printer did not
// report the field at all ("disable" is reported as is).
func (s *printState) rtspURL() (string, bool) {
	v, ok := s.ipcamField("rtsp_url")
	str, isStr := v.(string)
	return strings.TrimSpace(str), ok && isStr
}

// liveviewCams lists the camera ids the printer offers for the live view
// (print.ipcam.support_liveview_cams), ascending and without repeats. Only
// integers 0-255 are taken.
func (s *printState) liveviewCams() []int {
	v, _ := s.ipcamField("support_liveview_cams")
	list, _ := v.([]any)
	var out []int
	for _, e := range list {
		f, ok := toFloat(e)
		if !ok || f < 0 || f > 255 || f != math.Trunc(f) {
			continue
		}
		if n := int(f); !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	sort.Ints(out)
	return out
}

// currentLiveview is print.ipcam.current_liveview.
func (s *printState) currentLiveview() (int, bool) {
	v, _ := s.ipcamField("current_liveview")
	f, ok := toFloat(v)
	if !ok || f < 0 || f > 255 || f != math.Trunc(f) {
		return 0, false
	}
	return int(f), true
}
