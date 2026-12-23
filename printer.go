package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

var pushAll = []byte(`{"pushing":{"sequence_id":"0","command":"pushall"}}`)

// getVersion asks for the firmware and module versions (pybambu commands.py
// GET_VERSION). Sent with the first pushall on every connection; the answer
// gives the model, the firmware and the names of built-in filament units.
var getVersion = []byte(`{"info":{"sequence_id":"0","command":"get_version"}}`)

// cloudMinRefresh is the shortest interval of full status requests over the
// cloud, which should not be asked in short loops.
const cloudMinRefresh = 2 * time.Minute

var seqCounter atomic.Uint64

func nextSeq() string { return strconv.FormatUint(seqCounter.Add(1), 10) }

// printer is one printer with its connection and merged state.
type printer struct {
	h *handler

	mu        sync.Mutex
	spec      spec
	st        *printState
	conn      conn
	connected bool
	reason    string
	sig       string            // signature of the reported capabilities
	sent      map[string]string // last report per capability
	warned    string            // error class already logged, "" if none
	fails     int               // failed attempts in a row
	transport string            // modeLocal or modeCloud while connected
	peerDown  bool              // cloud only: the cloud says the printer itself is offline

	tun  *tunnel  // camera tunnel, opened by the first Stream (camera.go)
	jcam *jpegCam // MJPEG service of P1/A1 printers (jpegcam.go)

	// Automatic local setup of a cloud printer (autolocal.go).
	auto autoState

	ctx    context.Context // lives as long as the current run
	cancel context.CancelFunc
	done   chan struct{}
}

func (h *handler) startPrinter(sp spec) *printer {
	ctx, cancel := context.WithCancel(h.ctx)
	p := &printer{h: h, spec: sp, st: newPrintState(), sent: map[string]string{}, ctx: ctx, cancel: cancel, done: make(chan struct{}),
		reason: pluginsdk.ReasonNoResponse}
	h.mu.Lock()
	h.printer[sp.Serial] = p
	h.mu.Unlock()
	p.flush() // the device appears at once, unavailable until connected
	done := p.done
	go func() {
		defer close(done)
		p.run(ctx)
	}()
	return p
}

// restart reconnects the printer (new mode, new login) without removing the
// device: history and assignments stay.
func (p *printer) restart() {
	p.mu.Lock()
	cancel, done := p.cancel, p.done
	p.mu.Unlock()
	cancel()
	p.closeTunnel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	ctx2, cancel2 := context.WithCancel(p.h.ctx)
	p.mu.Lock()
	p.ctx, p.cancel, p.done = ctx2, cancel2, make(chan struct{})
	p.connected, p.conn, p.transport, p.peerDown = false, nil, "", false
	p.reason = pluginsdk.ReasonNoResponse
	d := p.done
	p.mu.Unlock()
	p.flush()
	go func() {
		defer close(d)
		p.run(ctx2)
	}()
}

// stop ends the connection and removes the device.
func (p *printer) stop() {
	p.mu.Lock()
	cancel, done := p.cancel, p.done
	p.mu.Unlock()
	cancel()
	p.closeTunnel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	p.waitAuto()
	if err := p.h.out.RemoveDevice(p.snapshot().extID()); err != nil {
		p.h.out.Logf("warn", "removing a device failed: %v", err)
	}
}

func (p *printer) snapshot() spec {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.spec
}

func (p *printer) isConnected() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.connected
}

func (p *printer) device(d []capDef) pluginsdk.Device {
	caps := make([]pluginsdk.Capability, len(d))
	for i, c := range d {
		caps[i] = c.cap
	}
	model := modelName(p.spec.Model, p.spec.Serial)
	if model == "" {
		model = text(p.h.locale, "model_unknown")
	}
	return pluginsdk.Device{ExternalID: p.spec.extID(), Name: p.spec.Name, Manufacturer: "Bambu Lab", Model: model,
		Identifiers: []pluginsdk.Identifier{{Kind: "serial", Value: p.spec.Serial}}, Capabilities: caps}
}

