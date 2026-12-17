package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const otherFP = "11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00"

// ipInt is a dotted address as the printer reports it (little endian).
func ipInt(a, b, c, d uint32) uint32 { return a | b<<8 | c<<16 | d<<24 }

func netReport(ip uint32) string {
	return sprintf(`{"print":{"command":"push_status","msg":1,"gcode_state":"IDLE","net":{"conf":16,"info":[{"ip":0,"mask":0},{"ip":%d,"mask":16777215}]},`+
		`"ipcam":{"ipcam_dev":"1","rtsp_url":"rtsps://192.168.1.40:322/streaming/live/1"}}}`, ip)
}

func (e *cloudEnv) storedPrinter(t *testing.T, serial string) (storedPrinter, bool) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(e.dir, storeFile))
	if err != nil {
		return storedPrinter{}, false
	}
	var l storedList
	if err := json.Unmarshal(raw, &l); err != nil {
		t.Fatal(err)
	}
	for _, p := range l.Printers {
		if p.Serial == serial {
			return p, true
		}
	}
	return storedPrinter{}, false
}

// waitLocal waits until the local access is in printers.json (it is saved
// after it is set in memory).
func (e *cloudEnv) waitLocal(t *testing.T) {
	t.Helper()
	eventually(t, "local access stored", func() bool { st, _ := e.storedPrinter(t, cloudDev); return st.AccessCode != "" })
}

func (e *cloudEnv) warnLines(sub string) int {
	n := 0
	for _, l := range e.sink.logged("warn") {
		if strings.Contains(l, sub) {
			n++
		}
	}
	return n
}

// cloudPrinterOnline starts a cloud printer (no local data) with the cloud login.
func cloudPrinterOnline(t *testing.T, sp spec) *brokerEnv {
	t.Helper()
	e := newBrokerEnv(t, sp, "")
	e.login(t)
	e.online(t, true)
	return e
}

func TestReportedLANConversionAndPrivateOnly(t *testing.T) {
	for _, c := range []struct {
		n    float64
		want string
		ok   bool
	}{
		{float64(ipInt(192, 168, 1, 40)), "192.168.1.40", true},
		{1594493450, "10.10.10.95", true}, // example of the ha-bambulab source (0x5F0A0A0A, little endian)
		{float64(ipInt(10, 1, 2, 3)), "10.1.2.3", true},
		{float64(ipInt(172, 16, 0, 9)), "172.16.0.9", true},
		{float64(ipInt(169, 254, 3, 4)), "169.254.3.4", true},
		{float64(ipInt(172, 32, 0, 9)), "", false},
		{float64(ipInt(8, 8, 8, 8)), "", false},
		{float64(ipInt(127, 0, 0, 1)), "", false},
		{float64(ipInt(224, 0, 0, 1)), "", false},
		{0, "", false}, {-5, "", false}, {4294967296, "", false}, {1.5, "", false},
	} {
		got, ok := lanFromInt(c.n)
		if got != c.want || ok != c.ok {
			t.Errorf("lanFromInt(%v) = %q, %v", c.n, got, ok)
		}
	}
	st := newPrintState()
	st.apply([]byte(netReport(ipInt(192, 168, 1, 40))))
	if h, ok := reportedLAN(st); !ok || h != "192.168.1.40" {
		t.Errorf("first non-zero entry: %q %v", h, ok)
	}
	if _, ok := reportedLAN(newPrintState()); ok {
		t.Error("no net info must give no address")
	}
}

func TestAutoRetryIntervals(t *testing.T) {
	h := &handler{}
	if h.autoRetryEvery(1) != 10*time.Minute || h.autoRetryEvery(autoFastTries-1) != 10*time.Minute || h.autoRetryEvery(autoFastTries) != time.Hour {
		t.Error("wrong default intervals")
	}
}

