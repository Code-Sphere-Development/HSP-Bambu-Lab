package main

import "testing"

// zone_info lists are partial reports: a zone or field that is absent keeps
// its value, and zones are never dropped.
func TestAMSZonesMergeAndSensors(t *testing.T) {
	s := newPrintState()
	s.apply([]byte(`{"print":{"command":"push_status","ams":{"ams":[{"id":"36","info":"240002007","tray":[{"id":"0"}],
"zone_info":[{"zone_id":0,"humidity_raw":"41","temp":"16.2","dry_time":8,"zone_slots":[0,1]},{"zone_id":1,"humidity_raw":"33","temp":"29.5"}]}]}}}`))
	// A partial report: only zone 1's temperature, and a zone without id.
	s.apply([]byte(`{"print":{"command":"push_status","ams":{"ams":[{"id":"36","zone_info":[{"zone_id":1,"temp":"30.5"},{"temp":"99"},{"zone_id":9,"temp":"20"}]}]}}}`))
	// A report without zone_info keeps all of them.
	s.apply([]byte(`{"print":{"command":"push_status","ams":{"ams":[{"id":"36","tray":[{"id":"1"}]}]}}}`))

	d := defs(testSpec(), "en", s)
	want := map[string]float64{
		"ams36_zone0_humidity": 41, "ams36_zone0_temperature": 16.2, "ams36_zone0_dry_time": 8,
		"ams36_zone1_humidity": 33, "ams36_zone1_temperature": 30.5,
	}
	for k, v := range want {
		c := capByKey(d, k)
		if c == nil {
			t.Fatalf("%s missing", k)
		}
		if got := c.state(s).reported["value"]; got != v {
			t.Errorf("%s = %v, want %v", k, got, v)
		}
	}
	if capByKey(d, "ams36_zone1_dry_time") != nil || capByKey(d, "ams36_zone9_temperature") != nil {
		t.Error("capability for a value that was never reported")
	}
	h := capByKey(d, "ams36_zone1_humidity")
	if h.cap.Name != "AMS 3P Zone 2: Humidity" || h.cap.Attributes["unit"] != "%" || h.cap.DisplayHint != "humidity" || h.cap.ExternalID != testSerial+"/ams36/zone1/humidity" {
		t.Errorf("%+v", h.cap)
	}
	if dt := capByKey(d, "ams36_zone0_dry_time"); !dt.cap.Diagnostic || dt.cap.Attributes["unit"] != "min" {
		t.Errorf("%+v", dt.cap)
	}
	// The unit's own sensors are untouched.
	if capByKey(d, "ams36_humidity") != nil {
		t.Error("zone value taken as unit humidity")
	}
}

func TestAMSZonesInFixture(t *testing.T) {
	s := loaded(t, "p3c")
	d := defs(testSpec(), "de", s)
	for _, k := range []string{"ams36_zone0_humidity", "ams36_zone0_temperature", "ams36_zone0_dry_time"} {
		if capByKey(d, k) == nil {
			t.Errorf("%s missing", k)
		}
	}
}

// The state capability marks the device as a printer; no other capability does.
func TestDeviceTypeOnStateCapability(t *testing.T) {
	d := defs(testSpec(), "en", loaded(t, "p3c"))
	n := 0
	for _, c := range d {
		if c.cap.Attributes["device_type"] != nil {
			n++
			if c.cap.Key != "state" || c.cap.Attributes["device_type"] != "printer" {
				t.Errorf("device_type on %s: %v", c.cap.Key, c.cap.Attributes["device_type"])
			}
		}
	}
	if n != 1 {
		t.Errorf("%d capabilities carry device_type", n)
	}
}
