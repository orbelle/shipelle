package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

func newReleasesAPI(t *testing.T, clock *time.Time) (*apiEnv, *azfake.Server) {
	t.Helper()
	acr := newFakeACR(t, "shipelle-hello:v1", "shipelle-hello:v2", "shipelle-hello:v3")
	e, az := newDeployAPI(t, "shipelle", func(s *Server) {
		s.Images = acr.check()
		s.Now = func() time.Time { return *clock }
	})
	az.ARM[appsPath+"shipelle"] = pullSelfJSON
	return e, az
}

func readReleases(t *testing.T, e *apiEnv) []listedRelease {
	t.Helper()
	code, raw := e.call(t, "GET", "/v1/apps/hello/releases", e.is.sign("k1", claims(nil)), "")
	var out struct {
		App      string
		Releases []listedRelease
	}
	if err := json.Unmarshal([]byte(raw), &out); code != 200 || err != nil || out.App != "hello" {
		t.Fatalf("%d %s", code, raw)
	}
	return out.Releases
}

func summary(list []listedRelease) string {
	var out []string
	for _, r := range list {
		s := fmt.Sprintf("v%d %s", r.Version, r.State)
		if r.Serving {
			s += " serving"
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

func liveApp(ready, traffic string) string {
	return `{"name":"hello","tags":{"ManagedBy":"shipelle"},"properties":{"latestRevisionName":"` + ready + `","latestReadyRevisionName":"` + ready + `","configuration":{"ingress":{"external":true,"traffic":[` + traffic + `]}}}}`
}

const toLatest = `{"latestRevision":true,"weight":100}`

func deployThree(t *testing.T, e *apiEnv, az *azfake.Server, clock *time.Time) []string {
	t.Helper()
	var revs []string
	for i := 1; i <= 3; i++ {
		*clock = time.Date(2026, 12, i, 10, 0, 0, 0, time.UTC)
		code, res, raw := deployHello(t, e, deployBody(helloTOML, fmt.Sprintf("v%d", i)))
		if code != 200 {
			t.Fatalf("deploy %d: %d %s", i, code, raw)
		}
		revs = append(revs, res["revision"].(string))
		az.ARM[appsPath+"hello"] = liveApp(revs[i-1], toLatest)
	}
	return revs
}

func TestReleasesListsWhatAnAppHasRun(t *testing.T) {
	t.Parallel()
	var clock time.Time
	e, az := newReleasesAPI(t, &clock)
	revs := deployThree(t, e, az, &clock)
	az.ARM[appsPath+"hello/revisions"] = revisionsJSON(
		[4]string{revs[0], "2026-12-01T10:00:05Z", "Healthy", "inactive"},
		[4]string{revs[1], "2026-12-02T10:00:05Z", "Healthy", "inactive"},
		[4]string{revs[2], "2026-12-03T10:00:05Z", "Healthy", "active"})
	list := readReleases(t, e)
	if got := summary(list); got != "v3 complete serving, v2 complete, v1 complete" {
		t.Fatalf("%s", got)
	}
	for i, r := range list {
		n := 3 - i
		if r.Image != fmt.Sprintf("sharedregistry.azurecr.io/shipelle-hello:v%d", n) || r.Digest != newDigest || r.DeployedBy != "dev@example.com" || r.Revision != revs[n-1] || !r.DeployedAt.Equal(time.Date(2026, 12, n, 10, 0, 0, 0, time.UTC)) {
			t.Errorf("v%d: %+v", n, r)
		}
	}
}

func TestReleasesShowsARolledBackDeployAsFailed(t *testing.T) {
	t.Parallel()
	var clock time.Time
	e, az := newReleasesAPI(t, &clock)
	revs := deployThree(t, e, az, &clock)
	az.ARM[appsPath+"hello"] = liveApp(revs[1], toLatest)
	az.ARM[appsPath+"hello/revisions"] = revisionsJSON(
		[4]string{revs[1], "2026-12-02T10:00:05Z", "Healthy", "active"},
		[4]string{revs[2], "2026-12-03T10:00:05Z", "None", "active"})
	az.ARM[appsPath+"hello/revisions/"+revs[2]+"/deactivate"] = `{}`
	if got := summary(readReleases(t, e)); got != "v3 pending, v2 complete serving, v1 complete" {
		t.Fatalf("before the roll back: %s", got)
	}
	code, raw := e.call(t, "POST", "/v1/apps/hello/rollback", e.is.sign("k1", claims(nil)), `{"failed":"`+revs[2]+`"}`)
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	az.ARM[appsPath+"hello"] = liveApp(revs[2], `{"revisionName":"`+revs[1]+`","weight":100}`)
	if got := summary(readReleases(t, e)); got != "v3 failed, v2 complete serving, v1 complete" {
		t.Fatalf("after the roll back: %s", got)
	}
}

func TestReleasesShowsARolledBackDeployAsFailedWhenItsSchedulesAreNot(t *testing.T) {
	t.Parallel()
	var clock time.Time
	e, az := newReleasesAPI(t, &clock)
	e.fastOps()
	revs := deployThree(t, e, az, &clock)
	az.ARM[appsPath+"hello"] = liveApp(revs[1], toLatest)
	az.ARM[appsPath+"hello/revisions"] = revisionsJSON(
		[4]string{revs[1], "2026-12-02T10:00:05Z", "Healthy", "active"},
		[4]string{revs[2], "2026-12-03T10:00:05Z", "None", "active"})
	az.ARM[appsPath+"hello/revisions/"+revs[2]+"/deactivate"] = `{}`
	withJobs(az, nightlyJSON)
	code, raw := e.call(t, "POST", "/v1/apps/hello/rollback", e.is.sign("k1", claims(nil)), `{"failed":"`+revs[2]+`"}`)
	if code == 200 || !strings.Contains(raw, "schedule") {
		t.Fatalf("%d %s", code, raw)
	}
	if got := summary(readReleases(t, e)); got != "v3 failed, v2 complete serving, v1 complete" {
		t.Fatalf("after the roll back: %s", got)
	}
}

func TestReleasesMarksTheReleaseThatAScaledRevisionRuns(t *testing.T) {
	t.Parallel()
	var clock time.Time
	e, az := newReleasesAPI(t, &clock)
	deployThree(t, e, az, &clock)
	az.ARM[appsPath+"hello"] = liveApp("hello--scaled", toLatest)
	az.ARM[appsPath+"hello/revisions"] = revisionsJSON([4]string{"hello--scaled", "2026-12-04T10:00:00Z", "Healthy", "active"})
	if got := summary(readReleases(t, e)); got != "v3 complete serving, v2 complete, v1 complete" {
		t.Fatalf("%s", got)
	}
}

func TestReleasesShowsADeployThatAzureFailed(t *testing.T) {
	t.Parallel()
	var clock time.Time
	e, az := newReleasesAPI(t, &clock)
	az.ARM[appsPath+"hello"] = liveApp("hello--old", toLatest)
	az.ARM[appsPath+"hello/revisions"] = revisionsJSON()
	az.Async["PATCH "+appsPath+"hello"] = "Failed"
	if code, _, raw := deployHello(t, e, deployBody(helloTOML, "v1")); code != 502 {
		t.Fatalf("%d %s", code, raw)
	}
	if got := summary(readReleases(t, e)); got != "v1 failed" {
		t.Fatalf("%s", got)
	}
}

func TestReleasesOfAnAppThatDoesNotExist(t *testing.T) {
	t.Parallel()
	var clock time.Time
	e, _ := newReleasesAPI(t, &clock)
	code, raw := e.call(t, "GET", "/v1/apps/hello/releases", e.is.sign("k1", claims(nil)), "")
	if code != 404 || !strings.Contains(raw, "app hello not found in env dev") {
		t.Fatalf("%d %s", code, raw)
	}
}

func TestReleasesOfASandbox(t *testing.T) {
	t.Parallel()
	e, _, f := newSandboxDeployAPI(t)
	for range 2 {
		if code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1")); code != 200 {
			t.Fatalf("%d %s", code, raw)
		}
		time.Sleep(1100 * time.Millisecond)
	}
	f.state = []string{"Failed"}
	if code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1")); code == 200 {
		t.Fatalf("%d %s", code, raw)
	}
	list := readReleases(t, e)
	if got := summary(list); got != "v3 failed, v2 complete serving, v1 complete" {
		t.Fatalf("%s", got)
	}
	if list[1].Image != "sharedregistry.azurecr.io/shipelle-hello:v1" || list[1].Digest != newDigest {
		t.Fatalf("%+v", list[1])
	}
}

func TestReleasesKeepsTheNewestThatFitAndDestroyRemovesThem(t *testing.T) {
	t.Parallel()
	var clock time.Time
	e, az := newReleasesAPI(t, &clock)
	long := make([]storedRelease, 200)
	for i := range long {
		long[i] = storedRelease{Version: i + 1, Revision: fmt.Sprintf("hello--d%d", i), Image: strings.Repeat("x", 100), Digest: newDigest}
	}
	raw, _ := json.Marshal(long)
	e.fv.secrets[releasesKey("hello")] = string(raw)
	if code, _, raw := deployHello(t, e, deployBody(helloTOML, "v1")); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	kept, _ := e.fv.value(releasesKey("hello"))
	var list []storedRelease
	if err := json.Unmarshal([]byte(kept), &list); err != nil || len(kept) > maxValue || len(list) < 50 || list[len(list)-1].Version != 201 {
		t.Fatalf("%v: %d bytes, %d releases", err, len(kept), len(list))
	}
	az.ARM[appsPath+"hello"] = liveApp("hello--d1", toLatest)
	if code, raw := e.call(t, http.MethodDelete, "/v1/apps/hello", e.is.sign("k1", claims(nil)), `{"confirm":"hello"}`); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	if v, ok := e.fv.value(releasesKey("hello")); ok {
		t.Fatalf("left after destroy: %s", v)
	}
}
