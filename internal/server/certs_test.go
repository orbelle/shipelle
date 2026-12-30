package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/azfake"
)

const (
	ownDomain    = "www.example.net"
	ownCB        = "https://www.example.net/.auth/login/aad/callback"
	helloFQDN    = "hello.example.westeurope.azurecontainerapps.io"
	analysisPath = appsPath + "hello/listCustomHostNameAnalysis"
	certEnv      = `{"name":"dev-cae","location":"westeurope","properties":{"defaultDomain":"example.westeurope.azurecontainerapps.io","staticIp":"192.0.2.7"}}`
	inPlace      = `{"customDomainVerificationTest":"Passed","cNameRecords":["` + helloFQDN + `"]}`
)

func ownCertPath(domain string) string {
	return azfake.GroupPath + managedCertPath(environmentPath(envID), domain)
}

func certAppJSON(access, domains string) string {
	external := "true"
	if access == "internal" {
		external = "false"
	}
	return `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"` + access + `"},"identity":{"type":"SystemAssigned,UserAssigned","userAssignedIdentities":{"` + pullIdentity + `":{}}},"properties":{"environmentId":"` + envID + `","latestRevisionName":"hello--d1","customDomainVerificationId":"VERIFY","configuration":{"ingress":{"external":` + external + `,"fqdn":"` + helloFQDN + `","customDomains":` + domains + `}}}}`
}

func newCertAPI(t *testing.T, access, domains string, uris ...string) (*apiEnv, *azfake.Server, *fakeGraph) {
	g := newFakeGraph(t, uris...)
	e, az := newDeployAPI(t, "shipelle", withEntra(g), withDomains(certID, ""))
	e.fv.secrets[DefaultEntraSecret] = "entra-secret"
	az.Merge = true
	az.ARM[certID] = certJSON
	az.ARM[envID] = certEnv
	az.ARM[appsPath+"hello"] = certAppJSON(access, domains)
	az.ARM[analysisPath] = inPlace
	return e, az, g
}

func (e *apiEnv) cert(t *testing.T, method, domain string) (int, certResult, string) {
	t.Helper()
	code, body := e.call(t, method, "/v1/apps/hello/certs/"+domain, e.is.sign("k1", claims(nil)), "")
	var res certResult
	_ = json.Unmarshal([]byte(body), &res)
	return code, res, body
}

func setIssued(t *testing.T, az *azfake.Server, domain, state string) {
	t.Helper()
	cert := decode(t, az.ARM[ownCertPath(domain)])
	cert["properties"].(map[string]any)["provisioningState"] = state
	b, _ := json.Marshal(cert)
	az.ARM[ownCertPath(domain)] = string(b)
}

func changes(az *azfake.Server) []string {
	var out []string
	for _, w := range az.Writes() {
		if w.Path != analysisPath {
			out = append(out, w.Method+" "+strings.TrimPrefix(w.Path, azfake.GroupPath))
		}
	}
	return out
}

func boundOn(t *testing.T, az *azfake.Server) string {
	t.Helper()
	return domainNames(domainsOf(t, decode(t, az.ARM[appsPath+"hello"])))
}

func addOwnDomain(t *testing.T, e *apiEnv, az *azfake.Server) certResult {
	t.Helper()
	if code, res, body := e.cert(t, "POST", ownDomain); code != 200 || res.State != certPending {
		t.Fatalf("first add: %d %s", code, body)
	}
	setIssued(t, az, ownDomain, "Pending")
	if code, res, body := e.cert(t, "POST", ownDomain); code != 200 || res.State != certPending {
		t.Fatalf("add while the certificate is made: %d %s", code, body)
	}
	setIssued(t, az, ownDomain, "Succeeded")
	code, res, body := e.cert(t, "POST", ownDomain)
	if code != 200 || res.State != certBound {
		t.Fatalf("add with the certificate made: %d %s", code, body)
	}
	return res
}

const ownBinding = `{"name":"www.example.net","bindingType":"SniEnabled","certificateId":"CERT"}`

func ownBound() string { return strings.Replace(ownBinding, "CERT", ownCertPath(ownDomain), 1) }

func ownName() string { return ownDomain + "@" + ownCertPath(ownDomain) + "/SniEnabled" }

const ownCertJSON = `{"location":"westeurope","tags":{"ManagedBy":"shipelle","App":"hello"},"properties":{"provisioningState":"Succeeded"}}`

