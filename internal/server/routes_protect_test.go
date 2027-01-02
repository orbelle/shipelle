package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/azfake"
)

type routeCall struct {
	path string
	body string
}

type routeRule struct {
	pattern   string
	refuses   []routeCall
	skips     []routeCall
	leavesApp string
}

const (
	reads       = "reads only"
	vaultOnly   = "writes shipelle's own Key Vault entries, no app"
	settingOnly = "writes a dashboard setting, no app"
)

var routeRules = []routeRule{
	{pattern: "GET /healthz", leavesApp: reads},
	{pattern: "GET /v1/auth/config", leavesApp: reads},
	{pattern: "GET /v1/me", leavesApp: reads},
	{pattern: "GET /v1/env", leavesApp: reads},
	{pattern: "GET /v1/apps", leavesApp: reads},
	{pattern: "GET /v1/databases", leavesApp: reads},
	{pattern: "POST /v1/databases/{db}", leavesApp: "makes a database, no app"},
	{pattern: "GET /v1/databases/{db}/deletion", leavesApp: reads},
	{pattern: "DELETE /v1/databases/{db}", leavesApp: "deletes a database that no app is attached to"},
	{pattern: "POST /v1/databases/{db}/attach", refuses: []routeCall{{"/v1/databases/orders/attach", `{"app":"theirs"}`}}},
	{pattern: "POST /v1/databases/{db}/detach", refuses: []routeCall{{"/v1/databases/orders/detach", `{"app":"theirs"}`}}},
	{pattern: "GET /v1/databases/{db}/backups", leavesApp: reads},
	{pattern: "GET /v1/databases/{db}/users", leavesApp: reads},
	{pattern: "POST /v1/databases/{db}/users", refuses: []routeCall{{"/v1/databases/orders/users", `{"who":"theirs","role":"reader"}`}}},
	{pattern: "PUT /v1/databases/{db}/users/{who}", refuses: []routeCall{{"/v1/databases/orders/users/theirs", `{"role":"reader"}`}}},
	{pattern: "DELETE /v1/databases/{db}/users/{who}", refuses: []routeCall{{"/v1/databases/orders/users/theirs", ""}}},
	{pattern: "GET /v1/databases/{db}/connect", leavesApp: "opens a database session for a person, no app"},
	{pattern: "GET /v1/storage", leavesApp: reads},
	{pattern: "POST /v1/storage/{bucket}", refuses: []routeCall{{"/v1/storage/new-files", `{"app":"theirs"}`}}},
	{pattern: "DELETE /v1/storage/{bucket}", refuses: []routeCall{{"/v1/storage/their-files", ""}}},
	{pattern: "GET /v1/data", leavesApp: reads},
	{pattern: "GET /v1/data/attachments", leavesApp: reads},
	{pattern: "GET /v1/services", leavesApp: reads},
	{pattern: "GET /v1/services/{service}", leavesApp: reads},
	{pattern: "GET /v1/services/{service}/{dataset}", leavesApp: reads},
	{pattern: "POST /v1/services/{service}/attach", refuses: []routeCall{{"/v1/services/data-api/attach", `{"app":"theirs","dataset":"users"}`}}},
	{pattern: "POST /v1/services/{service}/detach", refuses: []routeCall{{"/v1/services/data-api/detach", `{"app":"theirs","dataset":"users"}`}}},
	{pattern: "/v1/proxy/{service}/{app}/{path...}", refuses: []routeCall{{"/v1/proxy/data-api/theirs/users", "{}"}}},
	{pattern: "GET /v1/data/{dataset}", leavesApp: reads},
	{pattern: "POST /v1/data/{dataset}/attach", refuses: []routeCall{{"/v1/data/users/attach", `{"app":"theirs"}`}}},
	{pattern: "POST /v1/data/{dataset}/detach", refuses: []routeCall{{"/v1/data/users/detach", `{"app":"theirs"}`}}},
	{pattern: "GET /v1/apps/{app}", leavesApp: reads},
	{pattern: "GET /v1/apps/{app}/logs", leavesApp: reads},
	{pattern: "GET /v1/apps/{app}/runs", leavesApp: reads},
	{pattern: "GET /v1/apps/{app}/releases", leavesApp: reads},
	{pattern: "GET /v1/apps/{app}/secrets", leavesApp: reads},
	{pattern: "GET /v1/apps/{app}/secrets-export", leavesApp: reads},
	{pattern: "GET /v1/apps/{app}/secrets-access", leavesApp: reads},
	{pattern: "PUT /v1/apps/{app}/secrets-access", leavesApp: vaultOnly},
	{pattern: "GET /v1/apps/{app}/secrets/{name}", leavesApp: reads},
	{pattern: "PUT /v1/apps/{app}/secrets/{name}", leavesApp: vaultOnly},
	{pattern: "DELETE /v1/apps/{app}/secrets/{name}", leavesApp: vaultOnly},
	{pattern: "POST /v1/apps/{app}/secrets/sync", refuses: []routeCall{{"/v1/apps/theirs/secrets/sync", `{"names":[]}`}}},
	{pattern: "POST /v1/apps/{app}/secrets/deploy", refuses: []routeCall{{"/v1/apps/theirs/secrets/deploy", ""}}},
	{pattern: "GET /v1/secrets", leavesApp: reads},
	{pattern: "GET /v1/secrets-export", leavesApp: reads},
	{pattern: "GET /v1/secrets-access", leavesApp: reads},
	{pattern: "PUT /v1/secrets-access", leavesApp: vaultOnly},
	{pattern: "GET /v1/settings", leavesApp: reads},
	{pattern: "GET /v1/secrets/{name}", leavesApp: reads},
	{pattern: "PUT /v1/secrets/{name}", leavesApp: vaultOnly},
	{pattern: "DELETE /v1/secrets/{name}", leavesApp: vaultOnly},
	{pattern: "POST /v1/secrets/deploy", skips: []routeCall{{"/v1/secrets/deploy", ""}}},
	{pattern: "POST /v1/apps/{app}/deploy", refuses: []routeCall{{"/v1/apps/theirs/deploy", deployBody(strings.Replace(helloTOML, `name = "hello"`, `name = "theirs"`, 1), "v1")}}},
	{pattern: "POST /v1/apps/{app}/canary", refuses: []routeCall{
		{"/v1/apps/theirs/canary", canaryBody(strings.Replace(helloTOML, `name = "hello"`, `name = "theirs"`, 1), "", 10)},
		{"/v1/apps/theirs/canary", canaryBody(strings.Replace(helloTOML, `name = "hello"`, `name = "theirs"`, 1), "theirs--r2", 10)},
	}},
	{pattern: "POST /v1/apps/{app}/rollback", refuses: []routeCall{{"/v1/apps/theirs/rollback", `{"failed":"theirs--r2"}`}}},
	{pattern: "POST /v1/apps/{app}/releases/{version}/rollback", refuses: []routeCall{{"/v1/apps/theirs/releases/1/rollback", "{}"}}},
	{pattern: "POST /v1/apps/{app}/create", refuses: []routeCall{{"/v1/apps/theirs/create", ""}}},
	{pattern: "POST /v1/apps/{app}/images/prune", refuses: []routeCall{{"/v1/apps/theirs/images/prune", `{"keep":1}`}}},
	{pattern: "POST /v1/apps/{app}/proof", refuses: []routeCall{{"/v1/apps/theirs/proof", `{"for":"prod"}`}}},
	{pattern: "GET /v1/requests", leavesApp: reads},
	{pattern: "GET /v1/requests/{request}", leavesApp: reads},
	{pattern: "GET /v1/proof-key", leavesApp: reads},
	{pattern: "POST /v1/proof-key/replace", leavesApp: vaultOnly},
	{pattern: "POST /v1/registry/token", leavesApp: "makes a registry token, no app"},
	{pattern: "POST /v1/apps/{app}/tokens", refuses: []routeCall{{"/v1/apps/theirs/tokens", "{}"}}},
	{pattern: "GET /v1/apps/{app}/tokens", leavesApp: reads},
	{pattern: "DELETE /v1/apps/{app}/tokens/{id}", leavesApp: vaultOnly},
	{pattern: "POST /v1/apps/{app}/scale", refuses: []routeCall{{"/v1/apps/theirs/scale", `{"min":0,"max":1}`}, {"/v1/apps/theirs/scale", `{"min":1,"max":2}`}}},
	{pattern: "POST /v1/apps/{app}/restart", refuses: []routeCall{{"/v1/apps/theirs/restart", ""}}},
	{pattern: "POST /v1/apps/{app}/stop", refuses: []routeCall{{"/v1/apps/theirs/stop", ""}}},
	{pattern: "POST /v1/apps/{app}/start", refuses: []routeCall{{"/v1/apps/theirs/start", ""}}},
	{pattern: "DELETE /v1/apps/{app}", refuses: []routeCall{{"/v1/apps/theirs", `{"confirm":"theirs"}`}}},
	{pattern: "GET /v1/apps/{app}/exec", refuses: []routeCall{{"/v1/apps/theirs/exec", ""}}},
	{pattern: "POST /v1/apps/{app}/exec", refuses: []routeCall{{"/v1/apps/theirs/exec", `{"command":["id"]}`}}},
	{pattern: "POST /v1/apps/{app}/redis", refuses: []routeCall{{"/v1/apps/theirs/redis", ""}}},
	{pattern: "DELETE /v1/apps/{app}/redis", refuses: []routeCall{{"/v1/apps/theirs/redis", ""}}},
	{pattern: "GET /v1/apps/{app}/volumes", leavesApp: reads},
	{pattern: "POST /v1/apps/{app}/volumes", refuses: []routeCall{{"/v1/apps/theirs/volumes", `{"name":"data"}`}}},
	{pattern: "DELETE /v1/apps/{app}/volumes/{volume}", refuses: []routeCall{{"/v1/apps/theirs/volumes/data", `{"confirm":"data"}`}}},
	{pattern: "POST /v1/tests/{test}/start", leavesApp: "starts a configured test job, no app"},
	{pattern: "GET /v1/tests/{test}/runs/{execution}", leavesApp: reads},
	{pattern: "POST /v1/release", leavesApp: "changes only the server's own app, by design"},
	{pattern: "POST /v1/apps/{app}/certs/{domain}", refuses: []routeCall{{"/v1/apps/theirs/certs/www.example.net", ""}}},
	{pattern: "DELETE /v1/apps/{app}/certs/{domain}", refuses: []routeCall{{"/v1/apps/theirs/certs/www.example.net", ""}}},
	{pattern: "POST /v1/domains/sync", skips: []routeCall{{"/v1/domains/sync", ""}}},
	{pattern: "POST /v1/checks/login", leavesApp: "checks the sign-in, no app"},
	{pattern: "GET /download/{$}", leavesApp: reads},
	{pattern: "GET /download/{file}", leavesApp: reads},
	{pattern: "GET /download/{version}/{file}", leavesApp: reads},
	{pattern: "GET /{$}", leavesApp: reads},
	{pattern: "GET /install", leavesApp: reads},
	{pattern: "GET /landing", leavesApp: reads},
	{pattern: "GET /data-sources", leavesApp: reads},
	{pattern: "GET /login", leavesApp: reads},
	{pattern: "POST /logout", leavesApp: "ends a session, no app"},
	{pattern: "GET /signed-out", leavesApp: reads},
	{pattern: "GET /events", leavesApp: reads},
	{pattern: "POST /refresh", leavesApp: "reads the apps again"},
	{pattern: "GET /apps/{app}", leavesApp: reads},
	{pattern: "GET /apps/{app}/logs", leavesApp: reads},
	{pattern: "GET /apps/{app}/load", leavesApp: reads},
	{pattern: "POST /apps/{app}/secrets-access", leavesApp: vaultOnly},
	{pattern: "POST /apps/{app}/{action}", refuses: []routeCall{
		{"/apps/theirs/scale", "min=0&max=1"},
		{"/apps/theirs/scale", "min=1&max=2"},
		{"/apps/theirs/restart", "confirm=theirs"},
		{"/apps/theirs/stop", "confirm=theirs"},
		{"/apps/theirs/start", ""},
		{"/apps/theirs/destroy", "confirm=theirs"},
	}},
	{pattern: "GET /settings", leavesApp: reads},
	{pattern: "POST /settings/user", leavesApp: settingOnly},
	{pattern: "POST /settings/company", leavesApp: settingOnly},
	{pattern: "POST /settings/global-access", leavesApp: vaultOnly},
	{pattern: "GET /static/{file}", leavesApp: reads},
	{pattern: `"GET /" + icon`, leavesApp: reads},
}

