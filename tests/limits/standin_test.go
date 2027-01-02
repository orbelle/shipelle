package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/orbelle/shipelle/internal/pgadmin"
)

const (
	azurePath   = "/arm/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/providers/"
	standApps   = azurePath + "Microsoft.App/containerApps"
	standJobs   = azurePath + "Microsoft.App/jobs"
	standEnv    = azurePath + "Microsoft.App/managedEnvironments/dev-e2e-cae"
	standPG     = azurePath + "Microsoft.DBforPostgreSQL/flexibleServers"
	standDomain = "westeurope.azurecontainerapps.example.com"
	standPull   = "pull-client"
	serverAzure = "Bearer mi:mi-client:https://management.azure.com"
	scriptAzure = "az-token-of-the-operator"
	standEntra  = "11111111-2222-3333-4444-555555555555"
	standTenant = "66666666-7777-8888-9999-000000000000"
)

type breakage struct {
	ignored      bool
	untilRestart bool
	olderDrops   bool
	noNewStart   bool
	keepsApp     string
	otherIDs     bool
	crossPrivate bool
}

type standReplica struct {
	name    string
	app     *standApp
	env     map[string]string
	handler http.Handler
	closed  bool
}

type standRevision struct {
	name     string
	active   bool
	created  time.Time
	template map[string]any
	replica  *standReplica
}

type standApp struct {
	name      string
	doc       map[string]any
	secrets   map[string]string
	revisions []*standRevision
	stopped   bool
	private   bool
}

type standin struct {
	mu         sync.Mutex
	next       *httputil.ReverseProxy
	fake       string
	pulls      string
	noPostgres bool
	breaks     breakage
	apps       map[string]*standApp
	jobs       map[string]map[string]any
	tags       map[string]map[string]string
	manifests  map[string][]byte
	blobs      map[string]bool
	databases  map[string]bool
	roles      map[string]string
	members    map[string]map[string]string
	rolesLeft  string
	redirects  []string
	replicas   int
	writes     []string
	overrides  map[string]string
}

func merge(into, patch map[string]any) {
	for k, v := range patch {
		switch v := v.(type) {
		case nil:
			delete(into, k)
		case map[string]any:
			old, ok := into[k].(map[string]any)
			if !ok {
				old = map[string]any{}
				into[k] = old
			}
			merge(old, v)
		default:
			into[k] = v
		}
	}
}

func dig(v any, keys ...string) any {
	for _, k := range keys {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	return v
}

func say(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func azureNo(w http.ResponseWriter, status int, code string) {
	say(w, status, map[string]any{"error": map[string]string{"code": code}})
}

func copied(v map[string]any) map[string]any {
	b, _ := json.Marshal(v)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func (s *standin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, "/acr/"):
		s.acr(w, r)
		return
	case strings.HasSuffix(p, "/exec") && strings.Contains(p, "/containerApps/"):
		s.exec(w, r)
		return
	case strings.HasSuffix(p, "/executeCommand"):
		s.sandboxCommand(w, r)
		return
	case strings.HasPrefix(p, "/graph/"):
		s.graph(w, r)
		return
	}
	if strings.HasPrefix(p, "/arm/") {
		script := r.Header.Get("Authorization") == "Bearer "+scriptAzure
		if !script && r.Header.Get("Authorization") != serverAzure {
			azureNo(w, 401, "InvalidAuthenticationToken")
			return
		}
		if r.Method != http.MethodGet {
			s.mu.Lock()
			s.writes = append(s.writes, r.Method+" "+strings.TrimPrefix(p, azurePath))
			s.mu.Unlock()
		}
		switch {
		case p+"/providers/" == azurePath:
			say(w, 200, map[string]any{"location": "westeurope", "tags": map[string]string{"Environment": "dev"}})
			return
		case strings.HasPrefix(p, standApps):
			s.app(w, r)
			return
		case strings.HasPrefix(p, standJobs):
			s.job(w, r)
			return
		case strings.HasPrefix(p, standPG):
			s.postgres(w, r)
			return
		case p == standEnv:
			say(w, 200, map[string]any{"name": "dev-e2e-cae", "location": "westeurope", "properties": map[string]any{"defaultDomain": standDomain, "staticIp": "192.0.2.10"}})
			return
		case strings.HasPrefix(p, standEnv+"/managedCertificates/"):
			azureNo(w, 404, "ResourceNotFound")
			return
		}
		r.Header.Set("Authorization", serverAzure)
	}
	s.next.ServeHTTP(w, r)
}

func (s *standin) app(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, standApps), "/")
	if rel == "" {
		value := []any{map[string]any{"name": "shipelle", "tags": map[string]string{"ManagedBy": "terraform"}, "properties": map[string]any{}}}
		names := make([]string, 0, len(s.apps))
		for n := range s.apps {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			value = append(value, s.apps[n].shown())
		}
		say(w, 200, map[string]any{"value": value})
		return
	}
	parts := strings.Split(rel, "/")
	name := parts[0]
	if name == "shipelle" {
		self := httptest.NewRecorder()
		s.next.ServeHTTP(self, r)
		say(w, self.Code, json.RawMessage(strings.ReplaceAll(self.Body.String(), "sharedregistry", s.pulls)))
		return
	}
	a := s.apps[name]
	if r.Method == http.MethodPut && len(parts) == 1 || r.Method == http.MethodPatch && a != nil {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		status := 200
		if a == nil {
			a = &standApp{name: name, doc: map[string]any{"name": name}, secrets: map[string]string{}}
			s.apps[name] = a
			status = 201
		}
		s.change(a, body, r.URL.Query().Get("api-version"))
		say(w, status, a.shown())
		return
	}
	if a == nil {
		azureNo(w, 404, "ResourceNotFound")
		return
	}
	s.appCall(w, r, a, parts[1:])
}

