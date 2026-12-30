package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/orbelle/shipelle/internal/dashpb"
)

const devLimited = "dev@example.com is limited to the apps web in env dev by " + PeopleSetting + ", and "

func limitedDashboard(t *testing.T, list string, mods ...func(*Server)) (*dashEnv, func(method, path, form string) reply) {
	t.Helper()
	e := newDashboard(t, mods...)
	c, csrf := e.session(t)
	e.server.People = people(t, list)
	return e, func(method, path, form string) reply {
		t.Helper()
		if method == "GET" {
			return e.do(t, method, path, []*http.Cookie{c}, nil, "")
		}
		values, err := url.ParseQuery(form)
		if err != nil {
			t.Fatal(err)
		}
		values.Set("csrf", csrf)
		return e.do(t, method, path, []*http.Cookie{c}, values, publicURL)
	}
}

func listRow(t *testing.T, body, app string) string {
	t.Helper()
	for _, row := range strings.Split(body, `<tr data-testid="app-row">`)[1:] {
		row, _, _ = strings.Cut(row, "</tr>")
		if strings.Contains(row, "<td>"+app+"\n") || strings.Contains(row, ">"+app+"</a>") {
			return row
		}
	}
	t.Fatalf("no row of %s: %s", app, body)
	return ""
}

func TestALimitedPersonSeesTheListOfTheDashboard(t *testing.T) {
	t.Parallel()
	e, do := limitedDashboard(t, "ann@example.com=deployer, dev@example.com=reader:web")
	for _, path := range []string{"/?f=", "/?f=&part=rows"} {
		r := do("GET", path, "")
		if r.code != 200 || strings.Count(r.body, `data-testid="app-row"`) != 2 {
			t.Fatalf("%s: %d %s", path, r.code, r.body)
		}
		inside, outside := listRow(t, r.body, "web"), listRow(t, r.body, "api")
		for _, want := range []string{`href="/apps/web"`, "https://web.dev.example.com", "web:1.2.0", "access:public"} {
			if !strings.Contains(inside, want) {
				t.Errorf("%s: the row inside lacks %s: %s", path, want, inside)
			}
		}
		for _, want := range []string{"replicas: 0", "type:container", "active:no", "health:unknown"} {
			if !strings.Contains(outside, want) {
				t.Errorf("%s: the row outside lacks %s: %s", path, want, outside)
			}
		}
		for _, not := range []string{`href="/apps/`, "image", "0.3.0", "access:", "url:"} {
			if strings.Contains(outside, not) {
				t.Errorf("%s: the row outside shows %s: %s", path, not, outside)
			}
		}
	}
	for _, f := range []string{"0.3.0", "api--r1", "access:internal"} {
		if r := do("GET", "/?f="+f, ""); strings.Contains(r.body, `data-testid="app-row"`) {
			t.Errorf("the filter %s finds what the row outside does not show: %s", f, r.body)
		}
	}
	e.server.People = people(t, "dev@example.com=reader")
	if row := listRow(t, do("GET", "/?f=", "").body, "api"); !strings.Contains(row, `href="/apps/api"`) || !strings.Contains(row, "api:0.3.0") {
		t.Errorf("a limited list changed what others see: %s", row)
	}
}

