package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/azfake"
)

const (
	keptSetting   = `"identitySettings":[{"identity":"` + pullIdentity + `","lifecycle":"None"}]`
	pullsWith     = `"registries":[{"server":"sharedregistry.azurecr.io","identity":"` + pullIdentity + `"}]`
	helloByDigest = `"image":"sharedregistry.azurecr.io/shipelle-hello:v1@` + newDigest + `"`
	hourlyPath    = jobsList + "/hello-hourly"
)

func keptApp(name, tags, settings string) string {
	if settings != "" {
		settings = "," + settings
	}
	return `{"name":"` + name + `","tags":{` + tags + `},"properties":{"latestRevisionName":"` + name + `--r1","configuration":{` + pullsWith + settings + `},"template":{"containers":[{"name":"` + name + `","image":"x"}]}}}`
}

func newLimitedDeploy(t *testing.T, opts ...func(*Server)) (*apiEnv, *azfake.Server, *fakeACR) {
	t.Helper()
	acr := newFakeACR(t, "shipelle-hello:v1", "shipelle-hello:v2")
	e, az := newDeployAPI(t, "shipelle", append([]func(*Server){func(s *Server) { s.Images = acr.check() }}, opts...)...)
	az.ARM[appsPath+"shipelle"] = pullSelfJSON
	az.ARM[jobsList] = `{"value":[]}`
	e.fastOps()
	return e, az, acr
}

func writesTo(az *azfake.Server, path string) []azfake.Request {
	var out []azfake.Request
	for _, w := range az.Writes() {
		if w.Path == path {
			out = append(out, w)
		}
	}
	return out
}

func TestADeployKeepsThePullIdentityFromTheCodeWhileAnEntryIsLimited(t *testing.T) {
	t.Parallel()
	elsewhere := func(s *Server) { s.People = people(t, "dev@example.com=deployer, cat@example.com=reader:web") }
	config := helloTOML + hourlyTOML
	for name, live := range map[string]string{
		"a new app":            "",
		"an app that runs":     keptApp("hello", `"ManagedBy":"shipelle"`, ""),
		"an app with settings": keptApp("hello", `"ManagedBy":"shipelle"`, `"identitySettings":[{"identity":"`+strings.ToUpper(pullIdentity)+`","lifecycle":"All"}]`),
	} {
		e, az, _ := newLimitedDeploy(t, elsewhere)
		if live != "" {
			az.ARM[appsPath+"hello"] = live
		}
		code, res, raw := deployHello(t, e, deployBody(config, "v1"))
		if code != 200 || !strings.Contains(asJSON(res["image"]), "shipelle-hello:v1@"+newDigest) {
			t.Fatalf("%s: %d %s", name, code, raw)
		}
		for _, path := range []string{appsPath + "hello", hourlyPath} {
			w := writesTo(az, path)
			if len(w) != 1 || !strings.Contains(w[0].Body, keptSetting) || !strings.Contains(w[0].Body, helloByDigest) || w[0].Query != "api-version=2025-01-01" {
				t.Errorf("%s: %s: %+v", name, path, w)
			}
		}
	}
}

func TestADeployKeepsTheOtherIdentitySettings(t *testing.T) {
	t.Parallel()
	e, az, _ := newLimitedDeploy(t)
	other := `{"identity":"/x/reports","lifecycle":"Main"}`
	az.ARM[appsPath+"hello"] = keptApp("hello", `"ManagedBy":"shipelle"`, `"identitySettings":[`+other+`]`)
	e.s.People = people(t, "dev@example.com=deployer, cat@example.com=reader:web")
	if code, _, raw := deployHello(t, e, deployBody(helloTOML, "v1")); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	if w := writesTo(az, appsPath+"hello"); !strings.Contains(w[0].Body, `"identitySettings":[`+other+`,{"identity":"`+pullIdentity+`","lifecycle":"None"}]`) {
		t.Errorf("%s", w[0].Body)
	}
}

func TestAnImageWhoseDigestIsNotFoundIsNotDeployedWhileAnEntryIsLimited(t *testing.T) {
	t.Parallel()
	for tag, want := range map[string]int{"v9": 409, "v1": 502} {
		e, az, acr := newLimitedDeploy(t, func(s *Server) { s.People = people(t, "dev@example.com=deployer, cat@example.com=reader:web") })
		if want == 502 {
			acr.manifest = 500
		}
		code, _, raw := deployHello(t, e, deployBody(helloTOML, tag))
		if code != want || !strings.Contains(raw, "finding the digest of sharedregistry.azurecr.io/shipelle-hello:"+tag) || len(az.Writes()) != 0 {
			t.Errorf("%s: %d %s %+v", tag, code, raw, az.Writes())
		}
	}
}