func TestCertsAddBindsTheDomainWithItsCertificate(t *testing.T) {
	t.Parallel()
	e, az, g := newCertAPI(t, "public", otherHosts, otherURI)
	addOwnDomain(t, e, az)
	if got := boundOn(t, az); got != "hello.example.org@/c/other/SniEnabled,"+ownName() {
		t.Fatalf("domains: %s", got)
	}
	want := []string{"PATCH " + appPath("hello"), "PUT " + strings.TrimPrefix(ownCertPath(ownDomain), azfake.GroupPath), "PATCH " + appPath("hello")}
	if got := changes(az); !slices.Equal(got, want) {
		t.Fatalf("changes: %v", got)
	}
	for _, w := range az.Writes() {
		if w.Path == analysisPath && !strings.Contains(w.Query, "customHostname="+ownDomain) {
			t.Fatalf("the check names no domain: %s", w.Query)
		}
		if w.Method == "PUT" {
			body := decode(t, w.Body)
			props, tags := body["properties"].(map[string]any), body["tags"].(map[string]any)
			if body["location"] != "westeurope" || props["subjectName"] != ownDomain || props["domainControlValidation"] != "CNAME" || tags["ManagedBy"] != "shipelle" || tags["App"] != "hello" {
				t.Fatalf("certificate: %s", w.Body)
			}
		}
	}
	if code, res, body := e.cert(t, "POST", strings.ToUpper(ownDomain)); code != 200 || res.State != certBound || len(changes(az)) != 3 {
		t.Fatalf("a second add: %d %s %v", code, body, changes(az))
	}
	if uris, _ := g.state(); !slices.Equal(uris, []string{otherURI}) {
		t.Fatalf("a public app has a callback: %v", uris)
	}
	if !strings.Contains(e.logs.String(), `"msg":"certs.add","caller":"dev@example.com"`) {
		t.Fatalf("no audit line:\n%s", e.logs.String())
	}
}

func TestCertsAddWithoutRecordsPrintsThemAndChangesNothing(t *testing.T) {
	t.Parallel()
	cname := certRecord{"CNAME", ownDomain, helloFQDN}
	txt := certRecord{"TXT", "asuid." + ownDomain, "VERIFY"}
	for name, c := range map[string]struct {
		domain, seen string
		want         []certRecord
	}{
		"none":               {ownDomain, `{"customDomainVerificationTest":"Failed"}`, []certRecord{cname, txt}},
		"only the CNAME":     {ownDomain, `{"customDomainVerificationTest":"Failed","cNameRecords":["` + helloFQDN + `"]}`, []certRecord{cname, txt}},
		"only the TXT":       {ownDomain, `{"customDomainVerificationTest":"Passed"}`, []certRecord{cname, txt}},
		"a proxy in between": {ownDomain, `{"customDomainVerificationTest":"Passed","cNameRecords":["proxy.example.org"],"aRecords":["192.0.2.7"]}`, []certRecord{cname, txt}},
		"the root":           {"example.co.uk", `{"customDomainVerificationTest":"Failed"}`, []certRecord{{"A", "example.co.uk", "192.0.2.7"}, {"TXT", "asuid.example.co.uk", "VERIFY"}}},
	} {
		t.Run(name, func(t *testing.T) {
			e, az, g := newCertAPI(t, "private", "[]", otherURI)
			az.ARM[analysisPath] = c.seen
			code, res, body := e.cert(t, "POST", c.domain)
			if code != 200 || res.State != certRecords || !slices.Equal(res.Records, c.want) || res.Reason == "" {
				t.Fatalf("add: %d %s", code, body)
			}
			if got := changes(az); len(got) != 0 {
				t.Fatalf("changed Azure: %v", got)
			}
			if _, patches := g.state(); len(patches) != 0 {
				t.Fatalf("changed the registration: %v", patches)
			}
		})
	}
}

func TestCertsAddRootDomainIsValidatedOverHTTP(t *testing.T) {
	t.Parallel()
	e, az, _ := newCertAPI(t, "public", "[]")
	az.ARM[analysisPath] = `{"customDomainVerificationTest":"Passed","aRecords":["192.0.2.7"]}`
	if code, res, body := e.cert(t, "POST", "example.net"); code != 200 || res.State != certPending {
		t.Fatalf("add: %d %s", code, body)
	}
	if got := az.ARM[ownCertPath("example.net")]; !strings.Contains(got, `"domainControlValidation":"HTTP"`) {
		t.Fatalf("certificate: %s", got)
	}
}

func TestCertsAddPrivateAppSignsInAtTheDomain(t *testing.T) {
	t.Parallel()
	e, az, g := newCertAPI(t, "private", "[]", otherURI, appHostCB)
	if res := addOwnDomain(t, e, az); res.Callback != callbackRegistered {
		t.Fatalf("callback: %q", res.Callback)
	}
	if uris, _ := g.state(); !slices.Equal(uris, []string{otherURI, appHostCB, ownCB}) {
		t.Fatalf("callbacks: %v", uris)
	}
}

