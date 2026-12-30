package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

const (
	entraClient = "11111111-2222-3333-4444-555555555555"
	entraTenant = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	entraObject = "99999999-8888-7777-6666-555555555555"
	callback    = "https://hello.example.westeurope.azurecontainerapps.io/.auth/login/aad/callback"
	authPath    = appsPath + "hello/authConfigs/current"
	otherURI    = "https://notes.example.westeurope.azurecontainerapps.io/.auth/login/aad/callback"
	suffixCB    = "https://hello.shipelle.example.org/.auth/login/aad/callback"
	suffixEnv   = `{"name":"dev-cae","properties":{"defaultDomain":"example.westeurope.azurecontainerapps.io","customDomainConfiguration":{"dnsSuffix":"shipelle.example.org"}}}`
)

type fakeGraph struct {
	mu      sync.Mutex
	creds   []passwordCredential
	minted  int
	removed []string
	failAdd bool
	uris    []string
	patches []map[string]any
	calls   []string
	srv     *httptest.Server
}

func newFakeGraph(t *testing.T, uris ...string) *fakeGraph {
	g := &fakeGraph{uris: uris, creds: []passwordCredential{{KeyID: "00000000-0000-0000-0000-00000000000a", DisplayName: credentialName, EndDateTime: time.Now().Add(90 * 24 * time.Hour)}}}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.calls = append(g.calls, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer graph-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1.0/applications(appId='"+entraClient+"')":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": entraObject, "passwordCredentials": g.creds, "web": map[string]any{"homePageUrl": "https://shipelle.example.com", "redirectUris": g.uris, "implicitGrantSettings": map[string]any{"enableIdTokenIssuance": false}}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1.0/applications/"+entraObject+"/addPassword":
			if g.failAdd {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			var body struct {
				PasswordCredential struct {
					DisplayName string    `json:"displayName"`
					EndDateTime time.Time `json:"endDateTime"`
				} `json:"passwordCredential"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			g.minted++
			c := passwordCredential{KeyID: fmt.Sprintf("00000000-0000-0000-0000-%012d", g.minted), DisplayName: body.PasswordCredential.DisplayName, EndDateTime: body.PasswordCredential.EndDateTime}
			g.creds = append(g.creds, c)
			c.SecretText = fmt.Sprintf("minted-%d", g.minted)
			_ = json.NewEncoder(w).Encode(c)
		case r.Method == http.MethodPost && r.URL.Path == "/v1.0/applications/"+entraObject+"/removePassword":
			var body struct {
				KeyID string `json:"keyId"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			g.removed = append(g.removed, body.KeyID)
			kept := g.creds[:0]
			for _, c := range g.creds {
				if c.KeyID != body.KeyID {
					kept = append(kept, c)
				}
			}
			g.creds = kept
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPatch && r.URL.Path == "/v1.0/applications/"+entraObject:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			g.patches = append(g.patches, body)
			web := body["web"].(map[string]any)
			g.uris = nil
			for _, u := range web["redirectUris"].([]any) {
				g.uris = append(g.uris, u.(string))
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGraph) state() ([]string, []map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string{}, g.uris...), append([]map[string]any{}, g.patches...)
}

func withEntra(g *fakeGraph) func(*Server) {
	return func(s *Server) {
		s.Entra = Entra{ClientID: entraClient, TenantID: entraTenant, SecretName: DefaultEntraSecret, Graph: Graph{URL: g.srv.URL, Tokens: staticTokens("graph-tok"), HTTP: g.srv.Client()}}
	}
}

func newPrivateAPI(t *testing.T, uris ...string) (*apiEnv, *azfake.Server, *fakeGraph) {
	g := newFakeGraph(t, uris...)
	e, az := newDeployAPI(t, "shipelle", withEntra(g))
	e.fv.secrets[DefaultEntraSecret] = "entra-secret"
	return e, az, g
}

var privateTOML = strings.Replace(helloTOML, "ingress = \"external\"\n", "", 1)

func decode(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func configOf(body map[string]any) map[string]any {
	return body["properties"].(map[string]any)["configuration"].(map[string]any)
}

func external(body map[string]any) any {
	return configOf(body)["ingress"].(map[string]any)["external"]
}

func hasAuthSecret(body map[string]any) bool {
	for _, s := range configOf(body)["secrets"].([]any) {
		if m := s.(map[string]any); m["name"] == authSecret && m["value"] == "entra-secret" {
			return true
		}
	}
	return false
}

func TestDeployPrivateByDefault(t *testing.T) {
	t.Parallel()
	e, az, g := newPrivateAPI(t, otherURI)
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(privateTOML, "v1"))
	if code != 200 || !strings.Contains(body, `"access":"private"`) || strings.Contains(body, "entra-secret") {
		t.Fatalf("deploy: %d %s", code, body)
	}
	w := az.Writes()
	if len(w) != 3 {
		t.Fatalf("writes: %+v", w)
	}
	if w[0].Method != "PUT" || w[0].Path != appsPath+"hello" || w[1].Method != "PUT" || w[1].Path != authPath || w[2].Method != "PATCH" || w[2].Path != appsPath+"hello" {
		t.Fatalf("order: %s %s, %s %s, %s %s", w[0].Method, w[0].Path, w[1].Method, w[1].Path, w[2].Method, w[2].Path)
	}
	put := decode(t, w[0].Body)
	if external(put) != false || !hasAuthSecret(put) || put["tags"].(map[string]any)["Access"] != "private" {
		t.Fatalf("the app opens before its sign-in is set: %s", w[0].Body)
	}
	ac := decode(t, w[1].Body)["properties"].(map[string]any)
	gv := ac["globalValidation"].(map[string]any)
	aad := ac["identityProviders"].(map[string]any)["azureActiveDirectory"].(map[string]any)
	reg := aad["registration"].(map[string]any)
	if ac["platform"].(map[string]any)["enabled"] != true || gv["unauthenticatedClientAction"] != "RedirectToLoginPage" || gv["redirectToProvider"] != "azureactivedirectory" {
		t.Fatalf("auth config: %s", w[1].Body)
	}
	if aad["enabled"] != true || reg["clientId"] != entraClient || reg["clientSecretSettingName"] != authSecret || reg["openIdIssuer"] != "https://login.microsoftonline.com/"+entraTenant+"/v2.0" {
		t.Fatalf("registration: %s", w[1].Body)
	}
	vols := put["properties"].(map[string]any)["template"].(map[string]any)["volumes"].([]any)
	if raw, _ := json.Marshal(vols); string(raw) != `[{"name":"shipelle-secrets","secrets":[{"path":"greeting","secretRef":"greeting"},{"path":"other","secretRef":"other"}],"storageType":"Secret"}]` {
		t.Fatalf("the secrets volume mounts more than the app's own secrets: %s", raw)
	}
	open := decode(t, w[2].Body)
	if external(open) != true || !hasAuthSecret(open) {
		t.Fatalf("open: %s", w[2].Body)
	}
	uris, patches := g.state()
	if len(patches) != 1 || len(uris) != 2 || uris[0] != otherURI || uris[1] != callback {
		t.Fatalf("redirect URIs %v patches %v", uris, patches)
	}
	if web := patches[0]["web"].(map[string]any); web["homePageUrl"] != "https://shipelle.example.com" || web["implicitGrantSettings"] == nil {
		t.Fatalf("the PATCH drops the registration's other web settings: %v", web)
	}
	if !strings.Contains(e.logs.String(), `"access":"private"`) || strings.Contains(e.logs.String(), "entra-secret") {
		t.Fatalf("audit:\n%s", e.logs.String())
	}
}

func TestDeployPrivateWithoutSecrets(t *testing.T) {
	t.Parallel()
	e, az, _ := newPrivateAPI(t)
	toml := strings.Replace(privateTOML, "secrets = [\"greeting\"]\n", "", 1)
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(toml, "v1")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	put := decode(t, az.Writes()[0].Body)
	tmpl := put["properties"].(map[string]any)["template"].(map[string]any)
	c := tmpl["containers"].([]any)[0].(map[string]any)
	if len(tmpl["volumes"].([]any)) != 0 || len(c["volumeMounts"].([]any)) != 0 || !hasAuthSecret(put) {
		t.Fatalf("a private app with no secrets gets a secrets mount: %v", tmpl)
	}
}

func TestDeployPrivateRedeploy(t *testing.T) {
	t.Parallel()
	e, az, g := newPrivateAPI(t, callback)
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"private"},"identity":{"type":"UserAssigned","userAssignedIdentities":{"` + pullIdentity + `":{}}},"properties":{"latestRevisionName":"hello--d1"}}`
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(privateTOML, "v2"))
	if code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	w := az.Writes()
	if len(w) != 2 || w[0].Path != authPath || w[0].Method != "PUT" || w[1].Method != "PATCH" || w[1].Path != appsPath+"hello" {
		t.Fatalf("writes: %+v", w)
	}
	if p := decode(t, w[1].Body); external(p) != true || !hasAuthSecret(p) {
		t.Fatalf("patch: %s", w[1].Body)
	}
	if _, patches := g.state(); len(patches) != 0 {
		t.Fatalf("a present callback was written again: %v", patches)
	}
}

func TestDeployPrivateFailsClosed(t *testing.T) {
	t.Parallel()
	e, az, _ := newPrivateAPI(t)
	az.Fail["PUT "+authPath] = 400
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(privateTOML, "v1"))
	if code != 502 || !strings.Contains(body, "closed to the internet") {
		t.Fatalf("deploy: %d %s", code, body)
	}
	for _, r := range az.Writes() {
		if r.Path == appsPath+"hello" && external(decode(t, r.Body)) != false {
			t.Fatalf("app opened without sign-in: %s %s", r.Method, r.Body)
		}
	}
	g := newFakeGraph(t)
	e2, az2 := newDeployAPI(t, "shipelle", withEntra(g))
	e2.fv.secrets[DefaultEntraSecret] = "entra-secret"
	e2.s.Entra.Graph.HTTP = outage()
	if code, body := e2.call(t, "POST", "/v1/apps/hello/deploy", e2.is.sign("k1", claims(nil)), deployBody(privateTOML, "v1")); code != 502 {
		t.Fatalf("graph down: %d %s", code, body)
	}
	for _, r := range az2.Writes() {
		if r.Path == appsPath+"hello" && external(decode(t, r.Body)) != false {
			t.Fatalf("app opened without its callback: %s %s", r.Method, r.Body)
		}
	}
}

func TestDeployPrivateNeedsRegistration(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(privateTOML, "v1"))
	if code != 409 || !strings.Contains(body, "private") || !strings.Contains(body, "SHIPELLE_SERVER_ENTRA_CLIENT_ID") {
		t.Fatalf("no registration: %d %s", code, body)
	}
	if len(az.Requests) != 0 {
		t.Fatalf("ARM called: %+v", az.Requests)
	}
	e2, az2, g2 := newPrivateAPI(t)
	delete(e2.fv.secrets, DefaultEntraSecret)
	az2.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = `{"value":[]}`
	code, body = e2.call(t, "POST", "/v1/apps/hello/deploy", e2.is.sign("k1", claims(nil)), deployBody(privateTOML, "v1"))
	if code != 200 || strings.Contains(body, "minted-1") {
		t.Fatalf("first private deploy with no secret: %d %s", code, body)
	}
	if v, _ := e2.fv.value(DefaultEntraSecret); v != "minted-1" || g2.minted != 1 {
		t.Fatalf("not minted: vault %q, minted %d", v, g2.minted)
	}
	if put := decode(t, az2.Writes()[0].Body); !strings.Contains(az2.Writes()[0].Body, `"value":"minted-1"`) || put == nil {
		t.Fatalf("the app did not get the minted secret: %s", az2.Writes()[0].Body)
	}
	if strings.Contains(e2.logs.String(), "minted-1") || !strings.Contains(e2.logs.String(), "signin.secret minted") {
		t.Fatalf("logs:\n%s", e2.logs.String())
	}
}

func TestDeployPublicAndInternal(t *testing.T) {
	t.Parallel()
	cases := []struct {
		line, access string
		external     bool
	}{
		{"access = \"public\"\n", "public", true},
		{"access = \"internal\"\n", "internal", false},
		{"ingress = \"external\"\n", "public", true},
		{"ingress = \"internal\"\n", "internal", false},
	}
	for _, c := range cases {
		e, az, g := newPrivateAPI(t)
		toml := strings.Replace(privateTOML, "[scale]", c.line+"\n[scale]", 1)
		code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(toml, "v1"))
		if code != 200 || !strings.Contains(body, `"access":"`+c.access+`"`) {
			t.Fatalf("%s: %d %s", c.line, code, body)
		}
		w := az.Writes()
		if len(w) != 1 || w[0].Method != "PUT" || w[0].Path != appsPath+"hello" {
			t.Fatalf("%s: writes %+v", c.line, w)
		}
		put := decode(t, w[0].Body)
		if external(put) != c.external || hasAuthSecret(put) || put["tags"].(map[string]any)["Access"] != c.access {
			t.Fatalf("%s: %s", c.line, w[0].Body)
		}
		if g.calls != nil {
			t.Fatalf("%s: graph called %v", c.line, g.calls)
		}
	}
}

func TestDeployPrivateToPublic(t *testing.T) {
	t.Parallel()
	e, az, g := newPrivateAPI(t, otherURI, callback)
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"private"},"identity":{"type":"UserAssigned","userAssignedIdentities":{"` + pullIdentity + `":{}}},"properties":{"latestRevisionName":"hello--d1"}}`
	az.ARM[authPath] = `{"properties":{"platform":{"enabled":true}}}`
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v2"))
	if code != 200 || !strings.Contains(body, `"access":"public"`) {
		t.Fatalf("deploy: %d %s", code, body)
	}
	w := az.Writes()
	if len(w) != 2 || w[0].Method != "PATCH" || w[1].Method != "DELETE" || w[1].Path != authPath {
		t.Fatalf("writes: %+v", w)
	}
	if uris, _ := g.state(); len(uris) != 1 || uris[0] != otherURI {
		t.Fatalf("callback left: %v", uris)
	}
}

func TestReservedSecretName(t *testing.T) {
	t.Parallel()
	e, az, _ := newPrivateAPI(t)
	toml := strings.Replace(helloTOML, `["greeting"]`, `["`+authSecret+`"]`, 1)
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(toml, "v1")); code != 400 || !strings.Contains(body, "reserved") {
		t.Fatalf("reserved: %d %s", code, body)
	}
	if len(az.Requests) != 0 {
		t.Fatalf("ARM called: %+v", az.Requests)
	}
}