func TestACanaryKeepsItsDigestWhenItTakesTheTraffic(t *testing.T) {
	t.Parallel()
	e, az, acr := newLimitedDeploy(t, func(s *Server) { s.People = people(t, "dev@example.com=deployer, cat@example.com=reader:web") })
	const traffic = `"ingress":{"targetPort":8080,"traffic":[{"revisionName":"hello--r1","weight":100}]}`
	az.ARM[appsPath+"hello"] = strings.Replace(keptApp("hello", `"ManagedBy":"shipelle"`, traffic), `"latestRevisionName"`, `"latestReadyRevisionName":"hello--r1","latestRevisionName"`, 1)
	config := helloTOML + hourlyTOML
	code, res, raw := callCanary(t, e, config, "", 10)
	made, _ := res["revision"].(string)
	staged := writesTo(az, appsPath+"hello")
	if code != 200 || res["state"] != releaseStaged || len(staged) != 1 || !strings.Contains(staged[0].Body, keptSetting) || !strings.Contains(staged[0].Body, "shipelle-hello:v2@"+newDigest) {
		t.Fatalf("%d %s %+v", code, raw, staged)
	}
	live := strings.Replace(az.ARM[appsPath+"hello"], `"latestRevisionName":"hello--r1"`, `"latestRevisionName":"`+made+`"`, 1)
	az.ARM[appsPath+"hello"] = strings.Replace(live, `"image":"x"`, `"image":"sharedregistry.azurecr.io/shipelle-hello:v2@`+newDigest+`"`, 1)
	acr.mu.Lock()
	acr.digest = "sha256:" + strings.Repeat("9", 64)
	acr.mu.Unlock()
	if code, _, raw = callCanary(t, e, config, made, 0); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	if w := writesTo(az, hourlyPath); len(w) != 1 || !strings.Contains(w[0].Body, "shipelle-hello:v2@"+newDigest) || !strings.Contains(w[0].Body, keptSetting) {
		t.Errorf("the schedule does not run the image of the revision: %+v", w)
	}
}

func scheduleOf(app, name, settings string) string {
	return keptApp(app+"-"+name, `"App":"`+app+`","ManagedBy":"shipelle","Schedule":"`+name+`"`, settings)
}

func TestTheStartKeepsThePullIdentityFromTheAppsInsideALimit(t *testing.T) {
	t.Parallel()
	e, az, _ := newLimitedDeploy(t)
	e.s.People = people(t, "bob@example.com=deployer:web+broken+theirs+done+failing+bare, cat@example.com=reader:api+web")
	const ours, other = `"ManagedBy":"shipelle"`, `{"identity":"/x/reports","lifecycle":"Main"}`
	list := []string{
		keptApp("broken", ours, ""), keptApp("web", ours, `"identitySettings":[`+other+`]`), keptApp("theirs", `"ManagedBy":"terraform"`, ""),
		keptApp("done", ours, keptSetting), keptApp("outside", ours, ""), keptApp("shipelle", ours, ""), keptApp("failing", ours, ""),
		keptApp("api", ours+`,"Protected":"true"`, ""), `{"name":"bare","tags":{` + ours + `}}`,
	}
	az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + strings.Join(list, ",") + `]}`
	az.ARM[jobsList] = `{"value":[` + strings.Join([]string{scheduleOf("web", "nightly", ""), scheduleOf("outside", "nightly", ""), keptApp("smoke", `"App":"web"`, "")}, ",") + `]}`
	for _, path := range []string{appsPath + "web", appsPath + "api", appsPath + "failing", jobsList + "/web-nightly"} {
		az.ARM[path] = `{}`
		az.Async["PATCH "+path] = "Succeeded"
	}
	az.Async["PATCH "+appsPath+"failing"] = "Failed"
	az.Fail["PATCH "+appsPath+"broken"] = 500
	e.s.KeepPullIdentityFromApps(context.Background())
	want := map[string]string{
		appsPath + "broken": keptSetting, appsPath + "failing": keptSetting, appsPath + "api": keptSetting, jobsList + "/web-nightly": keptSetting,
		appsPath + "web": `"identitySettings":[` + other + `,{"identity":"` + pullIdentity + `","lifecycle":"None"}]`,
	}
	writes := az.Writes()
	if len(writes) != len(want) {
		t.Errorf("%d writes: %+v", len(writes), writes)
	}
	for _, w := range writes {
		if w.Method != http.MethodPatch || w.Query != "api-version=2025-01-01" || w.Body != `{"properties":{"configuration":{`+want[w.Path]+`}}}` {
			t.Errorf("%+v", w)
		}
	}
	logs := map[string]string{}
	for _, line := range strings.Split(e.logs.String(), "\n") {
		for _, name := range []string{"broken", "failing", "bare", "web", "api", "web-nightly", "theirs", "outside", "done"} {
			if strings.Contains(line, `"resource":"`+name+`"`) {
				logs[name] += line
			}
		}
	}
	for _, name := range []string{"web", "api", "web-nightly"} {
		if !strings.Contains(logs[name], `"level":"INFO","msg":"pull identity kept from the code"`) {
			t.Errorf("%s is not logged: %s", name, logs[name])
		}
	}
	for _, name := range []string{"broken", "failing", "bare"} {
		if !strings.Contains(logs[name], `"level":"ERROR"`) {
			t.Errorf("the failure of %s is not logged: %s", name, logs[name])
		}
	}
	if logs["theirs"]+logs["outside"]+logs["done"] != "" {
		t.Errorf("logged without a change: %v", logs)
	}
}

