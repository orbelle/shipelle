package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/orbelle/shipelle/internal/apps"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/secretname"
)

const maxAppSecrets = 100

type appSecretSet struct {
	Config []map[string]string
	Env    []any
	Names  []string
	Vars   []string
}

type storedSecret struct {
	name, value string
}

func (s *Server) scopeSecrets(ctx context.Context, scope string) ([]storedSecret, error) {
	prefix := scope + "--"
	full, err := s.Vault.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	sort.Strings(full)
	out := []storedSecret{}
	for _, f := range full {
		name := strings.TrimPrefix(f, prefix)
		if secretname.CheckSecret(name) != nil || name == authSecret {
			continue
		}
		value, err := s.Vault.Get(ctx, f)
		if errors.Is(err, ErrSecretNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, storedSecret{name, value})
	}
	return out, nil
}

func sourceOf(scope string) string {
	if scope == secretname.Global {
		return "global"
	}
	return "app"
}

func secretEntry(name, value, source string) map[string]string {
	sum := sha256.Sum256([]byte(value))
	entry := map[string]string{"name": name, "digest": hex.EncodeToString(sum[:])[:12], "source": source}
	if env, ok := secretname.EnvName(name); ok {
		entry["env"] = env
	}
	return entry
}

func (s *Server) appSecrets(ctx context.Context, app string) (appSecretSet, error) {
	globals, err := s.scopeSecrets(ctx, secretname.Global)
	if err != nil {
		return appSecretSet{}, err
	}
	own, err := s.scopeSecrets(ctx, app)
	if err != nil {
		return appSecretSet{}, err
	}
	values := map[string]string{}
	for _, g := range globals {
		values[g.name] = g.value
	}
	for _, o := range own {
		values[o.name] = o.value
	}
	names := make([]string, 0, len(values))
	for n := range values {
		names = append(names, n)
	}
	sort.Strings(names)
	set := appSecretSet{Config: []map[string]string{}, Env: []any{}, Names: []string{}, Vars: []string{}}
	for _, name := range names {
		set.Config = append(set.Config, map[string]string{"name": name, "value": values[name]})
		set.Names = append(set.Names, name)
		if env, ok := secretname.EnvName(name); ok {
			set.Env = append(set.Env, map[string]string{"name": env, "secretRef": name})
			set.Vars = append(set.Vars, env)
		}
	}
	if len(set.Config) > maxAppSecrets {
		return appSecretSet{}, fmt.Errorf("app %s has %d secrets, at most %d", app, len(set.Config), maxAppSecrets)
	}
	return set, nil
}

func envEntry(e any) (string, bool) {
	switch m := e.(type) {
	case map[string]any:
		name, _ := m["name"].(string)
		ref, _ := m["secretRef"].(string)
		return name, ref != ""
	case map[string]string:
		return m["name"], m["secretRef"] != ""
	}
	return "", false
}

func withSecretEnv(c map[string]any, env []any) {
	taken := map[string]bool{}
	for _, e := range env {
		name, _ := envEntry(e)
		taken[name] = true
	}
	old, _ := c["env"].([]any)
	out := []any{}
	for _, e := range old {
		if name, ref := envEntry(e); !ref && !taken[name] {
			out = append(out, e)
		}
	}
	c["env"] = append(out, env...)
}

type rollRefusal struct {
	status int
	msg    string
}

func (e *rollRefusal) Error() string {
	return e.msg
}

type rolled struct {
	set      appSecretSet
	revision string
	status   int
}

