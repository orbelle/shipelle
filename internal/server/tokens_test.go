package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/azfake"
)

type tokenEnv struct {
	*apiEnv
	az  *azfake.Server
	s   *Server
	now time.Time
	dp  *fakeDataPlane
}

func newTokenAPI(t *testing.T) *tokenEnv {
	is := newIssuer(t)
	az := azfake.New(t)
	az.ARM[appsPath+"shipelle"] = selfJSON
	az.ARM[regPath+"/generateCredentials"] = `{"username":"shipellepush-x","passwords":[{"name":"password1","value":"s3cret-push"}]}`
	fv := newFakeVault(t)
	dp := newFakeDataPlane(t, "apps/hello")
	logs := &bytes.Buffer{}
	cfg := is.config()
	cfg.Subscription, cfg.ResourceGroup = "11111111-2222-3333-4444-555555555555", "dev-rg"
	e := &tokenEnv{az: az, now: regNow, dp: dp}
	s := &Server{
		Env:        "dev",
		Auth:       NewAuthenticator(cfg, is.srv.Client()),
		Vault:      Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client(), RecoverWait: time.Millisecond},
		ARM:        arm.Client{BaseURL: az.URL, Scope: Scope(cfg), Tokens: staticTokens("arm-tok"), HTTP: az.Client()},
		Log:        slog.New(slog.NewJSONHandler(logs, nil)),
		Self:       "shipelle",
		Registry:   Registry{Server: testRegistry, DataURL: dp.srv.URL, HTTP: dp.srv.Client(), Every: time.Millisecond, Now: func() time.Time { return regNow }},
		TokenCache: NewTokenCache(),
	}
	s.Now = func() time.Time { return e.now }
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	e.apiEnv, e.s = &apiEnv{is: is, fv: fv, srv: srv, logs: logs}, s
	return e
}

func (e *tokenEnv) person() string { return e.is.sign("k1", claims(nil)) }

func (e *tokenEnv) create(t *testing.T, app, body string) map[string]string {
	t.Helper()
	code, out := e.call(t, "POST", "/v1/apps/"+app+"/tokens", e.person(), body)
	if code != 200 {
		t.Fatalf("create %s: %d %s", app, code, out)
	}
	var m map[string]string
	_ = json.Unmarshal([]byte(out), &m)
	return m
}

var deployTokenShape = regexp.MustCompile(`^shipelledt_[0-9a-f]{16}_[A-Za-z0-9_-]{43}$`)

func TestDeployTokenLifecycle(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	req, _ := newReq(t, e.apiEnv, "POST", "/v1/apps/hello/tokens", e.person())
	req.Body = nil
	resp := do(t, req)
	if resp.code != 200 || resp.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("create: %d %s", resp.code, resp.body)
	}
	var created map[string]string
	_ = json.Unmarshal([]byte(resp.body), &created)
	tok, id := created["token"], created["id"]
	if !deployTokenShape.MatchString(tok) || !strings.HasPrefix(tok, "shipelledt_"+id+"_") {
		t.Fatalf("token shape: %q (id %q)", tok, id)
	}
	if created["expires"] != regNow.Add(DefaultTokenTTL).Format(time.RFC3339) || created["created_by"] != "dev@example.com" || created["name"] != "deploy" {
		t.Fatalf("answer: %v", created)
	}
	stored, ok := e.fv.value(TokenVaultPrefix + id)
	if !ok || strings.Contains(stored, tok) || strings.Contains(stored, strings.TrimPrefix(tok, "shipelledt_"+id+"_")) || !strings.Contains(stored, hashDeployToken(tok)) || !strings.Contains(stored, `"app":"hello"`) {
		t.Fatalf("vault holds %q", stored)
	}
	code, list := e.call(t, "GET", "/v1/apps/hello/tokens", e.person(), "")
	if code != 200 || !strings.Contains(list, `"id":"`+id+`"`) || strings.Contains(list, tok) || strings.Contains(list, "hash") || strings.Contains(list, hashDeployToken(tok)) {
		t.Fatalf("list: %d %s", code, list)
	}
	if code, list := e.call(t, "GET", "/v1/apps/other/tokens", e.person(), ""); code != 200 || strings.Contains(list, id) {
		t.Fatalf("other app's list: %d %s", code, list)
	}
	if code, body := e.call(t, "GET", "/v1/apps/hello", tok, ""); code == 401 || code == 403 {
		t.Fatalf("status with the token: %d %s", code, body)
	}
	if code, body := e.call(t, "DELETE", "/v1/apps/other/tokens/"+id, e.person(), ""); code != 404 {
		t.Fatalf("revoke under another app: %d %s", code, body)
	}
	if code, body := e.call(t, "DELETE", "/v1/apps/hello/tokens/"+id, e.person(), ""); code != 200 || !strings.Contains(body, `"revoked":true`) {
		t.Fatalf("revoke: %d %s", code, body)
	}
	if _, ok := e.fv.value(TokenVaultPrefix + id); ok {
		t.Fatal("revoked token still in the vault")
	}
	if code, body := e.call(t, "GET", "/v1/apps/hello", tok, ""); code != 401 || !strings.Contains(body, "revoked") {
		t.Fatalf("revoked token: %d %s", code, body)
	}
	if code, _ := e.call(t, "DELETE", "/v1/apps/hello/tokens/"+id, e.person(), ""); code != 404 {
		t.Fatalf("second revoke: %d", code)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, `"msg":"token.create","caller":"dev@example.com"`) || !strings.Contains(logs, `"msg":"token.revoke","caller":"dev@example.com"`) || !strings.Contains(logs, `"token":"`+id+`"`) {
		t.Fatalf("audit:\n%s", logs)
	}
	if strings.Contains(logs, tok) || strings.Contains(logs, hashDeployToken(tok)) {
		t.Fatalf("token or hash logged:\n%s", logs)
	}
}

