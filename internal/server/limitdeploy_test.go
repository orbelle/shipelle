package server

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/orbelle/shipelle/internal/azfake"
)

const (
	pullRegistry   = "sharedregistry.azurecr.io"
	limitedToHello = "dev@example.com is limited to the apps hello in env dev by " + PeopleSetting + ", and "
)

func limitedDeployer(t *testing.T) func(*Server) {
	return func(s *Server) {
		limitedDev(t, "hello")(s)
		s.Registry = Registry{Server: pullRegistry, Shared: []string{"shipelle-hello", "tools/base"}}
		withIdentities(boxIdentity)(s)
	}
}

func newLimitedReleases(t *testing.T) (*apiEnv, *azfake.Server, *fakeACR) {
	t.Helper()
	e, az, acr := newLimitedDeploy(t, limitedDeployer(t))
	for _, image := range []string{"apps/hello:v1", "apps/hello:v2", "apps/hello-admin:v1", "apps/payments:v1", "tools/base:v1", "tools/other:v1"} {
		acr.images[image] = true
	}
	return e, az, acr
}

func runningImage(config, image string) string {
	return strings.Replace(config, `image = "shipelle-hello"`, `image = "`+image+`"`, 1)
}

func asAnn(t *testing.T, e *apiEnv, body string) string {
	t.Helper()
	code, raw := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.person("ann@example.com"), body)
	if code != 200 {
		t.Fatalf("without a limit: %d %s", code, raw)
	}
	revision, _ := decode(t, raw)["revision"].(string)
	return revision
}

func TestALimitedDeployerDeploysItsOwnAndTheSharedImages(t *testing.T) {
	t.Parallel()
	for image, body := range map[string]string{
		"apps/hello:v1":     deployBody(runningImage(helloTOML, "apps/hello"), "v1"),
		"apps/hello:v2":     strings.Replace(deployBody(runningImage(helloTOML, "apps/payments"), "v2"), `{`, `{"source":"shipelle",`, 1),
		"tools/base:v1":     deployBody(runningImage(helloTOML, "tools/base"), "v1"),
		"shipelle-hello:v1": deployBody(helloTOML, "v1"),
	} {
		e, az, _ := newLimitedReleases(t)
		code, res, raw := deployHello(t, e, body)
		if code != 200 || res["created"] != true || res["image"] != pullRegistry+"/"+image+"@"+newDigest {
			t.Errorf("%s: %d %s", image, code, raw)
			continue
		}
		if w := writesTo(az, appsPath+"hello"); len(w) != 1 || !strings.Contains(w[0].Body, keptSetting) {
			t.Errorf("%s: %+v", image, w)
		}
	}
}

func TestALimitedDeployerNamesAnIdentityThatTheAppHas(t *testing.T) {
	t.Parallel()
	e, az, _ := newLimitedReleases(t)
	config := namingIdentities("box-agent")
	az.ARM[appsPath+"hello"] = strings.Replace(keptApp("hello", ourTag, keptSetting), `{`, `{"identity":{"type":"UserAssigned","userAssignedIdentities":{"`+strings.ToUpper(boxIdentity)+`":{}}},`, 1)
	if code, _, raw := deployHello(t, e, deployBody(config, "v1")); code != 200 || !strings.Contains(raw, `"identities":["box-agent"]`) {
		t.Errorf("%d %s", code, raw)
	}
}