func TestAnAddedDomainStays(t *testing.T) {
	t.Parallel()
	publicTOML := helloTOML
	for name, c := range map[string]struct {
		access, toml string
		before, want []string
	}{
		"private":        {"private", privateTOML, []string{otherURI, appHostCB, ownCB}, []string{otherURI, appHostCB, ownCB}},
		"public":         {"public", publicTOML, []string{otherURI}, []string{otherURI}},
		"turned private": {"public", privateTOML, []string{otherURI}, []string{otherURI, appHostCB, ownCB}},
		"turned public":  {"private", publicTOML, []string{otherURI, appHostCB, ownCB}, []string{otherURI}},
	} {
		t.Run("deploy "+name, func(t *testing.T) {
			e, az, g := newCertAPI(t, c.access, "["+ownBound()+"]", c.before...)
			if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(c.toml, "v2")); code != 200 {
				t.Fatalf("deploy: %d %s", code, body)
			}
			if got := boundOn(t, az); got != helloHost+"@"+certID+"/SniEnabled,"+ownName() {
				t.Fatalf("domains: %s", got)
			}
			if uris, _ := g.state(); !slices.Equal(uris, c.want) {
				t.Fatalf("callbacks: %v", uris)
			}
		})
	}
	t.Run("sync", func(t *testing.T) {
		e, az, g := newCertAPI(t, "private", "["+ownBound()+"]", otherURI)
		az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + az.ARM[appsPath+"hello"] + `]}`
		if code, body := e.call(t, "POST", "/v1/domains/sync", e.is.sign("k1", claims(nil)), ""); code != 200 || !strings.Contains(body, `"failed":0`) {
			t.Fatalf("sync: %d %s", code, body)
		}
		if got := boundOn(t, az); got != helloHost+"@"+certID+"/SniEnabled,"+ownName() {
			t.Fatalf("domains: %s", got)
		}
		if uris, _ := g.state(); !slices.Equal(uris, []string{otherURI, appHostCB, ownCB}) {
			t.Fatalf("callbacks: %v", uris)
		}
	})
}

func TestCertsRemoveTakesOnlyWhatWasMade(t *testing.T) {
	t.Parallel()
	theirs := `{"name":"hello.example.org","bindingType":"SniEnabled","certificateId":"/c/other"}`
	e, az, g := newCertAPI(t, "private", "["+theirs+","+ownBound()+"]", otherURI, appHostCB, ownCB)
	az.ARM[ownCertPath(ownDomain)] = ownCertJSON
	az.ARM[ownCertPath("shop.example.net")] = ownCertJSON
	code, res, body := e.cert(t, "DELETE", ownDomain)
	if code != 200 || res.State != certRemoved {
		t.Fatalf("remove: %d %s", code, body)
	}
	if got := boundOn(t, az); got != "hello.example.org@/c/other/SniEnabled" {
		t.Fatalf("domains: %s", got)
	}
	if uris, _ := g.state(); !slices.Equal(uris, []string{otherURI, appHostCB}) {
		t.Fatalf("callbacks: %v", uris)
	}
	want := []string{"PATCH " + appPath("hello"), "DELETE " + strings.TrimPrefix(ownCertPath(ownDomain), azfake.GroupPath)}
	if got := changes(az); !slices.Equal(got, want) {
		t.Fatalf("changes: %v", got)
	}
	for _, domain := range []string{ownDomain, "hello.example.org"} {
		if code, _, body := e.cert(t, "DELETE", domain); code != http.StatusConflict || len(changes(az)) != 2 {
			t.Fatalf("remove %s: %d %s %v", domain, code, body, changes(az))
		}
	}
}

func TestCertsRemoveGoesOnAfterAFailure(t *testing.T) {
	t.Parallel()
	e, az, _ := newCertAPI(t, "public", "["+ownBound()+"]")
	az.ARM[ownCertPath(ownDomain)] = ownCertJSON
	az.Fail["DELETE "+ownCertPath(ownDomain)] = 400
	if code, _, body := e.cert(t, "DELETE", ownDomain); code != http.StatusBadGateway {
		t.Fatalf("remove: %d %s", code, body)
	}
	delete(az.Fail, "DELETE "+ownCertPath(ownDomain))
	delete(az.ARM, appsPath+"hello")
	if code, res, body := e.cert(t, "DELETE", ownDomain); code != 200 || res.State != certRemoved || az.ARM[ownCertPath(ownDomain)] != "" {
		t.Fatalf("remove again, with the app gone: %d %s", code, body)
	}
	if code, _, body := e.cert(t, "DELETE", ownDomain); code != http.StatusNotFound {
		t.Fatalf("nothing left: %d %s", code, body)
	}
}

