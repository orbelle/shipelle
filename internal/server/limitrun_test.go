package server

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

func limitedDev(t *testing.T, app string) func(*Server) {
	return func(s *Server) { s.People = people(t, "dev@example.com=deployer:"+app+", ann@example.com=deployer") }
}

type limitedCall struct {
	method, path, body, want string
}

func runLimited(t *testing.T, e *apiEnv, calls ...limitedCall) {
	t.Helper()
	for _, c := range calls {
		if code, body := e.as(t, c.method, c.path, c.body); code/100 != 2 || !strings.Contains(body, c.want) {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
	}
}

func TestALimitedDeployerOperatesAnAppInside(t *testing.T) {
	t.Parallel()
	e, fa := newOperateAPIWith(t, "shipelle", limitedDev(t, "web"))
	runLimited(t, e,
		limitedCall{"POST", "/v1/apps/web/scale", `{"min":1,"max":3}`, `"max":3`},
		limitedCall{"POST", "/v1/apps/web/restart", "", `"restarted":["web--r2","web--r3"]`},
		limitedCall{"POST", "/v1/apps/web/stop", "", `"action":"stop"`},
		limitedCall{"POST", "/v1/apps/web/start", "", `"action":"start"`},
		limitedCall{"DELETE", "/v1/apps/web", `{"confirm":"web"}`, `"destroyed":true`},
	)
	if calls := strings.Join(fa.calls, "\n"); !strings.Contains(calls, "DELETE /providers/Microsoft.App/containerApps/web") {
		t.Errorf("calls: %s", calls)
	}
}

func TestALimitedDeployerCreatesAnAppInside(t *testing.T) {
	t.Parallel()
	e, _ := newDeployAPI(t, "shipelle", limitedDev(t, "ghost"), func(s *Server) { s.Registry = Registry{Server: testRegistry} })
	runLimited(t, e, limitedCall{"POST", "/v1/apps/ghost/create", "", `"repository":"` + testRegistry + `/apps/ghost"`})
}

func TestALimitedDeployerRunsTheSecretsOfAnAppInside(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle", limitedDev(t, "hello"))
	az.ARM[appsPath+"hello"] = storageApp
	e.fv.secrets["global--shared"] = "for-all"
	runLimited(t, e,
		limitedCall{"PUT", "/v1/apps/hello/secrets/key", `{"value":"new"}`, ""},
		limitedCall{"GET", "/v1/apps/hello/secrets/key", "", `"value":"new"`},
		limitedCall{"GET", "/v1/apps/hello/secrets", "", `"name":"shared"`},
		limitedCall{"GET", "/v1/apps/hello/secrets-export", "", `"value":"new"`},
		limitedCall{"PUT", "/v1/apps/hello/secrets-access", `{"default":"operator"}`, "operator"},
		limitedCall{"GET", "/v1/apps/hello/secrets-access", "", "operator"},
		limitedCall{"POST", "/v1/apps/hello/secrets/sync", `{"names":["key"]}`, `"revision":"hello--`},
		limitedCall{"POST", "/v1/apps/hello/secrets/deploy", "", `"revision":"hello--`},
		limitedCall{"DELETE", "/v1/apps/hello/secrets/key", "", ""},
		limitedCall{"GET", "/v1/secrets", "", `"name":"shared"`},
		limitedCall{"GET", "/v1/secrets-access", "", ""},
	)
	if _, ok := e.fv.value("hello--key"); ok {
		t.Error("the secret is not removed")
	}
	if code, body := e.as(t, "GET", "/v1/secrets", ""); strings.Contains(body, "for-all") {
		t.Errorf("a value of a global secret: %d %s", code, body)
	}
}

func TestALimitedDeployerRunsVolumesRedisAndReleasesInside(t *testing.T) {
	t.Parallel()
	e, _ := newVolumeAPI(t)
	limitedDev(t, "hello")(e.s)
	runLimited(t, e, limitedCall{"POST", "/v1/apps/hello/volumes", `{"name":"data"}`, `"share":"hello-data"`})
	mine, az := newVolumeAPI(t)
	limitedDev(t, "hello")(mine.s)
	az.ARM[stSharesPath] = `{"value":[{"name":"hello-data"}]}`
	az.ARM[stSharesPath+"/hello-data"] = ownShare("data")
	az.ARM[envStoragesDir] = `{"value":[{"name":"hello-data"}]}`
	az.ARM[envStoragesDir+"/hello-data"] = ownStorage("hello-data")
	runLimited(t, mine,
		limitedCall{"GET", "/v1/apps/hello/volumes", "", `"name":"data"`},
		limitedCall{"DELETE", "/v1/apps/hello/volumes/data", `{"confirm":"data"}`, `"destroyed":true`},
	)

	r, _, f := newRedisAPI(t)
	limitedDev(t, "web")(r.s)
	runLimited(t, r, limitedCall{"POST", "/v1/apps/web/redis", "", `"keyPrefix":"web:"`})
	if len(f.users) != 1 {
		t.Errorf("users: %v", f.users)
	}
	runLimited(t, r, limitedCall{"DELETE", "/v1/apps/web/redis", "", `"revoked":true`})

	runs, raz := newRunsAPI(t)
	limitedDev(t, "hello")(runs.s)
	raz.ARM[appsPath+"hello/revisions"] = `{"value":[]}`
	raz.Logs = func(string) (int, string) { return 200, azfake.Rows() }
	runLimited(t, runs,
		limitedCall{"GET", "/v1/apps/hello/runs", "", `"run":"hello-nightly-102"`},
		limitedCall{"GET", "/v1/apps/hello/releases", "", `"releases":`},
	)
}

func TestALimitedDeployerPrunesTheImagesOfAnAppInside(t *testing.T) {
	t.Parallel()
	_, _, f, prune := newImagesAPI(t, fiveImages(), limitedDev(t, "web"))
	if code, raw := prune(`{"keep":2}`); code != 200 || f.left() != "v4 v5" {
		t.Errorf("%d %s, left %s", code, raw, f.left())
	}
	_, az, f, prune := newImagesAPI(t, fiveImages(), limitedDev(t, "web"))
	az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + appOf("payments", "x") + `]}`
	az.Fail["GET "+appsPath+"payments/revisions"] = 500
	if code, raw := prune(`{"keep":1}`); code != 502 || !strings.Contains(raw, "images in use") || strings.Contains(raw, "payments") || len(f.deletes) != 0 {
		t.Errorf("not read: %d %s, removed %v", code, raw, f.deletes)
	}
}

const limitedToWeb = "dev@example.com is limited to the apps web in env dev by " + PeopleSetting + ", and this is about "

func TestALimitedDeployerRunsTheBucketsOfAppsInside(t *testing.T) {
	t.Parallel()
	e := newStorageAPI(t, limitedDev(t, "web"))
	buckets := accountRel + "/blobServices/default/containers"
	e.az.ARM[buckets+"/taken"] = `{"name":"taken","properties":{"metadata":{"app":"api","managedby":"shipelle"}}}`
	e.az.ARM[buckets+"/platform"] = `{"name":"platform","properties":{"metadata":{}}}`
	e.az.ARM[buckets] = `{"value":[{"name":"files"},{"name":"platform"},{"name":"taken"}]}`
	secrets := len(e.fv.secrets)
	refused := func(method, path, body, about string) {
		t.Helper()
		e.logs.Reset()
		code, answer := e.as(t, method, path, body)
		if code != 403 || !strings.Contains(answer, limitedToWeb+about+`"`) || strings.Contains(answer, "app api") {
			t.Errorf("%s %s %s: %d %s", method, path, body, code, answer)
		}
		if !strings.Contains(e.logs.String(), `"msg":"denied","caller":"dev@example.com"`) {
			t.Errorf("%s %s is not logged as denied: %s", method, path, e.logs)
		}
	}
	for _, app := range []string{"api", "ghost", "shipelle"} {
		requests := len(e.az.Seen())
		refused("POST", "/v1/storage/files", `{"app":"`+app+`"}`, app)
		if len(e.az.Seen()) != requests {
			t.Errorf("a bucket for %s: Azure was asked", app)
		}
	}
	refused("POST", "/v1/storage/taken", `{"app":"web"}`, "the bucket taken, which is not one of theirs")
	for _, name := range []string{"taken", "platform", "ghost"} {
		refused("DELETE", "/v1/storage/"+name, "", "the bucket "+name+", which is not one of theirs")
	}
	if w := e.az.Writes(); len(w) != 0 || len(e.fv.secrets) != secrets || len(e.blob.requests) != 0 {
		t.Fatalf("a refused call changed something: %+v", w)
	}
	runLimited(t, e.apiEnv, limitedCall{"POST", "/v1/storage/files", `{"app":"web"}`, `"created":true`})
	code, body := e.as(t, "GET", "/v1/storage", "")
	if code != 200 || !strings.Contains(body, `"name":"files"`) || strings.Contains(body, "taken") {
		t.Errorf("list: %d %s", code, body)
	}
	if code, body := e.call(t, "GET", "/v1/storage", e.is.person("ann@example.com"), ""); code != 200 || !strings.Contains(body, `"name":"taken","app":"api"`) {
		t.Errorf("list without a limit: %d %s", code, body)
	}
	runLimited(t, e.apiEnv, limitedCall{"DELETE", "/v1/storage/files", "", `"state":"destroyed"`})
}

func TestALimitedDeployerRunsTheDomainsOfAnAppInside(t *testing.T) {
	t.Parallel()
	e, az, _ := newCertAPI(t, "public", "[]")
	limitedDev(t, "hello")(e.s)
	addOwnDomain(t, e, az)
	if code, res, body := e.cert(t, "DELETE", ownDomain); code != 200 || res.State != certRemoved {
		t.Fatalf("remove: %d %s", code, body)
	}
}

func TestALimitedCallerIsRefusedADomainOfAnAppOutside(t *testing.T) {
	t.Parallel()
	conflict := `{"customDomainVerificationTest":"Passed","cNameRecords":["` + helloFQDN + `"],"hasConflictOnManagedEnvironment":true,"conflictingContainerAppResourceId":"` + appsPath + `payments"}`
	theirCert := strings.Replace(ownCertJSON, `"App":"hello"`, `"App":"payments"`, 1)
	for name, c := range map[string]struct {
		method, domain string
		set            func(az *azfake.Server)
	}{
		"add, Azure reports it":        {"POST", ownDomain, func(az *azfake.Server) { az.ARM[analysisPath] = conflict }},
		"add, it has a certificate":    {"POST", ownDomain, func(az *azfake.Server) { az.ARM[ownCertPath(ownDomain)] = theirCert }},
		"add, under the environment's": {"POST", "payments.shipelle.example.org", func(*azfake.Server) {}},
		"remove":                       {"DELETE", ownDomain, func(az *azfake.Server) { az.ARM[ownCertPath(ownDomain)] = theirCert }},
		"remove, nobody has it":        {"DELETE", ownDomain, func(*azfake.Server) {}},
		"remove, the app is gone": {"DELETE", ownDomain, func(az *azfake.Server) {
			az.ARM[ownCertPath(ownDomain)] = theirCert
			delete(az.ARM, appsPath+"hello")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			e, az, _ := newCertAPI(t, "public", "[]")
			limitedDev(t, "hello")(e.s)
			c.set(az)
			code, _, body := e.cert(t, c.method, c.domain)
			if code != http.StatusForbidden || !strings.Contains(body, "is limited to the apps hello in env dev by "+PeopleSetting+", and this is about the domain "+c.domain+", which is not one of theirs") || len(changes(az)) != 0 {
				t.Errorf("%d %s %v", code, body, changes(az))
			}
			if strings.Contains(strings.ReplaceAll(body, c.domain, ""), "payments") {
				t.Errorf("the answer names the app that has it: %s", body)
			}
		})
	}
}

const helloRepo = testRegistry + "/apps/hello"

func newLimitedDestroy(t *testing.T) *goneApp {
	t.Helper()
	g := newGoneApp(t, true)
	limitedDev(t, "hello")(g.s)
	g.s.waits.provisionPoll = time.Millisecond
	delete(g.az.Fail, helloDelete)
	g.dp.repos["apps/hello"] = true
	g.az.ARM[appsPath+"hello"] = appOf("hello", helloRepo+":v1")
	g.az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + appOf("hello", helloRepo+":v1") + `]}`
	g.az.ARM[jobsList] = `{"value":[]}`
	seedSecrets(g.fv, "hello--left")
	return g
}

func (g *goneApp) alsoRuns(app string) {
	g.az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + appOf("hello", helloRepo+":v1") + "," + app + `]}`
}

func TestADestroyByALimitedCallerKeepsARepositoryThatOthersUse(t *testing.T) {
	t.Parallel()
	const keptAnswer = `"repositoryKept":"` + helloRepo + `","repositoryKeptReason":"something else runs an image of it"`
	job := func(tags, image string) string {
		return `{"value":[{"name":"job-1","tags":` + tags + `,"properties":{"template":{"containers":[{"image":"` + image + `"}]}}}]}`
	}
	box := func(g *goneApp, app, revision, image string) {
		g.boxes.add("sandboxes", "box-1", app, revision, "image-1")
		g.boxes.add("diskimages", "image-1", strings.Split(revision, "--")[0], revision, "")
		g.boxes.items["diskimages/image-1"]["image"] = map[string]any{"base": image}
	}
	for name, c := range map[string]struct {
		set  func(g *goneApp)
		kept bool
	}{
		"another app, by tag":    {func(g *goneApp) { g.alsoRuns(appOf("payments", helloRepo+":v1")) }, true},
		"another app, by digest": {func(g *goneApp) { g.alsoRuns(appOf("payments", helloRepo+"@"+sha("v1"))) }, true},
		"a revision of another app": {func(g *goneApp) {
			g.alsoRuns(appOf("payments", "x"))
			g.az.ARM[appsPath+"payments/revisions"] = `{"value":[{"name":"payments--r1","properties":{"active":true,"template":{"containers":[{"image":"` + helloRepo + `:v1"}]}}}]}`
		}, true},
		"a job of nobody": {func(g *goneApp) { g.az.ARM[jobsList] = job(`{"App":"hello"}`, helloRepo+":v1") }, true},
		"a schedule of another app": {func(g *goneApp) {
			g.az.ARM[jobsList] = job(`{"App":"payments","ManagedBy":"shipelle","Schedule":"n"}`, helloRepo+":v1")
		}, true},
		"a sandbox of another app": {func(g *goneApp) { box(g, "payments", "payments--d1", helloRepo+"@"+sha("v1")) }, true},
		"a sandbox with its build": {func(g *goneApp) { box(g, "payments", "hello--d1", helloRepo+"@"+sha("v1")) }, true},
		"only itself":              {func(*goneApp) {}, false},
		"its own schedule": {func(g *goneApp) {
			g.az.ARM[jobsList] = `{"value":[` + strings.Replace(nightlyJSON, `"image":"old"`, `"image":"`+helloRepo+`:v1"`, 1) + `]}`
			g.az.ARM[nightlyPath] = nightlyJSON
		}, false},
		"its own sandbox":             {func(g *goneApp) { box(g, "hello", "hello--d1", helloRepo+"@"+sha("v1")) }, false},
		"another app, another image":  {func(g *goneApp) { g.alsoRuns(appOf("payments", testRegistry+"/apps/hello-x:v1")) }, false},
		"another app, other registry": {func(g *goneApp) { g.alsoRuns(appOf("payments", "other.example/apps/hello:v1")) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			g := newLimitedDestroy(t)
			c.set(g)
			code, body := g.destroyHello(t)
			if code != 200 || strings.Contains(body, keptAnswer) != c.kept || g.dp.repos["apps/hello"] != c.kept || strings.Contains(body, "payments") {
				t.Fatalf("%d %s, repositories %v", code, body, g.dp.repos)
			}
			if _, left := g.fv.value("hello--left"); left || g.az.ARM[appsPath+"hello"] != "" || !strings.Contains(body, `"secretsRemoved":["left"]`) {
				t.Errorf("not all else is removed: %s", body)
			}
		})
	}
}

func TestARepositoryThatWasKeptGoesWithADestroyWithoutALimit(t *testing.T) {
	t.Parallel()
	g := newLimitedDestroy(t)
	g.alsoRuns(appOf("payments", helloRepo+":v1"))
	for range 2 {
		if code, body := g.destroyHello(t); code != 200 || !strings.Contains(body, `"repositoryKept"`) || !g.dp.repos["apps/hello"] {
			t.Fatalf("limited: %d %s", code, body)
		}
	}
	code, body := g.call(t, "DELETE", "/v1/apps/hello", g.is.person("ann@example.com"), `{"confirm":"hello"}`)
	if code != 200 || !strings.Contains(body, `"repositoryRemoved":"`+helloRepo+`"`) || strings.Contains(body, "repositoryKept") || g.dp.repos["apps/hello"] {
		t.Errorf("without a limit: %d %s", code, body)
	}
}

func TestADestroyThatLeavesSomethingAlsoSaysThatTheRepositoryIsKept(t *testing.T) {
	t.Parallel()
	g := newLimitedDestroy(t)
	g.alsoRuns(appOf("payments", helloRepo+":v1"))
	g.refuseVault = func(r *http.Request) bool {
		return r.Method == "DELETE" && strings.HasSuffix(r.URL.Path, "/hello--left")
	}
	if code, body := g.destroyHello(t); code != 502 || !strings.Contains(body, "its secrets left are not removed") || !strings.Contains(body, "its registry repository "+helloRepo+" is kept, because something else runs an image of it") {
		t.Errorf("%d %s", code, body)
	}
}

func TestADestroyByALimitedCallerIsRefusedWhenTheImagesInUseCannotBeRead(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(g *goneApp){
		"the apps": func(g *goneApp) { g.az.Fail["GET "+strings.TrimSuffix(appsPath, "/")] = 500 },
		"the jobs": func(g *goneApp) { g.az.Fail["GET "+jobsList] = 403 },
		"the revisions": func(g *goneApp) {
			g.alsoRuns(appOf("payments", "x"))
			g.az.Fail["GET "+appsPath+"payments/revisions"] = 500
		},
		"the sandboxes": func(g *goneApp) { g.boxes.refuse["GET sandboxes"] = 403 },
		"the image of a sandbox": func(g *goneApp) {
			g.boxes.add("sandboxes", "box-1", "payments", "payments--d1", "image-1")
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newLimitedDestroy(t)
			set(g)
			code, body := g.destroyHello(t)
			if code != 502 || !strings.Contains(body, "nothing of hello is removed: finding the images in use") || strings.Contains(body, "payments") {
				t.Errorf("%d %s", code, body)
			}
			if _, left := g.fv.value("hello--left"); !left || len(g.az.Writes()) != 0 || !g.dp.repos["apps/hello"] {
				t.Errorf("something is removed: %+v", g.az.Writes())
			}
			if code, body := g.call(t, "DELETE", "/v1/apps/hello", g.is.person("ann@example.com"), `{"confirm":"hello"}`); strings.Contains(body, "images in use") {
				t.Errorf("without a limit: %d %s", code, body)
			}
		})
	}
}
