package server

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

const (
	scopeMapPath = regPath + "/scopeMaps/"
	ourTag       = `"ManagedBy":"shipelle"`
)

type signIn struct {
	Repositories string
	ReadOnly     []string
	LeftOut      []leftOutApp
	scopeMap     string
}

func newLimitedSignIn(t *testing.T, list string, shared ...string) *tokenEnv {
	t.Helper()
	e := newTokenAPI(t)
	e.s.People = people(t, list)
	e.s.Registry.Shared = shared
	e.giveAgents("deploy-bot")
	e.running(keptApp("web", ourTag, keptSetting), keptApp("api", ourTag, keptSetting), keptApp("old", ourTag, ""), keptApp("theirs", "", keptSetting))
	e.az.ARM[jobsList] = `{"value":[]}`
	return e
}

func (e *tokenEnv) running(apps ...string) {
	e.az.ARM[appsList] = `{"value":[` + strings.Join(apps, ",") + `]}`
}

func (e *tokenEnv) signIn(t *testing.T, cred, query string) signIn {
	t.Helper()
	e.listRegistry()
	seen := len(e.az.Writes())
	code, body := e.call(t, "POST", "/v1/registry/token"+query, cred, "")
	var out signIn
	if err := json.Unmarshal([]byte(body), &out); err != nil || code != 200 {
		t.Fatalf("sign-in %s: %d %s", query, code, body)
	}
	for _, w := range e.az.Writes()[seen:] {
		if w.Method == "PUT" && strings.HasPrefix(w.Path, regPath+"/tokens/") {
			_, m, _ := strings.Cut(w.Body, "/scopeMaps/")
			out.scopeMap, _, _ = strings.Cut(m, `"`)
		}
	}
	return out
}

func (e *tokenEnv) listRegistry() {
	maps, tokens := []string{}, []string{}
	for path, body := range e.az.ARM {
		if name, ok := strings.CutPrefix(path, scopeMapPath); ok {
			maps = append(maps, `{"name":"`+name+`"}`)
		}
		if name, ok := strings.CutPrefix(path, regPath+"/tokens/"); ok {
			tokens = append(tokens, `{"name":"`+name+`",`+strings.TrimPrefix(body, "{"))
		}
	}
	e.az.ARM[regPath+"/scopeMaps"] = `{"value":[` + strings.Join(maps, ",") + `]}`
	e.az.ARM[regPath+"/tokens"] = `{"value":[` + strings.Join(tokens, ",") + `]}`
}

func (e *tokenEnv) endSignIns() {
	for path := range e.az.ARM {
		if strings.HasPrefix(path, regPath+"/tokens/") {
			delete(e.az.ARM, path)
		}
	}
}

func (e *tokenEnv) limitScopeMaps() []string {
	var out []string
	for path := range e.az.ARM {
		if name, ok := strings.CutPrefix(path, scopeMapPath+LimitScopePrefix); ok {
			out = append(out, LimitScopePrefix+name)
		}
	}
	slices.Sort(out)
	return out
}

func (e *tokenEnv) actions(t *testing.T, name string) string {
	t.Helper()
	var m struct {
		Properties struct{ Actions []string }
	}
	if err := json.Unmarshal([]byte(e.az.ARM[scopeMapPath+name]), &m); err != nil {
		t.Fatalf("scope map %s: %v", name, err)
	}
	slices.Sort(m.Properties.Actions)
	return strings.ReplaceAll(strings.Join(m.Properties.Actions, " "), "repositories/", "")
}

func pushes(repo string) string {
	return repo + "/content/read " + repo + "/content/write " + repo + "/metadata/read"
}

func pulls(repo string) string { return repo + "/content/read " + repo + "/metadata/read" }