func TestTheStartGoesOnWhenTheAppsCannotBeListed(t *testing.T) {
	t.Parallel()
	e, az, _ := newLimitedDeploy(t, limitedDev(t, "web"))
	az.Fail["GET "+strings.TrimSuffix(appsPath, "/")] = 500
	az.ARM[jobsList] = `{"value":[` + scheduleOf("web", "nightly", "") + `]}`
	az.ARM[jobsList+"/web-nightly"] = `{}`
	e.s.KeepPullIdentityFromApps(context.Background())
	if !strings.Contains(e.logs.String(), `"level":"ERROR","msg":"pull identity"`) || len(writesTo(az, jobsList+"/web-nightly")) != 1 {
		t.Errorf("%s", e.logs)
	}
}

func TestWithoutALimitNoContainerAppChanges(t *testing.T) {
	t.Parallel()
	for name, list := range map[string]string{"no list": "", "no limited entry": "dev@example.com=deployer, ann@example.com=admin"} {
		e, az, _ := newLimitedDeploy(t, func(s *Server) { s.People = people(t, list) })
		az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + keptApp("web", `"ManagedBy":"shipelle"`, "") + `]}`
		e.s.KeepPullIdentityFromApps(context.Background())
		if len(az.Seen()) != 0 || e.logs.Len() != 0 {
			t.Fatalf("%s: the start did something: %+v %s", name, az.Seen(), e.logs)
		}
		az.ARM[appsPath+"hello"] = keptApp("hello", `"ManagedBy":"shipelle"`, "")
		code, res, raw := deployHello(t, e, deployBody(helloTOML+hourlyTOML, "v1"))
		if code != 200 || res["image"] != "sharedregistry.azurecr.io/shipelle-hello:v1" {
			t.Fatalf("%s: %d %s", name, code, raw)
		}
		for _, w := range az.Writes() {
			if strings.Contains(w.Body, "identitySettings") || strings.Contains(w.Body, newDigest) {
				t.Errorf("%s: %+v", name, w)
			}
		}
	}
}

func (e *apiEnv) stillKept(t *testing.T, az *azfake.Server, step string, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if !strings.Contains(asJSON(decode(t, az.ARM[path])), keptSetting) {
			t.Errorf("after %s %s lacks the setting: %s", step, path, az.ARM[path])
		}
	}
	for _, w := range az.Writes() {
		if strings.Contains(w.Path, "Microsoft.App/") && !strings.HasPrefix(w.Query, "api-version=2025-01-01") {
			t.Errorf("%s: %s %s?%s", step, w.Method, w.Path, w.Query)
		}
	}
}

func withKept(app string) string {
	if strings.Contains(app, `"configuration":{`) {
		return strings.Replace(app, `"configuration":{`, `"configuration":{`+pullsWith+`,`+keptSetting+`,`, 1)
	}
	return strings.Replace(app, `"properties":{`, `"properties":{"configuration":{`+pullsWith+`,`+keptSetting+`},`, 1)
}

