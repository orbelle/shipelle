package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

const ownSecretValue = "own-secret-value"

var ownSecretCalls = []struct{ method, path, body string }{
	{"GET", "/v1/apps/shipelle/secrets", ""},
	{"GET", "/v1/apps/shipelle/secrets/clerk-client-secret", ""},
	{"PUT", "/v1/apps/shipelle/secrets/admins", `{"value":"dev@example.com"}`},
	{"DELETE", "/v1/apps/shipelle/secrets/clerk-client-secret", ""},
	{"GET", "/v1/apps/shipelle/secrets-export", ""},
	{"POST", "/v1/apps/shipelle/secrets/sync", `{"names":["clerk-client-secret"]}`},
	{"GET", "/v1/apps/shipelle/secrets-access", ""},
	{"PUT", "/v1/apps/shipelle/secrets-access", `{"default":"all"}`},
}

func refuseOwnSecrets(t *testing.T, e *tokenEnv, tok, reason string, vaultCalls int) {
	t.Helper()
	for _, c := range ownSecretCalls {
		before := len(e.fv.tokens)
		code, body := e.call(t, c.method, c.path, tok, c.body)
		if code != http.StatusForbidden || !strings.Contains(body, reason) || strings.Contains(body, ownSecretValue) {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
		if n := len(e.fv.tokens) - before; n != vaultCalls {
			t.Errorf("%s %s: %d vault calls, want %d", c.method, c.path, n, vaultCalls)
		}
	}
	if v, _ := e.fv.value("shipelle--clerk-client-secret"); v != ownSecretValue {
		t.Errorf("the vault holds %q", v)
	}
	if _, ok := e.fv.value("shipelle--admins"); ok {
		t.Error("a refused caller named the admins")
	}
}

func ownSecretsEnv(t *testing.T) *tokenEnv {
	e := settingsEnv(t)
	e.fv.secrets["shipelle--clerk-client-secret"] = ownSecretValue
	return e
}

func TestOwnSecretsRefuseAPersonWhoIsNotAnAdmin(t *testing.T) {
	t.Parallel()
	e := ownSecretsEnv(t)
	refuseOwnSecrets(t, e, e.person(), "dev@example.com is not one", 0)
	if code, body := e.call(t, "GET", "/v1/apps/hello/secrets/database-url", e.person(), ""); code != 200 {
		t.Fatalf("another app's secret: %d %s", code, body)
	}
}

func TestOwnSecretsAreStoredAndLoggedForAnAdminOnly(t *testing.T) {
	t.Parallel()
	e := ownSecretsEnv(t)
	const path = "/v1/apps/shipelle/secrets/agent-key"
	if code, body := e.call(t, "PUT", path, e.person(), `{"value":"value-of-another"}`); code != 403 {
		t.Fatalf("not an admin: %d %s", code, body)
	}
	if code, body := e.call(t, "PUT", path, e.admin(), `{"value":"value-of-the-admin"}`); code != 204 {
		t.Fatalf("admin: %d %s", code, body)
	}
	if v, _ := e.fv.value("shipelle--agent-key"); v != "value-of-the-admin" {
		t.Fatalf("the vault holds %q", v)
	}
	logs := e.logs.String()
	if strings.Count(logs, `"msg":"secret.set"`) != 1 || !strings.Contains(logs, `"msg":"secret.set","caller":"admin@example.com","oid":"oid-admin","env":"dev","app":"shipelle","name":"agent-key"`) || strings.Contains(logs, "value-of-") {
		t.Fatalf("log:\n%s", logs)
	}
	for _, p := range []string{"/v1/apps/shipelle/secrets", "/v1/apps/shipelle/secrets-export", path} {
		if code, body := e.call(t, "GET", p, e.admin(), ""); code != 200 {
			t.Errorf("admin GET %s: %d %s", p, code, body)
		}
	}
	if code, body := e.call(t, "DELETE", path, e.admin(), ""); code != 204 {
		t.Errorf("admin unset: %d %s", code, body)
	}
}

func TestOwnSecretsRefuseEveryAppToken(t *testing.T) {
	t.Parallel()
	for scope, reason := range map[string]string{ScopeSecrets: "token", ScopeDeploy: "a deploy token"} {
		t.Run(scope, func(t *testing.T) {
			e := ownSecretsEnv(t)
			id, raw := newDeployToken()
			stored, _ := json.Marshal(storedToken{Hash: hashDeployToken(raw), App: "shipelle", Name: "ci", Scope: scope, Expires: regNow.Add(time.Hour).Format(time.RFC3339)})
			e.fv.secrets[TokenVaultPrefix+id] = string(stored)
			if code, body := e.call(t, "GET", "/v1/env", raw, ""); code == 401 || code == 403 {
				t.Fatalf("the token does not work at all: %d %s", code, body)
			}
			refuseOwnSecrets(t, e, raw, reason, 0)
		})
	}
}

func TestOwnSecretsRefuseEverybodyWithoutAnAdmin(t *testing.T) {
	t.Parallel()
	e := ownSecretsEnv(t)
	admins, note := AdminsFromVault(t.Context(), Config{Self: "shipelle"}, e.s.Vault)
	if len(admins) != 0 || !strings.Contains(note, "name the first admin in SHIPELLE_SERVER_ADMINS") || strings.Contains(note, "secrets set") {
		t.Fatalf("admins %v, note %q", admins, note)
	}
	e.s.Admins = admins
	for _, tok := range []string{e.person(), e.admin()} {
		refuseOwnSecrets(t, e, tok, "docs/install.md", 0)
	}
	b, err := os.ReadFile("../../docs/install.md")
	if err != nil {
		t.Fatal(err)
	}
	section := docSection(string(b), "9. First sign-in")
	for _, want := range []string{"The first admin is named without shipelle", "--set-env-vars SHIPELLE_SERVER_ADMINS="} {
		if !strings.Contains(section, want) {
			t.Errorf("First sign-in in docs/install.md lacks %q", want)
		}
	}
}

func TestDashboardClosesOwnSecretsToOthers(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, csrf := e.session(t)
	e.server.Self, e.server.Admins = "web", []string{"admin@example.com"}
	e.collect(t)
	jar := []*http.Cookie{c}
	page := e.do(t, "GET", "/apps/web", jar, nil, "")
	if page.code != 200 || !strings.Contains(page.body, "for its admins only") || strings.Contains(page.body, "db-password") || strings.Contains(page.body, "No secrets.") {
		t.Fatalf("page for a person who is not an admin: %d\n%s", page.code, page.body)
	}
	mark := url.Values{"csrf": {csrf}, "name": {"db-password"}, "mark": {"operator"}}
	if r := e.do(t, "POST", "/apps/web/secrets-access", jar, mark, publicURL); r.code != http.StatusForbidden || !strings.Contains(r.body, "for its admins only") {
		t.Fatalf("not an admin: %d %s", r.code, r.body)
	}
	if _, ok := e.fv.value(scopeKey("web")); ok {
		t.Fatal("a refused change was stored")
	}
	e.server.Admins = []string{"dev@example.com"}
	if page := e.do(t, "GET", "/apps/web", jar, nil, ""); !strings.Contains(page.body, `data-name="db-password"`) {
		t.Fatalf("page for an admin:\n%s", page.body)
	}
	if r := e.do(t, "POST", "/apps/web/secrets-access", jar, mark, publicURL); r.code != http.StatusSeeOther {
		t.Fatalf("admin: %d %s", r.code, r.body)
	}
}