func TestSyncKeepsSignInSecret(t *testing.T) {
	t.Parallel()
	e, az, _ := newPrivateAPI(t)
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"private"},"properties":{"configuration":{"ingress":{"external":true,"targetPort":8080},"secrets":[{"name":"greeting"},{"name":"` + authSecret + `"}]},"template":{"containers":[{"name":"hello","image":"x","volumeMounts":[{"volumeName":"shipelle-secrets","mountPath":"/mnt/secrets"}]}],"volumes":[{"name":"shipelle-secrets","storageType":"Secret"}]}}}`
	az.ARM[appsPath+"hello/revisions"] = `{"value":[]}`
	code, body := e.call(t, "POST", "/v1/apps/hello/secrets/sync", e.is.sign("k1", claims(nil)), `{"names":["greeting"]}`)
	if code != 200 {
		t.Fatalf("sync: %d %s", code, body)
	}
	w := az.Writes()
	if len(w) != 1 || !hasAuthSecret(decode(t, w[0].Body)) {
		t.Fatalf("sync dropped the sign-in secret: %+v", w)
	}
	vols := decode(t, w[0].Body)["properties"].(map[string]any)["template"].(map[string]any)["volumes"].([]any)
	if raw, _ := json.Marshal(vols); string(raw) != `[{"name":"shipelle-secrets","secrets":[{"path":"greeting","secretRef":"greeting"},{"path":"other","secretRef":"other"}],"storageType":"Secret"}]` {
		t.Fatalf("sync mounts more than the app's own secrets: %s", raw)
	}
	code, body = e.call(t, "POST", "/v1/apps/hello/secrets/deploy", e.is.sign("k1", claims(nil)), "")
	if code != 200 {
		t.Fatalf("secrets deploy: %d %s", code, body)
	}
	last := az.Writes()[len(az.Writes())-1]
	if last.Method != "PATCH" || !hasAuthSecret(decode(t, last.Body)) || strings.Contains(last.Body, `"secretRef":"`+authSecret+`"`) {
		t.Fatalf("shipelle secrets set dropped or exposed the sign-in secret: %s", last.Body)
	}
	if code, body := e.call(t, "POST", "/v1/apps/hello/secrets/sync", e.is.sign("k1", claims(nil)), `{"names":["`+authSecret+`"]}`); code != 400 {
		t.Fatalf("reserved name synced: %d %s", code, body)
	}
}

func TestDestroyRemovesCallback(t *testing.T) {
	t.Parallel()
	e, az, g := newPrivateAPI(t, otherURI, callback)
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"private"},"properties":{"environmentId":"` + envID + `"}}`
	code, body := e.call(t, "DELETE", "/v1/apps/hello", e.is.sign("k1", claims(nil)), `{"confirm":"hello"}`)
	if code != 200 {
		t.Fatalf("destroy: %d %s", code, body)
	}
	if uris, _ := g.state(); len(uris) != 1 || uris[0] != otherURI {
		t.Fatalf("callback left: %v", uris)
	}
}

