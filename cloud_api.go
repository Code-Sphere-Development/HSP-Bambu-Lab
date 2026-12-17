package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The HTTP side of the Bambu cloud: log in, get the bound printers. There is
// no official documentation; endpoints, fields and the login sequence follow
// the public MIT-licensed sources of greghesp/ha-bambulab
// (custom_components/bambu_lab/pybambu: bambu_cloud.py, const.py).
//
// Hosts are fixed per region in the code. Nothing the user or the cloud
// sends selects a host (no SSRF), redirects are not followed, replies are
// limited in size and time.

// pluginVersion is the version in plugin/plugin.yaml (a test keeps them equal).
const pluginVersion = "0.4.2"

const (
	regionWorld = "world"
	regionChina = "china"

	maxCloudReply   = 1 << 20 // bytes of an HTTP reply that are read
	cloudHTTPTimout = 15 * time.Second
	maxCloudDevices = 64
	maxTokenLen     = 4096
)

type cloudRegion struct {
	api  string // REST API host (BAMBU_URL "api.bambulab.com")
	web  string // website host: the 2FA endpoint and the CSRF cookie live there
	sms  string // host of the SMS code request (reference: always bambulab.cn)
	mqtt string // MQTT broker, host:port
}

var cloudRegions = map[string]cloudRegion{
	// const.py BAMBU_URL; get_Url() turns ".com" into ".cn" for China.
	regionWorld: {api: "https://api.bambulab.com", web: "https://bambulab.com", sms: "https://bambulab.cn", mqtt: "us.mqtt.bambulab.com:8883"},
	// bambu_cloud.py cloud_mqtt_host: "cn.mqtt.bambulab.com" for China.
	regionChina: {api: "https://api.bambulab.cn", web: "https://bambulab.cn", sms: "https://bambulab.cn", mqtt: "cn.mqtt.bambulab.com:8883"},
}

func validRegion(r string) bool { _, ok := cloudRegions[r]; return ok }

// Failures of the cloud API that the plugin tells apart.
var (
	errCloudBlocked   = errors.New("the cloud blocked the request (Cloudflare)")
	errCloudCSRF      = errors.New("the cloud's two-factor endpoint needs a CSRF cookie")
	errCloudRate      = errors.New("the cloud refuses too many requests")
	errBadPassword    = errors.New("the password was not accepted")
	errCodeIncorrect  = errors.New("the code was not accepted")
	errCodeExpired    = errors.New("the code has expired")
	errCloudRejected  = errors.New("the cloud rejected the request")
	errTokenRejected  = errors.New("the cloud rejected the access token")
	errCloudBadReply  = errors.New("the cloud sent a reply the plugin does not understand")
	errCloudTooLarge  = errors.New("the cloud reply is too large")
	errCloudRedirect  = errors.New("the cloud redirected the request")
	errNotImplemented = errors.New("the cloud asks for a login type the plugin does not know")
)

// cloudAPI talks to one region. The bases are only changed by tests.
type cloudAPI struct {
	hc      *http.Client
	apiBase string
	webBase string
	smsBase string
}

func newCloudAPI(region string) *cloudAPI {
	r := cloudRegions[region]
	if r.api == "" {
		r = cloudRegions[regionWorld]
	}
	return &cloudAPI{
		hc: &http.Client{
			Timeout: cloudHTTPTimout,
			// A redirect could carry the token to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		apiBase: r.api, webBase: r.web, smsBase: r.sms,
	}
}

type httpResult struct {
	status  int
	body    []byte
	cookies []*http.Cookie
}

// do sends one request. headers may carry the Authorization header: neither
// it nor the body ends up in an error.
func (a *cloudAPI) do(ctx context.Context, method, url string, body any, headers map[string]string) (httpResult, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return httpResult{}, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return httpResult{}, errors.New("invalid request")
	}
	// Headers as in the reference (_get_headers), with our own client name.
	req.Header.Set("User-Agent", "HomeSphere-HSP-Bambu-Lab/"+pluginVersion)
	req.Header.Set("X-BBL-Client-Name", "HomeSphere")
	req.Header.Set("X-BBL-Client-Type", "homeautomation")
	req.Header.Set("X-BBL-Client-Version", "01.00.00.00")
	req.Header.Set("X-BBL-Language", "en-US")
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := a.hc.Do(req)
	if err != nil {
		// net/http errors name the URL, which is fixed and holds no secret;
		// still only the kind is passed on.
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return httpResult{}, err
		}
		return httpResult{}, errors.New("the cloud could not be reached")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return httpResult{}, errCloudRedirect
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCloudReply+1))
	if err != nil {
		return httpResult{}, errors.New("the cloud reply could not be read")
	}
	if len(data) > maxCloudReply {
		return httpResult{}, errCloudTooLarge
	}
	return httpResult{status: resp.StatusCode, body: data, cookies: resp.Cookies()}, nil
}

