package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	kid             = "e2e-key"
	appsAPIVersion  = "2025-01-01"
	readsAPIVersion = "2024-03-01"
)

type appState struct {
	Min          int               `json:"min"`
	Max          int               `json:"max"`
	Running      bool              `json:"running"`
	Idle         bool              `json:"idle,omitempty"`
	Restarts     int               `json:"restarts"`
	Rev          string            `json:"rev"`
	Image        string            `json:"image"`
	Tags         map[string]string `json:"tags,omitempty"`
	External     bool              `json:"external"`
	Domains      []map[string]any  `json:"customDomains,omitempty"`
	Provisioning string            `json:"provisioning"`
	Init         []map[string]any  `json:"initContainers,omitempty"`
	Ports        []map[string]any  `json:"additionalPortMappings,omitempty"`
	FailedRev    string            `json:"failedRev,omitempty"`
	FailedHow    string            `json:"failedHow,omitempty"`
	Health       string            `json:"health,omitempty"`
	FailCode     string            `json:"-"`
	FailMessage  string            `json:"-"`
	Busy         int               `json:"-"`
	Volumes      []map[string]any  `json:"volumes,omitempty"`
	Mounts       []map[string]any  `json:"volumeMounts,omitempty"`
	Mode         string            `json:"activeRevisionsMode,omitempty"`
	Traffic      []map[string]any  `json:"traffic,omitempty"`
	Deactivated  string            `json:"deactivated,omitempty"`
}

const opsPrefix = "/arm/subscriptions/e2e-sub/providers/Microsoft.App/locations/westeurope/containerappOperationStatuses/"

type opResult struct {
	Status  string
	Code    string
	Message string
}

func (a *arm) startOp(host string, w http.ResponseWriter, res opResult) {
	if a.ops == nil {
		a.ops = map[string]opResult{}
	}
	id := fmt.Sprintf("2341a7b7-0834-4cc8-9f94-%012x", len(a.ops)+1)
	a.ops[id] = res
	w.Header().Set("Azure-AsyncOperation", "http://"+host+opsPrefix+id+"?api-version=2024-03-01&azureAsyncOperation=true&t=639317215373723709&c=MIIHwzCC&s=eqQnNRLX&h=PBfhqVaD")
}

func reusedSuffix(app, suffix string) string {
	return "Failed to provision revision for container app '" + app + "'. Error details: The following field(s) are either invalid or missing. Field 'template.revisionsuffix' is invalid with details: 'Invalid value: \"" + suffix + "\": revision with suffix " + suffix + " already exists.';.."
}

func (s *appState) revision(name string) string {
	if s.Rev == "" {
		return name + "--r1"
	}
	return name + "--" + s.Rev
}

func releaseOutcome(inits []map[string]any) string {
	for _, c := range inits {
		if c["name"] != "release" {
			continue
		}
		b, _ := json.Marshal(c["command"])
		cmd := string(b)
		switch {
		case cmd == `["/bin/false"]` || strings.Contains(cmd, "exit 1"):
			return "failed"
		case strings.Contains(cmd, "sleep"):
			return "hangs"
		}
	}
	return ""
}

func (s *appState) latestRevision(name string) string {
	if s.FailedRev != "" {
		return name + "--" + s.FailedRev
	}
	return s.revision(name)
}

func failedRevisionJSON(name string, app *appState) map[string]any {
	health, state := "Unhealthy", "Failed"
	if app.FailedHow == "hangs" {
		health, state = "None", "Activating"
	}
	return map[string]any{"name": name, "properties": map[string]any{
		"createdTime": "2026-11-22T07:00:00Z", "active": app.Deactivated != name, "replicas": 0, "healthState": health, "runningState": state,
	}}
}

func (s *appState) image(name string) string {
	if s.Image == "" {
		return "sharedregistry.azurecr.io/" + name + ":1.0.0"
	}
	return s.Image
}

const (
	pullIdentity = "/subscriptions/shared/resourceGroups/shared-registry-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/dev-pull-agent"
	pullClient   = "pull-client"
)

