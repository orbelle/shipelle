package server

import (
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/dashpb"
)

const redisAppPassword = "app-password-never-shown"

type sourcesEnv struct {
	*dashEnv
	db    *fakeDB
	redis *fakeRedis
	data  *fakeDataService
	blob  *fakeBlob
	do    func(method, path, form string) reply
}

func sourceApp(name, tags string) string {
	return `{"name":"` + name + `","tags":{"ManagedBy":"shipelle"` + tags + `},"properties":{"template":{"containers":[{"name":"` + name + `","image":"reg/x:1"}]}}}`
}

func newSourcesDashboard(t *testing.T, list string) *sourcesEnv {
	t.Helper()
	out := &sourcesEnv{db: &fakeDB{created: map[string]bool{}}, redis: &fakeRedis{users: map[string]string{}}, data: newFakeDataService(t), blob: newFakeBlob(t, nil)}
	out.dashEnv, out.do = limitedDashboard(t, list, func(s *Server) {
		s.Self = "shipelle"
		s.Postgres = Postgres{Admin: "shipelle-mi", Tokens: staticTokens("pg-tok"), Open: func(string, string, auth.TokenSource) DBAdmin { return out.db }}
		withRedis(out.redis)(s)
		s.Storage = Storage{Account: testAccount, HTTP: out.blob.srv.Client()}
		s.Data = NewDataService(Config{DataApp: "data-api", DataURL: out.data.srv.URL}, http.DefaultClient)
	})
	out.az.ARM[pgServersPath] = `{"value":[{"name":"dev-psql","properties":{"fullyQualifiedDomainName":"` + pgHost + `"}}]}`
	db := func(name string) string { return `,"Database":"` + name + `","DatabaseHost":"` + pgHost + `"` }
	out.az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + sourceApp("web", db("web")+`,"DataSets":"users:reader"`) + "," + sourceApp("api", db("orders")+`,"DataSets":"users:reader,retired:reader"`) + `]}`
	out.az.ARM[accountRel] = `{"name":"` + testAccount + `","properties":{"primaryEndpoints":{"blob":"` + out.blob.srv.URL + `/"}}}`
	containers := accountRel + "/blobServices/default/containers"
	out.az.ARM[containers] = `{"value":[{"name":"web-files"},{"name":"api-files"},{"name":"platform"}]}`
	for _, app := range []string{"web", "api"} {
		out.az.ARM[containers+"/"+app+"-files"] = `{"name":"` + app + `-files","properties":{"metadata":{"app":"` + app + `","managedby":"shipelle"}}}`
	}
	out.az.ARM[containers+"/platform"] = `{"name":"platform","properties":{"metadata":{}}}`
	out.fv.mu.Lock()
	out.fv.secrets["shipelle--redis-password"] = testRedisPassword
	for _, app := range []string{"web", "api"} {
		out.fv.secrets[app+"--redis-url"] = "rediss://shipelle-app-" + app + ":" + redisAppPassword + "@redis.example.com:6380"
		out.fv.secrets[app+"--redis-key-prefix"] = app + ":"
	}
	out.fv.mu.Unlock()
	out.collect(t)
	return out
}

func sourceRow(body, name string) string {
	_, rest, found := strings.Cut(body, ` data-name="`+name+`">`)
	if !found {
		return ""
	}
	row, _, _ := strings.Cut(rest, "</tr>")
	return row
}

func (e *sourcesEnv) wantRow(t *testing.T, body, name, kind, answer string, apps ...string) {
	t.Helper()
	row := sourceRow(body, name)
	if !strings.Contains(row, "<td>"+kind+"</td>") || !strings.Contains(row, `data-testid="answers">`+answer+"<") || strings.Count(row, `href="/apps/`) != len(apps) {
		t.Errorf("%s is not a %s that answers %s, with the apps %v: %s", name, kind, answer, apps, row)
	}
	for _, app := range apps {
		if !strings.Contains(row, `href="/apps/`+app+`"`) {
			t.Errorf("%s lacks the app %s: %s", name, app, row)
		}
	}
}