func (s *standin) change(a *standApp, body map[string]any, version string) {
	template, _ := dig(body, "properties", "template").(map[string]any)
	if secrets, ok := dig(body, "properties", "configuration", "secrets").([]any); ok {
		a.secrets = map[string]string{}
		for _, v := range secrets {
			name, _ := dig(v, "name").(string)
			a.secrets[name], _ = dig(v, "value").(string)
		}
	}
	tags, _ := body["tags"].(map[string]any)
	if tags != nil {
		delete(a.doc, "tags")
	}
	merge(a.doc, copied(body))
	properties := a.doc["properties"].(map[string]any)
	configuration := properties["configuration"].(map[string]any)
	if version == olderAPI && s.breaks.olderDrops {
		delete(configuration, "identitySettings")
	}
	held, _ := dig(a.doc, "identity", "userAssignedIdentities").(map[string]any)
	for id := range held {
		held[id] = map[string]any{"clientId": standPull, "principalId": "pull-principal"}
	}
	merge(a.doc, map[string]any{"identity": map[string]any{"principalId": fmt.Sprintf("00000000-0000-0000-0000-%012x", len(a.name)*1000+int(a.name[len(a.name)-1]))}})
	if template != nil {
		s.revise(a, template)
	}
	single := configuration["activeRevisionsMode"] != "Multiple"
	for i, rev := range a.revisions {
		if single {
			rev.active = i == len(a.revisions)-1
		}
	}
	properties["provisioningState"] = "Succeeded"
	domain := standDomain
	if external, _ := dig(configuration, "ingress", "external").(bool); !external {
		domain = "internal." + domain
	}
	merge(configuration, map[string]any{"ingress": map[string]any{"fqdn": a.name + "." + domain}})
	properties["customDomainVerificationId"] = "VERIFY"
	if s.breaks.otherIDs {
		properties["customDomainVerificationId"] = "VERIFY-" + a.name
	}
}

func (s *standin) revise(a *standApp, template map[string]any) {
	suffix, _ := template["revisionSuffix"].(string)
	if suffix == "" {
		suffix = fmt.Sprintf("r%d", len(a.revisions)+1)
	}
	properties := a.doc["properties"].(map[string]any)
	rev := &standRevision{name: a.name + "--" + suffix, active: true, created: time.Now(), template: copied(properties["template"].(map[string]any))}
	rev.replica = s.replica(a, rev)
	a.revisions = append(slices.DeleteFunc(a.revisions, func(old *standRevision) bool { return old.name == rev.name }), rev)
	properties["latestRevisionName"], properties["latestReadyRevisionName"] = rev.name, rev.name
}

