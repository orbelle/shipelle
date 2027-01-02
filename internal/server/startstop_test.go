package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

const startStopMay = "a start-stop token may only list, read the status of, stop and start its own apps ("

type madeToken struct {
	ID      string   `json:"id"`
	Token   string   `json:"token"`
	Name    string   `json:"name"`
	Scope   string   `json:"scope"`
	Apps    []string `json:"apps"`
	Expires string   `json:"expires"`
}

func (e *apiEnv) startStop(t *testing.T, cred, more string, apps ...string) madeToken {
	t.Helper()
	others, _ := json.Marshal(apps[1:])
	code, body := e.call(t, "POST", "/v1/apps/"+apps[0]+"/tokens", cred, `{"scope":"start-stop","apps":`+string(others)+more+`}`)
	var made madeToken
	if err := json.Unmarshal([]byte(body), &made); code != 200 || err != nil {
		t.Fatalf("a start-stop token for %v: %d %s", apps, code, body)
	}
	return made
}

func (e *tokenEnv) storedApps(t *testing.T, id string) []string {
	t.Helper()
	raw, ok := e.fv.value(TokenVaultPrefix + id)
	if !ok {
		return nil
	}
	var stored storedToken
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		t.Fatal(err)
	}
	return stored.apps()
}

func newStartStopAPI(t *testing.T) *tokenEnv {
	e := newTokenAPI(t)
	azfake.Dev(e.az)
	e.az.ARM[appsPath+"api"] = `{"name":"api","tags":{"ManagedBy":"shipelle"},"properties":{"latestRevisionName":"api--r1"}}`
	e.az.ARM[appsPath+"api/revisions"] = `{"value":[]}`
	e.az.ARM[azfake.GroupPath] = `{"location":"westeurope","tags":{"Environment":"dev"}}`
	for _, app := range []string{"web", "api"} {
		e.az.ARM[appsPath+app+"/stop"], e.az.ARM[appsPath+app+"/start"] = `{}`, `{}`
	}
	return e
}

func TestAStartStopTokenIsMadeForSeveralAppsAndStoredAsAHash(t *testing.T) {
	t.Parallel()
	e := newStartStopAPI(t)
	e.s.People = people(t, twoMakers)
	e.giveAgents("deploy-bot")
	for who, cred := range map[string]string{"dev@example.com": e.person(), "agent:deploy-bot": agentCredential("deploy-bot")} {
		made := e.startStop(t, cred, "", "hello", "web")
		if !deployTokenShape.MatchString(made.Token) || made.Name != "start-stop" || made.Scope != "start-stop" || !slices.Equal(made.Apps, []string{"hello", "web"}) || made.Expires != regNow.Add(DefaultTokenTTL).Format(time.RFC3339) {
			t.Errorf("%s made %+v", who, made)
		}
		stored, _ := e.fv.value(TokenVaultPrefix + made.ID)
		if !strings.Contains(stored, hashDeployToken(made.Token)) || strings.Contains(stored, made.Token[len(made.Token)-43:]) || !strings.Contains(stored, `"created_by":"`+who+`"`) {
			t.Errorf("the vault holds %s", stored)
		}
		if code, body := e.call(t, "GET", "/v1/apps/web", made.Token, ""); code != 200 {
			t.Errorf("a token that is in no list of people: %d %s", code, body)
		}
		if strings.Contains(e.logs.String(), made.Token) {
			t.Error("the token is in the log")
		}
	}
	if made := e.startStop(t, e.person(), `,"name":"night","expiry":"365d"`, "web"); made.Name != "night" || made.Expires != regNow.Add(MaxTokenTTL).Format(time.RFC3339) || !slices.Equal(made.Apps, []string{"web"}) {
		t.Errorf("one app, with a name and an expiry: %+v", made)
	}
	for _, expiry := range []string{"59m", "366d"} {
		if code, body := e.call(t, "POST", "/v1/apps/web/tokens", e.person(), `{"scope":"start-stop","expiry":"`+expiry+`"}`); code != 400 {
			t.Errorf("expiry %s: %d %s", expiry, code, body)
		}
	}
}

func TestAStartStopTokenThatEndedSaysHowToMakeAnother(t *testing.T) {
	t.Parallel()
	e := newStartStopAPI(t)
	tok := e.startStop(t, e.person(), `,"expiry":"1h"`, "web", "api")
	e.now = regNow.Add(time.Hour)
	if code, body := e.call(t, "GET", "/v1/apps", tok.Token, ""); code != 401 || !strings.Contains(body, "expired at") || !strings.Contains(body, "shipelle tokens create web api --scope start-stop") {
		t.Errorf("%d %s", code, body)
	}
}