func TestALimitedSignInReachesTheAppsInsideAlone(t *testing.T) {
	t.Parallel()
	e := newLimitedSignIn(t, "bob@example.com=deployer:web+api+new, agent:deploy-bot=deployer:new+web+api, cat@example.com=reader:web", "apps/base", "tools/build")
	bob := e.is.person("bob@example.com")
	all := e.signIn(t, bob, "")
	if all.Repositories != "apps/api, apps/new, apps/web" || strings.Join(all.ReadOnly, ",") != "apps/base,tools/build" || len(all.LeftOut) != 0 {
		t.Errorf("answer: %+v", all)
	}
	want := strings.Join([]string{pushes("apps/api"), pulls("apps/base"), pushes("apps/new"), pushes("apps/web"), pulls("tools/build")}, " ")
	if got := e.actions(t, all.scopeMap); got != want || !limitScopeName.MatchString(all.scopeMap) {
		t.Errorf("%s:\n%s\nwant\n%s", all.scopeMap, got, want)
	}
	if agent := e.signIn(t, agentCredential("deploy-bot"), ""); agent.scopeMap != all.scopeMap {
		t.Errorf("the same limit has another scope map: %s, %s", agent.scopeMap, all.scopeMap)
	}
	one := e.signIn(t, bob, "?app=web")
	if got := e.actions(t, one.scopeMap); one.Repositories != "apps/web" || got != pulls("apps/base")+" "+pushes("apps/web")+" "+pulls("tools/build") {
		t.Errorf("one app: %+v %s", one, got)
	}
	if log := e.logs.String(); !strings.Contains(log, `"scopeMap":"`+one.scopeMap+`"`) || strings.Contains(log, "s3cret-push") {
		t.Errorf("audit: %s", log)
	}
	for _, app := range []string{"payments", "base", "shipelle", "Web", "*"} {
		requests := len(e.az.Seen())
		code, body := e.call(t, "POST", "/v1/registry/token?app="+app, bob, "")
		if code != 403 || !strings.Contains(body, "bob@example.com is limited to the apps api, new, web in env dev by "+PeopleSetting+", and this is about "+app) || len(e.az.Seen()) != requests {
			t.Errorf("%s: %d %s", app, code, body)
		}
	}
	if code, body := e.call(t, "POST", "/v1/registry/token", e.is.person("cat@example.com"), ""); code != 403 || !strings.Contains(body, "level reader") {
		t.Errorf("a reader: %d %s", code, body)
	}
}

func TestAChangedScopeMapOfALimitIsWrittenAgain(t *testing.T) {
	t.Parallel()
	e := newLimitedSignIn(t, "bob@example.com=deployer:web")
	bob := e.is.person("bob@example.com")
	name := e.signIn(t, bob, "").scopeMap
	e.az.ARM[scopeMapPath+name] = `{"properties":{"actions":["repositories/apps/*/content/write"]}}`
	if again := e.signIn(t, bob, ""); again.scopeMap != name || e.actions(t, name) != pushes("apps/web") {
		t.Errorf("%s has %s", again.scopeMap, e.actions(t, name))
	}
	written := len(writesTo(e.az, scopeMapPath+name))
	if e.signIn(t, bob, ""); len(writesTo(e.az, scopeMapPath+name)) != written {
		t.Error("a scope map with the right actions is written again")
	}
}

func TestAnAppWithThePullIdentityInReachIsLeftOutOfTheSignIn(t *testing.T) {
	t.Parallel()
	const remedy = "someone without a limit runs shipelle deploy"
	e := newLimitedSignIn(t, "bob@example.com=deployer:web+old+theirs+api")
	bob := e.is.person("bob@example.com")
	e.az.ARM[jobsList] = `{"value":[` + scheduleOf("api", "nightly", "") + `]}`
	got := e.signIn(t, bob, "")
	if got.Repositories != "apps/web" || e.actions(t, got.scopeMap) != pushes("apps/web") || len(got.LeftOut) != 3 {
		t.Fatalf("%+v", got)
	}
	for i, want := range []leftOutApp{{"api", "its schedule nightly can still use"}, {"old", remedy}, {"theirs", "shipelle did not make it, so it stays out"}} {
		if l := got.LeftOut[i]; l.App != want.App || !strings.Contains(l.Reason, want.Reason) || !strings.Contains(l.Reason, want.App) {
			t.Errorf("%+v, want %+v", l, want)
		}
	}
	issued := func() int { puts, _ := tokenWrites(e.az); return len(puts) }
	before := issued()
	if code, body := e.call(t, "POST", "/v1/registry/token?app=old", bob, ""); code != 403 || !strings.Contains(body, "push to old") || !strings.Contains(body, remedy) {
		t.Errorf("only that app: %d %s", code, body)
	}
	e.s.People = people(t, "bob@example.com=deployer:old+theirs")
	if code, body := e.call(t, "POST", "/v1/registry/token", bob, ""); code != 403 || !strings.Contains(body, "push to old") || !strings.Contains(body, "push to theirs") {
		t.Errorf("no app is open: %d %s", code, body)
	}
	e.az.Fail["GET "+appsList] = 500
	if code, body := e.call(t, "POST", "/v1/registry/token", bob, ""); code != 502 {
		t.Errorf("the apps cannot be read: %d %s", code, body)
	}
	if issued() != before {
		t.Error("a refused sign-in made a token")
	}
	delete(e.az.Fail, "GET "+appsList)
	e.s.Registry.Shared = []string{"apps/base", "apps/old"}
	shared := e.signIn(t, bob, "")
	if shared.Repositories != "" || len(shared.LeftOut) != 2 || e.actions(t, shared.scopeMap) != pulls("apps/base")+" "+pulls("apps/old") {
		t.Errorf("only the shared images are left: %+v", shared)
	}
}