func TestTheDashboardListsTheDataSourcesWithTheirApps(t *testing.T) {
	t.Parallel()
	e := newSourcesDashboard(t, "dev@example.com=reader")
	if menu, _, _ := strings.Cut(e.do("GET", "/", "").body, "</header>"); !strings.Contains(menu, `<a href="/" data-testid="apps-menu">Apps</a>`) || !strings.Contains(menu, `<a href="/data-sources" data-testid="data-sources-link">Data sources</a>`) {
		t.Errorf("the menu: %s", menu)
	}
	for _, path := range []string{"/data-sources", "/data-sources?part=sources"} {
		r := e.do("GET", path, "")
		if r.code != 200 || strings.Count(r.body, `data-testid="data-source"`) != 8 || strings.Contains(r.body, "could not be read") || strings.Contains(r.body, "platform") {
			t.Fatalf("%s: %d %s", path, r.code, r.body)
		}
		e.wantRow(t, r.body, "web", "Postgres database", "yes", "web")
		e.wantRow(t, r.body, "orders", "Postgres database", "yes", "api")
		e.wantRow(t, r.body, "redis", "Redis", "yes", "api", "web")
		e.wantRow(t, r.body, "web-files", "bucket", "yes", "web")
		e.wantRow(t, r.body, "api-files", "bucket", "yes", "api")
		e.wantRow(t, r.body, "users", "data set", "yes", "api", "web")
		e.wantRow(t, r.body, "search", "data set", "yes")
		e.wantRow(t, r.body, "retired", "data set", "no", "api")
	}
	if len(e.az.Writes()) != 0 || len(e.db.calls) != 0 || len(e.redis.users) != 0 {
		t.Errorf("the page changed something: %v %v %v", e.az.Writes(), e.db.calls, e.redis.users)
	}
}

func TestTheDataSourcesPageSaysWhatDoesNotAnswer(t *testing.T) {
	t.Parallel()
	e := newSourcesDashboard(t, "dev@example.com=reader")
	down := errors.New("dial " + testRedisURL + ": refused")
	e.db.down, e.redis.fail = down, down
	e.data.mu.Lock()
	e.data.fail = 503
	e.data.mu.Unlock()
	e.server.Storage.HTTP = outage()
	e.collect(t)
	r := e.do("GET", "/data-sources", "")
	e.wantRow(t, r.body, "web", "Postgres database", "no", "web")
	e.wantRow(t, r.body, "redis", "Redis", "no", "api", "web")
	e.wantRow(t, r.body, "web-files", "bucket", "no", "web")
	e.wantRow(t, r.body, "users", "data set", "no", "api", "web")
	if !strings.Contains(r.body, "The data sets could not be read.") || strings.Contains(r.body, "refused") {
		t.Errorf("the notes: %s", r.body)
	}
	if app := e.do("GET", "/apps/web", "").body; strings.Count(app, `<a href="/data-sources">`) != 4 {
		t.Errorf("the page of the app loses what does not answer: %s", app)
	}
	e.fv.mu.Lock()
	delete(e.fv.secrets, "shipelle--redis-password")
	e.fv.mu.Unlock()
	e.collect(t)
	e.wantRow(t, e.do("GET", "/data-sources", "").body, "redis", "Redis", "not checked", "api", "web")
}

func TestTheDataSourcesPageSaysWhatCannotBeRead(t *testing.T) {
	t.Parallel()
	e := newSourcesDashboard(t, "dev@example.com=reader")
	e.az.Fail["GET "+pgServersPath] = 500
	e.az.Fail["GET "+accountRel] = 500
	e.collect(t)
	r := e.do("GET", "/data-sources", "")
	for _, many := range []string{"Postgres databases", "buckets"} {
		if !strings.Contains(r.body, "The "+many+" could not be read.") || strings.Contains(r.body, "No "+many) {
			t.Errorf("%s: %s", many, r.body)
		}
	}
	e.wantRow(t, r.body, "redis", "Redis", "yes", "api", "web")
	if app := e.do("GET", "/apps/web", "").body; !strings.Contains(app, "The buckets could not be read.") {
		t.Errorf("the page of the app: %s", app)
	}
}

