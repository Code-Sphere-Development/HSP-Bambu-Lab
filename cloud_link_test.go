package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

func cloudSpec(t *testing.T, mode string) spec {
	t.Helper()
	sp, err := buildSpec(cloudDev, "Werkstatt", "192.168.1.40", testCode, testFP, "C12")
	if mode == modeCloud {
		sp, err = buildCloudSpec(cloudDev, "Werkstatt", "C12")
	}
	if err != nil {
		t.Fatal(err)
	}
	sp.Mode = mode
	return sp
}

// brokerEnv is a cloud environment whose cloud broker is the loopback
// broker. The broker's certificate is trusted for this test only; the
// connection verifies it like any other.
type brokerEnv struct {
	*cloudEnv
	b *miniBroker
}

func newBrokerEnv(t *testing.T, sp spec, brokerPassword string) *brokerEnv {
	t.Helper()
	var b *miniBroker
	e := newCloudEnv(t, []spec{sp}, func(h *handler, e *cloudEnv) {
		pw := brokerPassword
		if pw == "" {
			pw = e.f.token
		}
		b = newBroker(t, cloudUser, pw, cloudDev)
		h.cloudLink = &cloudLinker{h: h, broker: "127.0.0.1:" + b.port(), roots: b.pool()}
	})
	return &brokerEnv{cloudEnv: e, b: b}
}

// setLocal sets what the fake local link answers from now on.
func (e *cloudEnv) setLocal(r dialResult) {
	e.local.mu.Lock()
	e.local.results = []dialResult{r}
	e.local.mu.Unlock()
}

func cid(k string) string { return cloudDev + "/" + k }

func (e *brokerEnv) online(t *testing.T, want bool) {
	t.Helper()
	eventually(t, sprintf("online=%v", want), func() bool {
		r, ok := e.sink.state(cid("online"))
		return ok && r.rep != nil && r.rep["on"] == want
	})
}

func (e *brokerEnv) published(prefix string) int {
	n := 0
	for _, p := range e.b.published() {
		if strings.Contains(p[1], prefix) {
			n++
		}
	}
	return n
}

func TestCloudPrinterConnectsReportsAndTakesCommands(t *testing.T) {
	e := newBrokerEnv(t, cloudSpec(t, modeCloud), "")
	// Not logged in: unavailable with the reason, and nothing contacts the broker.
	eventually(t, "login reason", func() bool {
		r, ok := e.sink.state(cid("progress"))
		return ok && r.avail == pluginsdk.Unavailable && r.reason == text("de", "reason_cloud_login")
	})
	if e.b.connCount() != 0 {
		t.Error("the broker was contacted without a login")
	}
	e.login(t) // wakes the waiting printer
	e.online(t, true)
	if u, pw := e.b.credentials(); u != cloudUser || pw != e.f.token {
		t.Errorf("broker saw user %q, token ok: %v", u, pw == e.f.token)
	}
	eventually(t, "get_version and pushall", func() bool { return e.published("get_version") == 1 && e.published("pushall") >= 1 })
	for _, p := range e.b.published() {
		if p[0] != "device/"+cloudDev+"/request" {
			t.Errorf("published to %q", p[0])
		}
	}
	e.b.publish(fullReport)
	eventually(t, "progress", func() bool {
		r, ok := e.sink.state(cid("progress"))
		return ok && r.avail == pluginsdk.Available && r.rep["value"] == float64(42)
	})
	if r, _ := e.sink.state(cid("light")); r.rep["on"] != true {
		t.Errorf("light = %v", r)
	}
	if err := e.h.Command(context.Background(), cid("light"), "turn_off", nil); err != nil {
		t.Fatal(err)
	}
	eventually(t, "ledctrl", func() bool { return e.published(`"ledctrl"`) == 1 })
	if err := e.h.Command(context.Background(), cid("pause"), "press", nil); err != nil {
		t.Fatal(err)
	}
	eventually(t, "pause", func() bool { return e.published(`"command":"pause"`) == 1 })
	e.noSecrets(t)
}

