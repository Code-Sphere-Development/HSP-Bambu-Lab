package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// tlsEcho starts a TLS server on loopback with a self-signed certificate that
// echoes everything it receives. It returns the port and the certificate's
// fingerprint. No real printer is involved.
func tlsEcho(t *testing.T) (port int, fp string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-printer"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, fingerprint(der)
}

func target(addr, pin string) targetFunc {
	return func() (string, string, error) { return addr, pin, nil }
}

func roundTrip(t *testing.T, port int, msg string) (string, error) {
	t.Helper()
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Write([]byte(msg)); err != nil {
		return "", err
	}
	buf := make([]byte, len(msg))
	_, err = io.ReadFull(c, buf)
	return string(buf), err
}

func TestTunnelCopiesBothWays(t *testing.T) {
	sport, fp := tlsEcho(t)
	tn, err := startTunnel(context.Background(), target(fmt.Sprintf("127.0.0.1:%d", sport), fp))
	if err != nil {
		t.Fatal(err)
	}
	defer tn.close()
	if got, err := roundTrip(t, tn.port, "DESCRIBE rtsp://x RTSP/1.0\r\n"); err != nil || got != "DESCRIBE rtsp://x RTSP/1.0\r\n" {
		t.Fatalf("got %q, %v", got, err)
	}
	if !strings.HasPrefix(tn.ln.Addr().String(), "127.0.0.1:") {
		t.Errorf("tunnel listens on %s", tn.ln.Addr())
	}
}

func TestTunnelRejectsWrongFingerprint(t *testing.T) {
	sport, _ := tlsEcho(t)
	tn, err := startTunnel(context.Background(), target(fmt.Sprintf("127.0.0.1:%d", sport), testFP))
	if err != nil {
		t.Fatal(err)
	}
	defer tn.close()
	if got, err := roundTrip(t, tn.port, "hello"); err == nil {
		t.Fatalf("data passed with a wrong pin: %q", got)
	}
}

func TestTunnelWithoutPinRefuses(t *testing.T) {
	sport, _ := tlsEcho(t)
	tn, err := startTunnel(context.Background(), target(fmt.Sprintf("127.0.0.1:%d", sport), ""))
	if err != nil {
		t.Fatal(err)
	}
	defer tn.close()
	if _, err := roundTrip(t, tn.port, "hello"); err == nil {
		t.Fatal("tunnel connected without a pin")
	}
}

func TestTunnelEndsWithContext(t *testing.T) {
	sport, fp := tlsEcho(t)
	ctx, cancel := context.WithCancel(context.Background())
	tn, err := startTunnel(ctx, target(fmt.Sprintf("127.0.0.1:%d", sport), fp))
	if err != nil {
		t.Fatal(err)
	}
	// An open client connection must be closed as well.
	c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", tn.port))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 1)
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(c, b); err != nil {
		t.Fatal(err)
	}
	cancel()
	waited := make(chan struct{})
	go func() { tn.wg.Wait(); close(waited) }()
	select {
	case <-waited:
	case <-time.After(3 * time.Second):
		t.Fatal("tunnel goroutines still running after the context ended")
	}
	if _, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tn.port), 300*time.Millisecond); err == nil {
		t.Error("listener still open")
	}
	if !tn.done() {
		t.Error("tunnel not done")
	}
}

func TestTunnelLimitsClients(t *testing.T) {
	sport, fp := tlsEcho(t)
	tn, err := startTunnel(context.Background(), target(fmt.Sprintf("127.0.0.1:%d", sport), fp))
	if err != nil {
		t.Fatal(err)
	}
	defer tn.close()
	var open []net.Conn
	defer func() {
		for _, c := range open {
			c.Close()
		}
	}()
	for i := 0; i < maxTunnelClients; i++ {
		c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", tn.port))
		if err != nil {
			t.Fatal(err)
		}
		open = append(open, c)
		_, _ = c.Write([]byte("x"))
		b := make([]byte, 1)
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := io.ReadFull(c, b); err != nil {
			t.Fatalf("client %d: %v", i, err)
		}
	}
	extra, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", tn.port))
	if err != nil {
		t.Fatal(err)
	}
	defer extra.Close()
	_ = extra.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := extra.Read(make([]byte, 1)); err != io.EOF {
		t.Errorf("the fifth client got %v, want a closed connection", err)
	}
}

