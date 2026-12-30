package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/azfake"
)

const (
	appsPath     = azfake.GroupPath + "/providers/Microsoft.App/containerApps/"
	pullIdentity = "/subscriptions/shared/resourceGroups/shared-acr-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/dev-pull-agent"
	envID        = azfake.GroupPath + "/providers/Microsoft.App/managedEnvironments/dev-cae"
	selfJSON     = `{"name":"shipelle","location":"westeurope","tags":{"ManagedBy":"terraform"},"properties":{"environmentId":"` + envID + `","workloadProfileName":"Consumption","configuration":{"registries":[{"server":"sharedregistry.azurecr.io","identity":"` + pullIdentity + `"}]}}}`
	helloTOML    = `version = 1
name = "hello"
image = "shipelle-hello"
port = 8080
health = "/healthz"
cpu = 0.25
memory = "0.5Gi"
ingress = "external"
secrets = ["greeting"]

[scale]
min = 0
max = 2

[vars]
MODE = "dev"
GREETING_FILE = "/mnt/secrets/greeting"

[env.dev]
vars = { MODE = "dev-override" }
`
)

func newDeployAPI(t *testing.T, self string, opts ...func(*Server)) (*apiEnv, *azfake.Server) {
	is := newIssuer(t)
	az := azfake.New(t)
	az.ARM[appsPath+"shipelle"] = selfJSON
	az.ARM[envID] = `{"name":"dev-cae","properties":{"defaultDomain":"example.westeurope.azurecontainerapps.io"}}`
	fv := newFakeVault(t)
	fv.secrets["hello--greeting"] = "hi there"
	fv.secrets["hello--other"] = "not-declared"
	logs := &bytes.Buffer{}
	cfg := is.config()
	cfg.Subscription, cfg.ResourceGroup = "11111111-2222-3333-4444-555555555555", "dev-rg"
	s := &Server{
		Env:    "dev",
		Auth:   NewAuthenticator(cfg, is.srv.Client()),
		Vault:  Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client(), RecoverWait: time.Millisecond},
		ARM:    arm.Client{BaseURL: az.URL, Scope: Scope(cfg), Tokens: staticTokens("arm-tok"), HTTP: az.Client()},
		Log:    slog.New(slog.NewJSONHandler(logs, nil)),
		Self:   self,
		Admins: []string{"admin@example.com"},
		waits:  copyOf(normalWaits),
	}
	for _, o := range opts {
		o(s)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &apiEnv{s: s, is: is, fv: fv, srv: srv, logs: logs}, az
}

func deployBody(config, tag string) string {
	b, _ := json.Marshal(map[string]string{"config": config, "tag": tag})
	return string(b)
}

func onlyWrite(t *testing.T, az *azfake.Server) (azfake.Request, map[string]any) {
	t.Helper()
	var w []azfake.Request
	for _, r := range az.Writes() {
		if !strings.Contains(r.Path, "/authConfigs/") {
			w = append(w, r)
		}
	}
	if len(w) != 1 {
		t.Fatalf("writes: %+v", w)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(w[0].Body), &body); err != nil {
		t.Fatal(err)
	}
	return w[0], body
}

