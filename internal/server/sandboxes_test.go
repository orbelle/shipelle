package server

import (
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
	"github.com/orbelle/shipelle/internal/sandboxes"
)

const (
	workersPath = azfake.GroupPath + "/sandboxGroups/workers/sandboxes"
	closedPath  = azfake.GroupPath + "/sandboxGroups/closed/sandboxes"
	uuidBox     = "7d5f2a90-3c1b-4e55-8d7a-0a1b2c3d4e5f"
	wordBox     = "xvqgmplrbnpofnuvvycdnqswa"
	twoBoxes    = `[{"id":"` + uuidBox + `","state":"Running","labels":{"name":"builder"},"resources":{"cpu":"4000m","memory":"8192Mi","disk":"81920Mi"},"createdAt":"2026-12-27T09:22:02.824432+00:00"},{"id":"` + wordBox + `","state":"Hibernating"}]`
)

func withSandboxes(groups string) func(*Server) {
	return func(s *Server) {
		g, err := sandboxes.ParseGroups(groups)
		if err != nil {
			panic(err)
		}
		cfg := Config{Env: "dev", Subscription: s.ARM.Scope.Subscription, ResourceGroup: s.ARM.Scope.ResourceGroup, SandboxGroups: g, SandboxURL: s.ARM.BaseURL}
		s.Sandboxes = NewSandboxes(cfg, staticTokens("sandbox-tok"), s.ARM.HTTP)
	}
}

func sandboxCalls(az *azfake.Server) int {
	n := 0
	for _, r := range az.Requests {
		if strings.Contains(r.Path, "/sandboxGroups/") {
			n++
		}
	}
	return n
}

func TestAppsShowsSandboxesAndNamesTheGroupItCannotRead(t *testing.T) {
	t.Parallel()
	e, az, _ := newDBAPI(t, withSandboxes("westeurope/workers,westeurope/closed"))
	azfake.Dev(az)
	az.ARM[workersPath] = twoBoxes
	az.Fail["GET "+closedPath] = 403
	code, body := e.call(t, "GET", "/v1/apps", reader(e), "")
	if code != 200 {
		t.Fatalf("apps: %d %s", code, body)
	}
	for _, want := range []string{`"name":"web"`, `"id":"` + uuidBox + `","group":"workers","region":"westeurope","labels":{"name":"builder"},"cpu":"4000m","memory":"8192Mi","disk":"81920Mi","state":"Running","created":"2026-12-27T09:22:02`, `"state":"Hibernating"`, `"unreadSandboxGroups":[{"group":"closed","error":"no access to `} {
		if !strings.Contains(body, want) {
			t.Errorf("the list lacks %s:\n%s", want, body)
		}
	}
	for _, r := range az.Requests {
		if strings.Contains(r.Path, "/sandboxGroups/") && (r.Auth != "Bearer sandbox-tok" || r.Method != "GET") {
			t.Errorf("%s %s with %q", r.Method, r.Path, r.Auth)
		}
	}
}

func TestWithoutTheSettingNothingIsAskedOfSandboxes(t *testing.T) {
	t.Parallel()
	vars := map[string]string{
		"SHIPELLE_SERVER_VAULT_URL": "https://kv", "SHIPELLE_SERVER_ENV": "dev", "AZURE_CLIENT_ID": "mi", "SHIPELLE_SERVER_SUBSCRIPTION": "sub", "SHIPELLE_SERVER_RESOURCE_GROUP": "rg",
		"SHIPELLE_SERVER_PUBLIC_URL": "https://shipelle.example.com", "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN": testDomain, "SHIPELLE_SERVER_REGISTRY": testRegistry,
	}
	get := func(k string) string { return vars[k] }
	c, err := ConfigFromEnv(get)
	if err != nil || NewSandboxes(c, staticTokens("x"), nil) != nil {
		t.Fatalf("without the setting: %+v %v", c.SandboxGroups, err)
	}
	vars[sandboxes.Setting] = "westeurope/workers"
	if c, err = ConfigFromEnv(get); err != nil || NewSandboxes(c, staticTokens("x"), nil) == nil {
		t.Fatalf("with the setting: %+v %v", c.SandboxGroups, err)
	}
	vars[sandboxes.Setting] = "workers"
	if _, err = ConfigFromEnv(get); err == nil || !strings.Contains(err.Error(), sandboxes.Setting) {
		t.Fatalf("a malformed setting: %v", err)
	}

	e, az := newReadAPI(t, UI{})
	if code, body := e.call(t, "GET", "/v1/apps", reader(e), ""); code != 200 || strings.Contains(strings.ToLower(body), "sandbox") {
		t.Fatalf("apps: %d %s", code, body)
	}
	d := newDashboard(t)
	cookie, _ := d.session(t)
	if r := d.do(t, "GET", "/?f=", []*http.Cookie{cookie}, nil, ""); r.code != 200 || strings.Contains(strings.ToLower(r.body), "sandbox") {
		t.Fatalf("the Apps page: %d %s", r.code, r.body)
	}
	if n := sandboxCalls(az) + sandboxCalls(d.az); n != 0 {
		t.Fatalf("%d calls for sandboxes", n)
	}
}

