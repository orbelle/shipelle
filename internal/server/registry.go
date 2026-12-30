package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/arm"
)

const (
	registryAPI       = "2023-07-01"
	PushScopeMap      = "shipelle-apps-push"
	PushTokenPrefix   = "shipellepush-"
	PushTokenTTL      = time.Hour
	DeleteScopeMap    = "shipelle-apps-delete"
	DeleteTokenPrefix = "shipelledel-"
	DeleteTokenTTL    = 10 * time.Minute
	AppsRepoPrefix    = "apps/"
	LimitScopePrefix  = "shipelle-limit-"

	SharedImagesSetting = "SHIPELLE_SERVER_SHARED_IMAGES"
	maxSharedImages     = 100
)

var (
	repositoryName = regexp.MustCompile(`^[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*)*$`)
	limitScopeName = regexp.MustCompile(`^` + LimitScopePrefix + `[0-9a-f]{32}$`)
)

type Registry struct {
	Server  string
	DataURL string
	HTTP    *http.Client
	Every   time.Duration
	Now     func() time.Time
	Shared  []string
}

func parseSharedImages(raw, registry string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	repos := strings.Split(raw, ",")
	if len(repos) > maxSharedImages {
		return nil, fmt.Errorf("%s names %d repositories: it has at most %d", SharedImagesSetting, len(repos), maxSharedImages)
	}
	for i, repo := range repos {
		repo = strings.TrimSpace(repo)
		switch {
		case repo == "":
			return nil, fmt.Errorf("%s: %q has an empty name: write <repository>,<repository>, such as apps/base,tools/build", SharedImagesSetting, raw)
		case registry != "" && strings.HasPrefix(repo, registry+"/"):
			return nil, fmt.Errorf("%s: %q begins with the registry: write only the repository, such as apps/base", SharedImagesSetting, repo)
		case !repositoryName.MatchString(repo):
			return nil, fmt.Errorf("%s: %q is not the whole name of a repository, such as apps/base: lowercase, without a tag or a pattern", SharedImagesSetting, repo)
		case slices.Contains(repos[:i], repo):
			return nil, fmt.Errorf("%s names %s twice", SharedImagesSetting, repo)
		}
		repos[i] = repo
	}
	slices.Sort(repos)
	return repos, nil
}

func (r Registry) shares(app string) bool {
	return slices.Contains(r.Shared, AppsRepoPrefix+app)
}

func (r Registry) dataURL() string {
	if r.DataURL != "" {
		return strings.TrimRight(r.DataURL, "/")
	}
	return "https://" + r.Server
}

func (r Registry) URLOf(server string) string {
	if sameRegistry(server, r.Server) {
		return r.dataURL()
	}
	return "https://" + server
}

func (r Registry) client() *http.Client {
	if r.HTTP != nil {
		return r.HTTP
	}
	return http.DefaultClient
}

func (r Registry) name() string {
	return strings.SplitN(r.Server, ".", 2)[0]
}

func (r Registry) path() string {
	return "/providers/Microsoft.ContainerRegistry/registries/" + r.name()
}

func (r Registry) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r Registry) every() time.Duration {
	if r.Every > 0 {
		return r.Every
	}
	return time.Second
}

func (r Registry) Repository(app string) string {
	return r.Server + "/" + AppsRepoPrefix + app
}

func pushTokenExpiry(name string) (time.Time, bool) {
	rest, ok := strings.CutPrefix(name, PushTokenPrefix)
	if !ok {
		rest, ok = strings.CutPrefix(name, DeleteTokenPrefix)
	}
	if !ok {
		return time.Time{}, false
	}
	stamp, _, _ := strings.Cut(rest, "-")
	sec, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(sec, 0), true
}

func (s *Server) noRegistry(w http.ResponseWriter) bool {
	if s.Registry.Server != "" {
		return false
	}
	fail(w, http.StatusConflict, "env "+s.Env+" has no registry of its own (SHIPELLE_SERVER_REGISTRY)")
	return true
}

func (s *Server) registryFail(w http.ResponseWriter, action string, caller Caller, err error) {
	s.Log.Error(action, "caller", caller.Name, "registry", s.Registry.Server, "error", err.Error())
	msg := err.Error()
	if errors.Is(err, arm.ErrNotFound) {
		msg = "the registry " + s.Registry.name() + " is not in env " + s.Env + " yet: " + msg
	}
	fail(w, http.StatusBadGateway, msg)
}