func TestCloudBrokerRejectsTheTokenOnce(t *testing.T) {
	e := newBrokerEnv(t, cloudSpec(t, modeCloud), "a-different-token-0123456789")
	e.login(t)
	eventually(t, "login expired", func() bool {
		st, _ := act(t, e.h, "cloud_status", map[string]any{})
		return st["expired"] == true
	})
	eventually(t, "reason", func() bool {
		r, ok := e.sink.state(cid("progress"))
		return ok && r.avail == pluginsdk.Unavailable && r.reason == text("de", "reason_cloud_auth")
	})
	n := e.b.connCount()
	time.Sleep(150 * time.Millisecond) // many back-off rounds at 1 ms
	if got := e.b.connCount(); got != n || n != 1 {
		t.Errorf("connections: %d then %d; a rejected token must not be tried again", n, got)
	}
	if !strings.Contains(e.sink.allLogs(), "expired or was rejected") {
		t.Errorf("logs: %s", e.sink.allLogs())
	}
	e.noSecrets(t)
	// Commands are refused as unavailable.
	if err := e.h.Command(context.Background(), cid("pause"), "press", nil); codeOf(err) != pluginsdk.CodeAuthFailed {
		t.Errorf("command: %v", err)
	}
	// A new login lets it try again.
	e.f.token = jwt(cloudUser, time.Now().Add(time.Hour))
	e.f.tokenOK = e.f.token
	e.login(t)
	eventually(t, "second attempt", func() bool { return e.b.connCount() == 2 })
}

func TestCloudCertificateIsVerifiedAndFailureIsNotAnAuthError(t *testing.T) {
	var b *miniBroker
	e := newCloudEnv(t, []spec{cloudSpec(t, modeCloud)}, func(h *handler, e *cloudEnv) {
		b = newBroker(t, cloudUser, e.f.token, cloudDev)
		// No trusted roots: the system's. The broker's certificate is not one of them.
		h.cloudLink = &cloudLinker{h: h, broker: "127.0.0.1:" + b.port()}
	})
	e.login(t)
	eventually(t, "unavailable with the network reason", func() bool {
		r, ok := e.sink.state(cid("progress"))
		return ok && r.avail == pluginsdk.Unavailable && r.reason == text("de", "reason_cloud_net")
	})
	if u, _ := b.credentials(); u != "" {
		t.Error("credentials were sent over an unverified connection")
	}
	if st, _ := act(t, e.h, "cloud_status", map[string]any{}); st["expired"] != false {
		t.Error("a certificate failure was taken for a rejected token")
	}
}

func TestCloudPrinterNotBoundToTheAccount(t *testing.T) {
	var b *miniBroker
	e := newCloudEnv(t, []spec{cloudSpec(t, modeCloud)}, func(h *handler, e *cloudEnv) {
		b = newBroker(t, cloudUser, e.f.token, "01P00A000000000") // other printer's topic only
		h.cloudLink = &cloudLinker{h: h, broker: "127.0.0.1:" + b.port(), roots: b.pool()}
	})
	e.login(t)
	eventually(t, "reason", func() bool {
		r, ok := e.sink.state(cid("progress"))
		return ok && r.reason == text("de", "reason_cloud_unbound")
	})
}

