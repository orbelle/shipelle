package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

func (e *apiEnv) callAgent(t *testing.T, method, path, tok, body, agent string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set(ClientHeader, "v1.0.0")
	if agent != "" {
		req.Header.Set(AgentHeader, agent)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	return resp.StatusCode, b.String()
}

func settingsEnv(t *testing.T) *tokenEnv {
	e := newTokenAPI(t)
	e.fv.secrets["hello--database-url"] = "postgres://u:p@h/db"
	e.fv.secrets["hello--billing-key"] = "sk-live-value"
	e.fv.secrets["global--log-level"] = "debug-global"
	e.s.Admins = []string{"admin@example.com"}
	return e
}

func (e *tokenEnv) admin() string {
	return e.is.sign("k1", claims(func(c jwt.MapClaims) { c["email"] = "admin@example.com"; c["sub"] = "oid-admin" }))
}

func TestAgentHeaderSanitised(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"": "", "  ": "", "claude-code": "claude-code", "Cursor": "cursor", "bad tool!": "agent", strings.Repeat("a", 60): "agent"} {
		if got := agentTool(in); got != want {
			t.Errorf("agentTool(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAgentAllowedByDefault(t *testing.T) {
	t.Parallel()
	e := settingsEnv(t)
	code, body := e.callAgent(t, "GET", "/v1/apps/hello/secrets/database-url", e.person(), "", "claude-code")
	if code != 200 || !strings.Contains(body, "postgres://") {
		t.Fatalf("agent get, default allow: %d %s", code, body)
	}
	if !strings.Contains(e.logs.String(), `"agent":"claude-code"`) {
		t.Fatalf("the read does not name the agent:\n%s", e.logs.String())
	}
}

func TestUserDenyRefusesAgentNotPerson(t *testing.T) {
	t.Parallel()
	e := settingsEnv(t)
	if _, err := e.s.changeUserSetting(t.Context(), Caller{Name: "dev@example.com", OID: "oid-dev"}, Deny); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/v1/apps/hello/secrets/database-url", "/v1/apps/hello/secrets-export", "/v1/secrets-export"} {
		code, body := e.callAgent(t, "GET", p, e.person(), "", "claude-code")
		if code != 403 || !strings.Contains(body, "your setting denies agents") || strings.Contains(body, "postgres://") || strings.Contains(body, "debug-global") {
			t.Fatalf("agent %s under the user's deny: %d %s", p, code, body)
		}
		if code, _ := e.callAgent(t, "GET", p, e.person(), "", ""); code != 200 {
			t.Fatalf("person %s under the user's deny: %d", p, code)
		}
	}
	if !strings.Contains(e.logs.String(), `"msg":"settings.change"`) || !strings.Contains(e.logs.String(), `"setting":"user.agents"`) {
		t.Fatalf("the change is not logged:\n%s", e.logs.String())
	}
}

func TestUserAllowOverridesCompanyDefaultButNotDenyAll(t *testing.T) {
	t.Parallel()
	e := settingsEnv(t)
	adminCaller := Caller{Name: "admin@example.com", OID: "oid-admin"}
	if _, err := e.s.changeCompanySetting(t.Context(), adminCaller, Deny, nil); err != nil {
		t.Fatal(err)
	}
	code, body := e.callAgent(t, "GET", "/v1/apps/hello/secrets/database-url", e.person(), "", "cursor")
	if code != 403 || !strings.Contains(body, "the company default denies agents") {
		t.Fatalf("company default deny: %d %s", code, body)
	}
	if _, err := e.s.changeUserSetting(t.Context(), Caller{Name: "dev@example.com", OID: "oid-dev"}, Allow); err != nil {
		t.Fatal(err)
	}
	if code, body := e.callAgent(t, "GET", "/v1/apps/hello/secrets/database-url", e.person(), "", "cursor"); code != 200 {
		t.Fatalf("user allow over the company default: %d %s", code, body)
	}
	yes := true
	if _, err := e.s.changeCompanySetting(t.Context(), adminCaller, "", &yes); err != nil {
		t.Fatal(err)
	}
	code, body = e.callAgent(t, "GET", "/v1/apps/hello/secrets/database-url", e.person(), "", "cursor")
	if code != 403 || !strings.Contains(body, "the company setting (deny for every user)") {
		t.Fatalf("deny all over the user's allow: %d %s", code, body)
	}
}

func TestCompanySettingAdminsOnly(t *testing.T) {
	t.Parallel()
	e := settingsEnv(t)
	_, err := e.s.changeCompanySetting(t.Context(), Caller{Name: "dev@example.com", OID: "oid-dev"}, Deny, nil)
	if err == nil || !strings.Contains(err.Error(), "only an admin") {
		t.Fatalf("a non-admin changed the company setting: %v", err)
	}
	c, err := e.s.companySetting(t.Context())
	if err != nil || c.Default != Allow {
		t.Fatalf("company setting after a refused change: %+v %v", c, err)
	}
	code, body := e.call(t, "GET", "/v1/settings", e.admin(), "")
	var v struct {
		Admin     bool              `json:"admin"`
		Effective map[string]string `json:"effective"`
	}
	_ = json.Unmarshal([]byte(body), &v)
	if code != 200 || !v.Admin || v.Effective["agents"] != Allow || v.Effective["by"] != "the company default" {
		t.Fatalf("settings view: %d %s", code, body)
	}
}

func TestOperatorOnlyKeys(t *testing.T) {
	t.Parallel()
	e := settingsEnv(t)
	code, body := e.callAgent(t, "PUT", "/v1/apps/hello/secrets-access", e.person(), `{"operator_only":["billing-key"]}`, "claude-code")
	if code != 200 || !strings.Contains(body, `"operator_only":["billing-key"]`) {
		t.Fatalf("an agent marks a key operator only: %d %s", code, body)
	}
	code, body = e.callAgent(t, "GET", "/v1/apps/hello/secrets/billing-key", e.person(), "", "claude-code")
	if code != 403 || !strings.Contains(body, "operator only") || strings.Contains(body, "sk-live") {
		t.Fatalf("agent get of an operator-only key: %d %s", code, body)
	}
	if code, body := e.callAgent(t, "GET", "/v1/apps/hello/secrets/billing-key", e.person(), "", ""); code != 200 || !strings.Contains(body, "sk-live-value") {
		t.Fatalf("person get of an operator-only key: %d %s", code, body)
	}
	code, body = e.callAgent(t, "GET", "/v1/apps/hello/secrets-export", e.person(), "", "claude-code")
	if code != 200 || strings.Contains(body, "sk-live") || !strings.Contains(body, "postgres://") || !strings.Contains(body, `"withheld":["billing-key"]`) {
		t.Fatalf("agent export: %d %s", code, body)
	}
	if code, body := e.callAgent(t, "GET", "/v1/apps/hello/secrets-export", e.person(), "", ""); code != 200 || !strings.Contains(body, "sk-live-value") || !strings.Contains(body, `"withheld":[]`) {
		t.Fatalf("person export: %d %s", code, body)
	}
	code, body = e.call(t, "GET", "/v1/apps/hello/secrets", e.person(), "")
	if code != 200 || !strings.Contains(body, `"operator_only":"true"`) || strings.Count(body, "operator_only") != 1 {
		t.Fatalf("list marks: %d %s", code, body)
	}
	for _, ch := range []string{`{"all":["billing-key"]}`, `{"default":"all"}`} {
		if code, body := e.callAgent(t, "PUT", "/v1/apps/hello/secrets-access", e.person(), ch, "claude-code"); code != 403 || !strings.Contains(body, "a person does that") {
			t.Fatalf("an agent loosens with %s: %d %s", ch, code, body)
		}
	}
	if code, body := e.call(t, "PUT", "/v1/apps/hello/secrets-access", e.person(), `{"all":["billing-key"]}`); code != 200 || strings.Contains(body, "billing-key") {
		t.Fatalf("a person opens the key again: %d %s", code, body)
	}
	if code, _ := e.callAgent(t, "GET", "/v1/apps/hello/secrets/billing-key", e.person(), "", "claude-code"); code != 200 {
		t.Fatalf("agent get after the person opened it: %d", code)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, `"msg":"secrets.access"`) || !strings.Contains(logs, `"msg":"secret.read refused"`) {
		t.Fatalf("audit:\n%s", logs)
	}
	for _, v := range []string{"sk-live-value", "postgres://u:p"} {
		if strings.Contains(logs, v) {
			t.Fatalf("a value was logged (%s)", v)
		}
	}
}

func TestScopeDefaultOperator(t *testing.T) {
	t.Parallel()
	e := settingsEnv(t)
	if code, body := e.call(t, "PUT", "/v1/secrets-access", e.person(), `{"default":"operator"}`); code != 200 || !strings.Contains(body, `"default":"operator"`) {
		t.Fatalf("global default operator: %d %s", code, body)
	}
	if code, _ := e.callAgent(t, "GET", "/v1/secrets/log-level", e.person(), "", "gemini"); code != 403 {
		t.Fatalf("agent get of a global key under default operator: %d", code)
	}
	code, body := e.callAgent(t, "GET", "/v1/secrets-export", e.person(), "", "gemini")
	if code != 200 || strings.Contains(body, "debug-global") || !strings.Contains(body, `"withheld":["log-level"]`) {
		t.Fatalf("agent global export: %d %s", code, body)
	}
	if code, _ := e.callAgent(t, "GET", "/v1/apps/hello/secrets/database-url", e.person(), "", "gemini"); code != 200 {
		t.Fatalf("an app key is unaffected by the global default: %d", code)
	}
	if code, body := e.call(t, "PUT", "/v1/apps/hello/secrets-access", e.person(), `{"default":"nobody"}`); code != 400 {
		t.Fatalf("bad default: %d %s", code, body)
	}
}

func TestSecretsTokenMarksButNeverOpens(t *testing.T) {
	t.Parallel()
	e := settingsEnv(t)
	tok := e.create(t, "hello", `{"scope":"secrets"}`)["token"]
	if code, body := e.call(t, "PUT", "/v1/apps/hello/secrets-access", tok, `{"operator_only":["billing-key"]}`); code != 200 {
		t.Fatalf("secrets token marks: %d %s", code, body)
	}
	if code, _ := e.call(t, "PUT", "/v1/apps/hello/secrets-access", tok, `{"all":["billing-key"]}`); code != 403 {
		t.Fatalf("secrets token opens: %d", code)
	}
	if code, _ := e.call(t, "PUT", "/v1/secrets-access", tok, `{"operator_only":["log-level"]}`); code != 403 {
		t.Fatalf("secrets token on the global scope: %d", code)
	}
}

func TestUnsetAndDestroyDropMarks(t *testing.T) {
	t.Parallel()
	e := settingsEnv(t)
	if code, body := e.call(t, "PUT", "/v1/apps/hello/secrets-access", e.person(), `{"operator_only":["billing-key","database-url"]}`); code != 200 {
		t.Fatalf("mark: %d %s", code, body)
	}
	if code, body := e.call(t, "DELETE", "/v1/apps/hello/secrets/billing-key?stage=true", e.person(), ""); code != 204 && code != 200 {
		t.Fatalf("unset: %d %s", code, body)
	}
	a, err := e.s.scopeAccess(t.Context(), "hello")
	if err != nil || strings.Join(a.OperatorOnly, ",") != "database-url" {
		t.Fatalf("after unset: %+v %v", a, err)
	}
	e.s.dropScopeAccess(t.Context(), "hello")
	if _, ok := e.fv.secrets[scopeKey("hello")]; ok {
		t.Fatal("the scope's access survived its drop")
	}
}

func TestParseAdmins(t *testing.T) {
	t.Parallel()
	got := ParseAdmins(" A@example.com, b@example.com;a@example.com\nnot-an-email ")
	if strings.Join(got, ",") != "a@example.com,b@example.com" {
		t.Fatalf("admins: %v", got)
	}
}
