package main

import (
	"fmt"
	"strings"
)

// defaultLocale is used when the core sends no or an unknown language.
const defaultLocale = "de"

// normalizeLocale reduces the system language sent by the core ("de", "en",
// perhaps "de-DE") to a supported one; anything else becomes "de".
func normalizeLocale(locale string) string {
	l := strings.ToLower(strings.TrimSpace(locale))
	if i := strings.IndexAny(l, "-_"); i > 0 {
		l = l[:i]
	}
	if l == "de" || l == "en" {
		return l
	}
	return defaultLocale
}

var textDE = map[string]string{
	"online":             "Verbunden",
	"state":              "Druckstatus",
	"stage":              "Druckphase",
	"progress":           "Fortschritt",
	"remaining":          "Restzeit",
	"layer":              "Aktuelle Schicht",
	"total_layers":       "Schichten gesamt",
	"file":               "Dateiname",
	"nozzle":             "Düsentemperatur",
	"nozzle_target":      "Düse Zieltemperatur",
	"bed":                "Druckbetttemperatur",
	"bed_target":         "Druckbett Zieltemperatur",
	"chamber":            "Bauraumtemperatur",
	"fan_part":           "Bauteillüfter",
	"fan_aux":            "Zusatzlüfter",
	"fan_chamber":        "Bauraumlüfter",
	"fan_heatbreak":      "Hotend-Lüfter",
	"error":              "Fehler (HMS)",
	"has_error":          "Störung",
	"light":              "Kammerlicht",
	"pause":              "Pausieren",
	"resume":             "Fortsetzen",
	"stop":               "Stopp (bricht den Druck ab, vorher bestätigen)",
	"speed":              "Druckgeschwindigkeit",
	"camera":             "Kamera",
	"liveview_camera":    "Live-Ansicht: Kamera",
	"wifi":               "WLAN-Signal",
	"ams":                "AMS %s, Fach %d",
	"amsht":              "AMS HT %d",
	"ext":                "Externe Spule",
	"material":           "Material",
	"tray_remaining":     "Restmenge",
	"color":              "Farbe",
	"none":               "Keine Fehler",
	"active_tray":        "Aktiver AMS-Slot",
	"tray_none":          "Keiner",
	"ams_slot":           "AMS %d · Slot %d",
	"ams_unit":           "AMS %d",
	"ams_humidity":       "Luftfeuchtigkeit",
	"ams_humidity_index": "Feuchte-Index",
	"ams_temperature":    "Temperatur",

	"reason_auth":          "Zugangscode wird abgelehnt",
	"reason_pin":           "Zertifikat hat sich geändert",
	"reason_net":           "Drucker nicht erreichbar",
	"reason_cloud_login":   "Nicht an der Bambu-Cloud angemeldet",
	"reason_cloud_auth":    "Anmeldung abgelaufen: bitte bei der Bambu-Cloud neu anmelden",
	"reason_cloud_net":     "Bambu-Cloud nicht erreichbar",
	"reason_cloud_unbound": "Drucker gehört nicht zum angemeldeten Bambu-Konto",
	"reason_peer_offline":  "Drucker ist offline (laut Bambu-Cloud)",
	"reason_camera_off":    "Am Drucker „LAN Only Liveview“ einschalten (Einstellungen › Netzwerk)",
	"reason_camera_url":    "Der Drucker meldet keine verwendbare Kamera-Adresse",
	"reason_camera_cloud":  "Die Kamera ist nur bei lokaler Verbindung verfügbar",
	"liveview_4":           "Hauptkamera",
	"liveview_5":           "BirdsEye-Kamera",
	"liveview_n":           "Kamera %d",
	"reason_locked":        "Steuerung vom Drucker gesperrt (Autorisierungskontrolle); über die Cloud ist nur Lesen möglich",

	"gcode_idle":     "Bereit",
	"gcode_prepare":  "Vorbereitung",
	"gcode_running":  "Druckt",
	"gcode_pause":    "Pausiert",
	"gcode_finish":   "Fertig",
	"gcode_failed":   "Fehlgeschlagen",
	"speed_1":        "Leise",
	"speed_2":        "Standard",
	"speed_3":        "Sport",
	"speed_4":        "Ludicrous",
	"stage_0":        "Druckt",
	"stage_1":        "Druckbett-Nivellierung",
	"stage_2":        "Druckbett heizt vor",
	"stage_3":        "XY-Mechanik wird geprüft",
	"stage_4":        "Filamentwechsel",
	"stage_5":        "Pause (M400)",
	"stage_6":        "Pause: Filament leer",
	"stage_7":        "Hotend heizt",
	"stage_8":        "Extrusion wird kalibriert",
	"stage_9":        "Druckbett wird abgetastet",
	"stage_10":       "Erste Schicht wird geprüft",
	"stage_11":       "Druckplattentyp wird erkannt",
	"stage_12":       "Mikro-Lidar wird kalibriert",
	"stage_13":       "Druckkopf fährt Referenz an",
	"stage_14":       "Düse wird gereinigt",
	"stage_15":       "Extrudertemperatur wird geprüft",
	"stage_16":       "Vom Benutzer pausiert",
	"stage_17":       "Frontklappe offen",
	"stage_18":       "Lidar wird kalibriert",
	"stage_19":       "Extrusionsfluss wird kalibriert",
	"stage_20":       "Pause: Düsentemperatur-Störung",
	"stage_21":       "Pause: Druckbett-Temperaturstörung",
	"stage_255":      "Leerlauf",
	"stage_unknown":  "Unbekannte Phase",
	"model_unknown":  "Bambu-Lab-Drucker",
	"printer_prefix": "Bambu",
}

