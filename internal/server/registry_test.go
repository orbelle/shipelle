package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/azfake"
	"github.com/orbelle/shipelle/internal/secretname"
)

const regPath = azfake.GroupPath + "/providers/Microsoft.ContainerRegistry/registries/exampleregistry"

var regNow = time.Date(2026, 11, 30, 6, 0, 0, 0, time.UTC)

func newRegistryAPI(t *testing.T, registry string) (*apiEnv, *azfake.Server) {
	is := newIssuer(t)
	az := azfake.New(t)
	az.ARM[appsPath+"shipelle"] = selfJSON
	fv := newFakeVault(t)
	fv.secrets["hello--greeting"] = "hi there"
	logs := &bytes.Buffer{}
	cfg := is.config()
	cfg.Subscription, cfg.ResourceGroup = "11111111-2222-3333-4444-555555555555", "dev-rg"
	s := &Server{
		Env:      "dev",
		Auth:     NewAuthenticator(cfg, is.srv.Client()),
		Vault:    Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client(), RecoverWait: time.Millisecond},
		ARM:      arm.Client{BaseURL: az.URL, Scope: Scope(cfg), Tokens: staticTokens("arm-tok"), HTTP: az.Client()},
		Log:      slog.New(slog.NewJSONHandler(logs, nil)),
		Self:     "shipelle",
		Registry: Registry{Server: registry, Every: time.Millisecond, Now: func() time.Time { return regNow }},
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &apiEnv{is: is, fv: fv, srv: srv, logs: logs}, az
}

func TestRegistryToken(t *testing.T) {
	t.Parallel()
	e, az := newRegistryAPI(t, testRegistry)
	old := "shipellepush-" + itoa(int(regNow.Add(-time.Minute).Unix())) + "-aaaaaa"
	live := "shipellepush-" + itoa(int(regNow.Add(time.Minute).Unix())) + "-bbbbbb"
	az.ARM[regPath+"/tokens"] = `{"value":[{"name":"` + old + `"},{"name":"` + live + `"},{"name":"someone-elses"}]}`
	az.ARM[regPath+"/tokens/"+old] = `{}`
	az.ARM[regPath+"/generateCredentials"] = `{"username":"shipellepush-x","passwords":[{"name":"password1","value":"s3cret-push"}]}`
	req, _ := newReq(t, e, "POST", "/v1/registry/token", e.is.sign("k1", claims(nil)))
	resp := do(t, req)
	if resp.code != 200 || resp.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("token: %d %s", resp.code, resp.body)
	}
	var out map[string]string
	_ = json.Unmarshal([]byte(resp.body), &out)
	wantExp := regNow.Add(time.Hour).Format(time.RFC3339)
	if out["registry"] != testRegistry || out["password"] != "s3cret-push" || out["username"] != "shipellepush-x" || out["expires"] != wantExp || out["repositories"] != "apps/*" {
		t.Fatalf("answer: %v", out)
	}
	var put, gen azfake.Request
	var deleted []string
	for _, w := range az.Writes() {
		switch {
		case w.Method == "PUT":
			put = w
		case w.Method == "POST":
			gen = w
		case w.Method == "DELETE":
			deleted = append(deleted, w.Path)
		}
	}
	name := strings.TrimPrefix(put.Path, regPath+"/tokens/")
	if !strings.HasPrefix(name, "shipellepush-"+itoa(int(regNow.Add(time.Hour).Unix()))+"-") || len(name) > 50 {
		t.Fatalf("token name %q (%s)", name, put.Path)
	}
	if put.Body != `{"properties":{"scopeMapId":"`+regPath+`/scopeMaps/shipelle-apps-push","status":"enabled"}}` {
		t.Fatalf("token body: %s", put.Body)
	}
	var g map[string]string
	_ = json.Unmarshal([]byte(gen.Body), &g)
	if gen.Path != regPath+"/generateCredentials" || g["tokenId"] != regPath+"/tokens/"+name || g["expiry"] != wantExp {
		t.Fatalf("generateCredentials: %s %s", gen.Path, gen.Body)
	}
	if strings.Join(deleted, ",") != regPath+"/tokens/"+old {
		t.Fatalf("deleted %v", deleted)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, `"msg":"registry.token","caller":"dev@example.com"`) || !strings.Contains(logs, `"token":"`+name) || !strings.Contains(logs, `"expires":"`+wantExp) || !strings.Contains(logs, `"scopeMap":"shipelle-apps-push"`) || strings.Contains(logs, "s3cret-push") {
		t.Fatalf("audit:\n%s", logs)
	}
}