func TestALimitedDeployIsRefusedWhatTheAppMayNotHave(t *testing.T) {
	t.Parallel()
	notOurs := func(image string) string {
		return limitedToHello + "image is " + image + ", which is neither apps/hello of "
	}
	const newIdentity = limitedToHello + "identities names box-agent, which hello does not have yet: someone without a limit deploys it"
	for name, c := range map[string]struct{ config, live, registry, want string }{
		"the image of another app":      {runningImage(helloTOML, "apps/payments"), "", pullRegistry, notOurs(pullRegistry + "/apps/payments")},
		"an image that is not shared":   {runningImage(helloTOML, "tools/other"), "", pullRegistry, notOurs(pullRegistry + "/tools/other")},
		"a name that only begins alike": {runningImage(helloTOML, "apps/hello-admin"), "", pullRegistry, notOurs(pullRegistry + "/apps/hello-admin")},
		"its name in another registry":  {runningImage(helloTOML, "apps/hello"), "", testRegistry, notOurs(pullRegistry + "/apps/hello")},
		"an identity for a new app":     {namingIdentities("box-agent"), "", pullRegistry, newIdentity},
		"a new identity":                {namingIdentities("box-agent"), keptApp("hello", ourTag, keptSetting), pullRegistry, newIdentity},
	} {
		e, az, _ := newLimitedReleases(t)
		e.s.Registry.Server = c.registry
		if c.live != "" {
			az.ARM[appsPath+"hello"] = c.live
		}
		for route, body := range map[string]string{"deploy": deployBody(c.config, "v1"), "canary": canaryBody(c.config, "", 10)} {
			e.logs.Reset()
			code, raw := e.as(t, "POST", "/v1/apps/hello/"+route, body)
			if code != http.StatusForbidden || !strings.Contains(raw, c.want) || !strings.Contains(e.logs.String(), `"msg":"denied"`) {
				t.Errorf("%s, %s: %d %s", route, name, code, raw)
			}
		}
		if _, kept := e.fv.value(releasesKey("hello")); kept || len(az.Writes()) != 0 {
			t.Errorf("%s changed something: %+v", name, az.Writes())
		}
		asAnn(t, e, deployBody(c.config, "v1"))
	}
}

func canaryOf(t *testing.T, e *apiEnv, az *azfake.Server, earlier, made string) {
	t.Helper()
	az.ARM[appsPath+"hello"] = liveCanary(made, `{"revisionName":"`+earlier+`","weight":100}`)
}

func TestALimitedDeployerRunsACanaryAndPutsReleasesAndRevisionsBack(t *testing.T) {
	t.Parallel()
	e, az, _ := newLimitedReleases(t)
	az.Merge = true
	config := runningImage(helloTOML, "apps/hello")
	first := asAnn(t, e, deployBody(config, "v1"))
	az.ARM[appsPath+"hello"] = liveCanary(first, toLatest)
	code, res, raw := callCanary(t, e, config, "", 10)
	made, _ := res["revision"].(string)
	if code != 200 || res["state"] != releaseStaged {
		t.Fatalf("canary: %d %s", code, raw)
	}
	for _, share := range []int{10, 0} {
		canaryOf(t, e, az, first, made)
		if code, _, raw = callCanary(t, e, config, made, share); code != 200 {
			t.Fatalf("canary with share %d: %d %s", share, code, raw)
		}
	}
	az.ARM[appsPath+"hello"] = liveApp(made, toLatest)
	code, res, raw = putBack(t, e, 1, "")
	back, _ := res["revision"].(string)
	if code != 200 || res["image"] != pullRegistry+"/apps/hello:v1@"+newDigest {
		t.Fatalf("release: %d %s", code, raw)
	}
	canaryOf(t, e, az, made, back)
	if code, _, raw = putBack(t, e, 1, back); code != 200 {
		t.Fatalf("release, all traffic: %d %s", code, raw)
	}

	r, raz := rollbackAPI(t, withKept(rollbackAppJSON), revisionsJSON(revR2, revR3))
	limitedDeployer(t)(r.s)
	raz.Merge = true
	r.fastOps()
	runLimited(t, r, limitedCall{"POST", "/v1/apps/hello/rollback", `{"failed":"hello--r3"}`, `"serving":"hello--r2"`})
}

func TestAReleaseIsPutBackByTheRulesOfNow(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ config, want string }{
		"image":      {runningImage(helloTOML, "apps/payments"), "image is " + pullRegistry + "/apps/payments"},
		"identities": {namingIdentities("box-agent"), "identities names box-agent"},
	} {
		e, az, _ := newLimitedReleases(t)
		made := asAnn(t, e, deployBody(c.config, "v1"))
		az.ARM[appsPath+"hello"] = liveApp(made, toLatest)
		writes := len(az.Writes())
		before, _ := e.fv.value(releasesKey("hello"))
		code, _, raw := putBack(t, e, 1, "")
		after, _ := e.fv.value(releasesKey("hello"))
		if code != http.StatusForbidden || !strings.Contains(raw, limitedToHello+c.want) || len(az.Writes()) != writes || after != before {
			t.Errorf("%s: %d %s", name, code, raw)
		}
	}
}

