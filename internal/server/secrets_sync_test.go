package server

import (
	"bytes"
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

const plainApp = `{"tags":{"ManagedBy":"shipelle"},"properties":{"configuration":{"activeRevisionsMode":"Single","ingress":{"external":true,"targetPort":8080},"secrets":[{"name":"stale"}]},"template":{"containers":[{"name":"web","image":"reg/web:v1","env":[{"name":"MODE","value":"dev"}]},{"name":"side","image":"reg/side:v1","volumeMounts":[{"volumeName":"cache","mountPath":"/cache"}]}],"volumes":[{"name":"cache","storageType":"EmptyDir"}]}}}`

const mountedApp = `{"tags":{"ManagedBy":"shipelle"},"properties":{"configuration":{"secrets":[{"name":"a"}]},"template":{"containers":[{"name":"web","image":"reg/web:v1","volumeMounts":[{"volumeName":"shipelle-secrets","mountPath":"/mnt/secrets"}]}],"volumes":[{"name":"shipelle-secrets","storageType":"Secret"}]}}}`

type syncARM struct {
	mu     sync.Mutex
	app    string
	calls  []string
	bodies []string
	srv    *httptest.Server
}

func newSyncAPI(t *testing.T, self, app string) (*apiEnv, *syncARM) {
	is := newIssuer(t)
	fv := newFakeVault(t)
	fa := &syncARM{app: app}
	fa.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fa.mu.Lock()
		defer fa.mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		rel := strings.TrimPrefix(r.URL.Path, armRG+"/providers/Microsoft.App/containerApps/")
		fa.calls = append(fa.calls, r.Method+" "+rel)
		fa.bodies = append(fa.bodies, string(b))
		switch {
		case !strings.HasPrefix(rel, "web"):
			w.WriteHeader(404)
		case r.Method == "GET" && rel == "web":
			_, _ = w.Write([]byte(fa.app))
		case r.Method == "GET" && rel == "web/revisions":
			_, _ = w.Write([]byte(`{"value":[{"name":"web--r1","properties":{"active":false}},{"name":"web--r2","properties":{"active":true}}]}`))
		case r.Method == "PATCH":
			w.WriteHeader(202)
		case r.Method == "POST":
			w.WriteHeader(200)
		default:
			w.WriteHeader(405)
		}
	}))
	t.Cleanup(fa.srv.Close)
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
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	fv.secrets["web--a"] = "value-a"
	fv.secrets["web--b"] = "value-b"
	fv.secrets["other--a"] = "value-other"
	return &apiEnv{is: is, fv: fv, srv: srv, logs: logs}, fa
}

func (fa *syncARM) patch(t *testing.T) map[string]any {
	t.Helper()
	fa.mu.Lock()
	defer fa.mu.Unlock()
	for i, c := range fa.calls {
		if strings.HasPrefix(c, "PATCH ") {
			var p map[string]any
			if err := json.Unmarshal([]byte(fa.bodies[i]), &p); err != nil {
				t.Fatal(err)
			}
			return p["properties"].(map[string]any)
		}
	}
	t.Fatalf("no PATCH in %v", fa.calls)
	return nil
}

