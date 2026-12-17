package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

// tunnel is a loopback TCP listener that hands every connection to the
// printer over TLS (certificate pinned, see pinConfig) and copies the bytes
// in both directions. It lets the core's go2rtc speak plain RTSP to the
// plugin while the printer is reached over RTSPS.
type tunnel struct {
	ln     net.Listener
	port   int
	cancel context.CancelFunc
	ctx    context.Context
	slots  chan struct{} // one entry per open connection
	idle   time.Duration // a connection silent for this long is closed
	wg     sync.WaitGroup
}

// tunnelIdle: live video sends data all the time, so a connection that is
// silent this long is dead or was never used.
var tunnelIdle = 90 * time.Second

// activeConn calls touch after every read that returned data.
type activeConn struct {
	net.Conn
	touch func()
}

func (a activeConn) Read(b []byte) (int, error) {
	n, err := a.Conn.Read(b)
	if n > 0 {
		a.touch()
	}
	return n, err
}

// targetFunc returns the printer's address (host:port) and the fingerprint
// its certificate must have.
type targetFunc func() (addr, pin string, err error)

// startTunnel listens on 127.0.0.1 (never another interface) on a random
// port. It ends with ctx or close.
func startTunnel(parent context.Context, target targetFunc) (*tunnel, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	t := &tunnel{ln: ln, port: ln.Addr().(*net.TCPAddr).Port, cancel: cancel, ctx: ctx, slots: make(chan struct{}, maxTunnelClients), idle: tunnelIdle}
	t.wg.Add(2)
	go func() {
		defer t.wg.Done()
		<-ctx.Done()
		_ = ln.Close()
	}()
	go func() {
		defer t.wg.Done()
		t.accept(target)
	}()
	return t, nil
}

func (t *tunnel) done() bool { return t.ctx.Err() != nil }

// close stops the tunnel and waits until all its goroutines have ended.
func (t *tunnel) close() {
	t.cancel()
	t.wg.Wait()
}

func (t *tunnel) accept(target targetFunc) {
	for {
		c, err := t.ln.Accept()
		if err != nil {
			if t.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			select { // a transient error: do not spin
			case <-t.ctx.Done():
				return
			case <-time.After(50 * time.Millisecond):
			}
			continue
		}
		select {
		case t.slots <- struct{}{}:
		default:
			_ = c.Close() // too many clients
			continue
		}
		t.wg.Add(1)
		go func() {
			defer t.wg.Done()
			defer func() { <-t.slots }()
			t.serve(c, target)
		}()
	}
}

func (t *tunnel) serve(c net.Conn, target targetFunc) {
	defer c.Close()
	addr, pin, err := target()
	if err != nil || pin == "" { // never connect without a pin
		return
	}
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: dialTimeout}, Config: pinConfig(pin, func(string) {})}
	dctx, cancel := context.WithTimeout(t.ctx, dialTimeout)
	up, err := d.DialContext(dctx, "tcp", addr)
	cancel()
	if err != nil {
		return
	}
	defer up.Close()
	// Closing both ends when the tunnel ends unblocks the copies below.
	stop := context.AfterFunc(t.ctx, func() { _ = c.Close(); _ = up.Close() })
	defer stop()
	// A connection without data in either direction for t.idle is ended, so
	// a stalled client cannot hold one of the few slots forever.
	touch := func() {
		d := time.Now().Add(t.idle)
		_ = c.SetDeadline(d)
		_ = up.SetDeadline(d)
	}
	touch()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(up, activeConn{c, touch})
		_ = up.Close() // client gone: end the other direction too
	}()
	_, _ = io.Copy(c, activeConn{up, touch})
	_ = c.Close()
	wg.Wait()
}
