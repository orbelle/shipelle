package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/azfake"
)

const (
	certPath   = "/providers/Microsoft.App/managedEnvironments/dev-cae/certificates/shipelle-example-org-wildcard"
	certID     = azfake.GroupPath + certPath
	oldCertID  = azfake.GroupPath + "/providers/Microsoft.App/managedEnvironments/dev-cae/certificates/shipelle-example-org-old"
	certJSON   = `{"name":"shipelle-example-org-wildcard","properties":{"subjectName":"CN=*.shipelle.example.org","subjectAlternativeNames":["*.shipelle.example.org","shipelle.example.org"]}}`
	appHostCB  = "https://hello.shipelle.example.org/.auth/login/aad/callback"
	helloHost  = "hello.shipelle.example.org"
	otherHosts = `[{"name":"hello.example.org","bindingType":"SniEnabled","certificateId":"/c/other"}]`
)

func withDomains(id, domain string) func(*Server) {
	return func(s *Server) {
		s.Domains = Domains{CertificateID: id, Domain: domain}
	}
}

func domainServer(t *testing.T, id, domain string) (*Server, *azfake.Server) {
	az := azfake.New(t)
	scope := azfake.Scope
	return &Server{Env: "dev", ARM: arm.Client{BaseURL: az.URL, Scope: scope, Tokens: auth.Static("tok"), HTTP: az.Client()}, Domains: Domains{CertificateID: id, Domain: domain}}, az
}

func ingressOf(body map[string]any) map[string]any {
	return configOf(body)["ingress"].(map[string]any)
}

func domainsOf(t *testing.T, body map[string]any) []customDomain {
	t.Helper()
	raw, ok := ingressOf(body)["customDomains"]
	if !ok {
		return nil
	}
	b, _ := json.Marshal(raw)
	var out []customDomain
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func domainNames(ds []customDomain) string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Name+"@"+d.CertificateID+"/"+d.BindingType)
	}
	return strings.Join(out, ",")
}

func TestAppDomain(t *testing.T) {
	t.Parallel()
	unset, _ := domainServer(t, "", "")
	if ad, err := unset.appDomain(t.Context()); err != nil || ad.on() {
		t.Fatalf("off without a certificate: %+v %v", ad, err)
	}
	s, az := domainServer(t, certID, "")
	az.ARM[certID] = certJSON
	ad, err := s.appDomain(t.Context())
	if err != nil || ad.domain != "shipelle.example.org" || ad.certID != certID || ad.host("hello") != helloHost {
		t.Fatalf("from the certificate: %+v %v", ad, err)
	}
	az.ARM[certID] = `{"properties":{"subjectName":"CN=shipelle.example.org","subjectAlternativeNames":["shipelle.example.org","*.shipelle.example.org"]}}`
	if ad, err := s.appDomain(t.Context()); err != nil || ad.domain != "shipelle.example.org" {
		t.Fatalf("from a subject alternative name: %+v %v", ad, err)
	}
	az.ARM[certID] = `{"properties":{"subjectName":"CN=shipelle.example.org"}}`
	if _, err := s.appDomain(t.Context()); err == nil || !strings.Contains(err.Error(), "not a wildcard certificate") {
		t.Fatalf("not a wildcard: %v", err)
	}
	delete(az.ARM, certID)
	if _, err := s.appDomain(t.Context()); err == nil || !strings.Contains(err.Error(), "SHIPELLE_WILDCARD_CERTIFICATE_ID") {
		t.Fatalf("missing certificate: %v", err)
	}
	outside, _ := domainServer(t, "/subscriptions/x/resourceGroups/other-rg"+certPath, "")
	if _, err := outside.appDomain(t.Context()); err == nil || !strings.Contains(err.Error(), "not in the environment's resource group") {
		t.Fatalf("certificate outside the resource group: %v", err)
	}
	override, az3 := domainServer(t, certID, "Shipelle.Example.Com.")
	if ad, err := override.appDomain(t.Context()); err != nil || ad.domain != "shipelle.example.com" || len(az3.Requests) != 0 {
		t.Fatalf("SHIPELLE_APP_DOMAIN: %+v %v %v", ad, err, az3.Requests)
	}
}

