package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *testClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type cloudEnv struct {
	h     *handler
	sink  *fakeSink
	f     *fakeCloud
	dir   string
	local *fakeLink
	clock *testClock
}

// newCloudEnv starts a handler with the given stored printers, a fake cloud
// (HTTP) and a fake local link. The cloud broker is not set: tests that need
// it set h.cloudLink through the opts function.
func newCloudEnv(t *testing.T, specs []spec, opts func(*handler, *cloudEnv)) *cloudEnv {
	t.Helper()
	e := &cloudEnv{f: newFakeCloud(t), dir: t.TempDir(), local: &fakeLink{}, sink: newSink(), clock: &testClock{t: time.Now()}}
	if len(specs) > 0 {
		if err := (store{e.dir}).save(specs); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.h = &handler{dataDir: e.dir, link: e.local, locale: "de", backoffBase: time.Millisecond, cmdRefresh: 10 * time.Millisecond,
		probeWait: 50 * time.Millisecond, localRetry: 20 * time.Millisecond,
		scan:       func(context.Context, time.Duration) []found { return nil },
		cloudAPIFn: func(string) *cloudAPI { return e.f.api() }, nowFn: e.clock.now}
	if opts != nil {
		opts(e.h, e)
	}
	if err := e.h.start(ctx, e.sink, nil); err != nil {
		t.Fatal(err)
	}
	return e
}

// newCloudEnvIn starts another handler on an existing data directory.
func newCloudEnvIn(t *testing.T, dir string, f *fakeCloud) *cloudEnv {
	t.Helper()
	e := &cloudEnv{f: f, dir: dir, local: &fakeLink{}, sink: newSink(), clock: &testClock{t: time.Now()}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.h = &handler{dataDir: dir, link: e.local, locale: "de", backoffBase: time.Millisecond,
		scan: func(context.Context, time.Duration) []found { return nil }, cloudAPIFn: func(string) *cloudAPI { return f.api() }, nowFn: e.clock.now}
	if err := e.h.start(ctx, e.sink, nil); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *cloudEnv) login(t *testing.T) {
	t.Helper()
	if _, err := act(t, e.h, "cloud_login", map[string]any{"region": "world", "email": cloudEmail, "password": cloudPassword}); err != nil {
		t.Fatal(err)
	}
}

// noSecrets fails if a secret shows up in anything the plugin shows, logs or reports.
func (e *cloudEnv) noSecrets(t *testing.T, results ...any) {
	t.Helper()
	all := e.sink.allLogs() + e.sink.allStates()
	for _, r := range results {
		b, _ := json.Marshal(r)
		all += string(b)
	}
	for _, secret := range []string{cloudPassword, e.f.token, "SECRETCODE"} {
		if strings.Contains(all, secret) {
			t.Errorf("a secret (%d chars) shows up in logs, states or results", len(secret))
		}
	}
}

func TestCloudLoginDirectStoresOnlyTheToken(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	res, err := act(t, e.h, "cloud_login", map[string]any{"region": "world", "email": cloudEmail, "password": cloudPassword})
	if err != nil {
		t.Fatal(err)
	}
	if res["status"] != "ok" || res["logged_in"] != true || res["devices"].(float64) != 2 || res["account"] != cloudEmail {
		t.Errorf("result = %v", res)
	}
	path := filepath.Join(e.dir, cloudFile)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("cloud.json: %v %v", err, info)
	}
	raw, _ := os.ReadFile(path)
	var c storedCloud
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	if c.Token != e.f.token || c.UserID != cloudUser || c.Region != "world" || c.Expires == "" {
		t.Errorf("stored = %+v", c)
	}
	if strings.Contains(string(raw), cloudPassword) {
		t.Error("the password is stored")
	}
	// The password went over the wire once, to the login endpoint.
	if e.f.count("POST /v1/user-service/user/login") != 1 {
		t.Error("expected one login request")
	}
	st, _ := act(t, e.h, "cloud_status", map[string]any{})
	e.noSecrets(t, res, st)
	// A restart finds the login again.
	e2 := newCloudEnvIn(t, e.dir, e.f)
	if s, _ := act(t, e2.h, "cloud_status", map[string]any{}); s["logged_in"] != true || s["expired"] != false {
		t.Errorf("after restart: %v", s)
	}
}

func TestCloudLoginWrongPasswordStoresNothing(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	_, err := act(t, e.h, "cloud_login", map[string]any{"email": cloudEmail, "password": "wrong"})
	if codeOf(err) != "incorrect_password" {
		t.Fatalf("err = %v", err)
	}
	if _, serr := os.Stat(filepath.Join(e.dir, cloudFile)); serr == nil {
		t.Error("something was stored")
	}
	if strings.Contains(err.Error(), "wrong") {
		t.Error("error holds the password")
	}
	e.noSecrets(t)
}

func TestCloudLoginWithEmailCode(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	e.f.loginType = "verifyCode"
	res, err := act(t, e.h, "cloud_login", map[string]any{"email": cloudEmail, "password": cloudPassword})
	if err != nil || res["status"] != "code_required" {
		t.Fatalf("login = %v, %v", res, err)
	}
	sid := res["session"].(string)
	if _, err := act(t, e.h, "cloud_verify", map[string]any{"session": sid, "code": "000000"}); codeOf(err) != "code_incorrect" {
		t.Fatalf("wrong code: %v", err)
	}
	// The cloud does not need to be asked for the code first (the reference
	// does not); "send a new code" works, but only after a pause.
	if _, err := act(t, e.h, "cloud_resend", map[string]any{"session": sid}); err != nil {
		t.Fatalf("resend: %v", err)
	}
	if _, err := act(t, e.h, "cloud_resend", map[string]any{"session": sid}); codeOf(err) != "rate_limited" {
		t.Fatalf("second resend at once: %v", err)
	}
	e.clock.add(time.Minute)
	if _, err := act(t, e.h, "cloud_resend", map[string]any{"session": sid}); err != nil {
		t.Fatalf("resend: %v", err)
	}
	if e.f.sentCodes != 2 {
		t.Errorf("sent codes = %d", e.f.sentCodes)
	}
	res, err = act(t, e.h, "cloud_verify", map[string]any{"session": sid, "code": " 123456 "})
	if err != nil || res["status"] != "ok" {
		t.Fatalf("verify = %v, %v", res, err)
	}
	// The session is used up.
	if _, err := act(t, e.h, "cloud_verify", map[string]any{"session": sid, "code": "123456"}); codeOf(err) != "session_expired" {
		t.Errorf("reused session: %v", err)
	}
	e.noSecrets(t, res)
}

func TestCloudLoginExpiredCodeRequestsANewOne(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	e.f.loginType = "verifyCode"
	res, _ := act(t, e.h, "cloud_login", map[string]any{"email": cloudEmail, "password": cloudPassword})
	e.f.codeResult = 1
	_, err := act(t, e.h, "cloud_verify", map[string]any{"session": res["session"], "code": "123456"})
	if codeOf(err) != "code_expired" || e.f.sentCodes != 1 {
		t.Errorf("err = %v, sent %d", err, e.f.sentCodes)
	}
}

func TestCloudLoginWithoutPasswordSendsACode(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	res, err := act(t, e.h, "cloud_login", map[string]any{"email": cloudEmail, "password": ""})
	if err != nil || res["status"] != "code_required" || e.f.sentCodes != 1 {
		t.Fatalf("login = %v, %v, sent %d", res, err, e.f.sentCodes)
	}
	if res, err = act(t, e.h, "cloud_verify", map[string]any{"session": res["session"], "code": "123456"}); err != nil || res["status"] != "ok" {
		t.Fatalf("verify = %v, %v", res, err)
	}
}

func TestCloudLoginWith2FA(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	e.f.loginType = "tfa"
	res, err := act(t, e.h, "cloud_login", map[string]any{"email": cloudEmail, "password": cloudPassword})
	if err != nil || res["status"] != "tfa_required" {
		t.Fatalf("login = %v, %v", res, err)
	}
	sid := res["session"]
	if _, err := act(t, e.h, "cloud_verify", map[string]any{"session": sid, "code": "999999"}); codeOf(err) != "code_incorrect" {
		t.Fatalf("wrong 2FA: %v", err)
	}
	if res, err = act(t, e.h, "cloud_verify", map[string]any{"session": sid, "code": "123456"}); err != nil || res["status"] != "ok" {
		t.Fatalf("2FA = %v, %v", res, err)
	}
	e.noSecrets(t, res)
}

func TestCloudLogin2FAFallsBackToACodeWithoutCSRF(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	e.f.loginType, e.f.tfaCookie = "tfa", false
	res, _ := act(t, e.h, "cloud_login", map[string]any{"email": cloudEmail, "password": cloudPassword})
	res, err := act(t, e.h, "cloud_verify", map[string]any{"session": res["session"], "code": "123456"})
	if err != nil || res["status"] != "code_required" || res["fallback"] != true || e.f.sentCodes != 1 {
		t.Fatalf("fallback = %v, %v, sent %d", res, err, e.f.sentCodes)
	}
	if res, err = act(t, e.h, "cloud_verify", map[string]any{"session": res["session"], "code": "123456"}); err != nil || res["status"] != "ok" {
		t.Fatalf("code after fallback = %v, %v", res, err)
	}
}

func TestCloudLoginTooManyWrongCodes(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	e.f.loginType = "verifyCode"
	res, _ := act(t, e.h, "cloud_login", map[string]any{"email": cloudEmail, "password": cloudPassword})
	var last error
	for i := 0; i < maxCodeTries+1; i++ {
		e.clock.add(loginWindow) // the rate limit is not what ends this
		_, last = act(t, e.h, "cloud_verify", map[string]any{"session": res["session"], "code": "000000"})
	}
	if codeOf(last) != "session_expired" {
		t.Errorf("after %d wrong codes: %v", maxCodeTries+1, last)
	}
}

func TestCloudLoginRateLimit(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	var last error
	for i := 0; i < maxLoginAttempts+1; i++ {
		_, last = act(t, e.h, "cloud_login", map[string]any{"email": cloudEmail, "password": "wrong"})
	}
	if codeOf(last) != "rate_limited" {
		t.Fatalf("attempt %d: %v", maxLoginAttempts+1, last)
	}
	if n := e.f.count("POST /v1/user-service/user/login"); n != maxLoginAttempts {
		t.Errorf("%d requests reached the cloud", n)
	}
	e.clock.add(loginWindow + time.Second)
	if _, err := act(t, e.h, "cloud_login", map[string]any{"email": cloudEmail, "password": cloudPassword}); err != nil {
		t.Errorf("after the window: %v", err)
	}
}

func TestCloudLoginValidation(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	for name, p := range map[string]any{
		"region":      map[string]any{"region": "https://evil.example", "email": cloudEmail, "password": "x"},
		"email":       map[string]any{"email": "a b@example.com", "password": "x"},
		"phone-world": map[string]any{"region": "world", "email": "+4915112345678", "password": "x"},
		"unknown":     map[string]any{"email": cloudEmail, "password": "x", "url": "http://evil"},
		"long pw":     map[string]any{"email": cloudEmail, "password": strings.Repeat("x", 300)},
		"not object":  "x",
	} {
		if _, err := act(t, e.h, "cloud_login", p); codeOf(err) != "invalid_args" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if e.f.count("") != 0 {
		t.Error("an invalid request reached the cloud")
	}
	if _, err := act(t, e.h, "cloud_verify", map[string]any{"session": "nope", "code": "123456"}); codeOf(err) != "invalid_args" {
		t.Errorf("bad session id: %v", err)
	}
	if _, err := act(t, e.h, "cloud_verify", map[string]any{"session": strings.Repeat("a", 32), "code": "12"}); codeOf(err) != "invalid_code" {
		t.Errorf("bad code: %v", err)
	}
	if _, err := act(t, e.h, "cloud_verify", map[string]any{"session": strings.Repeat("a", 32), "code": "123456"}); codeOf(err) != "session_expired" {
		t.Errorf("unknown session: %v", err)
	}
}

func TestCloudSessionExpires(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	e.f.loginType = "verifyCode"
	res, _ := act(t, e.h, "cloud_login", map[string]any{"email": cloudEmail, "password": cloudPassword})
	e.clock.add(sessionTTL + time.Second)
	if _, err := act(t, e.h, "cloud_verify", map[string]any{"session": res["session"], "code": "123456"}); codeOf(err) != "session_expired" {
		t.Errorf("err = %v", err)
	}
}

func TestCloudTokenPaste(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	if _, err := act(t, e.h, "cloud_token", map[string]any{"region": "world", "token": "not a token"}); codeOf(err) != "invalid_token" {
		t.Errorf("garbage: %v", err)
	}
	e.f.tokenOK = "something-else-entirely-0123456789"
	_, err := act(t, e.h, "cloud_token", map[string]any{"region": "world", "token": e.f.token})
	if codeOf(err) != "cloud_auth_failed" {
		t.Errorf("rejected: %v", err)
	}
	if _, serr := os.Stat(filepath.Join(e.dir, cloudFile)); serr == nil {
		t.Error("a rejected token was stored")
	}
	e.f.tokenOK = e.f.token
	res, err := act(t, e.h, "cloud_token", map[string]any{"region": "world", "token": "Bearer " + e.f.token + "\n"})
	if err != nil || res["status"] != "ok" || res["logged_in"] != true {
		t.Fatalf("paste = %v, %v", res, err)
	}
	e.noSecrets(t, res)
}

func TestCloudLogoutDeletesEverything(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	e.login(t)
	if _, err := act(t, e.h, "cloud_logout", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.dir, cloudFile)); err == nil {
		t.Error("cloud.json is still there")
	}
	st, _ := act(t, e.h, "cloud_status", map[string]any{})
	if st["logged_in"] != false {
		t.Errorf("status = %v", st)
	}
	if _, err := act(t, e.h, "cloud_devices", map[string]any{}); codeOf(err) != "cloud_required" {
		t.Errorf("devices after logout: %v", err)
	}
}

func TestCloudDevicesAreCachedAndThrottled(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	e.login(t) // fills the cache
	bind := "GET /v1/iot-service/api/user/bind"
	if n := e.f.count(bind); n != 1 {
		t.Fatalf("after login: %d list requests", n)
	}
	res, err := act(t, e.h, "cloud_devices", map[string]any{})
	if err != nil || res["cached"] != true {
		t.Fatalf("devices = %v, %v", res, err)
	}
	list := res["printers"].([]any)
	if len(list) != 2 || list[0].(map[string]any)["name"] != "KücheA1" || list[1].(map[string]any)["model"] != "P1S" {
		t.Errorf("list (sorted by name) = %v", list)
	}
	for _, p := range list {
		if strings.Contains(sprintf("%v", p), "SECRETCODE") {
			t.Error("access code in the list")
		}
	}
	_, _ = act(t, e.h, "cloud_devices", map[string]any{"refresh": true}) // too soon: from cache
	if n := e.f.count(bind); n != 1 {
		t.Errorf("a forced refresh within %v asked the cloud (%d requests)", deviceMinGap, n)
	}
	e.clock.add(deviceMinGap + time.Second)
	res, _ = act(t, e.h, "cloud_devices", map[string]any{"refresh": true})
	if n := e.f.count(bind); n != 2 || res["cached"] != false {
		t.Errorf("refresh after the gap: %d requests, %v", n, res["cached"])
	}
	e.clock.add(deviceCacheTTL + time.Second)
	_, _ = act(t, e.h, "cloud_devices", map[string]any{})
	if n := e.f.count(bind); n != 3 {
		t.Errorf("after the cache expired: %d requests", n)
	}
}

func TestCloudDevicesRejectedTokenMarksLoginExpired(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	e.login(t)
	e.f.tokenOK = "revoked-now-0123456789012345"
	e.clock.add(deviceCacheTTL + time.Second)
	res, err := act(t, e.h, "cloud_devices", map[string]any{})
	if err != nil && res != nil {
		t.Fatal("both")
	}
	st, _ := act(t, e.h, "cloud_status", map[string]any{})
	if st["expired"] != true {
		t.Errorf("status = %v", st)
	}
	if _, err := e.h.cloudCreds(); err != errCloudAuth {
		t.Errorf("creds: %v", err)
	}
}

func TestExpiredByDateFromTheToken(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	e.login(t)
	e.clock.add(100 * 24 * time.Hour) // the token's exp is 90 days out
	if _, err := e.h.cloudCreds(); err != errCloudAuth {
		t.Errorf("creds after the expiry date: %v", err)
	}
	if st, _ := act(t, e.h, "cloud_status", map[string]any{}); st["expired"] != true {
		t.Errorf("status = %v", st)
	}
}

func TestAddCloudPrinter(t *testing.T) {
	e := newCloudEnv(t, nil, nil)
	if _, err := act(t, e.h, "add_cloud", map[string]any{"serial": cloudDev}); codeOf(err) != "cloud_required" {
		t.Fatalf("without login: %v", err)
	}
	e.login(t)
	if _, err := act(t, e.h, "add_cloud", map[string]any{"serial": "00X00A000000000"}); codeOf(err) != "not_in_cloud" {
		t.Errorf("foreign serial: %v", err)
	}
	res, err := act(t, e.h, "add_cloud", map[string]any{"serial": strings.ToLower(cloudDev)})
	if err != nil {
		t.Fatal(err)
	}
	if res["name"] != "Werkstatt P1S" || res["mode"] != "cloud" || res["model"] != "P1S" {
		t.Errorf("result = %v", res)
	}
	if _, err := act(t, e.h, "add_cloud", map[string]any{"serial": cloudDev}); codeOf(err) != "duplicate" {
		t.Errorf("twice: %v", err)
	}
	// Stored without any secret; the device exists, unavailable until connected.
	raw, _ := os.ReadFile(filepath.Join(e.dir, storeFile))
	for _, secret := range []string{"SECRETCODE", e.f.token} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("printers.json holds %q", secret)
		}
	}
	if regexp.MustCompile(`"access_code": "[^"]`).Match(raw) {
		t.Errorf("printers.json holds an access code: %s", raw)
	}
	if !strings.Contains(string(raw), `"mode": "cloud"`) {
		t.Errorf("printers.json = %s", raw)
	}
	if _, ok := e.sink.device("bambu-" + strings.ToLower(cloudDev)); !ok {
		t.Error("no device")
	}
	list, _ := act(t, e.h, "list", map[string]any{})
	p := list["printers"].([]any)[0].(map[string]any)
	if p["mode"] != "cloud" || p["has_local"] != false || p["host"] != "" {
		t.Errorf("list entry = %v", p)
	}
	// A restart loads it again.
	e2 := newCloudEnvIn(t, e.dir, e.f)
	if p := e2.h.get(cloudDev); p == nil || p.snapshot().mode() != modeCloud {
		t.Error("the cloud printer did not survive a restart")
	}
}

