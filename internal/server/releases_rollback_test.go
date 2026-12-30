package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

func putBack(t *testing.T, e *apiEnv, version int, revision string) (int, map[string]any, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"revision": revision, "timeoutSeconds": 60})
	code, raw := e.call(t, "POST", fmt.Sprintf("/v1/apps/hello/releases/%d/rollback", version), e.is.sign("k1", claims(nil)), string(body))
	var res map[string]any
	_ = json.Unmarshal([]byte(raw), &res)
	return code, res, raw
}

func lastPatch(t *testing.T, az *azfake.Server) (configuration, template, whole map[string]any) {
	t.Helper()
	w := az.Writes()
	last := w[len(w)-1]
	if last.Method != "PATCH" || last.Path != appsPath+"hello" {
		t.Fatalf("the last write: %s %s", last.Method, last.Path)
	}
	if err := json.Unmarshal([]byte(last.Body), &whole); err != nil {
		t.Fatal(err)
	}
	props := whole["properties"].(map[string]any)
	configuration, _ = props["configuration"].(map[string]any)
	template, _ = props["template"].(map[string]any)
	return configuration, template, whole
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func deployTwo(t *testing.T, e *apiEnv, az *azfake.Server, clock *time.Time) []string {
	t.Helper()
	newer := strings.NewReplacer("port = 8080", "port = 9090", "dev-override", "newer", "max = 2", "max = 5").Replace(helloTOML)
	var revs []string
	for i, config := range []string{helloTOML, newer} {
		*clock = time.Date(2026, 12, i+1, 10, 0, 0, 0, time.UTC)
		code, res, raw := deployHello(t, e, deployBody(config, fmt.Sprintf("v%d", i+1)))
		if code != 200 {
			t.Fatalf("%d %s", code, raw)
		}
		revs = append(revs, res["revision"].(string))
		az.ARM[appsPath+"hello"] = liveApp(revs[i], toLatest)
	}
	az.ARM[appsPath+"hello/revisions"] = revisionsJSON(
		[4]string{revs[0], "2026-12-01T10:00:05Z", "Healthy", "inactive"},
		[4]string{revs[1], "2026-12-02T10:00:05Z", "Healthy", "active"})
	return revs
}

func TestAnEarlierReleaseTakesTheTrafficOnceItIsHealthy(t *testing.T) {
	t.Parallel()
	var clock time.Time
	e, az := newReleasesAPI(t, &clock)
	revs := deployTwo(t, e, az, &clock)
	e.fv.secrets["hello--greeting"] = "changed since"
	az.Merge = true
	clock = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

	code, res, raw := putBack(t, e, 1, "")
	image := "sharedregistry.azurecr.io/shipelle-hello:v1@" + newDigest
	made, _ := res["revision"].(string)
	if code != 200 || res["state"] != "staged" || res["image"] != image || res["previous"] != revs[1] || made == revs[0] || !strings.HasPrefix(made, "hello--d") {
		t.Fatalf("%d %s", code, raw)
	}
	cfg, tmpl, whole := lastPatch(t, az)
	if cfg["activeRevisionsMode"] != "Multiple" || asJSON(cfg["ingress"]) != `{"traffic":[{"revisionName":"`+revs[1]+`","weight":100}]}` || whole["tags"] != nil {
		t.Fatalf("the release that serves is touched before the other is healthy: %s", asJSON(whole))
	}
	if !strings.Contains(asJSON(cfg["secrets"]), `"value":"changed since"`) {
		t.Fatal("the present secrets are not used")
	}
	c := asJSON(tmpl["containers"])
	if !strings.Contains(c, image) || !strings.Contains(c, `"value":"dev-override"`) || !strings.Contains(c, `"port":8080`) || !strings.Contains(asJSON(tmpl["scale"]), `"maxReplicas":2`) {
		t.Fatalf("not the image and configuration of v1: %s", asJSON(tmpl))
	}
	az.ARM[appsPath+"hello"] = strings.Replace(liveApp(revs[1], `{"revisionName":"`+revs[1]+`","weight":100}`), `"latestRevisionName":"`+revs[1], `"latestRevisionName":"`+made, 1)
	if got := summary(readReleases(t, e)); got != "v3 pending, v2 complete serving, v1 complete" {
		t.Fatalf("%s", got)
	}

	if code, res, raw = putBack(t, e, 1, made); code != 200 || res["revision"] != made || res["state"] == "staged" {
		t.Fatalf("%d %s", code, raw)
	}
	cfg, tmpl, _ = lastPatch(t, az)
	ingress := cfg["ingress"].(map[string]any)
	if tmpl != nil || cfg["activeRevisionsMode"] != "Single" || ingress["targetPort"] != float64(8080) || asJSON(ingress["traffic"]) != `[{"latestRevision":true,"weight":100}]` {
		t.Fatalf("configuration %s, template %v", asJSON(cfg["ingress"]), tmpl)
	}
	az.ARM[appsPath+"hello"] = liveApp(made, toLatest)
	list := readReleases(t, e)
	if got := summary(list); got != "v3 complete serving, v2 complete, v1 complete" {
		t.Fatalf("%s", got)
	}
	if list[0].Image != list[2].Image || list[0].Digest != list[2].Digest || !list[0].DeployedAt.Equal(clock) || list[0].Revision != made {
		t.Fatalf("%+v", list[0])
	}
	if strings.Contains(e.logs.String()+raw, "changed since") {
		t.Fatal("the value of a secret is shown")
	}
	if code, res, raw := putBack(t, e, 3, ""); code != 200 || res["image"] != image {
		t.Fatalf("a release that was put back is not kept: %d %s", code, raw)
	}
}

func TestAReleaseThatIsNotHealthyAgainLeavesTheOneThatServes(t *testing.T) {
	t.Parallel()
	var clock time.Time
	e, az := newReleasesAPI(t, &clock)
	revs := deployThree(t, e, az, &clock)
	pinned := `{"revisionName":"` + revs[1] + `","weight":100}`
	az.ARM[appsPath+"hello"] = liveApp(revs[2], pinned)
	az.Merge = true
	_, res, raw := putBack(t, e, 1, "")
	made, _ := res["revision"].(string)
	cfg, _, _ := lastPatch(t, az)
	if made == "" || asJSON(cfg["ingress"]) != `{"traffic":[`+pinned+`]}` {
		t.Fatalf("%s: %s", raw, asJSON(cfg["ingress"]))
	}
	az.ARM[appsPath+"hello/revisions"] = revisionsJSON(
		[4]string{revs[1], "2026-12-02T10:00:05Z", "Healthy", "active"},
		[4]string{revs[2], "2026-12-03T10:00:05Z", "Healthy", "inactive"},
		[4]string{made, "2026-12-04T10:00:05Z", "Unhealthy", "active"})
	az.ARM[appsPath+"hello/revisions/"+made+"/deactivate"] = `{}`
	code, body := e.call(t, "POST", "/v1/apps/hello/rollback", e.is.sign("k1", claims(nil)), `{"failed":"`+made+`"}`)
	if code != 200 || !strings.Contains(body, `"serving":"`+revs[1]+`"`) || !strings.Contains(body, `"deactivated":true`) {
		t.Fatalf("%d %s", code, body)
	}
	if got := summary(readReleases(t, e)); !strings.HasPrefix(got, "v4 failed, ") || !strings.Contains(got, "v2 complete serving") {
		t.Fatalf("%s", got)
	}
}

func TestANewerDeployKeepsTheTrafficOfAReleaseThatIsPutBack(t *testing.T) {
	t.Parallel()
	for _, health := range []string{"Healthy", "Unhealthy"} {
		var clock time.Time
		e, az := newReleasesAPI(t, &clock)
		revs := deployTwo(t, e, az, &clock)
		_, res, raw := putBack(t, e, 1, "")
		made, _ := res["revision"].(string)
		if made == "" {
			t.Fatal(raw)
		}
		clock = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
		code, res, raw := deployHello(t, e, deployBody(helloTOML, "v3"))
		if code != 200 {
			t.Fatalf("%d %s", code, raw)
		}
		newer := res["revision"].(string)
		az.ARM[appsPath+"hello"] = liveApp(newer, toLatest)
		az.ARM[appsPath+"hello/revisions"] = revisionsJSON(
			[4]string{revs[1], "2026-12-02T10:00:05Z", "Healthy", "inactive"},
			[4]string{made, "2026-12-03T10:00:05Z", health, "active"},
			[4]string{newer, "2026-12-04T10:00:05Z", "Healthy", "active"})
		writes := len(az.Writes())
		if code, _, raw := putBack(t, e, 1, made); code != 409 || !strings.Contains(raw, "a newer change took its place") {
			t.Fatalf("%d %s", code, raw)
		}
		code, body := e.call(t, "POST", "/v1/apps/hello/rollback", e.is.sign("k1", claims(nil)), `{"failed":"`+made+`"}`)
		if code != 200 || !strings.Contains(body, `"serving":"`+newer+`"`) || !strings.Contains(body, `"newer":"`+newer+`"`) {
			t.Fatalf("%d %s", code, body)
		}
		if len(az.Writes()) != writes {
			t.Fatalf("%s: the newer deploy is touched: %v", health, writePaths(az)[writes:])
		}
		if got := summary(readReleases(t, e)); got != "v4 complete serving, v3 failed, v2 complete, v1 complete" {
			t.Fatalf("%s", got)
		}
	}
}

func TestAConfigurationTooLargeToKeepLeavesTheEarlierOnes(t *testing.T) {
	t.Parallel()
	var clock time.Time
	e, az := newReleasesAPI(t, &clock)
	deployTwo(t, e, az, &clock)
	before, _ := e.fv.value(configsKey("hello"))
	random := rand.New(rand.NewSource(1))
	noise := make([]byte, 40*1024)
	for i := range noise {
		noise[i] = byte('a' + random.Intn(26))
	}
	code, _, raw := deployHello(t, e, deployBody(helloTOML+"\n# "+string(noise)+"\n", "v3"))
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	if after, _ := e.fv.value(configsKey("hello")); after != before {
		t.Fatal("the kept configurations are changed")
	}
	if !strings.Contains(e.logs.String(), "is too large to keep") {
		t.Fatal("nothing is logged")
	}
	if code, _, raw := putBack(t, e, 3, ""); code != 409 || !strings.Contains(raw, "does not keep the configuration of release v3") {
		t.Fatalf("%d %s", code, raw)
	}
	if code, _, raw := putBack(t, e, 1, ""); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
}

func TestAPrivateAppStaysPrivateUntilItsPublicReleaseIsHealthy(t *testing.T) {
	t.Parallel()
	e, az, _ := newPrivateAPI(t)
	code, res, raw := deployHello(t, e, deployBody(helloTOML, "v1"))
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	serves := res["revision"].(string)
	az.ARM[appsPath+"hello"] = strings.Replace(liveApp(serves, toLatest), `"ManagedBy":"shipelle"`, `"ManagedBy":"shipelle","Access":"private"`, 1)
	before := len(az.Writes())
	if code, _, raw := putBack(t, e, 1, ""); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	cfg, tmpl, whole := lastPatch(t, az)
	if len(az.Writes()) != before+1 || whole["tags"] != nil || !strings.Contains(asJSON(cfg["secrets"]), `"name":"`+authSecret+`"`) || strings.Contains(asJSON(tmpl["volumes"]), authSecret) {
		t.Fatalf("the sign-in of the app that serves is touched: %v %s", writePaths(az), asJSON(tmpl["volumes"]))
	}
}

func TestTheSchedulesFollowAReleaseThatIsPutBackWithItsTraffic(t *testing.T) {
	t.Parallel()
	for _, status := range []int{0, 403} {
		var clock time.Time
		e, az := newReleasesAPI(t, &clock)
		e.fastOps()
		withJobs(az)
		clock = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		if code, _, raw := deployHello(t, e, deployBody(helloTOML+nightlyTOML, "v1")); code != 200 {
			t.Fatalf("%d %s", code, raw)
		}
		withJobs(az, nightlyJSON)
		clock = clock.Add(24 * time.Hour)
		code, res, raw := deployHello(t, e, deployBody(helloTOML, "v2"))
		if code != 200 {
			t.Fatalf("%d %s", code, raw)
		}
		serves := res["revision"].(string)
		withJobs(az)
		az.ARM[appsPath+"hello"] = liveApp(serves, toLatest)
		before := len(jobWrites(az))
		code, res, raw = putBack(t, e, 1, "")
		made, _ := res["revision"].(string)
		if code != 200 || len(jobWrites(az)) != before || asJSON(res["schedules"]) != "[]" {
			t.Fatalf("a schedule is changed before the release is healthy: %d %s", code, raw)
		}
		az.ARM[appsPath+"hello"] = liveApp(made, `{"revisionName":"`+serves+`","weight":100}`)
		if status != 0 {
			az.Fail["PUT "+nightlyPath] = status
		}
		code, res, raw = putBack(t, e, 1, made)
		writes := jobWrites(az)[before:]
		if code != 200 || len(writes) != 1 || writes[0].Method != "PUT" || writes[0].Path != nightlyPath || !strings.Contains(writes[0].Body, "shipelle-hello:v1@"+newDigest) {
			t.Fatalf("%d %s %+v", code, raw, writes)
		}
		if problem, _ := res["problem"].(string); (status != 0) != strings.Contains(problem, "schedule nightly is not set up") {
			t.Fatalf("%d: %s", status, raw)
		}
	}
}

func TestAReleaseThatCannotBePutBackChangesNothing(t *testing.T) {
	t.Parallel()
	var clock time.Time
	e, az := newReleasesAPI(t, &clock)
	revs := deployTwo(t, e, az, &clock)
	var stored []storedRelease
	raw, _ := e.fv.value(releasesKey("hello"))
	_ = json.Unmarshal([]byte(raw), &stored)
	old := storedRelease{Version: 7, Revision: "hello--old", Image: "sharedregistry.azurecr.io/shipelle-hello:v0"}
	e.fv.secrets[releasesKey("hello")] = asJSON(append(stored, old))
	writes, secrets := len(az.Writes()), maps.Clone(e.fv.secrets)
	for _, c := range []struct {
		version  int
		revision string
		want     string
	}{
		{9, "", "app hello has no release v9 in env dev"},
		{7, "", "does not keep the configuration of release v7"},
		{1, revs[0], "is not the newest of hello"},
	} {
		if code, _, raw := putBack(t, e, c.version, c.revision); code != 409 || !strings.Contains(raw, c.want) {
			t.Errorf("v%d: %d %s", c.version, code, raw)
		}
	}
	if len(az.Writes()) != writes || !maps.Equal(secrets, e.fv.secrets) {
		t.Fatal("something is changed")
	}
	delete(az.ARM, appsPath+"hello")
	if code, _, raw := putBack(t, e, 1, ""); code != 404 {
		t.Fatalf("an app that is gone: %d %s", code, raw)
	}
}

func TestASandboxGoesBackToTheDigestOfAnEarlierRelease(t *testing.T) {
	t.Parallel()
	e, _, f := newSandboxDeployAPI(t)
	for _, config := range []string{sandboxTOML, strings.Replace(sandboxTOML, `MODE = "dev"`, `MODE = "newer"`, 1)} {
		if code, _, raw := deployHello(t, e, deployBody(config, "v1")); code != 200 {
			t.Fatalf("%d %s", code, raw)
		}
		time.Sleep(1100 * time.Millisecond)
	}
	first := "sha256:" + strings.Repeat("1", 64)
	raw, _ := e.fv.value(releasesKey("hello"))
	e.fv.secrets[releasesKey("hello")] = strings.Replace(raw, newDigest, first, 1)
	code, res, raw := putBack(t, e, 1, "")
	if code != 200 || res["state"] != "done" || res["image"] != "sharedregistry.azurecr.io/shipelle-hello@"+first {
		t.Fatalf("%d %s", code, raw)
	}
	boxes := f.bodies["sandboxes"]
	if env := asJSON(boxes[len(boxes)-1]["environment"]); !strings.Contains(env, `"MODE":"dev"`) {
		t.Fatalf("not the configuration of v1: %s", env)
	}
	if got := summary(readReleases(t, e)); got != "v3 complete serving, v2 complete, v1 complete" {
		t.Fatalf("%s", got)
	}
}

func TestTheNewestConfigurationsThatFitAreKeptAndDestroyRemovesThem(t *testing.T) {
	t.Parallel()
	var clock time.Time
	e, az := newReleasesAPI(t, &clock)
	random := rand.New(rand.NewSource(1))
	var list []keptConfig
	for i := range 60 {
		noise := make([]byte, 700)
		for j := range noise {
			noise[j] = byte('!' + random.Intn(90))
		}
		list = append(list, keptConfig{Revision: fmt.Sprintf("hello--d%d", i), Config: string(noise)})
	}
	e.fv.secrets[configsKey("hello")] = asJSON(packConfigs(list))
	code, res, raw := deployHello(t, e, deployBody(helloTOML, "v1"))
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	var packed []byte
	kept, _ := e.fv.value(configsKey("hello"))
	if err := json.Unmarshal([]byte(kept), &packed); err != nil || len(kept) > maxValue || len(kept) < maxValue/2 {
		t.Fatalf("%v: %d bytes", err, len(kept))
	}
	az.ARM[appsPath+"hello"] = liveApp(res["revision"].(string), toLatest)
	if code, _, raw := putBack(t, e, 1, ""); code != 200 {
		t.Fatalf("the newest is not kept: %d %s", code, raw)
	}
	if code, raw := e.call(t, "DELETE", "/v1/apps/hello", e.is.sign("k1", claims(nil)), `{"confirm":"hello"}`); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	if _, ok := e.fv.value(configsKey("hello")); ok {
		t.Fatal("left after destroy")
	}
}
