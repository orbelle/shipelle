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
	"github.com/orbelle/shipelle/internal/sandboxes"
	"github.com/orbelle/shipelle/internal/secretname"
)

const maxValue = 25 * 1024

type checker interface {
	Identify(r *http.Request) (Caller, error)
}

type Server struct {
	Env           string
	PublicURL     string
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
	Redis         Redis
	Admins        []string
	People        map[string]Level
	Images        ImageCheck
	AppIdentities map[string]string
	Sandboxes     *sandboxes.Reader
	SandboxLimits SandboxLimits
	posts         *openPosts
	waits         *waits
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
	if s.posts == nil {
		s.posts = &openPosts{all: map[postKey]*openPost{}}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "env": s.Env, "version": s.Version})
	})
	mux.HandleFunc("GET /v1/auth/config", s.authConfig)
	mux.HandleFunc("GET /v1/me", s.reader(s.me))
	mux.HandleFunc("GET /v1/env", s.reader(s.envInfo))
	mux.HandleFunc("GET /v1/apps", s.reader(s.apps))
	mux.HandleFunc("GET /v1/databases", s.reader(s.databases))
	mux.HandleFunc("POST /v1/databases/{db}", s.deployer(s.createDatabase))
	mux.HandleFunc("POST /v1/databases/{db}/attach", s.deployer(slow(s.attachDatabase)))
	mux.HandleFunc("POST /v1/databases/{db}/detach", s.deployer(slow(s.detachDatabase)))
	mux.HandleFunc("GET /v1/databases/{db}/backups", s.reader(s.listDatabaseBackups))
	mux.HandleFunc("GET /v1/databases/{db}/users", s.reader(s.listDatabaseUsers))
	mux.HandleFunc("POST /v1/databases/{db}/users", s.deployer(s.addDatabaseUser))
	mux.HandleFunc("PUT /v1/databases/{db}/users/{who}", s.deployer(s.setDatabaseUserRole))
	mux.HandleFunc("DELETE /v1/databases/{db}/users/{who}", s.deployer(s.removeDatabaseUser))
	mux.HandleFunc("GET /v1/databases/{db}/connect", s.deployer(s.connectDatabase))
	mux.HandleFunc("GET /v1/storage", s.reader(s.listStorage))
	mux.HandleFunc("POST /v1/storage/{bucket}", s.kicks("api:storage.create", s.deployer(slow(s.createStorage))))
	mux.HandleFunc("DELETE /v1/storage/{bucket}", s.kicks("api:storage.destroy", s.deployer(slow(s.destroyStorage))))
	mux.HandleFunc("GET /v1/data", s.reader(s.dataSets))
	mux.HandleFunc("GET /v1/data/attachments", s.serviceAttachments)
	mux.HandleFunc("GET /v1/services", s.reader(s.listServices))
	mux.HandleFunc("GET /v1/services/{service}", s.reader(s.describeService))
	mux.HandleFunc("GET /v1/services/{service}/{dataset}", s.reader(s.describeServiceDataset))
	mux.HandleFunc("POST /v1/services/{service}/attach", s.deployer(slow(s.attachService)))
	mux.HandleFunc("POST /v1/services/{service}/detach", s.deployer(slow(s.detachService)))
	mux.HandleFunc("/v1/proxy/{service}/{app}/{path...}", s.deployer(s.proxy))
	mux.HandleFunc("GET /v1/data/{dataset}", s.reader(s.dataSet))
	mux.HandleFunc("POST /v1/data/{dataset}/attach", s.deployer(slow(s.attachData)))
	mux.HandleFunc("POST /v1/data/{dataset}/detach", s.deployer(slow(s.detachData)))
	mux.HandleFunc("GET /v1/apps/{app}", s.reader(s.status))
	mux.HandleFunc("GET /v1/apps/{app}/logs", s.reader(s.logs))
	mux.HandleFunc("GET /v1/apps/{app}/runs", s.reader(slow(s.runs)))
	mux.HandleFunc("GET /v1/apps/{app}/releases", s.reader(s.releases))
	mux.HandleFunc("GET /v1/apps/{app}/secrets", s.reader(s.secretsOf(s.list)))
	mux.HandleFunc("GET /v1/apps/{app}/secrets-export", s.deployer(s.secretsOf(s.exportSecrets)))
	mux.HandleFunc("GET /v1/apps/{app}/secrets-access", s.reader(s.secretsOf(s.getAccess)))
	mux.HandleFunc("PUT /v1/apps/{app}/secrets-access", s.deployer(s.secretsOf(s.putAccess)))
	mux.HandleFunc("GET /v1/apps/{app}/secrets/{name}", s.deployer(s.secretsOf(s.get)))
	mux.HandleFunc("PUT /v1/apps/{app}/secrets/{name}", s.kicks("api:secrets.set", s.deployer(s.secretsOf(s.set))))
	mux.HandleFunc("DELETE /v1/apps/{app}/secrets/{name}", s.kicks("api:secrets.unset", s.deployer(s.secretsOf(s.unset))))
	mux.HandleFunc("POST /v1/apps/{app}/secrets/sync", s.kicks("api:secrets.sync", s.deployer(s.secretsOf(slow(s.syncSecrets)))))
	mux.HandleFunc("POST /v1/apps/{app}/secrets/deploy", s.kicks("api:secrets.deploy", s.deployer(slow(s.deploySecrets))))
	mux.HandleFunc("GET /v1/secrets", s.reader(s.list))
	mux.HandleFunc("GET /v1/secrets-export", s.deployer(s.exportSecrets))
	mux.HandleFunc("GET /v1/secrets-access", s.reader(s.getAccess))
	mux.HandleFunc("PUT /v1/secrets-access", s.deployer(s.putAccess))
	mux.HandleFunc("GET /v1/settings", s.reader(s.settingsView))
	mux.HandleFunc("GET /v1/secrets/{name}", s.deployer(s.get))
	mux.HandleFunc("PUT /v1/secrets/{name}", s.deployer(s.set))
	mux.HandleFunc("DELETE /v1/secrets/{name}", s.deployer(s.unset))
	mux.HandleFunc("POST /v1/secrets/deploy", s.kicks("api:secrets.deploy", s.deployer(slow(s.deployGlobalSecrets))))
	mux.HandleFunc("POST /v1/apps/{app}/deploy", s.kicks("api:deploy", s.deployer(slow(s.deploy))))
	mux.HandleFunc("POST /v1/apps/{app}/rollback", s.kicks("api:rollback", s.deployer(slow(s.rollback))))
	mux.HandleFunc("POST /v1/apps/{app}/create", s.kicks("api:create", s.deployer(slow(s.createApp))))
	mux.HandleFunc("POST /v1/apps/{app}/images/prune", s.deployer(slow(s.pruneImages)))
	mux.HandleFunc("POST /v1/registry/token", s.deployer(s.registryToken))
	mux.HandleFunc("POST /v1/apps/{app}/tokens", s.deployer(s.createToken))
	mux.HandleFunc("GET /v1/apps/{app}/tokens", s.reader(s.listTokens))
	mux.HandleFunc("DELETE /v1/apps/{app}/tokens/{id}", s.deployer(s.revokeToken))
	mux.HandleFunc("POST /v1/apps/{app}/scale", s.kicks("api:scale", s.deployer(slow(s.scale))))
	mux.HandleFunc("POST /v1/apps/{app}/restart", s.kicks("api:restart", s.deployer(s.restart)))
	mux.HandleFunc("POST /v1/apps/{app}/stop", s.kicks("api:stop", s.deployer(slow(s.power("stop")))))
	mux.HandleFunc("POST /v1/apps/{app}/start", s.kicks("api:start", s.deployer(slow(s.power("start")))))
	mux.HandleFunc("DELETE /v1/apps/{app}", s.kicks("api:destroy", s.deployer(slow(s.destroy))))
	mux.HandleFunc("GET /v1/apps/{app}/exec", s.deployer(s.exec))
	mux.HandleFunc("POST /v1/apps/{app}/exec", s.deployer(slow(s.execSandbox)))
	mux.HandleFunc("POST /v1/apps/{app}/redis", s.kicks("api:redis.attach", s.deployer(slow(s.attachRedis))))
	mux.HandleFunc("DELETE /v1/apps/{app}/redis", s.kicks("api:redis.detach", s.deployer(slow(s.detachRedis))))
	mux.HandleFunc("GET /v1/apps/{app}/volumes", s.reader(s.listVolumes))
	mux.HandleFunc("POST /v1/apps/{app}/volumes", s.kicks("api:volumes.create", s.deployer(s.createVolume)))
	mux.HandleFunc("DELETE /v1/apps/{app}/volumes/{volume}", s.kicks("api:volumes.destroy", s.deployer(s.destroyVolume)))
	mux.HandleFunc("POST /v1/tests/{test}/start", s.deployer(s.startTest))
	mux.HandleFunc("GET /v1/tests/{test}/runs/{execution}", s.reader(s.testRun))
	mux.HandleFunc("POST /v1/release", s.kicks("api:release", s.admin(slow(s.release))))
	mux.HandleFunc("POST /v1/apps/{app}/certs/{domain}", s.kicks("api:certs.add", s.deployer(slow(s.certRoute("certs.add", s.addCert)))))
	mux.HandleFunc("DELETE /v1/apps/{app}/certs/{domain}", s.kicks("api:certs.remove", s.deployer(slow(s.certRoute("certs.remove", s.removeCert)))))
	mux.HandleFunc("POST /v1/domains/sync", s.deployer(s.syncDomains))
	mux.HandleFunc("POST /v1/checks/login", s.reader(s.checkLogin))
	mux.HandleFunc("GET /download/{$}", s.downloadIndex)
	mux.HandleFunc("GET /download/{file}", s.download)
	mux.HandleFunc("GET /download/{version}/{file}", s.downloadVersion)
	s.dashboard(mux)
	return versioned(s.Version, s.onlyShipelle(mux))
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

