package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func fakeJPEG(fill byte, n int) []byte {
	b := bytes.Repeat([]byte{fill}, n)
	copy(b, jpegStart)
	copy(b[n-2:], jpegEnd)
	return b
}

func frameBytes(img []byte) []byte {
	h := make([]byte, 16)
	h[0], h[1], h[2] = byte(len(img)), byte(len(img)>>8), byte(len(img)>>16)
	h[8] = 1
	return append(h, img...)
}

// fakePrinterCam is a TLS server like the printer's port 6000: it checks the
// 80 byte login and then sends the frames (the first one in pieces).
type fakePrinterCam struct {
	port     int
	fp       string
	logins   atomic.Int32
	rejected atomic.Int32
}

func newFakePrinterCam(t *testing.T, code string, frames ...[]byte) *fakePrinterCam {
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
	f := &fakePrinterCam{port: ln.Addr().(*net.TCPAddr).Port, fp: fingerprint(der)}
	want, _ := jpegAuth("bblp", code)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				got := make([]byte, 80)
				_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
				if _, err := io.ReadFull(c, got); err != nil {
					return // handshake or login never completed
				}
				if !bytes.Equal(got, want) {
					f.rejected.Add(1)
					return
				}
				f.logins.Add(1)
				for i, fr := range frames {
					b := frameBytes(fr)
					if i == 0 { // the header comes alone, then the image in two parts
						_, _ = c.Write(b[:16])
						time.Sleep(20 * time.Millisecond)
						_, _ = c.Write(b[16 : 16+len(fr)/2])
						time.Sleep(20 * time.Millisecond)
						_, _ = c.Write(b[16+len(fr)/2:])
					} else {
						_, _ = c.Write(b)
					}
					time.Sleep(50 * time.Millisecond)
				}
				time.Sleep(5 * time.Second) // stay open, like the printer
			}()
		}
	}()
	return f
}

func (f *fakePrinterCam) target(pin, code string) jpegTargetFunc {
	return func() (string, string, string, error) { return fmt.Sprintf("127.0.0.1:%d", f.port), pin, code, nil }
}

func getStream(t *testing.T, cam *jpegCam, path string) *http.Response {
	t.Helper()
	cl := &http.Client{Timeout: 5 * time.Second}
	resp, err := cl.Get(fmt.Sprintf("http://127.0.0.1:%d%s", cam.port, path))
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestJPEGAuthPacket(t *testing.T) {
	b, err := jpegAuth("bblp", "12345678")
	if err != nil || len(b) != 80 {
		t.Fatalf("%v %d", err, len(b))
	}
	if !bytes.Equal(b[:16], []byte{0x40, 0, 0, 0, 0, 0x30, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}) {
		t.Errorf("header % x", b[:16])
	}
	if string(b[16:20]) != "bblp" || b[20] != 0 || b[47] != 0 || string(b[48:56]) != "12345678" || b[56] != 0 || b[79] != 0 {
		t.Errorf("credentials % x", b[16:])
	}
	if _, err := jpegAuth("bblp", string(bytes.Repeat([]byte("a"), 33))); err == nil {
		t.Error("code longer than 32 bytes accepted")
	}
}

func TestJPEGCamServesMultipart(t *testing.T) {
	f1, f2 := fakeJPEG(1, 1000), fakeJPEG(2, 5000)
	srv := newFakePrinterCam(t, "12345678", f1, f2)
	cam, err := startJPEGCam(context.Background(), srv.target(srv.fp, "12345678"))
	if err != nil {
		t.Fatal(err)
	}
	defer cam.close()
	resp := getStream(t, cam, cam.path())
	defer resp.Body.Close()
	mt, params, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/x-mixed-replace" || params["boundary"] == "" {
		t.Fatalf("content type %q", resp.Header.Get("Content-Type"))
	}
	mr := multipart.NewReader(resp.Body, params["boundary"])
	for i, want := range [][]byte{f1, f2} {
		part, err := mr.NextPart()
		if err != nil {
			t.Fatalf("part %d: %v", i, err)
		}
		got, _ := io.ReadAll(part)
		if part.Header.Get("Content-Type") != "image/jpeg" || !bytes.Equal(got, want) {
			t.Errorf("part %d: %s, %d bytes", i, part.Header.Get("Content-Type"), len(got))
		}
	}
	if srv.logins.Load() != 1 || srv.rejected.Load() != 0 {
		t.Errorf("logins %d rejected %d", srv.logins.Load(), srv.rejected.Load())
	}
	// A snapshot is served from the connection that is already open.
	img, err := cam.snapshot(context.Background())
	if err != nil || !bytes.Equal(img, f2) {
		t.Errorf("snapshot: %d bytes, %v", len(img), err)
	}
	if !bytes.HasPrefix([]byte(cam.ln.Addr().String()), []byte("127.0.0.1:")) {
		t.Errorf("listens on %s", cam.ln.Addr())
	}
}

