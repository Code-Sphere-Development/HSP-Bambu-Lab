package main

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// The example reports in testdata/ are the "pushall" and "get_version"
// answers of ha-bambulab's mock data (already anonymized): a P3C with a tool
// changer and a built-in AMS 3P, and an H2C with a hotend rack.

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// loaded applies the report and the version answer of an example printer.
func loaded(t *testing.T, name string) *printState {
	t.Helper()
	s := newPrintState()
	if !s.apply(fixture(t, name+"_pushall")) {
		t.Fatal("report rejected")
	}
	if !s.applyVersion(fixture(t, name+"_version")) {
		t.Fatal("version answer rejected")
	}
	return s
}

func localSpec(model string) spec {
	return spec{Serial: "TESTSN0000001", Name: "x", Host: "10.0.0.1", AccessCode: "abcd1234", Fingerprint: testFP, Model: model}
}

type capIndex map[string]capDef

func indexDefs(t *testing.T, d []capDef) capIndex {
	t.Helper()
	idx := capIndex{}
	ids := map[string]bool{}
	for _, c := range d {
		if _, dup := idx[c.cap.Key]; dup {
			t.Errorf("duplicate key %s", c.cap.Key)
		}
		if ids[c.cap.ExternalID] {
			t.Errorf("duplicate external ID %s", c.cap.ExternalID)
		}
		idx[c.cap.Key] = c
		ids[c.cap.ExternalID] = true
	}
	return idx
}

func (i capIndex) val(t *testing.T, s *printState, key string) value {
	t.Helper()
	c, ok := i[key]
	if !ok {
		t.Fatalf("no capability %s", key)
	}
	return c.state(s)
}

func (i capIndex) number(t *testing.T, s *printState, key string) float64 {
	t.Helper()
	v := i.val(t, s, key)
	f, ok := v.reported["value"].(float64)
	if !ok || v.avail != pluginsdk.Available {
		t.Fatalf("%s = %+v", key, v)
	}
	return f
}

func (i capIndex) text(t *testing.T, s *printState, key string) string {
	t.Helper()
	v := i.val(t, s, key)
	str, ok := v.reported["value"].(string)
	if !ok || v.avail != pluginsdk.Available {
		t.Fatalf("%s = %+v", key, v)
	}
	return str
}

func (i capIndex) on(t *testing.T, s *printState, key string) bool {
	t.Helper()
	v := i.val(t, s, key)
	b, ok := v.reported["on"].(bool)
	if !ok || v.avail != pluginsdk.Available {
		t.Fatalf("%s = %+v", key, v)
	}
	return b
}

