package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The P1P, P1S, A1, A1 mini (and A2L) have no RTSP stream. Their camera
// delivers JPEG still images over TLS on TCP port 6000 (ha-bambulab
// bambu_client.py, ChamberImageThread):
//
//   - After the handshake the client sends 80 bytes: the little-endian
//     numbers 0x40, 0x3000, 0 and 0, then the user name ("bblp") and the
//     access code, each padded with zero bytes to 32 bytes.
//   - The printer answers with frames: a 16 byte header whose first three
//     bytes are the little-endian size of the JPEG that follows (the rest of
//     the header is 0, 0, 1, 0 as 32-bit numbers), then the JPEG, which starts
//     with FF D8 FF E0 and ends with FF D9. A new frame comes every one to
//     two seconds.
//
// jpegCam turns this into multipart/x-mixed-replace (MJPEG) on a loopback
// HTTP port for the core's go2rtc. The certificate is pinned like for the
// RTSP tunnel. This is not tested against a real printer.

const (
	jpegPort       = "6000"
	maxJPEGSize    = 2 << 20 // a frame is a few ten KiB; larger ones are refused
	jpegFresh      = 10 * time.Second
	jpegStallLimit = 30 * time.Second // ha-bambulab CHAMBER_STALL_TIMEOUT
	jpegLinger     = 15 * time.Second // how long the printer connection stays without viewers
	jpegBoundary   = "bambuframe"
)

// jpegModels are the products whose camera is the still image service
// (ha-bambulab models.py, Features.CAMERA_IMAGE).
var jpegModels = map[string]bool{"P1P": true, "P1S": true, "A1": true, "A1 mini": true, "A2L": true}

// jpegCamera says whether the printer's camera is the still image service:
// a model from jpegModels that reports no RTSP address.
func jpegCamera(sp spec, s *printState) bool {
	if _, rtsp := s.rtspURL(); rtsp {
		return false
	}
	return jpegModels[modelName(sp.Model, sp.Serial)]
}

// jpegTargetFunc returns the camera service's address (host:port), the
// fingerprint the certificate must have and the access code.
type jpegTargetFunc func() (addr, pin, code string, err error)

// jpegAuth builds the 80 byte login packet.
func jpegAuth(user, code string) ([]byte, error) {
	if len(user) > 32 || len(code) > 32 || strings.ContainsRune(code, 0) {
		return nil, errors.New("access code does not fit")
	}
	b := make([]byte, 80)
	binary.LittleEndian.PutUint32(b[0:], 0x40)
	binary.LittleEndian.PutUint32(b[4:], 0x3000)
	copy(b[16:48], user)
	copy(b[48:80], code)
	return b, nil
}

var (
	jpegStart = []byte{0xFF, 0xD8, 0xFF, 0xE0}
	jpegEnd   = []byte{0xFF, 0xD9}
)

// readJPEGFrame reads one frame. A frame that is not a JPEG (or too large)
// ends the connection: the stream cannot be re-synchronised.
func readJPEGFrame(r io.Reader) ([]byte, error) {
	var hdr [16]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := int(hdr[0]) | int(hdr[1])<<8 | int(hdr[2])<<16
	if n < len(jpegStart)+len(jpegEnd) || n > maxJPEGSize {
		return nil, fmt.Errorf("camera frame of %d bytes", n)
	}
	img := make([]byte, n)
	if _, err := io.ReadFull(r, img); err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(img, jpegStart) || !bytes.HasSuffix(img, jpegEnd) {
		return nil, errors.New("camera frame is no JPEG")
	}
	return img, nil
}

// jpegCam is the loopback MJPEG service of one printer. One connection to the
// printer serves all viewers; it is opened with the first viewer and closed
// linger after the last one left.
type jpegCam struct {
	ln     net.Listener
	srv    *http.Server
	port   int
	token  string
	ctx    context.Context
	cancel context.CancelFunc
	target jpegTargetFunc
	slots  chan struct{} // one entry per open viewer
	stall  time.Duration // no frame for this long ends a viewer and the printer connection
	linger time.Duration
	wg     sync.WaitGroup

	mu      sync.Mutex
	subs    map[chan []byte]struct{}
	last    []byte
	lastAt  time.Time
	running bool // an upstream connection loop exists
	upStop  context.CancelFunc
	timer   *time.Timer
}

