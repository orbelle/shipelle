package server

import (
	"bytes"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/cli"
)

const agentsList = peopleList + ", agent:deploy-bot=deployer, agent:watch-bot=reader, agent:root-bot=admin"

func agentCredential(name string) string {
	return AgentCredentialPrefix + name + "_" + strings.Repeat("0a1b2c3d", 4) + name
}

func (e *apiEnv) giveAgents(names ...string) {
	for _, n := range names {
		e.fv.secrets["shipelle--sign-in-"+n] = agentCredential(n) + "\n"
	}
}

func agentsEnv(t *testing.T) *tokenEnv {
	t.Helper()
	e := newTokenAPI(t)
	e.s.People = people(t, agentsList)
	e.s.Admins = Config{People: e.s.People}.peopleAdmins()
	e.giveAgents("deploy-bot", "watch-bot", "root-bot")
	return e
}

func (e *apiEnv) neverLogged(t *testing.T, names ...string) {
	t.Helper()
	for _, n := range names {
		for _, secret := range []string{agentCredential(n), strings.Repeat("0a1b2c3d", 2), hashToken(agentCredential(n))} {
			if strings.Contains(e.logs.String(), secret) {
				t.Errorf("the log holds the credential of %s:\n%s", n, e.logs.String())
			}
		}
	}
}

func TestAnAgentCreatesDeploysAndOperatesApps(t *testing.T) {
	t.Parallel()
	bot := agentCredential("deploy-bot")
	e := agentsEnv(t)
	e.s.Auth = NewAuthenticator(Config{}, nil)
	if code, body := e.call(t, "POST", "/v1/apps/fresh/create", bot, ""); code != 200 {
		t.Errorf("create: %d %s", code, body)
	}
	if code, body := e.call(t, "POST", "/v1/registry/token", bot, ""); code != 200 {
		t.Errorf("push token: %d %s", code, body)
	}
	if code, body := e.call(t, "GET", "/v1/me", bot, ""); code != 200 || !strings.Contains(body, `"name":"agent:deploy-bot"`) {
		t.Errorf("me: %d %s", code, body)
	}
	dep, az := newDeployAPI(t, "shipelle", func(s *Server) { s.People = people(t, agentsList) })
	dep.giveAgents("deploy-bot")
	if code, body := dep.call(t, "POST", "/v1/apps/hello/deploy", bot, deployBody(helloTOML, "v0.1.0")); code != 200 || len(az.Writes()) == 0 {
		t.Errorf("deploy: %d %s", code, body)
	}
	op, _ := newOperateAPIWith(t, "shipelle", func(s *Server) { s.People = people(t, agentsList) })
	op.giveAgents("deploy-bot")
	for _, c := range []struct{ method, path, body, logged string }{
		{"POST", "/v1/apps/web/stop", "", "app.stop"},
		{"POST", "/v1/apps/web/start", "", "app.start"},
		{"POST", "/v1/apps/web/scale", `{"min":0,"max":3}`, "app.scale"},
		{"DELETE", "/v1/apps/web", `{"confirm":"web"}`, "app.destroy"},
	} {
		if code, body := op.call(t, c.method, c.path, bot, c.body); code != 200 {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
		if !strings.Contains(op.logs.String(), `"msg":"`+c.logged+`","caller":"agent:deploy-bot","oid":"agent:deploy-bot"`) {
			t.Errorf("%s does not name the agent:\n%s", c.logged, op.logs.String())
		}
	}
	for _, api := range []*apiEnv{e.apiEnv, dep, op} {
		api.neverLogged(t, "deploy-bot")
	}
}

func TestAnAgentRunsTheCLIWithoutASignIn(t *testing.T) {
	e := agentsEnv(t)
	home := t.TempDir()
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"), "SHIPELLE_SERVER_URL": e.srv.URL, "SHIPELLE_ENV": "", "SHIPELLE_API_TOKEN": "", "SHIPELLE_TOKEN": agentCredential("deploy-bot")} {
		t.Setenv(k, v)
	}
	run := func(args ...string) (int, string) {
		var out, errOut bytes.Buffer
		code := cli.Run(args, &out, &errOut)
		return code, out.String() + errOut.String()
	}
	if code, out := run("apps", "create", "fresh", "--json"); code != 0 || !strings.Contains(out, "apps/fresh") {
		t.Fatalf("apps create: %d %s", code, out)
	}
	if !strings.Contains(e.logs.String(), `"msg":"app.create","caller":"agent:deploy-bot"`) {
		t.Fatalf("log:\n%s", e.logs.String())
	}
	t.Setenv("SHIPELLE_TOKEN", agentCredential("watch-bot"))
	if code, out := run("apps", "create", "other", "--json"); code != 1 || !strings.Contains(out, "agent:watch-bot has the level reader in env dev, and this needs the level deployer") {
		t.Fatalf("a reader's apps create: %d %s", code, out)
	}
}