func registeredRoutes(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, dir := range []string{".", "../front"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) != 2 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc" {
					return true
				}
				pattern := types.ExprString(call.Args[0])
				if lit, ok := call.Args[0].(*ast.BasicLit); ok {
					if pattern, err = strconv.Unquote(lit.Value); err != nil {
						t.Fatal(err)
					}
				}
				out = append(out, pattern)
				return true
			})
		}
	}
	return out
}

func TestEveryRouteIsInTheProtectionTable(t *testing.T) {
	t.Parallel()
	registered := registeredRoutes(t)
	var listed []string
	for _, r := range routeRules {
		listed = append(listed, r.pattern)
		kinds := 0
		for _, set := range []bool{len(r.refuses) > 0, len(r.skips) > 0, r.leavesApp != ""} {
			if set {
				kinds++
			}
		}
		if kinds != 1 {
			t.Errorf("%s must either refuse, skip or say why it changes no app", r.pattern)
		}
		if r.leavesApp == reads && !strings.Contains(r.pattern, "GET /") {
			t.Errorf("%s is not a GET, so it does not only read", r.pattern)
		}
		if !slices.Contains(registered, r.pattern) {
			t.Errorf("%s is in the table but no route", r.pattern)
		}
	}
	for _, p := range registered {
		if !slices.Contains(listed, p) {
			t.Errorf("route %s is missing from routeRules: say there whether it changes an app", p)
		}
	}
}