func (a *standApp) closed() bool {
	settings, _ := dig(a.doc, "properties", "configuration", "identitySettings").([]any)
	return slices.ContainsFunc(settings, func(v any) bool { return dig(v, "lifecycle") == "None" })
}

func (s *standin) replica(a *standApp, rev *standRevision) *standReplica {
	s.replicas++
	env := map[string]string{"IDENTITY_ENDPOINT": "http://identity/msi", "IDENTITY_HEADER": "header"}
	containers, _ := rev.template["containers"].([]any)
	vars, _ := dig(containers[0], "env").([]any)
	for _, v := range vars {
		name, _ := dig(v, "name").(string)
		value, _ := dig(v, "value").(string)
		if ref, ok := dig(v, "secretRef").(string); ok {
			value = a.secrets[ref]
		}
		env[name] = value
		if over := s.overrides[name]; over != "" && value != "" {
			env[name] = over
		}
	}
	r := &standReplica{name: fmt.Sprintf("%s-%d", rev.name, s.replicas), app: a, env: env, closed: a.closed()}
	r.handler = probeServer(func(k string) string { return env[k] })
	return r
}

func (a *standApp) shown() map[string]any {
	out := copied(a.doc)
	configuration, _ := dig(out, "properties", "configuration").(map[string]any)
	names := []any{}
	for n := range a.secrets {
		names = append(names, map[string]any{"name": n})
	}
	configuration["secrets"] = names
	if a.stopped {
		merge(out, map[string]any{"properties": map[string]any{"runningStatus": "Stopped"}})
	}
	return out
}

func (a *standApp) revision(name string) *standRevision {
	for _, rev := range a.revisions {
		if rev.name == name {
			return rev
		}
	}
	return nil
}

func (rev *standRevision) shown() map[string]any {
	replicas := 0
	if rev.active {
		replicas = 1
	}
	return map[string]any{"name": rev.name, "properties": map[string]any{
		"active": rev.active, "createdTime": rev.created.Format(time.RFC3339Nano), "replicas": replicas,
		"healthState": "Healthy", "runningState": "Running", "provisioningState": "Provisioned", "template": rev.template,
	}}
}

func (s *standin) appCall(w http.ResponseWriter, r *http.Request, a *standApp, rest []string) {
	what := r.Method + " " + strings.Join(rest, "/")
	var rev *standRevision
	if len(rest) > 1 && rest[0] == "revisions" {
		if rev = a.revision(rest[1]); rev == nil {
			azureNo(w, 404, "RevisionNotFound")
			return
		}
		what = r.Method + " " + strings.Join(append([]string{"revisions", "*"}, rest[2:]...), "/")
	}
	switch what {
	case "GET ":
		say(w, 200, a.shown())
	case "DELETE ":
		if s.breaks.keepsApp == a.name {
			azureNo(w, 500, "InternalServerError")
			return
		}
		delete(s.apps, a.name)
		w.WriteHeader(200)
	case "GET revisions":
		value := []any{}
		for _, rev := range a.revisions {
			value = append(value, rev.shown())
		}
		say(w, 200, map[string]any{"value": value})
	case "GET revisions/*":
		say(w, 200, rev.shown())
	case "GET revisions/*/replicas":
		endpoint := "http://fakeazure:8090/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/containerApps/" + a.name + "/revisions/" + rev.name + "/replicas/" + rev.replica.name + "/containers/" + a.name + "/logstream"
		say(w, 200, map[string]any{"value": []any{map[string]any{"name": rev.replica.name, "properties": map[string]any{"runningState": "Running", "containers": []any{map[string]any{"name": a.name, "logStreamEndpoint": endpoint}}}}}})
	case "POST revisions/*/restart":
		if !s.breaks.noNewStart {
			rev.replica = s.replica(a, rev)
		}
		w.WriteHeader(200)
	case "POST revisions/*/activate":
		rev.active = true
		w.WriteHeader(200)
	case "POST revisions/*/deactivate":
		rev.active = false
		w.WriteHeader(200)
	case "POST stop", "POST start":
		a.stopped = rest[0] == "stop"
		w.WriteHeader(200)
	case "POST getAuthToken":
		say(w, 200, map[string]any{"properties": map[string]string{"token": "aca-exec-" + a.name}})
	case "POST listCustomHostNameAnalysis":
		say(w, 200, map[string]any{"customDomainVerificationTest": "Failed"})
	case "PUT authConfigs/current":
		a.private = true
		say(w, 200, map[string]any{})
	case "DELETE authConfigs/current":
		a.private = false
		w.WriteHeader(200)
	default:
		azureNo(w, 404, "ResourceNotFound")
	}
}