func TestRTSPTarget(t *testing.T) {
	tests := []struct {
		in, port, path string
		ok             bool
	}{
		{"rtsps://192.168.1.64:322/streaming/live/1", "322", "/streaming/live/1", true},
		{"rtsps://192.168.1.64/streaming/live/1", "322", "/streaming/live/1", true},
		{"rtsps://h:8322/other/path", "8322", "/other/path", true},
		{"rtsps://h:322", "322", "/streaming/live/1", true},
		{"rtsps://h:322/a b?x=1", "322", "/streaming/live/1", true},
		{"rtsps://h:322/%0d%0a", "322", "/streaming/live/1", true},
		{"rtsps://h:99999/x", "", "", false},
		{"rtsp://h:322/x", "", "", false},
		{"disable", "", "", false},
	}
	for _, tc := range tests {
		port, path, ok := rtspTarget(tc.in)
		if ok != tc.ok || port != tc.port || path != tc.path {
			t.Errorf("%q: %q %q %v, want %q %q %v", tc.in, port, path, ok, tc.port, tc.path, tc.ok)
		}
	}
}

func ipcamReport(rtsp string, extra string) []byte {
	return []byte(`{"print":{"command":"push_status","ipcam":{"rtsp_url":"` + rtsp + `"` + extra + `}}}`)
}

func TestCameraCapabilityDependsOnReportAndSpec(t *testing.T) {
	has := func(sp spec, report string) (bool, value) {
		s := newPrintState()
		if report != "" {
			s.apply([]byte(report))
		}
		for _, d := range defs(sp, "de", s) {
			if d.cap.Key == "camera" {
				if d.cap.Type != pluginsdk.TypeCamera || d.cap.Name != "Kamera" {
					t.Errorf("camera capability %+v", d.cap)
				}
				return true, d.state(s)
			}
		}
		return false, value{}
	}
	// An X1 Carbon: its camera is known only from the report.
	x1, err := buildSpec("00M00A000000000", "X", "192.168.1.40", testCode, testFP, "BL-P001")
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := has(x1, ""); ok {
		t.Error("camera without a report")
	}
	if ok, _ := has(x1, `{"print":{"command":"push_status","ipcam":{"ipcam_record":"enable"}}}`); ok {
		t.Error("camera without rtsp_url")
	}
	// A P1S has no RTSP stream; its camera is the still image service and is
	// known from the model (jpegcam.go).
	sp := testSpec()
	if ok, v := has(sp, ""); !ok || v.avail != pluginsdk.Available {
		t.Errorf("P1S camera: %v %+v", ok, v)
	}
	if ok, _ := has(sp, `{"print":{"command":"push_status","ipcam":{"ipcam_record":"enable"}}}`); !ok {
		t.Error("P1S camera without rtsp_url")
	}
	ok, v := has(sp, string(ipcamReport("rtsps://192.168.1.64:322/streaming/live/1", "")))
	if !ok || v.avail != pluginsdk.Available {
		t.Errorf("rtsps: %v %+v", ok, v)
	}
	ok, v = has(sp, string(ipcamReport("disable", "")))
	if !ok || v.avail != pluginsdk.Unavailable || !strings.Contains(v.reason, "LAN Only Liveview") {
		t.Errorf("disable: %v %+v", ok, v)
	}
	ok, v = has(sp, string(ipcamReport("http://x/y", "")))
	if !ok || v.avail != pluginsdk.Unavailable || v.reason == "" {
		t.Errorf("odd url: %v %+v", ok, v)
	}
	cloudOnly := sp
	cloudOnly.Fingerprint, cloudOnly.AccessCode, cloudOnly.Host = "", "", ""
	// Without local access data the camera is there but says what is missing.
	if ok, v := has(cloudOnly, string(ipcamReport("rtsps://h:322/x", ""))); !ok || v.avail != pluginsdk.Unavailable || !strings.Contains(v.reason, "Zugangscode") {
		t.Errorf("camera for a printer without local credentials: %v %+v", ok, v)
	}
	en := newPrintState()
	en.apply(ipcamReport("disable", ""))
	for _, d := range defs(sp, "en", en) {
		if d.cap.Key == "camera" {
			if d.cap.Name != "Camera" || !strings.Contains(d.state(en).reason, "LAN Only Liveview") {
				t.Errorf("english texts: %q %q", d.cap.Name, d.state(en).reason)
			}
		}
	}
}

func TestCameraStateIsReported(t *testing.T) {
	_, sink, l, _ := connect(t)
	l.callbacks().message(ipcamReport("disable", ""))
	eventually(t, "camera unavailable", func() bool {
		r, ok := sink.state(capID("camera"))
		return ok && r.avail == pluginsdk.Unavailable && strings.Contains(r.reason, "LAN Only Liveview")
	})
	l.callbacks().message(ipcamReport("rtsps://192.168.1.64:322/streaming/live/1", ""))
	eventually(t, "camera available", func() bool {
		r, ok := sink.state(capID("camera"))
		return ok && r.avail == pluginsdk.Available && r.reason == ""
	})
	d, _ := sink.device("bambu-" + strings.ToLower(testSerial))
	for _, c := range d.Capabilities {
		if c.Key == "camera" && c.Type != pluginsdk.TypeCamera {
			t.Errorf("type %s", c.Type)
		}
	}
}

