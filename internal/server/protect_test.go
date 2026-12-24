package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/azfake"
)

const helloDef = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"properties":{"configuration":{"activeRevisionsMode":"Single"},"template":{"containers":[{"name":"hello","image":"x"}]}}}`

func TestProtectedAppsRefuseEveryChange(t *testing.T) {
	defs := map[string]string{
		"guarded": `{"name":"guarded","tags":{"ManagedBy":"shipelle","Protected":"True"},"properties":{"configuration":{},"template":{"containers":[{"name":"guarded","image":"x"}]}}}`,
		"infra":   `{"name":"infra","tags":{"ManagedBy":"terraform"},"properties":{"configuration":{},"template":{"containers":[{"name":"infra","image":"x"}]}}}`,
	}
	by := map[string]string{"guarded": "tag Protected=true", "infra": "managed by Terraform, tag ManagedBy=terraform", "shipelle": "the shipelle server itself"}
	for _, app := range []string{"guarded", "infra", "shipelle"} {
		e, az := newDeployAPI(t, "shipelle")
		for name, def := range defs {
			az.ARM[appsPath+name] = def
		}
		tok := e.is.sign("k1", claims(func(c jwt.MapClaims) { c["email"] = "admin@example.com" }))
		toml := strings.Replace(helloTOML, `name = "hello"`, `name = "`+app+`"`, 1)
		verbs := []struct{ method, path, body string }{
			{"DELETE", "/v1/apps/" + app, `{"confirm":"` + app + `"}`},
			{"POST", "/v1/apps/" + app + "/stop", ""},
			{"POST", "/v1/apps/" + app + "/scale", `{"min":0,"max":1}`},
			{"POST", "/v1/apps/" + app + "/deploy", deployBody(toml, "v1")},
			{"POST", "/v1/apps/" + app + "/secrets/deploy", ""},
			{"POST", "/v1/apps/" + app + "/secrets/sync", `{"names":[]}`},
		}
		for _, v := range verbs {
			code, body := e.call(t, v.method, v.path, tok, v.body)
			if code != 409 || !strings.Contains(body, "it is protected ("+by[app]+")") {
				t.Errorf("%s %s: %d %s", v.method, v.path, code, body)
			}
		}
		if w := az.Writes(); len(w) != 0 {
			t.Fatalf("%s: a refused change reached ARM: %+v", app, w)
		}
		for _, a := range []string{"app.destroy", "app.stop", "app.scale", "app.deploy", "secrets.deploy", "secrets.sync"} {
			if !strings.Contains(e.logs.String(), `"msg":"`+a+` refused"`) {
				t.Errorf("%s: no refusal log for %s", app, a)
			}
		}
	}
}

func TestProtectedMessageNamesTheRoute(t *testing.T) {
	for by, want := range map[string]string{
		apps.BySelf:         "shipelle release is the only way it changes",
		apps.ByTerraformTag: "Terraform changes it, not shipelle",
		apps.ByProtectedTag: "shipelle does not change a protected app",
	} {
		if msg := protectedMessage("stop", "x", by); !strings.HasPrefix(msg, "refusing to stop x: it is protected ("+by+")") || !strings.HasSuffix(msg, want) {
			t.Errorf("%s: %s", by, msg)
		}
	}
	if protectedRefusal("stop", "x", "") != nil {
		t.Error("an unprotected app refused")
	}
}

func TestProtectedAppsAllowSafeVerbs(t *testing.T) {
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[appsPath+"guarded"] = `{"name":"guarded","tags":{"ManagedBy":"shipelle","Protected":"true"},"properties":{}}`
	az.ARM[appsPath+"guarded/revisions"] = `{"value":[]}`
	az.ARM[appsPath+"guarded/start"] = "{}"
	tok := e.is.sign("k1", claims(nil))
	for _, v := range [][3]string{
		{"POST", "/v1/apps/guarded/scale", `{"min":1,"max":2}`},
		{"POST", "/v1/apps/guarded/restart", ""},
		{"POST", "/v1/apps/guarded/start", ""},
	} {
		if code, body := e.call(t, v[0], v[1], tok, v[2]); code != 200 {
			t.Errorf("%s %s: %d %s", v[0], v[1], code, body)
		}
	}
	var methods []string
	for _, w := range az.Writes() {
		methods = append(methods, w.Method+" "+strings.TrimPrefix(w.Path, appsPath))
	}
	if got := strings.Join(methods, ","); got != "PATCH guarded,POST guarded/start" {
		t.Fatalf("writes: %s", got)
	}
}

func TestAppsShipelleDidNotMakeRefuseEveryVerb(t *testing.T) {
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[appsPath+"theirs"] = `{"name":"theirs","properties":{"provisioningState":"Failed"}}`
	az.ARM[appsPath+"infra"] = `{"name":"infra","tags":{"ManagedBy":"terraform"},"properties":{"provisioningState":"Failed"}}`
	az.ARM[appsPath+"locked"] = `{"name":"locked","tags":{"Protected":"true"},"properties":{"provisioningState":"Failed"}}`
	tok := e.is.sign("k1", claims(nil))
	for _, app := range []string{"theirs", "infra", "locked", "shipelle"} {
		for _, v := range [][3]string{
			{"POST", "/scale", `{"min":1,"max":2}`},
			{"POST", "/restart", ""},
			{"POST", "/start", ""},
			{"GET", "/exec", ""},
		} {
			if app == "shipelle" && v[1] == "/restart" {
				continue
			}
			if code, body := e.call(t, v[0], "/v1/apps/"+app+v[1], tok, v[2]); code != 409 || !strings.Contains(body, "refusing to") {
				t.Errorf("%s %s: %d %s", app, v[1], code, body)
			}
		}
	}
	if w := az.Writes(); len(w) != 0 {
		t.Fatalf("a refused verb reached ARM: %+v", w)
	}
}

func TestRestartOfTheServerNeverPatchesIt(t *testing.T) {
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[appsPath+"shipelle"] = `{"name":"shipelle","properties":{"provisioningState":"Failed"}}`
	az.ARM[appsPath+"shipelle/revisions"] = `{"value":[{"name":"shipelle--r1","properties":{"active":true}}]}`
	az.ARM[appsPath+"shipelle/revisions/shipelle--r1/restart"] = "{}"
	if code, body := e.call(t, "POST", "/v1/apps/shipelle/restart", e.is.sign("k1", claims(nil)), ""); code != 200 {
		t.Fatalf("restart: %d %s", code, body)
	}
	if w := az.Writes(); len(w) != 1 || w[0].Path != appsPath+"shipelle/revisions/shipelle--r1/restart" {
		t.Fatalf("writes: %+v", w)
	}
}

func TestGlobalSecretsSkipProtectedApps(t *testing.T) {
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = `{"value":[
		{"name":"hello","tags":{"ManagedBy":"shipelle"}},
		{"name":"guarded","tags":{"ManagedBy":"shipelle","Protected":"true"}},
		{"name":"shipelle","tags":{"ManagedBy":"terraform"}}
	]}`
	az.ARM[appsPath+"hello"] = helloDef
	code, body := e.call(t, "POST", "/v1/secrets/deploy", e.is.sign("k1", claims(nil)), "")
	if code != 200 {
		t.Fatalf("global deploy: %d %s", code, body)
	}
	var res struct {
		Apps    []map[string]string `json:"apps"`
		Skipped []map[string]string `json:"skipped"`
	}
	_ = json.Unmarshal([]byte(body), &res)
	if len(res.Apps) != 1 || res.Apps[0]["app"] != "hello" || len(res.Skipped) != 1 || res.Skipped[0]["app"] != "guarded" || res.Skipped[0]["skipped"] != "protected (tag Protected=true)" {
		t.Fatalf("result: %s", body)
	}
	for _, w := range az.Writes() {
		if !strings.HasSuffix(w.Path, "/hello") {
			t.Fatalf("rolled %s %s", w.Method, w.Path)
		}
	}
}

func TestReleaseStillChangesTheProtectedServer(t *testing.T) {
	e, fa := newReleaseAPI(t, newFakeACR(t, "shipelle:v0.1.40"))
	tok := e.is.sign("k1", claims(nil))
	if code, body := e.call(t, "POST", "/v1/apps/web/stop", tok, ""); code != 409 || !strings.Contains(body, "shipelle release is the only way it changes") {
		t.Fatalf("stop of the server: %d %s", code, body)
	}
	if code, body := e.call(t, "POST", "/v1/release", tok, `{"tag":"v0.1.40"}`); code != 200 {
		t.Fatalf("release: %d %s", code, body)
	}
	last := fa.bodies[len(fa.bodies)-1]
	if fa.calls[len(fa.calls)-1] != "PATCH /providers/Microsoft.App/containerApps/web" || strings.Contains(last, "tags") {
		t.Fatalf("release patch: %v %s", fa.calls, last)
	}
}
