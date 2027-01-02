package server

import (
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/orbelle/shipelle/internal/auth"
)

type Caller struct {
	Name       string
	OID        string
	Developer  bool
	TokenApp   string
	TokenApps  []string
	TokenID    string
	TokenScope string
	TokenLogs  bool
	TokenMaker string
	Agent      string
	Apps       []string
}

type AuthError struct {
	Status int
	Reason string
}

func (e *AuthError) Error() string { return e.Reason }

type keySet struct {
	url        string
	http       *http.Client
	minRefresh time.Duration
	mu         sync.Mutex
	keys       map[string]*rsa.PublicKey
	fetched    time.Time
}

func (k *keySet) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if key, ok := k.keys[kid]; ok {
		return key, nil
	}
	if !k.fetched.IsZero() && time.Since(k.fetched) < k.minRefresh {
		return nil, fmt.Errorf("unknown signing key %q", kid)
	}
	if err := k.fetch(ctx); err != nil {
		return nil, err
	}
	if key, ok := k.keys[kid]; ok {
		return key, nil
	}
	return nil, fmt.Errorf("unknown signing key %q", kid)
}

func (k *keySet) fetch(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.url, nil)
	if err != nil {
		return err
	}
	resp, err := k.http.Do(req)
	if err != nil {
		return fmt.Errorf("signing keys: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("signing keys: %s", resp.Status)
	}
	var doc struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return fmt.Errorf("signing keys: %w", err)
	}
	keys := map[string]*rsa.PublicKey{}
	for _, jk := range doc.Keys {
		if jk.Kty != "RSA" || jk.Kid == "" {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(jk.N)
		e, err2 := base64.RawURLEncoding.DecodeString(jk.E)
		if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		keys[jk.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	k.keys = keys
	k.fetched = time.Now()
	return nil
}

type clerkClaims struct {
	jwt.RegisteredClaims
	ClientID string `json:"client_id"`
	Azp      string `json:"azp"`
	Act      any    `json:"act"`
	SID      string `json:"sid"`
}

func (c clerkClaims) Sid() (string, bool) {
	return c.SID, c.SID != ""
}

type userInfo struct {
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
}

type cachedUser struct {
	info  userInfo
	until time.Time
}

const (
	userInfoCache  = 5 * time.Minute
	discoveryRetry = time.Minute
)

type Authenticator struct {
	cfg      Config
	http     *http.Client
	parser   *jwt.Parser
	now      func() time.Time
	mu       sync.Mutex
	ends     auth.Endpoints
	found    time.Time
	keys     *keySet
	cacheMu  sync.Mutex
	userinfo map[string]cachedUser
}

func NewAuthenticator(cfg Config, hc *http.Client) *Authenticator {
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	return &Authenticator{
		cfg:  cfg,
		http: hc,
		parser: jwt.NewParser(jwt.WithValidMethods([]string{"RS256"}), jwt.WithExpirationRequired(), jwt.WithLeeway(30*time.Second),
			jwt.WithIssuer(cfg.ClerkIssuer)),
		now:      time.Now,
		userinfo: map[string]cachedUser{},
	}
}

func (a *Authenticator) endpoints(ctx context.Context) (auth.Endpoints, *keySet, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.keys != nil {
		return a.ends, a.keys, nil
	}
	if !a.found.IsZero() && a.now().Sub(a.found) < discoveryRetry {
		return auth.Endpoints{}, nil, fmt.Errorf("Clerk discovery for %s failed less than %s ago", a.cfg.ClerkIssuer, discoveryRetry)
	}
	a.found = a.now()
	ends, err := auth.Discover(ctx, a.http, a.cfg.ClerkIssuer)
	if err != nil {
		return auth.Endpoints{}, nil, err
	}
	if ends.UserInfo == "" {
		return auth.Endpoints{}, nil, fmt.Errorf("Clerk discovery for %s names no userinfo_endpoint", a.cfg.ClerkIssuer)
	}
	a.ends, a.keys = ends, &keySet{url: ends.JWKS, http: a.http, minRefresh: time.Minute}
	return a.ends, a.keys, nil
}

func (a *Authenticator) isClerk(raw string) bool {
	if a.cfg.ClerkIssuer == "" {
		return false
	}
	var c jwt.RegisteredClaims
	if _, _, err := jwt.NewParser().ParseUnverified(raw, &c); err != nil {
		return false
	}
	return c.Issuer == a.cfg.ClerkIssuer
}

func (a *Authenticator) fetchUserInfo(ctx context.Context, endpoint, raw string) (userInfo, error) {
	key := hashToken(raw)
	now := a.now()
	a.cacheMu.Lock()
	for k, v := range a.userinfo {
		if now.After(v.until) {
			delete(a.userinfo, k)
		}
	}
	if c, ok := a.userinfo[key]; ok {
		a.cacheMu.Unlock()
		return c.info, nil
	}
	a.cacheMu.Unlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return userInfo{}, err
	}
	req.Header.Set("Authorization", "Bearer "+raw)
	req.Header.Set("Accept", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return userInfo{}, &AuthError{Status: http.StatusBadGateway, Reason: "Clerk userinfo: " + err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return userInfo{}, unauthorized("Clerk refused the token (signed out, revoked or not an OAuth access token): sign in with shipelle login")
	}
	if resp.StatusCode != http.StatusOK {
		return userInfo{}, &AuthError{Status: http.StatusBadGateway, Reason: "Clerk userinfo answered " + resp.Status}
	}
	var u userInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&u); err != nil {
		return userInfo{}, &AuthError{Status: http.StatusBadGateway, Reason: "Clerk userinfo: unreadable answer"}
	}
	return u, nil
}

func (a *Authenticator) remember(raw string, u userInfo, exp time.Time) {
	until := a.now().Add(userInfoCache)
	if !exp.IsZero() && exp.Before(until) {
		until = exp
	}
	a.cacheMu.Lock()
	a.userinfo[hashToken(raw)] = cachedUser{info: u, until: until}
	a.cacheMu.Unlock()
}

func (a *Authenticator) Clients() []string {
	var out []string
	for _, c := range []string{a.cfg.ClerkCLIClientID, a.cfg.ClerkDashboardClientID} {
		if c != "" {
			out = append(out, c)
		}
	}
	return out
}

var errImpersonatedToken = &AuthError{Status: http.StatusForbidden, Reason: "an impersonated Clerk session is refused"}

func (a *Authenticator) verify(ctx context.Context, raw string) (clerkClaims, userInfo, error) {
	ends, keys, err := a.endpoints(ctx)
	if err != nil {
		return clerkClaims{}, userInfo{}, &AuthError{Status: http.StatusBadGateway, Reason: err.Error()}
	}
	var c clerkClaims
	_, err = a.parser.ParseWithClaims(raw, &c, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return keys.key(ctx, kid)
	})
	if err != nil {
		return c, userInfo{}, unauthorized("invalid Clerk token: " + err.Error())
	}
	client := firstOf(c.ClientID, c.Azp)
	if client == "unknown" || !slices.Contains(a.Clients(), client) {
		return c, userInfo{}, unauthorized("Clerk token is for another client: sign in with shipelle login")
	}
	if c.Act != nil {
		return c, userInfo{}, errImpersonatedToken
	}
	u, err := a.fetchUserInfo(ctx, ends.UserInfo, raw)
	if err != nil {
		return c, userInfo{}, err
	}
	if u.Sub != c.Subject {
		return c, userInfo{}, unauthorized("Clerk userinfo names another user than the token")
	}
	var exp time.Time
	if c.ExpiresAt != nil {
		exp = c.ExpiresAt.Time
	}
	a.remember(raw, u, exp)
	return c, u, nil
}

