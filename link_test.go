package main

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"strings"
	"testing"
	"time"
)

func brokerSpec(b *miniBroker, pin, code string) spec {
	s := testSpec()
	s.Host, s.Fingerprint, s.AccessCode = "127.0.0.1", pin, code
	return s
}

func TestLinkConnectsPinsAndReceives(t *testing.T) {
	b := newBroker(t, "bblp", testCode, testSerial)
	b.onPub = func(b *miniBroker, topic string, payload []byte) {
		if topic == "device/"+testSerial+"/request" && strings.Contains(string(payload), "pushall") {
			b.publish(fullReport)
		}
	}
	msgs := make(chan []byte, 4)
	l := pahoLinker{port: b.port()}
	// First contact without a pin learns the fingerprint.
	c, fp, err := l.dial(context.Background(), brokerSpec(b, "", testCode), callbacks{message: func(p []byte) { msgs <- p }})
	if err != nil {
		t.Fatal(err)
	}
	if fp != b.fingerprint() {
		t.Errorf("fingerprint %s, want %s", fp, b.fingerprint())
	}
	if !fpRe.MatchString(fp) {
		t.Errorf("fingerprint format %q", fp)
	}
	if u, p := b.credentials(); u != "bblp" || p != testCode {
		t.Errorf("credentials %q/%q", u, p)
	}
	if err := c.publish(pushAll); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-msgs:
		st := newPrintState()
		if !st.apply(m) {
			t.Error("report not accepted")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no report received")
	}
	c.close()
	// With the right pin it connects again.
	c2, _, err := l.dial(context.Background(), brokerSpec(b, fp, testCode), callbacks{})
	if err != nil {
		t.Fatalf("pinned connect: %v", err)
	}
	c2.close()
}

func TestLinkPinMismatch(t *testing.T) {
	b := newBroker(t, "bblp", testCode, testSerial)
	_, fp, err := pahoLinker{port: b.port()}.dial(context.Background(), brokerSpec(b, testFP, testCode), callbacks{})
	if !errors.Is(err, errPin) {
		t.Fatalf("err = %v, want pin mismatch", err)
	}
	if fp != b.fingerprint() {
		t.Error("the presented fingerprint should be reported for the error text")
	}
	if u, _ := b.credentials(); u != "" {
		t.Error("the access code must not be sent to a printer whose certificate does not match")
	}
}

func TestLinkWrongAccessCode(t *testing.T) {
	b := newBroker(t, "bblp", testCode, testSerial)
	_, _, err := pahoLinker{port: b.port()}.dial(context.Background(), brokerSpec(b, "", "wrongcode"), callbacks{})
	if !errors.Is(err, errAuth) {
		t.Fatalf("err = %v, want auth error", err)
	}
	if strings.Contains(err.Error(), "wrongcode") || strings.Contains(describe(err), "wrongcode") {
		t.Error("error text contains the access code")
	}
}

func TestLinkWrongSerial(t *testing.T) {
	b := newBroker(t, "bblp", testCode, "01P00AOTHER00000")
	_, _, err := pahoLinker{port: b.port()}.dial(context.Background(), brokerSpec(b, "", testCode), callbacks{})
	if !errors.Is(err, errSubscribe) {
		t.Fatalf("err = %v, want subscribe refused", err)
	}
}

func TestLinkUnreachable(t *testing.T) {
	b := newBroker(t, "bblp", testCode, testSerial)
	port := b.port()
	b.close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err := pahoLinker{port: port}.dial(ctx, brokerSpec(b, "", testCode), callbacks{})
	if err == nil || errClass(err) != "net" {
		t.Fatalf("err = %v, class %s", err, errClass(err))
	}
}

func TestLinkReportsConnectionLoss(t *testing.T) {
	b := newBroker(t, "bblp", testCode, testSerial)
	lost := make(chan error, 1)
	c, _, err := pahoLinker{port: b.port()}.dial(context.Background(), brokerSpec(b, "", testCode),
		callbacks{lost: func(err error) { lost <- err }})
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	b.dropAll()
	select {
	case <-lost:
	case <-time.After(3 * time.Second):
		t.Fatal("connection loss not reported")
	}
	if err := c.publish(pushAll); err == nil {
		t.Error("publish on a lost connection should fail")
	}
}

func TestLinkCancelledContext(t *testing.T) {
	b := newBroker(t, "bblp", testCode, testSerial)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := pahoLinker{port: b.port()}.dial(ctx, brokerSpec(b, "", testCode), callbacks{})
	if err == nil {
		t.Fatal("dial with a cancelled context succeeded")
	}
}

func TestFingerprintFormat(t *testing.T) {
	fp := fingerprint([]byte("x"))
	if !fpRe.MatchString(fp) {
		t.Errorf("%q", fp)
	}
}

// Automatic local setup: without a pin the certificate must be signed by a
// trusted CA, and the access code is not sent to a printer that fails this.
func TestLinkVerifiesCAWithoutPin(t *testing.T) {
	b := newBroker(t, "bblp", testCode, testSerial)
	sp := brokerSpec(b, "", testCode)
	sp.verifyCA = true

	// Against Bambu Lab's CAs the self-signed test broker is not trusted.
	_, _, err := pahoLinker{port: b.port()}.dial(context.Background(), sp, callbacks{})
	if !errors.Is(err, errUntrusted) {
		t.Fatalf("err = %v, want untrusted", err)
	}
	if errClass(err) != "untrusted" {
		t.Errorf("class %q", errClass(err))
	}
	if u, _ := b.credentials(); u != "" {
		t.Error("the access code must not be sent to a printer whose certificate is not trusted")
	}

	// With the broker's certificate as the trusted root it connects and
	// reports the fingerprint to pin.
	roots := x509.NewCertPool()
	cert, err := x509.ParseCertificate(b.certDER)
	if err != nil {
		t.Fatal(err)
	}
	roots.AddCert(cert)
	c, fp, err := pahoLinker{port: b.port(), roots: roots}.dial(context.Background(), sp, callbacks{})
	if err != nil {
		t.Fatalf("trusted connect: %v", err)
	}
	c.close()
	if fp != b.fingerprint() {
		t.Errorf("fingerprint %q", fp)
	}

	// A pinned printer is checked by its pin as before, verifyCA or not.
	sp.Fingerprint = b.fingerprint()
	c2, _, err := pahoLinker{port: b.port()}.dial(context.Background(), sp, callbacks{})
	if err != nil {
		t.Fatalf("pinned connect: %v", err)
	}
	c2.close()
}

// The embedded bundle holds Bambu Lab's roots and device CAs.
func TestBambuRootsAreEmbedded(t *testing.T) {
	files, err := bambuCertFiles.ReadDir("certs")
	if err != nil || len(files) < 5 {
		t.Fatalf("cert files: %v %v", len(files), err)
	}
	n := 0
	for _, f := range files {
		b, _ := bambuCertFiles.ReadFile("certs/" + f.Name())
		for {
			var blk *pem.Block
			blk, b = pem.Decode(b)
			if blk == nil {
				break
			}
			c, err := x509.ParseCertificate(blk.Bytes)
			if err != nil || !c.IsCA || !strings.Contains(c.Subject.CommonName, "BBL") {
				t.Errorf("%s: %v %v", f.Name(), c, err)
			}
			n++
		}
	}
	if n < 9 {
		t.Errorf("%d certificates", n)
	}
}