func TestALaterChangeLeavesThePullIdentityKeptFromTheCode(t *testing.T) {
	t.Parallel()
	e, az, _ := newScheduleAPI(t, withKept(attachedJSON), withKept(nightlyJSON))
	az.Merge = true
	az.ARM[nightlyPath] = withKept(nightlyJSON)
	az.ARM[appsPath+"hello/revisions"] = `{"value":[]}`
	az.ARM[appsPath+"hello/listSecrets"] = `{"value":[]}`
	for _, c := range [][3]string{
		{"POST", "/v1/apps/hello/scale", `{"min":1,"max":3}`},
		{"POST", "/v1/apps/hello/restart", ""},
		{"POST", "/v1/apps/hello/secrets/deploy", ""},
		{"POST", "/v1/apps/hello/secrets/sync", `{"names":["greeting"]}`},
		{"POST", "/v1/databases/orders/detach", `{"app":"hello"}`},
		{"POST", "/v1/databases/orders/attach", `{"app":"hello"}`},
		{"POST", "/v1/apps/hello/deploy", deployBody(helloTOML+nightlyTOML, "v1")},
	} {
		writes := len(az.Writes())
		if code, body := e.as(t, c[0], c[1], c[2]); code != 200 {
			t.Fatalf("%s: %d %s", c[1], code, body)
		}
		if len(az.Writes()) == writes && !strings.HasSuffix(c[1], "restart") {
			t.Errorf("%s changed nothing", c[1])
		}
		e.stillKept(t, az, c[1], appsPath+"hello", nightlyPath)
	}
	if err := e.s.carryTo(context.Background(), "hello", "new"); err != nil {
		t.Fatal(err)
	}
	e.stillKept(t, az, "the sign-in secret", appsPath+"hello")

	d, daz, _ := newCertAPI(t, "public", "[]")
	daz.ARM[appsPath+"hello"] = withKept(certAppJSON("public", "[]"))
	addOwnDomain(t, d, daz)
	d.stillKept(t, daz, "certs add", appsPath+"hello")
	if code, _, body := d.cert(t, "DELETE", ownDomain); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	d.stillKept(t, daz, "certs remove", appsPath+"hello")
	daz.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + daz.ARM[appsPath+"hello"] + `]}`
	if code, body := d.as(t, "POST", "/v1/domains/sync", ""); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	d.stillKept(t, daz, "domains sync", appsPath+"hello")

	r, raz := rollbackAPI(t, withKept(rollbackAppJSON), revisionsJSON(revR2, revR3))
	raz.Merge = true
	r.fastOps()
	if code, body := r.as(t, "POST", "/v1/apps/hello/rollback", `{"failed":"hello--r3"}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	r.stillKept(t, raz, "rollback", appsPath+"hello")

	c, caz, earlier, made := startCanary(t)
	caz.Merge = true
	caz.ARM[appsPath+"hello"] = withKept(liveCanary(made, `{"revisionName":"`+earlier+`","weight":100}`))
	if code, _, body := callCanary(t, c, helloTOML, made, 10); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	c.stillKept(t, caz, "canary", appsPath+"hello")
}

func TestOnlyAnAppKeptFromThePullIdentityIsOpenToALimitedPushOrShell(t *testing.T) {
	t.Parallel()
	const ours, remedy = `"ManagedBy":"shipelle"`, "someone without a limit runs shipelle deploy"
	jobOf := func(settings string) string { return scheduleOf("web", "nightly", settings) }
	for name, c := range map[string]struct{ app, job, want string }{
		"kept":                    {keptApp("web", ours, keptSetting), jobOf(keptSetting), ""},
		"not deployed":            {"", "", ""},
		"not kept":                {keptApp("web", ours, ""), "", remedy},
		"only in the init phase":  {keptApp("web", ours, strings.Replace(keptSetting, "None", "Init", 1)), "", remedy},
		"another identity kept":   {keptApp("web", ours, strings.Replace(keptSetting, pullIdentity, "/x/reports", 1)), "", remedy},
		"no pull identity named":  {`{"name":"web","tags":{` + ours + `}}`, "", remedy},
		"a schedule is not kept":  {keptApp("web", ours, keptSetting), jobOf(""), "its schedule nightly"},
		"another app's schedule":  {keptApp("web", ours, keptSetting), scheduleOf("api", "nightly", ""), ""},
		"not made by shipelle":    {keptApp("web", "", keptSetting), "", "shipelle did not make it, so it stays out"},
		"a schedule without app":  {"", jobOf(""), remedy},
		"made by Terraform, kept": {keptApp("web", `"ManagedBy":"terraform"`, keptSetting), "", "stays out"},
	} {
		e, az, _ := newLimitedDeploy(t, limitedDev(t, "web"))
		az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + c.app + `]}`
		az.ARM[jobsList] = `{"value":[` + c.job + `]}`
		open, leftOut, err := e.s.openToLimited(context.Background(), "web")
		switch {
		case err != nil:
			t.Errorf("%s: %v", name, err)
		case c.want == "" && (len(open) != 1 || len(leftOut) != 0):
			t.Errorf("%s: left out %v", name, leftOut)
		case c.want != "" && (len(open) != 0 || len(leftOut) != 1 || leftOut[0].App != "web" || !strings.Contains(leftOut[0].Reason, c.want)):
			t.Errorf("%s: open %v, left out %v", name, open, leftOut)
		}
	}
	e, az, _ := newLimitedDeploy(t, limitedDev(t, "web"))
	for _, list := range []string{strings.TrimSuffix(appsPath, "/"), jobsList} {
		az.Fail = map[string]int{"GET " + list: 500}
		if open, _, err := e.s.openToLimited(context.Background(), "web"); err == nil || len(open) != 0 {
			t.Errorf("an app is open while %s cannot be read", list)
		}
	}
}
