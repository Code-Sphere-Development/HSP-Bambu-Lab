package main

import (
	"strings"
	"time"
)

// Print events, derived from changes of gcode_state (and the cancel code of
// print_error) like ha-bambulab's event_print_* callbacks (models.py). Only
// real transitions fire: the first report after the plugin started or the
// connection was re-established only sets the baseline (see resync).

// Event names reported by the print_event capability.
const (
	evStarted  = "print_started"
	evPaused   = "print_paused"
	evResumed  = "print_resumed"
	evFinished = "print_finished"
	evFailed   = "print_failed"
	evCanceled = "print_canceled"
)

// cancelPrintError is the print_error the printer sends when a print is
// canceled by the user (0300_400C).
const cancelPrintError = 50348044

// eventTracker remembers what the last report said.
type eventTracker struct {
	state     string // last gcode_state, upper case; "" until seen
	perr      float64
	perrKnown bool
	name      string // last event
	seq       int64  // increases with every event
}

// resync forgets the baseline: the next report must not fire an event, since
// whatever happened while the printer was out of sight is not a transition.
func (s *printState) resync() {
	s.ev.state, s.ev.perrKnown = "", false
}

func printIdle(state string) bool {
	return state == "IDLE" || state == "FAILED" || state == "FINISH"
}

// trackEvents compares the merged state with the baseline and records at most
// one event per report (the most significant one).
func (s *printState) trackEvents() {
	prev, prevErr, prevErrKnown := s.ev.state, s.ev.perr, s.ev.perrKnown
	cur := prev
	if v, ok := s.str("gcode_state"); ok && v != "" {
		cur = strings.ToUpper(v)
	}
	errNow, errOK := s.num("print_error")
	if errOK {
		s.ev.perr, s.ev.perrKnown = errNow, true
	}
	s.ev.state = cur
	if prev == "" {
		return // first report: baseline only
	}
	canceled := errOK && errNow == cancelPrintError && prevErrKnown && prevErr == 0
	var name string
	switch {
	case canceled:
		name = evCanceled
	case cur == "FAILED" && prev != "FAILED":
		name = evFailed
	case cur == "FINISH" && prev != "FINISH":
		name = evFinished
	case prev == "RUNNING" && cur == "PAUSE":
		name = evPaused
	case prev == "PAUSE" && cur == "RUNNING":
		name = evResumed
	case printIdle(prev) && !printIdle(cur):
		name = evStarted
	}
	if name == "" {
		return
	}
	// The sequence number is time based, so it keeps increasing across
	// plugin restarts.
	seq := time.Now().UnixMilli()
	if seq <= s.ev.seq {
		seq = s.ev.seq + 1
	}
	s.ev.name, s.ev.seq = name, seq
}
