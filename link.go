package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"
)

const (
	mqttUser    = "bblp"
	mqttPort    = "8883"
	dialTimeout = 15 * time.Second
	opTimeout   = 10 * time.Second
)

// Errors of dial that the plugin tells apart.
var (
	errAuth      = errors.New("the printer rejected the access code")
	errPin       = errors.New("the printer's certificate does not match the pinned one")
	errSubscribe = errors.New("the printer refused the subscription (wrong serial number?)")
	errNoCert    = errors.New("the printer presented no certificate")

	// Cloud connection.
	errCloudLogin = errors.New("not logged in to the Bambu cloud")
	errCloudAuth  = errors.New("the Bambu cloud rejected the login")
)

// callbacks of a connection; they run on the MQTT client's goroutines.
type callbacks struct {
	message func(payload []byte)
	lost    func(err error)
}

// conn is an open MQTT connection to one printer.
type conn interface {
	// publish sends a request to the printer (topic device/<serial>/request).
	publish(payload []byte) error
	close()
}

// linker opens connections. dial returns the SHA-256 fingerprint of the
// certificate the printer presented (AA:BB:...), also on failures after the
// handshake. If s.Fingerprint is set the certificate must match it.
type linker interface {
	dial(ctx context.Context, s spec, cb callbacks) (conn, string, error)
}

// fingerprint formats the SHA-256 of a DER certificate as AA:BB:...
func fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	parts := make([]string, 0, 32)
	for i := 0; i < len(h); i += 2 {
		parts = append(parts, h[i:i+2])
	}
	return strings.Join(parts, ":")
}

// pinConfig builds the TLS configuration. The printer's certificate is
// signed by Bambu Lab's own CA, which no system trusts, and the host is
// reached by IP address: normal verification cannot work. Instead the
// certificate is pinned: learned when the printer is added, compared with
// the stored fingerprint on every later connection. seen receives the
// fingerprint of every presented certificate.
func pinConfig(pin string, seen func(fp string)) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		// Verification is replaced by the pin check below.
		InsecureSkipVerify: true, //nolint:gosec
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errNoCert
			}
			if _, err := x509.ParseCertificate(raw[0]); err != nil {
				return err
			}
			fp := fingerprint(raw[0])
			seen(fp)
			if pin != "" && subtle.ConstantTimeCompare([]byte(fp), []byte(pin)) != 1 {
				return errPin
			}
			return nil
		},
	}
}

// pahoLinker connects with paho.mqtt.golang (EPL-2.0 or BSD-3-Clause).
type pahoLinker struct {
	port  string         // "" selects 8883
	roots *x509.CertPool // nil selects Bambu Lab's CAs (tests set their own)
}

func (l pahoLinker) dial(ctx context.Context, s spec, cb callbacks) (conn, string, error) {
	port := l.port
	if port == "" {
		port = mqttPort
	}
	var (
		mu        sync.Mutex
		seenFP    string
		mismatch  bool
		untrusted bool
		wrong     bool
	)
	note := func(fp string) {
		mu.Lock()
		seenFP = fp
		if s.Fingerprint != "" && fp != s.Fingerprint {
			mismatch = true
		}
		mu.Unlock()
	}
	tlsCfg := pinConfig(s.Fingerprint, note)
	if s.verifyCA && s.Fingerprint == "" {
		roots := l.roots
		if roots == nil {
			roots = bambuRoots()
		}
		tlsCfg = caConfig(roots, s.Serial, note)
		// The MQTT client does not hand the verification error through.
		verify := tlsCfg.VerifyPeerCertificate
		tlsCfg.VerifyPeerCertificate = func(raw [][]byte, chains [][]*x509.Certificate) error {
			err := verify(raw, chains)
			if errors.Is(err, errUntrusted) || errors.Is(err, errWrongPrinter) {
				mu.Lock()
				untrusted = true
				wrong = wrong || errors.Is(err, errWrongPrinter)
				mu.Unlock()
			}
			return err
		}
	}
	seen := func() (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		return seenFP, mismatch
	}
	mapErr := func(err error) error {
		_, bad := seen()
		switch {
		case bad || errors.Is(err, errPin):
			return errPin
		case func() bool { mu.Lock(); defer mu.Unlock(); return wrong }() || errors.Is(err, errWrongPrinter):
			return errWrongPrinter
		case func() bool { mu.Lock(); defer mu.Unlock(); return untrusted }() || errors.Is(err, errUntrusted):
			return errUntrusted
		case errors.Is(err, packets.ErrorRefusedBadUsernameOrPassword) || errors.Is(err, packets.ErrorRefusedNotAuthorised):
			return errAuth
		}
		return err
	}
	opts := mqttOptions("ssl://"+net.JoinHostPort(s.Host, port), mqttUser, s.AccessCode, tlsCfg, cb)
	c, err := connectMQTT(ctx, opts, s.Serial, cb, mapErr)
	fp, _ := seen()
	return c, fp, err
}