func TestNestedObjectsAreMerged(t *testing.T) {
	s := newPrintState()
	s.apply([]byte(`{"print":{"command":"push_status","xcam":{"spaghetti_detector":true,"printing_monitor":true},
"device":{"ctc":{"info":{"temp":30},"state":0},"nozzle":{"exist":65536,"info":[{"id":16,"type":"HS01"}]}},
"upgrade_state":{"new_version_state":2,"status":"IDLE"},"lights_report":[{"node":"chamber_light","mode":"on"},{"node":"work_light","mode":"off"}]}}`))
	s.apply([]byte(`{"print":{"command":"push_status","xcam":{"spaghetti_detector":false},
"device":{"ctc":{"info":{"temp":31}},"nozzle":{"info":[{"id":17,"type":"HS00"}]}},"upgrade_state":{"status":"RUNNING"},
"lights_report":[{"node":"chamber_light","mode":"off"}]}}`))
	if on, ok := s.xcamFlag("spaghetti_detector"); !ok || on {
		t.Errorf("changed field not taken: %v %v", on, ok)
	}
	if on, ok := s.xcamFlag("printing_monitor"); !ok || !on {
		t.Errorf("field the delta did not mention was dropped: %v %v", on, ok)
	}
	if v, _ := s.ctcTemp(); v != 31 {
		t.Errorf("ctc %v", v)
	}
	if s.path("device", "ctc", "state") == nil || s.path("device", "nozzle", "exist") == nil {
		t.Error("device siblings dropped")
	}
	if n, ok := intOf(s.path("upgrade_state", "new_version_state")); !ok || n != 2 || s.path("upgrade_state", "status") != "RUNNING" {
		t.Errorf("upgrade_state %v", s.print["upgrade_state"])
	}
	// Lists and scalars are replaced, not merged.
	if list, _ := s.print["lights_report"].([]any); len(list) != 1 {
		t.Errorf("list not replaced: %v", list)
	}
	// The hotend entries of both updates are kept, the list itself is not merged.
	if len(s.hot) != 2 {
		t.Errorf("hotends %v", s.hot)
	}
	// A scalar replaced by an object and the other way round.
	s.apply([]byte(`{"print":{"command":"push_status","a":1}}`))
	s.apply([]byte(`{"print":{"command":"push_status","a":{"b":2}}}`))
	s.apply([]byte(`{"print":{"command":"push_status","a":{"c":3}}}`))
	if m, _ := s.print["a"].(map[string]any); len(m) != 2 {
		t.Errorf("a = %v", s.print["a"])
	}
	s.apply([]byte(`{"print":{"command":"push_status","a":4}}`))
	if s.print["a"] != float64(4) {
		t.Errorf("a = %v", s.print["a"])
	}
}

func TestAMSKeepsItsOwnMerge(t *testing.T) {
	s := newPrintState()
	s.apply([]byte(`{"print":{"command":"push_status","ams":{"ams":[{"id":"0","tray":[{"id":"0","tray_type":"PLA","remain":80,"remain_g":-1}]}]}}}`))
	s.apply([]byte(`{"print":{"command":"push_status","ams":{"ams":[{"id":"0","tray":[{"id":"0","remain":79,"remain_g":790,"tray_sub_brands":"PLA Basic"}]}]}}}`))
	if _, ok := s.print["ams"]; ok {
		t.Error("ams must stay out of the flat report")
	}
	tr := s.trayData(trayKey{unit: "0", tray: "0"})
	if tr["tray_type"] != "PLA" || tr["remain"] != float64(79) {
		t.Errorf("tray %v", tr)
	}
	if !s.trayHasField(trayKey{unit: "0", tray: "0"}, "remain_g") || !s.trayHasField(trayKey{unit: "0", tray: "0"}, "sub_brands") {
		t.Error("tray fields not noted")
	}
}

func TestChamberFromCtc(t *testing.T) {
	s := newPrintState()
	// Low word current, high word target: 40 << 16 | 25.
	s.apply([]byte(fmt.Sprintf(`{"print":{"command":"push_status","chamber_temper":null,"device":{"ctc":{"info":{"temp":%d}}}}}`, 40<<16|25)))
	if v, ok := s.chamber(); !ok || v != 25 {
		t.Errorf("chamber %v %v", v, ok)
	}
	if !s.hasChamber() {
		t.Error("no chamber")
	}
	// chamber_temper still counts where the printer sends it.
	s.apply([]byte(`{"print":{"command":"push_status","chamber_temper":31.5}}`))
	if v, _ := s.chamber(); v != 31.5 {
		t.Errorf("chamber_temper %v", v)
	}
	s = newPrintState()
	s.apply([]byte(`{"print":{"command":"push_status","device":{"ctc":{"info":{"temp":-5}}}}}`))
	if _, ok := s.chamber(); ok {
		t.Error("negative value accepted")
	}
}