// flush reports the device if its capabilities changed and every state that
// differs from the last report.
func (p *printer) flush() {
	p.mu.Lock()
	defer p.mu.Unlock()
	d := defs(p.spec, p.h.locale, p.st)
	viaCloud := p.transport == modeCloud
	peerDown := viaCloud && p.peerDown
	// Over the cloud a printer with authorization control ignores unsigned
	// commands; the plugin does not sign, so the controls are not offered.
	locked := viaCloud && p.st.signatureRequired()
	if sig := signature(d); sig != p.sig {
		if err := p.h.out.UpsertDevice(p.device(d)); err != nil {
			p.h.out.Logf("warn", "reporting %s failed: %v", p.spec.Name, err)
			return
		}
		p.sig, p.sent = sig, map[string]string{}
	}
	for _, c := range d {
		var (
			avail  pluginsdk.Availability
			reason string
			rep    map[string]any
		)
		switch {
		case c.cap.Key == "online":
			avail, rep = pluginsdk.Available, map[string]any{"on": p.connected && !peerDown}
		case !p.connected:
			avail, reason = pluginsdk.Unavailable, p.reason
		case peerDown:
			avail, reason = pluginsdk.Unavailable, text(p.h.locale, "reason_peer_offline")
		case locked && isControl(c.cap.Type):
			avail, reason = pluginsdk.Unavailable, text(p.h.locale, "reason_locked")
		case c.state == nil:
			avail = pluginsdk.Available
		default:
			v := c.state(p.st)
			avail, reason, rep = v.avail, v.reason, v.reported
		}
		b, _ := json.Marshal(rep)
		key := string(avail) + "|" + reason + "|" + string(b)
		if p.sent[c.cap.ExternalID] == key {
			continue
		}
		p.sent[c.cap.ExternalID] = key
		var reported any
		if rep != nil {
			reported = rep
		}
		_ = p.h.out.StateWithReason(c.cap.ExternalID, avail, reason, reported)
	}
}

func isControl(t string) bool {
	return t == pluginsdk.TypeSwitch || t == pluginsdk.TypeButton || t == pluginsdk.TypeSelect
}

func (p *printer) onMessage(payload []byte) {
	if ev := cloudEventName(payload); ev != "" {
		p.onCloudEvent(ev)
		return
	}
	p.mu.Lock()
	if p.st.applyVersion(payload) {
		save := p.adoptModel()
		p.mu.Unlock()
		if save {
			if err := p.h.saveStore(); err != nil {
				p.h.out.Logf("warn", "saving the model of %s failed: %v", p.snapshot().Name, err)
			}
		}
		p.flush()
		return
	}
	ok := p.st.apply(payload)
	if ok {
		p.peerDown = false
	}
	p.mu.Unlock()
	if ok {
		p.flush()
		p.maybeAutoLocal()
	}
}

// adoptModel takes the model from the get_version answer when the spec has
// none (or only one that is not a known code), so it is kept in the store and
// the device is reported again. The caller holds p.mu; true means the store
// must be saved.
func (p *printer) adoptModel() bool {
	if modelName(p.spec.Model, p.spec.Serial) != "" {
		return false
	}
	code := modelFromProduct(p.st.product)
	if code == "" {
		return false
	}
	p.spec.Model = code
	p.sig = "" // the device is upserted again with its model
	return true
}

// cloudEventName returns the name of a broker event ({"event":{"event":
// "client.connected"}}, pybambu bambu_client.py on_message), "" for any
// other payload. The cloud broker sends them when the printer connects to or
// leaves the cloud.
func cloudEventName(payload []byte) string {
	if len(payload) > 4096 || !bytes.Contains(payload, []byte(`"event"`)) {
		return ""
	}
	var m struct {
		Event *struct {
			Event string `json:"event"`
		} `json:"event"`
	}
	if json.Unmarshal(payload, &m) != nil || m.Event == nil {
		return ""
	}
	return m.Event.Event
}