func (s *Server) removeExpiredTokens(ctx context.Context, caller Caller) []string {
	now := s.Registry.now()
	var expired []string
	err := s.ARM.List(ctx, s.Registry.path()+"/tokens", registryAPI, func(raw json.RawMessage) error {
		var t struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &t); err != nil {
			return err
		}
		if exp, ok := pushTokenExpiry(t.Name); ok && exp.Before(now) {
			expired = append(expired, t.Name)
		}
		return nil
	})
	if err != nil {
		s.Log.Warn("registry.token cleanup", "caller", caller.Name, "error", err.Error())
		return nil
	}
	removed := []string{}
	for _, n := range expired {
		if _, err := s.ARM.Do(ctx, http.MethodDelete, s.Registry.path()+"/tokens/"+n, registryAPI, nil, nil); err != nil {
			s.Log.Warn("registry.token cleanup", "caller", caller.Name, "token", n, "error", err.Error())
			continue
		}
		removed = append(removed, n)
	}
	return removed
}

func (s *Server) registryToken(w http.ResponseWriter, r *http.Request, caller Caller) {
	if s.noRegistry(w) {
		return
	}
	app, m := caller.TokenApp, pushScopeMap()
	var leftOut []leftOutApp
	if caller.Apps != nil {
		app = r.URL.Query().Get("app")
		var err error
		if m, leftOut, err = s.limitedSignIn(r.Context(), caller, app); err != nil {
			s.armFail(w, "registry.token", app, caller, err)
			return
		}
	}
	if caller.TokenApp != "" {
		m = appScopeMap(app, s.Registry.Shared)
	}
	removed := s.removeExpiredTokens(r.Context(), caller)
	s.dropLimitScopeMaps(r.Context(), caller, m.name)
	name, username, password, expires, err := s.issueToken(r.Context(), PushTokenPrefix, m, PushTokenTTL)
	if err != nil {
		if r.Context().Err() == nil {
			s.registryFail(w, "registry.token", caller, err)
		}
		return
	}
	written, read := m.repositories()
	answer := map[string]any{"env": s.Env, "registry": s.Registry.Server, "username": username, "password": password, "expires": expires.Format(time.RFC3339), "repositories": strings.Join(written, ", ")}
	attrs := []any{"registry", s.Registry.Server, "token", name, "scopeMap", m.name, "repositories", answer["repositories"], "expires", answer["expires"], "removedExpired", removed}
	if len(read) > 0 {
		answer["readOnly"] = read
		attrs = append(attrs, "readOnly", read)
	}
	if len(leftOut) > 0 {
		answer["leftOut"] = leftOut
		attrs = append(attrs, "leftOut", leftOut)
	}
	s.audit("registry.token", caller, app, attrs...)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, answer)
}

func (s *Server) limitedSignIn(ctx context.Context, caller Caller, app string) (scopeMap, []leftOutApp, error) {
	names := caller.Apps
	if app != "" {
		if err := s.withinLimit(caller.entry(), target{about: aboutPathApp, app: app, open: true}); err != nil {
			return scopeMap{}, nil, err
		}
		names = []string{app}
	}
	open, leftOut, err := s.openToLimited(ctx, names...)
	if err != nil {
		return scopeMap{}, nil, err
	}
	if len(open) == 0 && (app != "" || len(s.Registry.Shared) == 0) {
		reasons := make([]string, len(leftOut))
		for i, l := range leftOut {
			reasons[i] = l.Reason
		}
		return scopeMap{}, nil, &AuthError{Status: http.StatusForbidden, Reason: strings.Join(reasons, "; and ")}
	}
	return limitScopeMap(open, s.Registry.Shared), leftOut, nil
}