func TestDeployCreatesApp(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v0.1.0"))
	if code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	var res map[string]any
	_ = json.Unmarshal([]byte(body), &res)
	rev, _ := res["revision"].(string)
	if res["image"] != "sharedregistry.azurecr.io/shipelle-hello:v0.1.0" || res["created"] != true || res["previous"] != "" || !strings.HasPrefix(rev, "hello--d") || res["env"] != "dev" {
		t.Fatalf("result: %s", body)
	}
	if strings.Contains(body, "hi there") {
		t.Fatal("response carries a secret value")
	}
	req, put := onlyWrite(t, az)
	if req.Method != "PUT" || req.Path != appsPath+"hello" {
		t.Fatalf("write: %s %s", req.Method, req.Path)
	}
	if put["location"] != "westeurope" {
		t.Fatalf("location: %v", put["location"])
	}
	ids := put["identity"].(map[string]any)
	if ids["type"] != "SystemAssigned,UserAssigned" || len(ids["userAssignedIdentities"].(map[string]any)) != 1 || ids["userAssignedIdentities"].(map[string]any)[pullIdentity] == nil {
		t.Fatalf("identity: %v", ids)
	}
	tags := put["tags"].(map[string]any)
	if tags["Environment"] != "dev" || tags["App"] != "hello" || tags["ManagedBy"] != "shipelle" {
		t.Fatalf("tags: %v", tags)
	}
	props := put["properties"].(map[string]any)
	if props["environmentId"] != envID || props["workloadProfileName"] != "Consumption" {
		t.Fatalf("environment: %v", props)
	}
	cfg := props["configuration"].(map[string]any)
	ing := cfg["ingress"].(map[string]any)
	if cfg["activeRevisionsMode"] != "Single" || ing["external"] != true || ing["targetPort"] != float64(8080) {
		t.Fatalf("configuration: %v", cfg)
	}
	regs := cfg["registries"].([]any)
	if len(regs) != 1 || regs[0].(map[string]any)["server"] != "sharedregistry.azurecr.io" || regs[0].(map[string]any)["identity"] != pullIdentity {
		t.Fatalf("registries: %v", regs)
	}
	secrets := cfg["secrets"].([]any)
	if len(secrets) != 2 || secrets[0].(map[string]any)["name"] != "greeting" || secrets[0].(map[string]any)["value"] != "hi there" || secrets[1].(map[string]any)["name"] != "other" {
		t.Fatalf("secrets: %v", secrets)
	}
	tmpl := props["template"].(map[string]any)
	if "hello--"+tmpl["revisionSuffix"].(string) != rev {
		t.Fatalf("revision suffix %v, revision %s", tmpl["revisionSuffix"], rev)
	}
	scale := tmpl["scale"].(map[string]any)
	if scale["minReplicas"] != float64(0) || scale["maxReplicas"] != float64(2) {
		t.Fatalf("scale: %v", scale)
	}
	vols := tmpl["volumes"].([]any)
	if len(vols) != 1 || vols[0].(map[string]any)["name"] != "shipelle-secrets" || vols[0].(map[string]any)["storageType"] != "Secret" {
		t.Fatalf("volumes: %v", vols)
	}
	cs := tmpl["containers"].([]any)
	c := cs[0].(map[string]any)
	if len(cs) != 1 || c["name"] != "hello" || c["image"] != "sharedregistry.azurecr.io/shipelle-hello:v0.1.0" {
		t.Fatalf("container: %v", c)
	}
	res2 := c["resources"].(map[string]any)
	if res2["cpu"] != 0.25 || res2["memory"] != "0.5Gi" {
		t.Fatalf("resources: %v", res2)
	}
	env, _ := json.Marshal(c["env"])
	if string(env) != `[{"name":"GREETING_FILE","value":"/mnt/secrets/greeting"},{"name":"MODE","value":"dev-override"},{"name":"GREETING","secretRef":"greeting"},{"name":"OTHER","secretRef":"other"}]` {
		t.Fatalf("env: %s", env)
	}
	probes, _ := json.Marshal(c["probes"])
	if string(probes) != `[{"httpGet":{"path":"/healthz","port":8080},"type":"Startup"},{"httpGet":{"path":"/healthz","port":8080},"type":"Readiness"}]` {
		t.Fatalf("probes: %s", probes)
	}
	mounts := c["volumeMounts"].([]any)
	if len(mounts) != 1 || mounts[0].(map[string]any)["mountPath"] != "/mnt/secrets" {
		t.Fatalf("mounts: %v", mounts)
	}
	if raw, _ := json.Marshal(tmpl); strings.Contains(string(raw), "hi there") || strings.Contains(string(raw), "not-declared") {
		t.Fatal("a secret value reaches the template")
	}
	logs := e.logs.String()
	if !strings.Contains(logs, `"msg":"app.deploy","caller":"dev@example.com"`) || !strings.Contains(logs, `"image":"sharedregistry.azurecr.io/shipelle-hello:v0.1.0"`) || !strings.Contains(logs, `"revision":"`+rev+`"`) || !strings.Contains(logs, `"secrets":["greeting","other"]`) || strings.Contains(logs, "hi there") {
		t.Fatalf("audit:\n%s", logs)
	}
}