func TestDashboardShowsTheSandboxesOfOthersWhateverTheFilter(t *testing.T) {
	t.Parallel()
	e := newDashboard(t, withSandboxes("westeurope/workers,westeurope/closed"))
	e.az.ARM[workersPath] = twoBoxes
	e.az.Fail["GET "+closedPath] = 403
	e.collect(t)
	c, _ := e.session(t)
	for _, path := range []string{"/", "/?f=nothing-matches", "/?part=sandboxes"} {
		r := e.do(t, "GET", path, []*http.Cookie{c}, nil, "")
		for _, want := range []string{"<h2>Sandboxes that shipelle did not deploy</h2>", uuidBox + ` <span class="tag tag-type-sandbox">sandbox</span></td><td>workers</td><td><span class="tag">name:builder</span>`, "cpu 4000m, memory 8192Mi, disk 81920Mi", "<td>Running</td>", "since 2026-12-27 09:22 UTC", wordBox, "<td>Hibernating</td>", "Sandbox group closed could not be read: no access to "} {
			if r.code != 200 || !strings.Contains(r.body, want) {
				t.Errorf("%s: %d lacks %q:\n%s", path, r.code, want, r.body)
			}
		}
		if strings.Contains(r.body, `/apps/`+uuidBox) {
			t.Errorf("%s links a sandbox to an app's page", path)
		}
	}
	if r := e.do(t, "GET", "/", []*http.Cookie{c}, nil, ""); !strings.Contains(r.body, `href="/apps/web"`) {
		t.Errorf("the apps are gone: %s", r.body)
	}
	s := e.openWatched(t, nil, []*http.Cookie{c})
	e.az.ARM[workersPath] = `[]`
	e.collect(t)
	if ev, _ := s.next(t, 5*time.Second); ev.name != "change" {
		t.Errorf("a removed sandbox pushed %+v", ev)
	}
	if r := e.do(t, "GET", "/?part=sandboxes", []*http.Cookie{c}, nil, ""); strings.Contains(r.body, uuidBox) || strings.Contains(r.body, "did not deploy") || !strings.Contains(r.body, "Sandbox group closed could not be read") {
		t.Errorf("a removed sandbox is still shown: %s", r.body)
	}
}