func TestCustomDomainLists(t *testing.T) {
	t.Parallel()
	existing := []customDomain{
		{Name: "Hello.shipelle.example.org", BindingType: "SniEnabled", CertificateID: oldCertID},
		{Name: "hello.example.org", BindingType: "SniEnabled", CertificateID: "/c/other"},
	}
	if got := domainNames(boundDomains(helloHost, certID, existing)); got != helloHost+"@"+certID+"/SniEnabled,hello.example.org@/c/other/SniEnabled" {
		t.Fatalf("bound: %s", got)
	}
	if got := domainNames(withoutHost(helloHost, existing)); got != "hello.example.org@/c/other/SniEnabled" {
		t.Fatalf("without: %s", got)
	}
	if isBound(helloHost, certID, existing) || !isBound(helloHost, oldCertID, existing) || isBound(helloHost, certID, nil) {
		t.Fatal("isBound")
	}
	if isBound(helloHost, certID, []customDomain{{Name: helloHost, BindingType: "Disabled", CertificateID: certID}}) {
		t.Fatal("a disabled binding counts as bound")
	}
}

func TestDeployPublicBindsAppDomain(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle", withDomains(certID, ""))
	az.ARM[certID] = certJSON
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v1"))
	if code != 200 || !strings.Contains(body, `"url":"https://hello.shipelle.example.org"`) {
		t.Fatalf("deploy: %d %s", code, body)
	}
	req, put := onlyWrite(t, az)
	if req.Method != "PUT" || ingressOf(put)["external"] != true {
		t.Fatalf("write: %s %s", req.Method, req.Body)
	}
	if got := domainNames(domainsOf(t, put)); got != helloHost+"@"+certID+"/SniEnabled" {
		t.Fatalf("custom domains: %s", got)
	}
}

func TestDeployRebindsAndKeepsOtherDomains(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle", withDomains(certID, ""))
	az.ARM[certID] = certJSON
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"public"},"identity":{"type":"SystemAssigned,UserAssigned","userAssignedIdentities":{"` + pullIdentity + `":{}}},"properties":{"latestRevisionName":"hello--d1","configuration":{"ingress":{"external":true,"customDomains":[{"name":"hello.shipelle.example.org","bindingType":"SniEnabled","certificateId":"` + oldCertID + `"},{"name":"hello.example.org","bindingType":"SniEnabled","certificateId":"/c/other"}]}}}}`
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v2")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, patch := onlyWrite(t, az)
	if got := domainNames(domainsOf(t, patch)); got != helloHost+"@"+certID+"/SniEnabled,hello.example.org@/c/other/SniEnabled" {
		t.Fatalf("custom domains: %s", got)
	}
}

func TestDeployInternalHasNoAppDomain(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle", withDomains(certID, ""))
	az.ARM[certID] = certJSON
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"public"},"identity":{"type":"SystemAssigned,UserAssigned","userAssignedIdentities":{"` + pullIdentity + `":{}}},"properties":{"latestRevisionName":"hello--d1","configuration":{"ingress":{"external":true,"customDomains":[{"name":"hello.shipelle.example.org","bindingType":"SniEnabled","certificateId":"` + certID + `"}]}}}}`
	internal := strings.Replace(helloTOML, `ingress = "external"`, `ingress = "internal"`, 1)
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(internal, "v2"))
	if code != 200 || !strings.Contains(body, `"url":""`) {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, patch := onlyWrite(t, az)
	ds := domainsOf(t, patch)
	if ingressOf(patch)["external"] != false || ds == nil || len(ds) != 0 {
		t.Fatalf("an internal app keeps its <app>.<domain> binding: %v", ingressOf(patch))
	}
}

