package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/orbelle/shipelle/internal/secretname"
)

const (
	AdminsSecret = "admins"
	noAdmin      = "this environment has no admin, so no one may change the company setting or use the server's own secrets; name the first admin in SHIPELLE_SERVER_ADMINS on the server's container app, in Azure, or give a person the level admin in SHIPELLE_SERVER_DEPLOYERS there when that is set (docs/install.md)"
)

func ParseAdmins(raw string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, f := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' || r == '\t' || r == '\r' }) {
		e := strings.ToLower(strings.TrimSpace(f))
		if e == "" || !strings.Contains(e, "@") || seen[e] {
			continue
		}
		seen[e] = true
		out = append(out, e)
	}
	return out
}

func AdminsFromVault(ctx context.Context, cfg Config, v Vault) ([]string, string) {
	if cfg.People != nil {
		admins := cfg.peopleAdmins()
		switch {
		case len(admins) == 0:
			return admins, PeopleSetting + " names no admin: " + noAdmin
		case cfg.Admins != "":
			return admins, "SHIPELLE_SERVER_ADMINS is not used while " + PeopleSetting + " is set: the admins are the people with the level admin there"
		}
		return admins, ""
	}
	if cfg.Admins != "" {
		return ParseAdmins(cfg.Admins), ""
	}
	if cfg.Self == "" || secretname.CheckApp(cfg.Self) != nil {
		return []string{}, "SHIPELLE_SERVER_ADMINS unset, and with no CONTAINER_APP_NAME the server cannot read its own secret " + AdminsSecret + ": " + noAdmin
	}
	name := secretname.Vault(cfg.Self, AdminsSecret)
	val, err := v.Get(ctx, name)
	switch {
	case errors.Is(err, ErrSecretNotFound):
		return []string{}, fmt.Sprintf("SHIPELLE_SERVER_ADMINS unset and the vault holds no %s: %s", name, noAdmin)
	case err != nil:
		return []string{}, fmt.Sprintf("SHIPELLE_SERVER_ADMINS unset and reading %s failed: %v", name, err)
	}
	return ParseAdmins(val), ""
}

func (s *Server) maySecretsOf(caller Caller, scope string) error {
	switch {
	case s.Self == "" || scope != s.Self:
		return nil
	case caller.TokenID != "":
		return &AuthError{Status: http.StatusForbidden, Reason: "an app token may not use the secrets of " + scope + ", the shipelle server's own app: only a signed-in admin may"}
	case strings.HasPrefix(caller.Name, AgentPrefix):
		return s.allow(caller.Name, Admin, target{about: aboutEnv})
	case len(s.Admins) == 0:
		return &AuthError{Status: http.StatusForbidden, Reason: "the secrets of " + scope + " are the shipelle server's own, for its admins only: " + noAdmin}
	case !s.IsAdmin(caller.Name):
		return &AuthError{Status: http.StatusForbidden, Reason: "the secrets of " + scope + " are the shipelle server's own, for its admins only; " + caller.Name + " is not one"}
	}
	return nil
}

func (s *Server) secretsOf(h func(http.ResponseWriter, *http.Request, Caller)) func(http.ResponseWriter, *http.Request, Caller) {
	return func(w http.ResponseWriter, r *http.Request, caller Caller) {
		if err := s.maySecretsOf(caller, secretScope(r)); err != nil {
			s.Log.Warn("denied", "caller", caller.Name, "oid", caller.OID, "method", r.Method, "path", r.URL.Path, "status", http.StatusForbidden, "reason", err.Error())
			writeAuthError(w, err)
			return
		}
		h(w, r, caller)
	}
}

func markOperatorOnly(entries []map[string]string, a ScopeAccess) {
	for _, e := range entries {
		if a.OperatorOnlyKey(e["name"]) {
			e["operator_only"] = "true"
		}
	}
}
