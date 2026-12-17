package main

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

// maxTrays is the most slots one AMS unit may have (the AMS 3H has nine).
const maxTrays = 9

// rackAMSTypes names the built-in filament units by the low nibble of their
// "info" (ha-bambulab const.py RACK_AMS_TYPES); rackAMSModules does the same
// for their version modules (RACK_AMS_MODULES).
var (
	rackAMSTypes   = map[int]string{6: "AMS 3H", 7: "AMS 3P"}
	rackAMSModules = map[string]string{"n10a": "AMS 3H", "n11a": "AMS 3P"}
)

// amsInfo reads the "info" bits of an AMS unit: a hex string or a number
// (pybambu models.py _parse_ams_info).
func amsInfo(v any) (int, bool) {
	switch x := v.(type) {
	case string:
		n, err := strconv.ParseUint(strings.TrimSpace(x), 16, 63)
		return int(n), err == nil
	case float64:
		return intOf(x)
	}
	return 0, false
}

// unitModel is the type name of a built-in unit ("AMS 3P"), "" for every
// other unit. The unit's own info wins; a version module with an explicit id
// ("n11a/33" or "id": 33) is the fallback.
func (s *printState) unitModel(u *amsUnit) string {
	if u.model != "" {
		return u.model
	}
	for _, m := range s.modules() {
		name, _ := m["name"].(string)
		base, suffix, _ := strings.Cut(name, "/")
		model := rackAMSModules[base]
		if model == "" {
			continue
		}
		if id, ok := validID(suffix); ok && id == u.id {
			return model
		}
		if id, ok := validID(asString(m["id"])); ok && id == u.id && m["id"] != nil {
			return model
		}
	}
	return ""
}

// --- chamber, door, update, monitoring -----------------------------------------

// ctcTemp is the chamber temperature of newer firmware: device.ctc.info.temp
// packs the current value in the low and the target in the high 16 bits
// (pybambu models.py Temperature.print_update).
func (s *printState) ctcTemp() (float64, bool) {
	f, ok := toFloat(s.path("device", "ctc", "info", "temp"))
	if !ok || f < 0 || f > math.MaxUint32 || f != math.Trunc(f) {
		return 0, false
	}
	return float64(uint32(f) & 0xFFFF), true
}

// chamber is the chamber temperature: chamber_temper where the printer sends
// it, else the packed device.ctc value.
func (s *printState) chamber() (float64, bool) {
	if v, ok := s.num("chamber_temper"); ok {
		return v, true
	}
	return s.ctcTemp()
}

const statDoorOpen = 0x00800000 // print.stat: the door is open (Stat_Flag_Values.DOOR_OPEN)

// doorModels have the door sensor read from print.stat; ha-bambulab (models.py
// supports_feature DOOR_SENSOR) lists the H2 series, the P3C/H3C, the P2S and
// the X2D for it.
var doorModels = map[string]bool{"H2C": true, "H2D": true, "H2D Pro": true, "H2S": true, "P3C": true, "H3C": true, "P2S": true, "X2D": true}

// doorOpen reads print.stat, a hex string.
func (s *printState) doorOpen() (open, known bool) {
	v, ok := s.str("stat")
	if !ok {
		return false, false
	}
	n, err := strconv.ParseUint(strings.TrimSpace(v), 16, 64)
	if err != nil {
		return false, false
	}
	return n&statDoorOpen != 0, true
}

// updateAvailable reads upgrade_state.new_version_state: 1 means an update is
// available, 2 none (models.py Info.print_update); other values are unknown.
func (s *printState) updateAvailable() (avail, known bool) {
	n, ok := intOf(s.path("upgrade_state", "new_version_state"))
	if !ok || (n != 1 && n != 2) {
		return false, false
	}
	return n == 1, true
}

// xcamFlag reads a boolean of the print.xcam object.
func (s *printState) xcamFlag(key string) (on, known bool) {
	v, ok := s.path("xcam", key).(bool)
	return v, ok
}

// lightMode reads the mode of a lights_report node.
func (s *printState) lightMode(node string) (string, bool) {
	list, _ := s.print["lights_report"].([]any)
	for _, e := range list {
		m, ok := e.(map[string]any)
		if ok && m["node"] == node {
			mode, _ := m["mode"].(string)
			return mode, mode != ""
		}
	}
	return "", false
}

// usbFreeGiB is the free space of the USB storage: device.cam.tl_external_free_kb
// counts KiB and is only attributed to a USB device that device.storage lists
// (models.py HomeFlag.print_update).
func (s *printState) usbFreeGiB() (float64, bool) {
	list, _ := s.path("device", "storage").([]any)
	usb := false
	for _, e := range list {
		if m, ok := e.(map[string]any); ok && m["name"] == "usb" {
			usb = true
		}
	}
	if !usb {
		return 0, false
	}
	free, ok1 := toFloat(s.path("device", "cam", "tl_external_free_kb"))
	total, ok2 := toFloat(s.path("device", "cam", "tl_external_total_kb"))
	if !ok1 || !ok2 || free < 0 || total <= 0 || free > total {
		return 0, false
	}
	return round1(free / (1 << 20)), true
}

// --- hotend rack -----------------------------------------------------------------

const (
	rackFirstSlot = 16 // rack slots have the ids 16 and up
	rackMaxSlots  = 9  // the H3C holds nine tools, the P3C seven, the H2C six
)