func (s *Server) dropLimitScopeMaps(ctx context.Context, caller Caller, keep string) {
	if !s.signIns.TryLock() {
		return
	}
	defer s.signIns.Unlock()
	warn := func(err error, attrs ...any) {
		if err != nil && !errors.Is(err, arm.ErrNotFound) {
			s.Log.Warn("registry.scopeMap cleanup", append([]any{"caller", caller.Name, "error", err.Error()}, attrs...)...)
		}
	}
	needed := map[string]bool{keep: true}
	for _, p := range s.People {
		if p.Apps != nil && p.Level >= Deployer {
			needed[limitScopeMap(p.Apps, s.Registry.Shared).name] = true
		}
	}
	var unneeded []string
	err := s.ARM.List(ctx, s.Registry.path()+"/scopeMaps", registryAPI, func(raw json.RawMessage) error {
		var m struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			return err
		}
		if limitScopeName.MatchString(m.Name) && !needed[m.Name] {
			unneeded = append(unneeded, m.Name)
		}
		return nil
	})
	if err != nil || len(unneeded) == 0 {
		warn(err)
		return
	}
	used, err := s.tokenScopeMaps(ctx)
	if err != nil {
		warn(err)
		return
	}
	for _, name := range unneeded {
		if len(used[name]) == 0 {
			_, err := s.ARM.Do(ctx, http.MethodDelete, s.Registry.path()+"/scopeMaps/"+name, registryAPI, nil, nil)
			warn(err, "scopeMap", name)
		}
	}
}

