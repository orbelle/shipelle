package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func authStatus(t *testing.T, a *Authenticator, tok string) (Caller, int, string) {
	t.Helper()
	c, err := a.Check(request(tok))
	if err == nil {
		return c, 200, ""
	}
	var ae *AuthError
	if !errors.As(err, &ae) {
		t.Fatalf("not an AuthError: %v", err)
	}
	return c, ae.Status, ae.Reason
}

func TestClerkTokenChecks(t *testing.T) {
	t.Parallel()
	is := newIssuer(t)
	a := NewAuthenticator(is.config(), is.srv.Client())
	if c, code, why := authStatus(t, a, is.sign("k1", claims(func(c jwt.MapClaims) { c["email"] = "Dev@EXAMPLE.com" }))); code != 200 || c.Name != "dev@example.com" || c.OID != "oid-dev" || !c.Developer {
		t.Fatalf("valid: %d %s %+v", code, why, c)
	}
	if _, code, _ := authStatus(t, a, is.sign("k1", claims(func(c jwt.MapClaims) { c["client_id"] = testWebClient }))); code != 200 {
		t.Fatalf("a dashboard client token: %d", code)
	}
	if _, code, _ := authStatus(t, a, is.sign("k1", claims(func(c jwt.MapClaims) { delete(c, "client_id"); c["azp"] = testCLIClient }))); code != 200 {
		t.Fatalf("a token naming its client in azp: %d", code)
	}
	revoked := is.sign("k1", claims(func(c jwt.MapClaims) { c["jti"] = "revoked" }))
	is.mu.Lock()
	is.revoked[revoked] = true
	is.mu.Unlock()
	cases := map[string]struct {
		tok    string
		status int
		reason string
	}{
		"foreign client":   {is.sign("k1", claims(func(c jwt.MapClaims) { c["client_id"] = "another_oauth_app" })), 401, "another client"},
		"no client":        {is.sign("k1", claims(func(c jwt.MapClaims) { delete(c, "client_id") })), 401, "another client"},
		"other issuer":     {is.sign("k1", claims(func(c jwt.MapClaims) { c["iss"] = "https://other.clerk.test" })), 401, "not a Clerk access token"},
		"expired":          {is.sign("k1", claims(func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() })), 401, "expired"},
		"no expiry":        {is.sign("k1", claims(func(c jwt.MapClaims) { delete(c, "exp") })), 401, "invalid Clerk token"},
		"impersonated":     {is.sign("k1", claims(func(c jwt.MapClaims) { c["act"] = map[string]string{"sub": "user_admin"} })), 403, "impersonated"},
		"userinfo differs": {is.sign("k1", claims(func(c jwt.MapClaims) { c["userinfo_sub"] = "someone-else" })), 401, "another user"},
		"revoked":          {revoked, 401, "Clerk refused the token"},
		"unverified":       {is.sign("k1", claims(func(c jwt.MapClaims) { c["email_verified"] = false })), 403, "not verified"},
		"outsider":         {is.sign("k1", claims(outsider)), 403, "only for @example.com"},
		"lookalike":        {is.sign("k1", claims(func(c jwt.MapClaims) { c["email"] = "dev@example.com.evil.com" })), 403, "only for @example.com"},
		"no email":         {is.sign("k1", claims(func(c jwt.MapClaims) { c["email"] = "" })), 403, "no email"},
		"opaque":           {"oat_0123456789abcdef", 401, "shipelle login"},
		"unknown key":      {is.sign("k-unknown", claims(nil)), 401, "invalid Clerk token"},
	}
	for name, tc := range cases {
		if _, code, why := authStatus(t, a, tc.tok); code != tc.status || !strings.Contains(why, tc.reason) {
			t.Errorf("%s: %d %q, want %d %q", name, code, why, tc.status, tc.reason)
		}
	}
}