func TestCertsAddUndoesADomainWithoutCertificate(t *testing.T) {
	t.Parallel()
	e, az, _ := newCertAPI(t, "public", otherHosts)
	put := "PUT " + ownCertPath(ownDomain)
	az.Fail[put] = 400
	if code, _, body := e.cert(t, "POST", ownDomain); code != http.StatusBadGateway || !strings.Contains(body, "refused by the fake") {
		t.Fatalf("a refused certificate: %d %s", code, body)
	}
	if got := boundOn(t, az); got != "hello.example.org@/c/other/SniEnabled" {
		t.Fatalf("domains after a refusal: %s", got)
	}
	delete(az.Fail, put)
	if code, _, body := e.cert(t, "POST", ownDomain); code != 200 {
		t.Fatalf("add: %d %s", code, body)
	}
	setIssued(t, az, ownDomain, "Failed")
	if code, _, body := e.cert(t, "POST", ownDomain); code != http.StatusBadGateway || !strings.Contains(body, "Azure made no certificate") {
		t.Fatalf("a failed certificate: %d %s", code, body)
	}
	if got := boundOn(t, az); got != "hello.example.org@/c/other/SniEnabled" || az.ARM[ownCertPath(ownDomain)] != "" {
		t.Fatalf("left after a failure: %s %s", got, az.ARM[ownCertPath(ownDomain)])
	}
}

func TestCertsAddLeavesALiveDomainWhoseCertificateFails(t *testing.T) {
	t.Parallel()
	e, az, _ := newCertAPI(t, "public", "["+ownBound()+"]")
	az.ARM[ownCertPath(ownDomain)] = strings.Replace(ownCertJSON, "Succeeded", "Failed", 1)
	if code, _, body := e.cert(t, "POST", ownDomain); code != http.StatusBadGateway || !strings.Contains(body, "a problem with its certificate") {
		t.Fatalf("add: %d %s", code, body)
	}
	if got := changes(az); len(got) != 0 || boundOn(t, az) != ownName() {
		t.Fatalf("changed a live domain: %v", got)
	}
}

func TestCertsAddRefusals(t *testing.T) {
	t.Parallel()
	conflict := `{"customDomainVerificationTest":"Passed","cNameRecords":["` + helloFQDN + `"],"hasConflictOnManagedEnvironment":true,"conflictingContainerAppResourceId":"` + appsPath + `web"}`
	for name, c := range map[string]struct {
		access, domains, domain, seen, want string
		code                                int
	}{
		"internal":           {"internal", "[]", ownDomain, inPlace, "is internal", 409},
		"the server's name":  {"public", "[]", "shipelle.example.org", inPlace, "own names", 409},
		"an app's name":      {"public", "[]", "web.shipelle.example.org", inPlace, "own names", 409},
		"another app has it": {"public", "[]", ownDomain, conflict, "by web", 409},
		"bound by hand":      {"public", otherHosts, "hello.example.org", inPlace, "did not make", 409},
		"a wildcard":         {"public", "[]", "*.example.net", inPlace, "full host name", 400},
		"no domain":          {"public", "[]", "localhost", inPlace, "full host name", 400},
	} {
		t.Run(name, func(t *testing.T) {
			e, az, _ := newCertAPI(t, c.access, c.domains)
			az.ARM[analysisPath] = c.seen
			if code, _, body := e.cert(t, "POST", c.domain); code != c.code || !strings.Contains(body, c.want) || len(changes(az)) != 0 {
				t.Fatalf("add: %d %s %v", code, body, changes(az))
			}
		})
	}
}

func TestDestroyRemovesTheCertificateAndCallbackOfItsDomain(t *testing.T) {
	t.Parallel()
	e, az, g := newCertAPI(t, "private", "["+ownBound()+"]", otherURI, appHostCB, ownCB)
	az.ARM[ownCertPath(ownDomain)] = ownCertJSON
	if code, body := e.call(t, "DELETE", "/v1/apps/hello", e.is.sign("k1", claims(nil)), `{"confirm":"hello"}`); code != 200 {
		t.Fatalf("destroy: %d %s", code, body)
	}
	if uris, _ := g.state(); !slices.Equal(uris, []string{otherURI}) || az.ARM[ownCertPath(ownDomain)] != "" {
		t.Fatalf("left: %v %s", uris, az.ARM[ownCertPath(ownDomain)])
	}
}

