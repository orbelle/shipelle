package server

import (
	"encoding/json"
	"strings"
	"testing"
)

const releaseTOML = `
[deploy]
release_command = ["/app", "migrate", "--to", "latest"]
`

func templateOf(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	return body["properties"].(map[string]any)["template"].(map[string]any)
}

func initOf(t *testing.T, tmpl map[string]any) map[string]any {
	t.Helper()
	inits, _ := tmpl["initContainers"].([]any)
	if len(inits) != 1 {
		t.Fatalf("init containers: %v", tmpl["initContainers"])
	}
	return inits[0].(map[string]any)
}

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestDeployWritesReleaseCommand(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"public","Database":"hello","DatabaseRole":"schema_admin","DatabaseHost":"` + pgHost + `"},"identity":{"type":"SystemAssigned,UserAssigned","principalId":"p","userAssignedIdentities":{"` + pullIdentity + `":{}}},"properties":{"latestReadyRevisionName":"hello--r1"}}`
	toml := strings.Replace(helloTOML, `ingress = "external"`, `access = "public"`, 1) + releaseTOML
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(toml, "v3"))
	if code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, patch := onlyWrite(t, az)
	tmpl := templateOf(t, patch)
	app := tmpl["containers"].([]any)[0].(map[string]any)
	init := initOf(t, tmpl)
	if init["name"] != "release" || init["image"] != "sharedregistry.azurecr.io/shipelle-hello:v3" || jsonOf(init["command"]) != `["/app","migrate","--to","latest"]` {
		t.Fatalf("release init container: %v", init)
	}
	if jsonOf(init["env"]) != jsonOf(app["env"]) || jsonOf(init["volumeMounts"]) != jsonOf(app["volumeMounts"]) || jsonOf(init["resources"]) != jsonOf(app["resources"]) {
		t.Fatalf("release env, mounts or resources differ from the app's:\n%v\n%v", init, app)
	}
	env := jsonOf(init["env"])
	for _, want := range []string{`{"name":"MODE","value":"dev-override"}`, `{"name":"GREETING","secretRef":"greeting"}`, `{"name":"PGHOST","value":"` + pgHost + `"}`, `{"name":"PGOPTIONS","value":"-c role=hello_schema_admin"}`} {
		if !strings.Contains(env, want) {
			t.Errorf("release env lacks %s: %s", want, env)
		}
	}
	if !strings.Contains(jsonOf(init["volumeMounts"]), `"mountPath":"/mnt/secrets"`) {
		t.Errorf("release has no secrets mount: %v", init["volumeMounts"])
	}
	if strings.Contains(jsonOf(tmpl), "hi there") {
		t.Fatal("a secret value reached the template")
	}
	if !strings.Contains(e.logs.String(), `"releaseCommand":["/app","migrate","--to","latest"]`) {
		t.Fatalf("the audit does not name the release command:\n%s", e.logs.String())
	}
}

func TestDeployWithoutReleaseCommandClearsIt(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"identity":{"type":"SystemAssigned,UserAssigned","principalId":"p","userAssignedIdentities":{"` + pullIdentity + `":{}}},"properties":{"template":{"initContainers":[{"name":"release","image":"old","command":["/app","migrate"]}],"containers":[{"name":"hello","image":"old"}]}}}`
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v4")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, patch := onlyWrite(t, az)
	inits, ok := templateOf(t, patch)["initContainers"].([]any)
	if !ok || len(inits) != 0 {
		t.Fatalf("a deploy without release_command must send initContainers: [], got %v", templateOf(t, patch)["initContainers"])
	}
}