func TestCloudSignatureLockMakesControlsUnavailable(t *testing.T) {
	e := newBrokerEnv(t, cloudSpec(t, modeCloud), "")
	e.login(t)
	e.online(t, true)
	locked := strings.Replace(fullReport, `"gcode_state":"RUNNING"`, `"gcode_state":"RUNNING","fun":"3EC1AFFF9CFF"`, 1)
	e.b.publish(locked)
	for _, k := range []string{"light", "pause", "resume", "stop", "speed"} {
		k := k
		eventually(t, k+" locked", func() bool {
			r, ok := e.sink.state(cid(k))
			return ok && r.avail == pluginsdk.Unavailable && r.reason == text("de", "reason_locked")
		})
	}
	// Reading still works.
	if r, _ := e.sink.state(cid("progress")); r.avail != pluginsdk.Available || r.rep["value"] != float64(42) {
		t.Errorf("progress = %+v", r)
	}
	before := e.published(`"ledctrl"`)
	err := e.h.Command(context.Background(), cid("light"), "turn_off", nil)
	if codeOf(err) != "control_locked" {
		t.Fatalf("command: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if e.published(`"ledctrl"`) != before {
		t.Error("an unsigned command was sent although the printer demands signatures")
	}
	// Developer mode switched on: the bit is gone, the controls return.
	e.b.publish(`{"print":{"command":"push_status","fun":"3EC18FFF9CFF"}}`)
	eventually(t, "light available again", func() bool { r, _ := e.sink.state(cid("light")); return r.avail == pluginsdk.Available })
	if err := e.h.Command(context.Background(), cid("light"), "turn_off", nil); err != nil {
		t.Errorf("command after unlock: %v", err)
	}
}

func TestSignatureRequiredDetection(t *testing.T) {
	cases := []struct {
		name  string
		print map[string]any
		want  bool
	}{
		{"nothing", map[string]any{}, false},
		{"fun with the bit", map[string]any{"fun": "3EC1AFFF9CFF"}, true},
		{"fun without the bit", map[string]any{"fun": "3EC18FFF9CFF"}, false},
		{"fun wins over flag3", map[string]any{"fun": "3EC18FFF9CFF", "flag3": float64(16)}, false},
		{"empty fun, flag3 bit", map[string]any{"fun": "", "flag3": float64(0x10)}, true},
		{"empty fun, flag3 other bits", map[string]any{"fun": "", "flag3": float64(0x10000)}, false},
		{"garbage fun", map[string]any{"fun": "zz"}, false},
		{"negative flag3", map[string]any{"flag3": float64(-1)}, false},
	}
	for _, c := range cases {
		s := newPrintState()
		s.print = c.print
		if got := s.signatureRequired(); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestLocalConnectionIgnoresTheCloudLockRule(t *testing.T) {
	// Existing local printers behave exactly as before.
	l := &fakeLink{results: []dialResult{{conn: &fakeConn{}, fp: testFP}}}
	h, sink, _ := newStarted(t, l)
	eventually(t, "connected", func() bool { return h.get(testSerial).isConnected() })
	l.callbacks().message([]byte(strings.Replace(fullReport, `"gcode_state":"RUNNING"`, `"gcode_state":"RUNNING","fun":"3EC1AFFF9CFF"`, 1)))
	eventually(t, "progress", func() bool { r, ok := sink.state(capID("progress")); return ok && r.avail == pluginsdk.Available })
	if r, _ := sink.state(capID("light")); r.avail != pluginsdk.Available {
		t.Errorf("light = %+v", r)
	}
	if err := h.Command(context.Background(), capID("light"), "turn_off", nil); err != nil {
		t.Errorf("local command: %v", err)
	}
}

func TestCloudPeerEvents(t *testing.T) {
	e := newBrokerEnv(t, cloudSpec(t, modeCloud), "")
	e.login(t)
	e.online(t, true)
	e.b.publish(fullReport)
	eventually(t, "progress", func() bool { r, _ := e.sink.state(cid("progress")); return r.avail == pluginsdk.Available })
	e.b.publish(`{"event":{"event":"client.disconnected","clientid":"x"}}`)
	e.online(t, false)
	eventually(t, "peer offline reason", func() bool {
		r, _ := e.sink.state(cid("progress"))
		return r.avail == pluginsdk.Unavailable && r.reason == text("de", "reason_peer_offline")
	})
	if err := e.h.Command(context.Background(), cid("pause"), "press", nil); err == nil {
		t.Error("a command was accepted for an offline printer")
	}
	pushes := e.published("pushall")
	e.b.publish(`{"event":{"event":"client.connected"}}`)
	e.online(t, true)
	eventually(t, "pushall after the printer came back", func() bool { return e.published("pushall") > pushes })
	// Any status report also means the printer is there.
	e.b.publish(`{"event":{"event":"client.disconnected"}}`)
	e.online(t, false)
	e.b.publish(`{"print":{"command":"push_status","mc_percent":50}}`)
	e.online(t, true)
}

func TestCloudEventParsing(t *testing.T) {
	for in, want := range map[string]string{
		`{"event":{"event":"client.connected"}}`: "client.connected",
		`{"print":{"command":"push_status"}}`:    "",
		`{"event":"x"}`:                          "",
		`not json "event"`:                       "",
		`{"event":null}`:                         "",
	} {
		if got := cloudEventName([]byte(in)); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
	if cloudEventName([]byte(`{"event":{"event":"`+strings.Repeat("x", 5000)+`"}}`)) != "" {
		t.Error("an oversize event was parsed")
	}
}

func TestAutoPrefersLocalAndNeverTouchesTheCloud(t *testing.T) {
	sp := cloudSpec(t, modeAuto)
	e := newBrokerEnv(t, sp, "")
	e.setLocal(dialResult{conn: &fakeConn{}, fp: testFP})
	e.login(t)
	eventually(t, "local connection", func() bool { p := e.h.get(cloudDev); return p != nil && p.isConnected() })
	time.Sleep(60 * time.Millisecond)
	if e.b.connCount() != 0 {
		t.Error("the cloud was used although the printer answers locally")
	}
	list, _ := act(t, e.h, "list", map[string]any{})
	if p := list["printers"].([]any)[0].(map[string]any); p["transport"] != "local" || p["mode"] != "auto" {
		t.Errorf("list = %v", p)
	}
}

func TestAutoFallsBackToTheCloudAndComesBackToLocal(t *testing.T) {
	sp := cloudSpec(t, modeAuto)
	e := newBrokerEnv(t, sp, "")
	e.setLocal(dialResult{err: errors.New("dial tcp: i/o timeout")})
	e.login(t)
	e.online(t, true)
	transport := func() string {
		list, _ := act(t, e.h, "list", map[string]any{})
		return list["printers"].([]any)[0].(map[string]any)["transport"].(string)
	}
	eventually(t, "cloud transport", func() bool { return transport() == "cloud" })
	e.b.publish(fullReport)
	eventually(t, "progress over the cloud", func() bool { r, _ := e.sink.state(cid("progress")); return r.avail == pluginsdk.Available })
	// The printer is reachable locally again: the plugin notices and moves over.
	local := &fakeConn{}
	e.setLocal(dialResult{conn: local, fp: testFP})
	eventually(t, "local transport", func() bool { return transport() == "local" })
	eventually(t, "pushall on the local connection", func() bool { return len(local.all()) > 0 })
	// Device and states survive the switch.
	if r, _ := e.sink.state(cid("progress")); r.avail != pluginsdk.Available {
		t.Errorf("progress after the switch: %+v", r)
	}
	if len(e.sink.removes) != 0 {
		t.Error("the device was removed")
	}
}

func TestAutoBothWaysFailShowsTheLocalReason(t *testing.T) {
	sp := cloudSpec(t, modeAuto)
	e := newCloudEnv(t, []spec{sp}, nil) // not logged in, local unreachable
	e.setLocal(dialResult{err: errAuth, fp: testFP})
	eventually(t, "reason", func() bool {
		r, ok := e.sink.state(cid("progress"))
		return ok && r.reason == text("de", "reason_auth")
	})
}

func TestLogoutDisconnectsCloudPrinters(t *testing.T) {
	e := newBrokerEnv(t, cloudSpec(t, modeCloud), "")
	e.login(t)
	e.online(t, true)
	if _, err := act(t, e.h, "cloud_logout", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	e.online(t, false)
	eventually(t, "login reason", func() bool {
		r, _ := e.sink.state(cid("progress"))
		return r.avail == pluginsdk.Unavailable && r.reason == text("de", "reason_cloud_login")
	})
}

func TestCloudRefreshIsNotFasterThanTwoMinutes(t *testing.T) {
	p := &printer{h: &handler{cfg: config{ScanSeconds: 8, RefreshMinutes: 1}}}
	if d := p.refreshInterval(modeCloud); d < 2*time.Minute {
		t.Errorf("cloud refresh = %v", d)
	}
	if d := p.refreshInterval(modeLocal); d != time.Minute {
		t.Errorf("local refresh = %v", d)
	}
}

func TestTransportsOfAMode(t *testing.T) {
	for _, c := range []struct {
		sp   spec
		want string
	}{
		{spec{}, "local"},
		{cloudSpec(t, modeLocal), "local"},
		{cloudSpec(t, modeCloud), "cloud"},
		{cloudSpec(t, modeAuto), "local,cloud"},
		{spec{Mode: modeAuto}, "cloud"}, // an automatic printer without local data
	} {
		if got := strings.Join(transports(c.sp), ","); got != c.want {
			t.Errorf("%+v: %s, want %s", c.sp, got, c.want)
		}
	}
}