// startJPEGCam listens on 127.0.0.1 (never another interface) on a random
// port; the path holds a random token. It ends with ctx or close.
func startJPEGCam(parent context.Context, target jpegTargetFunc) (*jpegCam, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	var tok [16]byte
	if _, err := rand.Read(tok[:]); err != nil {
		_ = ln.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	c := &jpegCam{ln: ln, port: ln.Addr().(*net.TCPAddr).Port, token: hex.EncodeToString(tok[:]), ctx: ctx, cancel: cancel, target: target,
		slots: make(chan struct{}, maxTunnelClients), stall: jpegStallLimit, linger: jpegLinger, subs: map[chan []byte]struct{}{}}
	c.srv = &http.Server{Handler: http.HandlerFunc(c.serve), ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 8 << 10}
	c.wg.Add(2)
	go func() {
		defer c.wg.Done()
		_ = c.srv.Serve(ln)
	}()
	go func() {
		defer c.wg.Done()
		<-ctx.Done()
		_ = c.srv.Close()
	}()
	return c, nil
}

func (c *jpegCam) done() bool { return c.ctx.Err() != nil }

// path is the URL path of the stream.
func (c *jpegCam) path() string { return "/" + c.token + "/stream.mjpeg" }

// close stops the service and waits until its goroutines have ended.
func (c *jpegCam) close() {
	c.cancel()
	c.mu.Lock()
	if c.timer != nil {
		c.timer.Stop()
	}
	c.mu.Unlock()
	c.wg.Wait()
}

// subscribe registers a viewer and makes sure the printer connection runs.
func (c *jpegCam) subscribe() chan []byte {
	ch := make(chan []byte, 1)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.subs[ch] = struct{}{}
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	if !c.running && !c.done() {
		c.running = true
		ctx, stop := context.WithCancel(c.ctx)
		c.upStop = stop
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			c.upstream(ctx)
		}()
	}
	return ch
}

func (c *jpegCam) unsubscribe(ch chan []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.subs, ch)
	if len(c.subs) == 0 && c.running && c.timer == nil {
		c.timer = time.AfterFunc(c.linger, func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if len(c.subs) == 0 && c.running {
				c.upStop()
				c.running = false
			}
			c.timer = nil
		})
	}
}

// latest returns the last frame if it is not older than max.
func (c *jpegCam) latest(max time.Duration) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last != nil && time.Since(c.lastAt) <= max {
		return c.last
	}
	return nil
}

func (c *jpegCam) publish(img []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last, c.lastAt = img, time.Now()
	for ch := range c.subs {
		select { // a slow viewer skips frames instead of holding the others up
		case <-ch:
		default:
		}
		select {
		case ch <- img:
		default:
		}
	}
}

// snapshot returns a recent frame, waiting for one if there is none.
func (c *jpegCam) snapshot(ctx context.Context) ([]byte, error) {
	ch := c.subscribe()
	defer c.unsubscribe(ch)
	if img := c.latest(jpegFresh); img != nil {
		return img, nil
	}
	t := time.NewTimer(opTimeout)
	defer t.Stop()
	select {
	case img := <-ch:
		return img, nil
	case <-t.C:
		return nil, errors.New("no camera frame")
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.ctx.Done():
		return nil, errors.New("camera stopped")
	}
}

// upstream keeps a connection to the printer while viewers exist and
// reconnects with a growing pause after failures.
func (c *jpegCam) upstream(ctx context.Context) {
	pause := time.Second
	for ctx.Err() == nil {
		got, _ := c.session(ctx)
		if got {
			pause = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
		if pause < 30*time.Second {
			pause *= 2
		}
	}
}

// session is one connection to the printer; got says whether a frame came.
func (c *jpegCam) session(ctx context.Context) (got bool, err error) {
	addr, pin, code, err := c.target()
	if err != nil || pin == "" { // never connect without a pin
		return false, errors.New("no camera address")
	}
	auth, err := jpegAuth(cameraUser, code)
	if err != nil {
		return false, err
	}
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: dialTimeout}, Config: pinConfig(pin, func(string) {})}
	dctx, cancel := context.WithTimeout(ctx, dialTimeout)
	conn, err := d.DialContext(dctx, "tcp", addr)
	cancel()
	if err != nil {
		return false, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetWriteDeadline(time.Now().Add(opTimeout))
	if _, err := conn.Write(auth); err != nil {
		return false, err
	}
	for {
		_ = conn.SetReadDeadline(time.Now().Add(c.stall))
		img, err := readJPEGFrame(conn)
		if err != nil {
			return got, err
		}
		got = true
		c.publish(img)
	}
}

// serve answers GET <path> with multipart/x-mixed-replace.
func (c *jpegCam) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || subtle.ConstantTimeCompare([]byte(r.URL.Path), []byte(c.path())) != 1 {
		http.NotFound(w, r)
		return
	}
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	default:
		http.Error(w, "too many viewers", http.StatusServiceUnavailable)
		return
	}
	ch := c.subscribe()
	defer c.unsubscribe(ch)
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+jpegBoundary)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	// The boundary that ends a frame is written right after it, so a viewer
	// has the whole frame without waiting for the next one.
	_, _ = io.WriteString(w, "--"+jpegBoundary+"\r\n")
	send := func(img []byte) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(opTimeout))
		hdr := "Content-Type: image/jpeg\r\nContent-Length: " + strconv.Itoa(len(img)) + "\r\n\r\n"
		if _, err := io.WriteString(w, hdr); err != nil {
			return false
		}
		if _, err := w.Write(img); err != nil {
			return false
		}
		if _, err := io.WriteString(w, "\r\n--"+jpegBoundary+"\r\n"); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if img := c.latest(jpegFresh); img != nil && !send(img) {
		return
	}
	for {
		idle := time.NewTimer(c.stall)
		select {
		case img := <-ch:
			idle.Stop()
			if !send(img) {
				return
			}
		case <-idle.C: // the printer sends nothing: end, the client reconnects
			return
		case <-r.Context().Done():
			idle.Stop()
			return
		case <-c.ctx.Done():
			idle.Stop()
			return
		}
	}
}