func TestAStartStopTokenIsNotReadAsADeployTokenByAnOlderServer(t *testing.T) {
	t.Parallel()
	e := newStartStopAPI(t)
	made := e.startStop(t, e.person(), "", "web")
	raw, _ := e.fv.value(TokenVaultPrefix + made.ID)
	var stored storedToken
	_ = json.Unmarshal([]byte(raw), &stored)
	if stored.App != "web" || stored.Hash == hashDeployToken(made.Token) {
		t.Errorf("a server that does not know the scope would take it as a deploy token: %s", raw)
	}
}

func TestTokensOfSeveralAppsThatAreRefused(t *testing.T) {
	t.Parallel()
	e := newStartStopAPI(t)
	e.s.People = people(t, "dev@example.com=deployer, bob@example.com=deployer:web+api, cat@example.com=reader")
	e.az.ARM[appsPath+"tf"] = `{"name":"tf","tags":{"ManagedBy":"terraform"},"properties":{}}`
	e.az.ARM[appsPath+"kept"] = `{"name":"kept","tags":{"ManagedBy":"shipelle","Protected":"true"},"properties":{}}`
	dev := e.person()
	own := e.startStop(t, dev, "", "web", "api")
	_, deploy := e.tokenOf(t, dev, "web", ScopeDeploy)
	before := len(e.fv.secrets)
	many := make([]string, 100)
	for i := range many {
		many[i] = fmt.Sprintf("app%d", i)
	}
	tooMany, _ := json.Marshal(many)
	for name, c := range map[string]struct {
		cred, path, body string
		code             int
		want             string
	}{
		"deploy":              {dev, "web", `{"scope":"deploy","apps":["api"]}`, 400, "only a token with the scope start-stop may name more than one app"},
		"no scope":            {dev, "web", `{"apps":["api"]}`, 400, "only a token with the scope start-stop"},
		"secrets":             {dev, "web", `{"scope":"secrets","apps":["api"]}`, 400, "only a token with the scope start-stop"},
		"logs":                {dev, "web", `{"scope":"start-stop","logs":true}`, 400, "only a token with the scope deploy may read logs"},
		"by itself":           {own.Token, "web", `{"scope":"start-stop","apps":["api"]}`, 403, startStopMay},
		"by a deploy token":   {deploy, "web", `{"scope":"start-stop","apps":["api"]}`, 403, "a deploy token for app web may only"},
		"made elsewhere":      {dev, "web", `{"scope":"start-stop","apps":["tf"]}`, 409, "refusing to create a start-stop token for tf"},
		"protected":           {dev, "web", `{"scope":"start-stop","apps":["api","kept"]}`, 409, "refusing to create a start-stop token for kept"},
		"protected and first": {dev, "kept", `{"scope":"start-stop","apps":["web"]}`, 409, "refusing to create a start-stop token for kept"},
		"the server":          {dev, "web", `{"scope":"start-stop","apps":["shipelle"]}`, 409, "refusing to create a start-stop token for shipelle"},
		"outside the limit":   {e.is.person("bob@example.com"), "web", `{"scope":"start-stop","apps":["payments"]}`, 403, "this is about payments"},
		"a reader":            {e.is.person("cat@example.com"), "web", `{"scope":"start-stop","apps":["api"]}`, 403, "needs the level deployer"},
		"twice":               {dev, "web", `{"scope":"start-stop","apps":["web"]}`, 400, "the app web is named twice"},
		"not a name":          {dev, "web", `{"scope":"start-stop","apps":[""]}`, 400, "app name must be"},
		"reserved":            {dev, "web", `{"scope":"start-stop","apps":["global"]}`, 400, "reserved"},
		"too many":            {dev, "web", `{"scope":"start-stop","apps":` + string(tooMany) + `}`, 400, "at most 100 apps"},
	} {
		if code, body := e.call(t, "POST", "/v1/apps/"+c.path+"/tokens", c.cred, c.body); code != c.code || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if len(e.fv.secrets) != before {
		t.Errorf("a refused call stored a token: %v", e.fv.secrets)
	}
}

func TestAStartStopTokenStopsAndStartsItsContainerApps(t *testing.T) {
	t.Parallel()
	e := newStartStopAPI(t)
	e.fv.secrets["web--db-password"] = "x"
	list := strings.TrimSuffix(appsPath, "/")
	e.az.ARM[list] = strings.Replace(e.az.ARM[list], `{"name":"api"`, `{"name":"payments","tags":{"ManagedBy":"shipelle"},"properties":{}},{"name":"api"`, 1)
	tok := e.startStop(t, e.person(), "", "web", "api")
	if code, body := e.call(t, "GET", "/v1/env", tok.Token, ""); code != 200 || !strings.Contains(body, `"account":"token:`+tok.ID+` (web, api)"`) {
		t.Errorf("env: %d %s", code, body)
	}
	code, body := e.call(t, "GET", "/v1/apps", tok.Token, "")
	var got struct {
		Apps []struct{ Name, Image string }
	}
	_ = json.Unmarshal([]byte(body), &got)
	if code != 200 || len(got.Apps) != 2 || strings.Contains(body, "payments") || !strings.Contains(body, `"name":"web"`) || !strings.Contains(body, `"name":"api"`) || got.Apps[0].Image == "" {
		t.Errorf("apps: %d %s", code, body)
	}
	if _, body := e.call(t, "GET", "/v1/apps", e.person(), ""); !strings.Contains(body, "payments") {
		t.Errorf("a person no longer sees every app: %s", body)
	}
	for _, app := range tok.Apps {
		if code, body := e.call(t, "GET", "/v1/apps/"+app, tok.Token, ""); code != 200 || strings.Contains(body, "password") {
			t.Errorf("status of %s: %d %s", app, code, body)
		}
		for _, action := range []string{"stop", "start"} {
			if code, body := e.call(t, "POST", "/v1/apps/"+app+"/"+action, tok.Token, ""); code != 200 || !strings.Contains(body, `"action":"`+action+`"`) {
				t.Errorf("%s %s: %d %s", action, app, code, body)
			}
			if want := `"msg":"app.` + action + `","caller":"token:` + tok.ID + ` (web, api)","oid":"token:` + tok.ID + `","env":"dev","app":"` + app + `"`; !strings.Contains(e.logs.String(), want) {
				t.Errorf("the log lacks %s", want)
			}
		}
	}
	e.az.ARM[appsPath+"web"] = `{"name":"web","tags":{"ManagedBy":"shipelle","Protected":"true"},"properties":{}}`
	e.az.ARM[appsPath+"api"] = `{"name":"api","tags":{},"properties":{}}`
	for _, call := range []string{"web/stop", "api/stop", "api/start"} {
		if code, body := e.call(t, "POST", "/v1/apps/"+call, tok.Token, ""); code != 409 || !strings.Contains(body, "refusing to") {
			t.Errorf("%s of a protected app: %d %s", call, code, body)
		}
	}
}

func TestAStartStopTokenStopsAndStartsItsSandboxes(t *testing.T) {
	t.Parallel()
	e, f, _ := newSandboxAPI(t)
	f.add("diskimages", "image-2", "payments", "payments--d1", "")
	f.add("sandboxes", "box-2", "payments", "payments--d1", "image-2")
	dev := e.is.person("dev@example.com")
	tok := e.startStop(t, dev, "", "hello", "notes")
	if _, body := e.call(t, "GET", "/v1/apps", dev, ""); !strings.Contains(body, "payments") {
		t.Fatalf("a person does not see the other sandbox: %s", body)
	}
	if code, body := e.call(t, "GET", "/v1/apps", tok.Token, ""); code != 200 || !strings.Contains(body, `"name":"hello"`) || strings.Contains(body, "payments") || strings.Contains(body, "box-2") {
		t.Errorf("apps: %d %s", code, body)
	}
	if code, body := e.call(t, "GET", "/v1/apps/hello", tok.Token, ""); code != 200 || !strings.Contains(body, `"type":"sandbox"`) || strings.Contains(body, "greeting") {
		t.Errorf("status: %d %s", code, body)
	}
	for action, states := range map[string][]string{"stop": {"Stopped"}, "start": {"Running"}} {
		f.items["sandboxes/box-1"]["state"] = map[string]string{"stop": "Running", "start": "Stopped"}[action]
		f.power = states
		if code, body := e.call(t, "POST", "/v1/apps/hello/"+action, tok.Token, ""); code != 200 || !strings.Contains(body, `"state":"done"`) {
			t.Errorf("%s: %d %s", action, code, body)
		}
		if want := `"msg":"app.` + action + `","caller":"token:` + tok.ID; !strings.Contains(e.logs.String(), want) {
			t.Errorf("the log lacks %s", want)
		}
	}
	if code, body := e.call(t, "POST", "/v1/apps/hello/exec", tok.Token, `{"command":["id"]}`); code != 403 || !strings.Contains(body, startStopMay) {
		t.Errorf("exec: %d %s", code, body)
	}
}

func TestAStartStopTokenIsRefusedEveryOtherRoute(t *testing.T) {
	t.Parallel()
	e := newStartStopAPI(t)
	tok := e.startStop(t, e.person(), "", "web", "api")
	refused := 0
	for _, r := range routeRules {
		if !strings.Contains(r.pattern, "/v1/") || r.pattern == "GET /v1/auth/config" {
			continue
		}
		for _, app := range []string{"web", "api", "payments"} {
			path := r.pattern[strings.Index(r.pattern, "/"):]
			path = routeWildcard.ReplaceAllString(strings.ReplaceAll(path, "{app}", app), "hello")
			if r.pattern == "POST /v1/registry/token" {
				path += "?app=" + app
			}
			azure := len(e.az.Seen())
			code, body := e.call(t, r.method(), path, tok.Token, "{}")
			if slices.Contains([]string{"GET /v1/env", "GET /v1/apps"}, r.pattern) || app != "payments" && slices.Contains([]string{"GET /v1/apps/{app}", "POST /v1/apps/{app}/stop", "POST /v1/apps/{app}/start"}, r.pattern) {
				if code != 200 {
					t.Errorf("%s %s: %d %s", r.method(), path, code, body)
				}
				continue
			}
			refused++
			if code != http.StatusForbidden || !strings.Contains(body, startStopMay+"web, api) and show the environment") || len(e.az.Seen()) != azure {
				t.Errorf("%s %s: %d %s", r.method(), path, code, body)
			}
		}
	}
	if refused < 150 {
		t.Errorf("only %d refused calls were tried", refused)
	}
}

func TestAStartStopTokenFollowsTheRightsOfItsMaker(t *testing.T) {
	t.Parallel()
	e := newStartStopAPI(t)
	e.s.People = people(t, "dev@example.com=deployer")
	tok := e.startStop(t, e.person(), "", "web", "api")
	status := func(app string) (int, string) { return e.call(t, "POST", "/v1/apps/"+app+"/stop", tok.Token, "") }
	e.s.People = people(t, "dev@example.com=deployer:api")
	if code, body := status("web"); code != 403 || !strings.Contains(body, "has the limit of the one who made it") || !strings.Contains(body, "this is about web") {
		t.Errorf("an app outside the limit of the maker: %d %s", code, body)
	}
	if code, body := status("api"); code != 200 {
		t.Errorf("an app inside the limit of the maker: %d %s", code, body)
	}
	if code, body := e.call(t, "GET", "/v1/apps", tok.Token, ""); code != 200 || strings.Contains(body, `"name":"web"`) || !strings.Contains(body, `"name":"api"`) {
		t.Errorf("apps: %d %s", code, body)
	}
	for list, want := range map[string]int{"dev@example.com=deployer:payments": 403, "dev@example.com=reader": 401, "ann@example.com=admin": 401, "dev@example.com=deployer": 200} {
		e.s.People = people(t, list)
		for _, app := range tok.Apps {
			if code, body := status(app); code != want {
				t.Errorf("%s with %s: %d %s", app, list, code, body)
			}
		}
		if code, body := e.call(t, "GET", "/v1/apps", tok.Token, ""); code != want {
			t.Errorf("apps with %s: %d %s", list, code, body)
		}
	}
}

func TestAStartStopTokenIsListedAndRevokedAtEachOfItsApps(t *testing.T) {
	t.Parallel()
	e := newStartStopAPI(t)
	e.s.People = people(t, "dev@example.com=deployer, bob@example.com=deployer:web")
	dev, bob := e.person(), e.is.person("bob@example.com")
	for _, at := range []string{"web", "api"} {
		tok := e.startStop(t, dev, "", "web", "api")
		for _, app := range tok.Apps {
			code, body := e.call(t, "GET", "/v1/apps/"+app+"/tokens", dev, "")
			if code != 200 || !strings.Contains(body, `"id":"`+tok.ID+`","name":"start-stop","scope":"start-stop","apps":["web","api"],"logs"`) {
				t.Errorf("list at %s: %d %s", app, code, body)
			}
		}
		if _, body := e.call(t, "GET", "/v1/apps/payments/tokens", dev, ""); strings.Contains(body, tok.ID) {
			t.Errorf("listed at an app that it does not name: %s", body)
		}
		if code, _ := e.call(t, "DELETE", "/v1/apps/payments/tokens/"+tok.ID, dev, ""); code != 404 {
			t.Errorf("revoked at an app that it does not name: %d", code)
		}
		if code, body := e.call(t, "GET", "/v1/apps/api", tok.Token, ""); code != 200 {
			t.Errorf("before: %d %s", code, body)
		}
		if code, body := e.call(t, "DELETE", "/v1/apps/"+at+"/tokens/"+tok.ID, dev, ""); code != 200 || !strings.Contains(body, `"apps":["web","api"]`) || !strings.Contains(body, `"scope":"start-stop"`) {
			t.Errorf("revoke at %s: %d %s", at, code, body)
		}
		for _, app := range tok.Apps {
			if code, _ := e.call(t, "GET", "/v1/apps/"+app, tok.Token, ""); code != 401 {
				t.Errorf("%s after the revoke at %s: %d", app, at, code)
			}
		}
	}
	tok := e.startStop(t, dev, "", "web", "api")
	for _, method := range []string{"GET", "DELETE"} {
		path := "/v1/apps/web/tokens"
		if method == "DELETE" {
			path += "/" + tok.ID
		}
		if code, body := e.call(t, method, path, bob, ""); code != 200 || !strings.Contains(body, `"apps":["web"]`) || !strings.Contains(body, `"appsOutside":1`) || strings.Contains(body, `"api"`) {
			t.Errorf("%s by someone who is limited to web: %d %s", method, code, body)
		}
	}
}

func TestDestroyTakesAnAppOffAStartStopToken(t *testing.T) {
	t.Parallel()
	e := newStartStopAPI(t)
	tok := e.startStop(t, e.person(), "", "web", "api")
	destroy := func(app, want string) {
		t.Helper()
		if code, body := e.call(t, "DELETE", "/v1/apps/"+app, e.person(), `{"confirm":"`+app+`"}`); code != 200 || !strings.Contains(body, want) {
			t.Fatalf("destroy %s: %d %s", app, code, body)
		}
	}
	if code, _ := e.call(t, "GET", "/v1/apps/web", tok.Token, ""); code != 200 {
		t.Fatalf("before the destroy: %d", code)
	}
	web := e.az.ARM[appsPath+"web"]
	destroy("web", `"tokensNarrowed":["`+tok.ID+`"],"tokensRevoked":[]`)
	if got := e.storedApps(t, tok.ID); !slices.Equal(got, []string{"api"}) {
		t.Errorf("the token is for %v", got)
	}
	e.az.ARM[appsPath+"web"] = web
	if code, body := e.call(t, "POST", "/v1/apps/web/stop", tok.Token, ""); code != 403 || !strings.Contains(body, startStopMay+"api)") {
		t.Errorf("an app that is made again: %d %s", code, body)
	}
	if code, body := e.call(t, "POST", "/v1/apps/api/stop", tok.Token, ""); code != 200 {
		t.Errorf("the other app: %d %s", code, body)
	}
	destroy("api", `"tokensRevoked":["`+tok.ID+`"]`)
	if got := e.storedApps(t, tok.ID); got != nil {
		t.Errorf("a token without an app is left: %v", got)
	}
	if code, _ := e.call(t, "GET", "/v1/apps", tok.Token, ""); code != 401 {
		t.Errorf("after the last app: %d", code)
	}
}

func TestTwoDestroysAtOnceBothLeaveTheToken(t *testing.T) {
	t.Parallel()
	e := newStartStopAPI(t)
	e.fv.pageSize = 25
	for range 5 {
		tok := e.startStop(t, e.person(), "", "web", "api", "payments")
		var both sync.WaitGroup
		for _, app := range []string{"web", "api"} {
			both.Go(func() {
				if _, _, err := e.s.revokeAppTokens(t.Context(), app); err != nil {
					t.Error(err)
				}
			})
		}
		both.Wait()
		if got := e.storedApps(t, tok.ID); !slices.Equal(got, []string{"payments"}) {
			t.Fatalf("the token is for %v", got)
		}
	}
}
