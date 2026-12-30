package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/azfake"
	"github.com/orbelle/shipelle/internal/loganalytics"
)

func newRunsAPI(t *testing.T) (*apiEnv, *azfake.Server) {
	var srv *Server
	e, az := newDeployAPI(t, "shipelle", func(s *Server) { srv = s })
	srv.Logs = loganalytics.Client{BaseURL: az.URL, Tokens: staticTokens("logs-tok"), HTTP: az.Client()}
	azfake.Dev(az)
	az.ARM[appsPath+"hello"] = attachedJSON
	withJobs(az, nightlyJSON, foreignJSON)
	az.ARM[nightlyPath+"/executions"] = `{"value":[
		{"name":"hello-nightly-100","properties":{"status":"Succeeded","startTime":"2026-12-28T02:00:00Z","endTime":"2026-12-28T02:01:00Z"}},
		{"name":"hello-nightly-1001","properties":{"status":"Failed","startTime":"2026-12-29T02:00:00Z","endTime":"2026-12-29T02:00:09Z"}},
		{"name":"hello-nightly-102","properties":{"status":"Running","startTime":"2026-12-30T02:00:00Z"}}]}`
	return e, az
}

func TestRunsShowTimeResultAndOutput(t *testing.T) {
	t.Parallel()
	e, az := newRunsAPI(t)
	query := ""
	az.Logs = func(q string) (int, string) {
		query = q
		return 200, `{"tables":[{"columns":[{"name":"TimeGenerated"},{"name":"ContainerGroupName_s"},{"name":"Log_s"}],"rows":[
			["2026-12-29T02:00:05Z","hello-nightly-1001-abcde","it broke\n"],
			["2026-12-28T02:00:20Z","hello-nightly-100-abcde","second"],
			["2026-12-28T02:00:10.5Z","hello-nightly-100-abcde","first"]]}]}`
	}
	code, body := e.as(t, "GET", "/v1/apps/hello/runs", "")
	var got struct {
		Schedules []scheduleRow `json:"schedules"`
		Runs      []scheduleRun `json:"runs"`
	}
	if err := json.Unmarshal([]byte(body), &got); code != 200 || err != nil {
		t.Fatalf("runs: %d %s", code, body)
	}
	if len(got.Schedules) != 1 || got.Schedules[0] != (scheduleRow{"nightly", "0 2 * * *"}) || len(got.Runs) != 3 {
		t.Fatalf("runs: %s", body)
	}
	failed, passed := got.Runs[1], got.Runs[2]
	if got.Runs[0].Result != "Running" || !got.Runs[0].Ended.IsZero() || len(got.Runs[0].Output) != 0 {
		t.Fatalf("running: %+v", got.Runs[0])
	}
	if failed.Result != "Failed" || strings.Join(failed.Output, "|") != "it broke" || failed.Ended.Second() != 9 {
		t.Fatalf("failed: %+v", failed)
	}
	if passed.Schedule != "nightly" || passed.Result != "Succeeded" || strings.Join(passed.Output, "|") != "first|second" || passed.Started.Day() != 28 {
		t.Fatalf("passed: %+v", passed)
	}
	if !strings.Contains(query, "ContainerGroupName_s startswith 'hello-nightly-100-'") || !strings.Contains(query, "datetime(2026-12-28T01:55:00Z)") {
		t.Fatalf("query: %s", query)
	}
	if code, body := e.as(t, "GET", "/v1/apps/hello/runs?limit=1", ""); code != 200 || strings.Contains(body, "Failed") || !strings.Contains(body, "Running") {
		t.Fatalf("limit: %d %s", code, body)
	}
}

func TestRunsThatHaveNotStarted(t *testing.T) {
	t.Parallel()
	e, az := newRunsAPI(t)
	waiting := `{"name":"hello-nightly-103","properties":{"status":"Unknown"}}`
	started := `{"name":"hello-nightly-100","properties":{"status":"Succeeded","startTime":"2026-12-28T02:00:00Z","endTime":"2026-12-28T02:01:00Z"}}`
	queries := []string{}
	az.Logs = func(q string) (int, string) {
		queries = append(queries, q)
		return 200, `{"tables":[{"columns":[{"name":"TimeGenerated"},{"name":"ContainerGroupName_s"},{"name":"Log_s"}],"rows":[["2026-12-28T02:00:20Z","hello-nightly-100-abcde","done"]]}]}`
	}
	az.ARM[nightlyPath+"/executions"] = `{"value":[` + waiting + `]}`
	if code, body := e.as(t, "GET", "/v1/apps/hello/runs", ""); code != 200 || !strings.Contains(body, "hello-nightly-103") || len(queries) != 0 {
		t.Fatalf("only a waiting run: %d %s %q", code, body, queries)
	}
	az.ARM[nightlyPath+"/executions"] = `{"value":[` + waiting + `,` + started + `]}`
	if code, body := e.as(t, "GET", "/v1/apps/hello/runs", ""); code != 200 || !strings.Contains(body, "hello-nightly-103") || !strings.Contains(body, `"output":["done"]`) {
		t.Fatalf("a waiting run beside another: %d %s", code, body)
	}
	if len(queries) != 1 || !strings.Contains(queries[0], "datetime(2026-12-28T01:55:00Z)") || strings.Contains(queries[0], "hello-nightly-103") {
		t.Fatalf("queries: %q", queries)
	}
}

func TestRunsWithoutOutputOrSchedule(t *testing.T) {
	t.Parallel()
	e, az := newRunsAPI(t)
	az.Logs = func(string) (int, string) { return 400, "Failed to resolve table" }
	if code, body := e.as(t, "GET", "/v1/apps/hello/runs", ""); code != 200 || !strings.Contains(body, `"result":"Failed"`) {
		t.Fatalf("no output yet: %d %s", code, body)
	}
	withJobs(az, foreignJSON)
	if code, body := e.as(t, "GET", "/v1/apps/hello/runs", ""); code != 200 || !strings.Contains(body, `"schedules":[]`) || !strings.Contains(body, `"runs":[]`) {
		t.Fatalf("no schedule: %d %s", code, body)
	}
	for _, limit := range []string{"0", "51", "x"} {
		if code, _ := e.as(t, "GET", "/v1/apps/hello/runs?limit="+limit, ""); code != 400 {
			t.Errorf("limit %s: %d", limit, code)
		}
	}
	if code, _ := e.as(t, "GET", "/v1/apps/none/runs", ""); code != 404 {
		t.Errorf("no app: %d", code)
	}
}
