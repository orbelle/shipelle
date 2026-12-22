package clerkfake

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	ClientID     = "shipelle_cli_fake"
	WebClientID  = "shipelle_dashboard_fake"
	WebSecret    = "dashboard-secret-fake"
	DeviceCode   = "device-code-1"
	UserCode     = "ABCD-EFGH"
	Email        = "dev@example.com"
	KeyID        = "ins_fake"
	DiscoveryURI = "/.well-known/openid-configuration"
)

type User struct {
	Sub           string
	Email         string
	EmailVerified bool
	Actor         string
}

type Call struct {
	Path string
	Form url.Values
}

type Server struct {
	*httptest.Server
	ClientID  string
	Prefix    string
	Key       *rsa.PrivateKey
	mu        sync.Mutex
	Device    []string
	Refresh   []string
	Interval  int
	ExpiresIn int
	Now       func() time.Time
	Calls     []Call
	Gets      []string
	Issued    []string
	Revoked   []string
	Users     map[string]User
	DeviceFor string
	codes     map[string]grant
	refresh   string
	byRefresh map[string]grant
	n         int
}

type grant struct {
	email, client, challenge, redirect string
}

func New(t *testing.T) *Server {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{ClientID: ClientID, Key: key, Interval: 5, ExpiresIn: 300, Now: time.Now, DeviceFor: Email,
		Users: map[string]User{
			Email:                      {Sub: "user_dev", Email: Email, EmailVerified: true},
			"someone@outside.example":  {Sub: "user_out", Email: "someone@outside.example", EmailVerified: true},
			"unverified@example.com":   {Sub: "user_unv", Email: "unverified@example.com"},
			"impersonated@example.com": {Sub: "user_imp", Email: "impersonated@example.com", EmailVerified: true, Actor: "user_admin"},
		},
		codes: map[string]grant{}, byRefresh: map[string]grant{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

func (s *Server) Issuer() string {
	return s.URL + s.Prefix
}

func (s *Server) user(email string) User {
	if u, ok := s.Users[email]; ok {
		return u
	}
	return User{Sub: "user_" + strings.NewReplacer("@", "_", ".", "_").Replace(email), Email: email, EmailVerified: true}
}

func (s *Server) TokenFor(email, client string, exp time.Time, id int) string {
	u := s.user(email)
	c := jwt.MapClaims{"iss": s.Issuer(), "sub": u.Sub, "client_id": client, "exp": exp.Unix(), "iat": s.Now().Unix(), "jti": fmt.Sprintf("oat_%d", id), "sid": "sess_" + u.Sub}
	if u.Actor != "" {
		c["act"] = map[string]string{"sub": u.Actor}
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
	tok.Header["kid"] = KeyID
	raw, err := tok.SignedString(s.Key)
	if err != nil {
		panic(err)
	}
	return raw
}

func (s *Server) Token(email string, exp time.Time, id int) string {
	return s.TokenFor(email, s.ClientID, exp, id)
}

func (s *Server) IDToken(email, client string) string {
	u := s.user(email)
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": s.Issuer(), "sub": u.Sub, "aud": client, "email": u.Email, "email_verified": u.EmailVerified, "exp": s.Now().Add(time.Hour).Unix()})
	tok.Header["kid"] = KeyID
	raw, _ := tok.SignedString(s.Key)
	return raw
}

func (s *Server) SetRefreshToken(r string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh = r
	s.byRefresh[r] = grant{email: s.DeviceFor, client: s.ClientID}
}

func (s *Server) RefreshToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refresh
}

func (s *Server) Paths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, c := range s.Calls {
		out = append(out, c.Path)
	}
	return out
}

func (s *Server) RevokedTokens() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.Revoked...)
}

func oauthError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": code + " from the fake"})
}

func next(q *[]string) string {
	if len(*q) == 0 {
		return "success"
	}
	v := (*q)[0]
	*q = (*q)[1:]
	return v
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) Discovery() map[string]any {
	b := s.Issuer()
	return map[string]any{
		"issuer":                        b,
		"authorization_endpoint":        b + "/oauth/authorize",
		"token_endpoint":                b + "/oauth/token",
		"revocation_endpoint":           b + "/oauth/token/revoke",
		"device_authorization_endpoint": b + "/oauth/device_authorization",
		"userinfo_endpoint":             b + "/oauth/userinfo",
		"jwks_uri":                      b + "/.well-known/jwks.json",
	}
}

func (s *Server) JWKS() map[string]any {
	return map[string]any{"keys": []map[string]string{{
		"kid": KeyID, "kty": "RSA", "use": "sig", "alg": "RS256",
		"n": base64.RawURLEncoding.EncodeToString(s.Key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(s.Key.E)).Bytes()),
	}}}
}

func (s *Server) clientOK(form url.Values, r *http.Request) (string, bool) {
	id := form.Get("client_id")
	secret := form.Get("client_secret")
	if u, p, ok := r.BasicAuth(); ok {
		id, secret = u, p
	}
	switch id {
	case s.ClientID:
		return id, secret == ""
	case WebClientID:
		return id, secret == WebSecret
	}
	return id, false
}