func (s *standin) job(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, standJobs), "/")
	name, rest, _ := strings.Cut(rel, "/")
	job := s.jobs[name]
	switch {
	case rel == "":
		value := []any{}
		for _, j := range s.jobs {
			value = append(value, j)
		}
		say(w, 200, map[string]any{"value": value})
	case r.Method == http.MethodPut || r.Method == http.MethodPatch:
		if job == nil {
			job = map[string]any{"name": name, "identity": map[string]any{"principalId": "job-" + name}}
			s.jobs[name] = job
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		merge(job, body)
		merge(job, map[string]any{"properties": map[string]any{"provisioningState": "Succeeded"}})
		say(w, 200, job)
	case job == nil:
		azureNo(w, 404, "ResourceNotFound")
	case r.Method == http.MethodDelete:
		delete(s.jobs, name)
		w.WriteHeader(200)
	case rest == "executions":
		say(w, 200, map[string]any{"value": []any{}})
	default:
		say(w, 200, job)
	}
}

func (s *standin) postgres(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, standPG), "/")
	server := map[string]any{"name": "dev-pg", "properties": map[string]any{"fullyQualifiedDomainName": "dev-pg.postgres.database.azure.com", "state": "Ready"}}
	value := []any{}
	switch {
	case s.noPostgres:
	case rel == "":
		value = append(value, server)
	case rel == "dev-pg":
		say(w, 200, server)
		return
	case rel == "dev-pg/databases":
		for name := range s.databases {
			value = append(value, map[string]any{"name": name})
		}
	case rel != "dev-pg/backups":
		azureNo(w, 404, "ResourceNotFound")
		return
	}
	say(w, 200, map[string]any{"value": value})
}

type standAdmin struct{ s *standin }

func (a standAdmin) Create(_ context.Context, db string) (bool, error) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	had := a.s.databases[db]
	a.s.databases[db] = true
	return !had, nil
}

func (a standAdmin) Grant(_ context.Context, db string, p pgadmin.Principal, role string) error {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	if a.s.members[db] == nil {
		a.s.members[db] = map[string]string{}
	}
	a.s.members[db][p.Name], a.s.roles[p.Name] = role, p.ObjectID
	return nil
}

func (a standAdmin) Revoke(_ context.Context, db, principal string) (bool, error) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	_, had := a.s.members[db][principal]
	delete(a.s.members[db], principal)
	return had, nil
}

func (a standAdmin) Members(_ context.Context, db string) ([]pgadmin.Member, error) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	if !a.s.databases[db] {
		return nil, pgadmin.ErrNoDatabase
	}
	var out []pgadmin.Member
	for name, role := range a.s.members[db] {
		out = append(out, pgadmin.Member{Name: name, Role: role})
	}
	return out, nil
}

func (a standAdmin) Owner(_ context.Context, role string) (string, error) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	return a.s.roles[role], nil
}

func (a standAdmin) Drop(_ context.Context, role, _ string) (bool, error) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	_, had := a.s.roles[role]
	delete(a.s.roles, role)
	for _, m := range a.s.members {
		delete(m, role)
	}
	return had, nil
}

func (a standAdmin) Use(ctx context.Context, db string) (pgadmin.Use, error) {
	members, err := a.Members(ctx, db)
	return pgadmin.Use{Members: members}, err
}

func (a standAdmin) Delete(ctx context.Context, db string, allow func(pgadmin.Use) error) (pgadmin.Use, string, error) {
	use, err := a.Use(ctx, db)
	if err == nil {
		err = allow(use)
	}
	if err != nil {
		return use, "", err
	}
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	delete(a.s.databases, db)
	delete(a.s.members, db)
	return use, a.s.rolesLeft, nil
}

type standNetwork struct {
	s    *standin
	from *standReplica
}

func recorded(req *http.Request, serve http.HandlerFunc) *http.Response {
	rec := httptest.NewRecorder()
	serve(rec, req)
	resp := rec.Result()
	resp.Request = req
	return resp
}