func TestTheAppPageNamesItsDataSources(t *testing.T) {
	t.Parallel()
	e := newSourcesDashboard(t, "dev@example.com=reader")
	for _, path := range []string{"/apps/web", "/apps/web?part=state"} {
		r := e.do("GET", path, "")
		_, facts, _ := strings.Cut(r.body, `data-testid="app-data-sources">`)
		facts, _, _ = strings.Cut(facts, "</dd>")
		for _, name := range []string{"web", "redis", "web-files", "users"} {
			if !strings.Contains(facts, `<a href="/data-sources">`+name+`</a>`) {
				t.Errorf("%s does not link %s: %s", path, name, facts)
			}
		}
		if strings.Count(facts, "<a ") != 4 || strings.Contains(facts, "error") {
			t.Errorf("%s: %s", path, facts)
		}
	}
}

func TestAnEnvironmentWithoutDataSourcesSaysSo(t *testing.T) {
	t.Parallel()
	e, do := limitedDashboard(t, "dev@example.com=reader")
	e.az.ARM[pgServersPath] = `{"value":[]}`
	e.collect(t)
	r := do("GET", "/data-sources", "")
	for _, many := range []string{"Postgres databases", "Redis", "buckets", "data sets"} {
		if !strings.Contains(r.body, "No "+many+" in this environment.") {
			t.Errorf("%s: %s", many, r.body)
		}
	}
	if r.code != 200 || strings.Contains(r.body, `class="error"`) {
		t.Errorf("an error is shown: %d %s", r.code, r.body)
	}
	if app := do("GET", "/apps/web", "").body; !strings.Contains(app, `data-testid="app-data-sources"><span class="muted">none</span>`) {
		t.Errorf("the page of an app without data sources: %s", app)
	}
}

func TestTheDataSourcesAreReadOnly(t *testing.T) {
	t.Parallel()
	e := newSourcesDashboard(t, "dev@example.com=admin")
	_, main, _ := strings.Cut(e.do("GET", "/data-sources", "").body, "<main>")
	if strings.Count(main, "<form") != 1 || !strings.Contains(main, `action="/refresh"`) {
		t.Errorf("the page has a control beside Refresh: %s", main)
	}
	_, app, _ := strings.Cut(e.do("GET", "/apps/web", "").body, `data-testid="app-data-sources">`)
	app, _, _ = strings.Cut(app, "</dd>")
	if app == "" || strings.Contains(app, "<form") || strings.Contains(app, "<button") || strings.Contains(app, "<input") {
		t.Errorf("the data sources of an app have a control: %s", app)
	}
	if r := e.do("POST", "/data-sources", ""); r.code != http.StatusMethodNotAllowed {
		t.Errorf("a post: %d", r.code)
	}
}

func TestTheDataSourcesShowNoSecretAndNoAddress(t *testing.T) {
	t.Parallel()
	e := newSourcesDashboard(t, "dev@example.com=reader")
	check := func() {
		t.Helper()
		got, err := e.backend.Client.ListDataSources(t.Context(), &dashpb.ListDataSourcesRequest{Caller: &dashpb.Caller{Name: "dev@example.com"}})
		if err != nil || len(got.GetList()) == 0 {
			t.Fatalf("%v %v", err, got)
		}
		shown := got.String() + e.do("GET", "/data-sources", "").body + e.do("GET", "/apps/web?part=state", "").body
		for _, secret := range []string{redisAppPassword, testRedisPassword, "pg-tok", "redis.example.com", pgHost, e.data.srv.URL, e.blob.srv.URL} {
			if strings.Contains(shown, secret) {
				t.Errorf("%s is shown: %s", secret, shown)
			}
		}
		for _, secret := range []string{redisAppPassword, testRedisPassword, "pg-tok"} {
			if strings.Contains(e.logs.String(), secret) {
				t.Errorf("%s is logged", secret)
			}
		}
	}
	check()
	e.redis.fail = errors.New("dial rediss://x:" + "wrong" + "@redis.example.com:6380")
	e.db.down = errors.New("dial " + pgHost)
	e.server.Storage.HTTP = outage()
	e.server.Data.HTTP = outage()
	e.collect(t)
	check()
}

