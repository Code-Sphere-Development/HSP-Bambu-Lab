package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildSpec(t *testing.T) {
	tests := []struct {
		name                          string
		serial, host, code, fp, model string
		wantErr                       bool
	}{
		{"ok", testSerial, "192.168.1.40", testCode, "", "C12", false},
		{"lower serial", strings.ToLower(testSerial), "printer.lan", testCode, testFP, "", false},
		{"short serial", "abc", "192.168.1.40", testCode, "", "", true},
		{"serial with slash", "01P00A12345/789", "192.168.1.40", testCode, "", "", true},
		{"no host", testSerial, "", testCode, "", "", true},
		{"host with port", testSerial, "192.168.1.40:8883", testCode, "", "", true},
		{"host with url", testSerial, "http://x", testCode, "", "", true},
		{"short code", testSerial, "192.168.1.40", "abc", "", "", true},
		{"code with space", testSerial, "192.168.1.40", "abcd efgh", "", "", true},
		{"code umlaut", testSerial, "192.168.1.40", "abcdéfgh", "", "", true},
		{"bad fingerprint", testSerial, "192.168.1.40", testCode, "zz", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, err := buildSpec(tc.serial, "", tc.host, tc.code, tc.fp, tc.model)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v", err)
			}
			if err == nil && s.Serial != strings.ToUpper(tc.serial) {
				t.Errorf("serial %q", s.Serial)
			}
		})
	}
}

func TestDefaultName(t *testing.T) {
	s, _ := buildSpec(testSerial, "", "10.0.0.2", testCode, "", "C12")
	if s.Name != "Bambu P1S 6789" {
		t.Errorf("name %q", s.Name)
	}
	s, _ = buildSpec("ZZZ00A123456789", "", "10.0.0.2", testCode, "", "")
	if s.Name != "Bambu 6789" {
		t.Errorf("unknown model name %q", s.Name)
	}
	if _, err := buildSpec(testSerial, strings.Repeat("ä", 65), "10.0.0.2", testCode, "", ""); err == nil {
		t.Error("long name accepted")
	}
	if _, err := buildSpec(testSerial, "a\nb", "10.0.0.2", testCode, "", ""); err == nil {
		t.Error("name with control character accepted")
	}
}

func TestModelName(t *testing.T) {
	if modelName("C12", "") != "P1S" || modelName("n2s", "") != "A1" || modelName("", "00M00A1") != "X1 Carbon" || modelName("??", "xx") != "" {
		t.Error("model mapping")
	}
	// The announced model wins over the serial prefix.
	if modelName("N1", "01P00A123456789") != "A1 mini" {
		t.Error("announced model should win")
	}
}

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st := store{dir}
	a, _ := buildSpec(testSerial, "Zeta", "10.0.0.2", testCode, testFP, "C12")
	b, _ := buildSpec("01S00C999999999", "Alpha", "10.0.0.3", "12345678", testFP, "")
	if err := st.save([]spec{a, b}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, storeFile))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", fi.Mode().Perm())
	}
	got, skipped, err := st.load()
	if err != nil || len(skipped) != 0 || len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("got %v skipped %v err %v", got, skipped, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("temporary files left: %v", entries)
	}
}

func TestStoreLoadSkipsBadRecords(t *testing.T) {
	dir := t.TempDir()
	raw, _ := json.Marshal(storedList{Printers: []storedPrinter{
		{Serial: testSerial, Name: "ok", Host: "10.0.0.2", AccessCode: testCode, Fingerprint: testFP},
		{Serial: testSerial, Name: "dup", Host: "10.0.0.3", AccessCode: testCode, Fingerprint: testFP},
		{Serial: "bad", Host: "10.0.0.3", AccessCode: testCode, Fingerprint: testFP},
		{Serial: "01S00C999999999", Host: "10.0.0.3", AccessCode: testCode}, // no pin
	}})
	if err := os.WriteFile(filepath.Join(dir, storeFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	got, skipped, err := store{dir}.load()
	if err != nil || len(got) != 1 || len(skipped) != 3 {
		t.Fatalf("got %d skipped %v err %v", len(got), skipped, err)
	}
	for _, s := range skipped {
		if strings.Contains(s, testCode) {
			t.Error("skip message contains the access code")
		}
	}
}

func TestStoreMissingAndBroken(t *testing.T) {
	dir := t.TempDir()
	if got, _, err := (store{dir}).load(); err != nil || got != nil {
		t.Errorf("missing file: %v %v", got, err)
	}
	_ = os.WriteFile(filepath.Join(dir, storeFile), []byte("{"), 0o600)
	if _, _, err := (store{dir}).load(); err == nil {
		t.Error("broken JSON accepted")
	}
	if err := (store{}).save(nil); err == nil {
		t.Error("save without directory succeeded")
	}
	if got, _, err := (store{}).load(); err != nil || got != nil {
		t.Error("load without directory")
	}
}

func TestParseConfig(t *testing.T) {
	c, err := parseConfig(nil)
	if err != nil || c != defaultConfig() {
		t.Errorf("default %v %v", c, err)
	}
	c, err = parseConfig([]byte(`{"scan_seconds":10,"refresh_minutes":2}`))
	if err != nil || c.ScanSeconds != 10 || c.RefreshMinutes != 2 {
		t.Errorf("%v %v", c, err)
	}
	for _, bad := range []string{`{"scan_seconds":2}`, `{"scan_seconds":31}`, `{"refresh_minutes":0}`, `{"refresh_minutes":61}`, `[]`, `{"scan_seconds":"x"}`} {
		if _, err := parseConfig([]byte(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestNames(t *testing.T) {
	if normalizeLocale("en-US") != "en" || normalizeLocale("fr") != "de" || normalizeLocale("") != "de" {
		t.Error("normalizeLocale")
	}
	for k := range textDE {
		if textEN[k] == "" || textDE[k] == "" {
			t.Errorf("key %s missing in a language", k)
		}
	}
	for k := range textEN {
		if textDE[k] == "" {
			t.Errorf("key %s missing in de", k)
		}
	}
	if text("de", "light") != "Kammerlicht" || text("en", "light") != "Chamber light" {
		t.Error("names")
	}
	if textf("en", "ams", "1", 2) != "AMS 1, slot 2" {
		t.Error("textf")
	}
	if labels("en", "gcode_")["running"] != "Printing" || labels("de", "stage_")["1"] == "" {
		t.Error("labels")
	}
	if _, ok := labels("de", "stage_")["unknown"]; ok {
		t.Error("the fallback text is not a value label")
	}
}