func TestVersionAnswer(t *testing.T) {
	s := newPrintState()
	for _, m := range []string{``, `{}`, `not json`, `{"info":{"command":"other","module":[{"name":"ota"}]}}`, `{"info":{"command":"get_version"}}`, `{"print":{"command":"push_status"}}`} {
		if s.applyVersion([]byte(m)) {
			t.Errorf("accepted %q", m)
		}
	}
	if !s.applyVersion(fixture(t, "p3c_version")) {
		t.Fatal("version rejected")
	}
	if s.product != "Bambu Lab P3C" || s.firmware != "01.01.03.00" {
		t.Errorf("product %q firmware %q", s.product, s.firmware)
	}
	if modelFromProduct(s.product) != "P3C" || modelName("P3C", "") != "P3C" {
		t.Error("model code")
	}
	// A reply without the ota module keeps what is known.
	s.applyVersion([]byte(`{"info":{"command":"get_version","module":[{"name":"ap2","sw_ver":"1"}]}}`))
	if s.firmware != "01.01.03.00" {
		t.Errorf("firmware lost: %q", s.firmware)
	}
	for product, code := range map[string]string{"Bambu Lab H2D Pro": "H2DPRO", "Bambu Lab A1 mini": "A1MINI", "Bambu Lab X2D": "X2D", "Bambu Lab A2L": "A2L", "Bambu Lab H3C": "H3C"} {
		if got := modelFromProduct(product); got != code {
			t.Errorf("%s -> %q", product, got)
		}
		if modelName(code, "") == "" {
			t.Errorf("no name for %s", code)
		}
	}
	if modelName("H2DPRO", "") != "H2D Pro" || modelFromProduct("Bambu Lab Nothing") != "" {
		t.Error("names")
	}
}

