package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The core validates the manifest itself (make check runs market pack).
// These tests check what market pack does not: the declared values, the
// configuration schema, the texts and the sandbox rules of the page.

func readTexts(t *testing.T) map[string]map[string]string {
	t.Helper()
	texts := map[string]map[string]string{}
	for _, lang := range []string{"de", "en"} {
		b, err := os.ReadFile(filepath.Join("plugin", "i18n", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		tx := map[string]string{}
		if err := json.Unmarshal(b, &tx); err != nil {
			t.Fatal(err)
		}
		texts[lang] = tx
	}
	return texts
}

func readPage(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("plugin", "ui", "bambu-page.js"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestManifest(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("plugin", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	m := string(raw)
	got := map[string]string{}
	for _, line := range strings.Split(m, "\n") {
		line, _, _ = strings.Cut(line, "#")
		k, v, ok := strings.Cut(line, ":")
		if ok && !strings.HasPrefix(k, " ") {
			got[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	want := map[string]string{"id": "bambulab", "name": "{de: Bambu Lab, en: Bambu Lab}", "protocol": "1",
		"executable": "plugin-bambulab", "config_schema": "schema.json", "translations": "i18n"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if !regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z]+(\.[0-9A-Za-z]+)*)?$`).MatchString(got["version"]) {
		t.Errorf("version %q", got["version"])
	}
	for _, k := range []string{"builtin", "needs", "provides"} {
		if _, ok := got[k]; ok {
			t.Errorf("unexpected %s", k)
		}
	}
	for _, w := range []string{"element: bambu-page", "element: bambu-add-page", "script: ui/bambu-page.js", "add_device:", "page: add"} {
		if !strings.Contains(m, w) {
			t.Errorf("manifest lacks %q", w)
		}
	}
	if got["version"] != pluginVersion {
		t.Errorf("manifest version %s, code %s", got["version"], pluginVersion)
	}
	if n := strings.Count(m, "min: admin"); n != 17 { // 2 pages + 15 actions
		t.Errorf("%d admin-only entries, want 17", n)
	}
	for _, bad := range []string{"min: control", "min: view"} {
		if strings.Contains(m, bad) {
			t.Errorf("manifest has %q", bad)
		}
	}
	for _, a := range []string{"status", "list", "discover", "add", "remove", "raw", "cloud_status", "cloud_login", "cloud_verify", "cloud_resend",
		"cloud_token", "cloud_logout", "cloud_devices", "add_cloud", "set_mode"} {
		if !strings.Contains(m, "{id: "+a+", min: admin}") {
			t.Errorf("action %s missing or not admin-only", a)
		}
	}
}

func TestSchema(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("plugin", "schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Type       string `json:"type"`
		Properties map[string]struct {
			Type    string  `json:"type"`
			Title   string  `json:"title"`
			Default float64 `json:"default"`
			Min     int     `json:"minimum"`
			Max     int     `json:"maximum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if s.Type != "object" || len(s.Properties) != 2 {
		t.Fatalf("schema = %+v", s)
	}
	sc, rf := s.Properties["scan_seconds"], s.Properties["refresh_minutes"]
	if sc.Min != minScanSeconds || sc.Max != maxScanSeconds || sc.Default != defaultScanSeconds ||
		rf.Min != minRefreshMinutes || rf.Max != maxRefreshMinutes || rf.Default != defaultRefreshMinutes {
		t.Errorf("limits differ from the code: %+v %+v", sc, rf)
	}
	for lang, tx := range readTexts(t) {
		for name, pr := range s.Properties {
			if pr.Title == "" || tx[pr.Title] == "" {
				t.Errorf("%s: no text for %s", lang, name)
			}
		}
	}
}

func TestTextsComplete(t *testing.T) {
	texts := readTexts(t)
	for k, v := range texts["de"] {
		if v == "" || texts["en"][k] == "" {
			t.Errorf("key %s: de %q, en %q", k, v, texts["en"][k])
		}
	}
	for k := range texts["en"] {
		if texts["de"][k] == "" {
			t.Errorf("key %s missing in de", k)
		}
	}
}

var pageKey = regexp.MustCompile(`'(bambulab\.(?:ui|add|val|err)\.[a-z_.]+)'`)

// Every key the page uses exists in both languages, and no stale ones remain.
func TestPageTextKeysBothWays(t *testing.T) {
	js := readPage(t)
	used := map[string]bool{}
	for _, m := range pageKey.FindAllStringSubmatch(js, -1) {
		used[m[1]] = true
	}
	if len(used) < 30 {
		t.Fatalf("found only %d keys", len(used))
	}
	for lang, tx := range readTexts(t) {
		for k := range used {
			if tx[k] == "" {
				t.Errorf("%s: no text for %s", lang, k)
			}
		}
		for k := range tx {
			dynamic := strings.HasPrefix(k, "bambulab.err.") || strings.HasPrefix(k, "bambulab.ui.state.") || strings.HasPrefix(k, "bambulab.config.")
			if !used[k] && !dynamic {
				t.Errorf("%s: key %s is not used by the page", lang, k)
			}
		}
	}
	// Every error code the Go actions return has a text.
	codes := map[string]bool{}
	for _, f := range []string{"actions.go", "cloud_actions.go"} {
		src, _ := os.ReadFile(f)
		for _, m := range regexp.MustCompile(`errCode\("([a-z_]+)"`).FindAllStringSubmatch(string(src), -1) {
			codes[m[1]] = true
		}
	}
	// ... and every code cloudCode can return (the actions pass them on).
	api, _ := os.ReadFile("cloud_api.go")
	fn := string(api)[strings.Index(string(api), "func cloudCode"):]
	fn = fn[:strings.Index(fn, "\n}\n")]
	for _, m := range regexp.MustCompile(`return "([a-z_]+)"`).FindAllStringSubmatch(fn, -1) {
		codes[m[1]] = true
	}
	if len(codes) < 30 {
		t.Fatalf("found only %d error codes", len(codes))
	}
	for code := range codes {
		for lang, tx := range readTexts(t) {
			if tx["bambulab.err."+code] == "" {
				t.Errorf("%s: no text for error %s", lang, code)
			}
		}
	}
}

// The page runs in a sandboxed iframe (allow-scripts only, opaque origin):
// no form submit, no window.top, no fetch except the guarded text fallback.
func TestPageWorksInSandbox(t *testing.T) {
	js := readPage(t)
	for _, bad := range []string{"createElement('form'", "el('form'", "addEventListener('submit'", "window.top", "window.parent", "parent.", "XMLHttpRequest", "localStorage", "document.cookie", "innerHTML"} {
		if strings.Contains(js, bad) {
			t.Errorf("page uses %q, which does not work in the sandbox", bad)
		}
	}
	if n := strings.Count(js, "fetch("); n != 1 || !strings.Contains(js, "window.origin === 'null'") {
		t.Errorf("%d fetch calls, the only one must be the text fallback guarded against the sandbox", n)
	}
	if !strings.Contains(js, "window.smarthome.t") || strings.Index(js, "window.smarthome.t") > strings.Index(js, "texts[key]") {
		t.Error("window.smarthome.t must be asked before the fallback texts")
	}
	if !strings.Contains(js, "type: 'button'") || !strings.Contains(js, "ev.key === 'Enter'") {
		t.Error("buttons must be type=button and Enter handled by hand")
	}
	for _, call := range regexp.MustCompile(`call\('(\w+)'`).FindAllStringSubmatch(js, -1) {
		switch call[1] {
		case "list", "add", "remove", "raw", "discover", "cloud_status", "cloud_login", "cloud_verify", "cloud_resend", "cloud_token", "cloud_logout",
			"cloud_devices", "add_cloud", "set_mode":
		default:
			t.Errorf("page calls action %q", call[1])
		}
	}
	if !strings.Contains(js, "window.smarthome.pluginAction(PLUGIN_ID") {
		t.Error("actions go through window.smarthome.pluginAction")
	}
}

// A custom element is connected again whenever its parent re-inserts it, and
// a second attachShadow throws; in the sandbox frame any error ends the page.
func TestPageAttachesShadowOnce(t *testing.T) {
	lines := strings.Split(readPage(t), "\n")
	for i, l := range lines {
		if !strings.Contains(l, "attachShadow(") || strings.Contains(l, "if (!this.shadowRoot)") {
			continue
		}
		if i == 0 || !strings.Contains(lines[i-1], "if (this.shadowRoot) return;") {
			t.Errorf("line %d: attachShadow without a guard against a second connectedCallback", i+1)
		}
	}
}