func TestSetModeNeedsWhatTheModeNeeds(t *testing.T) {
	other := testSpec()
	other.Serial = "01S00C999999999" // not bound to the fake account
	e := newCloudEnv(t, []spec{other}, nil)
	testSerial := other.Serial
	if _, err := act(t, e.h, "set_mode", map[string]any{"serial": testSerial, "mode": "cloud"}); codeOf(err) != "cloud_required" {
		t.Errorf("cloud without login: %v", err)
	}
	if _, err := act(t, e.h, "set_mode", map[string]any{"serial": testSerial, "mode": "weird"}); codeOf(err) != "invalid_args" {
		t.Errorf("weird mode: %v", err)
	}
	e.login(t)
	if _, err := act(t, e.h, "set_mode", map[string]any{"serial": testSerial, "mode": "auto"}); codeOf(err) != "not_in_cloud" {
		t.Errorf("printer not in the account: %v", err)
	}
	// A cloud printer has no local data: local and auto are refused.
	if _, err := act(t, e.h, "add_cloud", map[string]any{"serial": cloudDev}); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"local", "auto"} {
		if _, err := act(t, e.h, "set_mode", map[string]any{"serial": cloudDev, "mode": m}); codeOf(err) != "needs_local" {
			t.Errorf("%s without local data: %v", m, err)
		}
	}
	if _, err := act(t, e.h, "set_mode", map[string]any{"serial": "00X00A000000000", "mode": "cloud"}); codeOf(err) != "not_found" {
		t.Errorf("unknown printer: %v", err)
	}
}