func TestAnAppTokenReadsTheSharedImages(t *testing.T) {
	t.Parallel()
	const name = "shipelle-app-hello-push"
	e := newTokenAPI(t)
	tok := e.create(t, "hello", "")["token"]
	for _, c := range []struct {
		shared []string
		want   string
	}{
		{nil, pushes("apps/hello")},
		{[]string{"apps/base", "apps/hello"}, pulls("apps/base") + " " + pushes("apps/hello")},
		{nil, pushes("apps/hello")},
	} {
		e.s.Registry.Shared = c.shared
		got := e.signIn(t, tok, "?app=hello")
		if got.scopeMap != name || got.Repositories != "apps/hello" || e.actions(t, name) != c.want || (len(got.ReadOnly) > 0) != (c.shared != nil) {
			t.Errorf("%v: %+v, %s", c.shared, got, e.actions(t, name))
		}
	}
}

func TestNobodyLimitedRemovesASharedImage(t *testing.T) {
	t.Parallel()
	share := func(s *Server) { s.Registry.Shared = []string{"apps/web"} }
	_, az, f, prune := newImagesAPI(t, fiveImages(), limitedDev(t, "web"), share)
	for _, body := range []string{`{"keep":1}`, `{"keep":1,"dryRun":true}`} {
		if code, raw := prune(body); code != 403 || !strings.Contains(raw, "apps/web is a shared image of "+SharedImagesSetting) || len(f.deletes) != 0 || len(az.Writes()) != 0 {
			t.Errorf("prune: %d %s", code, raw)
		}
	}
	_, _, f, prune = newImagesAPI(t, fiveImages(), share)
	if code, raw := prune(`{"keep":2}`); code != 200 || f.left() != "v4 v5" {
		t.Errorf("prune without a limit: %d %s", code, raw)
	}
	g := newLimitedDestroy(t)
	g.s.Registry.Shared = []string{"apps/hello"}
	code, body := g.destroyHello(t)
	if code != 200 || !strings.Contains(body, `"repositoryKept":"`+helloRepo+`","repositoryKeptReason":"it is a shared image"`) || !g.dp.repos["apps/hello"] || g.az.ARM[appsPath+"hello"] != "" {
		t.Errorf("destroy: %d %s", code, body)
	}
	code, body = g.call(t, "DELETE", "/v1/apps/hello", g.is.person("ann@example.com"), `{"confirm":"hello"}`)
	if code != 200 || g.dp.repos["apps/hello"] {
		t.Errorf("destroy without a limit: %d %s", code, body)
	}
}

func TestTheDashboardSaysThatASharedRepositoryIsKept(t *testing.T) {
	t.Parallel()
	_, do := limitedDashboard(t, "dev@example.com=deployer:web", func(s *Server) {
		s.Registry = Registry{Server: testRegistry, Shared: []string{"apps/web"}}
	})
	r := do("POST", "/apps/web/destroy", "confirm=web")
	if to := r.header.Get("Location"); to != "/?done=destroy&app=web&kept=shared" {
		t.Fatalf("%d %s %s", r.code, to, r.body)
	}
	if r := do("GET", "/?done=destroy&app=web&kept=shared", ""); !strings.Contains(r.body, "apps/web is kept, because it is a shared image") {
		t.Errorf("%s", r.body)
	}
}

