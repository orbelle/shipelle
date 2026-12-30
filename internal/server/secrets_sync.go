package server

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/orbelle/shipelle/internal/apps"
	"net/http"
	"sort"
	"time"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/secretname"
)

const (
	secretsVolume = "shipelle-secrets"
	SecretsMount  = "/mnt/secrets"
	maxSyncNames  = 100
)

type appDefinition struct {
	Tags       map[string]string `json:"tags"`
	Properties struct {
		Configuration map[string]any `json:"configuration"`
		Template      struct {
			Containers     []map[string]any `json:"containers"`
			InitContainers []map[string]any `json:"initContainers"`
			Volumes        []map[string]any `json:"volumes"`
		} `json:"template"`
	} `json:"properties"`
}

func mounted(c map[string]any) bool {
	mounts, _ := c["volumeMounts"].([]any)
	for _, m := range mounts {
		if mm, ok := m.(map[string]any); ok && mm["volumeName"] == secretsVolume && mm["mountPath"] == SecretsMount {
			return true
		}
	}
	return false
}

func scopeRefs(scope []string) []any {
	refs := make([]any, 0, len(scope))
	for _, n := range scope {
		refs = append(refs, map[string]any{"secretRef": n, "path": n})
	}
	return refs
}

func scopeSecretsVolume(volumes []map[string]any, scope []string) []map[string]any {
	if scope == nil {
		return volumes
	}
	for _, v := range volumes {
		if v["name"] == secretsVolume {
			v["secrets"] = scopeRefs(scope)
		}
	}
	return volumes
}

func withSecretsMount(containers, volumes []map[string]any, want bool) ([]map[string]any, []map[string]any) {
	outVolumes := []map[string]any{}
	for _, v := range volumes {
		if v["name"] != secretsVolume {
			outVolumes = append(outVolumes, v)
		}
	}
	if want {
		outVolumes = append(outVolumes, map[string]any{"name": secretsVolume, "storageType": "Secret"})
	}
	for _, c := range containers {
		old, _ := c["volumeMounts"].([]any)
		mounts := []any{}
		for _, m := range old {
			if mm, ok := m.(map[string]any); ok && mm["volumeName"] == secretsVolume {
				continue
			}
			mounts = append(mounts, m)
		}
		if want {
			mounts = append(mounts, map[string]any{"volumeName": secretsVolume, "mountPath": SecretsMount})
		}
		c["volumeMounts"] = mounts
	}
	return containers, outVolumes
}

