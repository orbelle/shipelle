package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
)

const (
	DeployTokenPrefix = "shipelledt_"
	TokenVaultPrefix  = "shipelletoken--"
	DefaultTokenTTL   = 90 * 24 * time.Hour
	MaxTokenTTL       = 365 * 24 * time.Hour
	MinTokenTTL       = time.Hour
	tokenCacheFor     = time.Minute
	maxTokenName      = 64
)

var (
	tokenIDPattern   = regexp.MustCompile(`^[0-9a-f]{16}$`)
	tokenNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`)
)

const (
	ScopeDeploy  = "deploy"
	ScopeSecrets = "secrets"
)

const tokenLogsRoute = "GET /v1/apps/{app}/logs"

var tokenRoutes = map[string]bool{
	"GET /v1/apps/{app}":           true,
	"POST /v1/apps/{app}/deploy":   true,
	"POST /v1/apps/{app}/canary":   true,
	"POST /v1/apps/{app}/rollback": true,
	"POST /v1/apps/{app}/proof":    true,
	"POST /v1/registry/token":      true,
	"GET /v1/env":                  true,
}

var secretsTokenRoutes = map[string]bool{
	"GET /v1/apps/{app}":                   true,
	"GET /v1/apps/{app}/secrets":           true,
	"PUT /v1/apps/{app}/secrets/{name}":    true,
	"DELETE /v1/apps/{app}/secrets/{name}": true,
	"POST /v1/apps/{app}/secrets/deploy":   true,
	"GET /v1/apps/{app}/secrets-access":    true,
	"PUT /v1/apps/{app}/secrets-access":    true,
	"GET /v1/env":                          true,
}

func scopeRoutes(scope string) map[string]bool {
	if scope == ScopeSecrets {
		return secretsTokenRoutes
	}
	return tokenRoutes
}

func tokenScope(scope string) string {
	if scope == "" {
		return ScopeDeploy
	}
	return scope
}

type storedToken struct {
	Hash      string `json:"hash"`
	App       string `json:"app"`
	Name      string `json:"name"`
	Scope     string `json:"scope,omitempty"`
	Logs      bool   `json:"logs,omitempty"`
	CreatedBy string `json:"created_by"`
	Created   string `json:"created"`
	Expires   string `json:"expires"`
}

type cachedToken struct {
	tok   storedToken
	until time.Time
}

type TokenCache struct {
	mu   sync.Mutex
	seen map[string]cachedToken
}

func NewTokenCache() *TokenCache {
	return &TokenCache{seen: map[string]cachedToken{}}
}

func hashDeployToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func parseDeployToken(raw string) (id string, ok bool) {
	rest, ok := strings.CutPrefix(raw, DeployTokenPrefix)
	if !ok {
		return "", false
	}
	id, secret, ok := strings.Cut(rest, "_")
	if !ok || !tokenIDPattern.MatchString(id) || len(secret) != 43 {
		return "", false
	}
	if _, err := base64.RawURLEncoding.DecodeString(secret); err != nil {
		return "", false
	}
	return id, true
}

func newDeployToken() (id, raw string) {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	s := make([]byte, 32)
	_, _ = rand.Read(s)
	id = hex.EncodeToString(b)
	return id, DeployTokenPrefix + id + "_" + base64.RawURLEncoding.EncodeToString(s)
}

func IsDeployToken(header string) bool {
	raw, _ := strings.CutPrefix(header, "Bearer ")
	return strings.HasPrefix(raw, DeployTokenPrefix)
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) cachedDeployToken(id string) (storedToken, bool) {
	c := s.TokenCache
	if c == nil {
		return storedToken{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.seen[id]
	if !ok || s.now().After(e.until) {
		delete(c.seen, id)
		return storedToken{}, false
	}
	return e.tok, true
}

func (s *Server) rememberDeployToken(id string, t storedToken) {
	c := s.TokenCache
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seen[id] = cachedToken{tok: t, until: s.now().Add(tokenCacheFor)}
}

func (s *Server) forgetDeployToken(id string) {
	c := s.TokenCache
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.seen, id)
}

func (s *Server) readDeployToken(ctx context.Context, id string) (storedToken, error) {
	val, err := s.Vault.Get(ctx, TokenVaultPrefix+id)
	if err != nil {
		return storedToken{}, err
	}
	var t storedToken
	if err := json.Unmarshal([]byte(val), &t); err != nil || t.Hash == "" || t.App == "" {
		return storedToken{}, fmt.Errorf("token %s is unreadable in the vault", id)
	}
	return t, nil
}

func (s *Server) identifyDeployToken(ctx context.Context, header string) (Caller, error) {
	raw, _ := strings.CutPrefix(header, "Bearer ")
	id, ok := parseDeployToken(raw)
	if !ok {
		return Caller{}, unauthorized("malformed shipelle deploy token")
	}
	caller := Caller{Name: "token:" + id, OID: "token:" + id}
	t, cached := s.cachedDeployToken(id)
	if !cached {
		var err error
		t, err = s.readDeployToken(ctx, id)
		switch {
		case errors.Is(err, ErrSecretNotFound):
			return caller, unauthorized("shipelle deploy token " + id + " is revoked or unknown")
		case err != nil:
			return caller, &AuthError{Status: http.StatusBadGateway, Reason: "shipelle deploy token check: " + err.Error()}
		}
	}
	if subtle.ConstantTimeCompare([]byte(t.Hash), []byte(hashDeployToken(raw))) != 1 {
		return caller, unauthorized("shipelle deploy token " + id + " does not match")
	}
	exp, err := time.Parse(time.RFC3339, t.Expires)
	if err != nil || !s.now().Before(exp) {
		return caller, unauthorized("shipelle deploy token " + id + " expired at " + t.Expires + ": create a new one with shipelle tokens create " + t.App)
	}
	of := target{about: aboutPathApp, app: t.App, open: true}
	if err := s.withinLimit(t.CreatedBy, of); err != nil {
		return caller, &AuthError{Status: http.StatusForbidden, Reason: "shipelle deploy token " + id + " has the limit of the one who made it: " + err.Error()}
	}
	if err := s.allow(t.CreatedBy, Deployer, of); err != nil {
		return caller, unauthorized("shipelle deploy token " + id + " stopped working with the rights of the person who made it: " + err.Error())
	}
	if !cached {
		s.rememberDeployToken(id, t)
	}
	caller.Name = "token:" + id + " (" + t.App + ")"
	caller.TokenID, caller.TokenApp, caller.TokenScope, caller.TokenLogs, caller.TokenMaker = id, t.App, tokenScope(t.Scope), t.Logs, t.CreatedBy
	return caller, nil
}

func tokenAllows(r *http.Request, caller Caller) error {
	reads := "the status"
	if caller.TokenLogs {
		reads = "the status and logs"
	}
	refused := &AuthError{Status: http.StatusForbidden, Reason: "a deploy token for app " + caller.TokenApp + " may only deploy, push images for, prove the health of and read " + reads + " of " + caller.TokenApp}
	if tokenScope(caller.TokenScope) == ScopeSecrets {
		refused = &AuthError{Status: http.StatusForbidden, Reason: "a secrets token for app " + caller.TokenApp + " may only set, import, unset, list the names of and roll the secrets of " + caller.TokenApp + ", never read their values"}
	}
	if !scopeRoutes(tokenScope(caller.TokenScope))[r.Pattern] && !(caller.TokenLogs && r.Pattern == tokenLogsRoute) {
		return refused
	}
	app := r.PathValue("app")
	if r.Pattern == "POST /v1/registry/token" {
		app = r.URL.Query().Get("app")
	}
	if r.Pattern != "GET /v1/env" && app != caller.TokenApp {
		return refused
	}
	return nil
}

func parseTokenTTL(v string) (time.Duration, error) {
	if v == "" {
		return DefaultTokenTTL, nil
	}
	var d time.Duration
	if days, ok := strings.CutSuffix(v, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil {
			return 0, err
		}
		d = time.Duration(n) * 24 * time.Hour
	} else {
		var err error
		if d, err = time.ParseDuration(v); err != nil {
			return 0, err
		}
	}
	if d < MinTokenTTL || d > MaxTokenTTL {
		return 0, fmt.Errorf("out of range")
	}
	return d, nil
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	var body struct {
		Name   string `json:"name"`
		Expiry string `json:"expiry"`
		Scope  string `json:"scope"`
		Logs   bool   `json:"logs"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && err.Error() != "EOF" {
		fail(w, http.StatusBadRequest, "body must be JSON {\"name\": \"...\", \"expiry\": \"90d\"}")
		return
	}
	body.Scope = tokenScope(body.Scope)
	if body.Scope != ScopeDeploy && body.Scope != ScopeSecrets {
		fail(w, http.StatusBadRequest, "scope must be deploy or secrets")
		return
	}
	if body.Logs && body.Scope != ScopeDeploy {
		fail(w, http.StatusBadRequest, "only a token with the scope deploy may read logs")
		return
	}
	if body.Name == "" {
		body.Name = body.Scope
	}
	if !tokenNamePattern.MatchString(body.Name) {
		fail(w, http.StatusBadRequest, "token name must be 1-64 letters, digits, spaces, . _ or -")
		return
	}
	ttl, err := parseTokenTTL(body.Expiry)
	if err != nil {
		fail(w, http.StatusBadRequest, "expiry must be a duration from 1h to 365d (for example 24h, 30d or 90d; default 90d)")
		return
	}
	by, err := s.protection(r.Context(), app)
	if err != nil && !errors.Is(err, arm.ErrNotFound) {
		s.armFail(w, "token.create", app, caller, err)
		return
	}
	if s.failProtected(w, "token.create", app, caller, protectedRefusal("create a deploy token for", app, by)) {
		return
	}
	now := s.now().UTC().Truncate(time.Second)
	id, raw := newDeployToken()
	t := storedToken{Hash: hashDeployToken(raw), App: app, Name: body.Name, Scope: body.Scope, Logs: body.Logs, CreatedBy: caller.Name, Created: now.Format(time.RFC3339), Expires: now.Add(ttl).Format(time.RFC3339)}
	val, _ := json.Marshal(t)
	if err := s.Vault.Set(r.Context(), TokenVaultPrefix+id, string(val)); err != nil {
		s.Log.Error("token.create", "caller", caller.Name, "app", app, "error", err.Error())
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	s.audit("token.create", caller, app, "token", id, "name", t.Name, "scope", t.Scope, "logs", t.Logs, "expires", t.Expires)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "id": id, "name": t.Name, "scope": t.Scope, "logs": t.Logs, "token": raw, "created_by": t.CreatedBy, "created": t.Created, "expires": t.Expires})
}

