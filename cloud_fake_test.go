package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeCloud is a stand-in for the Bambu cloud's HTTP side. Tests never
// contact a real server.
type fakeCloud struct {
	t  *testing.T
	ts *httptest.Server

	mu         sync.Mutex
	password   string // accepted password
	loginType  string // "" token at once, "verifyCode", "tfa"
	goodCode   string
	codeResult int    // 0 ok, 1 expired, 2 incorrect (forces the answer)
	tfaCookie  bool   // the CSRF endpoint works
	tokenOK    string // the Bearer token the cloud accepts
	token      string // handed out on a good login
	devices    string // JSON of the "devices" array
	reqs       []string
	bodies     []string
	sentCodes  int
	blocked    bool
	oversize   bool
	redirect   bool
}

func jwt(user string, exp time.Time) string {
	enc := base64.RawURLEncoding.EncodeToString
	payload, _ := json.Marshal(map[string]any{"username": user, "exp": exp.Unix()})
	return enc([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc(payload) + ".c2lnbmF0dXJlLXNpZ25hdHVyZQ"
}

const (
	cloudUser     = "u_4242"
	cloudPassword = "Hunter2-Passw0rd!"
	cloudEmail    = "maker@example.com"
	cloudDev      = "01P00A123456789"
)

func newFakeCloud(t *testing.T) *fakeCloud {
	t.Helper()
	f := &fakeCloud{t: t, password: cloudPassword, goodCode: "123456", tfaCookie: true,
		token: jwt(cloudUser, time.Now().Add(90*24*time.Hour))}
	f.tokenOK = f.token
	f.devices = `[{"dev_id":"` + cloudDev + `","name":"Werkstatt P1S","online":true,"dev_model_name":"C12","dev_product_name":"P1S","dev_access_code":"SECRETCODE","nozzle_diameter":0.4},
	 {"dev_id":"bad id!","name":"x","online":true},
	 {"dev_id":"00M00A987654321","name":"Küche\u0007A1","online":false,"dev_model_name":"N2S","dev_product_name":"A1"}]`
	f.ts = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.ts.Close)
	return f
}

func (f *fakeCloud) api() *cloudAPI {
	a := newCloudAPI(regionWorld)
	a.apiBase, a.webBase, a.smsBase = f.ts.URL, f.ts.URL, f.ts.URL
	return a
}

func (f *fakeCloud) count(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.reqs {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func (f *fakeCloud) allBodies() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.bodies, "\n")
}

func (f *fakeCloud) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.reqs = append(f.reqs, r.Method+" "+r.URL.Path)
	f.bodies = append(f.bodies, string(body))
	f.mu.Unlock()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.blocked {
		w.WriteHeader(403)
		_, _ = w.Write([]byte("<html>Attention Required! | Cloudflare</html>"))
		return
	}
	if f.redirect {
		http.Redirect(w, r, "http://127.0.0.1:1/evil", http.StatusFound)
		return
	}
	if f.oversize {
		_, _ = w.Write([]byte(strings.Repeat("x", maxCloudReply+10)))
		return
	}
	var in map[string]string
	_ = json.Unmarshal(body, &in)
	jsonOut := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	switch r.Method + " " + r.URL.Path {
	case "POST /v1/user-service/user/login":
		if c, ok := in["code"]; ok {
			switch {
			case f.codeResult == 1:
				jsonOut(400, map[string]any{"code": 1})
			case f.codeResult == 2 || c != f.goodCode:
				jsonOut(400, map[string]any{"code": 2})
			default:
				jsonOut(200, map[string]any{"accessToken": f.token})
			}
			return
		}
		if in["password"] != f.password {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"code":3,"error":"Incorrect password"}`))
			return
		}
		switch f.loginType {
		case "verifyCode":
			jsonOut(200, map[string]any{"loginType": "verifyCode", "accessToken": ""})
		case "tfa":
			jsonOut(200, map[string]any{"loginType": "tfa", "tfaKey": "tfa-key-123", "accessToken": ""})
		case "weird":
			jsonOut(200, map[string]any{"loginType": "hologram"})
		default:
			jsonOut(200, map[string]any{"accessToken": f.token})
		}
	case "POST /v1/user-service/user/sendemail/code":
		f.sentCodes++
		jsonOut(200, map[string]any{})
	case "GET /api/csrf":
		if !f.tfaCookie {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"error":"missing_cookie"}`))
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "bbl_csrf_token", Value: "csrf-value-1"})
		w.WriteHeader(204)
	case "POST /api/sign-in/tfa":
		if r.Header.Get("x-bbl-csrf-token") != "csrf-value-1" || !strings.Contains(r.Header.Get("Cookie"), "bbl_csrf_token=csrf-value-1") {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"error":"missing_cookie"}`))
			return
		}
		if in["tfaKey"] != "tfa-key-123" || in["tfaCode"] != f.goodCode {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"Incorrect code"}`))
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "token", Value: f.token})
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{}`))
	case "GET /v1/iot-service/api/user/bind":
		if r.Header.Get("Authorization") != "Bearer "+f.tokenOK {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte(fmt.Sprintf(`{"message":"success","devices":%s}`, f.devices)))
	case "GET /v1/design-user-service/my/preference":
		if r.Header.Get("Authorization") != "Bearer "+f.tokenOK {
			w.WriteHeader(401)
			return
		}
		jsonOut(200, map[string]any{"uid": 777})
	default:
		w.WriteHeader(404)
	}
}