func TestDeployTokenExpiry(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	short := e.create(t, "hello", `{"name":"ci","expiry":"24h"}`)
	if short["expires"] != regNow.Add(24*time.Hour).Format(time.RFC3339) || short["name"] != "ci" {
		t.Fatalf("24h: %v", short)
	}
	if year := e.create(t, "hello", `{"expiry":"365d"}`); year["expires"] != regNow.Add(MaxTokenTTL).Format(time.RFC3339) {
		t.Fatalf("365d: %v", year)
	}
	for _, bad := range []string{`{"expiry":"366d"}`, `{"expiry":"30m"}`, `{"expiry":"soon"}`, `{"name":"bad/name"}`, `not json`} {
		if code, body := e.call(t, "POST", "/v1/apps/hello/tokens", e.person(), bad); code != 400 {
			t.Errorf("%s: %d %s", bad, code, body)
		}
	}
	if code, _ := e.call(t, "GET", "/v1/apps/hello", short["token"], ""); code == 401 || code == 403 {
		t.Fatalf("live token refused: %d", code)
	}
	e.now = regNow.Add(25 * time.Hour)
	if code, body := e.call(t, "GET", "/v1/apps/hello", short["token"], ""); code != 401 || !strings.Contains(body, "expired") {
		t.Fatalf("expired token: %d %s", code, body)
	}
	_, list := e.call(t, "GET", "/v1/apps/hello/tokens", e.person(), "")
	if !strings.Contains(list, `"expired":true`) {
		t.Fatalf("list does not show the expired token: %s", list)
	}
}

