package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"testing"
	"time"
)

// testCA signs leaf certificates for the serial binding tests.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newTestCA(t *testing.T) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true, IsCA: true}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return &testCA{cert, key}
}

func (ca *testCA) leaf(t *testing.T, cn string, dns ...string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: cn}, DNSNames: dns,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func TestCAConfigBindsCertificateToSerial(t *testing.T) {
	const serial = "00M00A000000000"
	ca := newTestCA(t)
	roots := x509.NewCertPool()
	roots.AddCert(ca.cert)
	cases := []struct {
		name   string
		serial string
		der    []byte
		want   error
	}{
		{"matching CN", serial, ca.leaf(t, serial), nil},
		{"CN in other case", serial, ca.leaf(t, "00m00a000000000"), nil},
		{"matching SAN", serial, ca.leaf(t, "printer", "other", serial), nil},
		{"foreign serial", serial, ca.leaf(t, "00M00A999999999", "00M00A888888888"), errWrongPrinter},
		{"empty serial", "", ca.leaf(t, serial, serial), errWrongPrinter},
		{"empty serial and empty CN", "", ca.leaf(t, ""), errWrongPrinter},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var seen string
			cfg := caConfig(roots, c.serial, func(fp string) { seen = fp })
			if cfg.ServerName != c.serial {
				t.Errorf("ServerName %q", cfg.ServerName)
			}
			err := cfg.VerifyPeerCertificate([][]byte{c.der}, nil)
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if (c.want == nil) != (seen != "") {
				t.Errorf("fingerprint reported: %q", seen)
			}
			if c.want != nil {
				if errClass(err) != "untrusted" {
					t.Errorf("class %q", errClass(err))
				}
				if describe(err) == "" || len(describe(err)) > 120 {
					t.Errorf("describe %q", describe(err))
				}
			}
		})
	}
	// A certificate of another CA stays untrusted, whatever it names.
	other := newTestCA(t)
	cfg := caConfig(roots, serial, func(string) {})
	if err := cfg.VerifyPeerCertificate([][]byte{other.leaf(t, serial)}, nil); !errors.Is(err, errUntrusted) {
		t.Errorf("foreign CA: %v", err)
	}
}

// Over a real handshake: a trusted certificate of another printer is refused
// before the access code is sent.
func TestLinkRefusesCertificateOfAnotherPrinter(t *testing.T) {
	b := newBroker(t, "bblp", testCode, "00M00A999999999")
	sp := brokerSpec(b, "", testCode)
	sp.verifyCA = true
	_, _, err := pahoLinker{port: b.port(), roots: b.pool()}.dial(t.Context(), sp, callbacks{})
	if !errors.Is(err, errWrongPrinter) || errClass(err) != "untrusted" {
		t.Fatalf("err = %v", err)
	}
	if u, _ := b.credentials(); u != "" {
		t.Error("the access code must not be sent")
	}
}