func (s *Server) activeRevisions(ctx context.Context, app string) ([]string, error) {
	active := []string{}
	err := s.ARM.List(ctx, appPath(app)+"/revisions", appsAPI, func(raw json.RawMessage) error {
		var rev struct {
			Name       string `json:"name"`
			Properties struct {
				Active bool `json:"active"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &rev); err != nil {
			return err
		}
		if rev.Properties.Active {
			active = append(active, rev.Name)
		}
		return nil
	})
	return active, err
}

func (s *Server) restartActive(ctx context.Context, app string) ([]string, error) {
	active, err := s.activeRevisions(ctx, app)
	if err != nil {
		return nil, err
	}
	for _, rev := range active {
		if _, err := s.ARM.Do(ctx, http.MethodPost, appPath(app)+"/revisions/"+rev+"/restart", appsAPI, nil, nil); err != nil {
			return nil, err
		}
	}
	return active, nil
}

func (s *Server) declaredSecrets(ctx context.Context, w http.ResponseWriter, action string, caller Caller, app string, names []string) ([]map[string]string, bool) {
	secrets := []map[string]string{}
	var missing []string
	for _, n := range names {
		value, err := s.Vault.Get(ctx, secretname.Vault(app, n))
		switch {
		case errors.Is(err, ErrSecretNotFound):
			missing = append(missing, n)
			continue
		case err != nil:
			s.Log.Error(action, "caller", caller.Name, "app", app, "name", n, "error", err.Error())
			fail(w, http.StatusBadGateway, err.Error())
			return nil, false
		}
		secrets = append(secrets, map[string]string{"name": n, "value": value})
	}
	if len(missing) > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "app " + app + " declares secrets that are not set in env " + s.Env + " (shipelle secrets set " + app + " <name>)", "missing": missing})
		return nil, false
	}
	return secrets, true
}

func checkSecretNames(names []string) string {
	if len(names) > maxSyncNames {
		return "at most 100 secrets per app"
	}
	seen := map[string]bool{}
	for _, n := range names {
		if err := secretname.CheckSecret(n); err != nil {
			return n + ": " + err.Error()
		}
		if n == authSecret {
			return n + " is reserved for a private app's Entra sign-in"
		}
		if seen[n] {
			return n + " is declared twice"
		}
		seen[n] = true
	}
	return ""
}

func (s *Server) syncSecrets(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	var body struct {
		Names []string `json:"names"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Names == nil {
		fail(w, http.StatusBadRequest, "body must be {\"names\": [\"name\", ...]}, the secrets the app's deploy/app.toml declares")
		return
	}
	if msg := checkSecretNames(body.Names); msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	names := append([]string{}, body.Names...)
	sort.Strings(names)
	if s.failProtected(w, "secrets.sync", app, caller, protectedRefusal("sync secrets into", app, apps.SelfProtection(app, s.Self))) {
		return
	}
	if _, ok := s.declaredSecrets(r.Context(), w, "secrets.sync", caller, app, names); !ok {
		return
	}
	var def appDefinition
	if err := s.ARM.Get(r.Context(), appPath(app), appsAPI, &def); err != nil {
		s.armFail(w, "secrets.sync", app, caller, s.orSandbox(r.Context(), "sync secrets into", app, err))
		return
	}
	if s.failProtected(w, "secrets.sync", app, caller, protectedRefusal("sync secrets into", app, apps.Protection(app, def.Tags, s.Self))) {
		return
	}
	want := len(names) > 0
	containers := def.Properties.Template.Containers
	if len(containers) == 0 {
		fail(w, http.StatusBadGateway, "app "+app+" has no containers")
		return
	}
	set, err := s.appSecrets(r.Context(), app)
	if err != nil {
		s.Log.Error("secrets.sync", "caller", caller.Name, "app", app, "error", err.Error())
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	config := def.Properties.Configuration
	if config == nil {
		config = map[string]any{}
	}
	secrets, scope, err := s.withSignIn(r.Context(), def.Tags[accessTag] == appconfig.Private, set)
	if err != nil {
		s.Log.Error("secrets.sync", "caller", caller.Name, "app", app, "step", "sign-in secret", "error", err.Error())
		fail(w, signInStatus(err), "app "+app+" is private: "+err.Error())
		return
	}
	config["secrets"] = secrets
	cs, vs := withSecretsMount(containers, def.Properties.Template.Volumes, want)
	vs = scopeSecretsVolume(vs, scope)
	for _, c := range cs {
		withSecretEnv(c, set.Env)
	}
	suffix := revisionSuffix(time.Now())
	template := map[string]any{"containers": cs, "volumes": vs, "revisionSuffix": suffix}
	withInits(template, def.Properties.Template.InitContainers, cs)
	props := map[string]any{"configuration": config, "template": template}
	status, err := s.ARM.Do(r.Context(), http.MethodPatch, appPath(app), appsAPI, map[string]any{"properties": props}, nil)
	if err == nil {
		err = s.followApp(r.Context(), app, def.Tags, cs, vs, set.Config)
	}
	if err != nil {
		s.armFail(w, "secrets.sync", app, caller, err)
		return
	}
	revision := app + "--" + suffix
	s.audit("secrets.sync", caller, app, "names", names, "secrets", set.Names, "revision", revision)
	out := map[string]any{"env": s.Env, "app": app, "names": names, "vars": set.Vars, "newRevision": true, "revision": revision, "restarted": []string{}, "state": state(status)}
	if want {
		out["mount"] = SecretsMount
	}
	writeJSON(w, http.StatusOK, out)
}