func TestP3CExampleReport(t *testing.T) {
	s := loaded(t, "p3c")
	sp := localSpec("P3C")
	d := defs(sp, "de", s)
	idx := indexDefs(t, d)

	// Nothing that existed before is gone, with the same external ID.
	for key, ext := range baselineP3C {
		c, ok := idx[key]
		if !ok {
			t.Errorf("capability %s is gone", key)
		} else if c.cap.ExternalID != sp.Serial+"/"+ext {
			t.Errorf("%s: external ID %s", key, c.cap.ExternalID)
		}
	}
	if d := defs(localSpec(""), "en", s); len(d) < len(baselineP3C) {
		t.Error("fewer capabilities without a model")
	}
	for _, c := range d {
		if c.cap.Type != pluginsdk.TypeButton && c.cap.Type != pluginsdk.TypeCamera && c.cap.Key != "online" && c.state == nil {
			t.Errorf("%s has no state function", c.cap.Key)
		}
		if c.state != nil {
			c.state(s) // no panic
		}
	}
	if _, ok := idx["camera"]; !ok {
		t.Error("camera missing")
	}
	if got := idx.number(t, s, "chamber"); got != 16 {
		t.Errorf("chamber %v", got)
	}

	// Seven slots of the built-in AMS 3P, named by their type.
	for n := 0; n < 7; n++ {
		if _, ok := idx[fmt.Sprintf("tray_material_36_%d", n)]; !ok {
			t.Errorf("slot %d missing", n)
		}
	}
	if got := idx["tray_material_36_0"].cap.Name; got != "AMS 3P, Fach 1: Material" {
		t.Errorf("slot name %q", got)
	}
	if got := defs(sp, "en", s); indexDefs(t, got)["tray_color_36_6"].cap.Name != "AMS 3P, slot 7: Color" {
		t.Errorf("english slot name %q", indexDefs(t, got)["tray_color_36_6"].cap.Name)
	}
	if got := idx.number(t, s, "tray_remaining_g_36_0"); got != 340 {
		t.Errorf("remaining g %v", got)
	}
	if got := idx.number(t, s, "tray_remaining_g_36_1"); got != 669 {
		t.Errorf("remaining g %v", got)
	}
	if got := idx.text(t, s, "tray_sub_brand_36_1"); got != "PLA Basic" {
		t.Errorf("sub brand %q", got)
	}
	for _, k := range []string{"tray_remaining_g_36_2", "tray_sub_brand_36_6"} {
		if _, ok := idx[k]; ok {
			t.Errorf("%s for an empty slot", k)
		}
	}

	// The seven tools of the rack.
	for n := 1; n <= 7; n++ {
		if _, ok := idx[fmt.Sprintf("hotend_%d", n)]; !ok {
			t.Errorf("hotend %d missing", n)
		}
		if !idx[fmt.Sprintf("hotend_wear_%d", n)].cap.Diagnostic {
			t.Errorf("hotend wear %d", n)
		}
	}
	if got := idx.text(t, s, "hotend_1"); got != "HS01 0,4 mm" {
		t.Errorf("hotend 1 %q", got)
	}
	if got := idx.number(t, s, "hotend_wear_3"); got != 0 {
		t.Errorf("wear %v", got)
	}
	if _, ok := idx["hotend_8"]; ok {
		t.Error("hotend 8")
	}

	// Firmware, update, print data, monitoring.
	if got := idx.text(t, s, "firmware"); got != "01.01.03.00" || !idx["firmware"].cap.Diagnostic {
		t.Errorf("firmware %q", got)
	}
	if idx.on(t, s, "update_available") || !idx["update_available"].cap.Diagnostic {
		t.Error("update available")
	}
	if got := idx.number(t, s, "speed_percent"); got != 100 {
		t.Errorf("speed %v", got)
	}
	if got := idx.text(t, s, "nozzle_type"); got != "HS01-0.4" {
		t.Errorf("nozzle type %q", got)
	}
	if got := idx.number(t, s, "nozzle_diameter"); got != 0.4 {
		t.Errorf("nozzle diameter %v", got)
	}
	if got := idx.number(t, s, "plate"); got != 2 {
		t.Errorf("plate %v", got)
	}
	if got := idx.number(t, s, "usb_free"); got != 33.1 {
		t.Errorf("usb free %v", got)
	}
	for _, k := range []string{"monitor_spaghetti", "monitor_first_layer", "monitor_marker", "monitor_printing"} {
		if !idx.on(t, s, k) || !idx[k].cap.Diagnostic || idx[k].cap.Type != pluginsdk.TypeBinarySensor {
			t.Errorf("%s", k)
		}
	}
	if idx.on(t, s, "work_light") { // "flashing"
		t.Error("work light on")
	}
	if idx["work_light"].cap.Type != pluginsdk.TypeBinarySensor {
		t.Error("work light must be read-only")
	}
	if idx.on(t, s, "door") {
		t.Error("door open")
	}
	// Not for a model without a door sensor reading.
	if _, ok := indexDefs(t, defs(localSpec("P1S"), "de", s))["door"]; ok {
		t.Error("door for a P1S")
	}

	// The stage 74 of the real printer has a text in both languages.
	for _, loc := range []string{"de", "en"} {
		lbl := indexDefs(t, defs(sp, loc, s))["stage"].cap.Attributes["value_labels"].(map[string]string)
		if lbl["74"] == "" || lbl["29"] == "" || lbl["82"] == "" || lbl["255"] == "" {
			t.Errorf("%s: labels %v", loc, lbl)
		}
	}
	if d, e := text("de", "stage_74"), text("en", "stage_74"); d == "" || e == "" || d == e {
		t.Errorf("stage_74 %q %q", d, e)
	}
}

func TestStageLabelsComplete(t *testing.T) {
	// ha-bambulab const.py CURRENT_STAGE_IDS: 0-77 and 82.
	for n := 0; n <= 77; n++ {
		for _, loc := range []string{"de", "en"} {
			if text(loc, fmt.Sprintf("stage_%d", n)) == "" {
				t.Errorf("%s: no text for stage %d", loc, n)
			}
		}
	}
	if text("de", "stage_82") == "" || text("en", "stage_82") == "" {
		t.Error("stage 82")
	}
}

