package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

const envApp = `{"tags":{"ManagedBy":"shipelle"},"properties":{"configuration":{"activeRevisionsMode":"Single","secrets":[{"name":"stale"}]},"template":{"containers":[{"name":"web","image":"reg/web:v1","env":[{"name":"MODE","value":"dev"},{"name":"DATABASE_URL","value":"plain"},{"name":"OLD","secretRef":"stale"}]}],"volumes":[{"name":"cache","storageType":"EmptyDir"}]}}}`

func TestSecretsDeployRollsRevisionWithEnv(t *testing.T) {
	t.Parallel()
	e, fa := newSyncAPI(t, "shipelle", envApp)
	e.fv.secrets["web--database-url"] = "postgres://p"
	code, body := e.call(t, "POST", "/v1/apps/web/secrets/deploy", e.is.sign("k1", claims(nil)), "")
	if code != 200 || !strings.Contains(body, `"revision":"web--d`) || !strings.Contains(body, `"vars":["A","B","DATABASE_URL"]`) {
		t.Fatalf("deploy: %d %s", code, body)
	}
	props := fa.patch(t)
	secrets := props["configuration"].(map[string]any)["secrets"].([]any)
	if len(secrets) != 3 || secrets[2].(map[string]any)["name"] != "database-url" || secrets[2].(map[string]any)["value"] != "postgres://p" {
		t.Fatalf("secrets: %v", secrets)
	}
	tmpl := props["template"].(map[string]any)
	env, _ := json.Marshal(tmpl["containers"].([]any)[0].(map[string]any)["env"])
	if string(env) != `[{"name":"MODE","value":"dev"},{"name":"A","secretRef":"a"},{"name":"B","secretRef":"b"},{"name":"DATABASE_URL","secretRef":"database-url"}]` {
		t.Fatalf("env: %s", env)
	}
	var res struct {
		Revision string `json:"revision"`
	}
	_ = json.Unmarshal([]byte(body), &res)
	if "web--"+tmpl["revisionSuffix"].(string) != res.Revision || len(tmpl["volumes"].([]any)) != 1 {
		t.Fatalf("template: %v", tmpl)
	}
	raw, _ := json.Marshal(tmpl)
	if strings.Contains(string(raw), "value-") || strings.Contains(string(raw), "postgres://p") || strings.Contains(body, "postgres://p") || strings.Contains(strings.Join(fa.bodies, ""), "value-other") {
		t.Fatalf("a value reaches the template or the response, or another app's secret was written: %s", raw)
	}
	if got := strings.Join(fa.calls, ","); got != "GET web,PATCH web,GET /subscriptions/sub/resourceGroups/rg/providers/Microsoft.App/jobs" {
		t.Fatalf("calls: %s", got)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, `"msg":"secrets.deploy","caller":"dev@example.com"`) || !strings.Contains(logs, `"names":["a","b","database-url"]`) || strings.Contains(logs, "postgres://p") || strings.Contains(logs, "value-") {
		t.Fatalf("audit:\n%s", logs)
	}
}

func TestSecretsDeployRefuses(t *testing.T) {
	t.Parallel()
	e, fa := newSyncAPI(t, "shipelle", envApp)
	tok := e.is.sign("k1", claims(nil))
	if code, body := e.call(t, "POST", "/v1/apps/shipelle/secrets/deploy", tok, ""); code != 409 || !strings.Contains(body, "shipelle server itself") {
		t.Errorf("self: %d %s", code, body)
	}
	if code, _ := e.call(t, "POST", "/v1/apps/web/secrets/deploy", e.is.sign("k1", claims(outsider)), ""); code != 403 {
		t.Errorf("outsider: %d", code)
	}
	if code, _ := e.call(t, "POST", "/v1/apps/web/secrets/deploy", "", ""); code != 401 {
		t.Errorf("anonymous: %d", code)
	}
	if len(fa.calls) != 0 {
		t.Fatalf("ARM called: %v", fa.calls)
	}
	if code, body := e.call(t, "POST", "/v1/apps/ghost/secrets/deploy", tok, ""); code != 404 || !strings.Contains(body, "not found in env dev") {
		t.Errorf("not deployed: %d %s", code, body)
	}
	tf, fa2 := newSyncAPI(t, "shipelle", `{"tags":{"ManagedBy":"Terraform"},"properties":{"template":{"containers":[{"name":"web"}]}}}`)
	if code, body := tf.call(t, "POST", "/v1/apps/web/secrets/deploy", tf.is.sign("k1", claims(nil)), ""); code != 409 || !strings.Contains(body, "managed by Terraform") {
		t.Errorf("terraform: %d %s", code, body)
	}
	if got := strings.Join(fa2.calls, ","); got != "GET web" {
		t.Fatalf("terraform app written: %s", got)
	}
}