func TestALimitedPersonSeesTheDataSourcesByTheRulesOfTheRoutes(t *testing.T) {
	t.Parallel()
	e := newSourcesDashboard(t, "dev@example.com=reader:web")
	for _, list := range []string{"dev@example.com=reader:web", "dev@example.com=deployer:web"} {
		e.server.People = people(t, list)
		r := e.do("GET", "/data-sources", "")
		if r.code != 200 || strings.Count(r.body, `data-testid="data-source"`) != 5 {
			t.Errorf("%s: %d %s", list, r.code, r.body)
		}
		e.wantRow(t, r.body, "web", "Postgres database", "yes", "web")
		e.wantRow(t, r.body, "redis", "Redis", "yes", "web")
		e.wantRow(t, r.body, "web-files", "bucket", "yes", "web")
		e.wantRow(t, r.body, "users", "data set", "yes", "web")
		e.wantRow(t, r.body, "search", "data set", "yes")
		for _, outside := range []string{"orders", "api-files", "retired", `/apps/api"`} {
			if strings.Contains(r.body, outside) {
				t.Errorf("%s sees %s: %s", list, outside, r.body)
			}
		}
	}
	e.server.People = people(t, "dev@example.com=reader:ghost")
	if r := e.do("GET", "/data-sources", ""); !strings.Contains(r.body, "No Postgres databases that your apps are attached to in this environment.") || !strings.Contains(r.body, "No buckets of your apps in this environment.") {
		t.Errorf("without one of their own: %s", r.body)
	}
	e.server.People = people(t, "ann@example.com=reader")
	if r := e.do("GET", "/data-sources", ""); r.code != 403 || strings.Contains(r.body, "web-files") {
		t.Errorf("someone who is not on the list: %d %s", r.code, r.body)
	}
	if _, err := e.backend.Client.ListDataSources(t.Context(), &dashpb.ListDataSourcesRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Errorf("a call that does not say who asks: %v", err)
	}
}

func TestTheAgentKeyReadsAllDataSources(t *testing.T) {
	t.Parallel()
	e := newSourcesDashboard(t, "dev@example.com=reader:web")
	e.fv.mu.Lock()
	e.fv.secrets["shipelle--agent-key"] = testAgentKey
	e.fv.mu.Unlock()
	e.restart(t)
	r := e.doHeaders(t, "GET", "/data-sources", nil, nil, bearer(testAgentKey))
	if r.code != 200 || strings.Count(r.body, `data-testid="data-source"`) != 8 {
		t.Errorf("the agent key: %d %s", r.code, r.body)
	}
	if r := e.doHeaders(t, "GET", "/data-sources", nil, nil, bearer(strings.Repeat("x", 64))); r.code != 401 || strings.Contains(r.body, "web-files") {
		t.Errorf("another key: %d %s", r.code, r.body)
	}
}

func TestAnAppAttachedToTheWholeDataServiceHasEveryDataSet(t *testing.T) {
	t.Parallel()
	e := newSourcesDashboard(t, "dev@example.com=reader")
	e.az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + sourceApp("web", `,"DataSets":"*:reader"`) + `]}`
	e.collect(t)
	r := e.do("GET", "/data-sources", "")
	e.wantRow(t, r.body, "users", "data set", "yes", "web")
	e.wantRow(t, r.body, "search", "data set", "yes", "web")
}

func TestAnAppAttachedToADataServiceWithoutDataSetsShowsWhetherTheServiceAnswers(t *testing.T) {
	t.Parallel()
	e := newSourcesDashboard(t, "dev@example.com=reader")
	e.az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + sourceApp("web", `,"DataSets":"*:reader"`) + `]}`
	for _, c := range []struct {
		fail   int
		answer string
	}{{0, "yes"}, {503, "no"}} {
		e.data.mu.Lock()
		e.data.pages["/"], e.data.fail = "# Data service\n\n## Data sets\n", c.fail
		e.data.mu.Unlock()
		e.collect(t)
		e.wantRow(t, e.do("GET", "/data-sources", "").body, "data-api", "data set", c.answer, "web")
	}
}

func TestTheSpecListsTheDataSourcesPageAsADifference(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../../docs/SPEC.md")
	if err != nil {
		t.Fatal(err)
	}
	_, list, _ := strings.Cut(string(b), "\n## Fly.io is the reference\n")
	list, _, _ = strings.Cut(list, "\n## ")
	for _, line := range strings.Split(list, "\n") {
		if cells := strings.Split(line, "|"); len(cells) == 5 && strings.Contains(cells[2], "Data sources") && strings.TrimSpace(cells[3]) != "" {
			return
		}
	}
	t.Error("the list of differences from fly.io lacks the page Data sources with its reason")
}
