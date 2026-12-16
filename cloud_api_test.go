package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func bg() context.Context { return context.Background() }

func TestRegionsAreFixedHttpsHosts(t *testing.T) {
	want := map[string][3]string{
		regionWorld: {"https://api.bambulab.com", "https://bambulab.com", "us.mqtt.bambulab.com:8883"},
		regionChina: {"https://api.bambulab.cn", "https://bambulab.cn", "cn.mqtt.bambulab.com:8883"},
	}
	if len(cloudRegions) != 2 {
		t.Fatalf("regions: %v", cloudRegions)
	}
	for name, w := range want {
		r := cloudRegions[name]
		if r.api != w[0] || r.web != w[1] || r.mqtt != w[2] {
			t.Errorf("%s: %+v", name, r)
		}
		a := newCloudAPI(name)
		if a.apiBase != w[0] || a.webBase != w[1] {
			t.Errorf("%s: api bases %q %q", name, a.apiBase, a.webBase)
		}
	}
	if validRegion("https://evil.example") || validRegion("") {
		t.Error("a free host must not be a region")
	}
	if newCloudAPI("../x").apiBase != cloudRegions[regionWorld].api {
		t.Error("unknown region must fall back to a fixed one")
	}
}

func TestLoginDirect(t *testing.T) {
	f := newFakeCloud(t)
	out, err := f.api().login(bg(), cloudEmail, cloudPassword)
	if err != nil || out.token != f.token || out.needs != "" {
		t.Fatalf("login = %+v, %v", out, err)
	}
	user, exp := tokenInfo(out.token)
	if user != cloudUser || exp.Before(time.Now()) {
		t.Errorf("tokenInfo = %q %v", user, exp)
	}
}

func TestLoginWrongPassword(t *testing.T) {
	f := newFakeCloud(t)
	_, err := f.api().login(bg(), cloudEmail, "nope")
	if !errors.Is(err, errBadPassword) || cloudCode(err) != "incorrect_password" {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "nope") {
		t.Error("the error holds the password")
	}
}

func TestLoginWithEmailCode(t *testing.T) {
	f := newFakeCloud(t)
	f.loginType = "verifyCode"
	a := f.api()
	out, err := a.login(bg(), cloudEmail, cloudPassword)
	if err != nil || out.needs != "code" || out.token != "" {
		t.Fatalf("login = %+v, %v", out, err)
	}
	if err := a.sendCode(bg(), cloudEmail); err != nil || f.sentCodes != 1 {
		t.Fatalf("sendCode: %v, %d", err, f.sentCodes)
	}
	if tok, err := a.loginWithCode(bg(), cloudEmail, "123456"); err != nil || tok != f.token {
		t.Fatalf("code login = %q, %v", tok, err)
	}
	if _, err := a.loginWithCode(bg(), cloudEmail, "000000"); !errors.Is(err, errCodeIncorrect) {
		t.Errorf("wrong code: %v", err)
	}
	f.codeResult = 1
	if _, err := a.loginWithCode(bg(), cloudEmail, "123456"); !errors.Is(err, errCodeExpired) {
		t.Errorf("expired code: %v", err)
	}
}

func TestLoginWith2FA(t *testing.T) {
	f := newFakeCloud(t)
	f.loginType = "tfa"
	a := f.api()
	out, err := a.login(bg(), cloudEmail, cloudPassword)
	if err != nil || out.needs != "tfa" || out.tfaKey != "tfa-key-123" {
		t.Fatalf("login = %+v, %v", out, err)
	}
	if tok, err := a.loginWithTFA(bg(), out.tfaKey, "123456"); err != nil || tok != f.token {
		t.Fatalf("2FA = %q, %v", tok, err)
	}
	if _, err := a.loginWithTFA(bg(), out.tfaKey, "999999"); !errors.Is(err, errCodeIncorrect) {
		t.Errorf("wrong 2FA code: %v", err)
	}
	f.tfaCookie = false
	if _, err := a.loginWithTFA(bg(), out.tfaKey, "123456"); !errors.Is(err, errCloudCSRF) {
		t.Errorf("no CSRF cookie: %v", err)
	}
}

