package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/orbelle/shipelle/internal/secretname"
)

type ExportPolicy func(ctx context.Context, caller Caller, scope string) error

func (s *Server) mayExport(ctx context.Context, caller Caller, scope string) error {
	if caller.TokenID != "" {
		return &AuthError{Status: http.StatusForbidden, Reason: "an app token may not export secrets: shipelle secrets export needs a signed-in developer"}
	}
	if err := caller.RequireDeveloper(); err != nil {
		return err
	}
	if err := s.agentSecretsPolicy(ctx, caller); err != nil {
		return err
	}
	if s.ExportPolicy != nil {
		return s.ExportPolicy(ctx, caller, scope)
	}
	return nil
}

func (s *Server) exportSecrets(w http.ResponseWriter, r *http.Request, caller Caller) {
	scope := secretScope(r)
	if err := s.mayExport(r.Context(), caller, scope); err != nil {
		status := http.StatusForbidden
		var ae *AuthError
		if errors.As(err, &ae) {
			status = ae.Status
		}
		s.Log.Warn("secrets.export refused", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", scope, "reason", err.Error())
		fail(w, status, err.Error())
		return
	}
	stored, err := s.scopeSecrets(r.Context(), scope)
	if err != nil {
		s.Log.Error("secrets.export", "caller", caller.Name, "app", scope, "error", err.Error())
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	access := ScopeAccess{Default: AccessAll}
	if caller.Agent != "" {
		if access, err = s.scopeAccess(r.Context(), scope); err != nil {
			s.Log.Error("secrets.export", "caller", caller.Name, "app", scope, "error", err.Error())
			fail(w, http.StatusBadGateway, err.Error())
			return
		}
	}
	names := make([]string, 0, len(stored))
	withheld := []string{}
	out := make([]map[string]string, 0, len(stored))
	for _, sec := range stored {
		if caller.Agent != "" && access.OperatorOnlyKey(sec.name) {
			withheld = append(withheld, sec.name)
			continue
		}
		names = append(names, sec.name)
		entry := map[string]string{"name": sec.name, "value": sec.value}
		if env, ok := secretname.EnvName(sec.name); ok {
			entry["env"] = env
		}
		out = append(out, entry)
	}
	s.audit("secrets.export", caller, scope, "names", names, "agent", caller.Agent, "withheld", withheld)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": scope, "secrets": out, "withheld": withheld})
}
