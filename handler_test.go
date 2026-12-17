package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

func connect(t *testing.T) (*handler, *fakeSink, *fakeLink, *fakeConn) {
	t.Helper()
	c := &fakeConn{}
	l := &fakeLink{results: []dialResult{{conn: c, fp: testFP}}}
	h, sink, _ := newStarted(t, l)
	eventually(t, "connected", func() bool {
		r, ok := sink.state(capID("online"))
		return ok && r.rep["on"] == true
	})
	return h, sink, l, c
}

func TestStartReportsDeviceUnavailableUntilConnected(t *testing.T) {
	l := &fakeLink{results: []dialResult{{err: errors.New("dial tcp: no route")}}}
	_, sink, _ := newStarted(t, l)
	d, ok := sink.device("bambu-" + strings.ToLower(testSerial))
	if !ok || d.Name != "Werkstatt" || d.Manufacturer != "Bambu Lab" || d.Model != "P1S" {
		t.Fatalf("device %+v", d)
	}
	if len(d.Identifiers) != 1 || d.Identifiers[0] != (pluginsdk.Identifier{Kind: "serial", Value: testSerial}) {
		t.Errorf("identifiers %v", d.Identifiers)
	}
	eventually(t, "unavailable", func() bool {
		r, ok := sink.state(capID("progress"))
		return ok && r.avail == pluginsdk.Unavailable && r.reason == pluginsdk.ReasonNoResponse
	})
	if r, _ := sink.state(capID("online")); r.avail != pluginsdk.Available || r.rep["on"] != false {
		t.Errorf("online sensor %+v", r)
	}
}

func TestMappingOfAFullReport(t *testing.T) {
	_, sink, l, c := connect(t)
	// The version request goes first, then the full status request.
	if got := c.all(); len(got) < 2 || !strings.Contains(got[0], `"get_version"`) || !strings.Contains(got[1], `"pushall"`) {
		t.Errorf("no get_version and pushall after connect: %v", got)
	}
	l.callbacks().message([]byte(fullReport))
	want := map[string]map[string]any{
		"state":            {"value": "running"},
		"stage":            {"value": "0"},
		"progress":         {"value": 42.0},
		"remaining":        {"value": 95.0},
		"layer":            {"value": 12.0},
		"total_layers":     {"value": 240.0},
		"file":             {"value": "benchy"},
		"nozzle":           {"value": 219.6},
		"nozzle_target":    {"value": 220.0},
		"bed":              {"value": 59.8},
		"bed_target":       {"value": 60.0},
		"chamber":          {"value": 31.0},
		"fan_part":         {"value": 100.0},
		"fan_aux":          {"value": 40.0},
		"fan_chamber":      {"value": 0.0},
		"fan_heatbreak":    {"value": 100.0},
		"wifi":             {"value": -45.0},
		"error":            {"value": "none"},
		"has_error":        {"on": false},
		"light":            {"on": true},
		"speed":            {"option": "2"},
		"ams0_0/material":  {"value": "PLA"},
		"ams0_0/remaining": {"value": 80.0},
		"ams0_0/color":     {"value": "#ff0000"},
		"ams0_1/material":  {"value": ""},
		"ams0_1/color":     {"value": ""},
		"ext/material":     {"value": "PETG"},
		"ext/color":        {"value": "#00ff00"},
	}
	eventually(t, "mapped", func() bool { r, ok := sink.state(capID("ext/color")); return ok && r.avail == pluginsdk.Available })
	for k, w := range want {
		r, ok := sink.state(capID(k))
		if !ok || r.avail != pluginsdk.Available {
			t.Errorf("%s: %+v", k, r)
			continue
		}
		for wk, wv := range w {
			if r.rep[wk] != wv {
				t.Errorf("%s: %s = %v, want %v", k, wk, r.rep[wk], wv)
			}
		}
	}
	// Unknown remaining amount (-1): unknown, not 0 or -1.
	for _, k := range []string{"ams0_1/remaining", "ext/remaining"} {
		if r, _ := sink.state(capID(k)); r.avail != pluginsdk.Unknown {
			t.Errorf("%s: %+v, want unknown", k, r)
		}
	}
	// The capability list grew with the trays: the device was upserted again.
	d, _ := sink.device("bambu-" + strings.ToLower(testSerial))
	types := map[string]string{}
	for _, cp := range d.Capabilities {
		types[cp.ExternalID] = cp.Type
	}
	for k, ty := range map[string]string{"light": "switch", "pause": "button", "resume": "button", "stop": "button", "speed": "select",
		"state": "sensor", "online": "binary_sensor", "ams0_0/color": "sensor"} {
		if types[capID(k)] != ty {
			t.Errorf("%s has type %q, want %s", k, types[capID(k)], ty)
		}
	}
	for _, cp := range d.Capabilities {
		if cp.Key == "online" && cp.DisplayHint != "connectivity" {
			t.Error("online needs the connectivity display type")
		}
		if cp.Key == "fan_heatbreak" && !cp.Diagnostic {
			t.Error("heatbreak fan is diagnostic")
		}
		if cp.Key == "stop" && !strings.Contains(cp.Name, "bestätigen") {
			t.Errorf("stop name %q lacks the confirmation hint", cp.Name)
		}
		if cp.Key == "state" {
			if lbl, _ := cp.Attributes["value_labels"].(map[string]string); lbl["running"] != "Druckt" {
				t.Errorf("state labels %v", cp.Attributes["value_labels"])
			}
		}
	}
	// A repeated identical report sends nothing new.
	n := sink.upsertCount()
	l.callbacks().message([]byte(fullReport))
	if sink.upsertCount() != n {
		t.Error("an unchanged capability list was upserted again")
	}
}