func TestSyncMountsDeclaredAndGivesEveryAppSecretAsEnv(t *testing.T) {
	t.Parallel()
	e, fa := newSyncAPI(t, "", plainApp)
	code, body := e.call(t, "POST", "/v1/apps/web/secrets/sync", e.is.sign("k1", claims(nil)), `{"names":["a"]}`)
	if code != 200 || !strings.Contains(body, `"mount":"/mnt/secrets"`) || !strings.Contains(body, `"newRevision":true`) || !strings.Contains(body, `"names":["a"]`) || !strings.Contains(body, `"secrets":["a","b"]`) {
		t.Fatalf("sync: %d %s", code, body)
	}
	if strings.Contains(body, "value-a") {
		t.Fatal("response carries a value")
	}
	props := fa.patch(t)
	cfg := props["configuration"].(map[string]any)
	secrets := cfg["secrets"].([]any)
	if len(secrets) != 2 || secrets[0].(map[string]any)["name"] != "a" || secrets[0].(map[string]any)["value"] != "value-a" || secrets[1].(map[string]any)["name"] != "b" {
		t.Fatalf("secrets: %v", secrets)
	}
	if cfg["ingress"].(map[string]any)["targetPort"] != float64(8080) || cfg["activeRevisionsMode"] != "Single" {
		t.Fatalf("configuration not preserved: %v", cfg)
	}
	tmpl := props["template"].(map[string]any)
	vols := tmpl["volumes"].([]any)
	if len(vols) != 2 || vols[0].(map[string]any)["name"] != "cache" || vols[1].(map[string]any)["name"] != "shipelle-secrets" || vols[1].(map[string]any)["storageType"] != "Secret" {
		t.Fatalf("volumes: %v", vols)
	}
	cs := tmpl["containers"].([]any)
	web, side := cs[0].(map[string]any), cs[1].(map[string]any)
	webEnv, _ := json.Marshal(web["env"])
	sideEnv, _ := json.Marshal(side["env"])
	if web["image"] != "reg/web:v1" || side["image"] != "reg/side:v1" || string(webEnv) != `[{"name":"MODE","value":"dev"},{"name":"A","secretRef":"a"},{"name":"B","secretRef":"b"}]` || string(sideEnv) != `[{"name":"A","secretRef":"a"},{"name":"B","secretRef":"b"}]` {
		t.Fatalf("containers not preserved: %v", cs)
	}
	webMounts, sideMounts := web["volumeMounts"].([]any), side["volumeMounts"].([]any)
	if len(webMounts) != 1 || webMounts[0].(map[string]any)["mountPath"] != "/mnt/secrets" || len(sideMounts) != 2 || sideMounts[1].(map[string]any)["volumeName"] != "shipelle-secrets" {
		t.Fatalf("mounts: %v %v", webMounts, sideMounts)
	}
	raw, _ := json.Marshal(tmpl)
	if strings.Contains(string(raw), "value-") || !strings.HasPrefix(tmpl["revisionSuffix"].(string), "d") {
		t.Fatalf("a secret value reaches the template, or no new revision: %s", raw)
	}
	if strings.Contains(strings.Join(fa.bodies, ""), "value-other") {
		t.Fatal("another app's secret was written")
	}
	if got := strings.Join(fa.calls, ","); got != "GET web,PATCH web,GET /subscriptions/sub/resourceGroups/rg/providers/Microsoft.App/jobs" {
		t.Fatalf("calls: %s", got)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, `"msg":"secrets.sync","caller":"dev@example.com"`) || !strings.Contains(logs, `"names":["a"]`) || strings.Contains(logs, "value-") {
		t.Fatalf("audit:\n%s", logs)
	}
}

func TestSyncRollsRevisionWhenMountExists(t *testing.T) {
	t.Parallel()
	e, fa := newSyncAPI(t, "", mountedApp)
	code, body := e.call(t, "POST", "/v1/apps/web/secrets/sync", e.is.sign("k1", claims(nil)), `{"names":["b","a"]}`)
	if code != 200 || !strings.Contains(body, `"newRevision":true`) || !strings.Contains(body, `"revision":"web--d`) || !strings.Contains(body, `"names":["a","b"]`) || !strings.Contains(body, `"mount":"/mnt/secrets"`) {
		t.Fatalf("sync: %d %s", code, body)
	}
	props := fa.patch(t)
	tmpl := props["template"].(map[string]any)
	vols := tmpl["volumes"].([]any)
	mounts := tmpl["containers"].([]any)[0].(map[string]any)["volumeMounts"].([]any)
	if len(vols) != 1 || len(mounts) != 1 || mounts[0].(map[string]any)["mountPath"] != "/mnt/secrets" || tmpl["revisionSuffix"] == nil {
		t.Fatalf("template: %v", tmpl)
	}
	if n := len(props["configuration"].(map[string]any)["secrets"].([]any)); n != 2 {
		t.Fatalf("secrets: %d", n)
	}
	if got := strings.Join(fa.calls, ","); got != "GET web,PATCH web,GET /subscriptions/sub/resourceGroups/rg/providers/Microsoft.App/jobs" {
		t.Fatalf("calls: %s", got)
	}
}