func TestALimitedPersonSeesSandboxesOutsideWithoutALink(t *testing.T) {
	t.Parallel()
	f := newFakeSandboxGroup(t)
	f.add("diskimages", "image-1", "mail", "mail--d1", "")
	f.add("sandboxes", "box-1", "mail", "mail--d1", "image-1")
	f.items["sandboxes/foreign"] = map[string]any{"id": "foreign", "state": "Running", "labels": map[string]any{"team": "theirs", "shipelle-revision": "x--1"}}
	e, do := limitedDashboard(t, "dev@example.com=deployer:web", withSandboxes("westeurope/workers"), func(s *Server) { s.Sandboxes.URL = f.srv.URL })
	r := do("GET", "/?f=", "")
	if row := listRow(t, r.body, "mail"); !strings.Contains(row, "type:sandbox") || !strings.Contains(row, "state: Running") || strings.Contains(row, "/apps/") || strings.Contains(row, "image") {
		t.Errorf("a sandbox outside: %s", row)
	}
	if !strings.Contains(r.body, "foreign") || !strings.Contains(r.body, "team:theirs") || strings.Contains(r.body, "x--1") {
		t.Errorf("a sandbox of someone else: %s", r.body)
	}
	if r := do("GET", "/apps/mail", ""); r.code != 403 || !strings.Contains(r.body, devLimited+"this is about mail") {
		t.Errorf("the page of a sandbox outside: %d %s", r.code, r.body)
	}
	e.server.People = people(t, "dev@example.com=deployer:mail")
	if r := do("GET", "/apps/mail", ""); r.code != 200 || !strings.Contains(r.body, "box-1") || !strings.Contains(r.body, `action="/apps/mail/stop"`) {
		t.Errorf("the page of a sandbox inside: %d %s", r.code, r.body)
	}
}

func TestTheBackendGivesALimitedCallerAReducedSnapshot(t *testing.T) {
	t.Parallel()
	s := &Server{Env: "dev", People: people(t, "bob@example.com=reader:web, ann@example.com=reader")}
	box := func(app string, superseded bool) *dashpb.Sandbox {
		return &dashpb.Sandbox{Id: "id-" + app, Group: "workers", Labels: map[string]string{"team": "a", "shipelle-revision": "r1"}, Cpu: "1", Memory: "2", Disk: "3", State: "Running", CreatedUnixMs: 5, App: app, Image: "i", Revision: "r1", Superseded: superseded}
	}
	app := func(name string) *dashpb.App {
		return &dashpb.App{Name: name, Image: "i", Revision: "r", Health: "Healthy", Replicas: 2, Url: "u", Urls: []string{"u"}, Access: "public", Status: "Running", Protected: true, ProtectedBy: "terraform", Tags: map[string]string{"team": "a"}, Provisioning: "Succeeded", RevisionState: "Running"}
	}
	snap := &dashpb.Snapshot{Version: 7, CollectedUnixMs: 9, Error: "late", Apps: []*dashpb.App{app("api"), app("web")},
		Sandboxes: &dashpb.Sandboxes{Unread: []*dashpb.UnreadSandboxGroup{{Group: "closed"}}, List: []*dashpb.Sandbox{box("mail", true), box("mail", false), box("web", true), box("", false)}}}
	before := proto.Clone(snap)
	out := func(id, group, app string) *dashpb.Sandbox {
		return &dashpb.Sandbox{Id: id, Group: group, App: app, Labels: map[string]string{"team": "a"}, Cpu: "1", Memory: "2", Disk: "3", State: "Running", CreatedUnixMs: 5}
	}
	want := &dashpb.Snapshot{Version: 7, CollectedUnixMs: 9, Error: "late", Apps: []*dashpb.App{
		{Name: "api", Replicas: 2, Status: "Running", Health: "Healthy", Protected: true, Tags: map[string]string{"team": "a"}, Provisioning: "Succeeded", RevisionState: "Running"}, app("web")},
		Sandboxes: &dashpb.Sandboxes{Unread: []*dashpb.UnreadSandboxGroup{{Group: "closed"}}, List: []*dashpb.Sandbox{out("", "", "mail"), box("web", true), out("id-", "workers", "")}}}
	got, err := DashActions{S: s}.Shown(&dashpb.Caller{Name: "Bob@example.com"}, snap)
	if err != nil || !proto.Equal(got, want) {
		t.Errorf("%v\n%v\nwant\n%v", err, got, want)
	}
	for _, who := range []string{"ann@example.com", "agent (read-only key)"} {
		if got, err := (DashActions{S: s}).Shown(&dashpb.Caller{Name: who}, snap); err != nil || !proto.Equal(got, before) {
			t.Errorf("%s: %v %v", who, err, got)
		}
	}
}

