package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/azfake"
)

const rollbackAppJSON = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"properties":{"latestRevisionName":"hello--r3","latestReadyRevisionName":"hello--r1","configuration":{"activeRevisionsMode":"Single","secrets":[{"name":"greeting"}],"ingress":{"external":true,"targetPort":8080,"traffic":[{"latestRevision":true,"weight":100}]}}}}`

func revisionsJSON(revs ...[4]string) string {
	var out []map[string]any
	for _, r := range revs {
		out = append(out, map[string]any{"name": r[0], "properties": map[string]any{"createdTime": r[1], "healthState": r[2], "active": r[3] == "active"}})
	}
	b, _ := json.Marshal(map[string]any{"value": out})
	return string(b)
}

func rollbackAPI(t *testing.T, app, revs string) (*apiEnv, *azfake.Server) {
	t.Helper()
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[appsPath+"hello"] = app
	az.ARM[appsPath+"hello/revisions"] = revs
	for _, r := range []string{"hello--r0", "hello--r1", "hello--r2", "hello--r3", "hello--r4"} {
		for _, verb := range []string{"activate", "deactivate"} {
			az.ARM[appsPath+"hello/revisions/"+r+"/"+verb] = `{}`
		}
	}
	return e, az
}

func writePaths(az *azfake.Server) []string {
	var out []string
	for _, w := range az.Writes() {
		out = append(out, w.Method+" "+strings.TrimPrefix(w.Path, appsPath))
	}
	return out
}

var (
	revR0 = [4]string{"hello--r0", "2026-12-01T00:00:00Z", "Unhealthy", "inactive"}
	revR1 = [4]string{"hello--r1", "2026-12-02T00:00:00Z", "Healthy", "inactive"}
	revR2 = [4]string{"hello--r2", "2026-12-03T00:00:00Z", "Healthy", "active"}
	revR3 = [4]string{"hello--r3", "2026-12-04T00:00:00Z", "None", "active"}
	revR4 = [4]string{"hello--r4", "2026-12-05T00:00:00Z", "Healthy", "inactive"}
)

func TestRollbackPinsLastHealthyRevision(t *testing.T) {
	t.Parallel()
	e, az := rollbackAPI(t, rollbackAppJSON, revisionsJSON(revR0, revR1, revR2, revR3, revR4))
	code, body := e.call(t, "POST", "/v1/apps/hello/rollback", e.is.sign("k1", claims(nil)), `{"failed":"hello--r3"}`)
	if code != 200 || !strings.Contains(body, `"serving":"hello--r2"`) || !strings.Contains(body, `"deactivated":true`) || !strings.Contains(body, `"activated":false`) {
		t.Fatalf("rollback: %d %s", code, body)
	}
	if got := strings.Join(writePaths(az), ","); got != "PATCH hello,POST hello/revisions/hello--r3/deactivate" {
		t.Fatalf("writes: %s", got)
	}
	var patch map[string]any
	if err := json.Unmarshal([]byte(az.Writes()[0].Body), &patch); err != nil {
		t.Fatal(err)
	}
	cfg := patch["properties"].(map[string]any)["configuration"].(map[string]any)
	if cfg["activeRevisionsMode"] != "Multiple" || cfg["secrets"] != nil {
		t.Fatalf("configuration: %v", cfg)
	}
	ingress := cfg["ingress"].(map[string]any)
	traffic, _ := json.Marshal(ingress["traffic"])
	if string(traffic) != `[{"revisionName":"hello--r2","weight":100}]` || ingress["external"] != true || ingress["targetPort"] != float64(8080) {
		t.Fatalf("ingress: %v", ingress)
	}
	if patch["properties"].(map[string]any)["template"] != nil {
		t.Fatalf("a rollback starts a new revision: %s", az.Writes()[0].Body)
	}
	if !strings.Contains(e.logs.String(), `"msg":"app.rollback"`) || !strings.Contains(e.logs.String(), `"serving":"hello--r2"`) {
		t.Fatalf("no audit: %s", e.logs.String())
	}
}

func TestRollbackActivatesInactiveHealthy(t *testing.T) {
	t.Parallel()
	r2 := revR2
	r2[3] = "inactive"
	e, az := rollbackAPI(t, rollbackAppJSON, revisionsJSON(revR1, r2, revR3))
	code, body := e.call(t, "POST", "/v1/apps/hello/rollback", e.is.sign("k1", claims(nil)), `{"failed":"hello--r3"}`)
	if code != 200 || !strings.Contains(body, `"serving":"hello--r2"`) || !strings.Contains(body, `"activated":true`) {
		t.Fatalf("rollback: %d %s", code, body)
	}
	if got := strings.Join(writePaths(az), ","); got != "POST hello/revisions/hello--r2/activate,PATCH hello,POST hello/revisions/hello--r3/deactivate" {
		t.Fatalf("writes: %s", got)
	}
}

func TestRollbackNoHealthyRevision(t *testing.T) {
	t.Parallel()
	e, az := rollbackAPI(t, rollbackAppJSON, revisionsJSON(revR0, revR3, revR4))
	code, body := e.call(t, "POST", "/v1/apps/hello/rollback", e.is.sign("k1", claims(nil)), `{"failed":"hello--r3"}`)
	if code != 409 || !strings.Contains(body, "no revision older than hello--r3 that is healthy") {
		t.Fatalf("rollback with nothing healthy: %d %s", code, body)
	}
	if w := writePaths(az); len(w) != 0 {
		t.Fatalf("writes: %v", w)
	}
}

func TestRollbackRefuses(t *testing.T) {
	t.Parallel()
	protected := strings.Replace(rollbackAppJSON, `"ManagedBy":"shipelle"`, `"ManagedBy":"shipelle","Protected":"true"`, 1)
	e, az := rollbackAPI(t, protected, revisionsJSON(revR2, revR3))
	code, body := e.call(t, "POST", "/v1/apps/hello/rollback", e.is.sign("k1", claims(nil)), `{"failed":"hello--r3"}`)
	if code != 409 || !strings.Contains(body, "roll back") {
		t.Fatalf("rollback of a protected app: %d %s", code, body)
	}
	for _, bad := range []string{`{}`, `{"failed":"other--r3"}`, `not json`} {
		if code, body := e.call(t, "POST", "/v1/apps/hello/rollback", e.is.sign("k1", claims(nil)), bad); code != 400 {
			t.Fatalf("body %s: %d %s", bad, code, body)
		}
	}
	if w := writePaths(az); len(w) != 0 {
		t.Fatalf("writes: %v", w)
	}
}

func TestLastHealthy(t *testing.T) {
	t.Parallel()
	var revs []revisionRow
	if err := json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(revisionsJSON(revR0, revR1, revR2, revR4), `{"value":`), "}")), &revs); err != nil {
		t.Fatal(err)
	}
	if got, ok := lastHealthy(revs, "hello--gone"); !ok || got.Name != "hello--r4" {
		t.Fatalf("a failed revision not listed: %v %v", got.Name, ok)
	}
	if got, ok := lastHealthy(revs, "hello--r4"); !ok || got.Name != "hello--r2" {
		t.Fatalf("newest healthy before r4: %v %v", got.Name, ok)
	}
	if _, ok := lastHealthy(revs[:1], "hello--r4"); ok {
		t.Fatal("an unhealthy revision was picked")
	}
}