func TestAnAgentIsRefusedAboveItsLevel(t *testing.T) {
	t.Parallel()
	e := agentsEnv(t)
	const release = "/v1/release"
	for _, c := range []struct{ agent, method, path, has, needs string }{
		{"deploy-bot", "POST", release, "deployer", "admin"},
		{"deploy-bot", "GET", "/v1/apps/shipelle/secrets", "deployer", "admin"},
		{"deploy-bot", "PUT", "/v1/apps/shipelle/secrets/sign-in-deploy-bot", "deployer", "admin"},
		{"watch-bot", "POST", release, "reader", "admin"},
		{"watch-bot", "POST", "/v1/apps/fresh/create", "reader", "deployer"},
		{"watch-bot", "POST", "/v1/apps/hello/deploy", "reader", "deployer"},
		{"watch-bot", "POST", "/v1/apps/hello/start", "reader", "deployer"},
		{"watch-bot", "DELETE", "/v1/apps/hello", "reader", "deployer"},
	} {
		e.logs.Reset()
		code, body := e.call(t, c.method, c.path, agentCredential(c.agent), "{}")
		want := "agent:" + c.agent + " has the level " + c.has + " in env dev, and this needs the level " + c.needs
		if code != http.StatusForbidden || !strings.Contains(body, want) {
			t.Errorf("%s %s by %s: %d %s", c.method, c.path, c.agent, code, body)
		}
		if logs := e.logs.String(); !strings.Contains(logs, `"msg":"denied","caller":"agent:`+c.agent+`"`) || !strings.Contains(logs, want) {
			t.Errorf("%s %s by %s, log:\n%s", c.method, c.path, c.agent, logs)
		}
		e.neverLogged(t, c.agent)
	}
	if w := e.az.Writes(); len(w) != 0 {
		t.Fatalf("a refused agent changed something: %+v", w)
	}
	if code, body := e.call(t, "GET", "/v1/env", agentCredential("watch-bot"), ""); code == 401 || code == 403 {
		t.Errorf("a reader reads: %d %s", code, body)
	}
	if code, body := e.call(t, "GET", "/v1/apps/shipelle/secrets", agentCredential("root-bot"), ""); code != 200 {
		t.Errorf("an admin's own secrets: %d %s", code, body)
	}
}

func TestARemovedAgentIsRefusedAndTheOthersWork(t *testing.T) {
	t.Parallel()
	e := agentsEnv(t)
	bot := agentCredential("deploy-bot")
	works := func(who, tok string) {
		t.Helper()
		if code, body := e.call(t, "POST", "/v1/apps/fresh/create", tok, ""); code != 200 {
			t.Errorf("%s: %d %s", who, code, body)
		}
	}
	works("the agent while it is listed", bot)
	code, body := e.call(t, "POST", "/v1/apps/hello/tokens", bot, "")
	if code != 200 || !strings.Contains(body, `"created_by":"agent:deploy-bot"`) {
		t.Fatalf("the agent's app token: %d %s", code, body)
	}
	_, made, _ := strings.Cut(body, `"token":"`)
	made, _, _ = strings.Cut(made, `"`)
	e.s.People = people(t, strings.Replace(agentsList, "agent:deploy-bot=deployer, ", "", 1))
	for _, c := range []struct{ method, path string }{{"GET", "/v1/me"}, {"GET", "/v1/env"}, {"POST", "/v1/apps/fresh/create"}, {"DELETE", "/v1/apps/hello"}} {
		if code, body := e.call(t, c.method, c.path, bot, ""); code != http.StatusForbidden || !strings.Contains(body, "agent:deploy-bot is not one of the people of env dev") {
			t.Errorf("removed, %s %s: %d %s", c.method, c.path, code, body)
		}
	}
	if code, body := e.call(t, "GET", "/v1/apps/hello", made, ""); code != 401 || !strings.Contains(body, "agent:deploy-bot is not one of the people") {
		t.Errorf("the removed agent's app token: %d %s", code, body)
	}
	works("another agent", agentCredential("root-bot"))
	works("a person", e.person())
	e.s.People = nil
	if code, body := e.call(t, "GET", "/v1/me", bot, ""); code != http.StatusForbidden || !strings.Contains(body, PeopleSetting+" is unset") {
		t.Errorf("without a list: %d %s", code, body)
	}
	if code, body := e.call(t, "GET", "/v1/apps/hello", made, ""); code != 401 || !strings.Contains(body, PeopleSetting+" is unset") {
		t.Errorf("the agent's app token without a list: %d %s", code, body)
	}
	if err := e.s.maySecretsOf(Caller{Name: "agent:root-bot"}, e.s.Self); err == nil {
		t.Error("without a list an agent may use the server's own secrets")
	}
}

