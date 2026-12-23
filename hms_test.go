package main

import (
	"strings"
	"testing"
)

func report(t *testing.T, s *printState, body string) {
	t.Helper()
	if !s.apply([]byte(`{"print":{"command":"push_status",` + body + `}}`)) {
		t.Fatal("report not accepted")
	}
}

func TestHMSDetails(t *testing.T) {
	s := newPrintState()
	// 0300_0100_0001_0001 fatal (mc), 0700_2000_0002_0001 serious (ams),
	// the routine status code, and an unknown one.
	report(t, s, `"hms":[{"attr":50331904,"code":65537},{"attr":117448704,"code":131073},{"attr":201327360,"code":196619},{"attr":50331904,"code":9999999}],"print_error":0`)
	e := s.hmsEntries()
	if len(e) != 3 || e[0].code != "0300_0100_0001_0001" || e[0].severity != "fatal" || e[0].module != "mc" || e[1].severity != "serious" || e[1].module != "ams" || e[2].severity != "unknown" {
		t.Fatalf("entries %+v", e)
	}
	d := defs(testSpec(), "en", s)
	val := func(key string) value {
		c := capByKey(d, key)
		if c == nil {
			t.Fatalf("%s missing", key)
		}
		return c.state(s)
	}
	if v := val("hms_count").reported["value"]; v != float64(3) {
		t.Errorf("count %v", v)
	}
	sev := val("hms_severity").reported
	if sev["value"] != "fatal" || sev["problem"] != true {
		t.Errorf("severity %v", sev)
	}
	if v := val("hms_code").reported["value"]; v != "HMS_0300_0100_0001_0001" {
		t.Errorf("code %v", v)
	}
	if v := val("hms_text").reported["value"]; v != "The heatbed temperature is abnormal; the heater may have a short circuit." {
		t.Errorf("text %v", v)
	}
	if v := val("hms_module").reported["value"]; v != "mc" {
		t.Errorf("module %v", v)
	}
	// German text, same code.
	dd := defs(testSpec(), "de", s)
	if v := capByKey(dd, "hms_text").state(s).reported["value"]; !strings.HasPrefix(v.(string), "Die Temperatur des Heizbetts ist abnormal") {
		t.Errorf("de text %v", v)
	}
	// The existing error capability is unchanged.
	if v := val("error").reported; v["problem"] != true || !strings.Contains(v["value"].(string), "0300_0100_0001_0001") {
		t.Errorf("error %v", v)
	}
}

func TestHMSUnknownCodeHasNoText(t *testing.T) {
	s := newPrintState()
	report(t, s, `"hms":[{"attr":50331904,"code":9999999}]`)
	d := defs(testSpec(), "en", s)
	if v := capByKey(d, "hms_text").state(s).reported["value"]; v != "" {
		t.Errorf("text %q", v)
	}
	sev := capByKey(d, "hms_severity").state(s).reported
	if sev["value"] != "unknown" || sev["problem"] != nil {
		t.Errorf("severity %v", sev)
	}
	if v := capByKey(d, "hms_code").state(s).reported["value"]; v != "HMS_0300_0100_0098_967F" {
		t.Errorf("code %v", v)
	}
}

func TestHMSNoneAndInfoOnly(t *testing.T) {
	s := newPrintState()
	report(t, s, `"hms":[]`)
	d := defs(testSpec(), "en", s)
	if v := capByKey(d, "hms_count").state(s).reported["value"]; v != float64(0) {
		t.Errorf("count %v", v)
	}
	if v := capByKey(d, "hms_severity").state(s).reported; v["value"] != "none" || v["problem"] != nil {
		t.Errorf("severity %v", v)
	}
	// Only a routine status code: nothing active.
	report(t, s, `"hms":[{"attr":201327360,"code":196619}]`)
	if len(s.hmsEntries()) != 0 {
		t.Error("status code counted")
	}
	// An info message is no problem.
	report(t, s, `"hms":[{"attr":50331904,"code":262145}]`)
	if v := capByKey(d, "hms_severity").state(s).reported; v["value"] != "info" || v["problem"] != nil {
		t.Errorf("info severity %v", v)
	}
	// Without an hms field the capabilities do not exist.
	if capByKey(defs(testSpec(), "en", newPrintState()), "hms_count") != nil {
		t.Error("hms_count before any report")
	}
}

func TestHMSModelSpecificText(t *testing.T) {
	const code = "0300_A100_0001_0001"
	if v := hmsText("en", "P3C", code); !strings.Contains(v, "AMS 3P") {
		t.Errorf("P3C %q", v)
	}
	if v := hmsText("en", "H3C", code); !strings.Contains(v, "AMS 3H") {
		t.Errorf("H3C %q", v)
	}
	if v := hmsText("en", "X1C", code); !strings.Contains(v, "top cover") {
		t.Errorf("default %q", v)
	}
}

func TestPrintErrorText(t *testing.T) {
	s := newPrintState()
	report(t, s, `"print_error":50348044`)
	d := defs(testSpec(), "en", s)
	if v := capByKey(d, "print_error_code").state(s).reported["value"]; v != "0300_400C" {
		t.Errorf("code %v", v)
	}
	if v := capByKey(d, "print_error_text").state(s).reported["value"]; v != "The task was canceled." {
		t.Errorf("text %v", v)
	}
	report(t, s, `"print_error":0`)
	if v := capByKey(d, "print_error_code").state(s).reported["value"]; v != "none" {
		t.Errorf("code %v", v)
	}
	if v := capByKey(d, "print_error_text").state(s).reported["value"]; v != "" {
		t.Errorf("text %v", v)
	}
}