func (s *Server) rollSecrets(ctx context.Context, app string) (rolled, error) {
	var def appDefinition
	if err := s.ARM.Get(ctx, appPath(app), appsAPI, &def); err != nil {
		return rolled{}, s.orSandbox(ctx, "deploy secrets into", app, err)
	}
	if by := apps.Protection(app, def.Tags, s.Self); by != "" {
		return rolled{}, &rollRefusal{http.StatusConflict, protectedMessage("deploy secrets into", app, by)}
	}
	containers := def.Properties.Template.Containers
	if len(containers) == 0 {
		return rolled{}, &rollRefusal{http.StatusBadGateway, "app " + app + " has no containers"}
	}
	set, err := s.appSecrets(ctx, app)
	if err != nil {
		return rolled{}, &rollRefusal{http.StatusBadGateway, err.Error()}
	}
	config := def.Properties.Configuration
	if config == nil {
		config = map[string]any{}
	}
	secrets, scope, err := s.withSignIn(ctx, def.Tags[accessTag] == appconfig.Private, set)
	if err != nil {
		return rolled{}, &rollRefusal{signInStatus(err), "app " + app + " is private: " + err.Error()}
	}
	config["secrets"] = secrets
	for _, c := range containers {
		withSecretEnv(c, set.Env)
	}
	suffix := revisionSuffix(time.Now())
	template := map[string]any{"containers": containers, "revisionSuffix": suffix}
	withInits(template, def.Properties.Template.InitContainers, containers)
	if def.Properties.Template.Volumes != nil {
		template["volumes"] = scopeSecretsVolume(def.Properties.Template.Volumes, scope)
	}
	status, err := s.ARM.Do(ctx, http.MethodPatch, appPath(app), appsAPI, map[string]any{"properties": map[string]any{"configuration": config, "template": template}}, nil)
	if err != nil {
		return rolled{}, err
	}
	volumes, _ := template["volumes"].([]map[string]any)
	if err := s.followApp(ctx, app, def.Tags, containers, volumes, set.Config); err != nil {
		return rolled{}, err
	}
	return rolled{set: set, revision: app + "--" + suffix, status: status}, nil
}

func (s *Server) deploySecrets(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	if s.failProtected(w, "secrets.deploy", app, caller, protectedRefusal("deploy secrets into", app, apps.SelfProtection(app, s.Self))) {
		return
	}
	res, err := s.rollSecrets(r.Context(), app)
	var refused *rollRefusal
	switch {
	case errors.As(err, &refused):
		s.Log.Warn("secrets.deploy refused", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "reason", refused.msg)
		fail(w, refused.status, refused.msg)
		return
	case err != nil:
		s.armFail(w, "secrets.deploy", app, caller, err)
		return
	}
	s.audit("secrets.deploy", caller, app, "names", res.set.Names, "revision", res.revision)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "names": res.set.Names, "vars": res.set.Vars, "revision": res.revision, "state": state(res.status)})
}

func (s *Server) deployGlobalSecrets(w http.ResponseWriter, r *http.Request, caller Caller) {
	var targets []string
	skipped := []map[string]string{}
	err := s.ARM.List(r.Context(), "/providers/Microsoft.App/containerApps", appsAPI, func(raw json.RawMessage) error {
		var a struct {
			Name string            `json:"name"`
			Tags map[string]string `json:"tags"`
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		if a.Tags["ManagedBy"] != DeployedBy || secretname.CheckApp(a.Name) != nil {
			return nil
		}
		if by := apps.Protection(a.Name, a.Tags, s.Self); by != "" {
			if a.Name != s.Self {
				skipped = append(skipped, map[string]string{"app": a.Name, "skipped": "protected (" + by + ")"})
			}
			return nil
		}
		targets = append(targets, a.Name)
		return nil
	})
	if err != nil {
		s.armFail(w, "secrets.deploy.global", "", caller, err)
		return
	}
	sort.Strings(targets)
	results := []map[string]string{}
	failed := 0
	for _, app := range targets {
		res, err := s.rollSecrets(r.Context(), app)
		if err != nil {
			failed++
			s.Log.Error("secrets.deploy.global", "caller", caller.Name, "app", app, "error", err.Error())
			results = append(results, map[string]string{"app": app, "error": err.Error()})
			continue
		}
		results = append(results, map[string]string{"app": app, "revision": res.revision})
	}
	s.audit("secrets.deploy.global", caller, "", "apps", targets, "failed", failed, "skipped", len(skipped))
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "apps": results, "failed": failed, "skipped": skipped})
}
