package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

func canaryBody(config, revision string, share int) string {
	b, _ := json.Marshal(map[string]any{"config": config, "tag": "v2", "revision": revision, "share": share})
	return string(b)
}

func callCanary(t *testing.T, e *apiEnv, config, revision string, share int) (int, map[string]any, string) {
	t.Helper()
	code, raw := e.call(t, "POST", "/v1/apps/hello/canary", e.is.sign("k1", claims(nil)), canaryBody(config, revision, share))
	var res map[string]any
	_ = json.Unmarshal([]byte(raw), &res)
	return code, res, raw
}

func split(earlier string, rest int, newer string, share int) string {
	return fmt.Sprintf(`{"revisionName":"%s","weight":%d},{"revisionName":"%s","weight":%d}`, earlier, rest, newer, share)
}

func liveCanary(newest, traffic string) string {
	return strings.Replace(liveApp(newest, traffic), `"external":true`, `"external":true,"targetPort":8080`, 1)
}

func startCanary(t *testing.T) (e *apiEnv, az *azfake.Server, earlier, made string) {
	t.Helper()
	var clock time.Time
	e, az = newReleasesAPI(t, &clock)
	clock = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	code, res, raw := deployHello(t, e, deployBody(helloTOML, "v1"))
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	earlier = res["revision"].(string)
	az.ARM[appsPath+"hello"] = liveCanary(earlier, toLatest)
	clock = clock.Add(24 * time.Hour)
	code, res, raw = callCanary(t, e, helloTOML, "", 10)
	made, _ = res["revision"].(string)
	if code != 200 || res["state"] != "staged" || res["previous"] != earlier || made == "" || made == earlier {
		t.Fatalf("%d %s", code, raw)
	}
	cfg, tmpl, whole := lastPatch(t, az)
	if cfg["activeRevisionsMode"] != "Multiple" || asJSON(cfg["ingress"]) != `{"traffic":[{"revisionName":"`+earlier+`","weight":100}]}` || whole["tags"] != nil || !strings.Contains(asJSON(tmpl["containers"]), "shipelle-hello:v2") {
		t.Fatalf("the canary has traffic before it is healthy: %s", asJSON(whole))
	}
	az.ARM[appsPath+"hello"] = liveCanary(made, `{"revisionName":"`+earlier+`","weight":100}`)
	az.ARM[appsPath+"hello/revisions"] = revisionsJSON(
		[4]string{earlier, "2026-12-01T10:00:05Z", "Healthy", "active"},
		[4]string{made, "2026-12-02T10:00:05Z", "Healthy", "active"})
	return e, az, earlier, made
}

func TestACanaryGetsItsShareThenAllTraffic(t *testing.T) {
	t.Parallel()
	e, az, earlier, made := startCanary(t)
	code, res, raw := callCanary(t, e, helloTOML, made, 10)
	if code != 200 || res["previous"] != earlier || res["share"] != 10.0 {
		t.Fatalf("%d %s", code, raw)
	}
	cfg, tmpl, _ := lastPatch(t, az)
	if want := `{"ingress":{"traffic":[` + split(earlier, 90, made, 10) + `]}}`; tmpl != nil || asJSON(cfg) != want {
		t.Fatalf("%s", asJSON(cfg))
	}
	if !strings.Contains(e.logs.String(), `"msg":"app.canary"`) {
		t.Fatal("the share is not recorded")
	}
	for _, traffic := range []string{split(earlier, 90, made, 10), split(made, 10, earlier, 90)} {
		az.ARM[appsPath+"hello"] = liveCanary(made, traffic)
		if got := summary(readReleases(t, e)); got != "v2 pending, v1 complete serving" {
			t.Fatalf("%s", got)
		}
	}
	if code, _, raw = callCanary(t, e, helloTOML, made, 0); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	cfg, tmpl, _ = lastPatch(t, az)
	if tmpl != nil || cfg["activeRevisionsMode"] != "Single" || asJSON(cfg["ingress"].(map[string]any)["traffic"]) != `[`+toLatest+`]` {
		t.Fatalf("%s", asJSON(cfg["ingress"]))
	}
	az.ARM[appsPath+"hello"] = liveCanary(made, toLatest)
	if got := summary(readReleases(t, e)); got != "v2 complete serving, v1 complete" {
		t.Fatalf("%s", got)
	}
}

func undoCanary(t *testing.T, e *apiEnv, az *azfake.Server, made, answer string) string {
	t.Helper()
	az.ARM[appsPath+"hello/revisions/"+made+"/deactivate"] = `{}`
	before := len(az.Writes())
	code, raw := e.call(t, "POST", "/v1/apps/hello/rollback", e.is.sign("k1", claims(nil)), `{"failed":"`+made+`"}`)
	if code != 200 || !strings.Contains(raw, `"deactivated":true,`) || !strings.Contains(raw, answer) {
		t.Fatalf("%d %s", code, raw)
	}
	var patch struct {
		Properties struct {
			Configuration struct {
				Ingress struct{ Traffic any }
			}
		}
	}
	if err := json.Unmarshal([]byte(az.Writes()[before].Body), &patch); err != nil {
		t.Fatal(err)
	}
	return asJSON(patch.Properties.Configuration.Ingress.Traffic)
}