// classify turns the generic failures of bambu_cloud.py _test_response into
// errors. 400 is returned to the caller (code logins use it for answers).
func classify(r httpResult, allow400 bool) error {
	low := strings.ToLower(string(r.body))
	switch {
	case r.status == 403 && strings.Contains(low, "cloudflare"):
		return errCloudBlocked
	case r.status == 403 && strings.Contains(low, "missing_cookie"):
		return errCloudCSRF
	case r.status == 429:
		if strings.Contains(low, "cloudflare") {
			return errCloudBlocked
		}
		return errCloudRate
	case r.status == 400 && allow400:
		return nil
	case r.status >= 400:
		return &cloudStatusError{status: r.status}
	}
	return nil
}

type cloudStatusError struct{ status int }

func (e *cloudStatusError) Error() string {
	return "the cloud answered with HTTP " + strconv.Itoa(e.status)
}

// loginOutcome is the answer to the first login request.
type loginOutcome struct {
	token  string // set if the cloud handed out the token directly
	needs  string // "code" (verification code by e-mail/SMS) or "tfa"
	tfaKey string
}

var (
	tokenRe  = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]+$`)
	tfaKeyRe = regexp.MustCompile(`^[\x21-\x7e]{1,256}$`)
)

func decodeObject(b []byte) (map[string]any, error) {
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil || m == nil {
		return nil, errCloudBadReply
	}
	return m, nil
}

func validToken(t string) bool {
	return len(t) >= 20 && len(t) <= maxTokenLen && tokenRe.MatchString(t)
}

// login is the first step (bambu_cloud.py _get_authentication_token): the
// cloud answers with the access token, or asks for a code or a 2FA code. The
// password is only in this request.
func (a *cloudAPI) login(ctx context.Context, account, password string) (loginOutcome, error) {
	r, err := a.do(ctx, http.MethodPost, a.apiBase+"/v1/user-service/user/login",
		map[string]string{"account": account, "password": password, "apiError": ""}, nil)
	if err != nil {
		return loginOutcome{}, err
	}
	if err := classify(r, true); err != nil {
		return loginOutcome{}, err
	}
	if r.status == 400 {
		if strings.Contains(string(r.body), "Incorrect password") {
			return loginOutcome{}, errBadPassword
		}
		return loginOutcome{}, errCloudRejected
	}
	m, err := decodeObject(r.body)
	if err != nil {
		return loginOutcome{}, err
	}
	if tok, _ := m["accessToken"].(string); tok != "" {
		if !validToken(tok) {
			return loginOutcome{}, errCloudBadReply
		}
		return loginOutcome{token: tok}, nil
	}
	switch lt, _ := m["loginType"].(string); lt {
	case "verifyCode":
		return loginOutcome{needs: "code"}, nil
	case "tfa":
		key, _ := m["tfaKey"].(string)
		if !tfaKeyRe.MatchString(key) {
			return loginOutcome{}, errCloudBadReply
		}
		return loginOutcome{needs: "tfa", tfaKey: key}, nil
	case "":
		return loginOutcome{}, errCloudBadReply
	}
	return loginOutcome{}, errNotImplemented
}

// sendCode asks for a login code (_get_email_verification_code /
// _get_sms_verification_code). A phone number (no "@") only exists in China.
func (a *cloudAPI) sendCode(ctx context.Context, account string) error {
	url, body := a.apiBase+"/v1/user-service/user/sendemail/code", map[string]string{"email": account, "type": "codeLogin"}
	if !strings.Contains(account, "@") {
		url, body = a.smsBase+"/api/v1/user-service/user/sendsmscode", map[string]string{"phone": account, "type": "codeLogin"}
	}
	r, err := a.do(ctx, http.MethodPost, url, body, nil)
	if err != nil {
		return err
	}
	return classify(r, false)
}

// loginWithCode is _get_authentication_token_with_verification_code: the
// answer is 200 with the token, or 400 with {"code": 1} (expired) or
// {"code": 2} (wrong).
func (a *cloudAPI) loginWithCode(ctx context.Context, account, code string) (string, error) {
	r, err := a.do(ctx, http.MethodPost, a.apiBase+"/v1/user-service/user/login",
		map[string]string{"account": account, "code": code}, nil)
	if err != nil {
		return "", err
	}
	if err := classify(r, true); err != nil {
		return "", err
	}
	m, err := decodeObject(r.body)
	if err != nil {
		return "", err
	}
	if r.status == 400 {
		switch c, _ := m["code"].(float64); c {
		case 1:
			return "", errCodeExpired
		case 2:
			return "", errCodeIncorrect
		}
		return "", errCloudRejected
	}
	tok, _ := m["accessToken"].(string)
	if !validToken(tok) {
		return "", errCloudBadReply
	}
	return tok, nil
}

// loginWithTFA is _get_authentication_token_with_2fa_code: a CSRF cookie
// from the website host, then the code with the tfaKey; the token comes back
// as the cookie "token". errCloudCSRF means the endpoint does not work (the
// reference then falls back to a verification code).
func (a *cloudAPI) loginWithTFA(ctx context.Context, tfaKey, code string) (string, error) {
	r, err := a.do(ctx, http.MethodGet, a.webBase+"/api/csrf", nil, nil)
	if err != nil {
		return "", err
	}
	if err := classify(r, false); err != nil {
		if errors.Is(err, errCloudBlocked) || errors.Is(err, errCloudRate) {
			return "", err
		}
		return "", errCloudCSRF
	}
	csrf := cookieValue(r.cookies, "bbl_csrf_token")
	if r.status != http.StatusNoContent || csrf == "" || !tfaKeyRe.MatchString(csrf) {
		return "", errCloudCSRF
	}
	r, err = a.do(ctx, http.MethodPost, a.webBase+"/api/sign-in/tfa", map[string]string{"tfaKey": tfaKey, "tfaCode": code},
		map[string]string{"x-bbl-csrf-token": csrf, "Cookie": "bbl_csrf_token=" + csrf})
	if err != nil {
		return "", err
	}
	if err := classify(r, true); err != nil {
		return "", err
	}
	if r.status == 400 {
		if strings.Contains(string(r.body), "Incorrect code") {
			return "", errCodeIncorrect
		}
		return "", errCloudRejected
	}
	tok := cookieValue(r.cookies, "token")
	if !validToken(tok) {
		return "", errCloudBadReply
	}
	return tok, nil
}

func cookieValue(cs []*http.Cookie, name string) string {
	for _, c := range cs {
		if c.Name == name {
			return c.Value
		}
	}
	return ""
}

func bearer(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

// cloudDevice is a printer bound to the account (iot-service/api/user/bind).
// The reply also holds the printer's LAN access code (dev_access_code). It is
// kept in memory only, used for the automatic local setup (autolocal.go) and
// never part of an action result or a log line: the view types of the actions
// copy single fields, and String/GoString hide the code from fmt.
type cloudDevice struct {
	Serial     string
	Name       string
	Model      string // model code ("C12", "BL-P001"), "" if unknown
	Product    string // product name as the cloud calls it
	Online     bool
	AccessCode string `json:"-"` // "" if the cloud sent none or an unusable one
}

func (d cloudDevice) String() string   { return "cloudDevice(" + d.Serial + ")" }
func (d cloudDevice) GoString() string { return d.String() }

// devices is get_device_list: GET iot-service/api/user/bind. A rejected
// token (401/403 that is not a Cloudflare block) is errTokenRejected.
func (a *cloudAPI) devices(ctx context.Context, token string) ([]cloudDevice, error) {
	r, err := a.do(ctx, http.MethodGet, a.apiBase+"/v1/iot-service/api/user/bind", nil, bearer(token))
	if err != nil {
		return nil, err
	}
	if err := classify(r, false); err != nil {
		var se *cloudStatusError
		if errors.As(err, &se) && (se.status == 401 || se.status == 403) {
			return nil, errTokenRejected
		}
		return nil, err
	}
	var in struct {
		Devices []struct {
			ID      string `json:"dev_id"`
			Name    string `json:"name"`
			Online  bool   `json:"online"`
			Model   string `json:"dev_model_name"`
			Product string `json:"dev_product_name"`
			Code    string `json:"dev_access_code"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(r.body, &in); err != nil {
		return nil, errCloudBadReply
	}
	var out []cloudDevice
	seen := map[string]bool{}
	for _, d := range in.Devices {
		sn, err := normalizeSerial(d.ID)
		if err != nil || seen[sn] {
			continue
		}
		seen[sn] = true
		dev := cloudDevice{Serial: sn, Name: cleanText(d.Name, maxNameLen), Model: cleanModel(d.Model), Product: cleanText(d.Product, 32), Online: d.Online}
		if validAccessCode(d.Code) {
			dev.AccessCode = d.Code
		}
		out = append(out, dev)
		if len(out) >= maxCloudDevices {
			break
		}
	}
	return out, nil
}