func TestSyncNoNamesRemovesMount(t *testing.T) {
	t.Parallel()
	e, fa := newSyncAPI(t, "", mountedApp)
	code, body := e.call(t, "POST", "/v1/apps/web/secrets/sync", e.is.sign("k1", claims(nil)), `{"names":[]}`)
	if code != 200 || !strings.Contains(body, `"names":[]`) || strings.Contains(body, "mount") {
		t.Fatalf("sync: %d %s", code, body)
	}
	props := fa.patch(t)
	if n := len(props["configuration"].(map[string]any)["secrets"].([]any)); n != 2 {
		t.Fatalf("the app's secrets as env: %d", n)
	}
	tmpl := props["template"].(map[string]any)
	if len(tmpl["volumes"].([]any)) != 0 || len(tmpl["containers"].([]any)[0].(map[string]any)["volumeMounts"].([]any)) != 0 {
		t.Fatalf("mount not removed: %v", tmpl)
	}
}

func TestSyncRefuses(t *testing.T) {
	t.Parallel()
	e, fa := newSyncAPI(t, "shipelle", plainApp)
	tok := e.is.sign("k1", claims(nil))
	code, body := e.call(t, "POST", "/v1/apps/web/secrets/sync", tok, `{"names":["a","nope"]}`)
	if code != 409 || !strings.Contains(body, `"missing":["nope"]`) {
		t.Fatalf("missing: %d %s", code, body)
	}
	for _, b := range []string{`{}`, `x`, `{"names":["A"]}`, `{"names":["a--b"]}`, `{"names":["a","a"]}`} {
		if code, _ := e.call(t, "POST", "/v1/apps/web/secrets/sync", tok, b); code != 400 {
			t.Errorf("%s: %d", b, code)
		}
	}
	many := make([]string, 101)
	for i := range many {
		many[i] = "s" + itoa(i)
	}
	raw, _ := json.Marshal(map[string]any{"names": many})
	if code, _ := e.call(t, "POST", "/v1/apps/web/secrets/sync", tok, string(raw)); code != 400 {
		t.Errorf("101 names: %d", code)
	}
	if code, body := e.call(t, "POST", "/v1/apps/shipelle/secrets/sync", tok, `{"names":[]}`); code != 403 || !strings.Contains(body, "for its admins only") {
		t.Errorf("self: %d %s", code, body)
	}
	reader := e.is.sign("k1", claims(outsider))
	if code, _ := e.call(t, "POST", "/v1/apps/web/secrets/sync", reader, `{"names":["a"]}`); code != 403 {
		t.Errorf("reader: %d", code)
	}
	if code, _ := e.call(t, "POST", "/v1/apps/web/secrets/sync", "", `{"names":["a"]}`); code != 401 {
		t.Errorf("anonymous: %d", code)
	}
	if slices.ContainsFunc(fa.calls, func(c string) bool { return !strings.HasPrefix(c, "GET ") }) {
		t.Fatalf("a refused sync changed something: %v", fa.calls)
	}
	e.fv.secrets["ghost--a"] = "v"
	if code, body := e.call(t, "POST", "/v1/apps/ghost/secrets/sync", tok, `{"names":["a"]}`); code != 404 || !strings.Contains(body, "not found in env dev") {
		t.Errorf("unknown app: %d %s", code, body)
	}
}
