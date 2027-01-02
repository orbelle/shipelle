package server

import (
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

const peopleList = "Read@example.com=reader, dev@example.com=deployer, boss@example.com=Admin"

func people(t *testing.T, raw string) map[string]Person {
	t.Helper()
	p, err := ParsePeople(raw, "shipelle")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (is *issuer) person(email string) string {
	return is.sign("k1", claims(func(c jwt.MapClaims) { c["email"], c["sub"] = email, "oid-"+email }))
}

var (
	routeWildcard  = regexp.MustCompile(`\{([a-z]+)(\.\.\.)?\}`)
	secretValues   = []string{"GET /v1/apps/{app}/secrets/{name}", "GET /v1/apps/{app}/secrets-export", "GET /v1/secrets/{name}", "GET /v1/secrets-export"}
	notForAPerson  = []string{"GET /v1/auth/config", "GET /v1/data/attachments"}
	refusedByLevel = regexp.MustCompile(`has the level (\w+) in env dev, and this needs the level (\w+)`)
)

func routeNeeds(r routeRule) string {
	switch {
	case slices.Contains([]string{"POST /v1/release", "GET /v1/databases/{db}/deletion", "DELETE /v1/databases/{db}", "GET /v1/proof-key", "POST /v1/proof-key/replace"}, r.pattern):
		return "admin"
	case slices.Contains(secretValues, r.pattern):
		return "deployer"
	case r.leavesApp == reads || r.pattern == "POST /v1/checks/login":
		return "reader"
	}
	return "deployer"
}

func TestEveryRouteNeedsItsLevel(t *testing.T) {
	t.Parallel()
	e, az, _ := newDBAPI(t, withStorage, func(s *Server) {
		s.People = people(t, peopleList)
		s.Registry = Registry{Server: testRegistry}
		s.Data = NewDataService(Config{}, http.DefaultClient)
	})
	secrets := len(e.fv.secrets)
	reader, stranger := e.is.person("read@example.com"), e.is.person("stranger@example.com")
	checked := 0
	for _, r := range routeRules {
		if !strings.Contains(r.pattern, "/v1/") || slices.Contains(notForAPerson, r.pattern) {
			continue
		}
		checked++
		path := routeWildcard.ReplaceAllString(r.pattern[strings.Index(r.pattern, "/"):], "hello")
		code, body := e.call(t, r.method(), path, stranger, "{}")
		if code != http.StatusForbidden || !strings.Contains(body, "stranger@example.com is not one of the people of env dev") {
			t.Errorf("%s for a person who is not on the list: %d %s", r.pattern, code, body)
		}
		code, body = e.call(t, r.method(), path, reader, "{}")
		m := refusedByLevel.FindStringSubmatch(body)
		need := routeNeeds(r)
		if need == "reader" {
			if m != nil || strings.Contains(body, "is not one of the people") {
				t.Errorf("%s for a reader: %d %s", r.pattern, code, body)
			}
			continue
		}
		if code != http.StatusForbidden || m == nil || m[1] != "reader" || m[2] != need {
			t.Errorf("%s for a reader, want a refusal naming %s: %d %s", r.pattern, need, code, body)
		}
	}
	if checked < 50 {
		t.Fatalf("checked only %d routes", checked)
	}
	if w := az.Writes(); len(w) != 0 || len(e.fv.secrets) != secrets {
		t.Fatalf("a refused person changed something: %+v", w)
	}
	if code, body := e.call(t, "GET", "/v1/auth/config", "", ""); code == 401 || code == 403 {
		t.Fatalf("the sign-in configuration: %d %s", code, body)
	}
}

func TestADeployerDeploysScalesAndSetsSecrets(t *testing.T) {
	t.Parallel()
	e, _ := newDeployAPI(t, "shipelle", func(s *Server) { s.People = people(t, peopleList) })
	dev := e.is.person("dev@example.com")
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", dev, deployBody(helloTOML, "v0.1.0")); code != 200 {
		t.Errorf("deploy: %d %s", code, body)
	}
	if code, body := e.call(t, "PUT", "/v1/apps/hello/secrets/greeting", dev, `{"value":"new"}`); code != 204 {
		t.Errorf("secrets set: %d %s", code, body)
	}
	if v, _ := e.fv.value("hello--greeting"); v != "new" {
		t.Errorf("the vault holds %q", v)
	}
	op, _ := newOperateAPIWith(t, "shipelle", func(s *Server) { s.People = people(t, peopleList) })
	if code, body := op.call(t, "POST", "/v1/apps/web/scale", op.is.person("dev@example.com"), `{"min":0,"max":3}`); code != 200 {
		t.Errorf("scale: %d %s", code, body)
	}
}

func TestOnlyAnAdminReleases(t *testing.T) {
	t.Parallel()
	acr := newFakeACR(t, "shipelle:v0.1.40")
	e, fa := newOperateAPIWith(t, "web", func(s *Server) { s.Images, s.People = acr.check(), people(t, peopleList) })
	code, body := e.call(t, "POST", "/v1/release", e.is.person("dev@example.com"), `{"tag":"v0.1.40"}`)
	if code != 403 || !strings.Contains(body, "dev@example.com has the level deployer in env dev, and this needs the level admin") || len(fa.calls) != 0 {
		t.Fatalf("a deployer's release: %d %s, calls %v", code, body, fa.calls)
	}
	if code, body := e.call(t, "POST", "/v1/release", e.is.person("boss@example.com"), `{"tag":"v0.1.40"}`); code != 200 || !strings.Contains(body, `"to":"reg.azurecr.io/shipelle:v0.1.40@`+newDigest+`"`) {
		t.Fatalf("an admin's release: %d %s", code, body)
	}
}

func TestTokensStopWithTheRightsOfTheirMaker(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	e.s.People = people(t, peopleList)
	for _, scope := range []string{ScopeDeploy, ScopeSecrets} {
		tok := e.create(t, "hello", `{"scope":"`+scope+`"}`)["token"]
		for _, c := range []struct {
			list  string
			works bool
			why   string
		}{
			{peopleList, true, ""},
			{"boss@example.com=admin", false, "dev@example.com is not one of the people"},
			{"dev@example.com=reader", false, "dev@example.com has the level reader"},
			{"dev@example.com=admin", true, ""},
		} {
			e.s.People = people(t, c.list)
			code, body := e.call(t, "GET", "/v1/apps/hello", tok, "")
			if works := code != 401 && code != 403; works != c.works || !strings.Contains(body, c.why) {
				t.Errorf("%s token with %s: %d %s", scope, c.list, code, body)
			}
		}
	}
}

func TestDashboardFollowsTheLevels(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, csrf := e.session(t)
	jar := []*http.Cookie{c}
	posts := []struct {
		path string
		form url.Values
	}{
		{"/apps/web/scale", url.Values{"min": {"1"}, "max": {"2"}}},
		{"/apps/web/restart", url.Values{"confirm": {"web"}}},
		{"/apps/web/stop", url.Values{"confirm": {"web"}}},
		{"/apps/web/start", url.Values{}},
		{"/apps/web/destroy", url.Values{"confirm": {"web"}}},
		{"/apps/web/secrets-access", url.Values{"name": {"db-password"}, "mark": {"operator"}}},
		{"/settings/global-access", url.Values{"default": {"operator"}}},
		{"/settings/user", url.Values{"agents": {"deny"}}},
	}
	refused := func(who, reason string) {
		t.Helper()
		vault := len(e.fv.secrets)
		for _, p := range posts {
			p.form.Set("csrf", csrf)
			if r := e.do(t, "POST", p.path, jar, p.form, publicURL); r.code != 403 || !strings.Contains(r.body, reason) {
				t.Errorf("%s, POST %s: %d %s", who, p.path, r.code, r.body)
			}
		}
		if w := e.armWrites(); len(w) != 0 || len(e.fv.secrets) != vault {
			t.Fatalf("%s changed something: %v", who, w)
		}
	}
	e.server.People = people(t, "dev@example.com=reader")
	refused("a reader", "dev@example.com has the level reader in env dev, and this needs the level deployer")
	for _, p := range []string{"/", "/apps/web", "/apps/web/logs", "/apps/web/load", "/settings"} {
		if r := e.do(t, "GET", p, jar, nil, ""); r.code != 200 {
			t.Errorf("a reader, GET %s: %d", p, r.code)
		}
	}
	e.server.People = people(t, "boss@example.com=admin")
	const off = "dev@example.com is not one of the people of env dev"
	refused("a person who is not on the list", off)
	for _, p := range []string{"/", "/apps/web", "/apps/web/logs", "/settings", "/events", "/install"} {
		if r := e.do(t, "GET", p, jar, nil, ""); r.code != 403 || !strings.Contains(r.body, off) {
			t.Errorf("a person who is not on the list, GET %s: %d", p, r.code)
		}
	}
	e.server.People = people(t, "dev@example.com=deployer")
	if r := e.do(t, "POST", "/apps/web/start", jar, url.Values{"csrf": {csrf}}, publicURL); r.code != http.StatusSeeOther {
		t.Errorf("a deployer's start: %d %s", r.code, r.body)
	}
}

func TestParsePeople(t *testing.T) {
	t.Parallel()
	got := people(t, peopleList+",")
	if len(got) != 3 || got["read@example.com"].Level != Reader || got["dev@example.com"].Level != Deployer || got["boss@example.com"].Level != Admin {
		t.Fatalf("people: %v", got)
	}
	if p, err := ParsePeople("", "shipelle"); p != nil || err != nil {
		t.Fatalf("unset: %v %v", p, err)
	}
	for _, raw := range []string{" ", ",", "dev@example.com", "dev@example.com=", "dev@example.com=owner", "dev=reader", "@example.com=reader", "dev@=reader", "a@example.com b@example.com=admin", "a@example.com=reader,A@example.com=admin"} {
		if p, err := ParsePeople(raw, "shipelle"); err == nil || !strings.Contains(err.Error(), PeopleSetting) {
			t.Errorf("%q: %v %v", raw, p, err)
		}
	}
}

func TestPeopleComeFromTheEnvironmentOnly(t *testing.T) {
	t.Parallel()
	env := map[string]string{PeopleSetting: peopleList}
	for _, name := range RequiredSettings() {
		env[name] = "x"
	}
	get := func(k string) string { return env[k] }
	cfg, err := ConfigFromEnv(get)
	if err != nil || len(cfg.People) != 3 {
		t.Fatalf("people %v, %v", cfg.People, err)
	}
	e := newTokenAPI(t)
	e.fv.secrets["shipelle--admins"] = "dev@example.com"
	cfg.Self, cfg.Admins = "shipelle", "read@example.com"
	admins, note := AdminsFromVault(t.Context(), cfg, e.s.Vault)
	if strings.Join(admins, ",") != "boss@example.com" || !strings.Contains(note, "SHIPELLE_SERVER_ADMINS is not used") {
		t.Fatalf("admins %v, note %q", admins, note)
	}
	cfg.People = people(t, "dev@example.com=deployer")
	if admins, note := AdminsFromVault(t.Context(), cfg, e.s.Vault); len(admins) != 0 || !strings.Contains(note, "names no admin") {
		t.Fatalf("without an admin: %v, note %q", admins, note)
	}
	env[PeopleSetting] = "dev@example.com=owner"
	if _, err := ConfigFromEnv(get); err == nil || !strings.Contains(err.Error(), PeopleSetting) {
		t.Fatalf("a wrong level started: %v", err)
	}
}

func TestDocsSayWhatEveryoneMayDo(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"install.md", "settings.md"} {
		b, err := os.ReadFile("../../docs/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), EveryoneMay) || !strings.Contains(string(b), PeopleSetting) {
			t.Errorf("docs/%s does not say that %s", name, EveryoneMay)
		}
	}
}