func (n standNetwork) RoundTrip(req *http.Request) (*http.Response, error) {
	host := req.URL.Hostname()
	switch {
	case host == "fakeazure" && n.from == nil:
		return http.DefaultTransport.RoundTrip(req)
	case host == "fakeazure":
		return recorded(req, n.blob), nil
	case host == "127.0.0.1":
		return recorded(req, n.from.handler.ServeHTTP), nil
	case host == "identity":
		return recorded(req, n.identity), nil
	}
	name, _, _ := strings.Cut(host, ".")
	n.s.mu.Lock()
	a := n.s.apps[name]
	var to *standReplica
	private := false
	if a != nil && !a.stopped && len(a.revisions) > 0 {
		to, private = a.revisions[len(a.revisions)-1].replica, a.private && req.URL.Scheme == "https"
	}
	open := n.s.breaks.crossPrivate && req.Header.Get("Authorization") != ""
	n.s.mu.Unlock()
	if to == nil {
		return nil, fmt.Errorf("no app %s in the network", name)
	}
	if private && !open {
		return recorded(req, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "" {
				w.WriteHeader(401)
				return
			}
			w.Header().Set("Location", "https://login.example.com/authorize?client_id="+standEntra)
			w.WriteHeader(302)
		}), nil
	}
	return recorded(req, to.handler.ServeHTTP), nil
}

func (n standNetwork) identity(w http.ResponseWriter, r *http.Request) {
	n.s.mu.Lock()
	defer n.s.mu.Unlock()
	closed := n.from.app.closed()
	if n.s.breaks.untilRestart {
		closed = n.from.closed
	}
	if r.URL.Query().Get("client_id") == standPull && closed && !n.s.breaks.ignored {
		say(w, 400, map[string]string{"error": "no managed identity"})
		return
	}
	say(w, 200, map[string]string{"access_token": "secret-token-of-" + n.from.app.name + "-" + r.URL.Query().Get("client_id")})
}

func (n standNetwork) blob(w http.ResponseWriter, r *http.Request) {
	key := n.from.env["AZURE_STORAGE_SAS_TOKEN"]
	if key == "" || !strings.HasSuffix(r.URL.RawQuery, key) || strings.TrimPrefix(r.URL.Path, "/blob/") != n.from.env["BUCKET_NAME"] {
		w.WriteHeader(403)
		return
	}
	w.WriteHeader(200)
}

func (s *standin) proberOf(rep *standReplica) prober {
	p := newProber(func(k string) string { return rep.env[k] })
	p.http.Transport = standNetwork{s, rep}
	return p
}