func TestDatabaseAttachKeepsReleaseInStep(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	fdb.created["notes"] = true
	az.ARM[appsPath+"notes"] = `{"name":"notes","tags":{"Environment":"dev","App":"notes","ManagedBy":"shipelle","Access":"private"},"identity":{"type":"SystemAssigned,UserAssigned","principalId":"` + notesOID + `"},"properties":{"template":{"initContainers":[{"name":"release","image":"stale-image","command":["/app","migrate"],"env":[{"name":"MODE","value":"dev"}]}],"containers":[{"name":"notes","image":"exampleregistry.azurecr.io/apps/notes:v0.2.0","env":[{"name":"MODE","value":"dev"},{"name":"API_KEY","secretRef":"api-key"}]}],"scale":{"minReplicas":0,"maxReplicas":1}}}}`
	if code, body := e.call(t, "POST", "/v1/databases/notes/attach", e.is.sign("k1", claims(nil)), `{"app":"notes","role":"schema_admin"}`); code != 200 {
		t.Fatalf("attach: %d %s", code, body)
	}
	tmpl := templateOf(t, dbWrite(t, az))
	init := initOf(t, tmpl)
	app := tmpl["containers"].([]any)[0].(map[string]any)
	if jsonOf(init["env"]) != jsonOf(app["env"]) || init["image"] != app["image"] || jsonOf(init["command"]) != `["/app","migrate"]` {
		t.Fatalf("release init not in step with the app after attach:\n%v\n%v", init, app)
	}
	if !strings.Contains(jsonOf(init["env"]), `"PGOPTIONS","value":"-c role=notes_schema_admin"`) {
		t.Fatalf("release env lacks the schema_admin role: %v", init["env"])
	}
}

func TestDatabaseAttachWithoutReleaseSendsNoInit(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	fdb.created["notes"] = true
	if code, body := e.call(t, "POST", "/v1/databases/notes/attach", e.is.sign("k1", claims(nil)), `{"app":"notes"}`); code != 200 {
		t.Fatalf("attach: %d %s", code, body)
	}
	if v, ok := templateOf(t, dbWrite(t, az))["initContainers"]; ok {
		t.Fatalf("an app with no release command got init containers: %v", v)
	}
}

const releaseApp = `{"tags":{"ManagedBy":"shipelle"},"properties":{"configuration":{"secrets":[{"name":"a"}]},"template":{"initContainers":[{"name":"release","image":"reg/web:v1","command":["/web","migrate"],"env":[{"name":"MODE","value":"dev"}]},{"name":"other","image":"reg/other:v1"}],"containers":[{"name":"web","image":"reg/web:v1","env":[{"name":"MODE","value":"dev"}],"volumeMounts":[{"volumeName":"shipelle-secrets","mountPath":"/mnt/secrets"}]}],"volumes":[{"name":"shipelle-secrets","storageType":"Secret"}]}}}`

func TestSecretsRollsKeepReleaseInStep(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/v1/apps/web/secrets/deploy", "/v1/apps/web/secrets/sync"} {
		e, fa := newSyncAPI(t, "", releaseApp)
		body := ""
		if strings.HasSuffix(path, "sync") {
			body = `{"names":["a"]}`
		}
		if code, out := e.call(t, "POST", path, e.is.sign("k1", claims(nil)), body); code != 200 {
			t.Fatalf("%s: %d %s", path, code, out)
		}
		tmpl := fa.patch(t)["template"].(map[string]any)
		inits := tmpl["initContainers"].([]any)
		app := tmpl["containers"].([]any)[0].(map[string]any)
		release, other := inits[0].(map[string]any), inits[1].(map[string]any)
		if len(inits) != 2 || jsonOf(release["env"]) != jsonOf(app["env"]) || jsonOf(release["volumeMounts"]) != jsonOf(app["volumeMounts"]) || jsonOf(release["command"]) != `["/web","migrate"]` {
			t.Fatalf("%s: release not in step with the app:\n%v\n%v", path, release, app)
		}
		if !strings.Contains(jsonOf(release["env"]), `"secretRef":"a"`) || other["name"] != "other" || other["env"] != nil {
			t.Fatalf("%s: release env %v, other init %v", path, release["env"], other)
		}
	}
}