func TestLoginUnknownTypeAndBadReplies(t *testing.T) {
	f := newFakeCloud(t)
	f.loginType = "weird"
	if _, err := f.api().login(bg(), cloudEmail, cloudPassword); cloudCode(err) != "cloud_invalid_reply" {
		t.Errorf("unknown login type: %v", err)
	}
}

func TestDevices(t *testing.T) {
	f := newFakeCloud(t)
	devs, err := f.api().devices(bg(), f.token)
	if err != nil {
		t.Fatal(err)
	}
	if len(devs) != 2 { // the entry with an invalid serial is dropped
		t.Fatalf("devices = %+v", devs)
	}
	d := devs[0]
	if d.Serial != cloudDev || d.Name != "Werkstatt P1S" || d.Model != "C12" || !d.Online {
		t.Errorf("device = %+v", d)
	}
	if devs[1].Name != "KücheA1" { // the control character is gone
		t.Errorf("name = %q", devs[1].Name)
	}
	// The access code of a printer is never read.
	for _, d := range devs {
		if strings.Contains(sprintf("%+v", d), "SECRETCODE") {
			t.Error("access code leaked into the device")
		}
	}
}

func TestDevicesRejectedToken(t *testing.T) {
	f := newFakeCloud(t)
	f.tokenOK = "another-token-that-is-valid-xxxx"
	_, err := f.api().devices(bg(), f.token)
	if !errors.Is(err, errTokenRejected) || cloudCode(err) != "cloud_auth_failed" {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), f.token) {
		t.Error("error holds the token")
	}
}

func TestCloudflareBlockRedirectAndSize(t *testing.T) {
	f := newFakeCloud(t)
	f.blocked = true
	if _, err := f.api().login(bg(), cloudEmail, cloudPassword); cloudCode(err) != "cloud_blocked" {
		t.Errorf("blocked: %v", err)
	}
	f.blocked, f.redirect = false, true
	if _, err := f.api().devices(bg(), f.token); !errors.Is(err, errCloudRedirect) {
		t.Errorf("redirect: %v", err)
	}
	f.redirect, f.oversize = false, true
	if _, err := f.api().devices(bg(), f.token); !errors.Is(err, errCloudTooLarge) {
		t.Errorf("oversize: %v", err)
	}
}

func TestTimeoutAndCancel(t *testing.T) {
	f := newFakeCloud(t)
	ctx, cancel := context.WithCancel(bg())
	cancel()
	if _, err := f.api().devices(ctx, f.token); cloudCode(err) != "cancelled" {
		t.Errorf("cancelled: %v", err)
	}
	a := f.api()
	a.apiBase = "http://127.0.0.1:1" // nothing listens
	if _, err := a.devices(bg(), f.token); cloudCode(err) != "cloud_unreachable" {
		t.Errorf("unreachable: %v", err)
	}
}

func TestUserIDFromPreferenceForOpaqueToken(t *testing.T) {
	f := newFakeCloud(t)
	f.token, f.tokenOK = "opaque-token-without-dots-0123456789", "opaque-token-without-dots-0123456789"
	user, exp, err := f.api().userID(bg(), f.token)
	if err != nil || user != "u_777" || !exp.IsZero() {
		t.Errorf("userID = %q %v %v", user, exp, err)
	}
}

func TestTokenValidation(t *testing.T) {
	for _, bad := range []string{"", "short", strings.Repeat("a", maxTokenLen+1), "has space in it 0123456789", "bad;chars;0123456789012345"} {
		if validToken(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
	if !validToken(jwt(cloudUser, time.Now())) {
		t.Error("a JWT is rejected")
	}
	if u, _ := tokenInfo("a.b.c"); u != "" {
		t.Error("garbage payload gave a user")
	}
	if u, _ := tokenInfo(jwt("u_1/../x", time.Now())); u != "" {
		t.Error("odd user name accepted")
	}
}
