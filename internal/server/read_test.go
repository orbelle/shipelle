package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/azfake"
	"github.com/orbelle/shipelle/internal/loganalytics"
)

func newReadAPI(t *testing.T, ui UI) (*apiEnv, *azfake.Server) {
	return newReadAPIWith(t, func(s *Server) { s.UI = ui })
}

func newReadAPIWith(t *testing.T, mod func(*Server)) (*apiEnv, *azfake.Server) {
	is := newIssuer(t)
	az := azfake.New(t)
	azfake.Dev(az)
	fv := newFakeVault(t)
	logs := &bytes.Buffer{}
	cfg := is.config()
	cfg.Subscription, cfg.ResourceGroup = "11111111-2222-3333-4444-555555555555", "dev-rg"
	s := &Server{
		Env:      "dev",
		Auth:     NewAuthenticator(cfg, is.srv.Client()),
		Vault:    Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client()},
		ARM:      arm.Client{BaseURL: az.URL, Scope: Scope(cfg), Tokens: staticTokens("arm-tok"), HTTP: az.Client()},
		Logs:     loganalytics.Client{BaseURL: az.URL, Tokens: staticTokens("logs-tok"), HTTP: az.Client()},
		Log:      slog.New(slog.NewJSONHandler(logs, nil)),
		Registry: Registry{Server: testRegistry},
	}
	mod(s)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &apiEnv{is: is, fv: fv, srv: srv, logs: logs}, az
}

func reader(e *apiEnv) string {
	return e.is.sign("k1", claims(func(c jwt.MapClaims) {
		c["email"] = "viewer@example.com"
		c["sub"] = "oid-viewer"
	}))
}

func TestMe(t *testing.T) {
	t.Parallel()
	e, _ := newReadAPI(t, UI{})
	code, body := e.call(t, "GET", "/v1/me", e.is.sign("k1", claims(nil)), "")
	if code != 200 || !strings.Contains(body, `"developer":true`) || !strings.Contains(body, `"name":"dev@example.com"`) {
		t.Fatalf("developer me: %d %s", code, body)
	}
	code, body = e.call(t, "GET", "/v1/me", reader(e), "")
	if code != 200 || !strings.Contains(body, `"developer":true`) || !strings.Contains(body, `"name":"viewer@example.com"`) {
		t.Fatalf("second developer me: %d %s", code, body)
	}
	if code, _ := e.call(t, "GET", "/v1/me", "", ""); code != 401 {
		t.Fatalf("anonymous me: %d", code)
	}
	out := e.is.sign("k1", claims(outsider))
	for _, p := range []string{"/v1/me", "/v1/apps", "/v1/apps/web", "/v1/apps/web/logs", "/v1/apps/web/secrets", "/v1/databases", "/v1/env"} {
		if code, body := e.call(t, "GET", p, out, ""); code != 403 || !strings.Contains(body, "shipelle is only for @example.com") {
			t.Errorf("outsider %s: %d %s", p, code, body)
		}
	}
}

