package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/front"
)

const testAgentKey = "6d1f0c2b9a8e7d6c5b4a39281706f5e4d3c2b1a09f8e7d6c5b4a392817060504"

func bearer(v string) http.Header {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+v)
	return h
}

func marked(h http.Header) http.Header {
	h.Set(ClientHeader, "v1.0.0")
	return h
}

func agentDashboard(t *testing.T, value string) *dashEnv {
	t.Helper()
	e := newDashboard(t)
	if value != "" {
		e.fv.secrets["shipelle--agent-key"] = value
	}
	e.server.Auth = NewAuthenticator(e.cfg, e.ak.client())
	e.restart(t)
	return e
}

func TestAgentKeyLoadsTheAppsList(t *testing.T) {
	t.Parallel()
	e := agentDashboard(t, testAgentKey)
	if !e.ui.Front.AgentKey.On() || e.ui.AgentKeyNote != "" {
		t.Fatalf("agent key not on: %q", e.ui.AgentKeyNote)
	}
	r := e.doHeaders(t, "GET", "/", nil, nil, bearer(testAgentKey))
	if r.code != http.StatusOK || !strings.Contains(r.body, `data-testid="app-row"`) || !strings.Contains(r.body, "agent (read-only key)") {
		t.Fatalf("apps list with the key: %d %s", r.code, r.body)
	}
	if len(r.cookies) != 0 {
		t.Fatalf("the key wrote cookies: %v", r.cookies)
	}
	for _, p := range []string{"/apps/web", "/install"} {
		if r := e.doHeaders(t, "GET", p, nil, nil, bearer(testAgentKey)); r.code != http.StatusOK || len(r.cookies) != 0 {
			t.Errorf("%s with the key: %d", p, r.code)
		}
	}
	if !strings.Contains(e.logs.String(), `"msg":"dashboard.agent admitted","method":"GET","path":"/"`) {
		t.Fatalf("admission not logged: %s", e.logs.String())
	}
}

func TestAgentKeyOffWhenShortOrMissing(t *testing.T) {
	t.Parallel()
	short := testAgentKey[:front.AgentKeyMinLength-1]
	for name, value := range map[string]string{"missing": "", "short": short, "blank": "                                        "} {
		t.Run(name, func(t *testing.T) {
			e := agentDashboard(t, value)
			if e.ui.Front.AgentKey.On() || e.ui.AgentKeyNote == "" {
				t.Fatalf("agent key on with %s value", name)
			}
			for _, try := range []string{testAgentKey, short, ""} {
				r := e.doHeaders(t, "GET", "/", nil, nil, bearer(try))
				if r.code != http.StatusUnauthorized || strings.Contains(r.body, `data-testid="app-row"`) {
					t.Fatalf("key off, %q admitted: %d", try, r.code)
				}
			}
		})
	}
	v := Vault{URL: "https://kv", Tokens: staticTokens("t")}
	if _, note := LoadAgentKey(context.Background(), v, "", ""); !strings.Contains(note, "CONTAINER_APP_NAME") {
		t.Fatalf("no self: %q", note)
	}
	if _, note := LoadAgentKey(context.Background(), v, "shipelle", "Bad_Name"); !strings.Contains(note, "SHIPELLE_SERVER_AGENT_KEY_NAME") {
		t.Fatalf("bad name: %q", note)
	}
}

func TestAgentKeyWrongIsRefused(t *testing.T) {
	t.Parallel()
	e := agentDashboard(t, testAgentKey)
	if r := e.do(t, "GET", "/", nil, nil, ""); r.code != http.StatusOK || strings.Contains(r.body, `data-testid="app-row"`) {
		t.Fatalf("no key: %d, want the sign-in page", r.code)
	}
	c, _ := e.session(t)
	wrong := strings.Repeat("0", 64)
	for _, jar := range [][]*http.Cookie{nil, {c}} {
		for _, p := range []string{"/", "/apps/web", "/install"} {
			r := e.doHeaders(t, "GET", p, jar, nil, bearer(wrong))
			if r.code != http.StatusUnauthorized || strings.Contains(r.body, `data-testid="app-row"`) || strings.Contains(r.body, "web--r2") {
				t.Errorf("%s with a wrong key (cookie %v): %d", p, jar != nil, r.code)
			}
		}
	}
	if r := e.do(t, "GET", "/", []*http.Cookie{c}, nil, ""); r.code != http.StatusOK || !strings.Contains(r.body, `data-testid="app-row"`) {
		t.Fatalf("a person's session no longer loads the apps list: %d", r.code)
	}
}