func TestJPEGCamPathAndLimits(t *testing.T) {
	srv := newFakePrinterCam(t, "12345678", fakeJPEG(1, 100))
	cam, err := startJPEGCam(context.Background(), srv.target(srv.fp, "12345678"))
	if err != nil {
		t.Fatal(err)
	}
	defer cam.close()
	for _, p := range []string{"/", "/stream.mjpeg", "/wrong/stream.mjpeg", cam.path() + "x", "/" + cam.token} {
		resp := getStream(t, cam, p)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", p, resp.StatusCode)
		}
	}
	if len(cam.token) != 32 {
		t.Errorf("token %q", cam.token)
	}
	// More viewers than slots: the extra one is refused.
	var open []*http.Response
	for i := 0; i < maxTunnelClients; i++ {
		r := getStream(t, cam, cam.path())
		open = append(open, r)
		defer r.Body.Close()
	}
	r := getStream(t, cam, cam.path())
	r.Body.Close()
	if r.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("extra viewer: %d", r.StatusCode)
	}
	// One printer connection serves all viewers.
	if n := srv.logins.Load(); n != 1 {
		t.Errorf("%d printer connections", n)
	}
	_ = open
}

func TestJPEGCamRefusesWrongPinAndNoPin(t *testing.T) {
	srv := newFakePrinterCam(t, "12345678", fakeJPEG(1, 100))
	for name, pin := range map[string]string{"wrong pin": testFP, "no pin": ""} {
		cam, err := startJPEGCam(context.Background(), srv.target(pin, "12345678"))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
		if img, err := cam.snapshot(ctx); err == nil {
			t.Errorf("%s: got a frame (%d bytes)", name, len(img))
		}
		cancel()
		cam.close()
	}
	if srv.logins.Load() != 0 || srv.rejected.Load() != 0 {
		t.Errorf("the printer saw a login: %d %d", srv.logins.Load(), srv.rejected.Load())
	}
}

func TestJPEGCamWrongAccessCodeGetsNoFrames(t *testing.T) {
	srv := newFakePrinterCam(t, "12345678", fakeJPEG(1, 100))
	cam, err := startJPEGCam(context.Background(), srv.target(srv.fp, "87654321"))
	if err != nil {
		t.Fatal(err)
	}
	defer cam.close()
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	if _, err := cam.snapshot(ctx); err == nil {
		t.Error("frame with a wrong access code")
	}
	if srv.rejected.Load() == 0 {
		t.Error("the printer did not see the login")
	}
}

func TestJPEGFrameValidation(t *testing.T) {
	good := fakeJPEG(7, 64)
	if img, err := readJPEGFrame(bytes.NewReader(frameBytes(good))); err != nil || !bytes.Equal(img, good) {
		t.Errorf("good frame: %v", err)
	}
	bad := fakeJPEG(7, 64)
	bad[0] = 0
	huge := frameBytes(good)
	huge[2] = 0xFF // about 16 MiB
	for name, in := range map[string][]byte{
		"no magic":  frameBytes(bad),
		"too large": huge,
		"truncated": frameBytes(good)[:40],
		"empty":     {},
	} {
		if _, err := readJPEGFrame(bytes.NewReader(in)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestJPEGCamEndsWithoutViewers(t *testing.T) {
	srv := newFakePrinterCam(t, "12345678", fakeJPEG(1, 100))
	cam, err := startJPEGCam(context.Background(), srv.target(srv.fp, "12345678"))
	if err != nil {
		t.Fatal(err)
	}
	defer cam.close()
	cam.linger = 100 * time.Millisecond
	if _, err := cam.snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "printer connection closed", func() bool {
		cam.mu.Lock()
		defer cam.mu.Unlock()
		return !cam.running
	})
}

func TestJPEGCameraDetection(t *testing.T) {
	for model, want := range map[string]bool{"C11": true, "C12": true, "N1": true, "N2S": true, "A2L": true, "BL-P001": false, "O1D": false, "N7": false, "P3C": false} {
		sp, err := buildSpec("00M00A000000000", "x", "192.0.2.10", "12345678", testFP, model)
		if err != nil {
			t.Fatal(err)
		}
		if got := jpegCamera(sp, newPrintState()); got != want {
			t.Errorf("%s: %v", model, got)
		}
	}
	// A printer that reports an RTSP address uses it.
	s := newPrintState()
	s.apply(ipcamReport("rtsps://192.0.2.10:322/streaming/live/1", ""))
	if jpegCamera(testSpec(), s) {
		t.Error("jpeg camera although rtsp_url is reported")
	}
}
