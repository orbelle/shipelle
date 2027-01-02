package server

import (
	"net/http"
	"strings"
	"testing"
)

const twoMakers = "bob@example.com=deployer:hello+web, agent:deploy-bot=deployer:hello+web, cat@example.com=reader:hello+web, dev@example.com=deployer"

func (e *apiEnv) tokenOf(t *testing.T, cred, app, scope string) (id, raw string) {
	t.Helper()
	code, body := e.call(t, "POST", "/v1/apps/"+app+"/tokens", cred, `{"scope":"`+scope+`"}`)
	if code != http.StatusOK {
		t.Fatalf("token for %s: %d %s", app, code, body)
	}
	made := decode(t, body)
	id, _ = made["id"].(string)
	raw, _ = made["token"].(string)
	return id, raw
}

func TestALimitedDeployerMakesListsAndRevokesTheTokensInside(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	e.s.People = people(t, twoMakers)
	e.giveAgents("deploy-bot")
	dev := e.is.person("dev@example.com")
	outside, _ := e.tokenOf(t, dev, "payments", ScopeDeploy)
	for who, cred := range map[string]string{"bob@example.com": e.is.person("bob@example.com"), "agent:deploy-bot": agentCredential("deploy-bot")} {
		theirs, _ := e.tokenOf(t, dev, "hello", ScopeDeploy)
		for _, scope := range []string{ScopeDeploy, ScopeSecrets} {
			own, _ := e.tokenOf(t, cred, "hello", scope)
			code, list := e.call(t, "GET", "/v1/apps/hello/tokens", cred, "")
			if code != 200 || !strings.Contains(list, own) || !strings.Contains(list, `"created_by":"`+who+`"`) || !strings.Contains(list, theirs) || strings.Contains(list, outside) {
				t.Errorf("%s lists: %d %s", who, code, list)
			}
			if code, body := e.call(t, "DELETE", "/v1/apps/hello/tokens/"+own, cred, ""); code != 200 {
				t.Errorf("%s revokes their own: %d %s", who, code, body)
			}
		}
		if code, body := e.call(t, "DELETE", "/v1/apps/hello/tokens/"+theirs, cred, ""); code != 200 {
			t.Errorf("%s revokes one of someone else: %d %s", who, code, body)
		}
		foreign, foreignBody := e.call(t, "DELETE", "/v1/apps/hello/tokens/"+outside, cred, "")
		unknown, unknownBody := e.call(t, "DELETE", "/v1/apps/hello/tokens/0123456789abcdef", cred, "")
		if foreign != 404 || unknown != 404 || strings.ReplaceAll(foreignBody, outside, "0123456789abcdef") != unknownBody {
			t.Errorf("%s, a token of an app outside: %d %s, an unknown one: %d %s", who, foreign, foreignBody, unknown, unknownBody)
		}
		for _, c := range [][2]string{{"POST", ""}, {"GET", ""}, {"DELETE", "/" + outside}} {
			code, body := e.call(t, c[0], "/v1/apps/payments/tokens"+c[1], cred, "")
			if code != 403 || !strings.Contains(body, who+limitedTo+"this is about payments") {
				t.Errorf("%s, %s outside: %d %s", who, c[0], code, body)
			}
		}
	}
	if _, ok := e.fv.value(TokenVaultPrefix + outside); !ok {
		t.Error("the token of an app outside is gone")
	}
	cat := e.is.person("cat@example.com")
	if code, body := e.call(t, "GET", "/v1/apps/hello/tokens", cat, ""); code != 200 {
		t.Errorf("a limited reader lists: %d %s", code, body)
	}
	if code, body := e.call(t, "POST", "/v1/apps/hello/tokens", cat, ""); code != 403 || !strings.Contains(body, "needs the level deployer") {
		t.Errorf("a limited reader makes one: %d %s", code, body)
	}
}

func TestATokenDeploysByTheLimitOfItsMaker(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ config, want string }{
		"its own image":  {runningImage(helloTOML, "apps/hello"), ""},
		"a shared image": {runningImage(helloTOML, "tools/base"), ""},
		"another app's":  {runningImage(helloTOML, "apps/payments"), "image is " + pullRegistry + "/apps/payments"},
		"one not shared": {runningImage(helloTOML, "tools/other"), "image is " + pullRegistry + "/tools/other"},
		"a new identity": {namingIdentities("box-agent"), "identities names box-agent"},
	} {
		for route, body := range map[string]string{"deploy": deployBody(c.config, "v1"), "canary": strings.Replace(canaryBody(c.config, "", 10), `"v2"`, `"v1"`, 1)} {
			e, az, _ := newLimitedReleases(t)
			_, limited := e.tokenOf(t, e.is.person("dev@example.com"), "hello", ScopeDeploy)
			_, free := e.tokenOf(t, e.is.person("ann@example.com"), "hello", ScopeDeploy)
			code, raw := e.call(t, "POST", "/v1/apps/hello/"+route, limited, body)
			if c.want == "" {
				if code != 200 {
					t.Errorf("%s, %s: %d %s", route, name, code, raw)
				}
				continue
			}
			if code != 403 || !strings.Contains(raw, limitedToHello+c.want) || len(az.Writes()) != 0 {
				t.Errorf("%s, %s: %d %s", route, name, code, raw)
			}
			if code, raw = e.call(t, "POST", "/v1/apps/hello/"+route, free, body); code != 200 {
				t.Errorf("%s, %s, made without a limit: %d %s", route, name, code, raw)
			}
		}
	}
}