func TestReaderRoutes(t *testing.T) {
	t.Parallel()
	e, az := newReadAPI(t, UI{})
	az.Logs = func(q string) (int, string) {
		if !strings.Contains(q, "ContainerAppName_s == 'web'") {
			return 400, `{"error":"unexpected query"}`
		}
		return 200, azfake.Rows(
			[]any{"2026-11-22T06:00:02Z", "web--r2", "stdout", "second\n"},
			[]any{"2026-11-22T06:00:01Z", "web--r2", "stderr", "first"},
		)
	}
	for _, tok := range []string{e.is.sign("k1", claims(nil)), reader(e)} {
		code, body := e.call(t, "GET", "/v1/apps", tok, "")
		if code != 200 || !strings.Contains(body, `"name":"api"`) || !strings.Contains(body, `"url":"https://web.dev.example.com"`) || !strings.Contains(body, `"health":"Healthy"`) {
			t.Fatalf("apps: %d %s", code, body)
		}
		code, body = e.call(t, "GET", "/v1/apps/web", tok, "")
		var st struct {
			App struct {
				Revisions []struct {
					Name    string `json:"name"`
					Traffic int    `json:"traffic"`
				} `json:"revisions"`
			} `json:"app"`
		}
		_ = json.Unmarshal([]byte(body), &st)
		if code != 200 || len(st.App.Revisions) != 2 || st.App.Revisions[0].Name != "web--r2" || st.App.Revisions[0].Traffic != 90 || st.App.Revisions[1].Traffic != 10 {
			t.Fatalf("status: %d %s", code, body)
		}
		code, body = e.call(t, "GET", "/v1/apps/web/logs?since=15m&limit=10", tok, "")
		if code != 200 || !strings.Contains(body, `"line":"first"`) || strings.Index(body, "first") > strings.Index(body, "second") {
			t.Fatalf("logs: %d %s", code, body)
		}
		if code, _ := e.call(t, "GET", "/v1/apps/web/secrets", tok, ""); code != 200 {
			t.Fatalf("secret names: %d", code)
		}
	}
	az.CheckReadOnlyInScope(t)
	if code, body := e.call(t, "GET", "/v1/apps/nope", reader(e), ""); code != 404 || !strings.Contains(body, "not found in env dev") {
		t.Fatalf("missing app: %d %s", code, body)
	}
	for _, q := range []string{"since=0s", "since=25h", "since=x", "limit=0", "limit=1001", "limit=x"} {
		if code, _ := e.call(t, "GET", "/v1/apps/web/logs?"+q, reader(e), ""); code != 400 {
			t.Errorf("logs %s: %d", q, code)
		}
	}
	if code, _ := e.call(t, "GET", "/v1/apps/web/logs?after=yesterday", reader(e), ""); code != 400 {
		t.Error("bad after accepted")
	}
	if code, _ := e.call(t, "GET", "/v1/apps/Bad", reader(e), ""); code != 400 {
		t.Fatal("bad app name")
	}
	az.Logs = func(string) (int, string) { return 400, `{"error":{"message":"Failed to resolve table"}}` }
	if code, body := e.call(t, "GET", "/v1/apps/web/logs", reader(e), ""); code != 200 || !strings.Contains(body, `"lines":[]`) {
		t.Fatalf("no logs table: %d %s", code, body)
	}
	az.Logs = func(string) (int, string) { return 403, `{}` }
	if code, body := e.call(t, "GET", "/v1/apps/web/logs", reader(e), ""); code != 502 || !strings.Contains(body, "Log Analytics Reader") {
		t.Fatalf("logs forbidden: %d %s", code, body)
	}
	logs := e.logs.String()
	for _, want := range []string{`"msg":"apps.list","caller":"viewer@example.com"`, `"msg":"app.status","caller":"viewer@example.com"`, `"msg":"app.logs","caller":"viewer@example.com"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("audit missing %s", want)
		}
	}
}

func TestOutsiderCannotAct(t *testing.T) {
	t.Parallel()
	e, az := newReadAPI(t, UI{})
	tok := e.is.sign("k1", claims(outsider))
	n := len(az.Requests)
	for _, p := range [][3]string{
		{"POST", "/v1/apps/web/scale", `{"min":0,"max":1}`},
		{"POST", "/v1/apps/web/restart", ""},
		{"POST", "/v1/apps/web/stop", ""},
		{"POST", "/v1/apps/web/start", ""},
		{"DELETE", "/v1/apps/web", `{"confirm":"web"}`},
		{"GET", "/v1/apps/web/exec", ""},
		{"GET", "/v1/apps/web/secrets/db-password", ""},
		{"PUT", "/v1/apps/web/secrets/db-password", `{"value":"v"}`},
		{"DELETE", "/v1/apps/web/secrets/db-password", ""},
	} {
		if code, body := e.call(t, p[0], p[1], tok, p[2]); code != 403 || !strings.Contains(body, "shipelle is only for @example.com") {
			t.Errorf("outsider %s %s: %d %s", p[0], p[1], code, body)
		}
	}
	if len(az.Requests) != n {
		t.Fatalf("a refused action reached Azure: %v", az.Requests[n:])
	}
}

func TestLogsAfter(t *testing.T) {
	t.Parallel()
	e, az := newReadAPI(t, UI{})
	var queries []string
	az.Logs = func(q string) (int, string) {
		queries = append(queries, q)
		return 200, azfake.Rows([]any{"2099-01-01T00:00:02Z", "web--r2", "stdout", "later"})
	}
	recent := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	code, body := e.call(t, "GET", "/v1/apps/web/logs?limit=5&after="+recent.Format(time.RFC3339), reader(e), "")
	if code != 200 || !strings.Contains(body, `"line":"later"`) {
		t.Fatalf("after: %d %s", code, body)
	}
	if len(queries) != 1 || !strings.Contains(queries[0], "datetime("+recent.Format(time.RFC3339Nano)+")") || !strings.Contains(queries[0], "top 5 by") {
		t.Fatalf("query %q", queries)
	}
	old := time.Now().Add(-72 * time.Hour).UTC().Format(time.RFC3339)
	if code, _ := e.call(t, "GET", "/v1/apps/web/logs?after="+old, reader(e), ""); code != 200 {
		t.Fatalf("old after: %d", code)
	}
	if strings.Contains(queries[1], "datetime("+old+")") {
		t.Fatalf("after older than 24h not clamped: %q", queries[1])
	}
	az.CheckReadOnlyInScope(t)
}

func TestDatabasesRoute(t *testing.T) {
	t.Parallel()
	e, az := newReadAPI(t, UI{})
	for _, tok := range []string{e.is.sign("k1", claims(nil)), reader(e)} {
		code, body := e.call(t, "GET", "/v1/databases", tok, "")
		var out struct {
			Env       string `json:"env"`
			Servers   int    `json:"servers"`
			Databases []struct {
				Server, Name, Charset, Collation string
			} `json:"databases"`
		}
		if code != 200 || json.Unmarshal([]byte(body), &out) != nil || out.Env != "dev" || out.Servers != 1 || len(out.Databases) != 2 {
			t.Fatalf("databases: %d %s", code, body)
		}
		if out.Databases[0].Name != "orders" || out.Databases[1].Name != "web" || out.Databases[0].Server != "dev-psql" || out.Databases[0].Collation != "en_US.utf8" {
			t.Fatalf("databases order or fields: %s", body)
		}
		if strings.Contains(body, "azure_sys") || strings.Contains(body, `"name":"postgres"`) {
			t.Fatalf("platform databases served: %s", body)
		}
	}
	az.CheckReadOnlyInScope(t)
	for _, r := range az.Requests {
		if r.Auth != "Bearer arm-tok" {
			t.Fatalf("ARM called without the server's identity: %+v", r)
		}
	}
	if !strings.Contains(e.logs.String(), `"msg":"databases.list","caller":"viewer@example.com"`) {
		t.Errorf("audit missing databases.list: %s", e.logs.String())
	}
	if code, _ := e.call(t, "GET", "/v1/databases", "", ""); code != 401 {
		t.Fatalf("anonymous: %d", code)
	}
	az.ARM[azfake.GroupPath+"/providers/Microsoft.DBforPostgreSQL/flexibleServers"] = `{"value":[]}`
	if code, body := e.call(t, "GET", "/v1/databases", reader(e), ""); code != 200 || !strings.Contains(body, `"servers":0`) || !strings.Contains(body, `"databases":[]`) {
		t.Fatalf("no server: %d %s", code, body)
	}
	delete(az.ARM, azfake.GroupPath+"/providers/Microsoft.DBforPostgreSQL/flexibleServers")
	if code, _ := e.call(t, "GET", "/v1/databases", reader(e), ""); code != 502 {
		t.Fatalf("ARM failure: %d", code)
	}
}

func TestEnvRoute(t *testing.T) {
	t.Parallel()
	e, az := newReadAPI(t, UI{})
	az.ARM[azfake.GroupPath] = `{"name":"dev-rg","location":"westeurope","tags":{"Environment":"dev"}}`
	code, body := e.call(t, "GET", "/v1/env", reader(e), "")
	want := `{"account":"viewer@example.com","env":"dev","location":"westeurope","registry":"exampleregistry.azurecr.io","resourceGroup":"dev-rg","subscription":"11111111-2222-3333-4444-555555555555"}`
	if code != 200 || strings.TrimSpace(body) != want {
		t.Fatalf("env: %d %s", code, body)
	}
	az.CheckReadOnlyInScope(t)
	if !strings.Contains(e.logs.String(), `"msg":"env.show","caller":"viewer@example.com"`) {
		t.Errorf("audit missing env.show")
	}
	az.ARM[azfake.GroupPath] = `{"location":"westeurope","tags":{"Environment":"other"}}`
	if code, body := e.call(t, "GET", "/v1/env", reader(e), ""); code != 502 || !strings.Contains(body, "is not tagged Environment=dev") {
		t.Fatalf("wrong tag: %d %s", code, body)
	}
}