func TestALimitedPersonReadsThePagesInsideOnly(t *testing.T) {
	t.Parallel()
	e, do := limitedDashboard(t, "dev@example.com=deployer:web")
	azure := len(e.az.Seen())
	for _, path := range []string{"/apps/api", "/apps/api?part=state", "/apps/api/logs", "/apps/api/logs?part=1", "/apps/api/load", "/apps/api/load?part=1", "/apps/ghost", "/apps/ghost/logs", "/apps/ghost/load"} {
		app := strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '?' })[1]
		e.logs.Reset()
		if r := do("GET", path, ""); r.code != 403 || !strings.Contains(r.body, devLimited+"this is about "+app) {
			t.Errorf("%s: %d %s", path, r.code, r.body)
		}
		if !strings.Contains(e.logs.String(), `"msg":"denied","caller":"dev@example.com"`) {
			t.Errorf("%s is not logged as denied: %s", path, e.logs)
		}
	}
	if len(e.az.Seen()) != azure {
		t.Error("a refused page asked Azure")
	}
	for path, want := range map[string]string{
		"/apps/web":            "web--r2",
		"/apps/web/logs":       "web listening on :8080",
		"/apps/web/load":       "load, last hour",
		"/settings":            `action="/settings/user"`,
		"/install":             "Install the CLI",
		"/apps/web?part=state": "web--r1",
	} {
		r := do("GET", path, "")
		if r.code != 200 || !strings.Contains(r.body, want) {
			t.Errorf("%s: %d %s", path, r.code, r.body)
		}
		for _, not := range []string{`action="/settings/global-access"`, `action="/settings/company"`, "agent key"} {
			if strings.Contains(r.body, not) {
				t.Errorf("%s shows %s", path, not)
			}
		}
	}
	r := do("GET", "/apps/web", "")
	for _, want := range []string{`data-name="db-password"`, `action="/apps/web/scale"`, `action="/apps/web/restart"`, `action="/apps/web/stop"`, `action="/apps/web/destroy"`, `action="/apps/web/secrets-access"`, "with every tag, unless something else runs an image of it or it is a shared image;"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("the page of an app inside lacks %s", want)
		}
	}
	if r := do("GET", "/settings", ""); !strings.Contains(r.body, `data-testid="access-default-text"`) {
		t.Errorf("the global secrets are not shown read-only: %s", r.body)
	}
	if r := do("POST", "/refresh", ""); r.code != http.StatusSeeOther {
		t.Errorf("refresh: %d %s", r.code, r.body)
	}
}

func TestALimitedPersonIsRefusedEveryActionOutsideByTheBackend(t *testing.T) {
	t.Parallel()
	e, do := limitedDashboard(t, "dev@example.com=deployer:web")
	vault := len(e.fv.secrets)
	type refusal struct{ path, form, why string }
	refusals := []refusal{
		{"/settings/company", "company_default=deny", "this is about the whole environment"},
		{"/settings/global-access", "default=operator", "this is about the whole environment"},
	}
	for app, why := range map[string]string{"api": "this is about api", "ghost": "this is about ghost"} {
		for _, action := range []string{"scale", "restart", "stop", "start", "destroy"} {
			refusals = append(refusals, refusal{"/apps/" + app + "/" + action, "confirm=" + app + "&min=1&max=2", why})
		}
		refusals = append(refusals, refusal{"/apps/" + app + "/secrets-access", "default=operator", why})
	}
	azure := len(e.az.Seen())
	for _, c := range refusals {
		e.logs.Reset()
		if r := do("POST", c.path, c.form); r.code != 403 || !strings.Contains(r.body, devLimited+c.why) {
			t.Errorf("%s: %d %s", c.path, r.code, r.body)
		}
		if log := e.logs.String(); !strings.Contains(log, `"msg":"denied","caller":"dev@example.com"`) || !strings.Contains(log, c.why) {
			t.Errorf("%s is not logged as denied: %s", c.path, log)
		}
	}
	if len(e.az.Seen()) != azure || len(e.fv.secrets) != vault {
		t.Error("a refused action reached Azure or the vault")
	}
	if r := do("POST", "/settings/user", "agents=deny"); r.code != http.StatusSeeOther || len(e.fv.secrets) != vault+1 {
		t.Errorf("their own setting: %d %s", r.code, r.body)
	}
	e.server.People = people(t, "dev@example.com=reader:web")
	if r := do("POST", "/settings/user", "agents=allow"); r.code != 403 || !strings.Contains(r.body, "needs the level deployer") {
		t.Errorf("the own setting of a limited reader: %d %s", r.code, r.body)
	}
}

