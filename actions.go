package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

func errCode(code, msg string) error { return pluginsdk.Errorf(code, "%s", msg) }

// Action implements the plugin actions of the UI pages (all admin-only, see
// plugin.yaml): status, list, discover, add, remove, raw and the cloud actions
// (cloud.go, cloud_actions.go). No result holds an access code, a password
// or a token.
func (h *handler) Action(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	var (
		res any
		err error
	)
	switch action {
	case "status":
		res = h.actionStatus()
	case "list":
		res = h.actionList()
	case "discover":
		res, err = h.actionDiscover(ctx)
	case "add":
		res, err = h.actionAdd(ctx, payload)
	case "remove":
		res, err = h.actionRemove(payload)
	case "raw":
		res, err = h.actionRaw(payload)
	case "cloud_status":
		res = h.actionCloudStatus()
	case "cloud_login":
		res, err = h.actionCloudLogin(ctx, payload)
	case "cloud_verify":
		res, err = h.actionCloudVerify(ctx, payload)
	case "cloud_resend":
		res, err = h.actionCloudResend(ctx, payload)
	case "cloud_token":
		res, err = h.actionCloudToken(ctx, payload)
	case "cloud_logout":
		res, err = h.actionCloudLogout()
	case "cloud_devices":
		res, err = h.actionCloudDevices(ctx, payload)
	case "add_cloud":
		res, err = h.actionAddCloud(ctx, payload)
	case "set_mode":
		res, err = h.actionSetMode(ctx, payload)
	default:
		return nil, pluginsdk.Errorf("unknown_action", "unknown action %q", action)
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

func decodeStrict(payload json.RawMessage, v any) bool {
	if len(bytes.TrimSpace(payload)) == 0 {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	return dec.Decode(v) == nil
}

func (h *handler) actionStatus() any {
	list := h.printers()
	n := 0
	for _, p := range list {
		if p.isConnected() {
			n++
		}
	}
	return map[string]any{"printers": len(list), "connected": n, "cloud": h.cloudSummary()}
}

type printerView struct {
	Serial      string `json:"serial"`
	Name        string `json:"name"`
	Host        string `json:"host"`
	Model       string `json:"model"`
	Fingerprint string `json:"fingerprint"`
	Online      bool   `json:"online"`
	State       string `json:"state"`     // raw print state ("running"), "" if unknown
	Mode        string `json:"mode"`      // local, cloud or auto
	Transport   string `json:"transport"` // how it is connected now: local, cloud, "" if not
	HasLocal    bool   `json:"has_local"` // address, access code and certificate are stored
}

// actionList lists the printers by name. The access code is never part of it.
func (h *handler) actionList() any {
	out := []printerView{}
	for _, p := range h.printers() {
		p.mu.Lock()
		sp := p.spec
		v := printerView{Serial: sp.Serial, Name: sp.Name, Host: sp.Host, Model: modelName(sp.Model, sp.Serial),
			Fingerprint: sp.Fingerprint, Online: p.connected, Mode: sp.mode(), Transport: p.transport, HasLocal: sp.hasLocal()}
		if p.connected {
			if s, ok := p.st.str("gcode_state"); ok {
				v.State = strings.ToLower(s)
			}
		}
		p.mu.Unlock()
		out = append(out, v)
	}
	return map[string]any{"printers": out, "cloud": h.cloudSummary()}
}

type foundView struct {
	Serial    string `json:"serial"`
	Name      string `json:"name"`
	Host      string `json:"host"`
	Model     string `json:"model"`      // product name, "" if unknown
	ModelCode string `json:"model_code"` // as announced
	Added     bool   `json:"added"`
}

// actionDiscover listens for printers announcing themselves.
func (h *handler) actionDiscover(ctx context.Context) (any, error) {
	if !h.scanMu.TryLock() {
		return nil, errCode("busy", "a search is already running")
	}
	defer h.scanMu.Unlock()
	res := h.scanFunc()(ctx, h.config().scanFor())
	out := []foundView{}
	for _, f := range res {
		name := f.Name
		sp := spec{Serial: f.Serial, Model: f.ModelCode}
		if name == "" {
			name = defaultName(sp)
		}
		out = append(out, foundView{Serial: f.Serial, Name: name, Host: f.Host, Model: modelName(f.ModelCode, f.Serial),
			ModelCode: f.ModelCode, Added: h.hasLocalPrinter(f.Serial)})
	}
	return map[string]any{"printers": out}, nil
}

type addIn struct {
	Serial     string `json:"serial"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	AccessCode string `json:"access_code"`
	Model      string `json:"model"`
	// Mode is "" or "local" (the printer is reached locally only) or "auto"
	// (locally, the cloud as a fallback; needs the cloud login).
	Mode string `json:"mode"`
}

func (h *handler) probeTimeout() time.Duration {
	if h.probeWait > 0 {
		return h.probeWait
	}
	return 6 * time.Second
}

// actionAdd connects once to check serial number and access code, pins the
// certificate the printer presents, stores the printer and starts it. The
// host is optional: without it the printer is looked up on the network.
func (h *handler) actionAdd(ctx context.Context, payload json.RawMessage) (any, error) {
	var in addIn
	if !decodeStrict(payload, &in) {
		return nil, errCode("invalid_args", "payload must be an object with serial, access_code and optionally host, name, model")
	}
	serial, err := normalizeSerial(in.Serial)
	if err != nil {
		return nil, errCode("invalid_serial", err.Error())
	}
	if !validAccessCode(in.AccessCode) {
		return nil, errCode("invalid_access_code", errAccessCode.Error())
	}
	if err := validName(strings.TrimSpace(in.Name)); err != nil {
		return nil, errCode("invalid_name", err.Error())
	}
	host := strings.TrimSpace(in.Host)
	if host != "" && !validHost(host) {
		return nil, errCode("invalid_host", errHost.Error())
	}
	if !h.addMu.TryLock() {
		return nil, errCode("busy", "another printer is being added")
	}
	defer h.addMu.Unlock()
	// A printer that was added through the cloud only may get its local
	// access here (camera and local control need it); it stays the same device.
	existing := h.get(serial)
	if existing != nil && existing.snapshot().hasLocal() {
		return nil, errCode("duplicate", "this printer is already added")
	}
	h.mu.Lock()
	n := len(h.printer)
	h.mu.Unlock()
	if existing == nil && n >= maxPrinters {
		return nil, errCode("too_many", "too many printers")
	}
	mode := in.Mode
	if mode == modeLocal {
		mode = ""
	}
	if mode != "" && mode != modeAuto {
		return nil, errCode("invalid_args", "mode must be local or auto here")
	}
	if mode == modeAuto {
		bctx, cancel := context.WithTimeout(ctx, loginTimeout)
		_, err := h.cloudBound(bctx, serial)
		cancel()
		if err != nil {
			return nil, cloudErr(err)
		}
	}
	model := in.Model
	if host == "" {
		f, ok := h.lookup(ctx, serial)
		if !ok {
			return nil, errCode("not_found", "the printer was not found on the network")
		}
		host = f.Host
		if model == "" {
			model = f.ModelCode
		}
		if in.Name == "" && f.Name != "" {
			in.Name = f.Name
		}
	}
	sp, err := buildSpec(serial, in.Name, host, in.AccessCode, "", model)
	if err != nil {
		return nil, errCode("invalid_args", err.Error())
	}
	fp, warning, err := h.probe(ctx, sp)
	if err != nil {
		return nil, probeError(err)
	}
	sp.Fingerprint = fp
	sp.Mode = mode
	if existing != nil {
		return h.addLocalAccess(existing, sp, warning)
	}
	h.mu.Lock()
	if h.printer == nil || h.ctx == nil {
		h.mu.Unlock()
		return nil, errCode("not_ready", "the plugin is not started")
	}
	h.mu.Unlock()
	p := h.startPrinter(sp)
	if err := h.saveStore(); err != nil {
		h.mu.Lock()
		delete(h.printer, sp.Serial)
		h.mu.Unlock()
		p.stop()
		h.out.Logf("warn", "saving the printers failed: %v", err)
		return nil, errCode("storage_failed", "saving failed")
	}
	h.out.Logf("info", "added %s (%s)", sp.Name, sp.Serial)
	return map[string]any{"serial": sp.Serial, "name": sp.Name, "host": sp.Host, "model": modelName(sp.Model, sp.Serial),
		"fingerprint": fp, "warning": warning}, nil
}

// hasLocalPrinter says whether the printer is known with local access data.
func (h *handler) hasLocalPrinter(serial string) bool {
	p := h.get(serial)
	return p != nil && p.snapshot().hasLocal()
}

// addLocalAccess gives a cloud-only printer the checked local access data of
// probed (address, access code, pinned certificate). Name and device stay;
// the mode becomes automatic: locally first, the cloud as the fallback.
func (h *handler) addLocalAccess(p *printer, probed spec, warning string) (any, error) {
	old := p.snapshot()
	p.mu.Lock()
	p.spec.Host, p.spec.AccessCode, p.spec.Fingerprint = probed.Host, probed.AccessCode, probed.Fingerprint
	if p.spec.Model == "" {
		p.spec.Model = probed.Model
	}
	p.spec.Mode = modeAuto
	sp := p.spec
	p.mu.Unlock()
	if err := h.saveStore(); err != nil {
		// Take back only what was set here, and only if it is still there.
		p.mu.Lock()
		if p.spec.Fingerprint == probed.Fingerprint && p.spec.Host == probed.Host {
			p.spec.Host, p.spec.AccessCode, p.spec.Fingerprint, p.spec.Model, p.spec.Mode = old.Host, old.AccessCode, old.Fingerprint, old.Model, old.Mode
		}
		p.mu.Unlock()
		h.out.Logf("warn", "saving the printers failed: %v", err)
		return nil, errCode("storage_failed", "saving failed")
	}
	p.restart()
	h.out.Logf("info", "%s (%s) now has local access", sp.Name, sp.Serial)
	return map[string]any{"serial": sp.Serial, "name": sp.Name, "host": sp.Host, "model": modelName(sp.Model, sp.Serial),
		"fingerprint": sp.Fingerprint, "warning": warning, "upgraded": true}, nil
}

func (h *handler) lookup(ctx context.Context, serial string) (found, bool) {
	if !h.scanMu.TryLock() {
		return found{}, false
	}
	defer h.scanMu.Unlock()
	for _, f := range h.scanFunc()(ctx, h.config().scanFor()) {
		if f.Serial == serial {
			return f, true
		}
	}
	return found{}, false
}

// probe connects without a pin, waits briefly for a first report and
// returns the certificate fingerprint. warning is "no_data" if the printer
// accepted the login but sent nothing within the wait.
func (h *handler) probe(ctx context.Context, sp spec) (fp, warning string, err error) {
	got := make(chan struct{}, 1)
	st := newPrintState()
	c, fp, err := h.link.dial(ctx, sp, callbacks{message: func(b []byte) {
		if st.apply(b) {
			select {
			case got <- struct{}{}:
			default:
			}
		}
	}})
	if err != nil {
		return "", "", err
	}
	defer c.close()
	if !fpRe.MatchString(fp) {
		return "", "", errNoCert
	}
	_ = c.publish(pushAll)
	select {
	case <-got:
	case <-time.After(h.probeTimeout()):
		warning = "no_data"
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
	return fp, warning, nil
}

func probeError(err error) error {
	switch {
	case errors.Is(err, errAuth):
		return errCode("auth_failed", "the printer rejected the access code")
	case errors.Is(err, errSubscribe):
		return errCode("serial_mismatch", "the printer refused this serial number")
	case errors.Is(err, errNoCert):
		return errCode("no_certificate", "the printer presented no certificate")
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return errCode("cancelled", "cancelled")
	}
	return errCode("unreachable", "the printer could not be reached")
}

// actionRaw returns the merged report of one printer with private values
// replaced (rawreport.go), for the diagnostics dialog.
func (h *handler) actionRaw(payload json.RawMessage) (any, error) {
	var in struct {
		Serial string `json:"serial"`
	}
	if !decodeStrict(payload, &in) {
		return nil, errCode("invalid_args", "payload must be an object with serial")
	}
	serial, err := normalizeSerial(in.Serial)
	if err != nil {
		return nil, errCode("invalid_serial", err.Error())
	}
	p := h.get(serial)
	if p == nil {
		return nil, errCode("not_found", "printer not found")
	}
	return p.rawReport(), nil
}

func (h *handler) actionRemove(payload json.RawMessage) (any, error) {
	var in struct {
		Serial string `json:"serial"`
	}
	if !decodeStrict(payload, &in) {
		return nil, errCode("invalid_args", "payload must be an object with serial")
	}
	serial, err := normalizeSerial(in.Serial)
	if err != nil {
		return nil, errCode("invalid_serial", err.Error())
	}
	h.mu.Lock()
	p := h.printer[serial]
	if p != nil {
		delete(h.printer, serial)
	}
	h.mu.Unlock()
	if p == nil {
		return nil, errCode("not_found", "printer not found")
	}
	name := p.snapshot().Name
	p.stop()
	if err := h.saveStore(); err != nil {
		h.out.Logf("warn", "saving the printers failed: %v", err)
		return nil, errCode("storage_failed", "saving failed")
	}
	h.out.Logf("info", "removed %s (%s)", name, serial)
	return map[string]any{"serial": serial, "name": name}, nil
}