// mqttOptions are the client options shared by the local and the cloud
// connection: MQTT 3.1.1, no automatic reconnect (the plugin reconnects with
// its own back-off), keep-alive and time limits.
func mqttOptions(broker, user, password string, tlsCfg *tls.Config, cb callbacks) *mqtt.ClientOptions {
	var cid [6]byte
	_, _ = rand.Read(cid[:])
	return mqtt.NewClientOptions().
		AddBroker(broker).
		SetUsername(user).SetPassword(password).
		SetClientID("homesphere-" + hex.EncodeToString(cid[:])).
		SetProtocolVersion(4).
		SetCleanSession(true).
		SetAutoReconnect(false).
		SetKeepAlive(30 * time.Second).
		SetPingTimeout(10 * time.Second).
		SetConnectTimeout(dialTimeout).
		SetWriteTimeout(opTimeout).
		SetTLSConfig(tlsCfg).
		SetConnectionLostHandler(func(_ mqtt.Client, err error) {
			if cb.lost != nil {
				cb.lost(err)
			}
		})
}

// connectMQTT connects and subscribes to the report topic of the printer. A
// refused subscription is errSubscribe. mapErr turns the client's error into
// the one the plugin reports.
func connectMQTT(ctx context.Context, opts *mqtt.ClientOptions, serial string, cb callbacks, mapErr func(error) error) (conn, error) {
	topicReport := "device/" + serial + "/report"
	c := mqtt.NewClient(opts)
	fail := func(err error) (conn, error) {
		c.Disconnect(0)
		return nil, mapErr(err)
	}
	if err := wait(ctx, c.Connect(), dialTimeout+time.Second); err != nil {
		return fail(err)
	}
	st := c.Subscribe(topicReport, 0, func(_ mqtt.Client, m mqtt.Message) {
		if cb.message != nil {
			cb.message(append([]byte(nil), m.Payload()...))
		}
	})
	if err := wait(ctx, st, opTimeout); err != nil {
		return fail(err)
	}
	if res := st.(*mqtt.SubscribeToken).Result(); res[topicReport] == 0x80 {
		return fail(errSubscribe)
	}
	return &pahoConn{c: c, topic: "device/" + serial + "/request"}, nil
}

// wait waits for a token, the timeout or the context.
func wait(ctx context.Context, t mqtt.Token, timeout time.Duration) error {
	done := make(chan struct{})
	go func() { t.Wait(); close(done) }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return t.Error()
	case <-timer.C:
		return errors.New("timeout")
	case <-ctx.Done():
		return ctx.Err()
	}
}

type pahoConn struct {
	c     mqtt.Client
	topic string
}

func (p *pahoConn) publish(payload []byte) error {
	if !p.c.IsConnectionOpen() {
		return errors.New("not connected")
	}
	t := p.c.Publish(p.topic, 0, false, payload)
	if !t.WaitTimeout(opTimeout) {
		return errors.New("publish timeout")
	}
	return t.Error()
}

func (p *pahoConn) close() { p.c.Disconnect(100) }

// errClass names the kind of a dial failure for logging and the reason text.
func errClass(err error) string {
	switch {
	case errors.Is(err, errAuth):
		return "auth"
	case errors.Is(err, errPin):
		return "pin"
	case errors.Is(err, errUntrusted), errors.Is(err, errWrongPrinter):
		return "untrusted"
	case errors.Is(err, errSubscribe):
		return "subscribe"
	case errors.Is(err, errCloudLogin):
		return "cloudlogin"
	case errors.Is(err, errCloudAuth):
		return "cloudauth"
	}
	return "net"
}

// describe is a short plain description of a dial error for the log: no
// credentials can be in it (paho does not echo the password).
func describe(err error) string {
	switch errClass(err) {
	case "auth", "pin", "untrusted", "subscribe", "cloudlogin", "cloudauth":
		return err.Error()
	}
	return fmt.Sprintf("connection failed: %v", err)
}
