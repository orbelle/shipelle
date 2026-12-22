package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/orbelle/shipelle/internal/appconfig"
)

const (
	credentialName  = "shipelle-server"
	secretLifetime  = 180 * 24 * time.Hour
	rotateBefore    = 30 * 24 * time.Hour
	SecretKeepEvery = 6 * time.Hour
)

var signInMu sync.Mutex

func newestCredential(creds []passwordCredential) (passwordCredential, bool) {
	var newest passwordCredential
	found := false
	for _, c := range creds {
		if c.DisplayName == credentialName && (!found || c.EndDateTime.After(newest.EndDateTime)) {
			newest, found = c, true
		}
	}
	return newest, found
}

func (s *Server) ensureSignInSecret(ctx context.Context) (string, error) {
	signInMu.Lock()
	defer signInMu.Unlock()
	app, err := s.Entra.Graph.application(ctx, s.Entra.ClientID)
	if err != nil {
		return "", err
	}
	current, err := s.Vault.Get(ctx, s.Entra.SecretName)
	if err != nil && !errors.Is(err, ErrSecretNotFound) {
		return "", err
	}
	newest, ok := newestCredential(app.PasswordCredentials)
	if current != "" && ok && newest.EndDateTime.After(time.Now().Add(rotateBefore)) {
		return current, nil
	}
	cred, err := s.Entra.Graph.addPassword(ctx, app.ID, credentialName, time.Now().Add(secretLifetime))
	if err != nil {
		return "", err
	}
	if err := s.Vault.Set(ctx, s.Entra.SecretName, cred.SecretText); err != nil {
		return "", fmt.Errorf("storing the new sign-in secret: %w", err)
	}
	s.Log.Info("signin.secret minted", "env", s.Env, "keyId", cred.KeyID, "ends", cred.EndDateTime, "rotated", current != "")
	carried, failed := s.carrySignInSecret(ctx, cred.SecretText)
	if failed > 0 {
		s.Log.Error("signin.secret", "env", s.Env, "carried", carried, "failed", failed, "reason", "older credentials kept until every private app has the new secret")
		return cred.SecretText, nil
	}
	for _, c := range app.PasswordCredentials {
		if c.DisplayName != credentialName || c.KeyID == cred.KeyID {
			continue
		}
		if err := s.Entra.Graph.removePassword(ctx, app.ID, c.KeyID); err != nil {
			s.Log.Error("signin.secret", "env", s.Env, "keyId", c.KeyID, "step", "remove old credential", "error", err.Error())
		}
	}
	s.Log.Info("signin.secret carried", "env", s.Env, "apps", carried)
	return cred.SecretText, nil
}

func (s *Server) carrySignInSecret(ctx context.Context, value string) ([]string, int) {
	var private []string
	err := s.ARM.List(ctx, "/providers/Microsoft.App/containerApps", appsAPI, func(raw json.RawMessage) error {
		var a struct {
			Name string            `json:"name"`
			Tags map[string]string `json:"tags"`
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		if a.Tags["ManagedBy"] == DeployedBy && a.Tags[accessTag] == appconfig.Private && a.Name != s.Self && checkNames(a.Name, "") == "" {
			private = append(private, a.Name)
		}
		return nil
	})
	if err != nil {
		s.Log.Error("signin.secret", "env", s.Env, "step", "list apps", "error", err.Error())
		return nil, 1
	}
	var carried []string
	failed := 0
	for _, app := range private {
		if err := s.carryTo(ctx, app, value); err != nil {
			failed++
			s.Log.Error("signin.secret", "env", s.Env, "app", app, "step", "carry", "error", err.Error())
			continue
		}
		carried = append(carried, app)
	}
	return carried, failed
}

func (s *Server) carryTo(ctx context.Context, app, value string) error {
	var def appDefinition
	if err := s.ARM.Get(ctx, appPath(app), appsAPI, &def); err != nil {
		return err
	}
	var listed struct {
		Value []map[string]any `json:"value"`
	}
	if _, err := s.ARM.Do(ctx, http.MethodPost, appPath(app)+"/listSecrets", appsAPI, nil, &listed); err != nil {
		return err
	}
	secrets := []map[string]any{}
	found := false
	for _, sec := range listed.Value {
		if sec["name"] == authSecret {
			sec = map[string]any{"name": authSecret, "value": value}
			found = true
		}
		secrets = append(secrets, sec)
	}
	if !found {
		secrets = append(secrets, map[string]any{"name": authSecret, "value": value})
	}
	config := def.Properties.Configuration
	if config == nil {
		config = map[string]any{}
	}
	config["secrets"] = secrets
	if _, err := s.ARM.Do(ctx, http.MethodPatch, appPath(app), appsAPI, map[string]any{"properties": map[string]any{"configuration": config}}, nil); err != nil {
		return err
	}
	_, err := s.restartActive(ctx, app)
	return err
}

func (s *Server) KeepSignInSecret(ctx context.Context, every time.Duration) {
	if !s.Entra.configured() {
		return
	}
	for {
		if _, err := s.ensureSignInSecret(ctx); err != nil {
			s.Log.Error("signin.secret", "env", s.Env, "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}
