package server

import (
	"encoding/json"
	"strings"
	"testing"
)

const (
	boxIdentity   = "/subscriptions/dev/resourceGroups/dev-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/box-agent"
	otherIdentity = "/subscriptions/dev/resourceGroups/dev-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/other-agent"
)

func withIdentities(ids ...string) func(*Server) {
	return func(s *Server) {
		m := map[string]string{}
		for _, id := range ids {
			m[strings.ToLower(identityName(id))] = id
		}
		s.AppIdentities = m
	}
}

func namingIdentities(names ...string) string {
	quoted, _ := json.Marshal(names)
	return strings.Replace(helloTOML, "[scale]", "identities = "+string(quoted)+"\n\n[scale]", 1)
}

func userAssigned(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	id, ok := body["identity"].(map[string]any)
	if !ok {
		t.Fatalf("no identity block: %v", body)
	}
	if id["type"] != "SystemAssigned,UserAssigned" {
		t.Fatalf("identity type: %v", id["type"])
	}
	return id["userAssignedIdentities"].(map[string]any)
}

func TestParseAppIdentities(t *testing.T) {
	t.Parallel()
	got, err := ParseAppIdentities(" " + boxIdentity + " , " + otherIdentity + ",")
	if err != nil || len(got) != 2 || got["box-agent"] != boxIdentity || got["other-agent"] != otherIdentity {
		t.Fatalf("parse: %v %v", got, err)
	}
	if got, err := ParseAppIdentities(""); err != nil || len(got) != 0 {
		t.Fatalf("unset: %v %v", got, err)
	}
	for _, bad := range []string{"box-agent", "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Storage/storageAccounts/box", boxIdentity + "/extra"} {
		if _, err := ParseAppIdentities(bad); err == nil || !strings.Contains(err.Error(), AppIdentitiesSetting) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, err := ParseAppIdentities(boxIdentity + "," + strings.ToUpper(boxIdentity)); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("duplicate: %v", err)
	}
}

func TestConfigAppIdentities(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		"SHIPELLE_SERVER_VAULT_URL": "https://kv", "SHIPELLE_SERVER_ENV": "dev", "AZURE_CLIENT_ID": "mi",
		"SHIPELLE_SERVER_SUBSCRIPTION": "sub", "SHIPELLE_SERVER_RESOURCE_GROUP": "rg", "SHIPELLE_SERVER_PUBLIC_URL": "https://shipelle.example.com", "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN": testDomain, "SHIPELLE_SERVER_REGISTRY": testRegistry, "SHIPELLE_SERVER_STORAGE_ACCOUNT": testStorageAccount, "SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX": testAudiencePrefix,
	}
	get := func(k string) string { return env[k] }
	c, err := ConfigFromEnv(get)
	if err != nil || c.AppIdentities != "" || len(c.AppIdentityMap()) != 0 {
		t.Fatalf("default: %v %v", c.AppIdentities, err)
	}
	env[AppIdentitiesSetting] = boxIdentity
	if c, err = ConfigFromEnv(get); err != nil || c.AppIdentityMap()["box-agent"] != boxIdentity {
		t.Fatalf("set: %v %v", c.AppIdentityMap(), err)
	}
	env[AppIdentitiesSetting] = "not-an-id"
	if _, err := ConfigFromEnv(get); err == nil || !strings.Contains(err.Error(), AppIdentitiesSetting) {
		t.Fatalf("malformed: %v", err)
	}
}

func TestDeployAttachesNamedIdentityToANewApp(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle", withIdentities(boxIdentity, otherIdentity))
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(namingIdentities("box-agent"), "v1"))
	if code != 200 || !strings.Contains(body, `"identities":["box-agent"]`) {
		t.Fatalf("deploy: %d %s", code, body)
	}
	req, put := onlyWrite(t, az)
	ids := userAssigned(t, put)
	if req.Method != "PUT" || len(ids) != 2 || ids[pullIdentity] == nil || ids[boxIdentity] == nil {
		t.Fatalf("identities: %s %v", req.Method, ids)
	}
	if !strings.Contains(e.logs.String(), `"identities":["box-agent"]`) {
		t.Fatalf("audit:\n%s", e.logs.String())
	}
}

func TestDeployAddsNamedIdentityToAnExistingApp(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle", withIdentities(boxIdentity))
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"identity":{"type":"SystemAssigned,UserAssigned","principalId":"p","userAssignedIdentities":{"` + pullIdentity + `":{},"/x/kept":{}}},"properties":{"latestRevisionName":"hello--d1"}}`
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(namingIdentities("Box-Agent"), "v2"))
	if code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	req, patch := onlyWrite(t, az)
	ids := userAssigned(t, patch)
	if req.Method != "PATCH" || len(ids) != 3 || ids[pullIdentity] == nil || ids[boxIdentity] == nil || ids["/x/kept"] == nil {
		t.Fatalf("identities: %s %v", req.Method, ids)
	}
}

func TestDeployKeepsNamedIdentityOnRedeploy(t *testing.T) {
	t.Parallel()
	for _, toml := range []string{namingIdentities("box-agent"), helloTOML} {
		e, az := newDeployAPI(t, "shipelle", withIdentities(boxIdentity))
		az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"identity":{"type":"SystemAssigned,UserAssigned","principalId":"p","userAssignedIdentities":{"` + pullIdentity + `":{},"` + strings.ToUpper(boxIdentity) + `":{}}},"properties":{"latestRevisionName":"hello--d1"}}`
		code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(toml, "v3"))
		if code != 200 {
			t.Fatalf("deploy: %d %s", code, body)
		}
		req, patch := onlyWrite(t, az)
		if req.Method != "PATCH" || patch["identity"] != nil {
			t.Fatalf("a redeploy changes identities that are already attached: %s", req.Body)
		}
	}
}

func TestDeployRefusesIdentityOffTheAllowList(t *testing.T) {
	t.Parallel()
	for name, opts := range map[string][]func(*Server){
		"another allowed": {withIdentities(otherIdentity)},
		"none allowed":    nil,
	} {
		e, az := newDeployAPI(t, "shipelle", opts...)
		code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(namingIdentities("box-agent"), "v1"))
		if code != 400 || !strings.Contains(body, "box-agent is not on this shipelle server's allow list for env dev") || !strings.Contains(body, AppIdentitiesSetting) {
			t.Fatalf("%s: %d %s", name, code, body)
		}
		if name == "none allowed" && !strings.Contains(body, "it allows none") || name == "another allowed" && !strings.Contains(body, "it allows other-agent") {
			t.Fatalf("%s: %s", name, body)
		}
		if len(az.Writes()) != 0 {
			t.Fatalf("%s: ARM written: %+v", name, az.Writes())
		}
	}
}