type tokenEntry struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Scope     string `json:"scope"`
	Logs      bool   `json:"logs"`
	CreatedBy string `json:"created_by"`
	Created   string `json:"created"`
	Expires   string `json:"expires"`
	Expired   bool   `json:"expired"`
}

func (s *Server) appTokens(ctx context.Context, app string) ([]tokenEntry, error) {
	names, err := s.Vault.List(ctx, TokenVaultPrefix)
	if err != nil {
		return nil, err
	}
	out := []tokenEntry{}
	now := s.now()
	for _, n := range names {
		id := strings.TrimPrefix(n, TokenVaultPrefix)
		t, err := s.readDeployToken(ctx, id)
		if errors.Is(err, ErrSecretNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if t.App != app {
			continue
		}
		exp, perr := time.Parse(time.RFC3339, t.Expires)
		out = append(out, tokenEntry{ID: id, Name: t.Name, Scope: tokenScope(t.Scope), Logs: t.Logs, CreatedBy: t.CreatedBy, Created: t.Created, Expires: t.Expires, Expired: perr != nil || !now.Before(exp)})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Created < out[j].Created || (out[i].Created == out[j].Created && out[i].ID < out[j].ID)
	})
	return out, nil
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	list, err := s.appTokens(r.Context(), app)
	if err != nil {
		s.Log.Error("token.list", "caller", caller.Name, "app", app, "error", err.Error())
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	s.Log.Info("token.list", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "tokens": list})
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request, caller Caller) {
	app, id := r.PathValue("app"), r.PathValue("id")
	if !tokenIDPattern.MatchString(id) {
		fail(w, http.StatusBadRequest, "a token id is 16 hex digits (shipelle tokens list "+app+")")
		return
	}
	t, err := s.readDeployToken(r.Context(), id)
	if errors.Is(err, ErrSecretNotFound) || (err == nil && t.App != app) {
		fail(w, http.StatusNotFound, "no deploy token "+id+" for app "+app)
		return
	}
	if err == nil {
		err = s.Vault.Delete(r.Context(), TokenVaultPrefix+id)
	}
	s.forgetDeployToken(id)
	if err != nil && !errors.Is(err, ErrSecretNotFound) {
		s.Log.Error("token.revoke", "caller", caller.Name, "app", app, "token", id, "error", err.Error())
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	s.audit("token.revoke", caller, app, "token", id, "name", t.Name)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "id": id, "revoked": true})
}

func (s *Server) revokeAppTokens(ctx context.Context, app string) ([]string, error) {
	revoked := []string{}
	if s.Vault.URL == "" {
		return revoked, nil
	}
	list, err := s.appTokens(ctx, app)
	if err != nil {
		return revoked, err
	}
	for _, t := range list {
		if err := s.Vault.Delete(ctx, TokenVaultPrefix+t.ID); err != nil && !errors.Is(err, ErrSecretNotFound) {
			return revoked, err
		}
		s.forgetDeployToken(t.ID)
		revoked = append(revoked, t.ID)
	}
	return revoked, nil
}