func (p *printer) onCloudEvent(ev string) {
	p.mu.Lock()
	if p.transport != modeCloud {
		p.mu.Unlock()
		return
	}
	c := p.conn
	switch ev {
	case "client.disconnected":
		p.peerDown = true
	case "client.connected":
		p.peerDown = false
	default:
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	p.flush()
	if ev == "client.connected" && c != nil {
		_ = c.publish(pushAll)
	}
}

// warn logs once per change of the error class; ok clears it.
func (p *printer) warn(class, msg string) {
	p.mu.Lock()
	changed := p.warned != class
	p.warned = class
	name := p.spec.Name
	p.mu.Unlock()
	if changed {
		p.h.out.Logf("warn", "%s: %s", name, msg)
	}
}

func (p *printer) recovered() {
	p.mu.Lock()
	was := p.warned
	p.warned, p.fails = "", 0
	name := p.spec.Name
	p.mu.Unlock()
	if was != "" {
		p.h.out.Logf("info", "%s: connected again", name)
	}
}

// setDown marks the printer unreachable. via is the transport whose failure
// is reported; class says why.
func (p *printer) setDown(class, via string) {
	reason := pluginsdk.ReasonNoResponse
	switch class {
	case "auth":
		reason = text(p.h.locale, "reason_auth")
	case "pin":
		reason = text(p.h.locale, "reason_pin")
	case "cloudlogin":
		reason = text(p.h.locale, "reason_cloud_login")
	case "cloudauth":
		reason = text(p.h.locale, "reason_cloud_auth")
	case "subscribe":
		if via == modeCloud {
			reason = text(p.h.locale, "reason_cloud_unbound")
		}
	default:
		if via == modeCloud {
			reason = text(p.h.locale, "reason_cloud_net")
		}
	}
	p.mu.Lock()
	p.connected, p.conn, p.reason, p.transport, p.peerDown = false, nil, reason, "", false
	p.mu.Unlock()
	p.flush()
}

func (p *printer) backoff(n int) time.Duration {
	base := p.h.backoffBase
	if base == 0 {
		base = 2 * time.Second
	}
	d := base << min(n, 6)
	if limit := base * 60; d > limit {
		d = limit
	}
	return d
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// sleepWake is sleep that also ends when the cloud login changes: a printer
// waiting for a login should not sleep through it.
func sleepWake(ctx context.Context, d time.Duration, wake <-chan struct{}) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-wake:
		return true
	case <-t.C:
		return true
	}
}

// transports lists the ways to reach the printer in the order they are tried.
func transports(sp spec) []string {
	switch sp.mode() {
	case modeCloud:
		return []string{modeCloud}
	case modeAuto:
		if sp.hasLocal() {
			return []string{modeLocal, modeCloud}
		}
		return []string{modeCloud}
	}
	return []string{modeLocal}
}

func (p *printer) linkFor(transport string) linker {
	if transport == modeCloud {
		return p.h.cloudLinker()
	}
	return p.h.link
}

func (p *printer) callbacksFor(lost chan error) callbacks {
	return callbacks{
		message: p.onMessage,
		lost: func(err error) {
			select {
			case lost <- err:
			default:
			}
		},
	}
}

// refreshInterval: the cloud is asked less often than the printer itself.
func (p *printer) refreshInterval(transport string) time.Duration {
	d := p.h.config().refreshEvery()
	if transport == modeCloud && d < cloudMinRefresh {
		d = cloudMinRefresh
	}
	return d
}

