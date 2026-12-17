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
	// The video comes from the printer itself; it does not matter whether
	// the status currently arrives locally or through the cloud.
	connected := p.connected
	p.mu.Unlock()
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
	t := p.tun
	p.tun = nil
	p.mu.Unlock()
	if t != nil {
		t.close()
	}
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
