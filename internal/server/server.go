package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/front"
	"github.com/orbelle/shipelle/internal/loganalytics"
	"github.com/orbelle/shipelle/internal/secretname"
)

const maxValue = 25 * 1024

type checker interface {
	Identify(r *http.Request) (Caller, error)
}

type Server struct {
	Env           string
	Auth          checker
	Vault         Vault
	ARM           arm.Client
	Logs          loganalytics.Client
	UI            UI
	Tests         Tests
	Log           *slog.Logger
	Self          string
	Version       string
	Login         LoginCheck
	SignIn        SignIn
	Dist          string
	Entra         Entra
	Registry      Registry
	Domains       Domains
	Postgres      Postgres
	DBConnect     DBConnect
	Data          *DataService
	ServiceTokens ServiceTokens
	TokenWaits    []time.Duration
	Now           func() time.Time
	TokenCache    *TokenCache
	Kick          func(reason string)
	ExportPolicy  ExportPolicy
	Storage       Storage
	Admins        []string
	Images        ImageCheck
	AppIdentities map[string]string
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func checkNames(app, name string) string {
	if app != "" {
		if err := secretname.CheckApp(app); err != nil {
			return err.Error()
		}
	}
	if name != "" {
		if err := secretname.CheckSecret(name); err != nil {
			return err.Error()
		}
	}
	return ""
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "env": s.Env, "version": s.Version})
	})
	mux.HandleFunc("GET /v1/auth/config", s.authConfig)
	mux.HandleFunc("GET /v1/me", s.reader(s.me))
	mux.HandleFunc("GET /v1/env", s.reader(s.envInfo))
	mux.HandleFunc("GET /v1/apps", s.reader(s.apps))
	mux.HandleFunc("GET /v1/databases", s.reader(s.databases))
	mux.HandleFunc("POST /v1/databases/{db}", s.authed(s.createDatabase))
	mux.HandleFunc("POST /v1/databases/{db}/attach", s.authed(s.attachDatabase))
	mux.HandleFunc("POST /v1/databases/{db}/detach", s.authed(s.detachDatabase))
	mux.HandleFunc("GET /v1/databases/{db}/users", s.authed(s.listDatabaseUsers))
	mux.HandleFunc("POST /v1/databases/{db}/users", s.authed(s.addDatabaseUser))
	mux.HandleFunc("PUT /v1/databases/{db}/users/{who}", s.authed(s.setDatabaseUserRole))
	mux.HandleFunc("DELETE /v1/databases/{db}/users/{who}", s.authed(s.removeDatabaseUser))
	mux.HandleFunc("GET /v1/databases/{db}/connect", s.authed(s.connectDatabase))
	mux.HandleFunc("GET /v1/storage", s.reader(s.listStorage))
	mux.HandleFunc("POST /v1/storage/{bucket}", s.kicks("api:storage.create", s.authed(s.createStorage)))
	mux.HandleFunc("DELETE /v1/storage/{bucket}", s.kicks("api:storage.destroy", s.authed(s.destroyStorage)))
	mux.HandleFunc("GET /v1/data", s.reader(s.dataSets))
	mux.HandleFunc("GET /v1/data/attachments", s.serviceAttachments)
	mux.HandleFunc("GET /v1/services", s.reader(s.listServices))
	mux.HandleFunc("GET /v1/services/{service}", s.reader(s.describeService))
	mux.HandleFunc("GET /v1/services/{service}/{dataset}", s.reader(s.describeServiceDataset))
	mux.HandleFunc("POST /v1/services/{service}/attach", s.authed(s.attachService))
	mux.HandleFunc("POST /v1/services/{service}/detach", s.authed(s.detachService))
	mux.HandleFunc("/v1/proxy/{service}/{app}/{path...}", s.authed(s.proxy))
	mux.HandleFunc("GET /v1/data/{dataset}", s.reader(s.dataSet))
	mux.HandleFunc("POST /v1/data/{dataset}/attach", s.authed(s.attachData))
	mux.HandleFunc("POST /v1/data/{dataset}/detach", s.authed(s.detachData))
	mux.HandleFunc("GET /v1/apps/{app}", s.reader(s.status))
	mux.HandleFunc("GET /v1/apps/{app}/logs", s.reader(s.logs))
	mux.HandleFunc("GET /v1/apps/{app}/secrets", s.reader(s.secretsOf(s.list)))
	mux.HandleFunc("GET /v1/apps/{app}/secrets-export", s.authed(s.secretsOf(s.exportSecrets)))
	mux.HandleFunc("GET /v1/apps/{app}/secrets-access", s.authed(s.secretsOf(s.getAccess)))
	mux.HandleFunc("PUT /v1/apps/{app}/secrets-access", s.authed(s.secretsOf(s.putAccess)))
	mux.HandleFunc("GET /v1/apps/{app}/secrets/{name}", s.authed(s.secretsOf(s.get)))
	mux.HandleFunc("PUT /v1/apps/{app}/secrets/{name}", s.kicks("api:secrets.set", s.authed(s.secretsOf(s.set))))
	mux.HandleFunc("DELETE /v1/apps/{app}/secrets/{name}", s.kicks("api:secrets.unset", s.authed(s.secretsOf(s.unset))))
	mux.HandleFunc("POST /v1/apps/{app}/secrets/sync", s.kicks("api:secrets.sync", s.authed(s.secretsOf(s.syncSecrets))))
	mux.HandleFunc("POST /v1/apps/{app}/secrets/deploy", s.kicks("api:secrets.deploy", s.authed(s.deploySecrets)))
	mux.HandleFunc("GET /v1/secrets", s.reader(s.list))
	mux.HandleFunc("GET /v1/secrets-export", s.authed(s.exportSecrets))
	mux.HandleFunc("GET /v1/secrets-access", s.authed(s.getAccess))
	mux.HandleFunc("PUT /v1/secrets-access", s.authed(s.putAccess))
	mux.HandleFunc("GET /v1/settings", s.authed(s.settingsView))
	mux.HandleFunc("GET /v1/secrets/{name}", s.authed(s.get))
	mux.HandleFunc("PUT /v1/secrets/{name}", s.authed(s.set))
	mux.HandleFunc("DELETE /v1/secrets/{name}", s.authed(s.unset))
	mux.HandleFunc("POST /v1/secrets/deploy", s.kicks("api:secrets.deploy", s.authed(s.deployGlobalSecrets)))
	mux.HandleFunc("POST /v1/apps/{app}/deploy", s.kicks("api:deploy", s.authed(slow(s.deploy))))
	mux.HandleFunc("POST /v1/apps/{app}/rollback", s.kicks("api:rollback", s.authed(slow(s.rollback))))
	mux.HandleFunc("POST /v1/apps/{app}/create", s.kicks("api:create", s.authed(slow(s.createApp))))
	mux.HandleFunc("POST /v1/registry/token", s.authed(s.registryToken))
	mux.HandleFunc("POST /v1/apps/{app}/tokens", s.authed(s.createToken))
	mux.HandleFunc("GET /v1/apps/{app}/tokens", s.authed(s.listTokens))
	mux.HandleFunc("DELETE /v1/apps/{app}/tokens/{id}", s.authed(s.revokeToken))
	mux.HandleFunc("POST /v1/apps/{app}/scale", s.kicks("api:scale", s.authed(slow(s.scale))))
	mux.HandleFunc("POST /v1/apps/{app}/restart", s.kicks("api:restart", s.authed(s.restart)))
	mux.HandleFunc("POST /v1/apps/{app}/stop", s.kicks("api:stop", s.authed(s.power("stop"))))
	mux.HandleFunc("POST /v1/apps/{app}/start", s.kicks("api:start", s.authed(s.power("start"))))
	mux.HandleFunc("DELETE /v1/apps/{app}", s.kicks("api:destroy", s.authed(s.destroy)))
	mux.HandleFunc("GET /v1/apps/{app}/exec", s.authed(s.exec))
	mux.HandleFunc("GET /v1/apps/{app}/volumes", s.authed(s.listVolumes))
	mux.HandleFunc("POST /v1/apps/{app}/volumes", s.kicks("api:volumes.create", s.authed(s.createVolume)))
	mux.HandleFunc("DELETE /v1/apps/{app}/volumes/{volume}", s.kicks("api:volumes.destroy", s.authed(s.destroyVolume)))
	mux.HandleFunc("POST /v1/tests/{test}/start", s.authed(s.startTest))
	mux.HandleFunc("GET /v1/tests/{test}/runs/{execution}", s.authed(s.testRun))
	mux.HandleFunc("POST /v1/release", s.kicks("api:release", s.authed(slow(s.release))))
	mux.HandleFunc("POST /v1/domains/sync", s.authed(s.syncDomains))
	mux.HandleFunc("POST /v1/checks/login", s.authed(s.checkLogin))
	mux.HandleFunc("GET /download/{$}", s.downloadIndex)
	mux.HandleFunc("GET /download/{file}", s.download)
	mux.HandleFunc("GET /download/{version}/{file}", s.downloadVersion)
	s.dashboard(mux)
	return versioned(s.Version, mux)
}