func TestATokenSignsInAtTheRegistryByTheLimitOfItsMaker(t *testing.T) {
	t.Parallel()
	e := newLimitedSignIn(t, "bob@example.com=deployer:web+old+theirs, dev@example.com=deployer", "apps/base")
	bob, dev := e.is.person("bob@example.com"), e.is.person("dev@example.com")
	_, web := e.tokenOf(t, bob, "web", ScopeDeploy)
	got := e.signIn(t, web, "?app=web")
	if got.scopeMap != AppScopeMap("web") || got.Repositories != "apps/web" || strings.Join(got.ReadOnly, ",") != "apps/base" || e.actions(t, got.scopeMap) != pulls("apps/base")+" "+pushes("apps/web") || len(e.limitScopeMaps()) != 0 {
		t.Errorf("%+v, %v", got, e.limitScopeMaps())
	}
	_, old := e.tokenOf(t, bob, "old", ScopeDeploy)
	before, _ := tokenWrites(e.az)
	if code, body := e.call(t, "POST", "/v1/registry/token?app=old", old, ""); code != 403 || !strings.Contains(body, "push to old") || !strings.Contains(body, "someone without a limit runs shipelle deploy") {
		t.Errorf("an app with the pull identity in reach: %d %s", code, body)
	}
	if after, _ := tokenWrites(e.az); len(after) != len(before) {
		t.Error("a refused sign-in made a token")
	}
	_, free := e.tokenOf(t, dev, "old", ScopeDeploy)
	if got := e.signIn(t, free, "?app=old"); got.Repositories != "apps/old" || got.scopeMap != AppScopeMap("old") {
		t.Errorf("made without a limit: %+v", got)
	}
}

func TestATokenFollowsALimitThatChangesLater(t *testing.T) {
	t.Parallel()
	const none, inside, outside = "dev@example.com=deployer", "dev@example.com=deployer:hello+web", "dev@example.com=deployer:web"
	e := newTokenAPI(t)
	e.s.People = people(t, none)
	for scope, calls := range map[string][]string{
		ScopeDeploy:  {"GET /v1/apps/hello", "GET /v1/env", "POST /v1/apps/hello/deploy", "POST /v1/apps/hello/canary", "POST /v1/apps/hello/rollback", "POST /v1/apps/hello/proof", "POST /v1/registry/token?app=hello"},
		ScopeSecrets: {"GET /v1/apps/hello", "GET /v1/env", "GET /v1/apps/hello/secrets", "PUT /v1/apps/hello/secrets/key", "DELETE /v1/apps/hello/secrets/key", "POST /v1/apps/hello/secrets/deploy", "GET /v1/apps/hello/secrets-access", "PUT /v1/apps/hello/secrets-access"},
	} {
		if len(calls) != len(scopeRoutes(scope)) {
			t.Errorf("a %s token has %d routes, %d are tried", scope, len(scopeRoutes(scope)), len(calls))
		}
		id, tok := e.tokenOf(t, e.person(), "hello", scope)
		for _, list := range []string{none, inside, outside, inside, none} {
			e.s.People = people(t, list)
			for _, call := range calls {
				method, path, _ := strings.Cut(call, " ")
				azure := len(e.az.Seen())
				code, body := e.call(t, method, path, tok, "{}")
				if list != outside {
					if code == 401 || code == 403 {
						t.Errorf("%s token with %s, %s: %d %s", scope, list, call, code, body)
					}
					continue
				}
				if want := "shipelle deploy token " + id + " has the limit of the one who made it: dev@example.com is limited to the apps web in env dev by " + PeopleSetting + ", and this is about hello"; code != 403 || !strings.Contains(body, want) || len(e.az.Seen()) != azure {
					t.Errorf("%s token with %s, %s: %d %s", scope, list, call, code, body)
				}
			}
		}
	}
}

func TestEveryRouteOfATokenIsOpenToALimitedMaker(t *testing.T) {
	t.Parallel()
	subjects := routeSubjects(t)
	for _, scope := range []string{ScopeDeploy, ScopeSecrets, ScopeStartStop} {
		for route := range scopeRoutes(scope) {
			if !limitedRoutes[route] && subjects[route] != "aboutNoApp" {
				t.Errorf("a token may use %s, and its limited maker may not", route)
			}
		}
	}
}
