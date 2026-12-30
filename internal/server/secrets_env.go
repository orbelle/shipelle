package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/orbelle/shipelle/internal/apps"
	"maps"
	"net/http"
	"path"
	"slices"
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
	own    []string
}

type storedSecret struct {
	name, value string
}

func (s *Server) scopeSecrets(ctx context.Context, scope string, named ...string) ([]storedSecret, error) {
	prefix := scope + "--"
	full, err := s.Vault.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	listed := map[string]bool{}
	for _, f := range full {
		listed[strings.TrimPrefix(f, prefix)] = true
	}
	names := slices.Concat(slices.Collect(maps.Keys(listed)), named)
	slices.Sort(names)
	out := []storedSecret{}
	for _, name := range slices.Compact(names) {
		if secretname.CheckSecret(name) != nil || name == authSecret {
			continue
		}
		value, err := s.readStored(ctx, scope, name, listed[name])
		if errors.Is(err, ErrSecretNotFound) {
			if listed[name] {
				s.Log.Warn("secrets.removed", "app", scope, "name", name, "reason", "the Key Vault still lists it, and it is removed")
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, storedSecret{name, value})
	}
	return out, nil
}

func (s *Server) readStored(ctx context.Context, scope, name string, listed bool) (string, error) {
	full := scope + "--" + name
	every := s.waiting().secretEvery
	until := time.Now().Add(s.waiting().secretRead)
	for {
		value, err := s.Vault.Get(ctx, full)
		if err == nil {
			return value, nil
		}
		if errors.Is(err, ErrSecretNotFound) && (!listed || s.Vault.removed(ctx, full)) {
			return "", ErrSecretNotFound
		}
		if !time.Now().Add(every).Before(until) || pause(ctx, every) != nil {
			return "", fmt.Errorf("secret %s of %s is stored in env %s, but the Key Vault does not give it: %v; try again, and if it stays so, set it again or unset it", name, scope, s.Env, err)
		}
	}
}

func (s *Server) storeListed(ctx context.Context, scope, name, value string) (listed bool, err error) {
	full := secretname.Vault(scope, name)
	_, since, had := s.Vault.get(ctx, full)
	var removed int64
	if had != nil {
		stale, err := s.Vault.items(ctx, full)
		if err != nil {
			return false, err
		}
		for _, i := range stale {
			if path.Base(i.ID) == full {
				removed = i.Attributes.Updated
			}
		}
	}
	updated, err := s.Vault.put(ctx, full, value)
	if err != nil {
		return false, err
	}
	if had != nil || since == 0 {
		since = updated
	}
	every := s.waiting().secretEvery
	until := time.Now().Add(s.waiting().secretListed)
	for {
		items, err := s.Vault.items(ctx, full)
		if err == nil && since > 0 && slices.ContainsFunc(items, func(i secretItem) bool {
			return path.Base(i.ID) == full && i.Attributes.Updated >= since && i.Attributes.Updated > removed
		}) {
			return true, nil
		}
		if !time.Now().Add(every).Before(until) || pause(ctx, every) != nil {
			return false, nil
		}
	}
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

func (s *Server) appSecrets(ctx context.Context, app string, named ...string) (appSecretSet, error) {
	own, err := s.scopeSecrets(ctx, app, named...)
	if err != nil {
		return appSecretSet{}, err
	}
	ownNames := []string{}
	for _, o := range own {
		ownNames = append(ownNames, o.name)
	}
	globals, err := s.scopeSecrets(ctx, secretname.Global, slices.DeleteFunc(slices.Clone(named), func(n string) bool { return slices.Contains(ownNames, n) })...)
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
	set := appSecretSet{Config: []map[string]string{}, Env: []any{}, Names: []string{}, Vars: []string{}, own: ownNames}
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

func (set appSecretSet) given(files bool) []string {
	return slices.DeleteFunc(slices.Clone(set.Names), func(n string) bool {
		_, env := secretname.EnvName(n)
		return !env && !files
	})
}

func secretsIn(config map[string]any) []string {
	var names []string
	list, _ := config["secrets"].([]any)
	for _, e := range list {
		m, _ := e.(map[string]any)
		if n, ok := m["name"].(string); ok {
			names = append(names, n)
		}
	}
	return names
}

func (s *Server) lastDeclared(ctx context.Context, app string) ([]string, error) {
	kept, err := s.readConfigs(ctx, app)
	if err != nil || len(kept) == 0 {
		return nil, err
	}
	cfg, err := appconfig.Parse(kept[len(kept)-1].Config, s.Env)
	if err != nil {
		s.Log.Warn("secrets.declared", "app", app, "error", err.Error())
	}
	return cfg.Secrets, nil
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
	given    []string
	revision string
	status   int
}

func (s *Server) rollSecrets(ctx context.Context, app string, named ...string) (rolled, error) {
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
	declared, err := s.lastDeclared(ctx, app)
	if err != nil {
		return rolled{}, &rollRefusal{http.StatusBadGateway, err.Error()}
	}
	set, err := s.appSecrets(ctx, app, slices.Concat(named, declared, secretsIn(def.Properties.Configuration))...)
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
	return rolled{set: set, given: set.given(slices.ContainsFunc(containers, mounted)), revision: app + "--" + suffix, status: status}, nil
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
	s.audit("secrets.deploy", caller, app, "names", res.given, "revision", res.revision)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "names": res.set.Names, "secrets": res.given, "vars": res.set.Vars, "revision": res.revision, "state": state(res.status)})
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