func TestEnglishNames(t *testing.T) {
	l := &fakeLink{results: []dialResult{{err: errors.New("x")}}}
	dir := t.TempDir()
	_ = store{dir}.save([]spec{testSpec()})
	h := &handler{dataDir: dir, link: l, locale: "en", backoffBase: 1 << 30}
	sink := newSink()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_ = h.start(ctx, sink, nil)
	d, _ := sink.device("bambu-" + strings.ToLower(testSerial))
	for _, cp := range d.Capabilities {
		if cp.Key == "light" && cp.Name != "Chamber light" {
			t.Errorf("name %q", cp.Name)
		}
	}
}

func TestChamberOnlyWhereThereIsOne(t *testing.T) {
	has := func(sp spec, s *printState) bool {
		for _, d := range defs(sp, "de", s) {
			if d.cap.Key == "chamber" {
				return true
			}
		}
		return false
	}
	p1s := testSpec()
	if has(p1s, newPrintState()) {
		t.Error("P1S has no chamber sensor before one is reported")
	}
	x1 := p1s
	x1.Model = "BL-P001"
	if !has(x1, newPrintState()) {
		t.Error("X1C has a chamber sensor")
	}
	s := newPrintState()
	s.apply([]byte(`{"print":{"command":"push_status","chamber_temper":24}}`))
	if !has(p1s, s) {
		t.Error("a reported chamber temperature creates the sensor")
	}
}

func TestErrorsAreReported(t *testing.T) {
	_, sink, l, _ := connect(t)
	l.callbacks().message([]byte(`{"print":{"command":"push_status","hms":[{"attr":50331904,"code":65537}],"print_error":0}}`))
	eventually(t, "error", func() bool { r, _ := sink.state(capID("has_error")); return r.rep["on"] == true })
	if r, _ := sink.state(capID("error")); r.rep["value"] != "0300_0100_0001_0001" {
		t.Errorf("error sensor %+v", r)
	}
	l.callbacks().message([]byte(`{"print":{"command":"push_status","hms":[]}}`))
	eventually(t, "cleared", func() bool { r, _ := sink.state(capID("has_error")); return r.rep["on"] == false })
}

func TestConnectionLossAndRecovery(t *testing.T) {
	c1, c2 := &fakeConn{}, &fakeConn{}
	l := &fakeLink{results: []dialResult{{conn: c1, fp: testFP}, {conn: c2, fp: testFP}}}
	_, sink, _ := newStarted(t, l)
	eventually(t, "up", func() bool { r, _ := sink.state(capID("online")); return r.rep["on"] == true })
	l.callbacks().message([]byte(fullReport))
	eventually(t, "state", func() bool { r, _ := sink.state(capID("progress")); return r.avail == pluginsdk.Available })
	first := l.callbacks()
	first.lost(errors.New("EOF"))
	eventually(t, "reconnected", func() bool { return l.dials() >= 2 && l.lastConn() == c2 })
	eventually(t, "online again", func() bool { r, _ := sink.state(capID("online")); return r.rep["on"] == true })
	if !c1.isClosed() {
		t.Error("lost connection not closed")
	}
	warns := sink.logged("warn")
	if len(warns) != 1 || !strings.Contains(warns[0], "connection lost") {
		t.Errorf("warnings %v, want exactly one", warns)
	}
	if infos := sink.logged("info"); len(infos) != 1 || !strings.Contains(infos[0], "connected again") {
		t.Errorf("infos %v", infos)
	}
}

func TestOneWarningPerStateChange(t *testing.T) {
	l := &fakeLink{results: []dialResult{{err: errors.New("dial tcp 192.168.1.40:8883: i/o timeout")}}}
	_, sink, _ := newStarted(t, l)
	eventually(t, "retries", func() bool { return l.dials() >= 5 })
	if w := sink.logged("warn"); len(w) != 1 {
		t.Errorf("%d warnings for repeated identical failures: %v", len(w), w)
	}
	// Switching to an auth error is a state change: a second warning.
	l.mu.Lock()
	l.results = []dialResult{{err: errAuth, fp: testFP}}
	l.mu.Unlock()
	eventually(t, "auth warning", func() bool { return len(sink.logged("warn")) == 2 })
	eventually(t, "reason", func() bool {
		r, _ := sink.state(capID("progress"))
		return r.avail == pluginsdk.Unavailable && r.reason == "Zugangscode wird abgelehnt"
	})
	if strings.Contains(sink.allLogs(), testCode) {
		t.Error("access code in the log")
	}
}