func TestDeployWithoutCertificateKeepsBindings(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"public"},"identity":{"type":"SystemAssigned,UserAssigned","userAssignedIdentities":{"` + pullIdentity + `":{}}},"properties":{"latestRevisionName":"hello--d1","configuration":{"ingress":{"external":true,"customDomains":` + otherHosts + `}}}}`
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v2"))
	if code != 200 || !strings.Contains(body, `"url":""`) {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, patch := onlyWrite(t, az)
	if got := domainNames(domainsOf(t, patch)); got != "hello.example.org@/c/other/SniEnabled" {
		t.Fatalf("custom domains: %s", got)
	}
	fresh, az2 := newDeployAPI(t, "shipelle")
	if code, _ := fresh.call(t, "POST", "/v1/apps/hello/deploy", fresh.is.sign("k1", claims(nil)), deployBody(helloTOML, "v1")); code != 200 {
		t.Fatal("deploy without a certificate")
	}
	if _, put := onlyWrite(t, az2); domainsOf(t, put) != nil {
		t.Fatalf("custom domains without a certificate: %v", ingressOf(put))
	}
}

func TestDeployBrokenCertificateRefuses(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle", withDomains(certID, ""))
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v1"))
	if code != 502 || !strings.Contains(body, "SHIPELLE_WILDCARD_CERTIFICATE_ID") {
		t.Fatalf("deploy: %d %s", code, body)
	}
	if len(az.Writes()) != 0 {
		t.Fatalf("writes: %+v", az.Writes())
	}
}

func TestDeployPrivateBindsWhenItOpens(t *testing.T) {
	t.Parallel()
	g := newFakeGraph(t, otherURI)
	e, az := newDeployAPI(t, "shipelle", withEntra(g), withDomains(certID, ""))
	e.fv.secrets[DefaultEntraSecret] = "entra-secret"
	az.ARM[certID] = certJSON
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(privateTOML, "v1"))
	if code != 200 || !strings.Contains(body, `"url":"https://hello.shipelle.example.org"`) {
		t.Fatalf("deploy: %d %s", code, body)
	}
	w := az.Writes()
	if len(w) != 3 || w[0].Method != "PUT" || w[2].Method != "PATCH" {
		t.Fatalf("writes: %+v", w)
	}
	put, open := decode(t, w[0].Body), decode(t, w[2].Body)
	if external(put) != false || len(domainsOf(t, put)) != 0 {
		t.Fatalf("the closed app is bound: %v", ingressOf(put))
	}
	if external(open) != true || domainNames(domainsOf(t, open)) != helloHost+"@"+certID+"/SniEnabled" {
		t.Fatalf("the opened app: %v", ingressOf(open))
	}
	uris, _ := g.state()
	if got := strings.Join(uris, ","); got != otherURI+","+appHostCB {
		t.Fatalf("callbacks: %s", got)
	}
}

func TestDeployPrivateDropsDefaultDomainCallback(t *testing.T) {
	t.Parallel()
	for name, env := range map[string]string{
		"default domain only": `{"name":"dev-cae","properties":{"defaultDomain":"example.westeurope.azurecontainerapps.io"}}`,
		"same DNS suffix":     suffixEnv,
	} {
		t.Run(name, func(t *testing.T) {
			g := newFakeGraph(t, otherURI, callback)
			e, az := newDeployAPI(t, "shipelle", withEntra(g), withDomains(certID, ""))
			e.fv.secrets[DefaultEntraSecret] = "entra-secret"
			az.ARM[certID] = certJSON
			az.ARM[envID] = env
			az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"private"},"properties":{"latestRevisionName":"hello--d1","configuration":{"ingress":{"external":true}}}}`
			if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(privateTOML, "v2")); code != 200 {
				t.Fatalf("deploy: %d %s", code, body)
			}
			uris, patches := g.state()
			if got := strings.Join(uris, ","); got != otherURI+","+appHostCB || len(patches) != 1 {
				t.Fatalf("callbacks: %s after %d patches", got, len(patches))
			}
		})
	}
}

