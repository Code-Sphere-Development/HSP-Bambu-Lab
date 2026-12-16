package main

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

var (
	sessionRe = regexp.MustCompile(`^[0-9a-f]{32}$`)
	codeRe    = regexp.MustCompile(`^[0-9A-Za-z]{4,12}$`)
)

// cloudErr turns a failure of the cloud into an action error. The text holds
// no response body, no token, no password.
func cloudErr(err error) error {
	switch {
	case errors.Is(err, errCloudLogin):
		return errCode("cloud_required", "log in to the Bambu cloud first")
	case errors.Is(err, errNotBound):
		return errCode("not_in_cloud", "this printer is not bound to the logged-in account")
	}
	code := cloudCode(err)
	if code == "cancelled" {
		return errCode("cancelled", "cancelled")
	}
	return errCode(code, "the Bambu cloud request failed: "+code)
}

func validAccount(region, a string) bool {
	if len(a) < 3 || len(a) > 254 {
		return false
	}
	for _, r := range a {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	// A phone number (no "@") is a Chinese account: the code goes by SMS.
	return strings.Contains(a, "@") || region == regionChina
}

// cloudSummary is what the page may see of the login: no token.
func (h *handler) cloudSummary() map[string]any {
	cl := h.cloudSt()
	cl.mu.Lock()
	defer cl.mu.Unlock()
	m := map[string]any{"logged_in": cl.acct != nil, "expired": false, "region": "", "account": "", "expires": "",
		"has_storage": h.dataDir != ""}
	if a := cl.acct; a != nil {
		m["expired"] = cl.expired || h.tokenPast(a)
		m["region"], m["account"], m["expires"] = a.Region, a.Account, a.Expires
	}
	return m
}

func (h *handler) actionCloudStatus() any { return h.cloudSummary() }

type cloudLoginIn struct {
	Region   string `json:"region"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

// actionCloudLogin starts the login with e-mail and password. An empty
// password asks for a login code instead (accounts made through Google,
// Apple or Facebook have no password). The password only travels in this one
// request.
func (h *handler) actionCloudLogin(ctx context.Context, payload []byte) (any, error) {
	var in cloudLoginIn
	if !decodeStrict(payload, &in) {
		return nil, errCode("invalid_args", "payload must be an object with region, email and password")
	}
	region := in.Region
	if region == "" {
		region = regionWorld
	}
	account := strings.TrimSpace(in.Email)
	if !validRegion(region) || !validAccount(region, account) || len(in.Password) > 256 {
		return nil, errCode("invalid_args", "region, e-mail address or password is invalid")
	}
	if !h.allowLogin() {
		return nil, errCode("rate_limited", "too many login attempts, wait a few minutes")
	}
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	api := h.api(region)
	if in.Password == "" {
		if err := api.sendCode(ctx, account); err != nil {
			return nil, cloudErr(err)
		}
		return h.codeSession(&loginSession{kind: "code", region: region, account: account, lastSend: h.now()})
	}
	out, err := api.login(ctx, account, in.Password)
	in.Password = ""
	if err != nil {
		return nil, cloudErr(err)
	}
	switch {
	case out.token != "":
		return h.finishLogin(ctx, region, account, out.token)
	case out.needs == "tfa":
		return h.codeSession(&loginSession{kind: "tfa", region: region, account: account, tfaKey: out.tfaKey})
	}
	// The cloud wants the code from the e-mail. The reference does not ask
	// for it here; the page offers "send a new code".
	return h.codeSession(&loginSession{kind: "code", region: region, account: account})
}

func (h *handler) codeSession(s *loginSession) (any, error) {
	id, err := h.newSession(s)
	if err != nil {
		return nil, errCode("busy", "too many logins in progress")
	}
	status := "code_required"
	if s.kind == "tfa" {
		status = "tfa_required"
	}
	return map[string]any{"status": status, "session": id, "sms": !strings.Contains(s.account, "@")}, nil
}

// actionCloudVerify completes a login with the code.
func (h *handler) actionCloudVerify(ctx context.Context, payload []byte) (any, error) {
	var in struct {
		Session string `json:"session"`
		Code    string `json:"code"`
	}
	if !decodeStrict(payload, &in) || !sessionRe.MatchString(in.Session) {
		return nil, errCode("invalid_args", "payload must be an object with session and code")
	}
	code := strings.TrimSpace(in.Code)
	if !codeRe.MatchString(code) {
		return nil, errCode("invalid_code", "the code has 4 to 12 letters and digits")
	}
	s := h.session(in.Session)
	if s == nil {
		return nil, errCode("session_expired", "the login has expired, please start again")
	}
	if !h.allowLogin() {
		return nil, errCode("rate_limited", "too many login attempts, wait a few minutes")
	}
	s.mu.Lock()
	defer s.mu.Unlock() // one request per login at a time
	s.tries++
	if s.tries > maxCodeTries {
		h.dropSession(in.Session)
		return nil, errCode("session_expired", "too many wrong codes, please start again")
	}
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	api := h.api(s.region)
	var token string
	var err error
	if s.kind == "tfa" {
		token, err = api.loginWithTFA(ctx, s.tfaKey, code)
		if errors.Is(err, errCloudCSRF) {
			// The 2FA endpoint does not work (reference: the config flow falls
			// back to a code by e-mail or SMS): switch the login to a code.
			if serr := api.sendCode(ctx, s.account); serr != nil {
				return nil, cloudErr(serr)
			}
			s.kind, s.tfaKey, s.tries, s.lastSend = "code", "", 0, h.now()
			return map[string]any{"status": "code_required", "session": in.Session, "fallback": true, "sms": !strings.Contains(s.account, "@")}, nil
		}
	} else {
		token, err = api.loginWithCode(ctx, s.account, code)
		if errors.Is(err, errCodeExpired) {
			// As the reference: an expired code gets a new one at once.
			_ = api.sendCode(ctx, s.account)
		}
	}
	if err != nil {
		return nil, cloudErr(err)
	}
	h.dropSession(in.Session)
	return h.finishLogin(ctx, s.region, s.account, token)
}

// actionCloudResend asks for a new login code (at most every 30 seconds).
func (h *handler) actionCloudResend(ctx context.Context, payload []byte) (any, error) {
	var in struct {
		Session string `json:"session"`
	}
	if !decodeStrict(payload, &in) || !sessionRe.MatchString(in.Session) {
		return nil, errCode("invalid_args", "payload must be an object with session")
	}
	s := h.session(in.Session)
	if s == nil {
		return nil, errCode("session_expired", "the login has expired, please start again")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if h.now().Sub(s.lastSend) < resendEvery {
		return nil, errCode("rate_limited", "a code was sent a moment ago")
	}
	if !h.allowLogin() {
		return nil, errCode("rate_limited", "too many login attempts, wait a few minutes")
	}
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	if err := h.api(s.region).sendCode(ctx, s.account); err != nil {
		return nil, cloudErr(err)
	}
	s.kind, s.tfaKey, s.tries, s.lastSend = "code", "", 0, h.now()
	return map[string]any{"status": "code_required", "session": in.Session, "sms": !strings.Contains(s.account, "@")}, nil
}

// actionCloudToken takes an access token the user pasted (for accounts where
// the login does not work), checks it with the cloud and stores it.
func (h *handler) actionCloudToken(ctx context.Context, payload []byte) (any, error) {
	var in struct {
		Region string `json:"region"`
		Token  string `json:"token"`
	}
	if !decodeStrict(payload, &in) {
		return nil, errCode("invalid_args", "payload must be an object with region and token")
	}
	region := in.Region
	if region == "" {
		region = regionWorld
	}
	token := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(in.Token), "Bearer "))
	in.Token = ""
	if !validRegion(region) || !validToken(token) {
		return nil, errCode("invalid_token", "the token has an invalid form")
	}
	if !h.allowLogin() {
		return nil, errCode("rate_limited", "too many login attempts, wait a few minutes")
	}
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	return h.finishLogin(ctx, region, "", token)
}

// finishLogin checks the token (user ID, printer list), stores it and lets
// the waiting printers connect.
func (h *handler) finishLogin(ctx context.Context, region, account, token string) (any, error) {
	if h.dataDir == "" {
		return nil, errCode("storage_failed", "the plugin has no data directory")
	}
	api := h.api(region)
	user, exp, err := api.userID(ctx, token)
	if err != nil {
		return nil, cloudErr(err)
	}
	devs, err := api.devices(ctx, token)
	if err != nil {
		return nil, cloudErr(err)
	}
	c := storedCloud{Region: region, Token: token, UserID: user, Account: account}
	if account != "" && len(account) > 254 {
		c.Account = ""
	}
	if !exp.IsZero() {
		c.Expires = exp.UTC().Format(time.RFC3339)
	}
	c.Saved = h.now().UTC().Format(time.RFC3339)
	if err := (cloudStore{h.dataDir}).save(c); err != nil {
		h.out.Logf("warn", "saving the Bambu cloud login failed: %v", err)
		return nil, errCode("storage_failed", "saving failed")
	}
	sort.Slice(devs, func(i, j int) bool {
		return devs[i].Name < devs[j].Name || devs[i].Name == devs[j].Name && devs[i].Serial < devs[j].Serial
	})
	cl := h.cloudSt()
	cl.mu.Lock()
	cl.acct, cl.expired, cl.warned = &c, false, false
	cl.devs, cl.haveDevs, cl.devsAt, cl.lastTry = devs, true, h.now(), h.now()
	cl.sessions = map[string]*loginSession{}
	cl.bumpLocked()
	cl.mu.Unlock()
	h.out.Logf("info", "logged in to the Bambu cloud (%s)", region)
	res := h.cloudSummary()
	res["status"] = "ok"
	res["devices"] = len(devs)
	return res, nil
}

// actionCloudLogout deletes the stored login and disconnects the printers
// that are connected through the cloud.
func (h *handler) actionCloudLogout() (any, error) {
	if err := (cloudStore{h.dataDir}).remove(); err != nil {
		h.out.Logf("warn", "deleting the Bambu cloud login failed: %v", err)
		return nil, errCode("storage_failed", "deleting failed")
	}
	cl := h.cloudSt()
	cl.mu.Lock()
	cl.acct, cl.expired, cl.warned = nil, false, false
	cl.devs, cl.haveDevs = nil, false
	cl.sessions = map[string]*loginSession{}
	cl.attempts = nil
	cl.bumpLocked()
	cl.mu.Unlock()
	for _, p := range h.printers() {
		if p.snapshot().mode() != modeLocal {
			p.restart()
		}
	}
	h.out.Logf("info", "logged out of the Bambu cloud")
	return h.cloudSummary(), nil
}

type cloudDeviceView struct {
	Serial    string `json:"serial"`
	Name      string `json:"name"`
	Model     string `json:"model"`      // product name, "" if unknown
	ModelCode string `json:"model_code"` // as the cloud sends it
	Online    bool   `json:"online"`
	Added     bool   `json:"added"`
}

// actionCloudDevices lists the account's printers (cached, see cloudDevices).
func (h *handler) actionCloudDevices(ctx context.Context, payload []byte) (any, error) {
	var in struct {
		Refresh bool `json:"refresh"`
	}
	if len(payload) > 0 && !decodeStrict(payload, &in) {
		return nil, errCode("invalid_args", "payload must be an object with refresh")
	}
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	list, cached, err := h.cloudDevices(ctx, in.Refresh)
	if err != nil && !(cached && list != nil) {
		return nil, cloudErr(err)
	}
	out := []cloudDeviceView{}
	for _, d := range list {
		model := modelName(d.Model, d.Serial)
		if model == "" {
			model = d.Product
		}
		out = append(out, cloudDeviceView{Serial: d.Serial, Name: d.Name, Model: model, ModelCode: d.Model, Online: d.Online, Added: h.get(d.Serial) != nil})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Serial < out[j].Serial
	})
	return map[string]any{"printers": out, "cached": cached}, nil
}

// actionAddCloud adds a printer of the account that is reached through the
// cloud only: no access code, no address.
func (h *handler) actionAddCloud(ctx context.Context, payload []byte) (any, error) {
	var in struct {
		Serial string `json:"serial"`
		Name   string `json:"name"`
	}
	if !decodeStrict(payload, &in) {
		return nil, errCode("invalid_args", "payload must be an object with serial and optionally name")
	}
	serial, err := normalizeSerial(in.Serial)
	if err != nil {
		return nil, errCode("invalid_serial", err.Error())
	}
	if err := validName(strings.TrimSpace(in.Name)); err != nil {
		return nil, errCode("invalid_name", err.Error())
	}
	if !h.addMu.TryLock() {
		return nil, errCode("busy", "another printer is being added")
	}
	defer h.addMu.Unlock()
	if h.get(serial) != nil {
		return nil, errCode("duplicate", "this printer is already added")
	}
	h.mu.Lock()
	n := len(h.printer)
	ready := h.printer != nil && h.ctx != nil
	h.mu.Unlock()
	if !ready {
		return nil, errCode("not_ready", "the plugin is not started")
	}
	if n >= maxPrinters {
		return nil, errCode("too_many", "too many printers")
	}
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	d, err := h.cloudBound(ctx, serial)
	if err != nil {
		return nil, cloudErr(err)
	}
	name := in.Name
	if strings.TrimSpace(name) == "" {
		name = d.Name
	}
	sp, err := buildCloudSpec(serial, name, d.Model)
	if err != nil {
		sp, err = buildCloudSpec(serial, "", d.Model)
		if err != nil {
			return nil, errCode("invalid_args", err.Error())
		}
	}
	p := h.startPrinter(sp)
	if err := h.saveStore(); err != nil {
		h.mu.Lock()
		delete(h.printer, sp.Serial)
		h.mu.Unlock()
		p.stop()
		h.out.Logf("warn", "saving the printers failed: %v", err)
		return nil, errCode("storage_failed", "saving failed")
	}
	h.out.Logf("info", "added %s (%s) through the cloud", sp.Name, sp.Serial)
	return map[string]any{"serial": sp.Serial, "name": sp.Name, "model": modelName(sp.Model, sp.Serial), "mode": modeCloud}, nil
}

// actionSetMode changes how a printer is reached. Local data stays stored, so
// a printer can go back. "local" and "auto" need the data of a local
// connection; "cloud" and "auto" need a login and the printer in the account.
func (h *handler) actionSetMode(ctx context.Context, payload []byte) (any, error) {
	var in struct {
		Serial string `json:"serial"`
		Mode   string `json:"mode"`
	}
	if !decodeStrict(payload, &in) || !validMode(in.Mode) {
		return nil, errCode("invalid_args", "payload must be an object with serial and mode (local, cloud or auto)")
	}
	serial, err := normalizeSerial(in.Serial)
	if err != nil {
		return nil, errCode("invalid_serial", err.Error())
	}
	p := h.get(serial)
	if p == nil {
		return nil, errCode("not_found", "printer not found")
	}
	sp := p.snapshot()
	if in.Mode != modeCloud && !sp.hasLocal() {
		return nil, errCode("needs_local", "this printer has no local access data; add it with its access code first")
	}
	if in.Mode != modeLocal {
		ctx, cancel := context.WithTimeout(ctx, loginTimeout)
		defer cancel()
		if _, err := h.cloudBound(ctx, serial); err != nil {
			return nil, cloudErr(err)
		}
	}
	mode := in.Mode
	if mode == modeLocal {
		mode = ""
	}
	p.mu.Lock()
	p.spec.Mode = mode
	p.mu.Unlock()
	if err := h.saveStore(); err != nil {
		p.mu.Lock()
		p.spec.Mode = sp.Mode
		p.mu.Unlock()
		h.out.Logf("warn", "saving the printers failed: %v", err)
		return nil, errCode("storage_failed", "saving failed")
	}
	p.restart()
	h.out.Logf("info", "%s: connection mode is now %s", sp.Name, in.Mode)
	return map[string]any{"serial": serial, "mode": in.Mode}, nil
}