func TestALimitedDeployerRunsASandbox(t *testing.T) {
	t.Parallel()
	e, _, f := newSandboxDeployAPI(t, limitedDeployer(t))
	foreign := deployBody(runningImage(sandboxTOML, "apps/payments"), "v1")
	if code, _, raw := deployHello(t, e, foreign); code != http.StatusForbidden || !strings.Contains(raw, limitedToHello+"image is "+pullRegistry+"/apps/payments") || len(f.writes()) != 0 {
		t.Fatalf("%d %s %v", code, raw, f.writes())
	}
	code, res, raw := deployHello(t, e, deployBody(runningImage(sandboxTOML, "apps/hello"), "v1"))
	if code != 200 || res["state"] != "done" {
		t.Fatalf("%d %s", code, raw)
	}
	f.ran = `{"exitCode":0,"stdout":"ran","stderr":""}`
	runLimited(t, e, limitedCall{"POST", "/v1/apps/hello/exec", `{"command":["id"]}`, `"stdout":"ran"`})
	time.Sleep(1100 * time.Millisecond)
	if code, res, raw = putBack(t, e, 1, ""); code != 200 || res["state"] != "done" {
		t.Fatalf("release: %d %s", code, raw)
	}
	e.s.Registry.Server = testRegistry
	before := len(f.writes())
	if code, _, raw = putBack(t, e, 1, ""); code != http.StatusForbidden || !strings.Contains(raw, "image is ") || len(f.writes()) != before {
		t.Errorf("a release of another registry: %d %s", code, raw)
	}
}

func TestALimitedDeployerDoesNotGoOnWithASandboxOfAForeignImage(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"diskimages", "sandboxes"} {
		h := holding(t, kind, false, limitedDeployer(t), func(s *Server) { s.waits.sandboxStep = shortStep })
		h.s.Images = newFakeACR(t, "apps/hello:v1", "apps/payments:v1").check()
		own := runningImage(sandboxTOML, "apps/hello")
		code, raw := h.call(t, "POST", "/v1/apps/hello/deploy", h.is.person("ann@example.com"), stepBody(runningImage(sandboxTOML, "apps/payments"), "", 600))
		revision, _ := decode(t, raw)["revision"].(string)
		if code != 200 || revision == "" {
			t.Fatalf("%s: %d %s", kind, code, raw)
		}
		eventually(t, "Azure has the request", func() bool { return h.posts(kind) == 1 })
		left, writes := h.f.left(), len(h.f.writes())
		before, _ := h.fv.value(releasesKey("hello"))
		refused := func(name, want string, call func() (int, map[string]any, string)) {
			t.Helper()
			if code, _, raw := call(); code != http.StatusForbidden || !strings.Contains(raw, limitedToHello+want) || h.f.left() != left || len(h.f.writes()) != writes {
				t.Errorf("%s, %s: %d %s %v", kind, name, code, raw, h.f.writes())
			}
		}
		goOn := func() (int, map[string]any, string) { return deployHello(t, h.apiEnv, stepBody(own, revision, 600)) }
		refused("deploy", "image is "+pullRegistry+"/apps/payments", goOn)
		refused("release", "image is "+pullRegistry+"/apps/payments", func() (int, map[string]any, string) { return putBack(t, h.apiEnv, 1, revision) })
		if after, _ := h.fv.value(releasesKey("hello")); after != before {
			t.Errorf("%s: the releases changed: %s", kind, after)
		}
		h.s.dropReleases(t.Context(), "hello")
		refused("no record", "the server has no record of the image of "+revision, goOn)
		h.release()
	}
}