const selfApp = `{"name":"shipelle","location":"westeurope","tags":{"ManagedBy":"terraform"},"identity":{"type":"UserAssigned","userAssignedIdentities":{"` + pullIdentity + `":{"clientId":"` + pullClient + `"}}},"properties":{"environmentId":"/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/providers/Microsoft.App/managedEnvironments/dev-e2e-cae","workloadProfileName":"Consumption","configuration":{"registries":[{"server":"sharedregistry.azurecr.io","identity":"` + pullIdentity + `"}]}}}`

type deployBody struct {
	Tags       map[string]string `json:"tags"`
	Properties struct {
		Configuration struct {
			ActiveRevisionsMode string `json:"activeRevisionsMode"`
			Ingress             *struct {
				Traffic       *[]map[string]any `json:"traffic"`
				External      *bool             `json:"external"`
				CustomDomains *[]map[string]any `json:"customDomains"`
				Additional    *[]map[string]any `json:"additionalPortMappings"`
			} `json:"ingress"`
		} `json:"configuration"`
		Template struct {
			RevisionSuffix string            `json:"revisionSuffix"`
			InitContainers *[]map[string]any `json:"initContainers"`
			Volumes        *[]map[string]any `json:"volumes"`
			Containers     []struct {
				Image        string           `json:"image"`
				VolumeMounts []map[string]any `json:"volumeMounts"`
			} `json:"containers"`
			Scale *struct {
				Min int `json:"minReplicas"`
				Max int `json:"maxReplicas"`
			} `json:"scale"`
		} `json:"template"`
	} `json:"properties"`
}

func (b deployBody) apply(app *appState) {
	if b.Tags != nil {
		app.Tags = b.Tags
	}
	if m := b.Properties.Configuration.ActiveRevisionsMode; m != "" {
		app.Mode = m
	}
	if in := b.Properties.Configuration.Ingress; in != nil {
		if in.Traffic != nil {
			app.Traffic = *in.Traffic
		}
		if in.External != nil {
			app.External = *in.External
		}
		if in.CustomDomains != nil {
			app.Domains = *in.CustomDomains
		}
		if in.Additional != nil {
			app.Ports = *in.Additional
		}
	}
	t := b.Properties.Template
	if t.Scale != nil {
		app.Min, app.Max = t.Scale.Min, t.Scale.Max
	}
	if t.InitContainers != nil {
		app.Init = *t.InitContainers
	}
	if t.Volumes != nil {
		app.Volumes = *t.Volumes
	}
	if len(t.Containers) > 0 {
		app.Mounts = t.Containers[0].VolumeMounts
	}
	if t.RevisionSuffix != "" {
		app.FailedRev, app.FailedHow, app.Deactivated = "", "", ""
		if how := releaseOutcome(app.Init); how != "" {
			app.FailedRev, app.FailedHow = t.RevisionSuffix, how
			return
		}
	}
	if t.RevisionSuffix != "" {
		app.Rev = t.RevisionSuffix
		app.Running = true
	}
	if len(t.Containers) > 0 && t.Containers[0].Image != "" {
		app.Image = t.Containers[0].Image
	}
}

type arm struct {
	mu          sync.Mutex
	listDown    bool
	metricsDown bool
	apps        map[string]*appState
	tokenFails  int
	ops         map[string]opResult
}

const e2eAgentKey = "e2e0a9e47c3b51d6f8a2c4e6b8d0f1a3c5e7b9d1f3a5c7e9b1d3f5a7c9e1b3d5"

const (
	envsPath  = "/arm/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/providers/Microsoft.App/managedEnvironments"
	workspace = "00000000-0000-0000-0000-00000000e2e0"

	postgresServers = "/arm/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/providers/Microsoft.DBforPostgreSQL/flexibleServers"
)

