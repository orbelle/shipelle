package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/orbelle/shipelle/internal/secretname"
)

const AdminsSecret = "admins"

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
	if cfg.Admins != "" {
		return ParseAdmins(cfg.Admins), ""
	}
	if cfg.Self == "" || secretname.CheckApp(cfg.Self) != nil {
		return []string{}, "SHIPELLE_SERVER_ADMINS unset, and with no CONTAINER_APP_NAME the server cannot read its own secret " + AdminsSecret + ": no one may change the company setting"
	}
	name := secretname.Vault(cfg.Self, AdminsSecret)
	val, err := v.Get(ctx, name)
	switch {
	case errors.Is(err, ErrSecretNotFound):
		return []string{}, fmt.Sprintf("SHIPELLE_SERVER_ADMINS unset and the vault holds no %s (shipelle secrets set %s %s --stage): no one may change the company setting", name, cfg.Self, AdminsSecret)
	case err != nil:
		return []string{}, fmt.Sprintf("SHIPELLE_SERVER_ADMINS unset and reading %s failed: %v", name, err)
	}
	return ParseAdmins(val), ""
}

func markOperatorOnly(entries []map[string]string, a ScopeAccess) {
	for _, e := range entries {
		if a.OperatorOnlyKey(e["name"]) {
			e["operator_only"] = "true"
		}
	}
}
