package main

import (
	"crypto/tls"
	"crypto/x509"
	"embed"
	"errors"
	"strings"
	"sync"
)

// The certificates Bambu Lab signs its printers' certificates with: the
// roots and the per-series device CAs, taken from ha-bambulab (pybambu/certs,
// MIT; bambu.cert there comes from Bambu Studio's resources/cert/printer.cer).
// A printer whose certificate chains to one of them is a genuine Bambu Lab
// printer; without that, a device that merely answers at the printer's
// address would be handed the access code.
//
//go:embed certs/*.cert
var bambuCertFiles embed.FS

var errUntrusted = errors.New("the printer's certificate is not signed by Bambu Lab")

// errWrongPrinter: the certificate is signed by Bambu Lab but names another
// printer (a different serial number). The text never holds a serial number.
var errWrongPrinter = errors.New("the certificate does not belong to this printer (serial number mismatch)")

var bambuRoots = sync.OnceValue(func() *x509.CertPool {
	pool := x509.NewCertPool()
	files, _ := bambuCertFiles.ReadDir("certs")
	for _, f := range files {
		if b, err := bambuCertFiles.ReadFile("certs/" + f.Name()); err == nil {
			pool.AppendCertsFromPEM(b)
		}
	}
	return pool
})

// caConfig is the TLS configuration for the first contact with a printer
// whose certificate is not pinned yet and whose access code the user did not
// type in for this address (automatic local setup): the certificate must
// chain to Bambu Lab's CAs and belong to this printer: its subject CN or a
// DNS SAN is the printer's serial number (ha-bambulab connects with the serial
// as server_hostname). The address is an IP, so the host name is not checked.
// seen gets the fingerprint to pin.
func caConfig(roots *x509.CertPool, serial string, seen func(fp string)) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		// Sent as SNI only; verification is done below.
		ServerName: serial,
		// Verification is replaced by the chain check below.
		InsecureSkipVerify: true, //nolint:gosec
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errNoCert
			}
			leaf, err := x509.ParseCertificate(raw[0])
			if err != nil {
				return err
			}
			inter := x509.NewCertPool()
			for _, r := range raw[1:] {
				if c, err := x509.ParseCertificate(r); err == nil {
					inter.AddCert(c)
				}
			}
			if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter,
				KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
				return errUntrusted
			}
			if !namesSerial(leaf, serial) {
				return errWrongPrinter
			}
			seen(fingerprint(raw[0]))
			return nil
		},
	}
}

// namesSerial says whether the certificate's subject CN or a DNS SAN is the
// serial number (case-insensitive). An empty serial matches nothing.
func namesSerial(c *x509.Certificate, serial string) bool {
	if serial == "" {
		return false
	}
	if strings.EqualFold(c.Subject.CommonName, serial) {
		return true
	}
	for _, n := range c.DNSNames {
		if strings.EqualFold(n, serial) {
			return true
		}
	}
	return false
}
