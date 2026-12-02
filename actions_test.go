package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

func act(t *testing.T, h *handler, action string, payload any) (map[string]any, error) {
	t.Helper()
	raw, _ := json.Marshal(payload)
	out, err := h.Action(context.Background(), action, raw)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	return m, nil
}

func codeOf(err error) string {
	var e *pluginsdk.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func emptyStarted(t *testing.T, l *fakeLink) (*handler, *fakeSink, string) {
	t.Helper()
	dir := t.TempDir()
	h, sink, _ := newStartedIn(t, l, dir)
	return h, sink, dir
}

func TestAddHappyPathPersistsAndHidesCode(t *testing.T) {
	c := &fakeConn{}
	l := &fakeLink{results: []dialResult{{conn: c, fp: testFP}}}
	l.onDial = func(spec) {}
	h, sink, dir := emptyStarted(t, l)
	// The printer answers the pushall of the probe.
	go func() {
		for i := 0; i < 200; i++ {
			if len(c.all()) > 0 {
				l.callbacks().message([]byte(fullReport))
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	res, err := act(t, h, "add", map[string]any{"serial": strings.ToLower(testSerial), "host": "192.168.1.40", "access_code": testCode, "model": "C12"})
	if err != nil {
		t.Fatal(err)
	}
	if res["name"] != "Bambu P1S 6789" || res["fingerprint"] != testFP || res["warning"] != "" || res["host"] != "192.168.1.40" {
		t.Errorf("result %v", res)
	}
	if l.specs[0].Fingerprint != "" || l.specs[0].AccessCode != testCode {
		t.Error("the probe must run unpinned with the access code")
	}
	got, _, _ := store{dir}.load()
	if len(got) != 1 || got[0].Fingerprint != testFP || got[0].AccessCode != testCode {
		t.Fatalf("stored %+v", got)
	}
	if fi, _ := os.Stat(filepath.Join(dir, storeFile)); fi.Mode().Perm() != 0o600 {
		t.Error("store not 0600")
	}
	eventually(t, "device", func() bool { _, ok := sink.device("bambu-" + strings.ToLower(testSerial)); return ok })
	// The running printer pins the learned fingerprint.
	eventually(t, "pinned dial", func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		return len(l.specs) >= 2 && l.specs[1].Fingerprint == testFP
	})
	// Secrets: not in list, logs, states, results.
	list, _ := act(t, h, "list", nil)
	b, _ := json.Marshal(list)
	b2, _ := json.Marshal(res)
	for what, s := range map[string]string{"list": string(b), "result": string(b2), "logs": sink.allLogs(), "states": sink.allStates()} {
		if strings.Contains(s, testCode) {
			t.Errorf("access code in %s", what)
		}
	}
	// Duplicate.
	if _, err := act(t, h, "add", map[string]any{"serial": testSerial, "host": "192.168.1.40", "access_code": testCode}); codeOf(err) != "duplicate" {
		t.Errorf("duplicate: %v", err)
	}
}

func TestAddNoDataIsAWarning(t *testing.T) {
	l := &fakeLink{results: []dialResult{{fp: testFP}}}
	h, _, _ := emptyStarted(t, l)
	res, err := act(t, h, "add", map[string]any{"serial": testSerial, "host": "192.168.1.40", "access_code": testCode})
	if err != nil || res["warning"] != "no_data" {
		t.Fatalf("%v %v", res, err)
	}
}

func TestAddErrors(t *testing.T) {
	good := map[string]any{"serial": testSerial, "host": "192.168.1.40", "access_code": testCode}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for a, b := range good {
			m[a] = b
		}
		m[k] = v
		return m
	}
	tests := []struct {
		name    string
		payload any
		dial    dialResult
		code    string
	}{
		{"bad serial", with("serial", "x"), dialResult{}, "invalid_serial"},
		{"bad code", with("access_code", "ab"), dialResult{}, "invalid_access_code"},
		{"bad host", with("host", "http://x"), dialResult{}, "invalid_host"},
		{"bad name", with("name", strings.Repeat("x", 65)), dialResult{}, "invalid_name"},
		{"unknown field", with("evil", 1), dialResult{}, "invalid_args"},
		{"not an object", "x", dialResult{}, "invalid_args"},
		{"wrong code", good, dialResult{err: errAuth, fp: testFP}, "auth_failed"},
		{"wrong serial", good, dialResult{err: errSubscribe, fp: testFP}, "serial_mismatch"},
		{"unreachable", good, dialResult{err: errors.New("dial tcp 192.168.1.40:8883: i/o timeout")}, "unreachable"},
		{"no certificate", good, dialResult{fp: ""}, "no_certificate"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dr := tc.dial
			if dr.err == nil && dr.fp == "" && tc.code != "no_certificate" {
				dr.fp = testFP
			}
			l := &fakeLink{results: []dialResult{dr}}
			h, sink, dir := emptyStarted(t, l)
			_, err := act(t, h, "add", tc.payload)
			if codeOf(err) != tc.code {
				t.Fatalf("err = %v, want code %s", err, tc.code)
			}
			if got, _, _ := (store{dir}).load(); len(got) != 0 {
				t.Error("a failed add stored a printer")
			}
			if len(h.printers()) != 0 {
				t.Error("a failed add started a printer")
			}
			if strings.Contains(sink.allLogs(), testCode) {
				t.Error("access code in log")
			}
		})
	}
}

func TestAddWithoutHostLooksItUp(t *testing.T) {
	l := &fakeLink{results: []dialResult{{fp: testFP}}}
	h, _, _ := emptyStarted(t, l)
	h.scan = func(context.Context, time.Duration) []found {
		return []found{{Serial: testSerial, Host: "192.168.1.60", Name: "Regal", ModelCode: "N2S"}}
	}
	res, err := act(t, h, "add", map[string]any{"serial": testSerial, "access_code": testCode})
	if err != nil {
		t.Fatal(err)
	}
	if res["host"] != "192.168.1.60" || res["name"] != "Regal" || res["model"] != "A1" {
		t.Errorf("%v", res)
	}
	h.scan = func(context.Context, time.Duration) []found { return nil }
	if _, err := act(t, h, "add", map[string]any{"serial": "01S00C999999999", "access_code": testCode}); codeOf(err) != "not_found" {
		t.Errorf("err = %v", err)
	}
}

func TestListSortedByNameAndRemove(t *testing.T) {
	c := &fakeConn{}
	l := &fakeLink{results: []dialResult{{conn: c, fp: testFP}}}
	dir := t.TempDir()
	a, _ := buildSpec(testSerial, "zebra", "10.0.0.2", testCode, testFP, "")
	b, _ := buildSpec("01S00C999999999", "Alpha", "10.0.0.3", testCode, testFP, "")
	_ = store{dir}.save([]spec{a, b})
	h, sink, _ := newStartedIn(t, l, dir)
	res, _ := act(t, h, "list", nil)
	ps := res["printers"].([]any)
	if len(ps) != 2 || ps[0].(map[string]any)["name"] != "Alpha" || ps[1].(map[string]any)["name"] != "zebra" {
		t.Errorf("order %v", ps)
	}
	if _, err := act(t, h, "remove", map[string]any{"serial": "01s00c999999999"}); err != nil {
		t.Fatal(err)
	}
	got, _, _ := store{dir}.load()
	if len(got) != 1 || got[0].Serial != testSerial {
		t.Errorf("stored %+v", got)
	}
	if _, ok := sink.device("bambu-01s00c999999999"); ok {
		t.Error("device not removed")
	}
	if _, err := act(t, h, "remove", map[string]any{"serial": "01S00C999999999"}); codeOf(err) != "not_found" {
		t.Errorf("err = %v", err)
	}
	if _, err := act(t, h, "remove", map[string]any{}); codeOf(err) != "invalid_serial" {
		t.Errorf("err = %v", err)
	}
	if _, err := act(t, h, "bogus", nil); codeOf(err) != "unknown_action" {
		t.Errorf("err = %v", err)
	}
	st, _ := act(t, h, "status", nil)
	if st["printers"] != 1.0 {
		t.Errorf("status %v", st)
	}
}

func TestDiscoverMarksAddedAndSorts(t *testing.T) {
	l := &fakeLink{results: []dialResult{{err: errors.New("x")}}}
	h, _, _ := newStarted(t, l)
	h.scan = func(context.Context, time.Duration) []found {
		return []found{{Serial: "01S00C999999999", Host: "192.168.1.5", ModelCode: "C11"}, {Serial: testSerial, Host: "192.168.1.40", Name: "Werkstatt", ModelCode: "C12"}}
	}
	res, err := act(t, h, "discover", nil)
	if err != nil {
		t.Fatal(err)
	}
	ps := res["printers"].([]any)
	first := ps[0].(map[string]any)
	if first["serial"] != "01S00C999999999" || first["name"] != "Bambu P1P 9999" || first["added"] != false || first["model"] != "P1P" {
		t.Errorf("%v", first)
	}
	if ps[1].(map[string]any)["added"] != true {
		t.Errorf("%v", ps[1])
	}
	// A running search blocks a second one.
	h.scanMu.Lock()
	if _, err := act(t, h, "discover", nil); codeOf(err) != "busy" {
		t.Errorf("err = %v", err)
	}
	h.scanMu.Unlock()
}

func TestSnapshotUnsupported(t *testing.T) {
	h := &handler{}
	if _, _, err := h.Snapshot(context.Background(), "x"); codeOf(err) != "unsupported" {
		t.Error(err)
	}
}

func TestConfigChanged(t *testing.T) {
	h, _, _ := newStarted(t, &fakeLink{results: []dialResult{{err: errors.New("x")}}})
	if err := h.ConfigChanged(context.Background(), []byte(`{"scan_seconds":12}`)); err != nil || h.config().ScanSeconds != 12 {
		t.Errorf("%v %v", err, h.config())
	}
	if err := h.ConfigChanged(context.Background(), []byte(`{"scan_seconds":1}`)); err == nil || h.config().ScanSeconds != 12 {
		t.Error("an invalid configuration must be rejected and the old one kept")
	}
}
