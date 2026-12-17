package main

import (
	"fmt"
	"strings"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

func binaryCap(id, key, name, hint string, diag bool) pluginsdk.Capability {
	return pluginsdk.Capability{ExternalID: id, Key: key, Name: name, Type: pluginsdk.TypeBinarySensor, DisplayHint: hint, Diagnostic: diag}
}

func boolState(f func(*printState) (bool, bool)) func(*printState) value {
	return func(s *printState) value {
		on, ok := f(s)
		if !ok {
			return unknownValue
		}
		return known("on", on)
	}
}

// monitorFlags are the print.xcam switches shown as read-only binary sensors
// (key, text key, field).
var monitorFlags = [][3]string{
	{"monitor_spaghetti", "monitor_spaghetti", "spaghetti_detector"},
	{"monitor_first_layer", "monitor_first_layer", "first_layer_inspector"},
	{"monitor_marker", "monitor_marker", "buildplate_marker_detector"},
	{"monitor_printing", "monitor_printing", "printing_monitor"},
}

// extraDefs are the capabilities that exist only where the printer reports the
// matching field: print speed, nozzle, plate, firmware, update, door,
// monitoring, work light, USB storage and the hotends of a rack.
func extraDefs(sp spec, locale string, s *printState) []capDef {
	id := func(k string) string { return sp.Serial + "/" + k }
	t := func(k string) string { return text(locale, k) }
	var out []capDef
	add := func(c pluginsdk.Capability, f func(*printState) value) { out = append(out, capDef{c, f}) }

	if _, ok := s.num("spd_mag"); ok {
		add(sensorCap(id("speed_percent"), "speed_percent", t("speed_percent"), "%", "", false), numberState("spd_mag", intVal))
	}
	if _, ok := s.str("nozzle_type"); ok {
		add(sensorCap(id("nozzle_type"), "nozzle_type", t("nozzle_type"), "", "", false), func(s *printState) value {
			v, _ := s.str("nozzle_type")
			if strings.TrimSpace(v) == "" {
				return unknownValue
			}
			return known("value", strings.TrimSpace(v))
		})
	}
	if _, ok := s.num("nozzle_diameter"); ok {
		add(sensorCap(id("nozzle_diameter"), "nozzle_diameter", t("nozzle_diameter"), "mm", "", false), func(s *printState) value {
			v, ok := s.num("nozzle_diameter")
			if !ok || v <= 0 {
				return unknownValue
			}
			return known("value", v)
		})
	}
	if _, ok := s.num("plate_idx"); ok {
		add(sensorCap(id("plate"), "plate", t("plate"), "", "", true), func(s *printState) value {
			v, ok := s.num("plate_idx")
			if !ok || v <= 0 {
				return unknownValue
			}
			return known("value", intVal(v))
		})
	}
	if s.firmware != "" {
		add(sensorCap(id("firmware"), "firmware", t("firmware"), "", "", true), func(s *printState) value {
			if s.firmware == "" {
				return unknownValue
			}
			return known("value", s.firmware)
		})
	}
	if _, ok := s.updateAvailable(); ok {
		add(binaryCap(id("update_available"), "update_available", t("update_available"), "binary_sensor", true), boolState((*printState).updateAvailable))
	}
	if doorModels[modelName(sp.Model, sp.Serial)] {
		if _, ok := s.doorOpen(); ok {
			add(binaryCap(id("door"), "door", t("door"), "door", false), boolState((*printState).doorOpen))
		}
	}
	for _, m := range monitorFlags {
		field := m[2]
		if _, ok := s.xcamFlag(field); ok {
			add(binaryCap(id(m[0]), m[0], t(m[1]), "binary_sensor", true), boolState(func(s *printState) (bool, bool) { return s.xcamFlag(field) }))
		}
	}
	// The work light has no command in ha-bambulab (commands.py knows the
	// chamber, second chamber and heatbed light only): read-only. Its mode
	// "flashing" is reported as off.
	if _, ok := s.lightMode("work_light"); ok {
		add(binaryCap(id("work_light"), "work_light", t("work_light"), "binary_sensor", true), boolState(func(s *printState) (bool, bool) {
			mode, ok := s.lightMode("work_light")
			return mode == "on", ok
		}))
	}
	if _, ok := s.usbFreeGiB(); ok {
		add(sensorCap(id("usb_free"), "usb_free", t("usb_free"), "GiB", "", true), func(s *printState) value {
			v, ok := s.usbFreeGiB()
			if !ok {
				return unknownValue
			}
			return known("value", v)
		})
	}
	for _, slot := range s.rackSlots() {
		slot := slot
		n := hotendNumber(slot)
		// The keys stay hotend_<n>; only the name says what sits in the slot.
		nameKey, wearKey := "hotend", "hotend_wear"
		if s.toolProduct(slot) != "" {
			nameKey, wearKey = "tool", "tool_wear"
		}
		if _, ok := s.hotendText(locale, slot); ok {
			add(sensorCap(id(fmt.Sprintf("hotend_%d", n)), fmt.Sprintf("hotend_%d", n), textf(locale, nameKey, n), "", "", false), func(s *printState) value {
				v, ok := s.hotendText(locale, slot)
				if !ok {
					return unknownValue
				}
				return known("value", v)
			})
		}
		if _, ok := s.hotendWear(slot); ok {
			add(sensorCap(id(fmt.Sprintf("hotend_wear_%d", n)), fmt.Sprintf("hotend_wear_%d", n), textf(locale, wearKey, n), "", "", true), func(s *printState) value {
				v, ok := s.hotendWear(slot)
				if !ok {
					return unknownValue
				}
				return known("value", v)
			})
		}
	}
	return out
}
