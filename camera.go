package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	cameraUser       = "bblp"
	defaultRTSPPort  = "322"
	defaultRTSPPath  = "/streaming/live/1"
	maxTunnelClients = 4
)

var rtspPathRe = regexp.MustCompile(`^/[A-Za-z0-9._~/-]{0,128}$`)

// rtspTarget extracts port and path from the printer's rtsp_url. The host of
// the URL is ignored on purpose: the connection always goes to the address
// stored for the printer. The port falls back to 322, the path to
// /streaming/live/1.
func rtspTarget(raw string) (port, path string, ok bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "rtsps" {
		return "", "", false
	}
	port = defaultRTSPPort
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return "", "", false
		}
		port = strconv.Itoa(n)
	}
	path = u.EscapedPath()
	if !rtspPathRe.MatchString(path) {
		path = defaultRTSPPath
	}
	return port, path, true
}

// Stream offers the printer's live video: a loopback tunnel to the printer's
// RTSPS port (the printer's certificate is pinned, which go2rtc could not do)
// and an rtsp:// URL to it. The URL holds the access code; it is never logged.
func (h *handler) Stream(_ context.Context, extCapID string) (pluginsdk.StreamSource, error) {
	serial, key, ok := strings.Cut(extCapID, "/")
	p := h.get(serial)
	if !ok || key != keyCamera || p == nil {
		return pluginsdk.StreamSource{}, pluginsdk.Errorf("unknown_capability", "no such camera")
	}
	p.mu.Lock()
	sp := p.spec
	rtsp, has := p.st.rtspURL()
	jpeg := jpegCamera(sp, p.st)
	// The video comes from the printer itself; it does not matter whether
	// the status currently arrives locally or through the cloud.
	connected := p.connected
	p.mu.Unlock()
	if jpeg && sp.hasLocal() {
		if !connected {
			return pluginsdk.StreamSource{}, pluginsdk.ErrUnavailable
		}
		cam, err := p.ensureJPEGCam()
		if err != nil {
			return pluginsdk.StreamSource{}, pluginsdk.Errorf("stream_failed", "the camera service could not be opened")
		}
		u := url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(cam.port)), Path: cam.path()}
		return pluginsdk.StreamSource{URL: u.String(), Kind: pluginsdk.StreamMJPEG}, nil
	}
	if !sp.hasLocal() || !has {
		return pluginsdk.StreamSource{}, pluginsdk.Errorf("unsupported", "this printer has no camera stream")
	}
	if rtsp == "disable" {
		return pluginsdk.StreamSource{}, pluginsdk.Errorf("unsupported", "%s", text(h.locale, "reason_camera_off"))
	}
	port, path, ok := rtspTarget(rtsp)
	if !ok {
		return pluginsdk.StreamSource{}, pluginsdk.Errorf("unsupported", "%s", text(h.locale, "reason_camera_url"))
	}
	if !connected {
		return pluginsdk.StreamSource{}, pluginsdk.ErrUnavailable
	}
	tp, err := p.ensureTunnel()
	if err != nil {
		return pluginsdk.StreamSource{}, pluginsdk.Errorf("stream_failed", "the camera tunnel could not be opened")
	}
	_ = port // the tunnel reads the current port itself for every connection
	u := url.URL{Scheme: "rtsp", User: url.UserPassword(cameraUser, sp.AccessCode), Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(tp)), Path: path}
	return pluginsdk.StreamSource{URL: u.String(), Kind: pluginsdk.StreamRTSP}, nil
}

// ensureTunnel returns the port of the printer's tunnel, opening it first if
// needed. The tunnel lives until the printer stops or restarts or the plugin
// ends.
func (p *printer) ensureTunnel() (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tun != nil && !p.tun.done() {
		return p.tun.port, nil
	}
	t, err := startTunnel(p.h.ctx, p.dialTarget)
	if err != nil {
		return 0, err
	}
	p.tun = t
	return t.port, nil
}

func (p *printer) closeTunnel() {
	p.mu.Lock()
	t, j := p.tun, p.jcam
	p.tun, p.jcam = nil, nil
	p.mu.Unlock()
	if t != nil {
		t.close()
	}
	if j != nil {
		j.close()
	}
}

// ensureJPEGCam returns the printer's MJPEG service (jpegcam.go), starting it
// first if needed. It lives like the tunnel.
func (p *printer) ensureJPEGCam() (*jpegCam, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.jcam != nil && !p.jcam.done() {
		return p.jcam, nil
	}
	j, err := startJPEGCam(p.h.ctx, p.jpegTarget)
	if err != nil {
		return nil, err
	}
	p.jcam = j
	return j, nil
}

// jpegTarget gives address, pinned fingerprint and access code for the next
// connection to the camera service, read fresh each time.
func (p *printer) jpegTarget() (addr, pin, code string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.spec.hasLocal() {
		return "", "", "", fmt.Errorf("no camera address")
	}
	return net.JoinHostPort(p.spec.Host, jpegPort), p.spec.Fingerprint, p.spec.AccessCode, nil
}

// snapshotJPEG returns the latest still image of a printer whose camera is
// the still image service.
func (p *printer) snapshotJPEG(ctx context.Context) ([]byte, error) {
	p.mu.Lock()
	ok := jpegCamera(p.spec, p.st) && p.spec.hasLocal() && p.connected
	p.mu.Unlock()
	if !ok {
		return nil, pluginsdk.Errorf("snapshot_unavailable", "the printer camera offers live video only")
	}
	cam, err := p.ensureJPEGCam()
	if err != nil {
		return nil, pluginsdk.Errorf("snapshot_unavailable", "the camera service could not be opened")
	}
	img, err := cam.snapshot(ctx)
	if err != nil {
		return nil, pluginsdk.Errorf("snapshot_unavailable", "no camera image received")
	}
	return img, nil
}

// dialTarget gives address and pinned fingerprint for the next connection,
// read fresh each time (the address may change, see relocate).
func (p *printer) dialTarget() (addr, pin string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	rtsp, _ := p.st.rtspURL()
	port, _, ok := rtspTarget(rtsp)
	if !ok || !p.spec.hasLocal() {
		return "", "", fmt.Errorf("no camera address")
	}
	return net.JoinHostPort(p.spec.Host, port), p.spec.Fingerprint, nil
}

// buildLiveviewCommand switches the live-view camera (Bambu Studio's
// command_switch_camera). Only ids the printer offers are accepted.
func buildLiveviewCommand(name string, args map[string]any, cams []int) ([]byte, error) {
	opt, _ := args["option"].(string)
	n, err := strconv.Atoi(opt)
	if name != "select_option" || err != nil || strconv.Itoa(n) != opt || !containsInt(cams, n) {
		return nil, pluginsdk.Errorf("invalid_args", "liveview_camera takes select_option with a camera the printer offers")
	}
	return json.Marshal(map[string]any{"camera": map[string]any{"sequence_id": nextSeq(), "command": "change_liveview_cam_idx",
		"camera_id": n, "peer_name": "studio", "version": 1}})
}

func containsInt(l []int, n int) bool {
	for _, v := range l {
		if v == n {
			return true
		}
	}
	return false
}