func TestNoAppCommandChangesAnythingOnASandboxsName(t *testing.T) {
	t.Parallel()
	calls := []routeCall{
		{"PUT /v1/apps/theirs/secrets/key", `{"value":"v"}`}, {"DELETE /v1/apps/theirs/secrets/key", ""},
		{"PUT /v1/apps/theirs/secrets-access", `{"default":"operator"}`}, {"DELETE /v1/apps/theirs/tokens/abc", ""},
	}
	for _, r := range routeRules {
		for _, c := range r.refuses {
			if strings.HasPrefix(c.path, "/v1/apps/") {
				calls = append(calls, routeCall{r.method() + " " + c.path, c.body})
			}
		}
	}
	for _, box := range []string{uuidBox, wordBox} {
		e, az, db := newDBAPI(t, withStorage, withSandboxes("westeurope/workers"))
		az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[]}`
		az.ARM[workersPath] = twoBoxes
		tok := e.is.sign("k1", claims(nil))
		secrets := maps.Clone(e.fv.secrets)
		for _, c := range calls {
			method, path, _ := strings.Cut(strings.ReplaceAll(c.path, "theirs", box), " ")
			if code, body := e.call(t, method, path, tok, strings.ReplaceAll(c.body, "theirs", box)); code != http.StatusConflict || !strings.Contains(body, box+" is a sandbox in group workers, not an app") {
				t.Errorf("%s %s: %d %s", method, path, code, body)
			}
		}
		for _, r := range routeRules {
			for _, c := range r.refuses {
				if strings.HasPrefix(c.path, "/v1/") && !strings.HasPrefix(c.path, "/v1/apps/") && strings.Contains(c.path+c.body, "theirs") {
					path, body := strings.ReplaceAll(c.path, "theirs", box), strings.ReplaceAll(c.body, "theirs", box)
					if code, got := e.call(t, r.method(), path, tok, body); code < 400 {
						t.Errorf("%s %s %s: %d %s", r.method(), path, body, code, got)
					}
				}
			}
		}
		if w := az.Writes(); len(w) != 0 || len(db.calls) != 0 || !maps.Equal(secrets, e.fv.secrets) {
			t.Errorf("%s: Azure %v, databases %v, or the vault changed", box, w, db.calls)
		}
		d := newDashboard(t, withSandboxes("westeurope/workers"))
		d.az.ARM[workersPath] = twoBoxes
		cookie, csrf := d.session(t)
		vault := maps.Clone(d.fv.secrets)
		for _, action := range []string{"stop", "start", "restart", "scale", "destroy"} {
			form := url.Values{"csrf": {csrf}, "confirm": {box}, "min": {"0"}, "max": {"1"}}
			if r := d.do(t, "POST", "/apps/"+box+"/"+action, []*http.Cookie{cookie}, form, publicURL); r.code < 400 {
				t.Errorf("dashboard %s of %s: %d %s", action, box, r.code, r.body)
			}
		}
		for _, form := range []url.Values{{"default": {"operator"}}, {"name": {"db-password"}, "mark": {"operator"}}} {
			form.Set("csrf", csrf)
			if r := d.do(t, "POST", "/apps/"+box+"/secrets-access", []*http.Cookie{cookie}, form, publicURL); r.code < 400 {
				t.Errorf("dashboard secrets-access of %s: %d %s", box, r.code, r.body)
			}
		}
		if w := d.armWrites(); len(w) != 0 || !maps.Equal(vault, d.fv.secrets) {
			t.Errorf("the dashboard changed %v, or the vault", w)
		}
	}
}

func TestTheSandboxesAreReadAgainBeforeAnAppIsChanged(t *testing.T) {
	t.Parallel()
	e, az, _ := newDBAPI(t, withSandboxes("westeurope/workers,westeurope/closed"))
	azfake.Dev(az)
	az.ARM[workersPath] = `[]`
	az.Fail["GET "+closedPath] = 403
	tok := e.is.sign("k1", claims(nil))
	set := func(app string, want int) {
		t.Helper()
		if code, body := e.call(t, "PUT", "/v1/apps/"+app+"/secrets/key", tok, `{"value":"v"}`); code != want {
			t.Errorf("a secret of %s: %d %s, want %d", app, code, body, want)
		}
	}
	if code, body := e.call(t, "GET", "/v1/apps", tok, ""); code != 200 {
		t.Fatalf("apps: %d %s", code, body)
	}
	az.ARM[workersPath] = twoBoxes
	set(wordBox, http.StatusConflict)
	set("web", http.StatusNoContent)
	az.Fail["GET "+workersPath] = 503
	set(wordBox, http.StatusConflict)
	set("web", http.StatusNoContent)
	delete(az.Fail, "GET "+workersPath)
	az.ARM[workersPath] = `[]`
	set(wordBox, http.StatusNoContent)
}
