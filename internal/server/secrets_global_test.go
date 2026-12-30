package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/azfake"
)

func digestOf(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])[:12]
}

func TestGlobalSecretRoutes(t *testing.T) {
	t.Parallel()
	e := newAPI(t)
	tok := e.is.sign("k1", claims(nil))
	if code, body := e.call(t, "PUT", "/v1/secrets/log-level", tok, `{"value":"debug"}`); code != 204 {
		t.Fatalf("set: %d %s", code, body)
	}
	if v, ok := e.fv.value("global--log-level"); !ok || v != "debug" {
		t.Fatalf("vault: %q %v", v, ok)
	}
	code, body := e.call(t, "GET", "/v1/secrets", tok, "")
	if code != 200 || !strings.Contains(body, `{"digest":"`+digestOf("debug")+`","env":"LOG_LEVEL","name":"log-level","source":"global"}`) || !strings.Contains(body, `"app":"global"`) {
		t.Fatalf("list: %d %s", code, body)
	}
	if code, body := e.call(t, "GET", "/v1/secrets/log-level", tok, ""); code != 200 || !strings.Contains(body, `"value":"debug"`) {
		t.Fatalf("get: %d %s", code, body)
	}
	if code, _ := e.call(t, "PUT", "/v1/secrets/log-level", e.is.sign("k1", claims(outsider)), `{"value":"x"}`); code != 403 {
		t.Fatalf("outsider set: %d", code)
	}
	if code, _ := e.call(t, "PUT", "/v1/secrets/Bad_Name", tok, `{"value":"x"}`); code != 400 {
		t.Fatalf("bad name: %d", code)
	}
	for _, p := range []string{"/v1/apps/global/secrets", "/v1/apps/global/secrets/log-level"} {
		if code, _ := e.call(t, "GET", p, tok, ""); code != 400 {
			t.Fatalf("%s: %d", p, code)
		}
	}
	if code, body := e.call(t, "DELETE", "/v1/secrets/log-level", tok, ""); code != 204 {
		t.Fatalf("unset: %d %s", code, body)
	}
	if _, ok := e.fv.value("global--log-level"); ok {
		t.Fatal("unset left the global secret")
	}
	if strings.Contains(e.logs.String(), "debug\"") {
		t.Fatalf("a value was logged:\n%s", e.logs.String())
	}
}

func TestAppListShowsGlobals(t *testing.T) {
	t.Parallel()
	e := newAPI(t)
	e.fv.secrets["global--database-url"] = "global-db"
	e.fv.secrets["global--log-level"] = "info"
	e.fv.secrets["web--database-url"] = "app-db"
	code, body := e.call(t, "GET", "/v1/apps/web/secrets", e.is.sign("k1", claims(nil)), "")
	if code != 200 || !strings.Contains(body, `"names":["database-url"]`) {
		t.Fatalf("list: %d %s", code, body)
	}
	var res struct {
		Secrets []map[string]string `json:"secrets"`
	}
	_ = json.Unmarshal([]byte(body), &res)
	if len(res.Secrets) != 2 || res.Secrets[0]["name"] != "database-url" || res.Secrets[0]["source"] != "app" || res.Secrets[0]["digest"] != digestOf("app-db") || res.Secrets[1]["name"] != "log-level" || res.Secrets[1]["source"] != "global" {
		t.Fatalf("secrets: %v", res.Secrets)
	}
}

func TestDeployGivesGlobalsAppWins(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	e.fv.secrets["global--greeting"] = "global-greeting"
	e.fv.secrets["global--log-level"] = "info"
	e.fv.secrets["web--log-level"] = "other-app"
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v1")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, put := onlyWrite(t, az)
	props := put["properties"].(map[string]any)
	got := map[string]string{}
	for _, s := range props["configuration"].(map[string]any)["secrets"].([]any) {
		m := s.(map[string]any)
		got[m["name"].(string)], _ = m["value"].(string)
	}
	if got["greeting"] != "hi there" || got["log-level"] != "info" || got["other"] != "not-declared" || len(got) != 3 {
		t.Fatalf("secrets: %v", got)
	}
	env, _ := json.Marshal(props["template"].(map[string]any)["containers"].([]any)[0].(map[string]any)["env"])
	if !strings.Contains(string(env), `{"name":"LOG_LEVEL","secretRef":"log-level"}`) || !strings.Contains(string(env), `{"name":"GREETING","secretRef":"greeting"}`) {
		t.Fatalf("env: %s", env)
	}
}

func TestDeployGlobalSecretsRollsEveryApp(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	e.fv.secrets["global--log-level"] = "info"
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = `{"value":[
		{"name":"web","tags":{"ManagedBy":"shipelle"}},
		{"name":"hello","tags":{"ManagedBy":"shipelle"}},
		{"name":"shipelle","tags":{"ManagedBy":"shipelle"}},
		{"name":"legacy","tags":{"ManagedBy":"terraform"}},
		{"name":"broken","tags":{"ManagedBy":"shipelle"}}]}`
	app := func(name string) string {
		return `{"name":"` + name + `","tags":{"ManagedBy":"shipelle"},"properties":{"configuration":{"activeRevisionsMode":"Single"},"template":{"containers":[{"name":"` + name + `","image":"x","env":[{"name":"MODE","value":"dev"}]}]}}}`
	}
	az.ARM[appsPath+"web"] = app("web")
	az.ARM[appsPath+"hello"] = app("hello")
	az.ARM[appsPath+"broken"] = `{"name":"broken","tags":{"ManagedBy":"shipelle"},"properties":{"template":{"containers":[]}}}`
	code, body := e.call(t, "POST", "/v1/secrets/deploy", e.is.sign("k1", claims(nil)), "")
	if code != 200 || !strings.Contains(body, `"failed":1`) || !strings.Contains(body, `{"app":"broken","error":"app broken has no containers"}`) || !strings.Contains(body, `{"app":"hello","revision":"hello--d`) || !strings.Contains(body, `{"app":"web","revision":"web--d`) {
		t.Fatalf("deploy: %d %s", code, body)
	}
	patched := map[string]bool{}
	for _, w := range az.Writes() {
		if w.Method != "PATCH" {
			t.Fatalf("unexpected write %s %s", w.Method, w.Path)
		}
		name := strings.TrimPrefix(w.Path, appsPath)
		patched[name] = true
		if !strings.Contains(w.Body, `{"name":"LOG_LEVEL","secretRef":"log-level"}`) || !strings.Contains(w.Body, `"revisionSuffix":"d`) {
			t.Fatalf("%s patch: %s", name, w.Body)
		}
	}
	if len(patched) != 2 || !patched["web"] || !patched["hello"] {
		t.Fatalf("patched %v", patched)
	}
	if code, _ := e.call(t, "POST", "/v1/secrets/deploy", e.is.sign("k1", claims(outsider)), ""); code != 403 {
		t.Fatalf("outsider: %d", code)
	}
}