func TestClerkUserinfoCached(t *testing.T) {
	t.Parallel()
	is := newIssuer(t)
	a := NewAuthenticator(is.config(), is.srv.Client())
	tok := is.sign("k1", claims(nil))
	for range 3 {
		if _, code, why := authStatus(t, a, tok); code != 200 {
			t.Fatalf("%d %s", code, why)
		}
	}
	if is.userinfos != 1 {
		t.Fatalf("userinfo asked %d times for one token", is.userinfos)
	}
	a.now = func() time.Time { return time.Now().Add(6 * time.Minute) }
	if _, code, _ := authStatus(t, a, tok); code != 200 || is.userinfos != 2 {
		t.Fatalf("the cached answer outlived its window: %d %d", code, is.userinfos)
	}
}

func TestClerkNotConfigured(t *testing.T) {
	t.Parallel()
	is := newIssuer(t)
	cfg := is.config()
	cfg.ClerkIssuer = ""
	a := NewAuthenticator(cfg, is.srv.Client())
	if _, code, why := authStatus(t, a, is.sign("k1", claims(nil))); code != 503 || !strings.Contains(why, "SHIPELLE_SERVER_CLERK_ISSUER") {
		t.Fatalf("no issuer: %d %s", code, why)
	}
	s := &Server{Env: "dev", Auth: a}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	resp, body := getWith(t, srv.URL+"/v1/auth/config", marked(http.Header{}))
	if resp.StatusCode != 503 || !strings.Contains(body, "SHIPELLE_SERVER_CLERK_ISSUER") {
		t.Fatalf("auth config without Clerk: %d %s", resp.StatusCode, body)
	}
	s.SignIn = SignIn{Issuer: testIssuer, ClientID: testCLIClient}
	srv2 := httptest.NewServer(s.Handler())
	t.Cleanup(srv2.Close)
	resp, body = getWith(t, srv2.URL+"/v1/auth/config", marked(http.Header{}))
	if resp.StatusCode != 200 || body != "{\"clientId\":\""+testCLIClient+"\",\"issuer\":\""+testIssuer+"\"}\n" || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("auth config: %d %q", resp.StatusCode, body)
	}
}

func TestClerkDiscoveryFailureRetries(t *testing.T) {
	t.Parallel()
	is := newIssuer(t)
	cfg := is.config()
	broken := &http.Client{Transport: toServer{"127.0.0.1:1"}}
	a := NewAuthenticator(cfg, broken)
	if _, code, _ := authStatus(t, a, is.sign("k1", claims(nil))); code != 502 {
		t.Fatalf("discovery down: %d", code)
	}
	a.http = is.srv.Client()
	if _, code, why := authStatus(t, a, is.sign("k1", claims(nil))); code != 502 || !strings.Contains(why, "less than") {
		t.Fatalf("retried discovery within a minute: %d %s", code, why)
	}
	a.now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	if _, code, why := authStatus(t, a, is.sign("k1", claims(func(c jwt.MapClaims) { c["exp"] = time.Now().Add(5 * time.Minute).Unix() }))); code != 200 {
		t.Fatalf("discovery after the retry window: %d %s", code, why)
	}
}

func TestClerkAllowedEmailDomainSetting(t *testing.T) {
	t.Parallel()
	is := newIssuer(t)
	cfg := is.config()
	cfg.Domain = "example.org"
	a := NewAuthenticator(cfg, is.srv.Client())
	if c, code, why := authStatus(t, a, is.sign("k1", claims(func(c jwt.MapClaims) { c["email"] = "Dev@EXAMPLE.org" }))); code != 200 || c.Name != "dev@example.org" || !c.Developer {
		t.Fatalf("an @example.org user with the domain set to example.org: %d %s", code, why)
	}
	for _, email := range []string{"dev@example.com", "dev@sub.example.org", "dev@example.org.evil.com"} {
		if _, code, why := authStatus(t, a, is.sign("k1", claims(func(c jwt.MapClaims) { c["email"] = email }))); code != 403 || !strings.Contains(why, "only for @example.org") {
			t.Errorf("%s: %d %s", email, code, why)
		}
	}
}