func (s *Server) tokenScopeMaps(ctx context.Context) (map[string][]string, error) {
	out := map[string][]string{}
	err := s.ARM.List(ctx, s.Registry.path()+"/tokens", registryAPI, func(raw json.RawMessage) error {
		var t struct {
			Name       string `json:"name"`
			Properties struct {
				ScopeMapID string `json:"scopeMapId"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &t); err != nil {
			return err
		}
		id := t.Properties.ScopeMapID
		m := strings.ToLower(id[strings.LastIndex(id, "/")+1:])
		out[m] = append(out[m], t.Name)
		return nil
	})
	return out, err
}

func AppScopeMap(app string) string {
	return "shipelle-app-" + app + "-push"
}

const (
	registryRoleHint = "the shipelle server's identity needs the custom role Registry token issuer on the registry: see docs/install.md"
)

type scopeMap struct {
	name        string
	description string
	rights      []right
	compared    bool
}

type right struct {
	repository string
	actions    []string
}

var (
	pushActions   = []string{"content/read", "content/write", "metadata/read"}
	pullActions   = []string{"content/read", "metadata/read"}
	deleteActions = []string{"content/delete", "content/read", "metadata/read"}
)

func (m scopeMap) actions() []string {
	var out []string
	for _, r := range m.rights {
		for _, a := range r.actions {
			out = append(out, "repositories/"+r.repository+"/"+a)
		}
	}
	return out
}

func (m scopeMap) repositories() (written, read []string) {
	for _, r := range m.rights {
		if slices.Contains(r.actions, "content/write") {
			written = append(written, r.repository)
		} else {
			read = append(read, r.repository)
		}
	}
	return written, read
}

func (m scopeMap) grants(actions []string) bool {
	sorted := func(in []string) []string {
		out := make([]string, len(in))
		for i, a := range in {
			out[i] = strings.ToLower(a)
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(sorted(actions), sorted(m.actions()))
}

func appRights(names, shared []string) []right {
	var out []right
	written := map[string]bool{}
	for _, app := range names {
		written[AppsRepoPrefix+app] = true
		out = append(out, right{AppsRepoPrefix + app, pushActions})
	}
	for _, repo := range shared {
		if !written[repo] {
			out = append(out, right{repo, pullActions})
		}
	}
	return out
}

func limitScopeMap(names, shared []string) scopeMap {
	m := scopeMap{
		description: "Push to the apps of a limited entry and pull the shared images, for shipelle auth docker. Made and removed by the shipelle server.",
		rights:      appRights(names, shared),
		compared:    true,
	}
	actions := m.actions()
	slices.Sort(actions)
	sum := sha256.Sum256([]byte(strings.Join(actions, "\n")))
	m.name = LimitScopePrefix + hex.EncodeToString(sum[:16])
	return m
}

func pushScopeMap() scopeMap {
	return scopeMap{
		name:        PushScopeMap,
		description: "Push to every app's repository, for shipelle auth docker. Made by the shipelle server.",
		rights:      []right{{AppsRepoPrefix + "*", pushActions}},
	}
}

func deleteScopeMap() scopeMap {
	return scopeMap{
		name:        DeleteScopeMap,
		description: "Delete an app's repository when the app is destroyed, and its old images on request. Made by the shipelle server.",
		rights:      []right{{AppsRepoPrefix + "*", deleteActions}},
	}
}

func appScopeMap(app string, shared []string) scopeMap {
	return scopeMap{
		name:        AppScopeMap(app),
		description: "Push to " + AppsRepoPrefix + app + " only, for shipelle deploy tokens of app " + app + ". Made and removed by the shipelle server.",
		rights:      appRights([]string{app}, shared),
		compared:    true,
	}
}

func (s *Server) ensureScopeMap(ctx context.Context, m scopeMap) error {
	p := s.Registry.path() + "/scopeMaps/" + m.name
	var existing struct {
		Properties struct {
			Actions []string `json:"actions"`
		} `json:"properties"`
	}
	err := s.ARM.Get(ctx, p, registryAPI, &existing)
	if err == nil && (!m.compared || m.grants(existing.Properties.Actions)) {
		return nil
	}
	if err != nil && !errors.Is(err, arm.ErrNotFound) {
		return fmt.Errorf("scope map %s: %w", m.name, err)
	}
	body := map[string]any{"properties": map[string]any{"description": m.description, "actions": m.actions()}}
	if _, err := s.ARM.Action(ctx, http.MethodPut, p, registryAPI, body, nil, s.Registry.every(), 60); err != nil {
		return fmt.Errorf("writing scope map %s: %w (%s)", m.name, err, registryRoleHint)
	}
	return nil
}

func (s *Server) dropAppScopeMap(ctx context.Context, app string) error {
	if s.Registry.Server == "" {
		return nil
	}
	name := AppScopeMap(app)
	used, err := s.tokenScopeMaps(ctx)
	if err != nil && !errors.Is(err, arm.ErrNotFound) {
		return err
	}
	for _, n := range used[name] {
		if _, err := s.ARM.Do(ctx, http.MethodDelete, s.Registry.path()+"/tokens/"+n, registryAPI, nil, nil); err != nil && !errors.Is(err, arm.ErrNotFound) {
			return err
		}
	}
	if _, err := s.ARM.Do(ctx, http.MethodDelete, s.Registry.path()+"/scopeMaps/"+name, registryAPI, nil, nil); err != nil && !errors.Is(err, arm.ErrNotFound) {
		return fmt.Errorf("%w (%s)", err, registryRoleHint)
	}
	return nil
}

func (s *Server) createApp(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	if s.noRegistry(w) {
		return
	}
	if s.failProtected(w, "app.create", app, caller, protectedRefusal("create", app, apps.SelfProtection(app, s.Self))) {
		return
	}
	var existing deployedApp
	deployed := true
	if err := s.ARM.Get(r.Context(), appPath(app), appsAPI, &existing); errors.Is(err, arm.ErrNotFound) {
		deployed = false
	} else if err != nil {
		s.armFail(w, "app.create", app, caller, err)
		return
	}
	if deployed && s.failProtected(w, "app.create", app, caller, protectedRefusal("create", app, apps.Protection(app, existing.Tags, s.Self))) {
		return
	}
	repo := s.Registry.Repository(app)
	s.audit("app.create", caller, app, "repository", repo, "deployed", deployed)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "registry": s.Registry.Server, "repository": repo, "deployed": deployed})
}

func (s *Server) issueToken(ctx context.Context, prefix string, m scopeMap, ttl time.Duration) (name, username, password string, expires time.Time, err error) {
	s.signIns.RLock()
	made := sync.OnceFunc(s.signIns.RUnlock)
	defer made()
	if err = s.ensureScopeMap(ctx, m); err != nil {
		return "", "", "", expires, err
	}
	expires = s.Registry.now().Add(ttl).UTC().Truncate(time.Second)
	suffix := make([]byte, 3)
	_, _ = rand.Read(suffix)
	name = prefix + strconv.FormatInt(expires.Unix(), 10) + "-" + hex.EncodeToString(suffix)
	scope := s.ARM.Scope.ID()
	tokenPath := s.Registry.path() + "/tokens/" + name
	body := map[string]any{"properties": map[string]any{"scopeMapId": scope + s.Registry.path() + "/scopeMaps/" + m.name, "status": "enabled"}}
	var created struct {
		Properties struct {
			ProvisioningState string `json:"provisioningState"`
		} `json:"properties"`
	}
	if _, err = s.ARM.Action(ctx, http.MethodPut, tokenPath, registryAPI, body, &created, s.Registry.every(), 60); err != nil {
		return name, "", "", expires, err
	}
	made()
	for i := 0; i < 60 && created.Properties.ProvisioningState != "" && !strings.EqualFold(created.Properties.ProvisioningState, "Succeeded"); i++ {
		if strings.EqualFold(created.Properties.ProvisioningState, "Failed") {
			break
		}
		select {
		case <-ctx.Done():
			return name, "", "", expires, ctx.Err()
		case <-time.After(s.Registry.every()):
		}
		if err = s.ARM.Get(ctx, tokenPath, registryAPI, &created); err != nil {
			return name, "", "", expires, err
		}
	}
	if st := created.Properties.ProvisioningState; st != "" && !strings.EqualFold(st, "Succeeded") {
		return name, "", "", expires, errors.New("token " + name + " is " + st)
	}
	var creds struct {
		Username  string `json:"username"`
		Passwords []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"passwords"`
	}
	gen := map[string]string{"tokenId": scope + tokenPath, "expiry": expires.Format(time.RFC3339), "name": "password1"}
	if _, err = s.ARM.Action(ctx, http.MethodPost, s.Registry.path()+"/generateCredentials", registryAPI, gen, &creds, s.Registry.every(), 60); err != nil {
		return name, "", "", expires, err
	}
	for _, p := range creds.Passwords {
		if p.Value != "" {
			password = p.Value
			break
		}
	}
	if password == "" {
		return name, "", "", expires, errors.New("Azure returned no password for token " + name)
	}
	username = creds.Username
	if username == "" {
		username = name
	}
	return name, username, password, expires, nil
}

func (s *Server) withDeleteToken(ctx context.Context, caller Caller, scope string, use func(bearer string) error) error {
	name, username, password, _, err := s.issueToken(ctx, DeleteTokenPrefix, deleteScopeMap(), DeleteTokenTTL)
	if name != "" {
		defer func() {
			dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if _, derr := s.ARM.Do(dctx, http.MethodDelete, s.Registry.path()+"/tokens/"+name, registryAPI, nil, nil); derr != nil && !errors.Is(derr, arm.ErrNotFound) {
				s.Log.Warn("registry.token cleanup", "caller", caller.Name, "token", name, "error", derr.Error())
			}
		}()
	}
	if err != nil {
		return fmt.Errorf("delete token: %w", err)
	}
	bearer, err := s.registryBearer(ctx, username, password, scope)
	if err != nil {
		return err
	}
	return use(bearer)
}

func (s *Server) removeRepository(ctx context.Context, caller Caller, app string) (string, error) {
	if s.Registry.Server == "" {
		return "", nil
	}
	removed := ""
	err := s.withDeleteToken(ctx, caller, "repository:"+AppsRepoPrefix+app+":delete", func(bearer string) error {
		var err error
		removed, err = s.deleteRepository(ctx, bearer, app)
		return err
	})
	return removed, err
}

func (s *Server) deleteRepository(ctx context.Context, bearer, app string) (string, error) {
	repo := AppsRepoPrefix + app
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, s.Registry.dataURL()+"/acr/v1/"+repo, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := s.Registry.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("registry delete: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	switch resp.StatusCode {
	case http.StatusOK, http.StatusAccepted, http.StatusNoContent:
		return s.Registry.Repository(app), nil
	case http.StatusNotFound:
		return "", nil
	}
	return "", fmt.Errorf("registry delete: %s", resp.Status)
}

func (s *Server) registryBearer(ctx context.Context, username, password, scope string) (string, error) {
	q := url.Values{"service": {s.Registry.Server}, "scope": {scope}}
	var last string
	for try := 0; try < 10; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(s.Registry.every()):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.Registry.dataURL()+"/oauth2/token?"+q.Encode(), nil)
		if err != nil {
			return "", err
		}
		req.SetBasicAuth(username, password)
		resp, err := s.Registry.client().Do(req)
		if err != nil {
			return "", fmt.Errorf("registry token exchange: %w", err)
		}
		var out struct {
			AccessToken string `json:"access_token"`
		}
		derr := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out)
		resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			last = resp.Status
			continue
		}
		if resp.StatusCode != http.StatusOK || derr != nil || out.AccessToken == "" {
			return "", fmt.Errorf("registry token exchange: %s", resp.Status)
		}
		return out.AccessToken, nil
	}
	return "", fmt.Errorf("registry token exchange: still %s after the new token's grace period", last)
}