func TestAChangedLimitGivesOtherRightsAndItsOldScopeMapGoes(t *testing.T) {
	t.Parallel()
	const foreign = "shipelle-limit-of-someone-else"
	e := newLimitedSignIn(t, "bob@example.com=deployer:web+api, eve@example.com=deployer:new")
	e.az.ARM[scopeMapPath+foreign] = `{}`
	bob, ann := e.is.person("bob@example.com"), e.is.person("ann@example.com")
	eve := e.signIn(t, e.is.person("eve@example.com"), "").scopeMap
	wide := e.signIn(t, bob, "").scopeMap
	e.s.People = people(t, "bob@example.com=deployer:web, eve@example.com=deployer:new, ann@example.com=deployer")
	narrow := e.signIn(t, bob, "").scopeMap
	if narrow == wide || e.actions(t, narrow) != pushes("apps/web") {
		t.Fatalf("the rights of the new limit: %s", e.actions(t, narrow))
	}
	has := func(when string, want ...string) {
		t.Helper()
		want = append(want, foreign)
		slices.Sort(want)
		if got := e.limitScopeMaps(); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", when, got, want)
		}
	}
	has("a token still uses the old one", eve, wide, narrow)
	e.endSignIns()
	e.az.Fail["GET "+regPath+"/tokens"] = 500
	e.signIn(t, bob, "")
	has("the tokens cannot be read", eve, wide, narrow)
	delete(e.az.Fail, "GET "+regPath+"/tokens")
	e.s.signIns.RLock()
	e.signIn(t, bob, "")
	e.s.signIns.RUnlock()
	has("another sign-in is under way", eve, wide, narrow)
	e.endSignIns()
	e.signIn(t, ann, "")
	has("no token and no entry", eve, narrow)
	e.endSignIns()
	e.s.People = people(t, "ann@example.com=deployer")
	e.signIn(t, ann, "")
	has("no limit is left")
}

func TestWithoutALimitTheSignInIsAsBefore(t *testing.T) {
	t.Parallel()
	for name, list := range map[string]string{"no list": "", "a list": "dev@example.com=deployer"} {
		e := newTokenAPI(t)
		e.s.People = people(t, list)
		for _, query := range []string{"", "?app=hello"} {
			code, body := e.call(t, "POST", "/v1/registry/token"+query, e.person(), "")
			want := `{"env":"dev","expires":"2026-11-30T07:00:00Z","password":"s3cret-push","registry":"exampleregistry.azurecr.io","repositories":"apps/*","username":"shipellepush-x"}`
			if code != 200 || strings.TrimSpace(body) != want {
				t.Errorf("%s: %d %s", name, code, body)
			}
		}
		for _, w := range e.az.Writes() {
			if strings.Contains(w.Path, "/scopeMaps/") && w.Path != scopeMapPath+PushScopeMap || strings.HasPrefix(w.Path, appsPath) {
				t.Errorf("%s: %s %s", name, w.Method, w.Path)
			}
		}
	}
}

func TestSharedImages(t *testing.T) {
	t.Parallel()
	if got, err := parseSharedImages(" tools/build , apps/base,shipelle", testRegistry); err != nil || strings.Join(got, ",") != "apps/base,shipelle,tools/build" {
		t.Errorf("%v %v", got, err)
	}
	if got, err := parseSharedImages("", testRegistry); err != nil || got != nil {
		t.Errorf("unset: %v %v", got, err)
	}
	for _, raw := range []string{" ", "apps/base,,tools/build", "apps/", "/base", "apps/ba*", "apps/base:v1", "apps/base@sha256:0", "apps/Base", "apps/base,apps/base", "apps/a b", testRegistry + "/apps/base", "a\nb"} {
		if got, err := parseSharedImages(raw, testRegistry); err == nil || !strings.HasPrefix(err.Error(), SharedImagesSetting) || strings.Contains(err.Error(), "\n") {
			t.Errorf("%q: %v %v", raw, got, err)
		}
	}
}

func TestTheLargestLimitFitsInOneScopeMap(t *testing.T) {
	t.Parallel()
	shared := make([]string, maxSharedImages)
	for i := range shared {
		shared[i] = fmt.Sprintf("shared/image-%d", i)
	}
	if _, err := parseSharedImages(strings.Join(shared, ","), ""); err != nil {
		t.Error(err)
	}
	m := limitScopeMap(strings.Split(manyApps(maxLimitApps), "+"), shared)
	if len(m.actions()) != 500 || len(m.name) != 47 || len(m.description) > 256 {
		t.Errorf("%d actions, %s, %q", len(m.actions()), m.name, m.description)
	}
}