var textEN = map[string]string{
	"online":             "Connected",
	"state":              "Print state",
	"stage":              "Print stage",
	"progress":           "Progress",
	"remaining":          "Remaining time",
	"layer":              "Current layer",
	"total_layers":       "Total layers",
	"file":               "File name",
	"nozzle":             "Nozzle temperature",
	"nozzle_target":      "Nozzle target temperature",
	"bed":                "Bed temperature",
	"bed_target":         "Bed target temperature",
	"chamber":            "Chamber temperature",
	"fan_part":           "Part cooling fan",
	"fan_aux":            "Auxiliary fan",
	"fan_chamber":        "Chamber fan",
	"fan_heatbreak":      "Hotend fan",
	"error":              "Errors (HMS)",
	"has_error":          "Problem",
	"light":              "Chamber light",
	"pause":              "Pause",
	"resume":             "Resume",
	"stop":               "Stop (cancels the print, confirm first)",
	"speed":              "Print speed",
	"camera":             "Camera",
	"liveview_camera":    "Live view camera",
	"wifi":               "Wi-Fi signal",
	"ams":                "AMS %s, slot %d",
	"amsht":              "AMS HT %d",
	"ext":                "External spool",
	"material":           "Material",
	"tray_remaining":     "Remaining",
	"color":              "Color",
	"none":               "No errors",
	"active_tray":        "Active AMS slot",
	"tray_none":          "None",
	"ams_slot":           "AMS %d · slot %d",
	"ams_unit":           "AMS %d",
	"ams_humidity":       "Humidity",
	"ams_humidity_index": "Humidity index",
	"ams_temperature":    "Temperature",

	"reason_auth":          "Access code rejected",
	"reason_pin":           "Certificate has changed",
	"reason_net":           "Printer unreachable",
	"reason_cloud_login":   "Not logged in to the Bambu cloud",
	"reason_cloud_auth":    "Login expired: please log in to the Bambu cloud again",
	"reason_cloud_net":     "Bambu cloud unreachable",
	"reason_cloud_unbound": "The printer does not belong to the logged-in Bambu account",
	"reason_peer_offline":  "Printer is offline (according to the Bambu cloud)",
	"reason_camera_off":    "Enable “LAN Only Liveview” on the printer (Settings › Network)",
	"reason_camera_url":    "The printer reports no usable camera address",
	"reason_camera_cloud":  "The camera is only available with a local connection",
	"liveview_4":           "Main camera",
	"liveview_5":           "BirdsEye camera",
	"liveview_n":           "Camera %d",
	"reason_locked":        "Control locked by the printer (authorization control); only reading is possible through the cloud",

	"gcode_idle":     "Idle",
	"gcode_prepare":  "Preparing",
	"gcode_running":  "Printing",
	"gcode_pause":    "Paused",
	"gcode_finish":   "Finished",
	"gcode_failed":   "Failed",
	"speed_1":        "Silent",
	"speed_2":        "Standard",
	"speed_3":        "Sport",
	"speed_4":        "Ludicrous",
	"stage_0":        "Printing",
	"stage_1":        "Auto bed leveling",
	"stage_2":        "Heatbed preheating",
	"stage_3":        "Checking XY mechanics",
	"stage_4":        "Changing filament",
	"stage_5":        "Paused (M400)",
	"stage_6":        "Paused: filament ran out",
	"stage_7":        "Heating hotend",
	"stage_8":        "Calibrating extrusion",
	"stage_9":        "Scanning bed surface",
	"stage_10":       "Inspecting first layer",
	"stage_11":       "Identifying build plate type",
	"stage_12":       "Calibrating micro lidar",
	"stage_13":       "Homing toolhead",
	"stage_14":       "Cleaning nozzle tip",
	"stage_15":       "Checking extruder temperature",
	"stage_16":       "Paused by user",
	"stage_17":       "Front cover open",
	"stage_18":       "Calibrating lidar",
	"stage_19":       "Calibrating extrusion flow",
	"stage_20":       "Paused: nozzle temperature malfunction",
	"stage_21":       "Paused: heatbed temperature malfunction",
	"stage_255":      "Idle",
	"stage_unknown":  "Unknown stage",
	"model_unknown":  "Bambu Lab printer",
	"printer_prefix": "Bambu",
}

// text returns the name with the given key in the locale (normalized here).
func text(locale, key string) string {
	if normalizeLocale(locale) == "en" {
		return textEN[key]
	}
	return textDE[key]
}

// textf is text with fmt arguments.
func textf(locale, key string, args ...any) string {
	return fmt.Sprintf(text(locale, key), args...)
}

// labels returns the texts with the given key prefix as map suffix -> text,
// e.g. labels("de", "stage_") for the value_labels of the stage sensor.
func labels(locale, prefix string) map[string]string {
	src := textDE
	if normalizeLocale(locale) == "en" {
		src = textEN
	}
	out := map[string]string{}
	for k, v := range src {
		if rest, ok := strings.CutPrefix(k, prefix); ok && rest != "unknown" {
			out[rest] = v
		}
	}
	return out
}
