package main

import (
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	clerkIssuer     = "http://fakeazure:8090/clerk"
	cliClient       = "shipelle_cli_e2e"
	dashboardClient = "shipelle_dashboard_e2e"
	dashboardSecret = "e2e-dashboard-secret"
)

var clerkUsers = map[string]map[string]any{
	"dev":      {"sub": "user_e2e_dev", "email": "dev@example.com", "email_verified": true},
	"outsider": {"sub": "user_e2e_out", "email": "someone@outside.example", "email_verified": true},
}

type fakeClerk struct {
	mu        sync.Mutex
	key       *rsa.PrivateKey
	n         int
	codes     map[string]clerkGrant
	refresh   map[string]clerkGrant
	devices   map[string]*clerkDevice
	revoked   []string
	accessTTL time.Duration
}

type clerkGrant struct {
	user, client, challenge, redirect string
}

type clerkDevice struct {
	userCode string
	state    string
	user     string
	expires  time.Time
}

func newFakeClerk(key *rsa.PrivateKey) *fakeClerk {
	return &fakeClerk{key: key, codes: map[string]clerkGrant{}, refresh: map[string]clerkGrant{}, devices: map[string]*clerkDevice{}, accessTTL: 5 * time.Minute}
}

func (c *fakeClerk) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /clerk/.well-known/openid-configuration", c.discovery)
	mux.HandleFunc("GET /clerk/oauth/userinfo", c.userinfo)
	mux.HandleFunc("GET /clerk/oauth/authorize", c.authorize)
	mux.HandleFunc("POST /clerk/oauth/token", c.token)
	mux.HandleFunc("POST /clerk/oauth/token/revoke", c.revoke)
	mux.HandleFunc("POST /clerk/oauth/device_authorization", c.device)
	mux.HandleFunc("POST /clerk/debug/device", c.decide)
	mux.HandleFunc("GET /clerk/debug/revoked", func(w http.ResponseWriter, _ *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		writeJSON(w, 200, map[string]any{"revoked": c.revoked})
	})
}

func (c *fakeClerk) discovery(w http.ResponseWriter, r *http.Request) {
	base := "http://" + r.Host + "/clerk"
	writeJSON(w, 200, map[string]string{
		"issuer": base, "authorization_endpoint": base + "/oauth/authorize", "token_endpoint": base + "/oauth/token",
		"revocation_endpoint": base + "/oauth/token/revoke", "device_authorization_endpoint": base + "/oauth/device_authorization",
		"userinfo_endpoint": base + "/oauth/userinfo", "jwks_uri": base + "/.well-known/jwks.json",
	})
}

func (c *fakeClerk) mint(g clerkGrant) map[string]any {
	c.n++
	u := clerkUsers[g.user]
	claims := jwt.MapClaims{"iss": clerkIssuer, "sub": u["sub"], "client_id": g.client, "sid": "sess_" + g.user,
		"exp": time.Now().Add(c.accessTTL).Unix(), "iat": time.Now().Unix(), "jti": "oat_" + strconv.Itoa(c.n),
		"email": u["email"], "email_verified": u["email_verified"]}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = kid
	access, _ := tok.SignedString(c.key)
	rt := "rt_e2e_" + strconv.Itoa(c.n)
	c.refresh[rt] = g
	return map[string]any{"access_token": access, "refresh_token": rt, "token_type": "Bearer", "expires_in": int(c.accessTTL.Seconds())}
}

func (c *fakeClerk) userinfo(w http.ResponseWriter, r *http.Request) {
	raw, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	var claims jwt.MapClaims
	_, err := jwt.NewParser(jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(clerkIssuer)).ParseWithClaims(raw, &claims, func(*jwt.Token) (any, error) { return &c.key.PublicKey, nil })
	if err != nil {
		writeJSON(w, 401, map[string]string{"error": "invalid_token"})
		return
	}
	writeJSON(w, 200, map[string]any{"sub": claims["sub"], "email": claims["email"], "email_verified": claims["email_verified"]})
}