func appJSON(name string, app *appState, latestReady string) map[string]any {
	status := "Stopped"
	if app.Running {
		status = "Running"
	}
	traffic := []map[string]any{{"latestRevision": true, "weight": 100}}
	if len(app.Traffic) > 0 {
		traffic = app.Traffic
	}
	ingress := map[string]any{"fqdn": name + ".dev.example.com", "traffic": traffic}
	if app.External {
		ingress["external"] = true
	}
	if len(app.Domains) > 0 {
		ingress["customDomains"] = app.Domains
	}
	if len(app.Ports) > 0 {
		ingress["additionalPortMappings"] = app.Ports
	}
	return map[string]any{"name": name, "tags": app.Tags, "systemData": map[string]string{"createdAt": "2026-11-22T05:58:38.3043874", "lastModifiedAt": "2026-11-22T06:00:00.2317388"}, "properties": map[string]any{
		"latestReadyRevisionName": latestReady,
		"latestRevisionName":      app.latestRevision(name),
		"runningStatus":           status,
		"provisioningState":       orSucceeded(app.Provisioning),
		"configuration":           map[string]any{"ingress": ingress},
		"template":                appTemplate(name, app),
	}}
}

func appTemplate(name string, app *appState) map[string]any {
	container := map[string]any{"name": name, "image": app.image(name)}
	if len(app.Mounts) > 0 {
		container["volumeMounts"] = app.Mounts
	}
	t := map[string]any{"containers": []map[string]any{container}, "scale": map[string]int{"minReplicas": app.Min, "maxReplicas": app.Max}}
	if len(app.Volumes) > 0 {
		t["volumes"] = app.Volumes
	}
	return t
}

func revisionJSON(name string, app *appState, latest bool) map[string]any {
	created, replicas, health, state := "2026-11-20T06:00:00Z", 0, "None", "Deprovisioned"
	if latest {
		created, health, state = "2026-11-22T06:00:00Z", "Healthy", "Running"
		if app.Health != "" {
			health = app.Health
		}
		if app.Running && !app.Idle {
			replicas = max(app.Min, 1)
		} else if !app.Running {
			health, state = "None", "Stopped"
		}
	}
	return map[string]any{"name": name, "properties": map[string]any{
		"createdTime": created, "active": latest, "replicas": replicas, "healthState": health, "runningState": state,
	}}
}

func (a *arm) list(w http.ResponseWriter) {
	a.mu.Lock()
	defer a.mu.Unlock()
	names := make([]string, 0, len(a.apps))
	for n := range a.apps {
		names = append(names, n)
	}
	sort.Strings(names)
	out := []map[string]any{}
	for _, n := range names {
		out = append(out, appJSON(n, a.apps[n], ""))
	}
	writeJSON(w, 200, map[string]any{"value": out})
}