func (r routeRule) method() string {
	if m, _, ok := strings.Cut(r.pattern, " "); ok {
		return m
	}
	return http.MethodPost
}

func (r routeRule) checkPath(t *testing.T, path string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(r.pattern, func(http.ResponseWriter, *http.Request) {})
	if _, got := mux.Handler(httptest.NewRequest(r.method(), path, nil)); got != r.pattern {
		t.Errorf("%s does not reach %s", path, r.pattern)
	}
}

func TestEveryRouteLeavesAnAppShipelleDidNotMake(t *testing.T) {
	t.Parallel()
	for name, tags := range map[string]string{
		"untagged":  `{}`,
		"protected": `{"Protected":"true"}`,
	} {
		t.Run(name, func(t *testing.T) {
			theirs := `{"name":"theirs","tags":` + tags + `,"identity":{"type":"SystemAssigned","principalId":"` + helloOID + `"},"properties":{"provisioningState":"Failed","environmentId":"` + envID + `","configuration":{"ingress":{"external":true}},"template":{"containers":[{"name":"theirs","image":"x"}],"scale":{"minReplicas":1,"maxReplicas":2}}}}`
			e, az, db := newDBAPI(t, withStorage, withDomains(certID, ""), func(s *Server) {
				s.Registry = Registry{Server: testRegistry}
				s.Data = NewDataService(Config{DataApp: "data-api", ServiceAudiencePrefix: testAudiencePrefix, EntraTenantID: dataTenant, EntraLoginURL: "https://login.example"}, http.DefaultClient)
				s.Data.URL = newFakeDataService(t).srv.URL
				s.ServiceTokens = (&fakeTokens{}).source
			})
			az.ARM[certID] = certJSON
			az.ARM[appsPath+"theirs"] = theirs
			az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + selfJSON + "," + serviceJSON + "," + theirs + `]}`
			az.ARM[accountRel] = `{"name":"` + testAccount + `"}`
			az.ARM[accountRel+"/blobServices/default/containers/their-files"] = `{"name":"their-files","properties":{"metadata":{"app":"theirs","managedby":"shipelle"}}}`
			e.fv.secrets["theirs--bucket-name"] = "their-files"
			db.created["orders"] = true
			db.roles["orders"] = map[string]string{"theirs": "writer"}
			secrets := maps.Clone(e.fv.secrets)
			tok := e.is.sign("k1", claims(nil))

			dash := newDashboard(t)
			dash.az.ARM[appsPath+"theirs"] = theirs
			cookie, csrf := dash.session(t)

			for _, r := range routeRules {
				for _, c := range r.refuses {
					r.checkPath(t, c.path)
					var code int
					var body string
					if strings.HasPrefix(c.path, "/v1/") {
						code, body = e.call(t, r.method(), c.path, tok, c.body)
					} else {
						form, err := url.ParseQuery(c.body)
						if err != nil {
							t.Fatal(err)
						}
						form.Set("csrf", csrf)
						got := dash.do(t, r.method(), c.path, []*http.Cookie{cookie}, form, publicURL)
						code, body = got.code, got.body
					}
					if code != http.StatusConflict || !strings.Contains(body, "refusing to") {
						t.Errorf("%s %s %s: %d %s", r.method(), c.path, c.body, code, body)
					}
				}
				for _, c := range r.skips {
					r.checkPath(t, c.path)
					if code, body := e.call(t, r.method(), c.path, tok, c.body); code != http.StatusOK || strings.Contains(body, `"theirs"`) {
						t.Errorf("%s %s: %d %s", r.method(), c.path, code, body)
					}
				}
				for _, w := range az.Writes() {
					if w.Path != appsPath+"data-api" {
						t.Fatalf("%s wrote to Azure: %s %s", r.pattern, w.Method, w.Path)
					}
				}
				if w := dash.armWrites(); len(w) != 0 {
					t.Fatalf("%s wrote to Azure from the dashboard: %v", r.pattern, w)
				}
				if len(db.calls) != 0 {
					t.Fatalf("%s changed a database: %v", r.pattern, db.calls)
				}
				if !maps.Equal(secrets, e.fv.secrets) {
					t.Fatalf("%s changed the vault", r.pattern)
				}
			}
		})
	}
}