func TestH2CExampleReport(t *testing.T) {
	s := loaded(t, "h2c")
	sp := localSpec("H2C")
	idx := indexDefs(t, defs(sp, "de", s))
	for key, ext := range baselineH2C {
		c, ok := idx[key]
		if !ok {
			t.Errorf("capability %s is gone", key)
		} else if c.cap.ExternalID != sp.Serial+"/"+ext {
			t.Errorf("%s: external ID %s", key, c.cap.ExternalID)
		}
	}
	if got := idx.number(t, s, "chamber"); got != 35 {
		t.Errorf("chamber %v", got)
	}
	// Slots 16-21; 20 is the one in the extruder (tar_id), its data comes from the extruder entry.
	for n := 1; n <= 6; n++ {
		if _, ok := idx[fmt.Sprintf("hotend_%d", n)]; !ok {
			t.Errorf("hotend %d missing", n)
		}
	}
	if _, ok := idx["hotend_7"]; ok {
		t.Error("hotend 7")
	}
	if got := idx.text(t, s, "hotend_1"); got != "HS00 0,2 mm" {
		t.Errorf("hotend 1 %q", got)
	}
	if got := idx.text(t, s, "hotend_5"); got != "HS01 0,4 mm (aktiv)" {
		t.Errorf("mounted hotend %q", got)
	}
	if got := idx.text(t, s, "hotend_3"); got != "HS01 0,6 mm" {
		t.Errorf("hotend 3 %q", got)
	}
	en := indexDefs(t, defs(sp, "en", s))
	if got := en.text(t, s, "hotend_3"); got != "HS01 0.6 mm" {
		t.Errorf("english %q", got)
	}
	// No P3C-only fields on an H2C.
	if _, ok := idx["usb_free"]; ok {
		t.Error("usb_free without a USB storage")
	}
	if idx.on(t, s, "door") {
		t.Error("door open")
	}
	if got := idx.text(t, s, "firmware"); got == "" {
		t.Error("firmware")
	}
}

func TestHotendDeltaAndEmptySlot(t *testing.T) {
	s := newPrintState()
	s.apply([]byte(`{"print":{"command":"push_status","device":{"nozzle":{"exist":196608,"tar_id":255,"info":[
{"id":16,"addr_id":0,"type":"HS01","diameter":0.4,"wear":1.5,"sn":"X"},{"id":17,"addr_id":1,"type":"HS01","diameter":0.6,"sn":"Y"}]}}}}`))
	// Tool 1 is picked up: its live id is 0 now; the update names only it.
	s.apply([]byte(`{"print":{"command":"push_status","device":{"nozzle":{"exist":131072,"info":[{"id":0,"addr_id":0,"temp":200}]}}}}`))
	idx := indexDefs(t, defs(localSpec("P3C"), "de", s))
	if got := idx.text(t, s, "hotend_1"); got != "HS01 0,4 mm (aktiv)" {
		t.Errorf("mounted %q", got)
	}
	if got := idx.number(t, s, "hotend_wear_1"); got != 1.5 {
		t.Errorf("wear kept? %v", got)
	}
	if got := idx.text(t, s, "hotend_2"); got != "HS01 0,6 mm" {
		t.Errorf("docked %q", got)
	}
	// Returned to the rack.
	s.apply([]byte(`{"print":{"command":"push_status","device":{"nozzle":{"exist":196608,"info":[{"id":16,"addr_id":0}]}}}}`))
	idx = indexDefs(t, defs(localSpec("P3C"), "de", s))
	if got := idx.text(t, s, "hotend_1"); got != "HS01 0,4 mm" {
		t.Errorf("returned %q", got)
	}
	// A slot whose bit is not set is empty.
	s.apply([]byte(`{"print":{"command":"push_status","device":{"nozzle":{"exist":65536}}}}`))
	idx = indexDefs(t, defs(localSpec("P3C"), "en", s))
	if got := idx.text(t, s, "hotend_2"); got != "empty" {
		t.Errorf("empty %q", got)
	}
	// No rack, no hotends: an ordinary nozzle block.
	s2 := newPrintState()
	s2.apply([]byte(`{"print":{"command":"push_status","device":{"nozzle":{"exist":3,"info":[{"id":0,"type":"HS01","diameter":0.4},{"id":1,"type":"HS01","diameter":0.4}]}}}}`))
	for k := range indexDefs(t, defs(localSpec("H2D"), "de", s2)) {
		if strings.HasPrefix(k, "hotend") {
			t.Errorf("hotend %s without a rack", k)
		}
	}
}

