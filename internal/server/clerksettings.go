package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/orbelle/shipelle/internal/secretname"
)

type settingSource struct {
	env, secret string
	field       func(*Config) *string
	set         func(*Config) bool
	clean       func(string) string
}

var clerkSettings = []settingSource{
	{"SHIPELLE_SERVER_CLERK_ISSUER", "clerk-issuer", func(c *Config) *string { return &c.ClerkIssuer }, func(c *Config) bool { return c.ClerkIssuer != "" },
		func(v string) string { return strings.TrimRight(v, "/") }},
	{"SHIPELLE_SERVER_CLERK_CLI_CLIENT_ID", "clerk-cli-client-id", func(c *Config) *string { return &c.ClerkCLIClientID }, func(c *Config) bool { return c.ClerkCLIClientID != "" },
		func(v string) string { return v }},
	{"SHIPELLE_SERVER_CLERK_DASHBOARD_CLIENT_ID", "clerk-dashboard-client-id", func(c *Config) *string { return &c.ClerkDashboardClientID }, func(c *Config) bool { return c.ClerkDashboardClientID != "" },
		func(v string) string { return v }},
}

func ClerkSettingsFromVault(ctx context.Context, cfg Config, v Vault) (Config, []string) {
	var notes []string
	if cfg.Self == "" || secretname.CheckApp(cfg.Self) != nil {
		for _, s := range clerkSettings {
			if !s.set(&cfg) {
				notes = append(notes, fmt.Sprintf("%s unset, and with no CONTAINER_APP_NAME the server cannot read its own secret %s", s.env, s.secret))
			}
		}
		return cfg, notes
	}
	for _, s := range clerkSettings {
		if s.set(&cfg) {
			continue
		}
		name := secretname.Vault(cfg.Self, s.secret)
		val, err := v.Get(ctx, name)
		switch {
		case errors.Is(err, ErrSecretNotFound):
			notes = append(notes, fmt.Sprintf("%s unset and the vault holds no %s (shipelle secrets set %s %s --stage)", s.env, name, cfg.Self, s.secret))
		case err != nil:
			notes = append(notes, fmt.Sprintf("%s unset and reading %s failed: %v", s.env, name, err))
		default:
			if val = s.clean(strings.TrimSpace(val)); val != "" {
				*s.field(&cfg) = val
			}
		}
	}
	return cfg, notes
}