// run keeps the printer connected until ctx ends: connect, request the full
// status, refresh it regularly, reconnect with growing delay.
func (p *printer) run(ctx context.Context) {
	attempt := 0
	for ctx.Err() == nil {
		sp := p.snapshot()
		order := transports(sp)
		lost := make(chan error, 1)
		var (
			c       conn
			via     string
			shown   error  // the failure that is reported
			shownTr string // its transport
			localEr error  // failure of the local attempt
		)
		wake := p.h.cloudWake()
		for _, tr := range order {
			cc, _, err := p.linkFor(tr).dial(ctx, sp, p.callbacksFor(lost))
			if ctx.Err() != nil {
				if cc != nil {
					cc.close()
				}
				return
			}
			if err == nil {
				c, via = cc, tr
				break
			}
			class := errClass(err)
			if tr == modeCloud {
				p.warn("cloud-"+class, "cloud: "+describe(err))
			} else {
				p.warn(class, describe(err))
				localEr = err
			}
			// With both ways failing the local error is the one shown.
			if shown == nil || tr == modeLocal {
				shown, shownTr = err, tr
			}
		}
		if c == nil {
			class := errClass(shown)
			p.setDown(class, shownTr)
			p.mu.Lock()
			p.fails++
			relocate := localEr != nil && errClass(localEr) == "net" && p.fails%4 == 0
			p.mu.Unlock()
			if relocate {
				p.relocate(ctx)
			}
			if !sleepWake(ctx, p.backoff(attempt), wake) {
				return
			}
			attempt++
			continue
		}
		attempt = 0
		p.mu.Lock()
		p.conn, p.connected, p.reason, p.transport, p.peerDown = c, true, "", via, false
		p.st.resync()
		p.mu.Unlock()
		p.recovered()
		p.flush()
		_ = c.publish(getVersion)
		_ = c.publish(pushAll)
		tick := time.NewTicker(p.refreshInterval(via))
		// An automatic printer on the cloud looks for its local way now and then.
		var localTick *time.Ticker
		var localC <-chan time.Time
		if via == modeCloud && sp.mode() == modeAuto && sp.hasLocal() {
			localTick = time.NewTicker(p.h.localRetryEvery())
			localC = localTick.C
		}
		stopTickers := func() {
			tick.Stop()
			if localTick != nil {
				localTick.Stop()
			}
		}
		stay := true
		for stay {
			select {
			case <-ctx.Done():
				stopTickers()
				c.close()
				return
			case err := <-lost:
				stopTickers()
				c.close()
				p.warn("lost", fmt.Sprintf("connection lost: %v", err))
				p.setDown("net", via)
				stay = false
			case <-tick.C:
				_ = c.publish(pushAll)
			case <-localC:
				lost2 := make(chan error, 1)
				c2, _, err := p.h.link.dial(ctx, p.snapshot(), p.callbacksFor(lost2))
				if err != nil {
					break
				}
				old := c
				p.mu.Lock()
				p.conn, p.transport, p.peerDown = c2, modeLocal, false
				p.mu.Unlock()
				c, lost, via = c2, lost2, modeLocal
				old.close()
				localTick.Stop()
				localTick, localC = nil, nil
				tick.Reset(p.refreshInterval(via))
				p.h.out.Logf("info", "%s: reached the printer locally again", sp.Name)
				_ = c.publish(getVersion)
				_ = c.publish(pushAll)
				p.flush()
			}
		}
		if !sleep(ctx, p.backoff(0)) {
			return
		}
	}
}

// relocate looks for the printer by serial number on the network after
// repeated failures: DHCP may have given it a new address.
func (p *printer) relocate(ctx context.Context) {
	sp := p.snapshot()
	for _, f := range p.h.scanFunc()(ctx, p.h.config().scanFor()) {
		if f.Serial != sp.Serial || f.Host == sp.Host {
			continue
		}
		p.mu.Lock()
		p.spec.Host = f.Host
		p.mu.Unlock()
		if err := p.h.saveStore(); err != nil {
			p.h.out.Logf("warn", "saving the new address of %s failed: %v", sp.Name, err)
		}
		p.h.out.Logf("info", "%s has a new address: %s", sp.Name, f.Host)
		return
	}
}