func (s *Server) issue(w http.ResponseWriter, g grant) {
	s.n++
	access := s.TokenFor(g.email, g.client, s.Now().Add(5*time.Minute), s.n)
	s.refresh = fmt.Sprintf("refresh-%d", s.n)
	s.byRefresh[s.refresh] = g
	s.Issued = append(s.Issued, access)
	writeJSON(w, map[string]any{"access_token": access, "refresh_token": s.refresh, "id_token": s.IDToken(g.email, g.client), "token_type": "Bearer", "expires_in": 300})
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path, ok := strings.CutPrefix(r.URL.Path, s.Prefix)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodGet {
		s.Gets = append(s.Gets, path)
	}
	switch {
	case r.Method == http.MethodGet && path == DiscoveryURI:
		writeJSON(w, s.Discovery())
	case r.Method == http.MethodGet && path == "/.well-known/jwks.json":
		writeJSON(w, s.JWKS())
	case r.Method == http.MethodGet && path == "/oauth/userinfo":
		s.userinfo(w, r)
	case r.Method == http.MethodGet && path == "/oauth/authorize":
		s.authorize(w, r)
	case r.Method == http.MethodPost && path == "/oauth/device_authorization":
		_ = r.ParseForm()
		s.Calls = append(s.Calls, Call{Path: path, Form: r.PostForm})
		if r.PostForm.Get("client_id") != s.ClientID {
			oauthError(w, http.StatusUnauthorized, "invalid_client")
			return
		}
		writeJSON(w, map[string]any{
			"device_code": DeviceCode, "user_code": UserCode,
			"verification_uri":          s.Issuer() + "/device",
			"verification_uri_complete": s.Issuer() + "/device?user_code=" + UserCode,
			"expires_in":                s.ExpiresIn, "interval": s.Interval,
		})
	case r.Method == http.MethodPost && path == "/oauth/token":
		s.token(w, r, path)
	case r.Method == http.MethodPost && path == "/oauth/token/revoke":
		_ = r.ParseForm()
		s.Calls = append(s.Calls, Call{Path: path, Form: r.PostForm})
		if _, ok := s.clientOK(r.PostForm, r); !ok {
			oauthError(w, http.StatusUnauthorized, "invalid_client")
			return
		}
		tok := r.PostForm.Get("token")
		s.Revoked = append(s.Revoked, tok)
		delete(s.byRefresh, tok)
		w.WriteHeader(http.StatusOK)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) token(w http.ResponseWriter, r *http.Request, path string) {
	_ = r.ParseForm()
	s.Calls = append(s.Calls, Call{Path: path, Form: r.PostForm})
	client, ok := s.clientOK(r.PostForm, r)
	if !ok {
		oauthError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	switch r.PostForm.Get("grant_type") {
	case "urn:ietf:params:oauth:grant-type:device_code":
		if r.PostForm.Get("device_code") != DeviceCode || client != s.ClientID {
			oauthError(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		if out := next(&s.Device); out != "success" {
			oauthError(w, http.StatusBadRequest, out)
			return
		}
		s.issue(w, grant{email: s.DeviceFor, client: client})
	case "refresh_token":
		g, ok := s.byRefresh[r.PostForm.Get("refresh_token")]
		if !ok || g.client != client {
			oauthError(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		if out := next(&s.Refresh); out != "success" {
			oauthError(w, http.StatusBadRequest, out)
			return
		}
		delete(s.byRefresh, r.PostForm.Get("refresh_token"))
		s.issue(w, g)
	case "authorization_code":
		g, ok := s.codes[r.PostForm.Get("code")]
		delete(s.codes, r.PostForm.Get("code"))
		if !ok || g.client != client || g.redirect != r.PostForm.Get("redirect_uri") || !pkceOK(g.challenge, r.PostForm.Get("code_verifier")) {
			oauthError(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		s.issue(w, g)
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type")
	}
}

func (s *Server) userinfo(w http.ResponseWriter, r *http.Request) {
	raw, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	var c jwt.MapClaims
	_, err := jwt.NewParser(jwt.WithValidMethods([]string{"RS256"}), jwt.WithExpirationRequired()).ParseWithClaims(raw, &c, func(*jwt.Token) (any, error) { return &s.Key.PublicKey, nil })
	if err != nil || c["client_id"] == nil {
		oauthError(w, http.StatusUnauthorized, "invalid_token")
		return
	}
	for _, u := range s.Users {
		if u.Sub == c["sub"] {
			writeJSON(w, map[string]any{"sub": u.Sub, "email": u.Email, "email_verified": u.EmailVerified})
			return
		}
	}
	sub, _ := c["sub"].(string)
	email := strings.Replace(strings.TrimPrefix(sub, "user_"), "_", "@", 1)
	email = strings.ReplaceAll(email, "_", ".")
	writeJSON(w, map[string]any{"sub": sub, "email": email, "email_verified": true})
}

func pkceOK(challenge, verifier string) bool {
	if challenge == "" || verifier == "" {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:]) == challenge
}

func (s *Server) Code(email, client, challenge, redirect string) string {
	s.n++
	code := fmt.Sprintf("code-%d", s.n)
	s.codes[code] = grant{email: email, client: client, challenge: challenge, redirect: redirect}
	return code
}

var authorizePage = template.Must(template.New("authorize").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Fake Clerk</title></head>
<body><h1>Fake Clerk</h1><ul>{{range .}}<li><a href="{{.URL}}">Continue as {{.Email}}</a></li>{{end}}</ul></body></html>
`))

type choice struct{ Email, URL string }

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	back, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || back.Scheme == "" || q.Get("state") == "" || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "bad authorize request", http.StatusBadRequest)
		return
	}
	if q.Get("client_id") != WebClientID {
		http.Error(w, "unknown client", http.StatusBadRequest)
		return
	}
	emails := make([]string, 0, len(s.Users))
	for e := range s.Users {
		emails = append(emails, e)
	}
	sort.Strings(emails)
	var out []choice
	for _, e := range emails {
		code := s.Code(e, WebClientID, q.Get("code_challenge"), q.Get("redirect_uri"))
		u := *back
		u.RawQuery = url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
		out = append(out, choice{Email: e, URL: u.String()})
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = authorizePage.Execute(w, out)
}