// localPrinter points the printer of h at the test TLS server.
func localPrinter(t *testing.T, h *handler, host, pin string) {
	t.Helper()
	p := h.get(testSerial)
	p.mu.Lock()
	p.spec.Host, p.spec.Fingerprint = host, pin
	p.mu.Unlock()
}

func TestStreamReturnsLoopbackURL(t *testing.T) {
	sport, fp := tlsEcho(t)
	h, sink, l, _ := connect(t)
	localPrinter(t, h, "127.0.0.1", fp)
	p := h.get(testSerial)
	p.mu.Lock()
	p.spec.AccessCode = "p@ss:w/rd#%?"
	p.mu.Unlock()
	// The host in rtsp_url is bogus and must be ignored.
	l.callbacks().message(ipcamReport(fmt.Sprintf("rtsps://203.0.113.9:%d/streaming/live/1", sport), ""))
	eventually(t, "camera available", func() bool {
		r, _ := sink.state(capID("camera"))
		return r.avail == pluginsdk.Available
	})
	src, err := h.Stream(context.Background(), capID("camera"))
	if err != nil {
		t.Fatal(err)
	}
	if src.Kind != pluginsdk.StreamRTSP || !strings.HasPrefix(src.URL, "rtsp://bblp:") || !strings.HasSuffix(src.URL, "/streaming/live/1") {
		t.Fatalf("source %+v", src)
	}
	u, err := url.Parse(src.URL)
	if err != nil {
		t.Fatal(err)
	}
	if pw, _ := u.User.Password(); u.User.Username() != "bblp" || pw != "p@ss:w/rd#%?" || u.Hostname() != "127.0.0.1" {
		t.Errorf("url parts: %q %q %q", u.User.Username(), pw, u.Hostname())
	}
	if strings.Contains(src.URL, "203.0.113.9") || strings.Contains(src.URL, "p@ss") {
		t.Errorf("url not encoded or leaks the report host: %s", src.URL)
	}
	// The tunnel works and is reused.
	port, _ := strconv.Atoi(u.Port())
	if got, err := roundTrip(t, port, "OPTIONS"); err != nil || got != "OPTIONS" {
		t.Fatalf("through the tunnel: %q %v", got, err)
	}
	src2, err := h.Stream(context.Background(), capID("camera"))
	if err != nil || src2.URL != src.URL {
		t.Errorf("second Stream: %v %v", src2.URL, err)
	}
	if strings.Contains(sink.allLogs(), "p@ss") {
		t.Error("access code in the log")
	}
	// Removing the printer ends the tunnel.
	p.closeTunnel()
	if _, err := net.DialTimeout("tcp", u.Host, 300*time.Millisecond); err == nil {
		t.Error("tunnel still open after closeTunnel")
	}
}

func TestStreamErrors(t *testing.T) {
	h, sink, l, _ := connect(t)
	ctx := context.Background()
	code := func(id string) string {
		_, err := h.Stream(ctx, id)
		return codeOf(err)
	}
	if c := code("NOSUCH/camera"); c != "unknown_capability" {
		t.Errorf("unknown printer: %s", c)
	}
	if c := code(capID("light")); c != "unknown_capability" {
		t.Errorf("other capability: %s", c)
	}
	// The test printer is a P1S: without rtsp_url its camera is the still
	// image service (jpegcam.go), which Stream offers as MJPEG.
	if src, err := h.Stream(ctx, capID("camera")); err != nil || src.Kind != pluginsdk.StreamMJPEG {
		t.Errorf("no ipcam: %+v %v", src, err)
	}
	l.callbacks().message(ipcamReport("disable", ""))
	eventually(t, "state", func() bool { _, ok := sink.state(capID("camera")); return ok })
	if c := code(capID("camera")); c != "unsupported" {
		t.Errorf("disable: %s", c)
	}
}

func TestSnapshotOfCameraIsUnavailable(t *testing.T) {
	h, _, _, _ := connect(t)
	// The test printer is a P1S whose camera never answers here.
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, _, err := h.Snapshot(ctx, capID("camera"))
	if codeOf(err) != "snapshot_unavailable" {
		t.Errorf("err %v", err)
	}
}

