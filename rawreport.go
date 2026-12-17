package main

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

// The "raw" action shows the merged report of a printer (and the last
// get_version answer) for diagnosis, with private values replaced. It is
// admin-only (plugin.yaml) and meant to be pasted into a bug report.

const (
	redacted    = "**REDACTED**"
	maxRawBytes = 256 << 10
)

// redactKeys: a text value under a key containing one of these is replaced.
// Only leaf values are replaced, objects and lists are always walked into (so
// "ipcam" stays an object although it contains "ip").
var redactKeys = []string{"url", "sn", "serial", "tutk", "uuid", "uid", "token", "code", "password", "ip", "ssid", "mac", "user", "file", "subtask_name", "path", "oss"}

// redactIDKeys name job and project IDs: text and numbers under them are replaced.
var redactIDKeys = []string{"task_id", "subtask_id", "project_id", "profile_id", "design_id", "model_id", "job_id"}

// plainValues are never private and stay readable ("disable" for rtsp_url).
var plainValues = map[string]bool{"": true, "0": true, "N/A": true, "enable": true, "disable": true}

// redactor replaces private values. The extra strings (serial number, access
// code, address of the printer) are replaced wherever they appear in a text.
type redactor struct{ secrets []string }

func newRedactor(secrets ...string) *redactor {
	r := &redactor{}
	for _, s := range secrets {
		if len(strings.TrimSpace(s)) >= 4 {
			r.secrets = append(r.secrets, strings.ToLower(s))
		}
	}
	return r
}

func hasAny(key string, list []string) bool {
	for _, k := range list {
		if strings.Contains(key, k) {
			return true
		}
	}
	return false
}

func (r *redactor) privateText(key, v string) bool {
	low := strings.ToLower(v)
	if strings.Contains(low, "://") {
		return true
	}
	for _, s := range r.secrets {
		if strings.Contains(low, s) {
			return true
		}
	}
	if plainValues[v] {
		return false
	}
	if harmlessKeys[strings.ToLower(key)] {
		return false
	}
	k := plainKey(key)
	return hasAny(k, redactKeys) || hasAny(k, redactIDKeys)
}

// harmlessKeys look private by their name but are not: exactly these keys
// stay readable (texts with "://" and the printer's own secrets are still
// replaced before this list is asked).
var harmlessKeys = map[string]bool{"gcode_file_prepare_percent": true, "ipcam_dev": true, "ipcam_record": true}

// plainKey lower-cases a key and keeps "gcode" (as in gcode_state) from
// matching "code".
func plainKey(key string) string {
	return strings.ReplaceAll(strings.ToLower(key), "gcode", "gc")
}

// privateNumber: numeric addresses ("ip": 1594493450) and job IDs.
func privateNumber(key string, v float64) bool {
	if v == 0 {
		return false
	}
	k := plainKey(key)
	return k == "ip" || strings.HasSuffix(k, "_ip") || k == "uid" || k == "user_id" || hasAny(k, redactIDKeys)
}

// walk returns a copy of v with the private leaves replaced; key is the name
// the value is found under (the list's name for list elements).
func (r *redactor) walk(v any, key string) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = r.walk(e, k)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = r.walk(e, key)
		}
		return out
	case string:
		if r.privateText(key, x) {
			return redacted
		}
		return x
	case float64:
		if privateNumber(key, x) {
			return redacted
		}
		return x
	}
	return v
}

// amsReport is the filament units in the shape of the printer's report (the
// plugin keeps them apart from the rest, see mergeAMS).
func (s *printState) amsReport() map[string]any {
	units := []any{}
	for _, id := range s.unitIDs() {
		u := s.units[id]
		m := map[string]any{"id": id}
		if model := s.unitModel(u); model != "" {
			m["model"] = model
		}
		if u.hasHumidity {
			m["humidity"] = u.humidity
		}
		if u.hasHumidityRaw {
			m["humidity_raw"] = u.humidityRaw
		}
		if u.hasTemp {
			m["temp"] = u.temp
		}
		trays := []any{}
		tids := make([]string, 0, len(u.trays))
		for t := range u.trays {
			tids = append(tids, t)
		}
		sort.Slice(tids, func(i, j int) bool { return numLess(tids[i], tids[j]) })
		for _, t := range tids {
			trays = append(trays, u.trays[t])
		}
		m["tray"] = trays
		units = append(units, m)
	}
	out := map[string]any{"ams": units}
	if s.trayNowSeen {
		out["tray_now"] = s.trayNow
	}
	return out
}

// rawReport is what the "raw" action returns for one printer. The state is
// copied while locked, the secrets of the printer are replaced everywhere.
func (p *printer) rawReport() map[string]any {
	p.mu.Lock()
	r := newRedactor(p.spec.Serial, p.spec.AccessCode, p.spec.Host)
	res := map[string]any{
		"print":   r.walk(p.st.print, ""),
		"ams":     r.walk(p.st.amsReport(), ""),
		"version": r.walk(nilIfEmpty(p.st.version), ""),
	}
	p.mu.Unlock()
	return limitRaw(res)
}

func nilIfEmpty(m map[string]any) any {
	if len(m) == 0 {
		return nil
	}
	return m
}

// limitRaw keeps the answer under maxRawBytes by leaving out the largest
// top-level entries of the print report; "omitted" lists them.
func limitRaw(res map[string]any) map[string]any {
	size := func(v any) int {
		b, err := json.Marshal(v)
		if err != nil {
			return 0
		}
		return len(b)
	}
	if size(res) <= maxRawBytes {
		return res
	}
	pr, _ := res["print"].(map[string]any)
	type entry struct {
		key  string
		size int
	}
	var list []entry
	for k, v := range pr {
		list = append(list, entry{k, size(v)})
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].size > list[j].size || list[i].size == list[j].size && list[i].key < list[j].key
	})
	var omitted []string
	for _, e := range list {
		if size(res) <= maxRawBytes {
			break
		}
		delete(pr, e.key)
		omitted = append(omitted, e.key+" ("+strconv.Itoa(e.size)+" bytes)")
		res["omitted"] = omitted
	}
	return res
}
