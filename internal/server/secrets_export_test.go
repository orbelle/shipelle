package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSecretsExport(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	e.fv.secrets["hello--database-url"] = "postgres://u:p@h/db"
	e.fv.secrets["hello--pem"] = "-----BEGIN-----\nline two\n-----END-----"
	e.fv.secrets["hello--"+authSecret] = "entra-sign-in-value"
	e.fv.secrets["global--log-level"] = "debug-global"
	e.fv.secrets["other--key"] = "other-app-value"
	code, body := e.call(t, "GET", "/v1/apps/hello/secrets-export", e.person(), "")
	if code != 200 {
		t.Fatalf("export: %d %s", code, body)
	}
	var res struct {
		App     string              `json:"app"`
		Secrets []map[string]string `json:"secrets"`
	}
	_ = json.Unmarshal([]byte(body), &res)
	got := map[string]string{}
	for _, s := range res.Secrets {
		got[s["name"]] = s["value"]
	}
	if res.App != "hello" || len(got) != 2 || got["database-url"] != "postgres://u:p@h/db" || got["pem"] != "-----BEGIN-----\nline two\n-----END-----" {
		t.Fatalf("app export: %s", body)
	}
	if res.Secrets[0]["env"] != "DATABASE_URL" {
		t.Fatalf("env name: %v", res.Secrets[0])
	}
	code, body = e.call(t, "GET", "/v1/secrets-export", e.person(), "")
	if code != 200 || !strings.Contains(body, `"app":"global"`) || !strings.Contains(body, `"value":"debug-global"`) || strings.Contains(body, "postgres://") {
		t.Fatalf("global export: %d %s", code, body)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, `"msg":"secrets.export","caller":"dev@example.com"`) || !strings.Contains(logs, `"names":["database-url","pem"]`) {
		t.Fatalf("audit:\n%s", logs)
	}
	for _, v := range []string{"postgres://", "line two", "debug-global", "entra-sign-in-value"} {
		if strings.Contains(logs, v) {
			t.Fatalf("a value was logged (%s):\n%s", v, logs)
		}
	}
	if code, _ := e.call(t, "GET", "/v1/apps/hello/secrets-export", e.is.sign("k1", claims(outsider)), ""); code != 403 {
		t.Fatalf("outsider: %d", code)
	}
	if code, _ := e.call(t, "GET", "/v1/apps/hello/secrets-export", "", ""); code != 401 {
		t.Fatalf("no sign-in: %d", code)
	}
}

func TestSecretsExportRefusesTokens(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	e.fv.secrets["hello--database-url"] = "postgres://u:p@h/db"
	deploy := e.create(t, "hello", "")["token"]
	secrets := e.create(t, "hello", `{"scope":"secrets"}`)["token"]
	for name, tok := range map[string]string{"deploy": deploy, "secrets": secrets} {
		for _, p := range []string{"/v1/apps/hello/secrets-export", "/v1/secrets-export"} {
			code, body := e.call(t, "GET", p, tok, "")
			if code != 403 || strings.Contains(body, "postgres://") {
				t.Errorf("%s token on %s: %d %s", name, p, code, body)
			}
		}
	}
}

func TestSecretsExportPolicy(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	e.fv.secrets["hello--database-url"] = "postgres://u:p@h/db"
	var asked []string
	e.s.ExportPolicy = func(_ context.Context, c Caller, scope string) error {
		asked = append(asked, c.Name+" "+scope)
		return &AuthError{Status: http.StatusForbidden, Reason: "export is off for this user"}
	}
	before := len(e.fv.tokens)
	for _, p := range []string{"/v1/apps/hello/secrets-export", "/v1/secrets-export"} {
		code, body := e.call(t, "GET", p, e.person(), "")
		if code != 403 || !strings.Contains(body, "export is off for this user") || strings.Contains(body, "postgres://") {
			t.Fatalf("%s: %d %s", p, code, body)
		}
	}
	if len(e.fv.tokens) != before {
		t.Fatalf("the vault was read before the policy refused: %d calls", len(e.fv.tokens)-before)
	}
	if strings.Join(asked, ",") != "dev@example.com hello,dev@example.com global" {
		t.Fatalf("policy asked: %v", asked)
	}
	if !strings.Contains(e.logs.String(), `"msg":"secrets.export refused"`) {
		t.Fatalf("refusal not logged:\n%s", e.logs.String())
	}
	e.s.ExportPolicy = nil
	if code, _ := e.call(t, "GET", "/v1/apps/hello/secrets-export", e.person(), ""); code != 200 {
		t.Fatalf("no policy: %d", code)
	}
}