func TestDoorAndUpdateReadings(t *testing.T) {
	s := newPrintState()
	s.apply([]byte(`{"print":{"command":"push_status","stat":"46A58008","upgrade_state":{"new_version_state":1}}}`))
	if open, ok := s.doorOpen(); !ok || !open {
		t.Errorf("door %v %v", open, ok)
	}
	if avail, ok := s.updateAvailable(); !ok || !avail {
		t.Errorf("update %v %v", avail, ok)
	}
	s.apply([]byte(`{"print":{"command":"push_status","stat":"46258008","upgrade_state":{"new_version_state":7}}}`))
	if open, ok := s.doorOpen(); !ok || open {
		t.Errorf("door %v %v", open, ok)
	}
	if _, ok := s.updateAvailable(); ok {
		t.Error("unknown state value taken")
	}
	s.apply([]byte(`{"print":{"command":"push_status","stat":"zz"}}`))
	if _, ok := s.doorOpen(); ok {
		t.Error("invalid stat taken")
	}
}

func TestClassicAMSNamesStay(t *testing.T) {
	s := newPrintState()
	s.apply([]byte(`{"print":{"command":"push_status","ams":{"ams":[
{"id":"0","info":"2003","tray":[{"id":"0","tray_type":"PLA"}]},{"id":"128","info":"2103","tray":[{"id":"0","tray_type":"PETG"}]}]}}}`))
	idx := indexDefs(t, defs(localSpec("P1S"), "de", s))
	if got := idx["tray_material_0_0"].cap.Name; got != "AMS 1, Fach 1: Material" {
		t.Errorf("classic %q", got)
	}
	if got := idx["tray_material_128_0"].cap.Name; got != "AMS HT 1: Material" {
		t.Errorf("AMS HT %q", got)
	}
}

// A built-in unit is also named by a version module with its id.
func TestRackUnitNamedByModule(t *testing.T) {
	s := newPrintState()
	s.apply([]byte(`{"print":{"command":"push_status","ams":{"ams":[{"id":"33","tray":[{"id":"0","tray_type":"PLA"}]}]}}}`))
	if got := indexDefs(t, defs(localSpec("P3C"), "de", s))["tray_material_33_0"].cap.Name; got != "AMS 34, Fach 1: Material" {
		t.Errorf("before the version answer: %q", got)
	}
	s.applyVersion([]byte(`{"info":{"command":"get_version","module":[{"name":"n11a/33","product_name":"AMS 3P","sn":"X"}]}}`))
	if got := indexDefs(t, defs(localSpec("P3C"), "de", s))["tray_material_33_0"].cap.Name; got != "AMS 3P, Fach 1: Material" {
		t.Errorf("with the module: %q", got)
	}
}

