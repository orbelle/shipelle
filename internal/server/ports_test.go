package server

import (
	"strings"
	"testing"
)

const portsTOML = `
[[ports]]
port = 9090
name = "grpc"

[[ports]]
port = 9091
`

const wantMappings = `[{"exposedPort":9090,"external":false,"targetPort":9090},{"exposedPort":9091,"external":false,"targetPort":9091}]`

func checkPortsOnly(t *testing.T, label string, body map[string]any) {
	t.Helper()
	in := ingressOf(body)
	if jsonOf(in["additionalPortMappings"]) != wantMappings {
		t.Fatalf("%s: additionalPortMappings %v", label, in["additionalPortMappings"])
	}
	if in["targetPort"] != float64(8080) {
		t.Fatalf("%s: main targetPort %v", label, in["targetPort"])
	}
	probes := jsonOf(body["properties"].(map[string]any)["template"].(map[string]any)["containers"].([]any)[0].(map[string]any)["probes"])
	if strings.Contains(probes, "909") || strings.Count(probes, `"port":8080`) != 2 || strings.Count(probes, `"path":"/healthz"`) != 2 {
		t.Fatalf("%s: probes %s", label, probes)
	}
}

func TestDeployPublicWithPortsKeepsDomainOnPort(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle", withDomains(certID, ""))
	az.ARM[certID] = certJSON
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML+portsTOML, "v5")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, put := onlyWrite(t, az)
	checkPortsOnly(t, "public", put)
	if ingressOf(put)["external"] != true || domainNames(domainsOf(t, put)) != helloHost+"@"+certID+"/SniEnabled" {
		t.Fatalf("public: external %v, domains %v", ingressOf(put)["external"], ingressOf(put)["customDomains"])
	}
}

func TestDeployPrivateWithPortsKeepsSignInOnPort(t *testing.T) {
	t.Parallel()
	e, az, _ := newPrivateAPI(t, otherURI)
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(privateTOML+portsTOML, "v5")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	w := az.Writes()
	if len(w) != 3 || w[1].Path != authPath {
		t.Fatalf("writes: %+v", w)
	}
	put, patch := decode(t, w[0].Body), decode(t, w[2].Body)
	checkPortsOnly(t, "private put", put)
	if external(put) != false || !hasAuthSecret(put) {
		t.Fatalf("private: opened before sign-in: %s", w[0].Body)
	}
	if jsonOf(configOf(patch)["ingress"].(map[string]any)["additionalPortMappings"]) != wantMappings || external(patch) != true {
		t.Fatalf("private: the opening patch lost the ports or stayed closed: %s", w[2].Body)
	}
}

func TestDeployInternalWithPorts(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	toml := strings.Replace(helloTOML, `ingress = "external"`, `access = "internal"`, 1) + portsTOML
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(toml, "v5")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, put := onlyWrite(t, az)
	checkPortsOnly(t, "internal", put)
	if ingressOf(put)["external"] != false {
		t.Fatalf("internal: external %v", ingressOf(put)["external"])
	}
}

func TestDeployWithoutPortsClearsThem(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v6")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, put := onlyWrite(t, az)
	if m, ok := ingressOf(put)["additionalPortMappings"].([]any); !ok || len(m) != 0 {
		t.Fatalf("a deploy without ports must send additionalPortMappings: [], got %v", ingressOf(put)["additionalPortMappings"])
	}
}