func (s *Server) reader(h func(http.ResponseWriter, *http.Request, Caller)) http.HandlerFunc {
	return s.guard(Reader, h)
}

func (s *Server) deployer(h func(http.ResponseWriter, *http.Request, Caller)) http.HandlerFunc {
	return s.guard(Deployer, h)
}

func (s *Server) admin(h func(http.ResponseWriter, *http.Request, Caller)) http.HandlerFunc {
	return s.guard(Admin, h)
}

func (s *Server) guard(need Level, h func(http.ResponseWriter, *http.Request, Caller)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var caller Caller
		var err error
		if IsDeployToken(r.Header.Get("Authorization")) {
			caller, err = s.identifyDeployToken(r.Context(), r.Header.Get("Authorization"))
			if err == nil {
				err = tokenAllows(r, caller)
			}
		} else if isAgentCredential(r.Header.Get("Authorization")) {
			caller, err = s.identifyAgent(r.Context(), r.Header.Get("Authorization"))
			if err == nil {
				err = s.allow(caller.Name, need)
			}
		} else {
			caller, err = s.Auth.Identify(r)
			if err == nil {
				err = s.allow(caller.Name, need)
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
			if need != Reader {
				if msg := s.sandboxRefusal(r.Context(), app); msg != "" {
					s.Log.Warn("sandbox refused", "caller", caller.Name, "method", r.Method, "path", r.URL.Path, "reason", msg)
					fail(w, http.StatusConflict, msg)
					return
				}
			}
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
