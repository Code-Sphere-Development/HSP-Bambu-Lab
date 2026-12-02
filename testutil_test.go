package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	testSerial = "01P00A123456789"
	testCode   = "s3cr3tC0de"
	testFP     = "AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99"
)

func sprintf(f string, a ...any) string { return fmt.Sprintf(f, a...) }

type stateRec struct {
	avail  pluginsdk.Availability
	reason string
	rep    map[string]any
}

type fakeSink struct {
	mu      sync.Mutex
	devices map[string]pluginsdk.Device
	upserts []string
	removes []string
	states  map[string]stateRec
	logs    []string
}

func newSink() *fakeSink {
	return &fakeSink{devices: map[string]pluginsdk.Device{}, states: map[string]stateRec{}}
}

func (s *fakeSink) UpsertDevice(d pluginsdk.Device) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devices[d.ExternalID] = d
	s.upserts = append(s.upserts, d.ExternalID)
	return nil
}

func (s *fakeSink) RemoveDevice(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.devices, id)
	s.removes = append(s.removes, id)
	return nil
}

func (s *fakeSink) StateWithReason(id string, a pluginsdk.Availability, reason string, rep any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := stateRec{avail: a, reason: reason}
	if rep != nil {
		b, _ := json.Marshal(rep)
		_ = json.Unmarshal(b, &r.rep)
	}
	s.states[id] = r
	return nil
}

func (s *fakeSink) Logf(level, format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, level+": "+sprintf(format, args...))
}

func (s *fakeSink) state(id string) (stateRec, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.states[id]
	return r, ok
}

func (s *fakeSink) device(id string) (pluginsdk.Device, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.devices[id]
	return d, ok
}

func (s *fakeSink) upsertCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.upserts)
}

func (s *fakeSink) logged(level string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, l := range s.logs {
		if strings.HasPrefix(l, level+":") {
			out = append(out, l)
		}
	}
	return out
}

func (s *fakeSink) allLogs() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.logs, "\n")
}

func (s *fakeSink) allStates() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(s.states)
	d, _ := json.Marshal(s.devices)
	return string(b) + string(d)
}

// eventually polls cond for up to 3 s.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

// --- fake link -------------------------------------------------------------------

type fakeConn struct {
	mu        sync.Mutex
	published [][]byte
	closed    bool
}

func (c *fakeConn) publish(p []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return fmt.Errorf("closed")
	}
	c.published = append(c.published, append([]byte(nil), p...))
	return nil
}

func (c *fakeConn) close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
}

func (c *fakeConn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func (c *fakeConn) all() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, p := range c.published {
		out = append(out, string(p))
	}
	return out
}

type dialResult struct {
	conn *fakeConn
	fp   string
	err  error
}

// fakeLink answers dials from a queue of results, then repeats the last one.
// It remembers the callbacks of the last successful dial.
type fakeLink struct {
	mu      sync.Mutex
	results []dialResult
	specs   []spec
	cb      callbacks
	conns   []*fakeConn
	onDial  func(spec)
}

func (l *fakeLink) dial(_ context.Context, s spec, cb callbacks) (conn, string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.specs = append(l.specs, s)
	if l.onDial != nil {
		l.onDial(s)
	}
	var r dialResult
	switch {
	case len(l.results) > 1:
		r, l.results = l.results[0], l.results[1:]
	case len(l.results) == 1:
		r = l.results[0]
	default:
		r = dialResult{err: fmt.Errorf("no result")}
	}
	if r.err != nil {
		return nil, r.fp, r.err
	}
	c := r.conn
	if c == nil {
		c = &fakeConn{}
	}
	l.cb = cb
	l.conns = append(l.conns, c)
	return c, r.fp, nil
}

func (l *fakeLink) dials() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.specs)
}

func (l *fakeLink) callbacks() callbacks {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cb
}

func (l *fakeLink) lastConn() *fakeConn {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.conns) == 0 {
		return nil
	}
	return l.conns[len(l.conns)-1]
}

const fullReport = `{"print":{"command":"push_status","msg":1,"gcode_state":"RUNNING","mc_percent":42,"mc_remaining_time":95,
"layer_num":12,"total_layer_num":240,"nozzle_temper":219.64,"nozzle_target_temper":220,"bed_temper":59.8,"bed_target_temper":60,
"chamber_temper":31,"cooling_fan_speed":"15","big_fan1_speed":"6","big_fan2_speed":"0","heatbreak_fan_speed":"15",
"subtask_name":"benchy","gcode_file":"benchy.gcode","stg_cur":0,"spd_lvl":2,"wifi_signal":"-45dBm",
"lights_report":[{"node":"chamber_light","mode":"on"}],"hms":[],"print_error":0,
"ams":{"ams":[{"id":"0","humidity":"4","tray":[{"id":"0","tray_type":"PLA","tray_color":"FF0000FF","remain":80},
{"id":"1","tray_type":"","tray_color":"00000000","remain":-1}]}],"tray_now":"0","ams_exist_bits":"1"},
"vt_tray":{"id":"254","tray_type":"PETG","tray_color":"00FF00FF","remain":-1}}}`

func testSpec() spec {
	s, err := buildSpec(testSerial, "Werkstatt", "192.168.1.40", testCode, testFP, "C12")
	if err != nil {
		panic(err)
	}
	return s
}

// newStarted returns a started handler with one stored printer and a fake link.
func newStarted(t *testing.T, l *fakeLink) (*handler, *fakeSink, context.CancelFunc) {
	t.Helper()
	dir := t.TempDir()
	if err := (store{dir}).save([]spec{testSpec()}); err != nil {
		t.Fatal(err)
	}
	return newStartedIn(t, l, dir)
}

func newStartedIn(t *testing.T, l *fakeLink, dir string) (*handler, *fakeSink, context.CancelFunc) {
	t.Helper()
	sink := newSink()
	ctx, cancel := context.WithCancel(context.Background())
	h := &handler{dataDir: dir, link: l, locale: "de", backoffBase: time.Millisecond, cmdRefresh: 10 * time.Millisecond, probeWait: 50 * time.Millisecond,
		scan: func(context.Context, time.Duration) []found { return nil }}
	if err := h.start(ctx, sink, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cancel)
	return h, sink, cancel
}

func capID(k string) string { return testSerial + "/" + k }