func TestPinMismatchStaysDown(t *testing.T) {
	l := &fakeLink{results: []dialResult{{err: errPin, fp: testFP}}}
	_, sink, _ := newStarted(t, l)
	eventually(t, "reason", func() bool { r, _ := sink.state(capID("progress")); return r.reason == "Zertifikat hat sich geändert" })
}

func TestCommands(t *testing.T) {
	h, _, l, c := connect(t)
	l.callbacks().message([]byte(fullReport))
	ctx := context.Background()
	last := func() string { all := c.all(); return all[len(all)-1] }
	sent := func() []string { return c.all() }
	has := func(sub string) bool {
		for _, m := range sent() {
			if strings.Contains(m, sub) {
				return true
			}
		}
		return false
	}
	tests := []struct {
		cap, name string
		args      map[string]any
		want      string
	}{
		{"light", "turn_off", nil, `"led_mode":"off"`},
		{"light", "turn_on", nil, `"led_mode":"on"`},
		{"light", "toggle", nil, `"led_mode":"off"`}, // the light is on in the report
		{"pause", "press", nil, `"command":"pause"`},
		{"resume", "press", nil, `"command":"resume"`},
		{"stop", "press", nil, `"command":"stop"`},
		{"speed", "select_option", map[string]any{"option": "3"}, `"command":"print_speed","param":"3"`},
	}
	for _, tc := range tests {
		before := len(sent())
		if err := h.Command(ctx, capID(tc.cap), tc.name, tc.args); err != nil {
			t.Fatalf("%s %s: %v", tc.cap, tc.name, err)
		}
		if after := sent(); len(after) <= before || !strings.Contains(after[before], tc.want) {
			t.Errorf("%s %s sent %v, want %s", tc.cap, tc.name, after[before:], tc.want)
		}
		if !strings.Contains(sent()[before+1], "pushall") {
			t.Errorf("%s: no status request after the command", tc.cap)
		}
	}
	_ = last
	// The delayed second status request.
	n := len(sent())
	eventually(t, "second pushall", func() bool { return len(sent()) > n+0 && has("pushall") })
	for _, bad := range []struct {
		cap, name string
		args      map[string]any
	}{
		{"light", "press", nil}, {"pause", "turn_on", nil}, {"speed", "select_option", map[string]any{"option": "9"}},
		{"speed", "select_option", nil}, {"state", "press", nil}, {"nope", "press", nil},
	} {
		err := h.Command(ctx, capID(bad.cap), bad.name, bad.args)
		var e *pluginsdk.Error
		if !errors.As(err, &e) || e.Code != "invalid_args" {
			t.Errorf("%s %s: err = %v, want invalid_args", bad.cap, bad.name, err)
		}
	}
	if err := h.Command(ctx, "NOSUCH/light", "turn_on", nil); err == nil {
		t.Error("unknown printer accepted")
	}
}

func TestCommandWhileDisconnected(t *testing.T) {
	l := &fakeLink{results: []dialResult{{err: errors.New("x")}}}
	h, _, _ := newStarted(t, l)
	if err := h.Command(context.Background(), capID("pause"), "press", nil); !errors.Is(err, pluginsdk.ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
}

func TestPeriodicRefreshAndShutdown(t *testing.T) {
	c := &fakeConn{}
	l := &fakeLink{results: []dialResult{{conn: c, fp: testFP}}}
	_, sink, cancel := newStarted(t, l)
	eventually(t, "up", func() bool { r, _ := sink.state(capID("online")); return r.rep["on"] == true })
	cancel()
	eventually(t, "closed", c.isClosed)
}

func TestRelocateAfterRepeatedFailures(t *testing.T) {
	l := &fakeLink{results: []dialResult{{err: errors.New("no route")}}}
	dir := t.TempDir()
	_ = store{dir}.save([]spec{testSpec()})
	sink := newSink()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := &handler{dataDir: dir, link: l, locale: "de", backoffBase: 1 << 20,
		scan: func(context.Context, time.Duration) []found {
			return []found{{Serial: testSerial, Host: "192.168.1.77"}, {Serial: "01S00C999999999", Host: "192.168.1.78"}}
		}}
	_ = h.start(ctx, sink, nil)
	eventually(t, "new host used", func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		return len(l.specs) >= 5 && l.specs[len(l.specs)-1].Host == "192.168.1.77"
	})
	got, _, _ := store{dir}.load()
	if len(got) != 1 || got[0].Host != "192.168.1.77" || got[0].AccessCode != testCode {
		t.Errorf("stored %+v", got)
	}
}