func TestAnUnhealthyCanaryGivesTheEarlierReleaseAllTraffic(t *testing.T) {
	t.Parallel()
	for _, first := range []bool{true, false} {
		e, az, earlier, made := startCanary(t)
		traffic := split(earlier, 40, made, 60)
		if !first {
			traffic = split(made, 60, earlier, 40)
		}
		az.ARM[appsPath+"hello"] = liveCanary(made, traffic)
		az.ARM[appsPath+"hello/revisions"] = revisionsJSON(
			[4]string{earlier, "2026-12-01T10:00:05Z", "Healthy", "active"},
			[4]string{"hello--other", "2026-12-01T20:00:00Z", "Healthy", "inactive"},
			[4]string{made, "2026-12-02T10:00:05Z", "Unhealthy", "active"})
		if got := undoCanary(t, e, az, made, `"newer":"","newerShare":0,"serving":"`+earlier+`"`); got != `[{"revisionName":"`+earlier+`","weight":100}]` {
			t.Fatalf("%s", got)
		}
		if got := summary(readReleases(t, e)); got != "v2 failed, v1 complete serving" {
			t.Fatalf("%s", got)
		}
	}
}

func TestACanaryThatIsTakenBackLeavesTheShareOfANewerOne(t *testing.T) {
	t.Parallel()
	const newer = "hello--newer"
	for _, c := range []struct {
		traffic func(earlier string) string
		share   int
		serving string
	}{
		{func(earlier string) string { return split(earlier, 90, newer, 10) }, 10, ""},
		{func(earlier string) string { return split(newer, 10, earlier, 90) }, 10, ""},
		{func(string) string { return `{"revisionName":"` + newer + `","weight":100}` }, 100, newer},
	} {
		e, az, earlier, made := startCanary(t)
		traffic, serving := c.traffic(earlier), c.serving
		if serving == "" {
			serving = earlier
		}
		az.ARM[appsPath+"hello"] = liveCanary(newer, traffic)
		az.ARM[appsPath+"hello/revisions"] = revisionsJSON(
			[4]string{earlier, "2026-12-01T10:00:05Z", "Healthy", "active"},
			[4]string{made, "2026-12-02T10:00:05Z", "Unhealthy", "active"},
			[4]string{newer, "2026-12-02T10:01:00Z", "Healthy", "active"})
		answer := fmt.Sprintf(`"newer":"%s","newerShare":%d,"serving":"%s"`, newer, c.share, serving)
		if got := undoCanary(t, e, az, made, answer); got != `[`+traffic+`]` {
			t.Errorf("%s", got)
		}
	}
}

func TestACanaryThatIsRefusedChangesNothing(t *testing.T) {
	t.Parallel()
	e, az, earlier, made := startCanary(t)
	writes := len(az.Writes())
	newPort := strings.Replace(helloTOML, "port = 8080", "port = 9090", 1)
	for _, c := range []struct {
		config, revision string
		share, code      int
		want             string
	}{
		{helloTOML, "", 0, 400, "share must be 1 to 99"},
		{helloTOML, made, 100, 400, "share must be 1 to 99"},
		{helloTOML, made, -1, 400, "share must be 1 to 99"},
		{helloTOML, earlier, 10, 409, "a newer change took its place"},
		{helloTOML, earlier, 0, 409, "a newer change took its place"},
		{newPort, "", 10, 409, "serves on port 8080"},
		{sandboxTOML, "", 10, 400, "no traffic to share"},
	} {
		if code, _, raw := callCanary(t, e, c.config, c.revision, c.share); code != c.code || !strings.Contains(raw, c.want) {
			t.Errorf("%q %d: %d %s", c.revision, c.share, code, raw)
		}
	}
	az.ARM[appsPath+"hello"] = liveCanary(made, toLatest)
	if code, _, raw := callCanary(t, e, helloTOML, made, 10); code != 409 || !strings.Contains(raw, "none to share with") {
		t.Errorf("%d %s", code, raw)
	}
	if len(az.Writes()) != writes {
		t.Fatalf("%v", writePaths(az)[writes:])
	}
}

func TestTheFirstReleaseOfAnAppIsNoCanary(t *testing.T) {
	t.Parallel()
	var clock time.Time
	e, _ := newReleasesAPI(t, &clock)
	if code, res, raw := callCanary(t, e, helloTOML, "", 10); code != 200 || res["state"] == "staged" || res["created"] != true {
		t.Fatalf("%d %s", code, raw)
	}
}