func TestSetModeKeepsTheLocalDataAndTheDevice(t *testing.T) {
	sp := testSpec()
	sp.Serial = cloudDev
	e := newCloudEnv(t, []spec{sp}, nil)
	e.login(t)
	for _, m := range []string{"cloud", "auto", "local"} {
		res, err := act(t, e.h, "set_mode", map[string]any{"serial": cloudDev, "mode": m})
		if err != nil || res["mode"] != m {
			t.Fatalf("%s: %v %v", m, res, err)
		}
		if got := e.h.get(cloudDev).snapshot(); got.AccessCode != testCode || got.Host == "" || got.Fingerprint == "" {
			t.Errorf("local data lost in %s: %+v", m, got)
		}
	}
	if len(e.sink.removes) != 0 {
		t.Errorf("the device was removed: %v", e.sink.removes)
	}
	// Back to local: the file looks as old files do (no mode key).
	raw, _ := os.ReadFile(filepath.Join(e.dir, storeFile))
	if strings.Contains(string(raw), `"mode"`) {
		t.Errorf("printers.json = %s", raw)
	}
}

func TestOldPrintersFileStaysReadable(t *testing.T) {
	dir := t.TempDir()
	old := `{"printers":[{"serial":"` + testSerial + `","name":"Werkstatt","host":"192.168.1.40","access_code":"` + testCode + `","fingerprint":"` + testFP + `","model":"C12"}]}`
	if err := os.WriteFile(filepath.Join(dir, storeFile), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	specs, skipped, err := store{dir}.load()
	if err != nil || len(skipped) != 0 || len(specs) != 1 || specs[0].mode() != modeLocal || !specs[0].hasLocal() {
		t.Fatalf("specs = %+v, skipped %v, err %v", specs, skipped, err)
	}
	// Broken modes and records are skipped, not guessed.
	bad := `{"printers":[{"serial":"` + testSerial + `","mode":"warp","host":"192.168.1.40","access_code":"` + testCode + `","fingerprint":"` + testFP + `"},
	{"serial":"01P00A123456780","mode":"auto"},{"serial":"01P00A123456781","mode":"cloud"}]}`
	_ = os.WriteFile(filepath.Join(dir, storeFile), []byte(bad), 0o600)
	specs, skipped, _ = store{dir}.load()
	if len(specs) != 1 || specs[0].Serial != "01P00A123456781" || len(skipped) != 2 {
		t.Errorf("specs = %+v, skipped %v", specs, skipped)
	}
}

func TestAddLocalWithAutoNeedsTheCloud(t *testing.T) {
	c := &fakeConn{}
	e := newCloudEnv(t, nil, func(h *handler, e *cloudEnv) { e.local.results = []dialResult{{conn: c, fp: testFP}} })
	payload := map[string]any{"serial": cloudDev, "host": "192.168.1.40", "access_code": testCode, "mode": "auto"}
	if _, err := act(t, e.h, "add", payload); codeOf(err) != "cloud_required" {
		t.Fatalf("auto without login: %v", err)
	}
	e.login(t)
	payload["mode"] = "cloud"
	if _, err := act(t, e.h, "add", payload); codeOf(err) != "invalid_args" {
		t.Errorf("add with mode cloud: %v", err)
	}
	payload["mode"] = "auto"
	if _, err := act(t, e.h, "add", payload); err != nil {
		t.Fatal(err)
	}
	if p := e.h.get(cloudDev); p == nil || p.snapshot().mode() != modeAuto {
		t.Error("not added as auto")
	}
	raw, _ := os.ReadFile(filepath.Join(e.dir, storeFile))
	if !strings.Contains(string(raw), `"mode": "auto"`) {
		t.Errorf("printers.json = %s", raw)
	}
}

func TestStatusHasCloudAndNoToken(t *testing.T) {
	e := newCloudEnv(t, []spec{testSpec()}, nil)
	e.login(t)
	st, _ := act(t, e.h, "status", map[string]any{})
	ls, _ := act(t, e.h, "list", map[string]any{})
	if st["cloud"].(map[string]any)["logged_in"] != true {
		t.Errorf("status = %v", st)
	}
	e.noSecrets(t, st, ls)
}

// A printer added through the cloud only gets its local access with the
// normal "add": same device and name, automatic mode, and only then a
// second "add" is a duplicate.
func TestAddGivesCloudPrinterLocalAccess(t *testing.T) {
	c := &fakeConn{}
	e := newCloudEnv(t, nil, func(h *handler, e *cloudEnv) { e.local.results = []dialResult{{conn: c, fp: testFP}} })
	e.login(t)
	if _, err := act(t, e.h, "add_cloud", map[string]any{"serial": cloudDev}); err != nil {
		t.Fatal(err)
	}
	before := e.h.get(cloudDev)
	if before.snapshot().hasLocal() {
		t.Fatal("cloud printer already has local access")
	}
	res, err := act(t, e.h, "add", map[string]any{"serial": cloudDev, "host": "192.168.1.40", "access_code": testCode, "name": "Anderer Name"})
	if err != nil {
		t.Fatal(err)
	}
	if res["upgraded"] != true || res["name"] != "Werkstatt P1S" || res["fingerprint"] != testFP {
		t.Errorf("result = %v", res)
	}
	p := e.h.get(cloudDev)
	sp := p.snapshot()
	if p != before || !sp.hasLocal() || sp.Host != "192.168.1.40" || sp.Fingerprint != testFP || sp.mode() != modeAuto || sp.Name != "Werkstatt P1S" {
		t.Errorf("spec after the upgrade: host %q mode %q name %q local %v same %v", sp.Host, sp.mode(), sp.Name, sp.hasLocal(), p == before)
	}
	raw, _ := os.ReadFile(filepath.Join(e.dir, storeFile))
	if !strings.Contains(string(raw), `"mode": "auto"`) || !strings.Contains(string(raw), `"host": "192.168.1.40"`) {
		t.Errorf("printers.json = %s", raw)
	}
	if _, err := act(t, e.h, "add", map[string]any{"serial": cloudDev, "host": "192.168.1.40", "access_code": testCode}); codeOf(err) != "duplicate" {
		t.Errorf("second add: %v", err)
	}
}