func TestSecretsTokenPushes(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	created := e.create(t, "hello", `{"scope":"secrets","name":"infisical"}`)
	tok := created["token"]
	if created["scope"] != "secrets" || created["name"] != "infisical" {
		t.Fatalf("create: %v", created)
	}
	if code, body := e.call(t, "PUT", "/v1/apps/hello/secrets/api-key", tok, `{"value":"from-infisical"}`); code != 204 {
		t.Fatalf("set with the secrets token: %d %s", code, body)
	}
	if v, _ := e.fv.value("hello--api-key"); v != "from-infisical" {
		t.Fatalf("vault: %q", v)
	}
	if code, body := e.call(t, "GET", "/v1/apps/hello/secrets", tok, ""); code != 200 || strings.Contains(body, "from-infisical") {
		t.Fatalf("list with the secrets token: %d %s", code, body)
	}
	b, _ := json.Marshal(map[string]string{"config": helloTOML, "tag": "abc123", "source": "shipelle"})
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/v1/apps/hello/secrets/api-key", ""},
		{"GET", "/v1/apps/hello/secrets-export", ""},
		{"POST", "/v1/apps/hello/deploy", string(b)},
		{"POST", "/v1/registry/token?app=hello", ""},
		{"PUT", "/v1/secrets/api-key", `{"value":"x"}`},
		{"PUT", "/v1/apps/other/secrets/api-key", `{"value":"x"}`},
	} {
		code, body := e.call(t, c.method, c.path, tok, c.body)
		if code != 403 || strings.Contains(body, "from-infisical") {
			t.Errorf("secrets token %s %s: %d %s", c.method, c.path, code, body)
		}
	}
	if code, body := e.call(t, "DELETE", "/v1/apps/hello/secrets/api-key", tok, ""); code != 204 {
		t.Fatalf("unset with the secrets token: %d %s", code, body)
	}
	deploy := e.create(t, "hello", "")["token"]
	if code, body := e.call(t, "PUT", "/v1/apps/hello/secrets/api-key", deploy, `{"value":"x"}`); code != 403 {
		t.Fatalf("deploy token set a secret: %d %s", code, body)
	}
	_, list := e.call(t, "GET", "/v1/apps/hello/tokens", e.person(), "")
	if !strings.Contains(list, `"scope":"secrets"`) || !strings.Contains(list, `"scope":"deploy"`) {
		t.Fatalf("list scopes: %s", list)
	}
	if !strings.Contains(e.logs.String(), `"scope":"secrets"`) {
		t.Fatalf("token.create audit has no scope:\n%s", e.logs.String())
	}
}

func TestTokenScopeRefusedWhenUnknown(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	if code, body := e.call(t, "POST", "/v1/apps/hello/tokens", e.person(), `{"scope":"admin"}`); code != 400 {
		t.Fatalf("unknown scope: %d %s", code, body)
	}
}

func TestTokenWithoutScopeIsDeploy(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	id, raw := newDeployToken()
	old, _ := json.Marshal(map[string]string{"hash": hashDeployToken(raw), "app": "hello", "name": "ci", "created_by": "dev@example.com", "created": regNow.Format(time.RFC3339), "expires": regNow.Add(DefaultTokenTTL).Format(time.RFC3339)})
	e.fv.secrets[TokenVaultPrefix+id] = string(old)
	if code, _ := e.call(t, "GET", "/v1/apps/hello", raw, ""); code == 401 || code == 403 {
		t.Fatalf("an existing token lost its deploy scope: %d", code)
	}
	if code, _ := e.call(t, "PUT", "/v1/apps/hello/secrets/api-key", raw, `{"value":"x"}`); code != 403 {
		t.Fatalf("an existing token gained the secrets scope: %d", code)
	}
}