// noteDevice picks the hotend entries out of a "device" object. Like pybambu
// (models.py HotendRack.print_update) a rack is only assumed once an entry has
// an id of 16 or more or the "exist" mask reaches bit 16; entries with an
// addr_id are the tools of a tool changer (slot = 16 + addr_id, mounted while
// their live id is below 16), the others the slots of a rack.
func (s *printState) noteDevice(dev map[string]any) {
	n, _ := dev["nozzle"].(map[string]any)
	if n == nil {
		return
	}
	tar, hasTar := intOf(n["tar_id"])
	if !hasTar {
		tar, hasTar = intOf(s.path("device", "nozzle", "tar_id"))
	}
	list, _ := n["info"].([]any)
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		id, ok := intOf(m["id"])
		if !ok {
			continue
		}
		if addr, ok := intOf(m["addr_id"]); ok && addr >= 0 && addr < rackMaxSlots {
			slot := rackFirstSlot + addr
			s.addrSeen = true
			if id < rackFirstSlot {
				s.mounted = slot
			} else if id == slot && s.mounted == slot {
				s.mounted = -1
			}
			s.vortek = true
			s.hotend(slot, m)
			continue
		}
		switch {
		case id >= rackFirstSlot && id < rackFirstSlot+2*rackMaxSlots:
			s.vortek = true
			s.hotend(id, m)
		case id < rackFirstSlot && hasTar && tar >= rackFirstSlot && tar < rackFirstSlot+2*rackMaxSlots:
			// The nozzle in the extruder belongs to the slot the rack says is mounted.
			if sn, ok := m["sn"].(string); ok && sn != "N/A" && m["type"] != nil && m["type"] != "" {
				s.hotend(tar, m)
			}
		}
	}
}

func (s *printState) hotend(slot int, entry map[string]any) {
	cur := s.hot[slot]
	if cur == nil {
		if len(s.hot) >= 2*rackMaxSlots {
			return
		}
		cur = map[string]any{}
		s.hot[slot] = cur
	}
	for k, v := range entry {
		cur[k] = v
	}
}

// rackExist is print.device.nozzle.exist: the bit of a rack slot is set while
// a hotend sits in it.
func (s *printState) rackExist() (uint64, bool) {
	f, ok := toFloat(s.path("device", "nozzle", "exist"))
	if !ok || f < 0 || f > 1<<53 || f != math.Trunc(f) {
		return 0, false
	}
	return uint64(f), true
}

// rackSlots lists the hotend slots in order, empty without a rack.
func (s *printState) rackSlots() []int {
	exist, _ := s.rackExist()
	if !s.vortek && exist < 1<<rackFirstSlot {
		return nil
	}
	out := make([]int, 0, len(s.hot))
	for slot := range s.hot {
		out = append(out, slot)
	}
	sort.Ints(out)
	return out
}

// hotendMounted says whether the slot holds the tool or nozzle that is in use.
func (s *printState) hotendMounted(slot int) bool {
	if s.addrSeen {
		return s.mounted == slot
	}
	tar, ok := intOf(s.path("device", "nozzle", "tar_id"))
	return ok && tar == slot
}

// hotendText describes a slot: "HS01 0,4 mm", with the locale's decimal sign.
func (s *printState) hotendText(locale string, slot int) (string, bool) {
	h := s.hot[slot]
	if h == nil {
		return "", false
	}
	exist, haveExist := s.rackExist()
	mounted := s.hotendMounted(slot)
	if haveExist && exist&(1<<uint(slot)) == 0 && !mounted {
		return text(locale, "hotend_empty"), true
	}
	typ, _ := h["type"].(string)
	typ = strings.TrimSpace(typ)
	d, haveD := toFloat(h["diameter"])
	if typ == "" && !haveD {
		return "", false
	}
	parts := []string{}
	if typ != "" {
		parts = append(parts, typ)
	}
	if haveD && d > 0 {
		ds := strconv.FormatFloat(math.Round(d*100)/100, 'f', -1, 64)
		if normalizeLocale(locale) == "de" {
			ds = strings.Replace(ds, ".", ",", 1)
		}
		parts = append(parts, ds+" mm")
	}
	if tool := s.toolProduct(slot); tool != "" {
		parts = append([]string{tool}, parts...)
	}
	out := strings.Join(parts, " ")
	if out == "" {
		return "", false
	}
	if mounted {
		out += " (" + text(locale, "hotend_mounted") + ")"
	}
	return out, true
}

func (s *printState) hotendWear(slot int) (float64, bool) {
	return toFloat(s.hot[slot]["wear"])
}

func hotendNumber(slot int) int { return slot - rackFirstSlot + 1 }

// toolProduct names a rack slot that holds a tool other than a hotend
// ("CraftTool"), "" for hotends. The firmware lists such a tool as version
// module "pcm<n>" (hotends are "he<n>") with the product name "CraftTool (6)";
// n counts the slots from 0.
func (s *printState) toolProduct(slot int) string {
	want := "pcm" + strconv.Itoa(slot-rackFirstSlot)
	for _, m := range s.modules() {
		if name, _ := m["name"].(string); name != want {
			continue
		}
		p, _ := m["product_name"].(string)
		if i := strings.Index(p, "("); i >= 0 {
			p = p[:i]
		}
		if p = strings.TrimSpace(p); p != "" && len(p) <= 40 {
			return p
		}
		return ""
	}
	return ""
}