func TestLiveviewSelect(t *testing.T) {
	h, sink, l, c := connect(t)
	l.callbacks().message(ipcamReport("rtsps://h:322/streaming/live/1", `,"current_liveview":4,"support_liveview_cams":[4,5,7]`))
	eventually(t, "select state", func() bool {
		r, ok := sink.state(capID("liveview_camera"))
		return ok && r.rep["option"] == "4"
	})
	d, _ := sink.device("bambu-" + strings.ToLower(testSerial))
	var found bool
	for _, cp := range d.Capabilities {
		if cp.Key != "liveview_camera" {
			continue
		}
		found = true
		lbl, _ := cp.Attributes["value_labels"].(map[string]string)
		if cp.Type != pluginsdk.TypeSelect || !cp.ConfirmsState || cp.Name != "Live-Ansicht: Kamera" ||
			lbl["4"] != "Hauptkamera" || lbl["5"] != "BirdsEye-Kamera" || lbl["7"] != "Kamera 7" {
			t.Errorf("capability %+v", cp)
		}
		if opts, _ := cp.Attributes["options"].([]string); strings.Join(opts, ",") != "4,5,7" {
			t.Errorf("options %v", cp.Attributes["options"])
		}
	}
	if !found {
		t.Fatal("no liveview_camera capability")
	}
	before := len(c.all())
	if err := h.Command(context.Background(), capID("liveview_camera"), "select_option", map[string]any{"option": "5"}); err != nil {
		t.Fatal(err)
	}
	sent := c.all()[before]
	var m map[string]map[string]any
	if err := json.Unmarshal([]byte(sent), &m); err != nil {
		t.Fatal(err)
	}
	cam := m["camera"]
	if len(m) != 1 || len(cam) != 5 || cam["command"] != "change_liveview_cam_idx" || cam["camera_id"] != 5.0 ||
		cam["peer_name"] != "studio" || cam["version"] != 1.0 || cam["sequence_id"] == "" {
		t.Errorf("command %s", sent)
	}
	for _, bad := range []map[string]any{{"option": "6"}, {"option": "05"}, {"option": "x"}, {"option": 5}, nil} {
		if err := h.Command(context.Background(), capID("liveview_camera"), "select_option", bad); codeOf(err) != "invalid_args" {
			t.Errorf("%v: %v", bad, err)
		}
	}
	if err := h.Command(context.Background(), capID("liveview_camera"), "press", map[string]any{"option": "5"}); codeOf(err) != "invalid_args" {
		t.Errorf("press: %v", err)
	}
}

func TestLiveviewSelectOnlyWithSeveralCameras(t *testing.T) {
	_, sink, l, _ := connect(t)
	l.callbacks().message(ipcamReport("rtsps://h:322/streaming/live/1", `,"current_liveview":4,"support_liveview_cams":[4]`))
	eventually(t, "camera", func() bool { _, ok := sink.state(capID("camera")); return ok })
	if _, ok := sink.state(capID("liveview_camera")); ok {
		t.Error("select with one camera")
	}
	d, _ := sink.device("bambu-" + strings.ToLower(testSerial))
	for _, cp := range d.Capabilities {
		if cp.Key == "liveview_camera" {
			t.Error("capability with one camera")
		}
	}
}

func TestIpcamPartialUpdateKeepsOldFields(t *testing.T) {
	s := newPrintState()
	s.apply(ipcamReport("rtsps://h:322/streaming/live/1", `,"current_liveview":4,"support_liveview_cams":[4,5]`))
	s.apply([]byte(`{"print":{"command":"push_status","ipcam":{"current_liveview":5}}}`))
	if u, ok := s.rtspURL(); !ok || u != "rtsps://h:322/streaming/live/1" {
		t.Errorf("rtsp_url lost: %q %v", u, ok)
	}
	if cur, _ := s.currentLiveview(); cur != 5 {
		t.Errorf("current_liveview %d", cur)
	}
	if cams := s.liveviewCams(); len(cams) != 2 {
		t.Errorf("cams %v", cams)
	}
	s.apply([]byte(`{"print":{"command":"push_status","ipcam":"junk"}}`))
	if _, ok := s.rtspURL(); !ok {
		t.Error("a non-object ipcam dropped the state")
	}
}

// A client that connects and then stays silent is cut off after the idle
// time, so it cannot hold a slot forever.
func TestTunnelClosesIdleConnection(t *testing.T) {
	old := tunnelIdle
	tunnelIdle = 150 * time.Millisecond
	defer func() { tunnelIdle = old }()
	sport, fp := tlsEcho(t)
	tn, err := startTunnel(context.Background(), target(fmt.Sprintf("127.0.0.1:%d", sport), fp))
	if err != nil {
		t.Fatal(err)
	}
	defer tn.close()
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tn.port), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// Activity keeps it open past the idle time.
	for i := 0; i < 3; i++ {
		time.Sleep(80 * time.Millisecond)
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Write([]byte("x")); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
	}
	// Silence ends it.
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("idle connection: got %v, want EOF", err)
	}
}