func TestDeployTokenRefusedWhenWrong(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	tok := e.create(t, "hello", "")["token"]
	tampered := tok[:len(tok)-1] + "A"
	if tampered == tok {
		tampered = tok[:len(tok)-1] + "B"
	}
	unknown := "shipelledt_0123456789abcdef_" + strings.Repeat("A", 43)
	for name, bad := range map[string]string{"tampered": tampered, "unknown": unknown, "malformed": "shipelledt_nope", "truncated": tok[:30]} {
		if code, body := e.call(t, "GET", "/v1/apps/hello", bad, ""); code != 401 {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
}

func TestDeployTokenNotForProtectedApps(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	e.az.ARM[appsPath+"tf"] = `{"name":"tf","tags":{"ManagedBy":"terraform"},"properties":{}}`
	for _, app := range []string{"shipelle", "tf"} {
		if code, body := e.call(t, "POST", "/v1/apps/"+app+"/tokens", e.person(), ""); code != 409 {
			t.Errorf("%s: %d %s", app, code, body)
		}
	}
	if code, _ := e.call(t, "POST", "/v1/apps/hello/tokens", e.is.sign("k1", claims(outsider)), ""); code != 403 {
		t.Errorf("outsider: %d", code)
	}
	if code, _ := e.call(t, "POST", "/v1/apps/shipelletoken/tokens", e.person(), ""); code != 400 {
		t.Errorf("reserved shipelletoken app: %d", code)
	}
}

func TestDeployTokenDeploys(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	tok := e.create(t, "hello", "")["token"]
	e.fv.secrets["hello--greeting"] = "hi there"
	b, _ := json.Marshal(map[string]string{"config": helloTOML, "tag": "abc123", "source": "shipelle"})
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", tok, string(b))
	if code != 200 || !strings.Contains(body, `"image":"exampleregistry.azurecr.io/apps/hello:abc123"`) {
		t.Fatalf("deploy with the token: %d %s", code, body)
	}
	id := strings.Split(tok, "_")[1]
	if !strings.Contains(e.logs.String(), `"msg":"app.deploy","caller":"token:`+id+` (hello)"`) {
		t.Fatalf("deploy audit does not name the token:\n%s", e.logs.String())
	}
}

func TestDeployTokenRegistryPushIsAppScoped(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	tok := e.create(t, "hello", "")["token"]
	code, body := e.call(t, "POST", "/v1/registry/token?app=hello", tok, "")
	if code != 200 || !strings.Contains(body, `"repositories":"apps/hello"`) || !strings.Contains(body, `"password":"s3cret-push"`) {
		t.Fatalf("registry token: %d %s", code, body)
	}
	var smPut, tokPut azfake.Request
	for _, w := range e.az.Writes() {
		switch {
		case w.Method == "PUT" && w.Path == regPath+"/scopeMaps/shipelle-app-hello-push":
			smPut = w
		case w.Method == "PUT" && strings.HasPrefix(w.Path, regPath+"/tokens/shipellepush-"):
			tokPut = w
		}
	}
	var sm struct {
		Properties struct {
			Actions []string `json:"actions"`
		} `json:"properties"`
	}
	_ = json.Unmarshal([]byte(smPut.Body), &sm)
	want := "repositories/apps/hello/content/read,repositories/apps/hello/content/write,repositories/apps/hello/metadata/read"
	if strings.Join(sm.Properties.Actions, ",") != want {
		t.Fatalf("scope map actions: %s", smPut.Body)
	}
	if !strings.Contains(tokPut.Body, `"scopeMapId":"`+regPath+`/scopeMaps/shipelle-app-hello-push"`) {
		t.Fatalf("token bound to: %s", tokPut.Body)
	}
	n := len(e.az.Writes())
	if code, _ := e.call(t, "POST", "/v1/registry/token?app=hello", tok, ""); code != 200 {
		t.Fatalf("second: %d", code)
	}
	for _, w := range e.az.Writes()[n:] {
		if strings.Contains(w.Path, "/scopeMaps/") {
			t.Fatalf("scope map written again: %s %s", w.Method, w.Path)
		}
	}
	for _, q := range []string{"", "?app=other"} {
		if code, _ := e.call(t, "POST", "/v1/registry/token"+q, tok, ""); code != 403 {
			t.Errorf("registry token %q: %d", q, code)
		}
	}
	code, body = e.call(t, "POST", "/v1/registry/token", e.person(), "")
	if code != 200 || !strings.Contains(body, `"repositories":"apps/*"`) {
		t.Fatalf("a person keeps apps/*: %d %s", code, body)
	}
}

func TestDeployTokenScopeMapRoleMissing(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	tok := e.create(t, "hello", "")["token"]
	e.az.Fail["PUT "+regPath+"/scopeMaps/shipelle-app-hello-push"] = 403
	code, body := e.call(t, "POST", "/v1/registry/token?app=hello", tok, "")
	if code != 502 || !strings.Contains(body, "custom role Registry token issuer") || !strings.Contains(body, "docs/install.md") {
		t.Fatalf("no scope map write: %d %s", code, body)
	}
	for _, w := range e.az.Writes() {
		if strings.HasPrefix(w.Path, regPath+"/tokens/") && w.Method == "PUT" {
			t.Fatalf("issued a token without the app scope map: %s", w.Path)
		}
	}
}

func TestDestroyRevokesDeployTokens(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	e.az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"properties":{}}`
	hello := e.create(t, "hello", "")
	other := e.create(t, "other", "")
	e.az.ARM[regPath+"/scopeMaps/shipelle-app-hello-push"] = `{}`
	e.az.ARM[regPath+"/tokens"] = `{"value":[{"name":"shipellepush-1-aaaaaa","properties":{"scopeMapId":"` + regPath + `/scopeMaps/shipelle-app-hello-push"}},{"name":"shipellepush-1-bbbbbb","properties":{"scopeMapId":"` + regPath + `/scopeMaps/shipelle-apps-push"}}]}`
	code, body := e.call(t, "DELETE", "/v1/apps/hello", e.person(), `{"confirm":"hello"}`)
	if code != 200 || !strings.Contains(body, `"tokensRevoked":["`+hello["id"]+`"]`) {
		t.Fatalf("destroy: %d %s", code, body)
	}
	if _, ok := e.fv.value(TokenVaultPrefix + hello["id"]); ok {
		t.Fatal("hello's token survived destroy")
	}
	if _, ok := e.fv.value(TokenVaultPrefix + other["id"]); !ok {
		t.Fatal("destroy removed another app's token")
	}
	var deleted []string
	for _, w := range e.az.Writes() {
		if w.Method == "DELETE" && strings.HasPrefix(w.Path, regPath) && !strings.Contains(w.Path, "/tokens/shipelledel-") {
			deleted = append(deleted, strings.TrimPrefix(w.Path, regPath))
		}
	}
	if strings.Join(deleted, ",") != "/tokens/shipellepush-1-aaaaaa,/scopeMaps/shipelle-app-hello-push" {
		t.Fatalf("registry deletes: %v", deleted)
	}
	if code, _ := e.call(t, "GET", "/v1/apps/hello", hello["token"], ""); code != 401 {
		t.Fatalf("token after destroy: %d", code)
	}
}

func TestDeployTokenRouteTable(t *testing.T) {
	t.Parallel()
	for _, scope := range []string{ScopeDeploy, ScopeSecrets} {
		t.Run(scope, func(t *testing.T) { checkTokenRouteTable(t, scope, false) })
	}
	t.Run("deploy with logs", func(t *testing.T) { checkTokenRouteTable(t, ScopeDeploy, true) })
}

func checkTokenRouteTable(t *testing.T, scope string, logs bool) {
	e := newTokenAPI(t)
	tok := e.create(t, "hello", `{"scope":"`+scope+`","logs":`+strconv.FormatBool(logs)+`}`)["token"]
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	routes := regexp.MustCompile(`mux\.HandleFunc\("([A-Z]+) ([^"]+)", (?:s\.kicks\("[^"]+", )?s\.(?:reader|deployer|admin)\(`).FindAllStringSubmatch(string(src), -1)
	if len(routes) < 40 {
		t.Fatalf("found only %d guarded routes", len(routes))
	}
	fill := strings.NewReplacer("{db}", "appdb", "{who}", "dev@example.com", "{name}", "greeting", "{test}", "smoke", "{execution}", "e1", "{id}", "0123456789abcdef", "{dataset}", "users")
	families := map[string]bool{}
	for _, r := range routes {
		method, pattern := r[1], r[2]
		for _, app := range []string{"hello", "other"} {
			path := fill.Replace(strings.ReplaceAll(pattern, "{app}", app))
			if pattern == "/v1/registry/token" {
				path += "?app=" + app
			}
			allowed := (scopeRoutes(scope)[method+" "+pattern] || logs && pattern == "/v1/apps/{app}/logs") && (app == "hello" || pattern == "/v1/env")
			code, body := e.call(t, method, path, tok, "{}")
			if allowed && code == 403 {
				t.Errorf("%s %s refused: %s", method, path, body)
			}
			if !allowed && code != 403 {
				t.Errorf("%s %s: %d, want 403 (%s)", method, path, code, body)
			}
			if !allowed && app == "hello" {
				for _, f := range []string{"secrets", "exec", "scale", "databases", "tokens", "data", "deploy"} {
					if strings.Contains(pattern, f) {
						families[f] = true
					}
				}
				if method == "DELETE" && pattern == "/v1/apps/{app}" {
					families["destroy"] = true
				}
			}
		}
	}
	for _, f := range []string{"secrets", "exec", "destroy", "scale", "databases", "tokens", "data", "deploy"} {
		if !families[f] {
			t.Errorf("no refusal checked for %s", f)
		}
	}
}