func TestDeployUpdatesApp(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"identity":{"type":"SystemAssigned, UserAssigned","principalId":"p-hello","userAssignedIdentities":{"` + strings.ToUpper(pullIdentity) + `":{}}},"properties":{"latestRevisionName":"hello--d2","latestReadyRevisionName":"hello--d1","template":{"containers":[{"name":"hello","image":"old"},{"name":"side","image":"side"}]}}}`
	toml := strings.Replace(strings.Replace(helloTOML, `secrets = ["greeting"]`, "", 1), `ingress = "external"`, `ingress = "internal"`, 1)
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(toml, "sha-abc"))
	if code != 200 || !strings.Contains(body, `"principalId":"p-hello"`) || !strings.Contains(body, `"created":false`) || !strings.Contains(body, `"previous":"hello--d1"`) || !strings.Contains(body, `:sha-abc"`) {
		t.Fatalf("deploy: %d %s", code, body)
	}
	req, patch := onlyWrite(t, az)
	if req.Method != "PATCH" || req.Path != appsPath+"hello" {
		t.Fatalf("write: %s %s", req.Method, req.Path)
	}
	if patch["identity"] != nil || patch["location"] != nil {
		t.Fatalf("an update sends identity or location: %s", req.Body)
	}
	props := patch["properties"].(map[string]any)
	if props["environmentId"] != nil {
		t.Fatalf("an update moves the environment: %s", req.Body)
	}
	cfg := props["configuration"].(map[string]any)
	if cfg["ingress"].(map[string]any)["external"] != false || len(cfg["secrets"].([]any)) != 2 {
		t.Fatalf("configuration: %v", cfg)
	}
	tmpl := props["template"].(map[string]any)
	cs := tmpl["containers"].([]any)
	if len(cs) != 1 || len(tmpl["volumes"].([]any)) != 0 || len(cs[0].(map[string]any)["volumeMounts"].([]any)) != 0 {
		t.Fatalf("template: %v", tmpl)
	}
}

func TestDeployAddsPullIdentityToAnUpdate(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"identity":{"type":"UserAssigned","userAssignedIdentities":{"/x/other":{}}},"properties":{"latestRevisionName":"hello--d1"}}`
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v1")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, patch := onlyWrite(t, az)
	ids := patch["identity"].(map[string]any)["userAssignedIdentities"].(map[string]any)
	if len(ids) != 2 || ids[pullIdentity] == nil || ids["/x/other"] == nil || patch["identity"].(map[string]any)["type"] != "SystemAssigned,UserAssigned" {
		t.Fatalf("identities: %v", patch["identity"])
	}
}

func TestDeployAddsSystemIdentityToAnOlderApp(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"identity":{"type":"UserAssigned","userAssignedIdentities":{"` + strings.ToUpper(pullIdentity) + `":{},"/x/other":{}}},"properties":{"latestRevisionName":"hello--d1"}}`
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v1")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, patch := onlyWrite(t, az)
	id := patch["identity"].(map[string]any)
	ids := id["userAssignedIdentities"].(map[string]any)
	if id["type"] != "SystemAssigned,UserAssigned" || len(ids) != 2 || ids[pullIdentity] == nil || ids["/x/other"] == nil {
		t.Fatalf("identity: %v", id)
	}
	for _, typ := range []string{"SystemAssigned,UserAssigned", "SystemAssigned, UserAssigned", "systemassigned,userassigned"} {
		e2, az2 := newDeployAPI(t, "shipelle")
		az2.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"identity":{"type":"` + typ + `","principalId":"p-1","userAssignedIdentities":{"` + pullIdentity + `":{}}},"properties":{"latestRevisionName":"hello--d1"}}`
		code, body := e2.call(t, "POST", "/v1/apps/hello/deploy", e2.is.sign("k1", claims(nil)), deployBody(helloTOML, "v2"))
		if code != 200 || !strings.Contains(body, `"principalId":"p-1"`) {
			t.Fatalf("%s: %d %s", typ, code, body)
		}
		if _, p := onlyWrite(t, az2); p["identity"] != nil {
			t.Fatalf("%s: an update with its identities in place sends identity, which could replace the principal: %v", typ, p["identity"])
		}
	}
}

func TestDeployRefusesOwnApp(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	toml := strings.Replace(helloTOML, `name = "hello"`, `name = "shipelle"`, 1)
	code, body := e.call(t, "POST", "/v1/apps/shipelle/deploy", e.is.sign("k1", claims(nil)), deployBody(toml, "v1"))
	if code != 409 || !strings.Contains(body, "it is protected (the shipelle server itself)") {
		t.Fatalf("own app: %d %s", code, body)
	}
	if len(az.Requests) != 0 {
		t.Fatalf("ARM called: %+v", az.Requests)
	}
	if !strings.Contains(e.logs.String(), `"msg":"app.deploy refused"`) {
		t.Fatalf("no refusal log:\n%s", e.logs.String())
	}
	unnamed, az2 := newDeployAPI(t, "")
	if code, body := unnamed.call(t, "POST", "/v1/apps/hello/deploy", unnamed.is.sign("k1", claims(nil)), deployBody(helloTOML, "v1")); code != 409 || !strings.Contains(body, "CONTAINER_APP_NAME") {
		t.Fatalf("no self: %d %s", code, body)
	}
	if len(az2.Requests) != 0 {
		t.Fatalf("ARM called without a self: %+v", az2.Requests)
	}
}

func TestDeployRefusesTerraformApp(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"terraform"},"properties":{}}`
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v1"))
	if code != 409 || !strings.Contains(body, "managed by Terraform") {
		t.Fatalf("terraform app: %d %s", code, body)
	}
	if len(az.Writes()) != 0 {
		t.Fatalf("ARM written: %+v", az.Writes())
	}
}