func TestTheBackendRefusesACallThatDoesNotSayWhoAsks(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	b := e.backend.Client
	for _, caller := range []*dashpb.Caller{nil, {Oid: "user_dev"}} {
		if _, err := b.ListApps(t.Context(), &dashpb.ListAppsRequest{Caller: caller}); status.Code(err) != codes.Unauthenticated {
			t.Errorf("the list: %v", err)
		}
		if _, err := b.GetApp(t.Context(), &dashpb.GetAppRequest{Name: "web", Caller: caller}); status.Code(err) != codes.Unauthenticated {
			t.Errorf("an app: %v", err)
		}
	}
	dev := &dashpb.Caller{Name: "dev@example.com"}
	if snap, err := b.ListApps(t.Context(), &dashpb.ListAppsRequest{Caller: dev}); err != nil || len(snap.GetApps()) != 2 {
		t.Errorf("the list with a caller: %v %v", err, snap)
	}
	if d, err := b.GetApp(t.Context(), &dashpb.GetAppRequest{Name: "web", Caller: dev}); err != nil || d.GetApp().GetName() != "web" {
		t.Errorf("an app with a caller: %v %v", err, d)
	}
}

func TestALimitDoesNotReachTheAgentKey(t *testing.T) {
	t.Parallel()
	e := agentDashboard(t, testAgentKey)
	paths := []string{"/?f=", "/apps/web", "/apps/api", "/apps/api/logs", "/apps/api/load", "/settings", "/install"}
	read := func() map[string]string {
		out := map[string]string{}
		for _, p := range paths {
			r := e.doHeaders(t, "GET", p, nil, nil, bearer(testAgentKey))
			if r.code != 200 {
				t.Errorf("%s: %d %s", p, r.code, r.body)
			}
			_, out[p], _ = strings.Cut(r.body, "<main>")
			if _, rest, ok := strings.Cut(out[p], `data-testid="live-state"`); ok {
				out[p] = rest
			}
		}
		return out
	}
	before := read()
	e.server.People = people(t, "dev@example.com=deployer:web, agent:deploy-bot=reader:web")
	for p, body := range read() {
		if body != before[p] {
			t.Errorf("%s changed for the agent key:\n%s\nwas\n%s", p, body, before[p])
		}
	}
	if !strings.Contains(before["/apps/web"], "Shown read-only to the agent key") {
		t.Error("the page does not say that it is read-only to the agent key")
	}
}

func TestWithoutALimitTheDashboardIsAsBefore(t *testing.T) {
	t.Parallel()
	_, do := limitedDashboard(t, "dev@example.com=deployer, bob@example.com=reader")
	r := do("GET", "/apps/web", "")
	for _, want := range []string{`action="/apps/web/scale"`, `action="/apps/web/restart"`, `action="/apps/web/stop"`, `action="/apps/web/destroy"`, `action="/apps/web/secrets-access"`} {
		if r.code != 200 || !strings.Contains(r.body, want) {
			t.Errorf("the page lacks %s: %d", want, r.code)
		}
	}
	if strings.Contains(r.body, "unless something else runs an image of it") {
		t.Error("the page speaks of a limit to a person without one")
	}
	if r := do("GET", "/?f=", ""); !strings.Contains(listRow(t, r.body, "api"), "access:internal") {
		t.Errorf("the list: %s", r.body)
	}
	if r := do("GET", "/settings", ""); !strings.Contains(r.body, `action="/settings/global-access"`) {
		t.Errorf("the settings: %s", r.body)
	}
	if r := do("POST", "/apps/web/stop", "confirm=web"); r.code != http.StatusSeeOther {
		t.Errorf("stop: %d %s", r.code, r.body)
	}
}