func TestSecretsListShowsNamesAndDigests(t *testing.T) {
	t.Parallel()
	e := newAPI(t)
	e.fv.secrets["web--database-url"] = "postgres://p"
	e.fv.secrets["web--1x"] = "v"
	e.fv.secrets["api--other"] = "o"
	code, body := e.call(t, "GET", "/v1/apps/web/secrets", e.is.sign("k1", claims(nil)), "")
	sum := sha256.Sum256([]byte("postgres://p"))
	want := `{"digest":"` + hex.EncodeToString(sum[:])[:12] + `","env":"DATABASE_URL","name":"database-url","source":"app"}`
	if code != 200 || !strings.Contains(body, want) || !strings.Contains(body, `"names":["1x","database-url"]`) || !strings.Contains(body, `{"digest":"`) {
		t.Fatalf("list: %d %s", code, body)
	}
	if strings.Contains(body, "postgres://p") || strings.Contains(body, "other") || strings.Contains(e.logs.String(), "postgres://p") {
		t.Fatalf("a value or another app's secret listed: %s", body)
	}
	var res struct {
		Secrets []map[string]string `json:"secrets"`
	}
	_ = json.Unmarshal([]byte(body), &res)
	if len(res.Secrets) != 2 || res.Secrets[0]["name"] != "1x" || res.Secrets[0]["env"] != "" {
		t.Fatalf("secrets: %v", res.Secrets)
	}
}

func TestWithSecretEnv(t *testing.T) {
	t.Parallel()
	c := map[string]any{"env": []any{map[string]string{"name": "KEEP", "value": "1"}, map[string]any{"name": "X", "value": "plain"}, map[string]any{"name": "GONE", "secretRef": "gone"}}}
	withSecretEnv(c, []any{map[string]string{"name": "X", "secretRef": "x"}})
	env, _ := json.Marshal(c["env"])
	if string(env) != `[{"name":"KEEP","value":"1"},{"name":"X","secretRef":"x"}]` {
		t.Fatalf("env: %s", env)
	}
	empty := map[string]any{}
	withSecretEnv(empty, []any{})
	if env, _ := json.Marshal(empty["env"]); string(env) != "[]" {
		t.Fatalf("empty: %s", env)
	}
}

func TestSecretsDeployKeepsAppTags(t *testing.T) {
	t.Parallel()
	app := strings.Replace(envApp, `"tags":{"ManagedBy":"shipelle"}`, `"tags":{"ManagedBy":"shipelle","ShipelleTag.group":"acme"}`, 1)
	e, fa := newSyncAPI(t, "shipelle", app)
	code, body := e.call(t, "POST", "/v1/apps/web/secrets/deploy", e.is.sign("k1", claims(nil)), "")
	if code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	fa.patch(t)
	patched := 0
	for _, b := range fa.bodies {
		if b == "" {
			continue
		}
		var req map[string]any
		if err := json.Unmarshal([]byte(b), &req); err != nil {
			t.Fatal(err)
		}
		if _, ok := req["tags"]; ok {
			t.Fatalf("the secrets roll sends tags, which would replace the app's own: %s", b)
		}
		patched++
	}
	if patched != 1 {
		t.Fatalf("writes: %q", fa.bodies)
	}
}
