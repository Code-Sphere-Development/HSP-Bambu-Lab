package main

import (
	"reflect"
	"testing"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

func TestStateMergesPartialReports(t *testing.T) {
	s := newPrintState()
	if !s.apply([]byte(fullReport)) {
		t.Fatal("full report rejected")
	}
	// P1/A1 style delta: only what changed.
	if !s.apply([]byte(`{"print":{"command":"push_status","mc_percent":43,"nozzle_temper":220.2,
"ams":{"ams":[{"id":"0","tray":[{"id":"0","remain":79}]}]}}}`)) {
		t.Fatal("delta rejected")
	}
	if v, _ := s.num("mc_percent"); v != 43 {
		t.Errorf("percent %v", v)
	}
	if v, _ := s.num("layer_num"); v != 12 {
		t.Errorf("layer lost in merge: %v", v)
	}
	tray := s.trayData(trayKey{unit: "0", tray: "0"})
	if tray["tray_type"] != "PLA" || tray["remain"] != float64(79) {
		t.Errorf("tray merge: %v", tray)
	}
}

func TestStateIgnoresOtherMessages(t *testing.T) {
	s := newPrintState()
	for _, m := range []string{
		``, `not json`, `{}`, `{"info":{"command":"get_version"}}`,
		`{"print":{"command":"gcode_line","result":"success"}}`,
		`{"print":{"gcode_state":"RUNNING"}}`, // no command
	} {
		if s.apply([]byte(m)) {
			t.Errorf("accepted %q", m)
		}
	}
	if len(s.print) != 0 {
		t.Errorf("state polluted: %v", s.print)
	}
	if s.apply(make([]byte, maxReport+1)) {
		t.Error("oversized payload accepted")
	}
}

func TestAMSUnitRemovedByExistBits(t *testing.T) {
	s := newPrintState()
	s.apply([]byte(`{"print":{"command":"push_status","ams":{"ams":[{"id":"0","tray":[{"id":"0"}]},{"id":"1","tray":[{"id":"0"}]}],"ams_exist_bits":"3"}}}`))
	if len(s.units) != 2 {
		t.Fatalf("units %d", len(s.units))
	}
	s.apply([]byte(`{"print":{"command":"push_status","ams":{"ams_exist_bits":"1"}}}`))
	if len(s.units) != 1 || s.units["0"] == nil {
		t.Errorf("units after removal: %v", s.units)
	}
}

func TestTraysOrder(t *testing.T) {
	s := newPrintState()
	s.apply([]byte(`{"print":{"command":"push_status","vt_tray":{"id":"254"},"ams":{"ams":[
{"id":"128","tray":[{"id":"0"}]},{"id":"1","tray":[{"id":"2"},{"id":"10"},{"id":"1"}]},{"id":"0","tray":[{"id":"3"}]}]}}}`))
	want := []trayKey{{unit: "0", tray: "3"}, {unit: "1", tray: "1"}, {unit: "1", tray: "2"}, {unit: "1", tray: "10"}, {unit: "128", tray: "0"}, {ext: true}}
	if got := s.trays(); !reflect.DeepEqual(got, want) {
		t.Errorf("trays %v, want %v", got, want)
	}
}

func TestStateCaps(t *testing.T) {
	s := newPrintState()
	s.apply([]byte(`{"print":{"command":"push_status","big_fan1_speed":"99","cooling_fan_speed":"x",
"hms":[{"attr":50331904,"code":65537},{"attr":50331904,"code":65537}],"print_error":83951617,
"wifi_signal":"-61dBm","lights_report":[{"node":"work_light","mode":"on"}]}}`))
	if v, _ := s.num("big_fan1_speed"); fanPercent(v) != 100 {
		t.Errorf("fan clamp: %v", fanPercent(v))
	}
	if _, ok := s.num("cooling_fan_speed"); ok {
		t.Error("garbage parsed as number")
	}
	// 0x03000100 / 0x00010001, repeated once: one entry; print_error 0x05010001.
	want := []string{"0300_0100_0001_0001", "0501_0001"}
	if got := s.errors(); !reflect.DeepEqual(got, want) {
		t.Errorf("errors %v, want %v", got, want)
	}
	if v, ok := wifiDBm("-61dBm"); !ok || v != -61 {
		t.Errorf("wifi %v %v", v, ok)
	}
	if _, known := s.light(); known {
		t.Error("work_light must not count as the chamber light")
	}
}

func TestTrayColor(t *testing.T) {
	for in, want := range map[any]string{"FF0000FF": "#ff0000", "00000000": "", "000000FF": "#000000", "abc": "", "ZZZZZZFF": "", nil: "", "A1B2C3": "#a1b2c3"} {
		if got := trayColor(in); got != want {
			t.Errorf("trayColor(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestFanPercent(t *testing.T) {
	for in, want := range map[float64]float64{0: 0, 15: 100, 7: 47, 8: 53, -3: 0, 30: 100} {
		if got := fanPercent(in); got != want {
			t.Errorf("fanPercent(%v) = %v, want %v", in, got, want)
		}
	}
}

func capByKey(d []capDef, key string) *capDef {
	for i := range d {
		if d[i].cap.Key == key {
			return &d[i]
		}
	}
	return nil
}

func TestActiveTrayAndAMSUnitSensors(t *testing.T) {
	s := newPrintState()
	s.apply([]byte(`{"print":{"command":"push_status","ams":{"tray_now":"5","ams":[
{"id":"0","humidity":"4","humidity_raw":"34","temp":"27.5","tray":[{"id":"0"}]},
{"id":"1","humidity":"2","temp":"0","tray":[{"id":"0"}]},
{"id":"128","humidity":"3","tray":[{"id":"0"}]}]}}}`))
	d := defs(testSpec(), "de", s)

	a := capByKey(d, "active_tray")
	if a == nil {
		t.Fatal("active_tray missing")
	}
	if v := a.state(s); v.reported["value"] != "5" {
		t.Errorf("active tray %v", v.reported)
	}
	if l := a.cap.Attributes["value_labels"].(map[string]string); l["5"] != "AMS 2 · Slot 2" || l["254"] != "Externe Spule" || l["255"] != "Keiner" || l["9"] != "" {
		t.Errorf("labels %v", l)
	}

	h := capByKey(d, "ams0_humidity")
	if h == nil || h.state(s).reported["value"] != float64(34) || h.cap.Attributes["unit"] != "%" || h.cap.DisplayHint != "humidity" {
		t.Fatalf("ams0_humidity %v", h)
	}
	if capByKey(d, "ams0_humidity_index") != nil {
		t.Error("index next to percent")
	}
	ix := capByKey(d, "ams1_humidity_index")
	if ix == nil || ix.state(s).reported["value"] != float64(2) || !ix.cap.Diagnostic || ix.cap.Attributes["value_labels"] != nil {
		t.Fatalf("ams1_humidity_index %v", ix)
	}
	if capByKey(d, "ams1_humidity") != nil {
		t.Error("percent key without humidity_raw")
	}
	tp := capByKey(d, "ams0_temperature")
	if tp == nil || tp.state(s).reported["value"] != 27.5 || tp.cap.Attributes["unit"] != "°C" {
		t.Fatalf("ams0_temperature %v", tp)
	}
	if capByKey(d, "ams1_temperature") != nil {
		t.Error("ams1_temperature for temp 0")
	}
	if capByKey(d, "ams128_humidity_index") == nil {
		t.Error("ams128_humidity_index missing")
	}
}

func TestNoActiveTrayWithoutData(t *testing.T) {
	d := defs(testSpec(), "en", newPrintState())
	for _, k := range []string{"active_tray", "ams0_humidity", "ams0_temperature"} {
		if capByKey(d, k) != nil {
			t.Errorf("%s without data", k)
		}
	}
	// existing keys stay
	for _, k := range []string{"error", "has_error", "progress", "light"} {
		if capByKey(d, k) == nil {
			t.Errorf("%s missing", k)
		}
	}
}

func TestErrorProblemAndFeatured(t *testing.T) {
	s := newPrintState()
	s.apply([]byte(`{"print":{"command":"push_status","hms":[],"print_error":0}}`))
	e := capByKey(defs(testSpec(), "de", s), "error")
	if e.cap.Attributes["featured"] != true {
		t.Error("error not featured")
	}
	if r := e.state(s).reported; r["value"] != "none" || r["problem"] != nil {
		t.Errorf("clean: %v", r)
	}
	s.apply([]byte(`{"print":{"command":"push_status","hms":[{"attr":50331904,"code":65537}]}}`))
	if r := e.state(s).reported; r["value"] != "0300_0100_0001_0001" || r["problem"] != true {
		t.Errorf("error: %v", r)
	}
}

func TestInvalidAMSIDsSkipped(t *testing.T) {
	s := newPrintState()
	s.apply([]byte(`{"print":{"command":"push_status","ams":{"ams":[
{"id":"../x","tray":[{"id":"0"}]},{"id":"1|2","tray":[{"id":"0"}]},{"id":"abc","tray":[{"id":"0"}]},
{"id":"256","tray":[{"id":"0"}]},{"id":"","tray":[{"id":"0"}]},
{"id":"2","tray":[{"id":"x/y"},{"id":"1|1"},{"id":"1"}]}]}}}`))
	want := []trayKey{{unit: "2", tray: "1"}}
	if got := s.trays(); !reflect.DeepEqual(got, want) {
		t.Errorf("trays %v, want %v", got, want)
	}
	if len(s.units) != 1 {
		t.Errorf("units %v", s.units)
	}
}

func TestInvalidTrayNowIsUnknown(t *testing.T) {
	for _, bad := range []string{`"abc"`, `"../x"`, `"300"`, `"-1"`, `"1|2"`, `"1.5"`} {
		s := newPrintState()
		s.apply([]byte(`{"print":{"command":"push_status","ams":{"tray_now":` + bad + `}}}`))
		a := capByKey(defs(testSpec(), "de", s), "active_tray")
		if a == nil {
			t.Fatalf("%s: capability missing", bad)
		}
		if v := a.state(s); v.avail != pluginsdk.Unknown || v.reported != nil {
			t.Errorf("%s: want unknown, got %+v", bad, v)
		}
	}
	s := newPrintState()
	s.apply([]byte(`{"print":{"command":"push_status","ams":{"tray_now":2}}}`))
	if v := capByKey(defs(testSpec(), "de", s), "active_tray").state(s); v.reported["value"] != "2" {
		t.Errorf("numeric tray_now: %+v", v)
	}
}
