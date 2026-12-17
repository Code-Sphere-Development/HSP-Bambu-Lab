package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// --- raw report -----------------------------------------------------------------

func rawOf(t *testing.T, h *handler) (string, map[string]any) {
	t.Helper()
	res, err := h.Action(context.Background(), "raw", json.RawMessage(`{"serial":"`+testSerial+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(res, &m); err != nil {
		t.Fatal(err)
	}
	return string(res), m
}

func TestRawReportRedactsPrivateValues(t *testing.T) {
	h, _, l, _ := connect(t)
	cb := l.callbacks()
	cb.message(fixture(t, "p3c_pushall"))
	cb.message(fixture(t, "p3c_version"))
	// Private values the way a real printer sends them (the mock data is anonymized already).
	cb.message([]byte(`{"print":{"command":"push_status","task_id":"12345678","subtask_id":987654321,"job_id":"abc","design_id":"d1",
"subtask_name":"Geheimes Modell","gcode_file":"/data/Metadata/plate_1.gcode","wifi_ssid":"Heimnetz","dev_ip":"192.168.1.40",
"message":"serial ` + testSerial + ` code ` + testCode + `",
"net":{"conf":16,"info":[{"ip":1594493450,"mask":16777215}]},
"ipcam":{"rtsp_url":"rtsps://bblp:` + testCode + `@192.168.1.40:322/streaming/live/1","tutk_server":"abc.example.com","ipcam_record":"enable"},
"upgrade_state":{"sn":"01P00A123456789","status":"IDLE"},"user":{"uid":424242,"name":"x"}}}`))
	raw, m := rawOf(t, h)
	for _, bad := range []string{testSerial, testCode, "192.168.1.40", "rtsps://", "12345678", "987654321", "Geheimes", "plate_1", "Heimnetz", "1594493450", "abc.example.com", "424242", "d1\""} {
		if strings.Contains(raw, bad) {
			t.Errorf("result contains %q", bad)
		}
	}
	pr := m["print"].(map[string]any)
	ip, ok := pr["ipcam"].(map[string]any)
	if !ok {
		t.Fatalf("ipcam must stay an object: %v", pr["ipcam"])
	}
	if ip["rtsp_url"] != redacted || ip["ipcam_record"] != "enable" {
		t.Errorf("ipcam %v", ip)
	}
	if pr["task_id"] != redacted || pr["subtask_id"] != redacted || pr["subtask_name"] != redacted {
		t.Errorf("ids %v %v %v", pr["task_id"], pr["subtask_id"], pr["subtask_name"])
	}
	// What is useful stays.
	if pr["gcode_state"] == nil || pr["wifi_signal"] != "-64dBm" || pr["nozzle_type"] != "HS01-0.4" {
		t.Errorf("values lost: %v %v", pr["gcode_state"], pr["wifi_signal"])
	}
	ver, ok := m["version"].(map[string]any)
	if !ok || len(ver["module"].([]any)) < 5 {
		t.Fatalf("version %v", m["version"])
	}
	for _, e := range ver["module"].([]any) {
		if sn, ok := e.(map[string]any)["sn"].(string); ok && sn != redacted {
			t.Errorf("module serial %q", sn)
		}
	}
	ams, ok := m["ams"].(map[string]any)
	if !ok || len(ams["ams"].([]any)) != 1 {
		t.Fatalf("ams %v", m["ams"])
	}
	unit := ams["ams"].([]any)[0].(map[string]any)
	if unit["model"] != "AMS 3P" || len(unit["tray"].([]any)) != 7 {
		t.Errorf("unit %v", unit)
	}
	if tr := unit["tray"].([]any)[0].(map[string]any); tr["tray_uuid"] != redacted || tr["tag_uid"] != redacted || tr["tray_type"] != "PLA" {
		t.Errorf("tray %v", tr)
	}
}

func TestRawReportKeepsDisabledCamera(t *testing.T) {
	h, _, l, _ := connect(t)
	l.callbacks().message(fixture(t, "h2c_pushall"))
	_, m := rawOf(t, h)
	if ip := m["print"].(map[string]any)["ipcam"].(map[string]any); ip["rtsp_url"] != "disable" || ip["tutk_server"] != "disable" {
		t.Errorf("ipcam %v", ip)
	}
}

func TestRawReportIsLimited(t *testing.T) {
	h, _, l, _ := connect(t)
	big := strings.Repeat("x", 300<<10)
	l.callbacks().message([]byte(`{"print":{"command":"push_status","big":"` + big + `","gcode_state":"IDLE","other":"` + strings.Repeat("y", 100<<10) + `"}}`))
	raw, m := rawOf(t, h)
	if len(raw) > maxRawBytes {
		t.Errorf("%d bytes", len(raw))
	}
	pr := m["print"].(map[string]any)
	if pr["gcode_state"] != "IDLE" || pr["big"] != nil {
		t.Errorf("print %v", pr)
	}
	if om, _ := m["omitted"].([]any); len(om) == 0 || !strings.HasPrefix(om[0].(string), "big ") {
		t.Errorf("omitted %v", m["omitted"])
	}
}

func TestRawActionErrors(t *testing.T) {
	h, _, _, _ := connect(t)
	for _, p := range []string{``, `{}`, `{"serial":"x"}`, `{"serial":"` + testSerial + `","extra":1}`, `{"serial":"ZZZ00A123456789"}`} {
		if _, err := h.Action(context.Background(), "raw", json.RawMessage(p)); err == nil {
			t.Errorf("accepted %q", p)
		}
	}
}

func TestRedactorWalk(t *testing.T) {
	r := newRedactor("SECRET123")
	in := map[string]any{
		"ipcam":   map[string]any{"rtsp_url": "disable", "x": []any{"a", "https://h/x"}},
		"list":    []any{map[string]any{"sn": "A", "diameter": 0.4}},
		"url":     []any{"a", "b"},
		"note":    "has secret123 inside",
		"task_id": float64(0),
		"job_id":  float64(5),
	}
	out := r.walk(in, "").(map[string]any)
	if out["ipcam"].(map[string]any)["rtsp_url"] != "disable" || out["ipcam"].(map[string]any)["x"].([]any)[1] != redacted {
		t.Errorf("ipcam %v", out["ipcam"])
	}
	if e := out["list"].([]any)[0].(map[string]any); e["sn"] != redacted || e["diameter"] != 0.4 {
		t.Errorf("list %v", e)
	}
	if l := out["url"].([]any); l[0] != redacted || l[1] != redacted {
		t.Errorf("url %v", l)
	}
	if out["note"] != redacted || out["task_id"] != float64(0) || out["job_id"] != redacted {
		t.Errorf("out %v", out)
	}
	// The input is not changed.
	if in["note"] != "has secret123 inside" {
		t.Error("input modified")
	}
}

// Harmless values stay readable although their key looks private.
func TestRedactorKeepsHarmlessValues(t *testing.T) {
	r := newRedactor()
	got := r.walk(map[string]any{
		"gcode_file_prepare_percent": "100",
		"gcode_file":                 "/data/x.gcode",
		"ipcam":                      map[string]any{"ipcam_dev": "1", "ipcam_record": "enable", "rtsp_url": "rtsps://192.0.2.1:322/streaming/live/1"},
		"net":                        map[string]any{"info": []any{map[string]any{"ip": float64(1594493450), "mac": "AABBCCDDEEFF"}}},
	}, "").(map[string]any)
	if got["gcode_file_prepare_percent"] != "100" || got["gcode_file"] != redacted {
		t.Errorf("gcode fields: %v", got)
	}
	cam := got["ipcam"].(map[string]any)
	if cam["ipcam_dev"] != "1" || cam["ipcam_record"] != "enable" || cam["rtsp_url"] != redacted {
		t.Errorf("ipcam: %v", cam)
	}
	n := got["net"].(map[string]any)["info"].([]any)[0].(map[string]any)
	if n["ip"] != redacted || n["mac"] != redacted {
		t.Errorf("net: %v", n)
	}
}