func TestCertsAddKeepsTheCertificateWhileTheDomainIsStillOnTheApp(t *testing.T) {
	t.Parallel()
	patch := "PATCH " + appsPath + "hello"
	for name, hold := range map[string]func(*azfake.Server){
		"busy":        func(az *azfake.Server) { az.Busy = map[string]bool{patch: true} },
		"in progress": func(az *azfake.Server) { az.Async = map[string]string{patch: "InProgress"} },
	} {
		t.Run(name, func(t *testing.T) {
			e, az, _ := newCertAPI(t, "public", `[{"name":"`+ownDomain+`","bindingType":"Disabled"}]`)
			e.fastOps()
			az.ARM[ownCertPath(ownDomain)] = strings.Replace(ownCertJSON, "Succeeded", "Failed", 1)
			hold(az)
			code, _, body := e.cert(t, "POST", ownDomain)
			if code != http.StatusBadGateway || !strings.Contains(body, "not finished taking the domain off") || !strings.Contains(body, "run the command again") {
				t.Fatalf("add: %d %s", code, body)
			}
			if az.ARM[ownCertPath(ownDomain)] == "" || strings.Contains(e.logs.String(), `"step":"undone"`) {
				t.Fatalf("the certificate is gone or called undone:\n%s", e.logs.String())
			}
			az.Busy, az.Async = nil, nil
			az.ARM[appsPath+"hello"] = certAppJSON("public", `[{"name":"`+ownDomain+`","bindingType":"Disabled"}]`)
			if code, _, body := e.cert(t, "POST", ownDomain); code != http.StatusBadGateway || !strings.Contains(body, "is taken off app hello again") {
				t.Fatalf("add again: %d %s", code, body)
			}
			if boundOn(t, az) != "" || az.ARM[ownCertPath(ownDomain)] != "" {
				t.Fatalf("left: %s %s", boundOn(t, az), az.ARM[ownCertPath(ownDomain)])
			}
		})
	}
}

func TestCertsAddLeavesTheCertificateOfAnotherApp(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"Succeeded", "Failed"} {
		for _, domains := range []string{"[]", `[{"name":"` + ownDomain + `","bindingType":"Disabled"}]`} {
			e, az, _ := newCertAPI(t, "public", domains)
			theirs := strings.NewReplacer(`"App":"hello"`, `"App":"web"`, "Succeeded", state).Replace(ownCertJSON)
			az.ARM[ownCertPath(ownDomain)] = theirs
			code, _, body := e.cert(t, "POST", ownDomain)
			if code != http.StatusConflict || !strings.Contains(body, "shipelle certs remove "+ownDomain+" -a web") {
				t.Fatalf("add: %d %s", code, body)
			}
			if got := changes(az); len(got) != 0 || az.ARM[ownCertPath(ownDomain)] != theirs {
				t.Fatalf("changed the certificate of web: %v", got)
			}
		}
	}
}

func TestCertsRemoveOfAGoneAppNeedsTheEnvironment(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "")
	code, _, body := e.cert(t, "DELETE", ownDomain)
	if code != http.StatusBadGateway || !strings.Contains(body, "CONTAINER_APP_NAME") {
		t.Fatalf("remove: %d %s", code, body)
	}
	for _, r := range az.Requests {
		if strings.Contains(r.Path, "managedEnvironments//") {
			t.Fatalf("asked for %s", r.Path)
		}
	}
}

func TestDestroyThatLeavesACertificateNamesTheCommandThatRemovesIt(t *testing.T) {
	t.Parallel()
	e, az, _ := newCertAPI(t, "public", "["+ownBound()+"]")
	e.fastProvisioning()
	az.ARM[ownCertPath(ownDomain)] = ownCertJSON
	remove := "DELETE " + ownCertPath(ownDomain)
	az.Fail[remove] = 400
	code, body := e.call(t, "DELETE", "/v1/apps/hello", e.is.sign("k1", claims(nil)), `{"confirm":"hello"}`)
	if code != http.StatusBadGateway || !strings.Contains(body, "run shipelle certs remove "+ownDomain+" -a hello") || strings.Contains(body, "shipelle destroy") {
		t.Fatalf("destroy: %d %s", code, body)
	}
	delete(az.Fail, remove)
	if code, res, body := e.cert(t, "DELETE", ownDomain); code != 200 || res.State != certRemoved || az.ARM[ownCertPath(ownDomain)] != "" {
		t.Fatalf("the named command: %d %s", code, body)
	}
}