func TestALimitedDeployerGoesOnWithTheirOwnSandbox(t *testing.T) {
	t.Parallel()
	h := holding(t, "diskimages", false, limitedDeployer(t), func(s *Server) { s.waits.sandboxStep = shortStep })
	config := runningImage(sandboxTOML, "apps/hello")
	code, res, raw := deployHello(t, h.apiEnv, stepBody(config, "", 600))
	revision, _ := res["revision"].(string)
	if code != 200 || res["state"] != "building" {
		t.Fatalf("%d %s", code, raw)
	}
	h.release()
	h.s.waits.sandboxStep = time.Minute
	if code, res, raw = deployHello(t, h.apiEnv, stepBody(config, revision, 600)); code != 200 || res["state"] != "done" || res["revision"] != revision {
		t.Errorf("%d %s", code, raw)
	}
}

func TestALimitedDeployerGivesNoTrafficToAForeignImage(t *testing.T) {
	t.Parallel()
	e, az, _ := newLimitedReleases(t)
	az.Merge = true
	own := runningImage(helloTOML, "apps/hello")
	first := asAnn(t, e, deployBody(own, "v1"))
	const made = "hello--made"
	for image, want := range map[string]int{"apps/payments:v1": http.StatusForbidden, "apps/hello:v2": http.StatusOK} {
		for name, call := range map[string]func() (int, map[string]any, string){
			"share":   func() (int, map[string]any, string) { return callCanary(t, e, own, made, 10) },
			"canary":  func() (int, map[string]any, string) { return callCanary(t, e, own, made, 0) },
			"release": func() (int, map[string]any, string) { return putBack(t, e, 1, made) },
		} {
			live := liveCanary(made, `{"revisionName":"`+first+`","weight":100}`)
			az.ARM[appsPath+"hello"] = strings.Replace(live, `"configuration":`, `"template":{"containers":[{"name":"hello","image":"`+pullRegistry+"/"+image+"@"+newDigest+`"}]},"configuration":`, 1)
			writes := len(az.Writes())
			code, _, raw := call()
			if code != want || want == http.StatusForbidden && (!strings.Contains(raw, limitedToHello+"image is "+pullRegistry+"/apps/payments") || len(az.Writes()) != writes) {
				t.Errorf("%s of %s: %d %s", name, image, code, raw)
			}
		}
	}
}

func TestALimitedDeployerOpensAShellOnlyInAnAppKeptFromThePullIdentity(t *testing.T) {
	t.Parallel()
	e := newExecAPI(t)
	limitedDev(t, "web")(e.s)
	refused := func(name, want string) {
		t.Helper()
		req, _ := http.NewRequest("GET", e.srv.URL+"/v1/apps/web/exec", nil)
		req.Header.Set("Authorization", "Bearer "+e.is.sign("k1", claims(nil)))
		req.Header.Set(ClientHeader, "v1.0.0")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if body := upstreamBody(resp); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, want) || e.aca.tokenCalls != 0 {
			t.Errorf("%s: %d %s", name, resp.StatusCode, body)
		}
	}
	const remedy = "someone without a limit runs shipelle deploy for it first"
	e.aca.apps, e.aca.jobs = `{"value":[`+keptApp("web", ourTag, "")+`]}`, `{"value":[]}`
	refused("the app is not kept", remedy)
	e.aca.apps, e.aca.jobs = `{"value":[`+keptApp("web", ourTag, keptSetting)+`]}`, `{"value":[`+scheduleOf("web", "nightly", "")+`]}`
	refused("its schedule is not kept", "its schedule nightly")

	e.aca.jobs = `{"value":[]}`
	c, _ := e.dial(t, "")
	defer c.CloseNow()
	readFrame(t, c)
	writeFrame(t, c, append([]byte{0, 0}, "id"...)...)
	if got := string(readFrame(t, c)); !strings.HasSuffix(got, "out:id") {
		t.Errorf("%q", got)
	}
	_ = c.Close(websocket.StatusNormalClosure, "")
	select {
	case <-e.aca.done:
	case <-time.After(5 * time.Second):
		t.Error("the session did not end")
	}
}