func TestModelAdoptedFromVersionAnswer(t *testing.T) {
	const serial = "99X00A123456789"
	sp, err := buildSpec(serial, "Werkstatt", "192.168.1.40", testCode, testFP, "")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := (store{dir}).save([]spec{sp}); err != nil {
		t.Fatal(err)
	}
	c := &fakeConn{}
	l := &fakeLink{results: []dialResult{{conn: c, fp: testFP}}}
	h, sink, _ := newStartedIn(t, l, dir)
	extID := "bambu-" + strings.ToLower(serial)
	eventually(t, "connected", func() bool {
		r, ok := sink.state(serial + "/online")
		return ok && r.rep["on"] == true
	})
	if d, _ := sink.device(extID); d.Model != "Bambu-Lab-Drucker" {
		t.Errorf("model before: %q", d.Model)
	}
	if got := c.all(); len(got) < 2 || !strings.Contains(got[0], "get_version") {
		t.Errorf("no version request on the local connection: %v", got)
	}
	l.callbacks().message(fixture(t, "p3c_version"))
	eventually(t, "model reported", func() bool {
		d, _ := sink.device(extID)
		return d.Model == "P3C"
	})
	eventually(t, "firmware sensor", func() bool {
		r, ok := sink.state(serial + "/firmware")
		return ok && r.rep["value"] == "01.01.03.00"
	})
	specs, _, err := (store{dir}).load()
	if err != nil || len(specs) != 1 || specs[0].Model != "P3C" {
		t.Fatalf("stored %+v %v", specs, err)
	}
	// A known model is not replaced.
	l.callbacks().message([]byte(`{"info":{"command":"get_version","module":[{"name":"ota","product_name":"Bambu Lab H2D","sw_ver":"1.0"}]}}`))
	eventually(t, "second answer taken", func() bool {
		r, _ := sink.state(serial + "/firmware")
		return r.rep["value"] == "1.0"
	})
	if d, _ := sink.device(extID); d.Model != "P3C" {
		t.Errorf("model replaced: %q", d.Model)
	}
	_ = h
}

func TestUnknownModelStaysUnknown(t *testing.T) {
	const serial = "99X00A123456789"
	sp, _ := buildSpec(serial, "x", "192.168.1.40", testCode, testFP, "")
	dir := t.TempDir()
	_ = (store{dir}).save([]spec{sp})
	c := &fakeConn{}
	l := &fakeLink{results: []dialResult{{conn: c, fp: testFP}}}
	_, sink, _ := newStartedIn(t, l, dir)
	eventually(t, "connected", func() bool { r, ok := sink.state(serial + "/online"); return ok && r.rep["on"] == true })
	l.callbacks().message([]byte(`{"info":{"command":"get_version","module":[{"name":"ota","product_name":"Bambu Lab Z9","sw_ver":"2.0"}]}}`))
	eventually(t, "firmware", func() bool { r, _ := sink.state(serial + "/firmware"); return r.rep["value"] == "2.0" })
	if d, _ := sink.device("bambu-" + strings.ToLower(serial)); d.Model != "Bambu-Lab-Drucker" {
		t.Errorf("model %q", d.Model)
	}
}

// A rack slot holding a tool that is no hotend (version module "pcm<n>") is
// named by its product, the key stays hotend_<n>.
func TestRackToolIsNamedByProduct(t *testing.T) {
	s := newPrintState()
	if !s.applyVersion([]byte(`{"info":{"command":"get_version","module":[
		{"name":"ota","product_name":"Bambu Lab P3C","sw_ver":"01.00.00.00"},
		{"name":"he0","product_name":"Hotend (1)"},
		{"name":"pcm1","product_name":"CraftTool (2)"}]}}`)) {
		t.Fatal("version not applied")
	}
	if !s.apply([]byte(`{"print":{"command":"push_status","device":{"nozzle":{"exist":196608,"tar_id":16,"info":[
		{"addr_id":0,"id":16,"type":"HS01","diameter":0.4,"wear":0},
		{"addr_id":1,"id":17,"type":"CP99","diameter":0,"wear":0}]}}}}`)) {
		t.Fatal("report not applied")
	}
	idx := indexDefs(t, defs(localSpec("P3C"), "de", s))
	h, ok := idx["hotend_1"]
	if !ok || h.cap.Name != "Hotend 1" || h.state(s).reported["value"] != "HS01 0,4 mm" {
		t.Fatalf("hotend_1: %+v", h.cap)
	}
	c, ok := idx["hotend_2"]
	if !ok || c.cap.Name != "Werkzeug 2" || c.state(s).reported["value"] != "CraftTool CP99" {
		t.Fatalf("hotend_2: %+v %v", c.cap, c.state(s).reported)
	}
	if w := idx["hotend_wear_2"]; w.cap.Name != "Werkzeug 2: Verschleiß" {
		t.Fatalf("hotend_wear_2: %q", w.cap.Name)
	}
}