func (a *Authenticator) identifyClerk(ctx context.Context, raw string) (Caller, error) {
	c, u, err := a.verify(ctx, raw)
	caller := Caller{Name: firstOf(c.Subject), OID: c.Subject}
	if err != nil {
		return caller, err
	}
	email := strings.ToLower(strings.TrimSpace(u.Email))
	caller.Name = firstOf(email, c.Subject)
	if email == "" {
		return caller, &AuthError{Status: http.StatusForbidden, Reason: "the Clerk user has no email"}
	}
	if !u.EmailVerified {
		return caller, &AuthError{Status: http.StatusForbidden, Reason: "email " + email + " is not verified"}
	}
	if !inDomain(email, a.cfg.Domain) {
		return caller, &AuthError{Status: http.StatusForbidden, Reason: "shipelle is only for @" + a.cfg.Domain + " addresses"}
	}
	caller.Developer = true
	return caller, nil
}

func unauthorized(reason string) *AuthError {
	return &AuthError{Status: http.StatusUnauthorized, Reason: reason}
}

func (a *Authenticator) Check(r *http.Request) (Caller, error) {
	caller, err := a.Identify(r)
	if err != nil {
		return caller, err
	}
	return caller, caller.RequireDeveloper()
}

func (c Caller) RequireDeveloper() error {
	if c.Developer {
		return nil
	}
	return &AuthError{Status: http.StatusForbidden, Reason: "caller is not a developer in this environment"}
}

func (a *Authenticator) Identify(r *http.Request) (Caller, error) {
	return a.IdentifyToken(r.Context(), r.Header.Get("Authorization"))
}

func (a *Authenticator) IdentifyToken(ctx context.Context, header string) (Caller, error) {
	raw, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || raw == "" {
		return Caller{}, unauthorized("no bearer token: sign in with shipelle login")
	}
	if a.cfg.ClerkIssuer == "" || a.cfg.ClerkCLIClientID == "" {
		return Caller{}, &AuthError{Status: http.StatusServiceUnavailable, Reason: ErrNoClerk.Error()}
	}
	if !a.isClerk(raw) {
		return Caller{}, unauthorized("not a Clerk access token for this environment: sign in with shipelle login")
	}
	return a.identifyClerk(ctx, raw)
}

func inDomain(email, domain string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	at := strings.LastIndex(email, "@")
	return at > 0 && domain != "" && email[at+1:] == strings.ToLower(domain)
}

func firstOf(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return "unknown"
}

var ErrNoClerk = errors.New("this shipelle server has no Clerk sign-in configured (SHIPELLE_SERVER_CLERK_ISSUER, SHIPELLE_SERVER_CLERK_CLI_CLIENT_ID)")

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}