func TestDestroyDropsAppDomainCallback(t *testing.T) {
	t.Parallel()
	g := newFakeGraph(t, otherURI, appHostCB, callback)
	e, az := newDeployAPI(t, "shipelle", withEntra(g), withDomains(certID, ""))
	az.ARM[certID] = certJSON
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"private"},"properties":{"environmentId":"` + envID + `","configuration":{"ingress":{"external":true,"customDomains":[{"name":"hello.shipelle.example.org","bindingType":"SniEnabled","certificateId":"` + certID + `"}]}}}}`
	code, body := e.call(t, "DELETE", "/v1/apps/hello", e.is.sign("k1", claims(nil)), `{"confirm":"hello"}`)
	if code != 200 {
		t.Fatalf("destroy: %d %s", code, body)
	}
	uris, _ := g.state()
	if got := strings.Join(uris, ","); got != otherURI {
		t.Fatalf("callbacks left: %s", got)
	}
	var writes []string
	for _, w := range az.Writes() {
		writes = append(writes, w.Method+" "+strings.TrimPrefix(w.Path, azfake.GroupPath))
	}
	if got := strings.Join(writes, ","); got != "DELETE /providers/Microsoft.App/containerApps/hello" {
		t.Fatalf("destroy writes more than the app: %s", got)
	}
}

func TestSyncDomains(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle", withDomains(certID, ""))
	az.ARM[certID] = certJSON
	bound := func(id string) string {
		return `[{"name":"NAME.shipelle.example.org","bindingType":"SniEnabled","certificateId":"` + id + `"}]`
	}
	app := func(name, managed string, external bool, domains string) string {
		ext := "false"
		if external {
			ext = "true"
		}
		return `{"name":"` + name + `","tags":{"ManagedBy":"` + managed + `"},"properties":{"configuration":{"ingress":{"external":` + ext + `,"customDomains":` + strings.ReplaceAll(domains, "NAME", name) + `}}}}`
	}
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = `{"value":[` + strings.Join([]string{
		app("web", "shipelle", true, "[]"),
		app("same", "shipelle", true, bound(certID)),
		app("old", "shipelle", true, bound(oldCertID)),
		app("api", "shipelle", false, "[]"),
		app("shipelle", "terraform", true, "[]"),
		app("infra", "terraform", true, "[]"),
	}, ",") + `]}`
	for _, n := range []string{"web", "old"} {
		az.ARM[appsPath+n] = "{}"
	}
	tok := e.is.sign("k1", claims(nil))
	code, body := e.call(t, "POST", "/v1/domains/sync", tok, "")
	if code != 200 {
		t.Fatalf("sync: %d %s", code, body)
	}
	var res struct {
		Domain string              `json:"domain"`
		Apps   []map[string]string `json:"apps"`
		Failed int                 `json:"failed"`
	}
	_ = json.Unmarshal([]byte(body), &res)
	var states []string
	for _, a := range res.Apps {
		states = append(states, a["app"]+"="+a["state"])
	}
	if res.Domain != "shipelle.example.org" || res.Failed != 0 || strings.Join(states, ",") != "api=skipped,old=bound,same=unchanged,web=bound" {
		t.Fatalf("result: %s", body)
	}
	w := az.Writes()
	if len(w) != 2 || w[0].Path != appsPath+"old" || w[1].Path != appsPath+"web" || w[0].Method != "PATCH" {
		t.Fatalf("writes: %+v", w)
	}
	for i, name := range []string{"old", "web"} {
		got := domainNames(domainsOf(t, decode(t, w[i].Body)))
		if got != name+".shipelle.example.org@"+certID+"/SniEnabled" {
			t.Errorf("%s: %s", name, got)
		}
		var patch map[string]any
		_ = json.Unmarshal([]byte(w[i].Body), &patch)
		if cfg := configOf(patch); len(cfg) != 1 || len(cfg["ingress"].(map[string]any)) != 1 {
			t.Errorf("%s: the patch touches more than the custom domains: %s", name, w[i].Body)
		}
	}
	if !strings.Contains(e.logs.String(), `"msg":"domains.sync","caller":"dev@example.com"`) {
		t.Fatalf("no audit line:\n%s", e.logs.String())
	}
	if code, _ := e.call(t, "POST", "/v1/domains/sync", e.is.sign("k1", claims(outsider)), ""); code != 403 {
		t.Fatalf("outsider: %d", code)
	}
	off, _ := newDeployAPI(t, "shipelle")
	if code, body := off.call(t, "POST", "/v1/domains/sync", off.is.sign("k1", claims(nil)), ""); code != 409 || !strings.Contains(body, "SHIPELLE_WILDCARD_CERTIFICATE_ID") {
		t.Fatalf("without a certificate: %d %s", code, body)
	}
}

func TestSyncDomainsRegistersPrivateCallbacks(t *testing.T) {
	t.Parallel()
	cb := func(app string) string { return "https://" + app + ".shipelle.example.org/.auth/login/aad/callback" }
	azureCB := func(app string) string { return strings.Replace(callback, "hello", app, 1) }
	g := newFakeGraph(t, otherURI, cb("done"), azureCB("stale"), cb("stale"), azureCB("bare"), azureCB("web"))
	e, az := newDeployAPI(t, "shipelle", withEntra(g), withDomains(certID, ""))
	az.ARM[certID] = certJSON
	app := func(name, access string, bound bool) string {
		domains := "[]"
		if bound {
			domains = `[{"name":"` + name + `.shipelle.example.org","bindingType":"SniEnabled","certificateId":"` + certID + `"}]`
		}
		return `{"name":"` + name + `","tags":{"ManagedBy":"shipelle","Access":"` + access + `"},"properties":{"environmentId":"` + envID + `","configuration":{"ingress":{"external":true,"customDomains":` + domains + `}}}}`
	}
	list := azfake.GroupPath + "/providers/Microsoft.App/containerApps"
	az.ARM[list] = `{"value":[` + strings.Join([]string{app("fresh", "private", false), app("bare", "private", true), app("done", "private", true), app("stale", "private", true), app("web", "public", false)}, ",") + `]}`
	for _, n := range []string{"fresh", "web"} {
		az.ARM[appsPath+n] = "{}"
	}
	sync := func() (string, int) {
		t.Helper()
		code, body := e.call(t, "POST", "/v1/domains/sync", e.is.sign("k1", claims(nil)), "")
		if code != 200 {
			t.Fatalf("sync: %d %s", code, body)
		}
		var res struct {
			Apps   []map[string]string `json:"apps"`
			Failed int                 `json:"failed"`
		}
		_ = json.Unmarshal([]byte(body), &res)
		var got []string
		for _, a := range res.Apps {
			got = append(got, a["app"]+"="+a["state"]+"/"+a["callback"])
		}
		return strings.Join(got, ","), res.Failed
	}
	got, failed := sync()
	if failed != 0 || got != "bare=unchanged/registered,done=unchanged/present,fresh=bound/registered,stale=unchanged/registered,web=bound/" {
		t.Fatalf("first sync: %s failed %d", got, failed)
	}
	uris, patches := g.state()
	if strings.Join(uris, ",") != strings.Join([]string{otherURI, cb("done"), cb("stale"), azureCB("web"), cb("bare"), cb("fresh")}, ",") || len(patches) != 3 {
		t.Fatalf("redirect URIs %v after %d patches", uris, len(patches))
	}
	var writes []string
	for _, w := range az.Writes() {
		writes = append(writes, w.Method+" "+strings.TrimPrefix(w.Path, appsPath))
	}
	if strings.Join(writes, ",") != "PATCH fresh,PATCH web" {
		t.Fatalf("ARM writes: %v", writes)
	}
	az.ARM[list] = `{"value":[` + strings.Join([]string{app("fresh", "private", true), app("bare", "private", true), app("done", "private", true), app("stale", "private", true), app("web", "public", true)}, ",") + `]}`
	got, failed = sync()
	if failed != 0 || got != "bare=unchanged/present,done=unchanged/present,fresh=unchanged/present,stale=unchanged/present,web=unchanged/" {
		t.Fatalf("second sync: %s failed %d", got, failed)
	}
	if _, again := g.state(); len(again) != 3 || len(az.Writes()) != 2 {
		t.Fatalf("the second sync wrote: %d graph patches, %d ARM writes", len(again), len(az.Writes()))
	}
	if !strings.Contains(e.logs.String(), `"callbacks":["bare","fresh","stale"]`) {
		t.Fatalf("audit lacks the registered callbacks:\n%s", e.logs.String())
	}
}

func TestSyncDomainsCallbackFailure(t *testing.T) {
	t.Parallel()
	g := newFakeGraph(t)
	e, az := newDeployAPI(t, "shipelle", withEntra(g), withDomains(certID, ""), func(s *Server) { s.Entra.Graph.Tokens = staticTokens("wrong") })
	az.ARM[certID] = certJSON
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = `{"value":[{"name":"priv","tags":{"ManagedBy":"shipelle","Access":"private"},"properties":{"environmentId":"` + envID + `","configuration":{"ingress":{"external":true,"customDomains":[{"name":"priv.shipelle.example.org","bindingType":"SniEnabled","certificateId":"` + certID + `"}]}}}}]}`
	code, body := e.call(t, "POST", "/v1/domains/sync", e.is.sign("k1", claims(nil)), "")
	if code != 200 || !strings.Contains(body, `"failed":1`) || !strings.Contains(body, "registering the sign-in callback") {
		t.Fatalf("sync: %d %s", code, body)
	}
	noEntra, az2 := newDeployAPI(t, "shipelle", withDomains(certID, ""))
	az2.ARM[certID] = certJSON
	az2.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"]
	if code, body := noEntra.call(t, "POST", "/v1/domains/sync", noEntra.is.sign("k1", claims(nil)), ""); code != 200 || !strings.Contains(body, `"callback":"no registration"`) || !strings.Contains(body, `"failed":0`) {
		t.Fatalf("without a registration: %d %s", code, body)
	}
}