func versioned(version string, next http.Handler) http.Handler {
	if version == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Shipelle-Version", version)
		next.ServeHTTP(w, r)
	})
}

func (s *Server) authed(h func(http.ResponseWriter, *http.Request, Caller)) http.HandlerFunc {
	return s.guard(true, h)
}

func (s *Server) reader(h func(http.ResponseWriter, *http.Request, Caller)) http.HandlerFunc {
	return s.guard(false, h)
}

func (s *Server) guard(developer bool, h func(http.ResponseWriter, *http.Request, Caller)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var caller Caller
		var err error
		if IsDeployToken(r.Header.Get("Authorization")) {
			caller, err = s.identifyDeployToken(r.Context(), r.Header.Get("Authorization"))
			if err == nil {
				err = tokenAllows(r, caller)
			}
		} else {
			caller, err = s.Auth.Identify(r)
			if err == nil && developer {
				err = caller.RequireDeveloper()
			}
			caller.Agent = agentTool(r.Header.Get(AgentHeader))
		}
		if err != nil {
			var ae *AuthError
			status := http.StatusUnauthorized
			if errors.As(err, &ae) {
				status = ae.Status
			}
			s.Log.Warn("denied", "caller", caller.Name, "method", r.Method, "path", r.URL.Path, "status", status, "reason", err.Error())
			fail(w, status, err.Error())
			return
		}
		if app := r.PathValue("app"); app != "" || r.PathValue("name") != "" {
			if msg := checkNames(app, r.PathValue("name")); msg != "" {
				fail(w, http.StatusBadRequest, msg)
				return
			}
		}
		h(w, r, caller)
	}
}