func TestDeployMissingSecret(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	delete(e.fv.secrets, "hello--greeting")
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v1"))
	if code != 409 || !strings.Contains(body, `"missing":["greeting"]`) {
		t.Fatalf("missing: %d %s", code, body)
	}
	if len(az.Writes()) != 0 {
		t.Fatalf("ARM written: %+v", az.Writes())
	}
}

func TestDeployARMFailure(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	az.Fail["PUT "+appsPath+"hello"] = 400
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v1"))
	if code != 502 || !strings.Contains(body, "Azure refused the deploy of hello") {
		t.Fatalf("ARM failure: %d %s", code, body)
	}
	if strings.Contains(e.logs.String(), `"msg":"app.deploy","caller":"dev@example.com","oid"`) {
		t.Fatalf("a refused deploy audited as done:\n%s", e.logs.String())
	}
}

func TestDeployRefuses(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	tok := e.is.sign("k1", claims(nil))
	for name, b := range map[string]string{
		"no body":     `x`,
		"no config":   deployBody("", "v1"),
		"bad tag":     deployBody(helloTOML, "v1;rm"),
		"empty tag":   deployBody(helloTOML, ""),
		"long tag":    deployBody(helloTOML, strings.Repeat("a", 129)),
		"bad toml":    deployBody("version = ", "v1"),
		"no health":   deployBody(strings.Replace(helloTOML, `health = "/healthz"`, "", 1), "v1"),
		"other name":  deployBody(strings.Replace(helloTOML, `name = "hello"`, `name = "other"`, 1), "v1"),
		"database":    deployBody(strings.Replace(helloTOML, "[scale]", "database = \"hello\"\n\n[scale]", 1), "v1"),
		"redis":       deployBody(strings.Replace(helloTOML, "[scale]", "redis = true\n\n[scale]", 1), "v1"),
		"secret name": deployBody(strings.Replace(helloTOML, `["greeting"]`, `["a--b"]`, 1), "v1"),
	} {
		if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", tok, b); code != 400 {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, _ := e.call(t, "POST", "/v1/apps/Hello/deploy", tok, deployBody(helloTOML, "v1")); code != 400 {
		t.Errorf("bad app name: %d", code)
	}
	if code, _ := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(outsider)), deployBody(helloTOML, "v1")); code != 403 {
		t.Errorf("outsider: %d", code)
	}
	if code, _ := e.call(t, "POST", "/v1/apps/hello/deploy", "", deployBody(helloTOML, "v1")); code != 401 {
		t.Errorf("no token: %d", code)
	}
	if len(az.Requests) != 0 {
		t.Fatalf("ARM called for a refused deploy: %+v", az.Requests)
	}
}