// Command handles the light, the pause, resume and stop buttons and the
// speed select.
func (h *handler) Command(_ context.Context, extCapID, name string, args map[string]any) error {
	serial, key, ok := strings.Cut(extCapID, "/")
	p := h.get(serial)
	if !ok || p == nil {
		return pluginsdk.Errorf("invalid_args", "unknown capability")
	}
	p.mu.Lock()
	c, connected := p.conn, p.connected
	lightOn, _ := p.st.light()
	viaCloud := p.transport == modeCloud
	locked := viaCloud && p.st.signatureRequired()
	peerDown := viaCloud && p.peerDown
	cams := p.st.liveviewCams()
	p.mu.Unlock()
	var (
		payload []byte
		err     error
	)
	if key == keyLiveview {
		payload, err = buildLiveviewCommand(name, args, cams)
	} else {
		payload, err = buildCommand(key, name, args, lightOn)
	}
	if err != nil {
		return err
	}
	if c == nil || !connected || peerDown {
		// A printer that waits for a new cloud login says so (the SDK's
		// auth_failed code), not just "unavailable".
		if !connected && slices.Contains(transports(p.snapshot()), modeCloud) {
			if _, cerr := h.cloudCreds(); errors.Is(cerr, errCloudAuth) {
				return pluginsdk.Errorf(pluginsdk.CodeAuthFailed, "%s", text(h.locale, "reason_cloud_auth"))
			}
		}
		return pluginsdk.ErrUnavailable
	}
	if locked {
		// Bambu's authorization control: unsigned commands are ignored. The
		// plugin does not sign (and does not try to get around it).
		return pluginsdk.Errorf("control_locked", "%s", text(h.locale, "reason_locked"))
	}
	if err := c.publish(payload); err != nil {
		return pluginsdk.Errorf("send_failed", "the printer did not take the command: %v", err)
	}
	_ = c.publish(pushAll)
	delay := h.cmdRefresh
	if delay == 0 {
		delay = 2 * time.Second
	}
	// A second status request: the P1 and A1 apply some commands late.
	time.AfterFunc(delay, func() {
		if h.ctx.Err() != nil {
			return
		}
		p.mu.Lock()
		cc, up := p.conn, p.connected
		p.mu.Unlock()
		if up && cc != nil {
			_ = cc.publish(pushAll)
		}
	})
	return nil
}

// buildCommand returns the MQTT request for a command.
func buildCommand(key, name string, args map[string]any, lightOn bool) ([]byte, error) {
	seq := nextSeq()
	switch key {
	case "light":
		var on bool
		switch name {
		case "turn_on":
			on = true
		case "turn_off":
		case "toggle":
			on = !lightOn
		default:
			return nil, pluginsdk.Errorf("invalid_args", "the light takes turn_on, turn_off and toggle")
		}
		mode := "off"
		if on {
			mode = "on"
		}
		return json.Marshal(map[string]any{"system": map[string]any{"sequence_id": seq, "command": "ledctrl", "led_node": "chamber_light",
			"led_mode": mode, "led_on_time": 500, "led_off_time": 500, "loop_times": 0, "interval_time": 0}})
	case "pause", "resume", "stop":
		if name != "press" {
			return nil, pluginsdk.Errorf("invalid_args", "capability takes only the command press")
		}
		return json.Marshal(map[string]any{"print": map[string]any{"sequence_id": seq, "command": key, "param": ""}})
	case "speed":
		opt, _ := args["option"].(string)
		if name != "select_option" || (opt != "1" && opt != "2" && opt != "3" && opt != "4") {
			return nil, pluginsdk.Errorf("invalid_args", "speed takes select_option with 1, 2, 3 or 4")
		}
		return json.Marshal(map[string]any{"print": map[string]any{"sequence_id": seq, "command": "print_speed", "param": opt}})
	}
	return nil, pluginsdk.Errorf("invalid_args", "capability has no commands")
}