func TestOnlyTheStoredCredentialSignsAnAgentIn(t *testing.T) {
	t.Parallel()
	e := agentsEnv(t)
	delete(e.fv.secrets, "shipelle--sign-in-root-bot")
	e.fv.secrets["shipelle--sign-in-watch-bot"] = agentCredential("deploy-bot")
	for name, tok := range map[string]string{
		"another random part":     AgentCredentialPrefix + "deploy-bot_" + strings.Repeat("f", 40),
		"longer":                  agentCredential("deploy-bot") + "x",
		"too short":               AgentCredentialPrefix + "deploy-bot_short",
		"no name":                 AgentCredentialPrefix + "_" + strings.Repeat("f", 40),
		"no stored credential":    agentCredential("root-bot"),
		"another agent's is kept": agentCredential("watch-bot"),
	} {
		if code, body := e.call(t, "GET", "/v1/me", tok, ""); code != 401 || strings.Contains(body, tok) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	e.fv.secrets["shipelle--sign-in-deploy-bot"] = AgentCredentialPrefix + "deploy-bot_" + strings.Repeat("f", 40)
	if code, _ := e.call(t, "GET", "/v1/me", agentCredential("deploy-bot"), ""); code != 401 {
		t.Errorf("a replaced credential: %d", code)
	}
	e.neverLogged(t, "deploy-bot", "watch-bot", "root-bot")
	e.s.Self = ""
	if code, body := e.call(t, "GET", "/v1/me", agentCredential("deploy-bot"), ""); code != 503 || !strings.Contains(body, "CONTAINER_APP_NAME") {
		t.Errorf("a server without a name: %d %s", code, body)
	}
}

func TestAnAgentThatSignsInIsHeldToTheSecretRules(t *testing.T) {
	t.Parallel()
	e := agentsEnv(t)
	bot := agentCredential("deploy-bot")
	e.fv.secrets["hello--database-url"] = "postgres://value"
	const secret, access = "/v1/apps/hello/secrets/database-url", "/v1/apps/hello/secrets-access"
	if code, body := e.call(t, "GET", secret, bot, ""); code != 200 {
		t.Fatalf("read: %d %s", code, body)
	}
	if code, body := e.call(t, "PUT", access, bot, `{"operator_only":["database-url"]}`); code != 200 {
		t.Fatalf("mark: %d %s", code, body)
	}
	if code, body := e.call(t, "GET", secret, bot, ""); code != 403 || !strings.Contains(body, "operator only") {
		t.Errorf("an operator-only secret: %d %s", code, body)
	}
	if code, body := e.call(t, "PUT", access, bot, `{"all":["database-url"]}`); code != 403 {
		t.Errorf("open again: %d %s", code, body)
	}
}

func TestTheOtherSignInsWorkBesideAgents(t *testing.T) {
	t.Parallel()
	e := agentsEnv(t)
	if code, body := e.call(t, "GET", "/v1/me", e.person(), ""); code != 200 || !strings.Contains(body, `"name":"dev@example.com"`) {
		t.Errorf("a person: %d %s", code, body)
	}
	for scope, allowed := range map[string]string{ScopeDeploy: "/v1/apps/hello", ScopeSecrets: "/v1/apps/hello/secrets"} {
		tok := e.create(t, "hello", `{"scope":"`+scope+`"}`)["token"]
		if code, body := e.call(t, "GET", allowed, tok, ""); code == 401 || code == 403 {
			t.Errorf("%s token: %d %s", scope, code, body)
		}
		if code, body := e.call(t, "POST", "/v1/apps/fresh/create", tok, ""); code != 403 {
			t.Errorf("%s token creates an app: %d %s", scope, code, body)
		}
	}
	d := agentDashboard(t, testAgentKey)
	d.server.People = people(t, agentsList)
	d.fv.secrets["shipelle--sign-in-deploy-bot"] = agentCredential("deploy-bot")
	if r := d.doHeaders(t, "GET", "/", nil, nil, bearer(testAgentKey)); r.code != http.StatusOK || !strings.Contains(r.body, "agent (read-only key)") {
		t.Errorf("the dashboard key: %d", r.code)
	}
	if r := d.doHeaders(t, "GET", "/v1/apps", nil, nil, marked(bearer(testAgentKey))); r.code != http.StatusUnauthorized {
		t.Errorf("the dashboard key on the API: %d", r.code)
	}
	if r := d.doHeaders(t, "GET", "/", nil, nil, bearer(agentCredential("deploy-bot"))); r.code != http.StatusUnauthorized {
		t.Errorf("an agent's credential on the dashboard: %d", r.code)
	}
}

func TestParseAgents(t *testing.T) {
	t.Parallel()
	got := people(t, "Agent:Deploy-Bot=deployer, agent:"+strings.Repeat("a", 56)+"=reader, dev@example.com=admin")
	if len(got) != 3 || got["agent:deploy-bot"].Level != Deployer {
		t.Fatalf("people: %v", got)
	}
	for _, raw := range []string{"agent:=reader", "agent:bot", "agent:bot=owner", "agent:my_bot=reader", "agent:-bot=reader", "agent:a--b=reader", "agent:bot@example.com=reader", "agent:" + strings.Repeat("a", 57) + "=reader", "agent:bot=reader,agent:BOT=admin", "deploy-bot=deployer"} {
		if p, err := ParsePeople(raw, "shipelle"); err == nil || !strings.Contains(err.Error(), PeopleSetting) {
			t.Errorf("%q: %v %v", raw, p, err)
		}
	}
}