func TestAutoLocalAdoptsAddressAndCodeFromTheCloud(t *testing.T) {
	e := cloudPrinterOnline(t, cloudSpec(t, modeCloud))
	if r, _ := e.sink.state(cid("camera")); r.avail == pluginsdk.Available {
		t.Fatal("the camera is available before any local access")
	}
	e.setLocal(dialResult{conn: &fakeConn{}, fp: testFP})
	e.b.publish(netReport(ipInt(192, 168, 1, 40)))
	e.waitLocal(t)
	sp := e.h.get(cloudDev).snapshot()
	if sp.Host != "192.168.1.40" || sp.AccessCode != "SECRETCODE" || sp.Fingerprint != testFP || sp.Mode != modeCloud {
		t.Errorf("spec = host %q fp %q mode %q", sp.Host, sp.Fingerprint, sp.Mode)
	}
	// The probe ran against the reported address with the cloud's code and no pin yet.
	e.local.mu.Lock()
	first := e.local.specs[0]
	e.local.mu.Unlock()
	if first.Host != "192.168.1.40" || first.AccessCode != "SECRETCODE" || first.Fingerprint != "" {
		t.Errorf("probe spec = host %q pinned %q", first.Host, first.Fingerprint)
	}
	if !first.verifyCA {
		t.Error("the first contact must require a certificate signed by Bambu Lab")
	}
	if e.h.get(cloudDev).snapshot().verifyCA {
		t.Error("verifyCA must not stay in the stored spec")
	}
	eventually(t, "camera", func() bool { r, _ := e.sink.state(cid("camera")); return r.avail == pluginsdk.Available })
	if st, ok := e.storedPrinter(t, cloudDev); !ok || st.Host != "192.168.1.40" || st.AccessCode != "SECRETCODE" || st.Fingerprint != testFP || st.Mode != modeCloud {
		t.Errorf("printers.json = %+v", st)
	}
	// The status keeps coming through the cloud.
	list, _ := act(t, e.h, "list", map[string]any{})
	if p := list["printers"].([]any)[0].(map[string]any); p["transport"] != "cloud" || p["mode"] != "cloud" || p["has_local"] != true {
		t.Errorf("list = %v", p)
	}
	// Same address again: nothing more to do.
	n := e.local.dials()
	e.b.publish(netReport(ipInt(192, 168, 1, 40)))
	time.Sleep(60 * time.Millisecond)
	if e.local.dials() != n {
		t.Error("a repeated report caused another probe")
	}
	// No secret anywhere the plugin shows or logs something.
	devs, _ := act(t, e.h, "cloud_devices", map[string]any{"refresh": true})
	st, _ := act(t, e.h, "status", map[string]any{})
	raw, err := e.h.Action(context.Background(), "raw", json.RawMessage(`{"serial":"`+cloudDev+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	e.noSecrets(t, devs, list, st, json.RawMessage(raw))
	if !strings.Contains(sprintf("%v %#v %+v", cloudDevice{Serial: "S", AccessCode: "SECRETCODE"}, cloudDevice{AccessCode: "SECRETCODE"}, cloudDevice{AccessCode: "SECRETCODE"}), "cloudDevice") {
		t.Error("cloudDevice has no String")
	}
	e.noSecrets(t, sprintf("%v %#v %+v", cloudDevice{AccessCode: "SECRETCODE"}, cloudDevice{AccessCode: "SECRETCODE"}, cloudDevice{AccessCode: "SECRETCODE"}))
	// set_mode auto works with the data gained this way.
	if _, err := act(t, e.h, "set_mode", map[string]any{"serial": cloudDev, "mode": "auto"}); err != nil {
		t.Fatalf("set_mode auto: %v", err)
	}
	eventually(t, "local transport", func() bool {
		l, _ := act(t, e.h, "list", map[string]any{})
		return l["printers"].([]any)[0].(map[string]any)["transport"] == "local"
	})
	if st, _ := e.storedPrinter(t, cloudDev); st.Mode != modeAuto {
		t.Errorf("stored mode = %q", st.Mode)
	}
}

func TestAutoLocalKeepsDataOnLogoutAndDropsItOnRemove(t *testing.T) {
	e := cloudPrinterOnline(t, cloudSpec(t, modeCloud))
	e.setLocal(dialResult{conn: &fakeConn{}, fp: testFP})
	e.b.publish(netReport(ipInt(192, 168, 1, 40)))
	e.waitLocal(t)
	if _, err := act(t, e.h, "cloud_logout", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if st, ok := e.storedPrinter(t, cloudDev); !ok || st.AccessCode != "SECRETCODE" || st.Fingerprint != testFP {
		t.Errorf("after logout: %+v", st)
	}
	if !e.h.get(cloudDev).snapshot().hasLocal() {
		t.Error("logout dropped the local data")
	}
	if _, err := act(t, e.h, "remove", map[string]any{"serial": cloudDev}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(e.dir, storeFile))
	if strings.Contains(string(raw), "SECRETCODE") {
		t.Error("the access code outlived the printer")
	}
}

func TestAutoLocalPublicAddressMakesNoAttempt(t *testing.T) {
	e := cloudPrinterOnline(t, cloudSpec(t, modeCloud))
	e.setLocal(dialResult{conn: &fakeConn{}, fp: testFP})
	e.b.publish(netReport(ipInt(8, 8, 8, 8)))
	eventually(t, "report applied", func() bool { r, _ := e.sink.state(cid("camera")); return r.reason != "" })
	time.Sleep(80 * time.Millisecond)
	if e.local.dials() != 0 || e.h.get(cloudDev).snapshot().hasLocal() {
		t.Error("a public address was used")
	}
}

func TestAutoLocalEmptyCodeMakesNoAttemptAndNoRefetchFlood(t *testing.T) {
	e := newBrokerEnv(t, cloudSpec(t, modeCloud), "")
	e.f.devices = strings.ReplaceAll(e.f.devices, `"dev_access_code":"SECRETCODE",`, `"dev_access_code":"",`)
	e.login(t)
	e.online(t, true)
	e.setLocal(dialResult{conn: &fakeConn{}, fp: testFP})
	e.b.publish(netReport(ipInt(192, 168, 1, 40)))
	eventually(t, "log line", func() bool { return e.warnLines("no access code") == 1 })
	binds := e.f.count("GET /v1/iot-service/api/user/bind")
	for i := 0; i < 3; i++ {
		e.b.publish(netReport(ipInt(192, 168, 1, 40)))
	}
	time.Sleep(80 * time.Millisecond)
	if e.local.dials() != 0 {
		t.Error("an attempt without a code")
	}
	if n := e.f.count("GET /v1/iot-service/api/user/bind"); n != binds {
		t.Errorf("the cloud was asked again (%d -> %d requests)", binds, n)
	}
}

func TestAutoLocalFailureStoresNothingAndWaits(t *testing.T) {
	e := cloudPrinterOnline(t, cloudSpec(t, modeCloud))
	e.setLocal(dialResult{err: errAuth})
	e.b.publish(netReport(ipInt(192, 168, 1, 40)))
	eventually(t, "first attempt", func() bool { return e.local.dials() == 1 && e.warnLines("local setup") == 1 })
	if e.h.get(cloudDev).snapshot().hasLocal() {
		t.Fatal("stored after a failed probe")
	}
	if st, _ := e.storedPrinter(t, cloudDev); st.AccessCode != "" || st.Host != "" {
		t.Errorf("printers.json = %+v", st)
	}
	for i := 0; i < 3; i++ {
		e.b.publish(netReport(ipInt(192, 168, 1, 40)))
		time.Sleep(20 * time.Millisecond)
	}
	if e.local.dials() != 1 {
		t.Errorf("a second attempt before the wait ended (%d dials)", e.local.dials())
	}
	// After the wait: one more attempt; the same error class logs no second line.
	e.clock.add(11 * time.Minute)
	e.b.publish(netReport(ipInt(192, 168, 1, 40)))
	eventually(t, "second attempt", func() bool { return e.local.dials() == 2 })
	time.Sleep(30 * time.Millisecond)
	if n := e.warnLines("local setup"); n != 1 {
		t.Errorf("%d log lines for one error class", n)
	}
	e.noSecrets(t)
	// The next attempt works.
	e.setLocal(dialResult{conn: &fakeConn{}, fp: testFP})
	e.clock.add(11 * time.Minute)
	e.b.publish(netReport(ipInt(192, 168, 1, 40)))
	e.waitLocal(t)
}

func localCloudSpec(t *testing.T, mode string) spec {
	t.Helper()
	sp := cloudSpec(t, modeAuto)
	sp.Mode = mode
	return sp
}

func TestAutoLocalAddressChangeNeedsTheSamePinnedCertificate(t *testing.T) {
	e := cloudPrinterOnline(t, localCloudSpec(t, modeCloud))
	// Unchanged address: no probe.
	e.b.publish(netReport(ipInt(192, 168, 1, 40)))
	time.Sleep(60 * time.Millisecond)
	if e.local.dials() != 0 {
		t.Fatal("probe although the address is the stored one")
	}
	// Another printer (other certificate) answers at the new address: refused.
	e.setLocal(dialResult{conn: &fakeConn{}, fp: otherFP})
	e.b.publish(netReport(ipInt(192, 168, 1, 77)))
	eventually(t, "probe refused", func() bool { return e.local.dials() == 1 && e.warnLines("local setup") == 1 })
	if h := e.h.get(cloudDev).snapshot().Host; h != "192.168.1.40" {
		t.Errorf("host changed to %q with a foreign certificate", h)
	}
	e.local.mu.Lock()
	pinned := e.local.specs[0].Fingerprint
	e.local.mu.Unlock()
	if pinned != testFP {
		t.Error("the probe did not use the stored fingerprint")
	}
	// Matching certificate after the wait: the address is taken over and saved.
	e.setLocal(dialResult{conn: &fakeConn{}, fp: testFP})
	e.clock.add(11 * time.Minute)
	e.b.publish(netReport(ipInt(192, 168, 1, 77)))
	eventually(t, "new host stored", func() bool { st, _ := e.storedPrinter(t, cloudDev); return st.Host == "192.168.1.77" })
	if st, _ := e.storedPrinter(t, cloudDev); st.Host != "192.168.1.77" || st.Fingerprint != testFP || st.Mode != modeCloud {
		t.Errorf("printers.json = %+v", st)
	}
	// A public address is never taken.
	e.clock.add(11 * time.Minute)
	n := e.local.dials()
	e.b.publish(netReport(ipInt(8, 8, 4, 4)))
	time.Sleep(60 * time.Millisecond)
	if e.local.dials() != n {
		t.Error("probe for a public address")
	}
}

func TestAutoLocalLeavesLocalAndAutoPrintersAlone(t *testing.T) {
	for _, mode := range []string{"", modeAuto} {
		sp := localCloudSpec(t, mode)
		e := newCloudEnv(t, []spec{sp}, nil)
		e.setLocal(dialResult{conn: &fakeConn{}, fp: testFP})
		eventually(t, "connected", func() bool { return e.h.get(cloudDev).isConnected() })
		n := e.local.dials()
		e.local.callbacks().message([]byte(netReport(ipInt(192, 168, 1, 99))))
		time.Sleep(60 * time.Millisecond)
		if e.local.dials() != n || e.h.get(cloudDev).snapshot().Host != "192.168.1.40" {
			t.Errorf("mode %q: address handling touched the printer", mode)
		}
	}
}

// blockLink is a local link whose dial hangs until its context ends.
type blockLink struct{ entered, left atomic.Int32 }

func (l *blockLink) dial(ctx context.Context, _ spec, _ callbacks) (conn, string, error) {
	l.entered.Add(1)
	<-ctx.Done()
	l.left.Add(1)
	return nil, "", ctx.Err()
}

func TestAutoLocalAttemptEndsWithThePrinter(t *testing.T) {
	bl := &blockLink{}
	e := newBrokerEnv(t, cloudSpec(t, modeCloud), "")
	e.h.link = bl
	e.login(t)
	e.online(t, true)
	e.b.publish(netReport(ipInt(192, 168, 1, 40)))
	eventually(t, "probe running", func() bool { return bl.entered.Load() == 1 })
	// Only one attempt at a time, however many reports arrive.
	for i := 0; i < 5; i++ {
		e.b.publish(netReport(ipInt(192, 168, 1, 40)))
	}
	time.Sleep(60 * time.Millisecond)
	if bl.entered.Load() != 1 {
		t.Errorf("%d concurrent attempts", bl.entered.Load())
	}
	p := e.h.get(cloudDev)
	if _, err := act(t, e.h, "remove", map[string]any{"serial": cloudDev}); err != nil {
		t.Fatal(err)
	}
	if bl.left.Load() != 1 {
		t.Error("the attempt outlived the printer")
	}
	p.mu.Lock()
	running := p.auto.done != nil
	p.mu.Unlock()
	if running {
		t.Error("attempt still registered after stop")
	}
	if e.warnLines("local setup") != 0 {
		t.Error("a cancelled attempt was logged as a failure")
	}
}