func TestGlobalRollKeepsSignInSecret(t *testing.T) {
	t.Parallel()
	e, az, _ := newPrivateAPI(t)
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = `{"value":[{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"private"}}]}`
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"private"},"properties":{"configuration":{"activeRevisionsMode":"Single"},"template":{"containers":[{"name":"hello","image":"x"}],"volumes":[{"name":"shipelle-secrets","storageType":"Secret"}]}}}`
	e.fv.secrets["global--log-level"] = "info"
	code, body := e.call(t, "POST", "/v1/secrets/deploy", e.is.sign("k1", claims(nil)), "")
	if code != 200 || !strings.Contains(body, `"failed":0`) {
		t.Fatalf("sync --global: %d %s", code, body)
	}
	var patch string
	for _, w := range az.Writes() {
		if w.Method == "PATCH" && w.Path == appsPath+"hello" {
			patch = w.Body
		}
	}
	if !hasAuthSecret(decode(t, patch)) || !strings.Contains(patch, `{"name":"LOG_LEVEL","secretRef":"log-level"}`) || strings.Contains(patch, `"secretRef":"`+authSecret+`"`) {
		t.Fatalf("a global roll dropped or exposed a private app's sign-in secret: %s", patch)
	}
	if !strings.Contains(patch, `"secrets":[{"path":"greeting","secretRef":"greeting"},{"path":"log-level","secretRef":"log-level"},{"path":"other","secretRef":"other"}]`) {
		t.Fatalf("the secrets volume is not scoped to the app's own secrets: %s", patch)
	}
}

func TestSignInSecretNameReserved(t *testing.T) {
	t.Parallel()
	e, az, _ := newPrivateAPI(t)
	tok := e.is.sign("k1", claims(nil))
	for _, p := range []string{"/v1/apps/hello/secrets/" + authSecret, "/v1/secrets/" + authSecret} {
		if code, body := e.call(t, "PUT", p, tok, `{"value":"x"}`); code != 400 || !strings.Contains(body, "reserved") {
			t.Fatalf("%s: %d %s", p, code, body)
		}
	}
	e.fv.secrets["hello--"+authSecret] = "planted-app"
	e.fv.secrets["global--"+authSecret] = "planted-global"
	toml := strings.Replace(helloTOML, "ingress = \"external\"", "access = \"public\"", 1)
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", tok, deployBody(toml, "v1")); code != 200 {
		t.Fatalf("public deploy: %d %s", code, body)
	}
	if put := az.Writes()[0].Body; strings.Contains(put, authSecret) || strings.Contains(put, "planted") || strings.Contains(put, "MICROSOFT_PROVIDER_AUTHENTICATION_SECRET") {
		t.Fatalf("a planted sign-in secret reached a public app: %s", put)
	}
	e2, az2, _ := newPrivateAPI(t)
	e2.fv.secrets["global--"+authSecret] = "planted-global"
	if code, body := e2.call(t, "POST", "/v1/apps/hello/deploy", e2.is.sign("k1", claims(nil)), deployBody(privateTOML, "v1")); code != 200 {
		t.Fatalf("private deploy: %d %s", code, body)
	}
	put := az2.Writes()[0].Body
	if !hasAuthSecret(decode(t, put)) || strings.Contains(put, "planted") || strings.Contains(put, "MICROSOFT_PROVIDER_AUTHENTICATION_SECRET") {
		t.Fatalf("the sign-in secret was shadowed or exposed as an env var: %s", put)
	}
}

func (e *apiEnv) fastProvisioning() {
	e.s.waits.provisionPoll, e.s.waits.provisionWait = time.Millisecond, time.Minute
}

func provisioning(state string) string {
	return `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"private"},"properties":{"provisioningState":"` + state + `"}}`
}

func order(az *azfake.Server) []string {
	var out []string
	for _, r := range az.Requests {
		if strings.HasPrefix(r.Path, appsPath+"hello") {
			out = append(out, r.Method+" "+strings.TrimPrefix(r.Path, appsPath))
		}
	}
	return out
}

func TestDeployPrivateWaitsForProvisioning(t *testing.T) {
	t.Parallel()
	e, az, _ := newPrivateAPI(t)
	e.fastProvisioning()
	az.Then[appsPath+"hello"] = []string{"404", provisioning("InProgress"), provisioning("InProgress"), provisioning("Succeeded")}
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(privateTOML, "v1"))
	if code != 200 || !strings.Contains(body, `"created":true`) {
		t.Fatalf("first deploy of a new private app: %d %s", code, body)
	}
	got := strings.Join(order(az), ",")
	want := "GET hello,PUT hello,GET hello,GET hello,GET hello,PUT hello/authConfigs/current,PATCH hello"
	if got != want {
		t.Fatalf("calls %s, want %s", got, want)
	}
	if last := az.Writes()[len(az.Writes())-1]; external(decode(t, last.Body)) != true {
		t.Fatalf("the app was not opened after its sign-in: %s", last.Body)
	}
}

func TestDeployPrivateRetriesAuthConfig404(t *testing.T) {
	t.Parallel()
	e, az, _ := newPrivateAPI(t)
	e.fastProvisioning()
	az.FailTimes["PUT "+authPath] = 2
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(privateTOML, "v1"))
	if code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	puts := 0
	for _, r := range az.Requests {
		if r.Method == "PUT" && r.Path == authPath {
			puts++
		}
	}
	if puts != 3 {
		t.Fatalf("auth config PUTs %d, want 3 (two 404s, then created)", puts)
	}
}

func TestDeployPrivateProvisioningFailed(t *testing.T) {
	t.Parallel()
	for _, last := range []string{"Failed", "Canceled", "InProgress"} {
		e, az, _ := newPrivateAPI(t)
		e.fastProvisioning()
		az.Then[appsPath+"hello"] = []string{"404", provisioning(last), provisioning(last), provisioning(last), provisioning(last), provisioning(last)}
		if last == "InProgress" {
			e.s.waits.provisionWait = 200 * time.Millisecond
		}
		for i := 0; i < 400 && last == "InProgress"; i++ {
			az.Then[appsPath+"hello"] = append(az.Then[appsPath+"hello"], provisioning(last))
		}
		code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(privateTOML, "v1"))
		if code != 502 || !strings.Contains(body, "closed to the internet") || !strings.Contains(body, "run shipelle deploy again") {
			t.Fatalf("%s: %d %s", last, code, body)
		}
		for _, w := range az.Writes() {
			if w.Path == authPath {
				t.Fatalf("%s: auth config written before the app was provisioned", last)
			}
			if w.Path == appsPath+"hello" && external(decode(t, w.Body)) != false {
				t.Fatalf("%s: app opened: %s", last, w.Body)
			}
		}
	}
}

func TestDeployPrivateRerunRepairs(t *testing.T) {
	t.Parallel()
	e, az, _ := newPrivateAPI(t)
	e.fastProvisioning()
	az.Fail["PUT "+authPath] = 500
	if code, _ := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(privateTOML, "v1")); code != 502 {
		t.Fatalf("first deploy: %d", code)
	}
	delete(az.Fail, "PUT "+authPath)
	az.Requests = nil
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"private"},"identity":{"type":"SystemAssigned,UserAssigned","userAssignedIdentities":{"` + pullIdentity + `":{}}},"properties":{"provisioningState":"Succeeded","latestRevisionName":"hello--d1"}}`
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(privateTOML, "v2"))
	if code != 200 {
		t.Fatalf("rerun: %d %s", code, body)
	}
	w := az.Writes()
	if len(w) != 2 || w[0].Method != "PUT" || w[0].Path != authPath || w[1].Method != "PATCH" || external(decode(t, w[1].Body)) != true {
		t.Fatalf("rerun writes %+v: the auth config must be written before the app is opened", w)
	}
}

