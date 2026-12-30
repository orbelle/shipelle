package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
)

const (
	armRG = "/subscriptions/sub/resourceGroups/rg"
	armOp = "/subscriptions/sub/providers/Microsoft.App/locations/westeurope/containerappOperationStatuses/00000000-0000-4000-8000-000000000001"
)

type fakeARM struct {
	mu     sync.Mutex
	calls  []string
	bodies []string
	apps   map[string]bool
	srv    *httptest.Server
	delete int
	image  string

	provisioning string
	opStatus     []string
	opError      string
	opMessage    string
	busy         int
	suffixes     map[string]bool
	suffixTaken  bool
}

func newFakeARM(t *testing.T) *fakeARM {
	f := &fakeARM{apps: map[string]bool{"web": true}, image: "reg.azurecr.io/shipelle:v0.1.37", suffixes: map[string]bool{"r2": true}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		f.calls = append(f.calls, r.Method+" "+strings.TrimPrefix(r.URL.Path, armRG))
		f.bodies = append(f.bodies, string(b))
		if r.Header.Get("Authorization") != "Bearer arm-tok" || r.URL.Query().Get("api-version") != "2024-03-01" {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == armOp {
			st := "InProgress"
			if len(f.opStatus) > 0 {
				st, f.opStatus = f.opStatus[0], f.opStatus[1:]
			}
			msg := "the change failed"
			if f.opMessage != "" {
				msg = f.opMessage
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": st, "error": map[string]string{"code": f.opError, "message": msg}})
			return
		}
		rel := strings.TrimPrefix(r.URL.Path, armRG+"/providers/Microsoft.App/containerApps/")
		app := strings.SplitN(rel, "/", 2)[0]
		if f.busy > 0 && (r.Method == "PATCH" || r.Method == "PUT" || (r.Method == "POST" && strings.HasSuffix(rel, "/restart"))) {
			f.busy--
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"error":{"code":"ContainerAppOperationInProgress","message":"Cannot modify a container app because there is an active provisioning operation in progress."}}`))
			return
		}
		if !f.apps[app] {
			w.WriteHeader(404)
			return
		}
		switch {
		case r.Method == "GET" && rel == app && f.provisioning != "":
			_, _ = w.Write([]byte(`{"tags":{"ManagedBy":"shipelle"},"properties":{"provisioningState":"` + f.provisioning + `","template":{"scale":{"minReplicas":0,"maxReplicas":2},"containers":[{"name":"web","image":"reg.azurecr.io/web:v1"}]}}}`))
		case r.Method == "GET" && rel == app:
			_, _ = w.Write([]byte(`{"tags":{"ManagedBy":"shipelle"},"identity":{"type":"UserAssigned","userAssignedIdentities":{"/subscriptions/p/resourcegroups/acr-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/pull":{"clientId":"pull-client","principalId":"pull-principal"}}},"properties":{"configuration":{"registries":[{"server":"reg.azurecr.io","identity":"/subscriptions/p/resourceGroups/acr-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/pull","passwordSecretRef":"","username":""}]},"template":{"containers":[{"name":"shipelle","image":"` + f.image + `","command":["/shipelle-server"],"env":[{"name":"SHIPELLE_SERVER_ENV","value":"dev"}]},{"name":"side","image":"reg.azurecr.io/side:v1"}]}}}`))
		case r.Method == "GET" && strings.HasSuffix(rel, "/revisions"):
			_, _ = w.Write([]byte(`{"value":[{"name":"web--r1","properties":{"active":false}},{"name":"web--r2","properties":{"active":true}},{"name":"web--r3","properties":{"active":true}}]}`))
		case r.Method == "PATCH" && len(f.opStatus) > 0:
			var p struct {
				Properties struct {
					Template struct {
						RevisionSuffix string          `json:"revisionSuffix"`
						Scale          json.RawMessage `json:"scale"`
					} `json:"template"`
				} `json:"properties"`
			}
			_ = json.Unmarshal(b, &p)
			if t := p.Properties.Template; t.Scale != nil && (t.RevisionSuffix == "" || f.suffixes[t.RevisionSuffix] || f.suffixTaken) {
				f.opStatus, f.opError, f.opMessage = []string{"Failed"}, "ContainerAppOperationError", "Failed to provision revision for container app 'web'. Error details: The following field(s) are either invalid or missing. Field 'template.revisionsuffix' is invalid with details: 'Invalid value: \"r2\": revision with suffix r2 already exists.';.."
			}
			f.suffixes[p.Properties.Template.RevisionSuffix] = true
			w.Header().Set("Azure-AsyncOperation", "http://"+r.Host+armOp+"?api-version=2024-03-01&azureAsyncOperation=true&t=639317215373723709&c=MIIHwzCC&s=eqQnNRLX&h=PBfhqVaD")
			w.WriteHeader(202)
			if f.provisioning != "" {
				f.provisioning = "Succeeded"
			}
		case r.Method == "PATCH", r.Method == "POST" && strings.HasSuffix(rel, "/stop"), r.Method == "POST" && strings.HasSuffix(rel, "/start"):
			w.WriteHeader(202)
		case r.Method == "POST":
			w.WriteHeader(200)
		case r.Method == "DELETE" && f.delete != 0:
			w.WriteHeader(f.delete)
		case r.Method == "DELETE":
			delete(f.apps, app)
			w.WriteHeader(202)
		default:
			w.WriteHeader(405)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func newOperateAPI(t *testing.T) (*apiEnv, *fakeARM) {
	return newOperateAPIAs(t, "")
}

func newOperateAPIAs(t *testing.T, self string) (*apiEnv, *fakeARM) {
	return newOperateAPIWith(t, self, func(*Server) {})
}

func newOperateAPIWith(t *testing.T, self string, with func(*Server)) (*apiEnv, *fakeARM) {
	is := newIssuer(t)
	fa := newFakeARM(t)
	fv := newFakeVault(t)
	logs := &bytes.Buffer{}
	cfg := is.config()
	cfg.Subscription, cfg.ResourceGroup = "sub", "rg"
	s := &Server{
		Env:   "dev",
		Auth:  NewAuthenticator(cfg, is.srv.Client()),
		Vault: Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client(), RecoverWait: time.Millisecond},
		ARM:   arm.Client{BaseURL: fa.srv.URL, Scope: Scope(cfg), Tokens: staticTokens("arm-tok"), HTTP: fa.srv.Client()},
		Log:   slog.New(slog.NewJSONHandler(logs, nil)),
		Self:  self,
		waits: copyOf(normalWaits),
	}
	with(s)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &apiEnv{s: s, is: is, fv: fv, srv: srv, logs: logs}, fa
}

func TestOperate(t *testing.T) {
	t.Parallel()
	e, fa := newOperateAPI(t)
	tok := e.is.sign("k1", claims(nil))
	code, body := e.call(t, "POST", "/v1/apps/web/scale", tok, `{"min":0,"max":3}`)
	if code != 200 || !strings.Contains(body, `"state":"accepted"`) {
		t.Fatalf("scale: %d %s", code, body)
	}
	var patch map[string]any
	_ = json.Unmarshal([]byte(fa.bodies[1]), &patch)
	scale := patch["properties"].(map[string]any)["template"].(map[string]any)["scale"].(map[string]any)
	if fa.calls[0] != "GET /providers/Microsoft.App/containerApps/web" || fa.calls[1] != "PATCH /providers/Microsoft.App/containerApps/web" || scale["minReplicas"] != float64(0) || scale["maxReplicas"] != float64(3) {
		t.Fatalf("patch: %v %v", fa.calls[0], patch)
	}
	for _, b := range []string{`{"min":2,"max":1}`, `{"min":-1,"max":1}`, `{"min":0,"max":0}`, `{"min":0,"max":301}`, `{"max":1}`, `x`} {
		if code, _ := e.call(t, "POST", "/v1/apps/web/scale", tok, b); code != 400 {
			t.Errorf("scale %s: %d", b, code)
		}
	}
	n := len(fa.calls)
	code, body = e.call(t, "POST", "/v1/apps/web/restart", tok, "")
	if code != 200 || !strings.Contains(body, `"restarted":["web--r2","web--r3"]`) {
		t.Fatalf("restart: %d %s", code, body)
	}
	got := strings.Join(fa.calls[n:], ",")
	if got != "GET /providers/Microsoft.App/containerApps/web,GET /providers/Microsoft.App/containerApps/web,GET /providers/Microsoft.App/containerApps/web/revisions,POST /providers/Microsoft.App/containerApps/web/revisions/web--r2/restart,POST /providers/Microsoft.App/containerApps/web/revisions/web--r3/restart" {
		t.Fatalf("restart calls: %s", got)
	}
	for _, a := range []string{"stop", "start"} {
		code, body := e.call(t, "POST", "/v1/apps/web/"+a, tok, "")
		if code != 200 || !strings.Contains(body, `"action":"`+a+`"`) || fa.calls[len(fa.calls)-1] != "POST /providers/Microsoft.App/containerApps/web/"+a {
			t.Fatalf("%s: %d %s %v", a, code, body, fa.calls[len(fa.calls)-1])
		}
	}
	for _, b := range []string{"", `{"confirm":"other"}`} {
		if code, _ := e.call(t, "DELETE", "/v1/apps/web", tok, b); code != 400 {
			t.Fatalf("destroy without confirm %q: %d", b, code)
		}
	}
	if code, _ := e.call(t, "DELETE", "/v1/apps/web", tok, `{"confirm":"web"}`); code != 200 || !slices.Contains(fa.calls, "DELETE /providers/Microsoft.App/containerApps/web") {
		t.Fatalf("destroy: %d", code)
	}
	for _, p := range [][2]string{{"POST", "/v1/apps/web/restart"}, {"POST", "/v1/apps/web/stop"}, {"DELETE", "/v1/apps/web"}} {
		b := ""
		if p[0] == "DELETE" {
			b = `{"confirm":"web"}`
		}
		if code, body := e.call(t, p[0], p[1], tok, b); code != 404 || !strings.Contains(body, "not found in env dev") {
			t.Errorf("%v after destroy: %d %s", p, code, body)
		}
	}
	outsider := e.is.sign("k1", claims(outsider))
	n = len(fa.calls)
	if code, _ := e.call(t, "POST", "/v1/apps/web/restart", outsider, ""); code != 403 {
		t.Fatal("outsider restart")
	}
	if code, _ := e.call(t, "POST", "/v1/apps/Bad/scale", tok, `{"min":0,"max":1}`); code != 400 {
		t.Fatal("bad app name")
	}
	if len(fa.calls) != n {
		t.Fatal("ARM called for a refused request")
	}
}

func TestOperateAudit(t *testing.T) {
	t.Parallel()
	e, _ := newOperateAPI(t)
	tok := e.is.sign("k1", claims(nil))
	e.call(t, "POST", "/v1/apps/web/scale", tok, `{"min":1,"max":2}`)
	e.call(t, "POST", "/v1/apps/web/restart", tok, "")
	e.call(t, "POST", "/v1/apps/web/stop", tok, "")
	e.call(t, "POST", "/v1/apps/web/start", tok, "")
	e.call(t, "DELETE", "/v1/apps/web", tok, `{"confirm":"web"}`)
	logs := e.logs.String()
	for _, a := range []string{"app.scale", "app.restart", "app.stop", "app.start", "app.destroy"} {
		if !strings.Contains(logs, `"msg":"`+a+`","caller":"dev@example.com"`) {
			t.Errorf("no audit line for %s:\n%s", a, logs)
		}
	}
}

func TestDestroyRefusesSelf(t *testing.T) {
	t.Parallel()
	e, fa := newOperateAPIAs(t, "web")
	fa.apps["other"] = true
	tok := e.is.sign("k1", claims(nil))
	n := len(fa.calls)
	code, body := e.call(t, "DELETE", "/v1/apps/web", tok, `{"confirm":"web"}`)
	if code != 409 || !strings.Contains(body, "it is protected (the shipelle server itself)") {
		t.Fatalf("destroy self: %d %s", code, body)
	}
	if len(fa.calls) != n || !fa.apps["web"] {
		t.Fatalf("ARM called for a refused destroy: %v", fa.calls[n:])
	}
	if !strings.Contains(e.logs.String(), `"msg":"app.destroy refused"`) {
		t.Fatalf("no refusal log:\n%s", e.logs.String())
	}
	if code, _ := e.call(t, "DELETE", "/v1/apps/other", tok, `{"confirm":"other"}`); code != 200 || !slices.Contains(fa.calls, "DELETE /providers/Microsoft.App/containerApps/other") {
		t.Fatalf("destroy other: %d", code)
	}
}

func TestConfigSelf(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		"SHIPELLE_SERVER_VAULT_URL": "https://v",
		"SHIPELLE_SERVER_ENV":       "dev", "AZURE_CLIENT_ID": "c", "SHIPELLE_SERVER_SUBSCRIPTION": "s", "SHIPELLE_SERVER_RESOURCE_GROUP": "rg", "SHIPELLE_SERVER_PUBLIC_URL": "https://shipelle.example.com", "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN": testDomain, "SHIPELLE_SERVER_REGISTRY": testRegistry, "SHIPELLE_SERVER_STORAGE_ACCOUNT": testStorageAccount, "SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX": testAudiencePrefix,
	}
	c, err := ConfigFromEnv(func(k string) string { return env[k] })
	if err != nil || c.Self != "" {
		t.Fatalf("without CONTAINER_APP_NAME: %q %v", c.Self, err)
	}
	env["CONTAINER_APP_NAME"] = " shipelle "
	if c, err = ConfigFromEnv(func(k string) string { return env[k] }); err != nil || c.Self != "shipelle" {
		t.Fatalf("with CONTAINER_APP_NAME: %q %v", c.Self, err)
	}
}

func seedSecrets(fv *fakeVault, names ...string) {
	fv.mu.Lock()
	defer fv.mu.Unlock()
	for _, n := range names {
		fv.secrets[n] = "v-" + n
	}
}

func TestDestroyRemovesAppSecrets(t *testing.T) {
	t.Parallel()
	e, fa := newOperateAPI(t)
	tok := e.is.sign("k1", claims(nil))
	seedSecrets(e.fv, "web--db-url", "web--api-key", "web-x--keep", "global--shared")
	code, body := e.call(t, "DELETE", "/v1/apps/web", tok, `{"confirm":"web"}`)
	if code != 200 || !strings.Contains(body, `"secretsRemoved":["api-key","db-url"]`) || fa.apps["web"] {
		t.Fatalf("destroy: %d %s", code, body)
	}
	for _, n := range []string{"web--db-url", "web--api-key"} {
		if _, ok := e.fv.value(n); ok {
			t.Errorf("%s survived the destroy", n)
		}
	}
	for _, n := range []string{"web-x--keep", "global--shared"} {
		if _, ok := e.fv.value(n); !ok {
			t.Errorf("%s was removed by destroying web", n)
		}
	}
	if !strings.Contains(e.logs.String(), `"secretsRemoved":["api-key","db-url"]`) {
		t.Errorf("no audit of the removed names:\n%s", e.logs.String())
	}
	if strings.Contains(e.logs.String(), "v-web--db-url") {
		t.Fatal("a secret value was logged")
	}
	code, body = e.call(t, "GET", "/v1/apps/web/secrets", tok, "")
	var list struct {
		Names   []string            `json:"names"`
		Secrets []map[string]string `json:"secrets"`
	}
	if err := json.Unmarshal([]byte(body), &list); code != 200 || err != nil || len(list.Names) != 0 || len(list.Secrets) != 1 || list.Secrets[0]["source"] != "global" {
		t.Fatalf("secrets list after destroy: %d %s", code, body)
	}
	s := &Server{Vault: Vault{URL: e.fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: e.fv.Client(), RecoverWait: time.Millisecond}}
	set, err := s.appSecrets(context.Background(), "web")
	if err != nil || strings.Join(set.Names, ",") != "shared" {
		t.Fatalf("a new web would get %v %v", set.Names, err)
	}
	if code, body := e.call(t, "PUT", "/v1/apps/web/secrets/db-url", tok, `{"value":"new"}`); code != 204 {
		t.Fatalf("set again after destroy: %d %s", code, body)
	}
	if v, _ := e.fv.value("web--db-url"); v != "new" {
		t.Fatalf("db-url after set again: %q", v)
	}
}

func TestDestroyGoneAppRemovesLeftoverSecrets(t *testing.T) {
	t.Parallel()
	e, _ := newOperateAPI(t)
	tok := e.is.sign("k1", claims(nil))
	seedSecrets(e.fv, "old--leftover", "global--shared")
	code, body := e.call(t, "DELETE", "/v1/apps/old", tok, `{"confirm":"old"}`)
	if code != 200 || !strings.Contains(body, `"state":"gone"`) || !strings.Contains(body, `"secretsRemoved":["leftover"]`) {
		t.Fatalf("destroy of a gone app with secrets: %d %s", code, body)
	}
	if _, ok := e.fv.value("old--leftover"); ok {
		t.Fatal("old--leftover survived")
	}
	if _, ok := e.fv.value("global--shared"); !ok {
		t.Fatal("the global secret was removed")
	}
	if code, body := e.call(t, "DELETE", "/v1/apps/old", tok, `{"confirm":"old"}`); code != 404 || !strings.Contains(body, "not found in env dev") {
		t.Fatalf("destroy of a gone app with nothing left: %d %s", code, body)
	}
}

func TestDestroyRefusedByAzureKeepsSecrets(t *testing.T) {
	t.Parallel()
	e, fa := newOperateAPI(t)
	tok := e.is.sign("k1", claims(nil))
	seedSecrets(e.fv, "web--db-url")
	fa.delete = 409
	if code, _ := e.call(t, "DELETE", "/v1/apps/web", tok, `{"confirm":"web"}`); code != 502 {
		t.Fatalf("refused destroy: %d", code)
	}
	if _, ok := e.fv.value("web--db-url"); !ok {
		t.Fatal("a refused destroy removed the app's secrets")
	}
}

func TestDestroySecretRemovalFailure(t *testing.T) {
	t.Parallel()
	e, fa := newOperateAPI(t)
	tok := e.is.sign("k1", claims(nil))
	seedSecrets(e.fv, "web--db-url", "web--stuck")
	flaky := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/web--stuck") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		e.fv.serve(w, r)
	}))
	t.Cleanup(flaky.Close)
	is := e.is
	cfg := is.config()
	cfg.Subscription, cfg.ResourceGroup = "sub", "rg"
	s := &Server{
		Env:   "dev",
		Auth:  NewAuthenticator(cfg, is.srv.Client()),
		Vault: Vault{URL: flaky.URL, Tokens: staticTokens("vault-tok"), HTTP: flaky.Client(), RecoverWait: time.Millisecond},
		ARM:   arm.Client{BaseURL: fa.srv.URL, Scope: Scope(cfg), Tokens: staticTokens("arm-tok"), HTTP: fa.srv.Client()},
		Log:   slog.New(slog.NewJSONHandler(e.logs, nil)),
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	e2 := &apiEnv{is: is, fv: e.fv, srv: srv, logs: e.logs}
	code, body := e2.call(t, "DELETE", "/v1/apps/web", tok, `{"confirm":"web"}`)
	if code != 502 || !strings.Contains(body, "is destroyed, but its secrets stuck are not removed") || !strings.Contains(body, "shipelle destroy web --confirm web") {
		t.Fatalf("destroy with a stuck secret: %d %s", code, body)
	}
	if _, ok := e.fv.value("web--db-url"); ok {
		t.Fatal("db-url was not removed")
	}
	if _, ok := e.fv.value("web--stuck"); !ok {
		t.Fatal("the fake removed stuck")
	}
}

func (e *apiEnv) fastOps() {
	e.s.waits.opEvery, e.s.waits.opTries = time.Millisecond, 3
}

func TestScaleReportsAzureFailure(t *testing.T) {
	t.Parallel()
	e, fa := newOperateAPI(t)
	e.fastOps()
	fa.opStatus, fa.opError = []string{"InProgress", "Failed"}, "ContainerAppInvalidScale"
	code, body := e.call(t, "POST", "/v1/apps/web/scale", e.is.sign("k1", claims(nil)), `{"min":1,"max":1}`)
	if code != 502 || !strings.Contains(body, "Azure failed to scale web: ContainerAppInvalidScale: the change failed") {
		t.Fatalf("failed scale: %d %s", code, body)
	}
	if strings.Contains(e.logs.String(), `"msg":"app.scale","caller":"dev@example.com","oid"`) {
		t.Fatalf("a failed scale was audited as done: %s", e.logs.String())
	}
}

func TestScaleDone(t *testing.T) {
	t.Parallel()
	e, fa := newOperateAPI(t)
	e.fastOps()
	fa.opStatus = []string{"InProgress", "Succeeded"}
	code, body := e.call(t, "POST", "/v1/apps/web/scale", e.is.sign("k1", claims(nil)), `{"min":1,"max":1}`)
	if code != 200 || !strings.Contains(body, `"state":"done"`) || !strings.Contains(e.logs.String(), `"outcome":"Succeeded"`) {
		t.Fatalf("done scale: %d %s", code, body)
	}
}

func TestScaleStillRunning(t *testing.T) {
	t.Parallel()
	e, fa := newOperateAPI(t)
	e.fastOps()
	fa.opStatus = []string{"InProgress", "InProgress", "InProgress", "InProgress"}
	code, body := e.call(t, "POST", "/v1/apps/web/scale", e.is.sign("k1", claims(nil)), `{"min":1,"max":1}`)
	if code != 200 || !strings.Contains(body, `"state":"accepted"`) {
		t.Fatalf("running scale: %d %s", code, body)
	}
}

func TestOperationInProgressTryAgain(t *testing.T) {
	t.Parallel()
	e, fa := newOperateAPI(t)
	tok := e.is.sign("k1", claims(nil))
	for _, p := range [][2]string{{"/v1/apps/web/scale", `{"min":1,"max":1}`}, {"/v1/apps/web/restart", ""}} {
		fa.busy = 1
		code, body, retry := e.callRetry(t, "POST", p[0], tok, p[1])
		if code != 409 || retry != "30" || !strings.Contains(body, "Azure is still applying an earlier change to web; try again in 30s (shipelle status web shows its provisioning)") || !strings.Contains(body, `"code":"operation_in_progress"`) {
			t.Fatalf("%s busy: %d %q %s", p[0], code, retry, body)
		}
	}
}

func TestRestartRecoversFailed(t *testing.T) {
	t.Parallel()
	e, fa := newOperateAPI(t)
	e.fastOps()
	fa.provisioning, fa.opStatus = "Failed", []string{"Succeeded"}
	n := len(fa.calls)
	code, body := e.call(t, "POST", "/v1/apps/web/restart", e.is.sign("k1", claims(nil)), "")
	if code != 200 || !strings.Contains(body, `"recovered":true`) {
		t.Fatalf("restart of a failed app: %d %s", code, body)
	}
	calls := strings.Join(fa.calls[n:], ",")
	if !strings.HasPrefix(calls, "GET /providers/Microsoft.App/containerApps/web,GET /providers/Microsoft.App/containerApps/web,PATCH /providers/Microsoft.App/containerApps/web,GET "+armOp) || !strings.Contains(calls, "/revisions/web--r2/restart") {
		t.Fatalf("calls: %s", calls)
	}
	var patch map[string]any
	_ = json.Unmarshal([]byte(fa.bodies[n+2]), &patch)
	scale := patch["properties"].(map[string]any)["template"].(map[string]any)["scale"].(map[string]any)
	if scale["minReplicas"] != float64(0) || scale["maxReplicas"] != float64(2) {
		t.Fatalf("re-applied scale %v", scale)
	}
	if s, _ := patch["properties"].(map[string]any)["template"].(map[string]any)["revisionSuffix"].(string); s == "" || s == "r2" {
		t.Fatalf("the recovery re-sent no new revision suffix: %q", s)
	}
	fa.provisioning, fa.opStatus, fa.opError = "Failed", []string{"Failed"}, "ContainerAppInvalidScale"
	code, body = e.call(t, "POST", "/v1/apps/web/restart", e.is.sign("k1", claims(nil)), "")
	if code != 502 || !strings.Contains(body, "Azure failed to re-apply the scale of web: ContainerAppInvalidScale") {
		t.Fatalf("restart whose recovery fails: %d %s", code, body)
	}
}

func (e *apiEnv) callRetry(t *testing.T, method, path, tok, body string) (int, string, string) {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set(ClientHeader, "v1.0.0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	return resp.StatusCode, b.String(), resp.Header.Get("Retry-After")
}

func TestScaleSendsFreshSuffix(t *testing.T) {
	t.Parallel()
	e, fa := newOperateAPI(t)
	e.fastOps()
	tok := e.is.sign("k1", claims(nil))
	var seen []string
	for _, b := range []string{`{"min":1,"max":1}`, `{"min":0,"max":1}`} {
		fa.opStatus = []string{"Succeeded"}
		n := len(fa.bodies)
		code, body := e.call(t, "POST", "/v1/apps/web/scale", tok, b)
		if code != 200 || !strings.Contains(body, `"state":"done"`) {
			t.Fatalf("scale %s: %d %s", b, code, body)
		}
		var patch struct {
			Properties struct {
				Template struct {
					RevisionSuffix string `json:"revisionSuffix"`
				} `json:"template"`
			} `json:"properties"`
		}
		_ = json.Unmarshal([]byte(fa.bodies[n+1]), &patch)
		seen = append(seen, patch.Properties.Template.RevisionSuffix)
	}
	if seen[0] == "" || seen[0] == seen[1] {
		t.Fatalf("revision suffixes %q", seen)
	}
}

func TestScaleReusedSuffixIsAzuresError(t *testing.T) {
	t.Parallel()
	e, fa := newOperateAPI(t)
	e.fastOps()
	fa.opStatus, fa.suffixTaken = []string{"Succeeded"}, true
	code, body := e.call(t, "POST", "/v1/apps/web/scale", e.is.sign("k1", claims(nil)), `{"min":1,"max":1}`)
	if code != 502 || !strings.Contains(body, "Azure failed to scale web: ContainerAppOperationError: Failed to provision revision for container app 'web'") || !strings.Contains(body, "revision with suffix r2 already exists") {
		t.Fatalf("a reused suffix: %d %s", code, body)
	}
}