// cleanText drops control characters and cuts to n characters.
func cleanText(s string, n int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, s))
	if r := []rune(s); len(r) > n {
		s = string(r[:n])
	}
	return s
}

func cleanModel(m string) string {
	m = strings.TrimSpace(m)
	if len(m) > 16 || strings.ContainsAny(m, " \t\r\n") {
		return ""
	}
	return m
}

var userIDRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// tokenInfo reads user name and expiry from the token if it is a JWT
// (_get_username_from_authentication_token). The token is not verified: it
// is only read; the cloud decides about its validity.
func tokenInfo(token string) (user string, exp time.Time) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", time.Time{}
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		if raw, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(parts[1], "=")); err != nil {
			return "", time.Time{}
		}
	}
	var c struct {
		Username string  `json:"username"`
		Exp      float64 `json:"exp"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return "", time.Time{}
	}
	if userIDRe.MatchString(c.Username) {
		user = c.Username
	}
	if c.Exp > 0 && c.Exp < 1e11 && !math.IsNaN(c.Exp) {
		exp = time.Unix(int64(c.Exp), 0).UTC()
	}
	return user, exp
}

// userID returns the MQTT user name of the account: from the token, or for a
// token that is not a JWT from the preference API ("u_<uid>").
func (a *cloudAPI) userID(ctx context.Context, token string) (string, time.Time, error) {
	user, exp := tokenInfo(token)
	if user != "" {
		return user, exp, nil
	}
	r, err := a.do(ctx, http.MethodGet, a.apiBase+"/v1/design-user-service/my/preference", nil, bearer(token))
	if err != nil {
		return "", exp, err
	}
	if err := classify(r, false); err != nil {
		var se *cloudStatusError
		if errors.As(err, &se) && (se.status == 401 || se.status == 403) {
			return "", exp, errTokenRejected
		}
		return "", exp, err
	}
	var in struct {
		UID json.Number `json:"uid"`
	}
	dec := json.NewDecoder(bytes.NewReader(r.body))
	dec.UseNumber()
	if dec.Decode(&in) != nil {
		return "", exp, errCloudBadReply
	}
	uid := in.UID.String()
	if uid == "" || len(uid) > 20 || strings.Trim(uid, "0123456789") != "" {
		return "", exp, errCloudBadReply
	}
	return "u_" + uid, exp, nil
}

// cloudCode maps an API failure to the error code the page knows.
func cloudCode(err error) string {
	var se *cloudStatusError
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errCloudBlocked):
		return "cloud_blocked"
	case errors.Is(err, errCloudRate):
		return "cloud_rate_limited"
	case errors.Is(err, errBadPassword):
		return "incorrect_password"
	case errors.Is(err, errCodeIncorrect):
		return "code_incorrect"
	case errors.Is(err, errCodeExpired):
		return "code_expired"
	case errors.Is(err, errTokenRejected):
		return "cloud_auth_failed"
	case errors.Is(err, errCloudBadReply), errors.Is(err, errCloudTooLarge), errors.Is(err, errNotImplemented), errors.Is(err, errCloudRedirect):
		return "cloud_invalid_reply"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.As(err, &se), errors.Is(err, errCloudRejected), errors.Is(err, errCloudCSRF):
		return "cloud_rejected"
	}
	return "cloud_unreachable"
}

func describeCloud(err error) string { return fmt.Sprintf("cloud: %s", cloudCode(err)) }