var clerkPage = template.Must(template.New("authorize").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Fake Clerk</title></head>
<body><h1>Fake Clerk</h1><ul>{{range .}}<li><a href="{{.URL}}">Continue as {{.Email}}</a></li>{{end}}</ul></body></html>
`))

func (c *fakeClerk) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	back, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || back.Scheme == "" || q.Get("state") == "" || q.Get("response_type") != "code" || q.Get("client_id") != dashboardClient ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "bad authorize request", http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	names := make([]string, 0, len(clerkUsers))
	for n := range clerkUsers {
		names = append(names, n)
	}
	sort.Strings(names)
	type choice struct{ Email, URL string }
	var out []choice
	for _, n := range names {
		c.n++
		code := n + "_" + strconv.Itoa(c.n)
		c.codes[code] = clerkGrant{user: n, client: dashboardClient, challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri")}
		u := *back
		u.RawQuery = url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
		out = append(out, choice{Email: clerkUsers[n]["email"].(string), URL: u.String()})
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = clerkPage.Execute(w, out)
}

func oauthFail(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}

func clientOf(r *http.Request) (string, bool) {
	id, secret := r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	switch id {
	case cliClient:
		return id, secret == ""
	case dashboardClient:
		return id, secret == dashboardSecret
	}
	return id, false
}

func (c *fakeClerk) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	client, ok := clientOf(r)
	if !ok {
		oauthFail(w, 401, "invalid_client")
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	f := r.PostForm
	switch f.Get("grant_type") {
	case "authorization_code":
		g, ok := c.codes[f.Get("code")]
		delete(c.codes, f.Get("code"))
		sum := sha256.Sum256([]byte(f.Get("code_verifier")))
		if !ok || g.client != client || g.redirect != f.Get("redirect_uri") || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
			oauthFail(w, 400, "invalid_grant")
			return
		}
		writeJSON(w, 200, c.mint(g))
	case "refresh_token":
		g, ok := c.refresh[f.Get("refresh_token")]
		delete(c.refresh, f.Get("refresh_token"))
		if !ok || g.client != client {
			oauthFail(w, 400, "invalid_grant")
			return
		}
		writeJSON(w, 200, c.mint(g))
	case "urn:ietf:params:oauth:grant-type:device_code":
		d, ok := c.devices[f.Get("device_code")]
		switch {
		case !ok || client != cliClient:
			oauthFail(w, 400, "invalid_grant")
		case time.Now().After(d.expires):
			oauthFail(w, 400, "expired_token")
		case d.state == "denied":
			delete(c.devices, f.Get("device_code"))
			oauthFail(w, 400, "access_denied")
		case d.state == "approved":
			delete(c.devices, f.Get("device_code"))
			writeJSON(w, 200, c.mint(clerkGrant{user: d.user, client: cliClient}))
		default:
			oauthFail(w, 400, "authorization_pending")
		}
	default:
		oauthFail(w, 400, "unsupported_grant_type")
	}
}

func (c *fakeClerk) revoke(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	if _, ok := clientOf(r); !ok {
		oauthFail(w, 401, "invalid_client")
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.revoked = append(c.revoked, r.PostForm.Get("token"))
	delete(c.refresh, r.PostForm.Get("token"))
	w.WriteHeader(200)
}

func (c *fakeClerk) device(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	if r.PostForm.Get("client_id") != cliClient {
		oauthFail(w, 401, "invalid_client")
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	dc := "dc_e2e_" + strconv.Itoa(c.n)
	uc := "E2E-" + strconv.Itoa(1000+c.n)
	ttl := 600
	if v, err := strconv.Atoi(r.URL.Query().Get("ttl")); err == nil {
		ttl = v
	}
	c.devices[dc] = &clerkDevice{userCode: uc, expires: time.Now().Add(time.Duration(ttl) * time.Second)}
	base := "http://" + r.Host + "/clerk"
	writeJSON(w, 200, map[string]any{"device_code": dc, "user_code": uc, "verification_uri": base + "/device",
		"verification_uri_complete": base + "/device?user_code=" + uc, "expires_in": ttl, "interval": 1})
}

func (c *fakeClerk) decide(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, err := strconv.Atoi(q.Get("access_ttl")); err == nil {
		c.accessTTL = time.Duration(v) * time.Second
	}
	for _, d := range c.devices {
		if d.userCode == q.Get("user_code") {
			d.state, d.user = q.Get("decision"), q.Get("user")
			if q.Get("expire") == "true" {
				d.expires = time.Now().Add(-time.Second)
			}
			w.WriteHeader(204)
			return
		}
	}
	if q.Get("user_code") == "" {
		w.WriteHeader(204)
		return
	}
	writeJSON(w, 404, map[string]string{"error": "no such user code"})
}
