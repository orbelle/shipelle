package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
)

const (
	authSecret         = "microsoft-provider-authentication-secret"
	DefaultEntraSecret = "shipelle-entra-client-secret"
	accessTag          = "Access"
)

type Entra struct {
	ClientID   string
	TenantID   string
	SecretName string
	Graph      Graph
}

func (e Entra) configured() bool {
	return guid.MatchString(e.ClientID) && guid.MatchString(e.TenantID) && e.SecretName != ""
}

func (e Entra) authConfig() map[string]any {
	return map[string]any{"properties": map[string]any{
		"platform": map[string]any{"enabled": true},
		"globalValidation": map[string]any{
			"unauthenticatedClientAction": "RedirectToLoginPage",
			"redirectToProvider":          "azureactivedirectory",
		},
		"identityProviders": map[string]any{"azureActiveDirectory": map[string]any{
			"enabled": true,
			"registration": map[string]any{
				"clientId":                e.ClientID,
				"clientSecretSettingName": authSecret,
				"openIdIssuer":            "https://login.microsoftonline.com/" + e.TenantID + "/v2.0",
			},
		}},
	}}
}

var errNoRegistration = errors.New("this shipelle server has no shared Entra sign-in registration (SHIPELLE_SERVER_ENTRA_CLIENT_ID, SHIPELLE_SERVER_ENTRA_TENANT_ID)")

func signInStatus(err error) int {
	if errors.Is(err, errNoRegistration) {
		return http.StatusConflict
	}
	return http.StatusBadGateway
}

func (s *Server) withSignIn(ctx context.Context, private bool, set appSecretSet) ([]map[string]string, []string, error) {
	secrets := []map[string]string{}
	scope := []string{}
	for _, c := range set.Config {
		if c["name"] != authSecret {
			secrets = append(secrets, c)
			scope = append(scope, c["name"])
		}
	}
	if !private {
		return secrets, nil, nil
	}
	if !s.Entra.configured() {
		return nil, nil, errNoRegistration
	}
	value, err := s.ensureSignInSecret(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("the shared Entra sign-in secret: %w", err)
	}
	return append(secrets, map[string]string{"name": authSecret, "value": value}), scope, nil
}

func authConfigPath(app string) string {
	return appPath(app) + "/authConfigs/current"
}

func callbackURI(app, domain string) string {
	return hostCallback(app + "." + domain)
}

func hostCallback(host string) string {
	return "https://" + host + "/.auth/login/aad/callback"
}

func (s *Server) envDomains(ctx context.Context, envID string) (string, []string, error) {
	name := envID[strings.LastIndex(envID, "/")+1:]
	if name == "" {
		return "", nil, fmt.Errorf("no Container Apps environment to find the apps' domain in")
	}
	var e struct {
		Properties struct {
			DefaultDomain             string `json:"defaultDomain"`
			CustomDomainConfiguration *struct {
				DNSSuffix string `json:"dnsSuffix"`
			} `json:"customDomainConfiguration"`
		} `json:"properties"`
	}
	if err := s.ARM.Get(ctx, "/providers/Microsoft.App/managedEnvironments/"+name, appsAPI, &e); err != nil {
		return "", nil, err
	}
	def := strings.ToLower(strings.TrimSpace(e.Properties.DefaultDomain))
	suffix := ""
	if c := e.Properties.CustomDomainConfiguration; c != nil {
		suffix = strings.ToLower(strings.Trim(strings.TrimSpace(c.DNSSuffix), "."))
	}
	switch {
	case suffix != "" && def != "" && suffix != def:
		return suffix, []string{def}, nil
	case suffix != "":
		return suffix, nil, nil
	case def != "":
		return def, nil, nil
	}
	return "", nil, fmt.Errorf("environment %s has no default domain", name)
}

func callbacks(app string, domains []string) []string {
	out := make([]string, 0, len(domains))
	for _, d := range domains {
		out = append(out, callbackURI(app, d))
	}
	return out
}

var (
	provisionPoll   = 2 * time.Second
	provisionWait   = 3 * time.Minute
	authConfigTries = 5
)

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func (s *Server) waitProvisioned(ctx context.Context, app string) error {
	deadline := time.Now().Add(provisionWait)
	for {
		var a struct {
			Properties struct {
				ProvisioningState string `json:"provisioningState"`
			} `json:"properties"`
		}
		err := s.ARM.Get(ctx, appPath(app), appsAPI, &a)
		if err != nil && !errors.Is(err, arm.ErrNotFound) {
			return err
		}
		state := a.Properties.ProvisioningState
		switch {
		case err == nil && (state == "" || strings.EqualFold(state, "Succeeded")):
			return nil
		case strings.EqualFold(state, "Failed"), strings.EqualFold(state, "Canceled"):
			return fmt.Errorf("Azure reports app %s provisioning %s", app, state)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("app %s is still provisioning after %s", app, provisionWait)
		}
		if err := pause(ctx, provisionPoll); err != nil {
			return err
		}
	}
}

func (s *Server) putAuthConfig(ctx context.Context, app string) error {
	var err error
	for i := 0; i < authConfigTries; i++ {
		if i > 0 {
			if perr := pause(ctx, provisionPoll); perr != nil {
				return perr
			}
		}
		if _, err = s.ARM.Do(ctx, http.MethodPut, authConfigPath(app), appsAPI, s.Entra.authConfig(), nil); !errors.Is(err, arm.ErrNotFound) {
			return err
		}
	}
	return err
}

func (s *Server) setCallback(ctx context.Context, app, envID string, ad appDomain, hosts []string) (bool, error) {
	domain, stale, err := s.envDomains(ctx, envID)
	if err != nil {
		return false, err
	}
	if ad.on() {
		domain, stale = ad.domain, append(stale, domain)
	}
	return s.Entra.Graph.SetRedirects(ctx, s.Entra.ClientID, append([]string{callbackURI(app, domain)}, hostCallbacks(hosts)...), callbacks(app, stale))
}

func (s *Server) enableSignIn(ctx context.Context, app, envID string, ad appDomain, hosts []string) error {
	if err := s.putAuthConfig(ctx, app); err != nil {
		return err
	}
	_, err := s.setCallback(ctx, app, envID, ad, hosts)
	return err
}

func (s *Server) disableSignIn(ctx context.Context, app, envID string, hosts []string) error {
	if _, err := s.ARM.Do(ctx, http.MethodDelete, authConfigPath(app), appsAPI, nil, nil); err != nil && !errors.Is(err, arm.ErrNotFound) {
		return err
	}
	return s.dropCallback(ctx, app, envID, hosts)
}

func (s *Server) dropCallback(ctx context.Context, app, envID string, hosts []string) error {
	if !s.Entra.configured() {
		return nil
	}
	domain, others, err := s.envDomains(ctx, envID)
	if err != nil {
		return err
	}
	domains := append([]string{domain}, others...)
	if ad, aerr := s.appDomain(ctx); aerr == nil && ad.on() {
		domains = append(domains, ad.domain)
	}
	_, err = s.Entra.Graph.RemoveRedirect(ctx, s.Entra.ClientID, append(callbacks(app, domains), hostCallbacks(hosts)...)...)
	return err
}