func TestRegistryTokenRefuses(t *testing.T) {
	t.Parallel()
	e, az := newRegistryAPI(t, testRegistry)
	if code, _ := e.call(t, "POST", "/v1/registry/token", e.is.sign("k1", claims(outsider)), ""); code != 403 {
		t.Errorf("outsider: %d", code)
	}
	if code, _ := e.call(t, "POST", "/v1/registry/token", "", ""); code != 401 {
		t.Errorf("anonymous: %d", code)
	}
	if len(az.Requests) != 0 {
		t.Fatalf("ARM called: %v", az.Requests)
	}
	if code, body := e.call(t, "POST", "/v1/registry/token", e.is.sign("k1", claims(nil)), ""); code != 502 || !strings.Contains(body, "is not in env dev yet") {
		t.Errorf("no registry in Azure: %d %s", code, body)
	}
	none, _ := newRegistryAPI(t, "")
	if code, body := none.call(t, "POST", "/v1/registry/token", none.is.sign("k1", claims(nil)), ""); code != 409 || !strings.Contains(body, "no registry of its own") {
		t.Errorf("unconfigured: %d %s", code, body)
	}
	az.ARM[regPath+"/generateCredentials"] = `{"username":"x","passwords":[]}`
	if code, body := e.call(t, "POST", "/v1/registry/token", e.is.sign("k1", claims(nil)), ""); code != 502 || !strings.Contains(body, "no password") {
		t.Errorf("no password: %d %s", code, body)
	}
}

func TestPushTokenExpiry(t *testing.T) {
	t.Parallel()
	if exp, ok := pushTokenExpiry("shipellepush-1764482400-abcdef"); !ok || exp.Unix() != 1764482400 {
		t.Fatalf("parse: %v %v", exp, ok)
	}
	for _, n := range []string{"other-1", "shipellepush-x-y", "shipellepush-"} {
		if _, ok := pushTokenExpiry(n); ok {
			t.Errorf("%q parsed", n)
		}
	}
}