func TestAgentKeyRefusesEveryWrite(t *testing.T) {
	t.Parallel()
	e := agentDashboard(t, testAgentKey)
	c, csrf := e.session(t)
	h := bearer(testAgentKey)
	h.Set("Origin", publicURL)
	for _, jar := range [][]*http.Cookie{nil, {c}} {
		for _, p := range []struct {
			path string
			form url.Values
		}{
			{"/apps/web/scale", url.Values{"csrf": {csrf}, "min": {"1"}, "max": {"3"}}},
			{"/apps/web/restart", url.Values{"csrf": {csrf}, "confirm": {"web"}}},
			{"/apps/web/stop", url.Values{"csrf": {csrf}, "confirm": {"web"}}},
			{"/apps/web/start", url.Values{"csrf": {csrf}}},
			{"/apps/web/destroy", url.Values{"csrf": {csrf}, "confirm": {"web"}}},
			{"/logout", url.Values{"csrf": {csrf}}},
		} {
			if r := e.doHeaders(t, "POST", p.path, jar, p.form, h); r.code != http.StatusForbidden || !strings.Contains(r.body, "read-only") {
				t.Errorf("POST %s with the key (cookie %v): %d", p.path, jar != nil, r.code)
			}
		}
	}
	if w := e.armWrites(); len(w) != 0 {
		t.Fatalf("the key reached ARM: %v", w)
	}
	for _, a := range []string{"app.scale", "app.restart", "app.stop", "app.start", "app.destroy", "dashboard.signout"} {
		if strings.Contains(e.logs.String(), `"msg":"`+a+`"`) {
			t.Errorf("%s ran under the key", a)
		}
	}
	if len(e.ak.logouts) != 0 {
		t.Fatal("sign-out reached Clerk under the key")
	}
}

func TestAgentKeyRefusedByTheAPI(t *testing.T) {
	t.Parallel()
	e := agentDashboard(t, testAgentKey)
	for _, rt := range []struct{ method, path string }{
		{"GET", "/v1/me"},
		{"GET", "/v1/apps"},
		{"GET", "/v1/apps/web"},
		{"GET", "/v1/apps/web/secrets"},
		{"GET", "/v1/apps/web/secrets/db-password"},
		{"PUT", "/v1/apps/web/secrets/db-password"},
		{"GET", "/v1/secrets"},
		{"POST", "/v1/apps/web/deploy"},
		{"POST", "/v1/apps/web/restart"},
		{"POST", "/v1/apps/web/tokens"},
		{"DELETE", "/v1/apps/web"},
	} {
		if r := e.doHeaders(t, rt.method, rt.path, nil, nil, marked(bearer(testAgentKey))); r.code != http.StatusUnauthorized || strings.Contains(r.body, "s3cret-value") {
			t.Errorf("%s %s with the key: %d %s", rt.method, rt.path, r.code, r.body)
		}
	}
	if w := e.armWrites(); len(w) != 0 {
		t.Fatalf("the key reached ARM: %v", w)
	}
}

func TestAgentKeyAppPageShowsSecretsTableReadOnly(t *testing.T) {
	t.Parallel()
	e := agentDashboard(t, testAgentKey)
	r := e.doHeaders(t, "GET", "/apps/web", nil, nil, bearer(testAgentKey))
	if r.code != http.StatusOK || !strings.Contains(r.body, "web--r2") {
		t.Fatalf("app page with the key: %d %s", r.code, r.body)
	}
	for _, s := range []string{`<table class="access" data-testid="secrets">`, `<th>Key</th><th>Setting</th>`, `<tr data-testid="secret" data-name="db-password">`, `<span data-testid="secret-setting-text">Inherited (all)</span>`, `data-testid="access-default-text"`} {
		if !strings.Contains(r.body, s) {
			t.Fatalf("app page with the key lacks %s:\n%s", s, r.body)
		}
	}
	for _, s := range []string{"s3cret-value", "secrets-access", `data-testid="secret-setting"`, `data-testid="access-default"`, "secrets-hidden"} {
		if strings.Contains(r.body, s) {
			t.Fatalf("app page with the key shows %s:\n%s", s, r.body)
		}
	}
	if _, err := e.server.changeAccess(context.Background(), Caller{Name: "dev@example.com", OID: "u1"}, "web", AccessChange{OperatorOnly: []string{"db-password"}}); err != nil {
		t.Fatal(err)
	}
	r = e.doHeaders(t, "GET", "/apps/web", nil, nil, bearer(testAgentKey))
	if !strings.Contains(r.body, `<span data-testid="secret-setting-text">Operator only</span>`) || !strings.Contains(r.body, `data-testid="operator-only"`) || strings.Contains(r.body, "s3cret-value") {
		t.Fatalf("an operator-only key with the key:\n%s", r.body)
	}
	c, _ := e.session(t)
	if p := e.do(t, "GET", "/apps/web", []*http.Cookie{c}, nil, ""); !strings.Contains(p.body, `data-testid="secret-setting"`) || strings.Contains(p.body, "secret-setting-text") {
		t.Fatal("a person no longer gets the table's controls")
	}
	if !strings.Contains(e.logs.String(), `"msg":"app.status","caller":"agent (read-only key)"`) {
		t.Fatalf("the agent's app page is not audited as the agent:\n%s", e.logs.String())
	}
}