func TestRestartOfTheFailedServerKeepsItsScaleAndTemplate(t *testing.T) {
	t.Parallel()
	for name, tags := range map[string]string{
		"terraform": `{"ManagedBy":"terraform","Protected":"true"}`,
		"shipelle":  `{"ManagedBy":"shipelle"}`,
		"untagged":  `{}`,
	} {
		t.Run(name, func(t *testing.T) {
			e, az := newDeployAPI(t, "shipelle")
			az.ARM[appsPath+"shipelle"] = `{"name":"shipelle","tags":` + tags + `,"properties":{"provisioningState":"Failed","template":{"containers":[{"name":"shipelle","image":"x"}],"scale":{"minReplicas":1,"maxReplicas":1}}}}`
			az.ARM[appsPath+"shipelle/revisions"] = `{"value":[{"name":"shipelle--r1","properties":{"active":true}}]}`
			az.ARM[appsPath+"shipelle/revisions/shipelle--r1/restart"] = "{}"
			if code, body := e.call(t, "POST", "/v1/apps/shipelle/restart", e.is.sign("k1", claims(nil)), ""); code != http.StatusOK {
				t.Fatalf("restart: %d %s", code, body)
			}
			want := azfake.Request{Method: "POST", Path: appsPath + "shipelle/revisions/shipelle--r1/restart"}
			if w := az.Writes(); len(w) != 1 || w[0].Method != want.Method || w[0].Path != want.Path {
				t.Fatalf("writes: %+v", w)
			}
		})
	}
}