func TestAppsCreate(t *testing.T) {
	t.Parallel()
	e, az := newRegistryAPI(t, testRegistry)
	tok := e.is.sign("k1", claims(nil))
	code, body := e.call(t, "POST", "/v1/apps/hello/create", tok, "")
	if code != 200 || !strings.Contains(body, `"repository":"exampleregistry.azurecr.io/apps/hello"`) || !strings.Contains(body, `"deployed":false`) {
		t.Fatalf("create: %d %s", code, body)
	}
	if len(az.Writes()) != 0 {
		t.Fatalf("create wrote to Azure: %v", az.Writes())
	}
	if !strings.Contains(e.logs.String(), `"msg":"app.create","caller":"dev@example.com"`) {
		t.Fatalf("audit:\n%s", e.logs.String())
	}
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"properties":{}}`
	if code, body := e.call(t, "POST", "/v1/apps/hello/create", tok, ""); code != 200 || !strings.Contains(body, `"deployed":true`) {
		t.Fatalf("deployed: %d %s", code, body)
	}
	az.ARM[appsPath+"tf"] = `{"name":"tf","tags":{"ManagedBy":"terraform"},"properties":{}}`
	if code, body := e.call(t, "POST", "/v1/apps/tf/create", tok, ""); code != 409 || !strings.Contains(body, "Terraform") {
		t.Errorf("terraform: %d %s", code, body)
	}
	if code, body := e.call(t, "POST", "/v1/apps/shipelle/create", tok, ""); code != 409 || !strings.Contains(body, "shipelle server itself") {
		t.Errorf("self: %d %s", code, body)
	}
	for _, reserved := range []string{"clerk", "accounts", "clkmail"} {
		if code, body := e.call(t, "POST", "/v1/apps/"+reserved+"/create", tok, ""); code != 400 || !strings.Contains(body, "reserved") {
			t.Fatalf("reserved name %s: %d %s", reserved, code, body)
		}
		if code, body := e.call(t, "POST", "/v1/apps/"+reserved+"/deploy", tok, "{}"); code != 400 || !strings.Contains(body, "reserved") {
			t.Fatalf("deploy of reserved name %s: %d %s", reserved, code, body)
		}
	}
	if code, _ := e.call(t, "POST", "/v1/apps/Bad/create", tok, ""); code != 400 {
		t.Errorf("bad name: %d", code)
	}
	if code, _ := e.call(t, "POST", "/v1/apps/hello/create", e.is.sign("k1", claims(outsider)), ""); code != 403 {
		t.Errorf("outsider: %d", code)
	}
}

func TestDeployFromTheServersRegistry(t *testing.T) {
	t.Parallel()
	e, az := newRegistryAPI(t, testRegistry)
	b, _ := json.Marshal(map[string]string{"config": helloTOML, "tag": "v1", "source": "shipelle"})
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), string(b))
	if code != 200 || !strings.Contains(body, `"image":"exampleregistry.azurecr.io/apps/hello:v1"`) {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, put := onlyWrite(t, az)
	cfg := put["properties"].(map[string]any)["configuration"].(map[string]any)
	regs, _ := json.Marshal(cfg["registries"])
	if string(regs) != `[{"identity":"`+pullIdentity+`","server":"exampleregistry.azurecr.io"}]` {
		t.Fatalf("registries: %s", regs)
	}
	img := put["properties"].(map[string]any)["template"].(map[string]any)["containers"].([]any)[0].(map[string]any)["image"]
	if img != "exampleregistry.azurecr.io/apps/hello:v1" {
		t.Fatalf("image: %v", img)
	}
	b, _ = json.Marshal(map[string]string{"config": helloTOML, "tag": "v1", "source": "elsewhere"})
	if code, _ := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), string(b)); code != 400 {
		t.Errorf("unknown source: %d", code)
	}
	none, az2 := newRegistryAPI(t, "")
	b, _ = json.Marshal(map[string]string{"config": helloTOML, "tag": "v1", "source": "shipelle"})
	if code, body := none.call(t, "POST", "/v1/apps/hello/deploy", none.is.sign("k1", claims(nil)), string(b)); code != 409 || !strings.Contains(body, "no registry of its own") || len(az2.Writes()) != 0 {
		t.Errorf("unconfigured: %d %s", code, body)
	}
}

func TestConfigRegistry(t *testing.T) {
	t.Parallel()
	base := map[string]string{"SHIPELLE_SERVER_VAULT_URL": "https://v", "SHIPELLE_SERVER_ENV": "dev", "AZURE_CLIENT_ID": "c", "SHIPELLE_SERVER_SUBSCRIPTION": "s", "SHIPELLE_SERVER_RESOURCE_GROUP": "rg", "SHIPELLE_SERVER_PUBLIC_URL": "https://shipelle.example.com", "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN": testDomain, "SHIPELLE_SERVER_REGISTRY": testRegistry, "SHIPELLE_SERVER_STORAGE_ACCOUNT": testStorageAccount, "SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX": testAudiencePrefix}
	get := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	c, err := ConfigFromEnv(get(base))
	if err != nil || c.Registry != testRegistry {
		t.Fatalf("set: %q %v", c.Registry, err)
	}
	base["SHIPELLE_SERVER_REGISTRY"] = " Other.azurecr.io "
	if c, _ := ConfigFromEnv(get(base)); c.Registry != "other.azurecr.io" {
		t.Fatalf("lowercased: %q", c.Registry)
	}
	delete(base, "SHIPELLE_SERVER_REGISTRY")
	if _, err := ConfigFromEnv(get(base)); err == nil || !strings.Contains(err.Error(), "SHIPELLE_SERVER_REGISTRY") {
		t.Fatalf("no built-in registry: %v", err)
	}
}

type result struct {
	code   int
	body   string
	header http.Header
}

func newReq(t *testing.T, e *apiEnv, method, path, tok string) (*http.Request, error) {
	req, err := http.NewRequest(method, e.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set(ClientHeader, "v1.0.0")
	return req, nil
}

func do(t *testing.T, req *http.Request) result {
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	return result{resp.StatusCode, b.String(), resp.Header}
}

type fakeDataPlane struct {
	mu          sync.Mutex
	srv         *httptest.Server
	repos       map[string]bool
	unauth      int
	tokenStatus int
	exchanges   []string
	deletes     []string
}

func newFakeDataPlane(t *testing.T, repos ...string) *fakeDataPlane {
	d := &fakeDataPlane{repos: map[string]bool{}}
	for _, r := range repos {
		d.repos[r] = true
	}
	d.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/oauth2/token":
			user, pass, _ := r.BasicAuth()
			d.exchanges = append(d.exchanges, user+" "+pass+" "+r.URL.Query().Get("service")+" "+r.URL.Query().Get("scope"))
			if d.unauth > 0 {
				d.unauth--
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if d.tokenStatus != 0 {
				w.WriteHeader(d.tokenStatus)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "acr-bearer"})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/acr/v1/"):
			repo := strings.TrimPrefix(r.URL.Path, "/acr/v1/")
			d.deletes = append(d.deletes, r.Header.Get("Authorization")+" "+repo)
			if r.Header.Get("Authorization") != "Bearer acr-bearer" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if !d.repos[repo] {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			delete(d.repos, repo)
			w.WriteHeader(http.StatusAccepted)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(d.srv.Close)
	return d
}

func newDestroyRegistryAPI(t *testing.T, dp *fakeDataPlane) (*apiEnv, *azfake.Server) {
	is := newIssuer(t)
	az := azfake.New(t)
	az.ARM[regPath+"/generateCredentials"] = `{"username":"shipelledel-x","passwords":[{"name":"password1","value":"s3cret-del"}]}`
	fv := newFakeVault(t)
	logs := &bytes.Buffer{}
	cfg := is.config()
	cfg.Subscription, cfg.ResourceGroup = "11111111-2222-3333-4444-555555555555", "dev-rg"
	s := &Server{
		Env:      "dev",
		Auth:     NewAuthenticator(cfg, is.srv.Client()),
		Vault:    Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client(), RecoverWait: time.Millisecond},
		ARM:      arm.Client{BaseURL: az.URL, Scope: Scope(cfg), Tokens: staticTokens("arm-tok"), HTTP: az.Client()},
		Log:      slog.New(slog.NewJSONHandler(logs, nil)),
		Self:     "shipelle",
		Registry: Registry{Server: testRegistry, DataURL: dp.srv.URL, HTTP: dp.srv.Client(), Every: time.Millisecond, Now: func() time.Time { return regNow }},
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &apiEnv{is: is, fv: fv, srv: srv, logs: logs}, az
}

func tokenWrites(az *azfake.Server) (puts, deletes []azfake.Request) {
	for _, w := range az.Writes() {
		if !strings.HasPrefix(w.Path, regPath+"/tokens/") {
			continue
		}
		switch w.Method {
		case "PUT":
			puts = append(puts, w)
		case "DELETE":
			deletes = append(deletes, w)
		}
	}
	return puts, deletes
}

func TestDestroyRemovesRepository(t *testing.T) {
	t.Parallel()
	dp := newFakeDataPlane(t, "apps/web", "apps/web-x")
	dp.unauth = 2
	e, az := newDestroyRegistryAPI(t, dp)
	az.ARM[appsPath+"web"] = `{"name":"web","tags":{"ManagedBy":"shipelle"}}`
	tok := e.is.sign("k1", claims(nil))
	code, body := e.call(t, "DELETE", "/v1/apps/web", tok, `{"confirm":"web"}`)
	if code != 200 || !strings.Contains(body, `"repositoryRemoved":"exampleregistry.azurecr.io/apps/web"`) {
		t.Fatalf("destroy: %d %s", code, body)
	}
	if dp.repos["apps/web"] || !dp.repos["apps/web-x"] {
		t.Fatalf("repositories after destroy: %v", dp.repos)
	}
	puts, dels := tokenWrites(az)
	if len(puts) != 1 || len(dels) != 1 || puts[0].Path != dels[0].Path {
		t.Fatalf("token writes: puts %v deletes %v", puts, dels)
	}
	name := strings.TrimPrefix(puts[0].Path, regPath+"/tokens/")
	if !strings.HasPrefix(name, "shipelledel-"+itoa(int(regNow.Add(DeleteTokenTTL).Unix()))+"-") {
		t.Fatalf("token name %q", name)
	}
	if puts[0].Body != `{"properties":{"scopeMapId":"`+regPath+`/scopeMaps/shipelle-apps-delete","status":"enabled"}}` {
		t.Fatalf("token body: %s", puts[0].Body)
	}
	want := "shipelledel-x s3cret-del exampleregistry.azurecr.io repository:apps/web:delete"
	if len(dp.exchanges) != 3 || dp.exchanges[2] != want {
		t.Fatalf("exchanges: %v", dp.exchanges)
	}
	if strings.Join(dp.deletes, ",") != "Bearer acr-bearer apps/web" {
		t.Fatalf("data plane deletes: %v", dp.deletes)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, `"repository":"exampleregistry.azurecr.io/apps/web"`) || strings.Contains(logs, "s3cret-del") || strings.Contains(logs, "acr-bearer") {
		t.Fatalf("audit:\n%s", logs)
	}
}

func TestDestroyWithoutRepository(t *testing.T) {
	t.Parallel()
	dp := newFakeDataPlane(t)
	e, az := newDestroyRegistryAPI(t, dp)
	az.ARM[appsPath+"web"] = `{"name":"web","tags":{"ManagedBy":"shipelle"}}`
	code, body := e.call(t, "DELETE", "/v1/apps/web", e.is.sign("k1", claims(nil)), `{"confirm":"web"}`)
	if code != 200 || !strings.Contains(body, `"repositoryRemoved":""`) {
		t.Fatalf("destroy: %d %s", code, body)
	}
	if _, dels := tokenWrites(az); len(dels) != 1 {
		t.Fatalf("token not deleted: %v", dels)
	}
}

func TestDestroyGoneAppRemovesRepository(t *testing.T) {
	t.Parallel()
	dp := newFakeDataPlane(t, "apps/old")
	e, _ := newDestroyRegistryAPI(t, dp)
	tok := e.is.sign("k1", claims(nil))
	code, body := e.call(t, "DELETE", "/v1/apps/old", tok, `{"confirm":"old"}`)
	if code != 200 || !strings.Contains(body, `"state":"gone"`) || !strings.Contains(body, `"repositoryRemoved":"exampleregistry.azurecr.io/apps/old"`) || dp.repos["apps/old"] {
		t.Fatalf("gone app with a repository: %d %s", code, body)
	}
	if code, body := e.call(t, "DELETE", "/v1/apps/old", tok, `{"confirm":"old"}`); code != 404 || !strings.Contains(body, "not found in env dev") {
		t.Fatalf("nothing left: %d %s", code, body)
	}
}

func TestDestroyRefusedIssuesNoDeleteToken(t *testing.T) {
	t.Parallel()
	dp := newFakeDataPlane(t, "apps/web")
	e, az := newDestroyRegistryAPI(t, dp)
	az.ARM[appsPath+"web"] = `{"name":"web","tags":{"ManagedBy":"shipelle"}}`
	az.Fail["DELETE "+appsPath+"web"] = 409
	if code, _ := e.call(t, "DELETE", "/v1/apps/web", e.is.sign("k1", claims(nil)), `{"confirm":"web"}`); code != 502 {
		t.Fatalf("refused destroy: %d", code)
	}
	if puts, _ := tokenWrites(az); len(puts) != 0 || !dp.repos["apps/web"] {
		t.Fatalf("a refused destroy touched the registry: %v %v", puts, dp.repos)
	}
}

func TestDestroyRepositoryFailure(t *testing.T) {
	t.Parallel()
	dp := newFakeDataPlane(t, "apps/web")
	dp.tokenStatus = http.StatusForbidden
	e, az := newDestroyRegistryAPI(t, dp)
	az.ARM[appsPath+"web"] = `{"name":"web","tags":{"ManagedBy":"shipelle"}}`
	code, body := e.call(t, "DELETE", "/v1/apps/web", e.is.sign("k1", claims(nil)), `{"confirm":"web"}`)
	if code != 502 || !strings.Contains(body, "the app web is destroyed, but its registry repository exampleregistry.azurecr.io/apps/web is not removed") || !strings.Contains(body, "shipelle destroy web --confirm web") {
		t.Fatalf("exchange refused: %d %s", code, body)
	}
	if _, dels := tokenWrites(az); len(dels) != 1 {
		t.Fatalf("token not deleted after a failure: %v", dels)
	}
	dp.tokenStatus, dp.unauth = 0, 100
	code, body = e.call(t, "DELETE", "/v1/apps/web", e.is.sign("k1", claims(nil)), `{"confirm":"web"}`)
	if code != 502 || !strings.Contains(body, "grace period") {
		t.Fatalf("token never valid: %d %s", code, body)
	}
}

func TestDeleteTokenExpiry(t *testing.T) {
	t.Parallel()
	if exp, ok := pushTokenExpiry("shipelledel-1764482400-abcdef"); !ok || exp.Unix() != 1764482400 {
		t.Fatalf("shipelledel expiry: %v %v", exp, ok)
	}
}

func TestTheServerMakesTheSharedScopeMaps(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, method, path, body string
		actions                  []string
	}{
		{"shipelle-apps-push", "POST", "/v1/registry/token", "", []string{"content/read", "content/write", "metadata/read"}},
		{"shipelle-apps-delete", "DELETE", "/v1/apps/web", `{"confirm":"web"}`, []string{"content/delete", "content/read", "metadata/read"}},
	} {
		dp := newFakeDataPlane(t, "apps/web")
		e, az := newDestroyRegistryAPI(t, dp)
		az.ARM[appsPath+"web"] = `{"name":"web","tags":{"ManagedBy":"shipelle"}}`
		tok := e.is.sign("k1", claims(nil))
		if code, body := e.call(t, c.method, c.path, tok, c.body); code != 200 {
			t.Fatalf("%s: %d %s", c.name, code, body)
		}
		mapPath := regPath + "/scopeMaps/" + c.name
		var got struct {
			Properties struct {
				Description string   `json:"description"`
				Actions     []string `json:"actions"`
			} `json:"properties"`
		}
		if err := json.Unmarshal([]byte(az.ARM[mapPath]), &got); err != nil {
			t.Fatalf("%s was not made: %v", c.name, err)
		}
		var want []string
		for _, a := range c.actions {
			want = append(want, "repositories/apps/*/"+a)
		}
		if strings.Join(got.Properties.Actions, ",") != strings.Join(want, ",") || got.Properties.Description == "" {
			t.Fatalf("%s: %+v", c.name, got.Properties)
		}
		az.ARM[appsPath+"web"] = `{"name":"web","tags":{"ManagedBy":"shipelle"}}`
		if code, body := e.call(t, c.method, c.path, tok, c.body); code != 200 {
			t.Fatalf("%s again: %d %s", c.name, code, body)
		}
		made := 0
		for _, w := range az.Writes() {
			if w.Path == mapPath {
				made++
			}
		}
		if made != 1 {
			t.Errorf("%s was written %d times, want once", c.name, made)
		}
	}
}

func TestScopeMapFailureNamesTheCustomRole(t *testing.T) {
	t.Parallel()
	e, az := newRegistryAPI(t, testRegistry)
	az.Fail["PUT "+regPath+"/scopeMaps/shipelle-apps-push"] = 403
	code, body := e.call(t, "POST", "/v1/registry/token", e.is.sign("k1", claims(nil)), "")
	if code != 502 || !strings.Contains(body, "custom role Registry token issuer") {
		t.Fatalf("no scope map write: %d %s", code, body)
	}
	if puts, _ := tokenWrites(az); len(puts) != 0 {
		t.Fatalf("a token was issued without its scope map: %v", puts)
	}
}

func TestRegistryNamesFitTheirLimit(t *testing.T) {
	t.Parallel()
	const limit = 50
	app := "a" + strings.Repeat("b", 31)
	for len(app) > 0 && secretname.CheckApp(app) != nil {
		app = app[:len(app)-1]
	}
	if app == "" || secretname.CheckApp(app+"b") == nil {
		t.Fatalf("not the longest app name: %q", app)
	}
	for _, n := range []string{AppScopeMap(app), PushScopeMap, DeleteScopeMap, PushTokenPrefix + "9999999999-abcdef", DeleteTokenPrefix + "9999999999-abcdef"} {
		if len(n) > limit || len(n) < 5 {
			t.Errorf("%s has %d characters, the registry takes 5 to %d", n, len(n), limit)
		}
	}
}