func TestDeployDefaults(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	toml := "version = 1\nname = \"hello\"\nimage = \"hello\"\nport = 3000\nhealth = \"/up\"\naccess = \"public\"\n"
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(toml, "v1")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, put := onlyWrite(t, az)
	tmpl := put["properties"].(map[string]any)["template"].(map[string]any)
	c := tmpl["containers"].([]any)[0].(map[string]any)
	if r := c["resources"].(map[string]any); r["cpu"] != 0.5 || r["memory"] != "1Gi" {
		t.Fatalf("resources: %v", r)
	}
	if s := tmpl["scale"].(map[string]any); s["minReplicas"] != float64(0) || s["maxReplicas"] != float64(1) {
		t.Fatalf("scale: %v", s)
	}
	if ing := put["properties"].(map[string]any)["configuration"].(map[string]any)["ingress"].(map[string]any); ing["external"] != true || ing["targetPort"] != float64(3000) {
		t.Fatalf("ingress: %v", ing)
	}
}

func TestDeployScaleRule(t *testing.T) {
	t.Parallel()
	const requests = `{"http":{"metadata":{"concurrentRequests":"50"}},"name":"shipelle-requests"}`
	const byHand = `{"http":{"metadata":{"concurrentRequests":"7"}},"name":"by-hand"}`
	const queue = `{"custom":{"auth":[{"secretRef":"queue","triggerParameter":"connection"}],"metadata":{"queueLength":"5"},"type":"azure-servicebus"},"name":"queue"}`
	limited := strings.Replace(helloTOML, "max = 2", "max = 2\nconcurrency = 50", 1)
	for name, c := range map[string]struct{ toml, rules, want string }{
		"a new app with a limit":       {limited, "", `{"maxReplicas":2,"minReplicas":0,"rules":[` + requests + `]}`},
		"a new app without":            {helloTOML, "", `{"maxReplicas":2,"minReplicas":0}`},
		"a changed limit":              {limited, `[{"name":"shipelle-requests","http":{"metadata":{"concurrentRequests":"10"}}}]`, `{"maxReplicas":2,"minReplicas":0,"rules":[` + requests + `]}`},
		"a limit taken out":            {helloTOML, "[" + requests + "]", `{"maxReplicas":2,"minReplicas":0,"rules":[]}`},
		"a rule shipelle did not make": {helloTOML, "[" + byHand + "]", `{"maxReplicas":2,"minReplicas":0}`},
		"a limit beside other rules":   {limited, "[" + byHand + "," + queue + "]", `{"maxReplicas":2,"minReplicas":0,"rules":[` + byHand + "," + queue + "," + requests + `]}`},
		"a limit taken out beside one": {helloTOML, "[" + requests + "," + queue + "]", `{"maxReplicas":2,"minReplicas":0,"rules":[` + queue + `]}`},
	} {
		t.Run(name, func(t *testing.T) {
			e, az := newDeployAPI(t, "shipelle")
			if c.rules != "" {
				az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"public"},"properties":{"template":{"scale":{"rules":` + c.rules + `}}}}`
			}
			if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(c.toml, "v1")); code != 200 {
				t.Fatalf("deploy: %d %s", code, body)
			}
			_, sent := onlyWrite(t, az)
			got, _ := json.Marshal(sent["properties"].(map[string]any)["template"].(map[string]any)["scale"])
			if string(got) != c.want {
				t.Fatalf("scale %s, want %s", got, c.want)
			}
		})
	}
}

func TestRevisionSuffix(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
	a, b := revisionSuffix(now), revisionSuffix(now.Add(time.Second))
	if a == b || len(a) != len(b) || !strings.HasPrefix(a, "d") {
		t.Fatalf("suffixes %q %q", a, b)
	}
	for _, r := range a {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
			t.Fatalf("suffix %q", a)
		}
	}
}

func TestDeployGivesSecretsAsEnv(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	e.fv.secrets["hello--database-url"] = "postgres://x"
	e.fv.secrets["web--leak"] = "other-app"
	toml := "version = 1\nname = \"hello\"\nimage = \"hello\"\nport = 3000\nhealth = \"/up\"\naccess = \"public\"\n\n[vars]\nDATABASE_URL = \"plain\"\n"
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(toml, "v1")); code != 200 || strings.Contains(body, "postgres://x") {
		t.Fatalf("deploy: %d %s", code, body)
	}
	req, put := onlyWrite(t, az)
	props := put["properties"].(map[string]any)
	names := []string{}
	for _, s := range props["configuration"].(map[string]any)["secrets"].([]any) {
		names = append(names, s.(map[string]any)["name"].(string))
	}
	if strings.Join(names, ",") != "database-url,greeting,other" || strings.Contains(req.Body, "other-app") {
		t.Fatalf("secrets: %v", names)
	}
	tmpl := props["template"].(map[string]any)
	c := tmpl["containers"].([]any)[0].(map[string]any)
	env, _ := json.Marshal(c["env"])
	if string(env) != `[{"name":"DATABASE_URL","secretRef":"database-url"},{"name":"GREETING","secretRef":"greeting"},{"name":"OTHER","secretRef":"other"}]` {
		t.Fatalf("env: %s", env)
	}
	if len(tmpl["volumes"].([]any)) != 0 || c["volumeMounts"] != nil && len(c["volumeMounts"].([]any)) != 0 {
		t.Fatalf("an undeclared app mounts /mnt/secrets: %v", tmpl)
	}
	if raw, _ := json.Marshal(tmpl); strings.Contains(string(raw), "postgres://x") || strings.Contains(e.logs.String(), "postgres://x") {
		t.Fatal("a value reaches the template or the log")
	}
}

func TestDeployReportsAzureFailure(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	e.fastOps()
	az.Async["PUT "+appsPath+"hello"] = "Failed"
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v1"))
	if code != 502 || !strings.Contains(body, "Azure failed to deploy hello: Refused: refused by the fake") || !strings.Contains(body, "shipelle status hello shows its provisioning") {
		t.Fatalf("failed deploy: %d %s", code, body)
	}
	if strings.Contains(e.logs.String(), `"msg":"app.deploy","caller":"dev@example.com","oid"`) {
		t.Fatalf("a failed deploy audited as done:\n%s", e.logs.String())
	}
	e, az = newDeployAPI(t, "shipelle")
	az.Async["PUT "+appsPath+"hello"] = "Succeeded"
	code, body = e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v1"))
	if code != 200 || !strings.Contains(body, `"state":"done"`) {
		t.Fatalf("succeeded deploy: %d %s", code, body)
	}
}

func TestDeployOperationInProgressTryAgain(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	az.Busy["PUT "+appsPath+"hello"] = true
	code, body, retry := e.callRetry(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v1"))
	if code != 409 || retry != "30" || !strings.Contains(body, "Azure is still applying an earlier change to hello; try again in 30s") {
		t.Fatalf("busy deploy: %d %q %s", code, retry, body)
	}
}

func TestDeployWritesAppTags(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","ShipelleTag.group":"old","ShipelleTag.gone":"yes"},"identity":{"type":"SystemAssigned, UserAssigned","principalId":"p-hello","userAssignedIdentities":{"` + pullIdentity + `":{}}},"properties":{"latestRevisionName":"hello--d1"}}`
	toml := strings.Replace(helloTOML, "[env.dev]", "[tags]\ngroup = \"acme\"\nteam = \"platform\"\n\n[env.dev]", 1)
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(toml, "v0.2.0"))
	if code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, patch := onlyWrite(t, az)
	tags := patch["tags"].(map[string]any)
	if tags["ShipelleTag.group"] != "acme" || tags["ShipelleTag.team"] != "platform" || tags["ManagedBy"] != "shipelle" {
		t.Fatalf("tags: %v", tags)
	}
	if _, kept := tags["ShipelleTag.gone"]; kept {
		t.Fatalf("a tag the file no longer names was kept: %v", tags)
	}
}