func TestAgentKeySettingsReadOnly(t *testing.T) {
	t.Parallel()
	e := agentDashboard(t, testAgentKey)
	e.fv.secrets["global--shared-token"] = "gl0bal-value"
	r := e.doHeaders(t, "GET", "/settings", nil, nil, bearer(testAgentKey))
	if r.code != http.StatusOK {
		t.Fatalf("settings with the key: %d %s", r.code, r.body)
	}
	for _, s := range []string{`data-testid="effective-value"`, `data-testid="settings-readonly"`, `data-testid="company-readonly"`, `data-testid="global-access"`, `<tr data-testid="secret" data-name="shared-token">`, `data-testid="secret-setting-text"`} {
		if !strings.Contains(r.body, s) {
			t.Fatalf("settings with the key lacks %s:\n%s", s, r.body)
		}
	}
	for _, s := range []string{"gl0bal-value", "<form method=\"post\" action=\"/settings", "Your setting", `data-testid="user-setting"`} {
		if strings.Contains(r.body, s) {
			t.Fatalf("settings with the key shows %s:\n%s", s, r.body)
		}
	}
	if r := e.doHeaders(t, "POST", "/settings/global-access", nil, url.Values{"default": {"operator"}}, bearer(testAgentKey)); r.code != http.StatusForbidden {
		t.Fatalf("the key changed a setting: %d", r.code)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, `"msg":"dashboard.agent admitted","method":"GET","path":"/settings"`) || !strings.Contains(logs, `"msg":"settings.view","caller":"agent (read-only key)"`) {
		t.Fatalf("settings view not audited as the agent:\n%s", logs)
	}
}

func TestAgentKeyIsNeverLogged(t *testing.T) {
	t.Parallel()
	e := agentDashboard(t, testAgentKey)
	h := bearer(testAgentKey)
	h.Set("Origin", publicURL)
	e.doHeaders(t, "GET", "/", nil, nil, h)
	e.doHeaders(t, "GET", "/apps/web", nil, nil, h)
	e.doHeaders(t, "POST", "/apps/web/restart", nil, url.Values{"confirm": {"web"}}, h)
	e.doHeaders(t, "GET", "/v1/apps", nil, nil, h)
	e.doHeaders(t, "GET", "/", nil, nil, bearer(testAgentKey+"x"))
	sum := sha256.Sum256([]byte(testAgentKey))
	logs := e.logs.String()
	for _, secret := range []string{testAgentKey, testAgentKey[:16], hex.EncodeToString(sum[:]), hex.EncodeToString(sum[:])[:16]} {
		if strings.Contains(logs, secret) {
			t.Fatalf("the log holds the key or its digest: %s", logs)
		}
	}
	for _, want := range []string{"dashboard.agent admitted", "dashboard.agent refused"} {
		if !strings.Contains(logs, want) {
			t.Errorf("log lacks %s", want)
		}
	}
}

func TestConfigAgentKeyName(t *testing.T) {
	t.Parallel()
	vars := map[string]string{"SHIPELLE_SERVER_VAULT_URL": "https://kv", "SHIPELLE_SERVER_ENV": "dev", "AZURE_CLIENT_ID": "mi",
		"SHIPELLE_SERVER_SUBSCRIPTION": "s", "SHIPELLE_SERVER_RESOURCE_GROUP": "rg", "SHIPELLE_SERVER_PUBLIC_URL": "https://shipelle.example.com", "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN": testDomain, "SHIPELLE_SERVER_REGISTRY": testRegistry, "SHIPELLE_SERVER_STORAGE_ACCOUNT": testStorageAccount, "SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX": testAudiencePrefix}
	c, err := ConfigFromEnv(func(k string) string { return vars[k] })
	if err != nil || c.AgentKeyName != DefaultAgentKeyName {
		t.Fatalf("default: %q %v", c.AgentKeyName, err)
	}
	vars["SHIPELLE_SERVER_AGENT_KEY_NAME"] = " other-key "
	if c, _ := ConfigFromEnv(func(k string) string { return vars[k] }); c.AgentKeyName != "other-key" {
		t.Fatalf("override: %q", c.AgentKeyName)
	}
}