func logQuery(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer mi:mi-client:https://api.loganalytics.io" {
		writeJSON(w, 403, map[string]any{"error": map[string]string{"code": "InsufficientAccessError"}})
		return
	}
	if r.PathValue("ws") != workspace {
		writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "WorkspaceNotFoundError"}})
		return
	}
	var body struct {
		Query string `json:"query"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if jobRows, ok := e2eJobs.rows(body.Query); ok {
		writeJSON(w, 200, map[string]any{"tables": []map[string]any{{
			"name":    "PrimaryResult",
			"columns": []map[string]string{{"name": "TimeGenerated", "type": "datetime"}, {"name": "Log_s", "type": "string"}},
			"rows":    jobRows,
		}}})
		return
	}
	var rows [][]any
	if strings.Contains(body.Query, "ContainerAppName_s == 'e2e-app'") {
		now := time.Now().UTC()
		rows = [][]any{
			{now.Add(-time.Minute).Format(time.RFC3339Nano), "e2e-app--r1", "stdout", "e2e-app listening on :8080"},
			{now.Add(-2 * time.Minute).Format(time.RFC3339Nano), "e2e-app--r1", "stderr", "e2e-app starting"},
		}
	}
	writeJSON(w, 200, map[string]any{"tables": []map[string]any{{
		"name": "PrimaryResult",
		"columns": []map[string]string{
			{"name": "TimeGenerated", "type": "datetime"}, {"name": "RevisionName_s", "type": "string"},
			{"name": "Stream_s", "type": "string"}, {"name": "Log_s", "type": "string"},
		},
		"rows": rows,
	}}})
}

const armPrefix = "/arm/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/providers/Microsoft.App/containerApps/"

func (a *arm) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer mi:mi-client:https://management.azure.com" {
		writeJSON(w, 401, map[string]any{"error": map[string]string{"code": "InvalidAuthenticationToken"}})
		return
	}
	if e2eStorage.serve(w, r) {
		return
	}
	if strings.HasPrefix(r.URL.Path, registryPrefix) {
		if r.URL.Query().Get("api-version") != "2023-07-01" {
			writeJSON(w, 400, map[string]any{"error": map[string]string{"code": "MissingApiVersion"}})
			return
		}
		e2eRegistry.serve(w, r)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == postgresServers {
		if r.URL.Query().Get("api-version") != "2024-08-01" {
			writeJSON(w, 400, map[string]any{"error": map[string]string{"code": "MissingApiVersion"}})
			return
		}
		writeJSON(w, 200, map[string]any{"value": []any{}})
		return
	}
	version := appsAPIVersion
	if r.Method == http.MethodGet && r.URL.Query().Get("api-version") == readsAPIVersion {
		version = readsAPIVersion
	}
	if strings.HasSuffix(r.URL.Path, "/providers/Microsoft.Insights/metrics") {
		version = "2023-10-01"
	}
	if r.URL.Query().Get("api-version") != version {
		writeJSON(w, 400, map[string]any{"error": map[string]string{"code": "MissingApiVersion"}})
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == strings.TrimSuffix(armPrefix, "/") {
		a.mu.Lock()
		down := a.listDown
		a.mu.Unlock()
		if down {
			writeJSON(w, 503, map[string]any{"error": map[string]string{"code": "ServiceUnavailable", "message": "the e2e fake ARM is down"}})
			return
		}
		a.list(w)
		return
	}
	if e2eJobs.serve(w, r) {
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == envsPath {
		writeJSON(w, 200, map[string]any{"value": []map[string]any{{"name": "dev-e2e-cae", "properties": map[string]any{
			"appLogsConfiguration": map[string]any{"logAnalyticsConfiguration": map[string]string{"customerId": workspace}},
		}}}})
		return
	}
	if op, found := strings.CutPrefix(r.URL.Path, opsPrefix); found && r.Method == http.MethodGet {
		a.mu.Lock()
		res, ok := a.ops[op]
		a.mu.Unlock()
		if !ok {
			writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "NotFound"}})
			return
		}
		body := map[string]any{"id": "/subscriptions/e2e-sub/providers/Microsoft.App/locations/westeurope/containerappOperationStatuses/" + op, "name": op, "status": res.Status, "startTime": "2026-12-01T11:31:16.2519298Z"}
		if res.Code != "" {
			body["error"] = map[string]string{"code": res.Code, "message": res.Message}
		}
		writeJSON(w, 200, body)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == envsPath+"/dev-e2e-cae/certificates/e2e-wildcard" {
		writeJSON(w, 200, map[string]any{"name": "e2e-wildcard", "properties": map[string]any{"subjectName": "CN=*.apps.e2e.example.com", "subjectAlternativeNames": []string{"*.apps.e2e.example.com"}}})
		return
	}
	rel, ok := strings.CutPrefix(r.URL.Path, armPrefix)
	if !ok {
		writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "ResourceGroupNotFound"}})
		return
	}
	parts := strings.Split(rel, "/")
	a.mu.Lock()
	defer a.mu.Unlock()
	if parts[0] == "shipelle" && len(parts) == 1 && r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(selfApp))
		return
	}
	if r.Method == http.MethodPut && len(parts) == 1 {
		var body deployBody
		_ = json.NewDecoder(r.Body).Decode(&body)
		app := &appState{Max: 1}
		body.apply(app)
		a.apps[parts[0]] = app
		writeJSON(w, 201, appJSON(parts[0], app, ""))
		return
	}
	app := a.apps[parts[0]]
	if app == nil {
		writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "ResourceNotFound"}})
		return
	}
	switch {
	case r.Method == http.MethodGet && len(parts) == 1:
		latest := ""
		if app.Running {
			latest = app.revision(parts[0])
		}
		writeJSON(w, 200, appJSON(parts[0], app, latest))
	case r.Method == http.MethodGet && len(parts) == 3 && parts[1] == "revisions" && app.FailedRev != "" && parts[2] == app.latestRevision(parts[0]):
		writeJSON(w, 200, failedRevisionJSON(parts[2], app))
	case r.Method == http.MethodGet && len(parts) == 3 && parts[1] == "revisions":
		writeJSON(w, 200, revisionJSON(parts[2], app, parts[2] == app.revision(parts[0])))
	case r.Method == http.MethodGet && len(parts) == 4 && parts[1] == "revisions" && parts[3] == "replicas":
		endpoint := "http://fakeazure:8090/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/containerApps/" + parts[0] + "/revisions/" + parts[2] + "/replicas/" + parts[2] + "-abc/containers/" + parts[0] + "/logstream"
		writeJSON(w, 200, map[string]any{"value": []map[string]any{
			{"name": parts[2] + "-abc", "properties": map[string]any{"containers": []map[string]string{{"name": parts[0], "logStreamEndpoint": endpoint}}}},
		}})
	case r.Method == http.MethodPost && len(parts) == 2 && parts[1] == "getAuthToken" && a.tokenFails > 0:
		a.tokenFails--
		writeJSON(w, 409, map[string]any{"error": map[string]string{"code": "ErrorGeneratingAuthToken", "message": "Failed to generate auth token"}})
	case r.Method == http.MethodPost && len(parts) == 2 && parts[1] == "getAuthToken":
		writeJSON(w, 200, map[string]any{"properties": map[string]string{"token": "aca-exec-" + parts[0]}})
	case r.Method == http.MethodGet && strings.HasSuffix(rel, "/providers/Microsoft.Insights/metrics") && a.metricsDown:
		writeJSON(w, 503, map[string]any{"error": map[string]string{"code": "ServiceUnavailable"}})
	case r.Method == http.MethodGet && strings.HasSuffix(rel, "/providers/Microsoft.Insights/metrics"):
		writeJSON(w, 200, metricsJSON(r.URL.Query()))
	case r.Method == http.MethodGet && len(parts) == 2 && parts[1] == "revisions":
		revs := []map[string]any{
			revisionJSON(parts[0]+"--r0", app, false),
			revisionJSON(app.revision(parts[0]), app, true),
		}
		if app.FailedRev != "" {
			revs = append(revs, failedRevisionJSON(app.latestRevision(parts[0]), app))
		}
		writeJSON(w, 200, map[string]any{"value": revs})
	case app.Busy > 0 && (r.Method == http.MethodPatch || (r.Method == http.MethodPost && len(parts) == 4 && parts[3] == "restart")):
		app.Busy--
		writeJSON(w, 409, map[string]any{"error": map[string]string{"code": "ContainerAppOperationInProgress", "message": "Cannot modify a container app because there is an active provisioning operation in progress."}})
	case r.Method == http.MethodPatch && len(parts) == 1 && app.FailCode != "":
		app.Provisioning = "Failed"
		a.startOp(r.Host, w, opResult{Status: "Failed", Code: app.FailCode, Message: app.FailMessage})
		app.FailCode, app.FailMessage = "", ""
		w.WriteHeader(202)
	case r.Method == http.MethodPatch && len(parts) == 1:
		var body deployBody
		_ = json.NewDecoder(r.Body).Decode(&body)
		if t := body.Properties.Template; t.Scale != nil && app.Rev != "" && (t.RevisionSuffix == "" || t.RevisionSuffix == app.Rev) && (t.Scale.Min != app.Min || t.Scale.Max != app.Max) {
			app.Provisioning = "Failed"
			a.startOp(r.Host, w, opResult{Status: "Failed", Code: "ContainerAppOperationError", Message: reusedSuffix(parts[0], app.Rev)})
			w.WriteHeader(202)
			return
		}
		app.Provisioning = "Succeeded"
		body.apply(app)
		a.startOp(r.Host, w, opResult{Status: "Succeeded"})
		w.WriteHeader(202)
	case r.Method == http.MethodPost && len(parts) == 4 && parts[1] == "revisions" && parts[3] == "deactivate":
		app.Deactivated = parts[2]
		writeJSON(w, 200, map[string]string{})
	case r.Method == http.MethodPost && len(parts) == 4 && parts[1] == "revisions" && parts[3] == "activate":
		writeJSON(w, 200, map[string]string{})
	case r.Method == http.MethodPost && len(parts) == 4 && parts[1] == "revisions" && parts[3] == "restart":
		app.Restarts++
		writeJSON(w, 200, map[string]string{})
	case r.Method == http.MethodPost && len(parts) == 2 && (parts[1] == "stop" || parts[1] == "start"):
		app.Running = parts[1] == "start"
		w.WriteHeader(202)
	case r.Method == http.MethodDelete && len(parts) == 1:
		delete(a.apps, parts[0])
		w.WriteHeader(202)
	default:
		writeJSON(w, 405, map[string]any{"error": map[string]string{"code": "MethodNotAllowed"}})
	}
}

func metricsJSON(q url.Values) map[string]any {
	list := []map[string]any{}
	for _, name := range strings.Split(q.Get("metricnames"), ",") {
		m := map[string]float64{
			"Requests": 3456, "ResponseTime": 84, "UsageNanoCores": 120000000, "WorkingSetBytes": 188743680, "Replicas": 2,
		}[name]
		if q.Has("$filter") {
			m = 12
		}
		list = append(list, map[string]any{"name": map[string]string{"value": name}, "errorCode": "Success", "timeseries": []map[string]any{
			{"data": []map[string]float64{{"average": m, "maximum": m, "total": m}}},
		}})
	}
	return map[string]any{"value": list}
}

type vault struct {
	mu      sync.Mutex
	secrets map[string]string
	deleted map[string]string
	updated map[string]int64
}

func proofKey() (string, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	return base64.StdEncoding.EncodeToString(der), err
}

func main() {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatal(err)
	}
	identityHeader := os.Getenv("FAKE_IDENTITY_HEADER")
	v := &vault{secrets: map[string]string{"shipelle--agent-key": e2eAgentKey, "shipelle--clerk-client-secret": dashboardSecret, "shipelle--clerk-issuer": clerkIssuer, "shipelle--clerk-cli-client-id": cliClient, "shipelle--clerk-dashboard-client-id": dashboardClient}, deleted: map[string]string{}, updated: map[string]int64{}}
	if v.secrets["shipellesetting--proof-key"], err = proofKey(); err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	newFakeClerk(key).routes(mux)
	mux.HandleFunc("GET /clerk/.well-known/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"keys": []map[string]string{{
			"kid": kid, "kty": "RSA", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("GET /token", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		exp := time.Now().Add(5 * time.Minute)
		email := q.Get("email")
		claims := jwt.MapClaims{
			"iss": clerkIssuer, "client_id": cliClient, "sub": "user_" + email, "sid": "session_" + email,
			"exp": exp.Unix(), "iat": time.Now().Unix(), "email": email, "email_verified": q.Get("verified") != "false",
		}
		if q.Get("entra") == "true" {
			claims["iss"] = "https://sts.windows.net/e2e-tenant/"
			claims["tid"] = "e2e-tenant"
			claims["aud"] = "api://dev-shipelle-api"
			claims["scp"] = "access_as_user"
			claims["groups"] = []string{"developers"}
		}
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		tok.Header["kid"] = kid
		s, err := tok.SignedString(key)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"access_token": s, "expires_on": exp.Unix(), "token_type": "Bearer"})
	})
	mux.HandleFunc("GET /msi", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-IDENTITY-HEADER") != identityHeader {
			writeJSON(w, 401, map[string]string{"error": "bad identity header"})
			return
		}
		writeJSON(w, 200, map[string]string{
			"access_token": "mi:" + r.URL.Query().Get("client_id") + ":" + r.URL.Query().Get("resource"),
			"expires_on":   strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10),
			"resource":     r.URL.Query().Get("resource"),
			"token_type":   "Bearer",
		})
	})
	mux.HandleFunc("/vault/", v.serve)
	az := &arm{apps: map[string]*appState{"e2e-app": {Min: 0, Max: 1, Running: true, Tags: map[string]string{"ManagedBy": "shipelle", "ShipelleTag.group": "e2e"}}}}
	mux.HandleFunc("/arm/", az.serve)
	boxes := newSandboxFake()
	mux.HandleFunc(sandboxGroupPath, boxes.serve)
	mux.HandleFunc("GET /debug/sandboxes", boxes.debug)
	st := newBlobFake()
	mux.HandleFunc("GET "+storageARM+"storageAccounts", st.arm)
	mux.HandleFunc("GET "+storageAccountARM, st.arm)
	mux.HandleFunc(storageAccountARM+"/blobServices/", st.arm)
	mux.HandleFunc("/blob/", st.blob)
	mux.HandleFunc("GET /debug/storage/{bucket}", st.debug)
	mux.HandleFunc("POST /logs/v1/workspaces/{ws}/query", logQuery)
	mux.HandleFunc("POST /debug/isolation-result", e2eJobs.setResult)
	mux.HandleFunc("GET /subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/containerApps/{app}/revisions/{rev}/replicas/{replica}/containers/{container}/exec", execShell)
	mux.HandleFunc("GET /debug/registry", e2eRegistry.debug)
	mux.HandleFunc("POST /debug/registry/{repo}/{name}", e2eRegistry.push)
	mux.HandleFunc("GET /acr/oauth2/token", e2eRegistry.exchange)
	mux.HandleFunc("POST /acr/oauth2/exchange", e2eRegistry.pullLogin)
	mux.HandleFunc("POST /acr/oauth2/token", e2eRegistry.pullToken)
	mux.HandleFunc("HEAD /acr/v2/{repo}/{name}/manifests/{tag}", e2eRegistry.manifest)
	mux.HandleFunc("DELETE /acr/acr/v1/{repo}/{name}", e2eRegistry.deleteRepo)
	mux.HandleFunc("PUT /acr/v2/{repo}/{name}/manifests/{tag}", e2eRegistry.pushManifest)
	mux.HandleFunc("GET /debug/volumes", e2eStorage.debug)
	mux.HandleFunc("GET /debug/app/{name}", func(w http.ResponseWriter, r *http.Request) {
		az.mu.Lock()
		defer az.mu.Unlock()
		st := az.apps[r.PathValue("name")]
		if st == nil {
			w.WriteHeader(404)
			return
		}
		writeJSON(w, 200, st)
	})
	mux.HandleFunc("POST /debug/app/{name}/fail-next", func(w http.ResponseWriter, r *http.Request) {
		az.mu.Lock()
		defer az.mu.Unlock()
		st := az.apps[r.PathValue("name")]
		if st == nil {
			w.WriteHeader(404)
			return
		}
		st.FailCode, st.FailMessage = r.URL.Query().Get("code"), r.URL.Query().Get("message")
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /debug/arm-down", func(w http.ResponseWriter, r *http.Request) {
		az.mu.Lock()
		defer az.mu.Unlock()
		az.listDown = r.URL.Query().Get("on") == "true"
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /debug/metrics-down", func(w http.ResponseWriter, r *http.Request) {
		az.mu.Lock()
		defer az.mu.Unlock()
		az.metricsDown = r.URL.Query().Get("on") == "true"
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /debug/app/{name}/health", func(w http.ResponseWriter, r *http.Request) {
		az.mu.Lock()
		defer az.mu.Unlock()
		st := az.apps[r.PathValue("name")]
		if st == nil {
			w.WriteHeader(404)
			return
		}
		st.Health = r.URL.Query().Get("health")
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /debug/app/{name}/idle", func(w http.ResponseWriter, r *http.Request) {
		az.mu.Lock()
		defer az.mu.Unlock()
		st := az.apps[r.PathValue("name")]
		if st == nil {
			w.WriteHeader(404)
			return
		}
		st.Idle = r.URL.Query().Get("on") == "true"
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /debug/app/{name}/busy", func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(r.URL.Query().Get("n"))
		az.mu.Lock()
		defer az.mu.Unlock()
		st := az.apps[r.PathValue("name")]
		if st == nil || err != nil {
			w.WriteHeader(400)
			return
		}
		st.Busy = n
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /debug/exec-token-fail", func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(r.URL.Query().Get("n"))
		if err != nil || n < 0 {
			w.WriteHeader(400)
			return
		}
		az.mu.Lock()
		az.tokenFails = n
		az.mu.Unlock()
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /debug/vault/{name}", func(w http.ResponseWriter, r *http.Request) {
		v.mu.Lock()
		defer v.mu.Unlock()
		val, ok := v.secrets[r.PathValue("name")]
		if !ok {
			w.WriteHeader(404)
			return
		}
		_, _ = w.Write([]byte(val))
	})
	writes := &writeCounter{next: mux}
	mux.HandleFunc("GET /debug/writes", writes.debug)
	addr := os.Getenv("FAKE_ADDR")
	if addr == "" {
		addr = ":8090"
	}
	log.Fatal(http.ListenAndServe(addr, writes))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (v *vault) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer mi:mi-client:https://vault.azure.net" {
		writeJSON(w, 401, map[string]any{"error": map[string]string{"code": "Unauthorized"}})
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/vault"), "/"), "/")
	switch {
	case r.Method == http.MethodGet && len(parts) == 1 && parts[0] == "secrets":
		names := make([]string, 0, len(v.secrets))
		for n := range v.secrets {
			names = append(names, n)
		}
		sort.Strings(names)
		value := []map[string]any{}
		for _, n := range names {
			value = append(value, map[string]any{"id": "http://fakeazure:8090/vault/secrets/" + n, "attributes": map[string]int64{"updated": v.updated[n]}})
		}
		writeJSON(w, 200, map[string]any{"value": value})
	case r.Method == http.MethodGet && len(parts) == 2 && parts[0] == "secrets":
		val, ok := v.secrets[parts[1]]
		if !ok {
			writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "SecretNotFound"}})
			return
		}
		writeJSON(w, 200, map[string]any{"id": parts[1], "value": val, "attributes": map[string]int64{"updated": v.updated[parts[1]]}})
	case r.Method == http.MethodPut && len(parts) == 2 && parts[0] == "secrets":
		if _, gone := v.deleted[parts[1]]; gone {
			writeJSON(w, 409, map[string]any{"error": map[string]string{"code": "Conflict"}})
			return
		}
		var b struct {
			Value string `json:"value"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		v.secrets[parts[1]] = b.Value
		v.updated[parts[1]] = time.Now().Unix()
		writeJSON(w, 200, map[string]any{"id": parts[1], "attributes": map[string]int64{"updated": v.updated[parts[1]]}})
	case r.Method == http.MethodDelete && len(parts) == 2 && parts[0] == "secrets":
		val, ok := v.secrets[parts[1]]
		if !ok {
			writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "SecretNotFound"}})
			return
		}
		delete(v.secrets, parts[1])
		v.deleted[parts[1]] = val
		writeJSON(w, 200, map[string]string{})
	case r.Method == http.MethodPost && len(parts) == 3 && parts[0] == "deletedsecrets" && parts[2] == "recover":
		val, ok := v.deleted[parts[1]]
		if !ok {
			writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "SecretNotFound"}})
			return
		}
		delete(v.deleted, parts[1])
		v.secrets[parts[1]] = val
		writeJSON(w, 200, map[string]string{})
	default:
		writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "NotFound"}})
	}
}

func orSucceeded(s string) string {
	if s == "" {
		return "Succeeded"
	}
	return s
}
