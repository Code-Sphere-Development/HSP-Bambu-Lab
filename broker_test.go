package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"io"
	"math/big"
	"net"
	"sync"
	"testing"
	"time"
)

// miniBroker is a tiny MQTT 3.1.1 broker over TLS: enough for one printer
// (CONNECT with user/password, SUBSCRIBE, QoS 0 PUBLISH, PING).
type miniBroker struct {
	t        *testing.T
	ln       net.Listener
	certDER  []byte
	user     string
	password string
	allowSN  string // topics device/<allowSN>/... only

	mu       sync.Mutex
	conns    []net.Conn
	subs     map[net.Conn]bool
	seenUser string
	seenPass string
	got      [][2]string // topic, payload of publishes from clients
	onPub    func(b *miniBroker, topic string, payload []byte)
}

func newBroker(t *testing.T, user, password, allowSN string) *miniBroker {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: allowSN},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		BasicConstraintsValid: true, IsCA: true}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}})
	if err != nil {
		t.Fatal(err)
	}
	b := &miniBroker{t: t, ln: ln, certDER: der, user: user, password: password, allowSN: allowSN, subs: map[net.Conn]bool{}}
	go b.accept()
	t.Cleanup(b.close)
	return b
}

// pool trusts the broker's certificate (for the cloud connection, which
// verifies normally).
func (b *miniBroker) pool() *x509.CertPool {
	cert, err := x509.ParseCertificate(b.certDER)
	if err != nil {
		b.t.Fatal(err)
	}
	p := x509.NewCertPool()
	p.AddCert(cert)
	return p
}

func (b *miniBroker) connCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.conns)
}

func (b *miniBroker) port() string { _, p, _ := net.SplitHostPort(b.ln.Addr().String()); return p }

func (b *miniBroker) fingerprint() string { return fingerprint(b.certDER) }

func (b *miniBroker) close() {
	_ = b.ln.Close()
	b.dropAll()
}

func (b *miniBroker) dropAll() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.conns {
		_ = c.Close()
	}
}

func (b *miniBroker) accept() {
	for {
		c, err := b.ln.Accept()
		if err != nil {
			return
		}
		b.mu.Lock()
		b.conns = append(b.conns, c)
		b.mu.Unlock()
		go b.serve(c)
	}
}

func readVarLen(r io.Reader) (int, error) {
	n, mult := 0, 1
	var one [1]byte
	for i := 0; i < 4; i++ {
		if _, err := io.ReadFull(r, one[:]); err != nil {
			return 0, err
		}
		n += int(one[0]&0x7f) * mult
		if one[0]&0x80 == 0 {
			return n, nil
		}
		mult *= 128
	}
	return 0, io.ErrUnexpectedEOF
}

func varLen(n int) []byte {
	var out []byte
	for {
		d := byte(n % 128)
		n /= 128
		if n > 0 {
			d |= 0x80
		}
		out = append(out, d)
		if n == 0 {
			return out
		}
	}
}

func (b *miniBroker) serve(c net.Conn) {
	defer c.Close()
	for {
		var head [1]byte
		if _, err := io.ReadFull(c, head[:]); err != nil {
			return
		}
		n, err := readVarLen(c)
		if err != nil {
			return
		}
		body := make([]byte, n)
		if _, err := io.ReadFull(c, body); err != nil {
			return
		}
		switch head[0] >> 4 {
		case 1: // CONNECT
			i := 2 + int(binary.BigEndian.Uint16(body)) // protocol name
			i += 1                                      // level
			flags := body[i]
			i += 1 + 2 // flags, keepalive
			readStr := func() string {
				l := int(binary.BigEndian.Uint16(body[i:]))
				s := string(body[i+2 : i+2+l])
				i += 2 + l
				return s
			}
			_ = readStr() // client id
			var user, pass string
			if flags&0x80 != 0 {
				user = readStr()
			}
			if flags&0x40 != 0 {
				pass = readStr()
			}
			b.mu.Lock()
			b.seenUser, b.seenPass = user, pass
			b.mu.Unlock()
			rc := byte(0)
			if user != b.user || pass != b.password {
				rc = 4
			}
			_, _ = c.Write([]byte{0x20, 2, 0, rc})
			if rc != 0 {
				return
			}
		case 8: // SUBSCRIBE
			id := body[:2]
			i := 2
			var codes []byte
			for i < len(body) {
				l := int(binary.BigEndian.Uint16(body[i:]))
				topic := string(body[i+2 : i+2+l])
				i += 2 + l + 1
				if topic == "device/"+b.allowSN+"/report" {
					codes = append(codes, 0)
					b.mu.Lock()
					b.subs[c] = true
					b.mu.Unlock()
				} else {
					codes = append(codes, 0x80)
				}
			}
			_, _ = c.Write(append(append([]byte{0x90}, varLen(2+len(codes))...), append(append([]byte{}, id...), codes...)...))
		case 3: // PUBLISH QoS 0
			l := int(binary.BigEndian.Uint16(body))
			topic, payload := string(body[2:2+l]), body[2+l:]
			b.mu.Lock()
			b.got = append(b.got, [2]string{topic, string(payload)})
			cb := b.onPub
			b.mu.Unlock()
			if cb != nil {
				cb(b, topic, payload)
			}
		case 12:
			_, _ = c.Write([]byte{0xd0, 0})
		case 14:
			return
		}
	}
}

// publish sends a report to every subscribed client.
func (b *miniBroker) publish(payload string) {
	topic := "device/" + b.allowSN + "/report"
	body := append(binary.BigEndian.AppendUint16(nil, uint16(len(topic))), topic...)
	body = append(body, payload...)
	pkt := append(append([]byte{0x30}, varLen(len(body))...), body...)
	b.mu.Lock()
	defer b.mu.Unlock()
	for c := range b.subs {
		_, _ = c.Write(pkt)
	}
}

func (b *miniBroker) published() [][2]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([][2]string(nil), b.got...)
}

func (b *miniBroker) credentials() (string, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.seenUser, b.seenPass
}
