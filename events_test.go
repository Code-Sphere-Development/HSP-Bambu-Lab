package main

import "testing"

func eventOf(s *printState) (string, int64) { return s.ev.name, s.ev.seq }

func TestPrintEventsTransitions(t *testing.T) {
	s := newPrintState()
	step := func(body, want string) {
		t.Helper()
		_, before := eventOf(s)
		report(t, s, body)
		name, seq := eventOf(s)
		if want == "" {
			if seq != before {
				t.Fatalf("%s: unexpected event %s", body, name)
			}
			return
		}
		if name != want || seq <= before {
			t.Fatalf("%s: event %q seq %d (before %d), want %q", body, name, seq, before, want)
		}
	}
	step(`"gcode_state":"IDLE","print_error":0`, "") // first report: baseline only
	step(`"gcode_state":"IDLE","mc_percent":0`, "")
	step(`"gcode_state":"PREPARE"`, evStarted)
	step(`"gcode_state":"RUNNING"`, "")
	step(`"gcode_state":"PAUSE"`, evPaused)
	step(`"gcode_state":"RUNNING"`, evResumed)
	step(`"mc_percent":50`, "") // partial report without gcode_state
	step(`"gcode_state":"FINISH"`, evFinished)
	step(`"gcode_state":"FINISH"`, "") // no repeat
	step(`"gcode_state":"RUNNING"`, evStarted)
	step(`"gcode_state":"FAILED"`, evFailed)
	step(`"gcode_state":"IDLE"`, "")
	step(`"gcode_state":"RUNNING"`, evStarted)
	step(`"gcode_state":"FAILED","print_error":50348044`, evCanceled) // cancel, not failure
	step(`"print_error":50348044`, "")                                // repeated: no second event
}

func TestPrintEventNoEventOnFirstReport(t *testing.T) {
	for _, st := range []string{"RUNNING", "PAUSE", "FINISH", "FAILED"} {
		s := newPrintState()
		report(t, s, `"gcode_state":"`+st+`","print_error":50348044`)
		if _, seq := eventOf(s); seq != 0 {
			t.Errorf("%s: event %q on the first report", st, s.ev.name)
		}
		d := defs(testSpec(), "en", s)
		if v := capByKey(d, "print_event").state(s); v.avail == "available" {
			t.Errorf("%s: print_event has a state", st)
		}
	}
}

// After a reconnect the first report only sets the baseline again.
func TestPrintEventResyncOnReconnect(t *testing.T) {
	s := newPrintState()
	report(t, s, `"gcode_state":"RUNNING"`)
	s.resync() // the connection was lost and came back
	report(t, s, `"gcode_state":"FINISH"`)
	if _, seq := eventOf(s); seq != 0 {
		t.Errorf("event %q after reconnect", s.ev.name)
	}
	report(t, s, `"gcode_state":"RUNNING"`)
	if s.ev.name != evStarted {
		t.Errorf("event %q", s.ev.name)
	}
}

func TestPrintEventCapability(t *testing.T) {
	s := newPrintState()
	report(t, s, `"gcode_state":"RUNNING"`)
	report(t, s, `"gcode_state":"PAUSE"`)
	c := capByKey(defs(testSpec(), "de", s), "print_event")
	if c == nil || c.cap.Type != "event" {
		t.Fatalf("%+v", c)
	}
	v := c.state(s)
	if v.reported["event"] != evPaused || v.reported["seq"] == nil {
		t.Errorf("%v", v.reported)
	}
	if l := c.cap.Attributes["value_labels"].(map[string]string); l[evPaused] != "Druck pausiert" || len(l) != 6 {
		t.Errorf("labels %v", l)
	}
}