func slow(h func(http.ResponseWriter, *http.Request, Caller)) func(http.ResponseWriter, *http.Request, Caller) {
	return func(w http.ResponseWriter, r *http.Request, caller Caller) {
		h(front.Slow(w, r), r, caller)
	}
}

func secretScope(r *http.Request) string {
	if app := r.PathValue("app"); app != "" {
		return app
	}
	return secretname.Global
}

func (s *Server) list(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := secretScope(r)
	prefix := app + "--"
	full, err := s.Vault.List(r.Context(), prefix)
	if err != nil {
		s.Log.Error("secrets.list", "caller", caller.Name, "app", app, "error", err.Error())
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	sort.Strings(full)
	names := make([]string, 0, len(full))
	secrets := []map[string]string{}
	for _, f := range full {
		name := strings.TrimPrefix(f, prefix)
		names = append(names, name)
		value, err := s.Vault.Get(r.Context(), f)
		if errors.Is(err, ErrSecretNotFound) {
			continue
		}
		if err != nil {
			s.Log.Error("secrets.list", "caller", caller.Name, "app", app, "error", err.Error())
			fail(w, http.StatusBadGateway, err.Error())
			return
		}
		secrets = append(secrets, secretEntry(name, value, sourceOf(app)))
	}
	access, err := s.scopeAccess(r.Context(), app)
	if err != nil {
		s.Log.Error("secrets.list", "caller", caller.Name, "app", app, "error", err.Error())
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	markOperatorOnly(secrets, access)
	if app != secretname.Global {
		own := map[string]bool{}
		for _, n := range names {
			own[n] = true
		}
		globals, err := s.scopeSecrets(r.Context(), secretname.Global)
		if err != nil {
			s.Log.Error("secrets.list", "caller", caller.Name, "app", app, "error", err.Error())
			fail(w, http.StatusBadGateway, err.Error())
			return
		}
		for _, g := range globals {
			if !own[g.name] {
				secrets = append(secrets, secretEntry(g.name, g.value, "global"))
			}
		}
		globalAccess, err := s.scopeAccess(r.Context(), secretname.Global)
		if err != nil {
			s.Log.Error("secrets.list", "caller", caller.Name, "app", app, "error", err.Error())
			fail(w, http.StatusBadGateway, err.Error())
			return
		}
		for _, e := range secrets {
			if e["source"] == "global" && globalAccess.OperatorOnlyKey(e["name"]) {
				e["operator_only"] = "true"
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "names": names, "secrets": secrets, "access": map[string]string{"default": access.Default}})
}

func (s *Server) get(w http.ResponseWriter, r *http.Request, caller Caller) {
	app, name := secretScope(r), r.PathValue("name")
	if caller.Agent != "" {
		err := s.agentSecretsPolicy(r.Context(), caller)
		if err == nil {
			var a ScopeAccess
			if a, err = s.scopeAccess(r.Context(), app); err == nil && a.OperatorOnlyKey(name) {
				err = operatorOnlyRefusal(app, name, caller.Agent)
			}
		}
		if err != nil {
			s.Log.Warn("secret.read refused", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "name", name, "agent", caller.Agent, "reason", err.Error())
			writeAuthError(w, err)
			return
		}
	}
	value, err := s.Vault.Get(r.Context(), secretname.Vault(app, name))
	switch {
	case errors.Is(err, ErrSecretNotFound):
		fail(w, http.StatusNotFound, "no secret "+name+" for app "+app)
		return
	case err != nil:
		s.Log.Error("secret.read", "caller", caller.Name, "app", app, "name", name, "error", err.Error())
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	s.Log.Info("secret.read", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "name", name, "agent", caller.Agent)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"app": app, "name": name, "value": value})
}

func (s *Server) set(w http.ResponseWriter, r *http.Request, caller Caller) {
	app, name := secretScope(r), r.PathValue("name")
	if name == authSecret {
		fail(w, http.StatusBadRequest, name+" is reserved for a private app's Entra sign-in")
		return
	}
	var body struct {
		Value string `json:"value"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxValue+1024)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, http.StatusBadRequest, "body must be JSON {\"value\": \"...\"} of at most 25 KB")
		return
	}
	if body.Value == "" || len(body.Value) > maxValue {
		fail(w, http.StatusBadRequest, "value must be 1 byte to 25 KB")
		return
	}
	if err := s.Vault.Set(r.Context(), secretname.Vault(app, name), body.Value); err != nil {
		s.Log.Error("secret.set", "caller", caller.Name, "app", app, "name", name, "error", err.Error())
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	s.Log.Info("secret.set", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "name", name)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) unset(w http.ResponseWriter, r *http.Request, caller Caller) {
	app, name := secretScope(r), r.PathValue("name")
	err := s.Vault.Delete(r.Context(), secretname.Vault(app, name))
	switch {
	case errors.Is(err, ErrSecretNotFound):
		fail(w, http.StatusNotFound, "no secret "+name+" for app "+app)
		return
	case err != nil:
		s.Log.Error("secret.unset", "caller", caller.Name, "app", app, "name", name, "error", err.Error())
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	s.dropAccessMark(r.Context(), app, name)
	s.Log.Info("secret.unset", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "name", name)
	w.WriteHeader(http.StatusNoContent)
}