func TestDeployPrivateOnCustomSuffix(t *testing.T) {
	t.Parallel()
	e, az, g := newPrivateAPI(t, otherURI)
	az.ARM[envID] = suffixEnv
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(privateTOML, "v1")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	uris, patches := g.state()
	if len(patches) != 1 || len(uris) != 2 || uris[0] != otherURI || uris[1] != suffixCB {
		t.Fatalf("redirect URIs %v patches %d: want the callback on the environment's DNS suffix", uris, len(patches))
	}
}

func TestDeployPrivateRedeployMovesCallback(t *testing.T) {
	t.Parallel()
	e, az, g := newPrivateAPI(t, otherURI, callback)
	az.ARM[envID] = suffixEnv
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"private"},"identity":{"type":"UserAssigned","userAssignedIdentities":{"` + pullIdentity + `":{}}},"properties":{"latestRevisionName":"hello--d1"}}`
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(privateTOML, "v2")); code != 200 {
		t.Fatalf("redeploy: %d %s", code, body)
	}
	uris, patches := g.state()
	if len(patches) != 1 || len(uris) != 2 || uris[0] != otherURI || uris[1] != suffixCB {
		t.Fatalf("redirect URIs %v patches %d: the stale default-domain callback must be replaced in one write, other apps' kept", uris, len(patches))
	}
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(privateTOML, "v3")); code != 200 {
		t.Fatalf("second redeploy: %d %s", code, body)
	}
	if _, patches := g.state(); len(patches) != 1 {
		t.Fatalf("a current callback was written again: %d patches", len(patches))
	}
}

func TestDestroyRemovesCallbackOnBothDomains(t *testing.T) {
	t.Parallel()
	e, az, g := newPrivateAPI(t, otherURI, callback, suffixCB)
	az.ARM[envID] = suffixEnv
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"private"},"properties":{"environmentId":"` + envID + `"}}`
	if code, body := e.call(t, "DELETE", "/v1/apps/hello", e.is.sign("k1", claims(nil)), `{"confirm":"hello"}`); code != 200 {
		t.Fatalf("destroy: %d %s", code, body)
	}
	if uris, patches := g.state(); len(uris) != 1 || uris[0] != otherURI || len(patches) != 1 {
		t.Fatalf("callbacks left %v after %d patches", uris, len(patches))
	}
}