func (s *standin) exec(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	name, revision := parts[5], parts[7]
	s.mu.Lock()
	var rep *standReplica
	if a := s.apps[name]; a != nil && a.revision(revision) != nil && a.revision(revision).active {
		rep = a.revision(revision).replica
	}
	s.mu.Unlock()
	if rep == nil || r.URL.Query().Get("command") != probePath || r.Header.Get("Authorization") != "Bearer aca-exec-"+name {
		azureNo(w, 404, "NoReplica")
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	var line []byte
	for !bytes.HasSuffix(line, []byte("\n")) {
		_, b, err := c.Read(r.Context())
		if err != nil {
			return
		}
		if len(b) > 2 && b[0] == 0 && b[1] == 0 {
			line = append(line, b[2:]...)
		}
	}
	var out bytes.Buffer
	_ = s.proberOf(rep).answer(bytes.NewReader(line), &out)
	_ = c.Write(r.Context(), websocket.MessageBinary, append([]byte{0, 1}, out.Bytes()...))
	_ = c.Close(websocket.StatusNormalClosure, "")
}

func (s *standin) sandboxCommand(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.Command != probePath || len(body.Args) != 2 {
		azureNo(w, 400, "BadCommand")
		return
	}
	var out bytes.Buffer
	rep := &standReplica{app: &standApp{name: "box"}, env: map[string]string{}}
	_ = s.proberOf(rep).answer(strings.NewReader(body.Args[1]+"\n"), &out)
	say(w, 200, map[string]any{"exitCode": 0, "stdout": out.String()})
}

func (s *standin) graph(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == http.MethodPatch {
		var body struct {
			Web struct {
				RedirectURIs []string `json:"redirectUris"`
			} `json:"web"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.redirects = body.Web.RedirectURIs
		w.WriteHeader(204)
		return
	}
	if r.Method == http.MethodPost {
		say(w, 200, map[string]any{"keyId": standEntra, "secretText": entraSecret, "endDateTime": time.Now().Add(720 * time.Hour).Format(time.RFC3339)})
		return
	}
	say(w, 200, map[string]any{"id": standTenant, "appId": standEntra, "web": map[string]any{"redirectUris": s.redirects}})
}

func (s *standin) rights(user string) []string {
	resp, err := http.Get(s.fake + "/debug/registry")
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var out struct {
		Tokens map[string]struct {
			ScopeMapID string `json:"scopeMapId"`
		} `json:"tokens"`
		ScopeMaps map[string][]string `json:"scopeMaps"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	id := out.Tokens[user].ScopeMapID
	return out.ScopeMaps[id[strings.LastIndex(id, "/")+1:]]
}

func may(rights []string, repo, action string) bool {
	return slices.ContainsFunc(rights, func(a string) bool {
		rest, ok := strings.CutPrefix(a, "repositories/")
		if !ok || !strings.HasSuffix(rest, "/"+action) {
			return false
		}
		of := strings.TrimSuffix(rest, "/"+action)
		return of == repo || strings.HasSuffix(of, "/*") && strings.HasPrefix(repo, strings.TrimSuffix(of, "*"))
	})
}

var registryActions = map[string]string{"pull": "content/read", "push": "content/write", "delete": "content/delete", "metadata_read": "metadata/read"}

func (s *standin) token(w http.ResponseWriter, r *http.Request, user string, scopes []string) {
	rights := []string{"repositories/*/content/read", "repositories/*/metadata/read"}
	if user != "" {
		rights = s.rights(user)
	}
	var granted []string
	for _, scope := range scopes {
		repo, actions, _ := strings.Cut(strings.TrimPrefix(scope, "repository:"), ":")
		for _, a := range strings.Split(actions, ",") {
			if may(rights, repo, registryActions[a]) || user == "" && a == "pull" {
				granted = append(granted, repo+"|"+a)
			}
		}
	}
	say(w, 200, map[string]string{"access_token": "acr." + base64.RawURLEncoding.EncodeToString([]byte(strings.Join(granted, " ")))})
}

func (s *standin) acr(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/acr")
	switch {
	case p == "/oauth2/exchange":
		say(w, 200, map[string]string{"refresh_token": "acr-pull"})
		return
	case p == "/oauth2/token" && r.Method == http.MethodPost:
		_ = r.ParseForm()
		s.token(w, r, "", r.PostForm["scope"])
		return
	case p == "/oauth2/token":
		user, password, _ := r.BasicAuth()
		if password != "e2e-push-"+user || s.rights(user) == nil {
			w.WriteHeader(401)
			return
		}
		s.token(w, r, user, r.URL.Query()["scope"])
		return
	}
	repo, rest := p, ""
	for _, cut := range []string{"/blobs/uploads/", "/manifests/", "/tags/list", "/_manifests"} {
		if before, after, ok := strings.Cut(p, cut); ok {
			repo, rest = before, strings.TrimPrefix(cut, "/")+after
		}
	}
	repo = strings.TrimPrefix(strings.TrimPrefix(repo, "/v2/"), "/acr/v1/")
	need, asked := "pull", "pull"
	switch {
	case r.Method == http.MethodDelete && !strings.HasPrefix(rest, "blobs/"):
		need, asked = "delete", "delete"
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		need, asked = "push", "pull,push"
	case strings.HasPrefix(rest, "_manifests") || strings.HasPrefix(rest, "tags"):
		need, asked = "metadata_read", "metadata_read"
	}
	granted, _ := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer acr."))
	if strings.HasPrefix(rest, "blobs/") {
		need = "push"
	}
	if !slices.Contains(strings.Fields(string(granted)), repo+"|"+need) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="http://fakeazure:8090/acr/oauth2/token",service="exampleregistry.azurecr.io",scope="repository:`+repo+":"+asked+`"`)
		w.WriteHeader(401)
		return
	}
	s.repository(w, r, repo, rest, string(granted))
}

func (s *standin) repository(w http.ResponseWriter, r *http.Request, repo, rest, granted string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	name := rest[strings.LastIndex(rest, "/")+1:]
	digest := name
	if d := s.tags[repo][name]; d != "" {
		digest = d
	}
	switch {
	case strings.HasPrefix(rest, "blobs/uploads/") && r.Method == http.MethodPost:
		q := r.URL.Query()
		if from := q.Get("from"); from != "" && s.blobs[from+"@"+q.Get("mount")] && strings.Contains(granted, from+"|pull") {
			s.blobs[repo+"@"+q.Get("mount")] = true
			w.WriteHeader(201)
			return
		}
		w.Header().Set("Location", "/acr/v2/"+repo+"/blobs/uploads/one?state=x")
		w.WriteHeader(202)
	case strings.HasPrefix(rest, "blobs/uploads/") && r.Method == http.MethodPut:
		if digestOf(body) != r.URL.Query().Get("digest") {
			w.WriteHeader(400)
			return
		}
		s.blobs[repo+"@"+digestOf(body)] = true
		w.WriteHeader(201)
	case strings.HasPrefix(rest, "blobs/"):
		w.WriteHeader(204)
	case strings.HasPrefix(rest, "manifests/") && r.Method == http.MethodPut:
		var m struct{ Layers []struct{ Digest string } }
		_ = json.Unmarshal(body, &m)
		for _, l := range m.Layers {
			if !s.blobs[repo+"@"+l.Digest] {
				w.WriteHeader(400)
				return
			}
		}
		s.push(repo, name, body)
		w.WriteHeader(201)
	case strings.HasPrefix(rest, "manifests/") && s.manifests[repo+"@"+digest] == nil:
		w.WriteHeader(404)
	case strings.HasPrefix(rest, "manifests/") && r.Method == http.MethodDelete:
		delete(s.manifests, repo+"@"+digest)
		w.WriteHeader(202)
	case strings.HasPrefix(rest, "manifests/"):
		w.Header().Set("Docker-Content-Digest", digest)
		w.Header().Set("Content-Type", manifestType)
		_, _ = w.Write(s.manifests[repo+"@"+digest])
	case s.tags[repo] == nil:
		w.WriteHeader(404)
	case strings.HasPrefix(rest, "tags"):
		names := []string{}
		for tag := range s.tags[repo] {
			names = append(names, tag)
		}
		say(w, 200, map[string]any{"name": repo, "tags": names})
	case strings.HasPrefix(rest, "_manifests"):
		list := []any{}
		for tag, d := range s.tags[repo] {
			if r.URL.Query().Get("last") != "" {
				break
			}
			list = append(list, map[string]any{"digest": d, "tags": []string{tag}, "createdTime": "2026-12-01T00:00:00Z"})
		}
		say(w, 200, map[string]any{"manifests": list})
	case r.Method == http.MethodDelete:
		delete(s.tags, repo)
		w.WriteHeader(202)
	default:
		w.WriteHeader(405)
	}
}

func (s *standin) push(repo, tag string, manifest []byte) {
	if s.tags[repo] == nil {
		s.tags[repo] = map[string]string{}
	}
	s.tags[repo][tag] = digestOf(manifest)
	s.manifests[repo+"@"+digestOf(manifest)] = manifest
}

func newStandin(fake string) *standin {
	u, _ := url.Parse(fake)
	s := &standin{
		next: httputil.NewSingleHostReverseProxy(u), fake: fake, pulls: "exampleregistry", apps: map[string]*standApp{}, jobs: map[string]map[string]any{},
		tags: map[string]map[string]string{}, manifests: map[string][]byte{}, blobs: map[string]bool{}, databases: map[string]bool{},
		roles: map[string]string{}, members: map[string]map[string]string{}, overrides: map[string]string{},
	}
	payments := &standApp{name: "payments", doc: map[string]any{"name": "payments"}, secrets: map[string]string{}, private: true}
	s.change(payments, map[string]any{"tags": map[string]any{"ManagedBy": "shipelle", "Access": "private"}, "properties": map[string]any{
		"configuration": map[string]any{"ingress": map[string]any{"external": true}},
		"template":      map[string]any{"containers": []any{map[string]any{"name": "payments", "image": "exampleregistry.azurecr.io/apps/payments:v1"}}},
	}}, appsAPI)
	s.apps["payments"] = payments
	return s
}