func TestALimitedPersonRunsAnAppInsideInTheDashboard(t *testing.T) {
	t.Parallel()
	e, do := limitedDashboard(t, "dev@example.com=deployer:web")
	for _, c := range [][3]string{{"scale", "min=1&max=2", "PATCH "}, {"restart", "confirm=web", "/restart"}, {"stop", "confirm=web", "/stop"}, {"start", "", "/start"}, {"destroy", "confirm=web", "DELETE "}} {
		before := len(e.az.Writes())
		if r := do("POST", "/apps/web/"+c[0], c[1]); r.code != http.StatusSeeOther {
			t.Errorf("%s: %d %s", c[0], r.code, r.body)
			continue
		}
		done := ""
		for _, w := range e.az.Writes()[before:] {
			done += w.Method + " " + w.Path + "\n"
		}
		if !strings.Contains(done, c[2]) {
			t.Errorf("%s did %q", c[0], done)
		}
	}
	if r := do("POST", "/apps/web/secrets-access", "default=operator"); r.code != http.StatusSeeOther || !strings.Contains(e.fv.secrets[scopeKey("web")], "operator") {
		t.Errorf("the access of the secrets: %d %s", r.code, r.body)
	}
	e.server.People = people(t, "dev@example.com=reader:web")
	writes, vault := len(e.az.Writes()), len(e.fv.secrets)
	for _, path := range []string{"scale", "restart", "stop", "start", "destroy", "secrets-access"} {
		if r := do("POST", "/apps/web/"+path, "confirm=web&min=1&max=2&default=all"); r.code != 403 || !strings.Contains(r.body, "has the level reader in env dev, and this needs the level deployer") {
			t.Errorf("%s by a limited reader: %d %s", path, r.code, r.body)
		}
	}
	if len(e.az.Writes()) != writes || len(e.fv.secrets) != vault {
		t.Error("a limited reader changed something")
	}
}

func TestADestroyInTheDashboardSaysThatTheRepositoryIsKept(t *testing.T) {
	t.Parallel()
	for list, kept := range map[string]bool{"dev@example.com=deployer:web": true, "dev@example.com=deployer": false} {
		dp := newFakeDataPlane(t, "apps/web")
		e, do := limitedDashboard(t, list, func(s *Server) {
			s.Registry = Registry{Server: testRegistry, DataURL: dp.srv.URL, HTTP: dp.srv.Client(), Every: time.Millisecond}
		})
		e.az.ARM[regPath+"/generateCredentials"] = `{"username":"shipelledel-x","passwords":[{"name":"password1","value":"s3cret-del"}]}`
		e.az.ARM[jobsList] = `{"value":[` + appOf("payments", testRegistry+"/apps/web:v1") + `]}`
		r := do("POST", "/apps/web/destroy", "confirm=web")
		if r.code != http.StatusSeeOther || dp.repos["apps/web"] != kept {
			t.Fatalf("%s: %d %s, repositories %v", list, r.code, r.body, dp.repos)
		}
		page := do("GET", r.header.Get("Location"), "")
		if !strings.Contains(page.body, "Deleted web.") || strings.Contains(page.body, "repository apps/web is kept, because something else runs an image of it") != kept || strings.Contains(page.body, "payments") {
			t.Errorf("%s: %s", list, page.body)
		}
	}
	e, do := limitedDashboard(t, "dev@example.com=deployer:web", func(s *Server) { s.Registry = Registry{Server: testRegistry} })
	e.az.Fail["GET "+jobsList] = 500
	if r := do("POST", "/apps/web/destroy", "confirm=web"); r.code != http.StatusBadGateway || !strings.Contains(r.body, "nothing of web is removed") || len(e.az.Writes()) != 0 {
		t.Errorf("not read: %d %s", r.code, r.body)
	}
}
