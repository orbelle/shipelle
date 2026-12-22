package server

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/loganalytics"
)

const (
	controlEnv   = "ISOLATION_CONTROL"
	smokePassed  = "smoke: all checks passed"
	smokeFailed  = "smoke: FAIL"
	isolationRes = "isolation: result:"
	allRefused   = "isolation: result: all refused"
	controlFail  = "FAIL reached: control"
)

const TestNotConfigured = "test_not_configured"

var executionName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,80}$`)

type jobTest struct {
	name    string
	job     string
	setting string
	control string
	prefix  string
}

func (s *Server) environmentTest(name string) (jobTest, bool) {
	switch name {
	case "smoke":
		return jobTest{name: name, job: s.Tests.SmokeJob, setting: "SHIPELLE_SERVER_SMOKE_JOB", prefix: "smoke:"}, true
	case "isolation":
		return jobTest{name: name, job: s.Tests.IsolationJob, setting: "SHIPELLE_SERVER_ISOLATION_JOB", control: "0", prefix: "isolation:"}, true
	case "control":
		return jobTest{name: name, job: s.Tests.IsolationJob, setting: "SHIPELLE_SERVER_ISOLATION_JOB", control: "1", prefix: "isolation:"}, true
	}
	return jobTest{}, false
}

type Tests struct {
	SmokeJob     string
	IsolationJob string
}

func jobPath(job string) string {
	return "/providers/Microsoft.App/jobs/" + job
}

func (s *Server) testFor(w http.ResponseWriter, r *http.Request) (jobTest, bool) {
	t, ok := s.environmentTest(r.PathValue("test"))
	if !ok {
		fail(w, http.StatusNotFound, "no test "+r.PathValue("test")+": the tests are smoke, isolation and control")
		return t, false
	}
	if t.job == "" {
		writeJSON(w, http.StatusConflict, map[string]string{"code": TestNotConfigured, "error": "the " + t.name + " test is not configured in env " + s.Env + ": " + t.setting + " is unset on the shipelle server"})
		return t, false
	}
	return t, true
}

func setControl(containers []map[string]any, value string) bool {
	found := false
	for _, c := range containers {
		envs, _ := c["env"].([]any)
		for _, e := range envs {
			m, ok := e.(map[string]any)
			if ok && m["name"] == controlEnv {
				m["value"] = value
				delete(m, "secretRef")
				found = true
			}
		}
	}
	return found
}

func (s *Server) startTest(w http.ResponseWriter, r *http.Request, caller Caller) {
	t, ok := s.testFor(w, r)
	if !ok {
		return
	}
	var body any
	if t.control != "" {
		var job struct {
			Properties struct {
				Template struct {
					Containers []map[string]any `json:"containers"`
				} `json:"template"`
			} `json:"properties"`
		}
		if err := s.ARM.Get(r.Context(), jobPath(t.job), appsAPI, &job); err != nil {
			s.jobFail(w, "test.start", t, caller, err)
			return
		}
		containers := job.Properties.Template.Containers
		if !setControl(containers, t.control) {
			fail(w, http.StatusConflict, "job "+t.job+" has no "+controlEnv+" in its template, so the "+t.name+" run can't be told apart: ask the operator")
			return
		}
		body = map[string]any{"containers": containers}
	}
	started := time.Now().UTC()
	var out struct {
		Name string `json:"name"`
	}
	if _, err := s.ARM.Do(r.Context(), http.MethodPost, jobPath(t.job)+"/start", appsAPI, body, &out); err != nil {
		s.jobFail(w, "test.start", t, caller, err)
		return
	}
	if out.Name == "" {
		s.Log.Error("test.start", "caller", caller.Name, "test", t.name, "job", t.job, "error", "no execution name in the start response")
		fail(w, http.StatusBadGateway, "Azure started "+t.job+" but named no execution")
		return
	}
	s.Log.Info("test.start", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "test", t.name, "job", t.job, "execution", out.Name, "control", t.control)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "test": t.name, "job": t.job, "execution": out.Name, "started": started})
}

func (s *Server) jobFail(w http.ResponseWriter, action string, t jobTest, caller Caller, err error) {
	if errors.Is(err, arm.ErrNotFound) {
		fail(w, http.StatusNotFound, "job "+t.job+" not found in env "+s.Env)
		return
	}
	s.Log.Error(action, "caller", caller.Name, "test", t.name, "job", t.job, "error", err.Error())
	fail(w, http.StatusBadGateway, err.Error())
}

func runQuery(execution, prefix string, after time.Time) string {
	return fmt.Sprintf("ContainerAppConsoleLogs_CL | where TimeGenerated > datetime(%s) | where ContainerGroupName_s startswith '%s' | where Log_s startswith '%s' or Log_s contains '%s' | order by TimeGenerated asc | project TimeGenerated, Log_s",
		after.UTC().Format(time.RFC3339), execution, prefix, controlFail)
}

func verdict(t jobTest, status string, lines []string) (string, string) {
	if status != "Succeeded" && status != "Failed" {
		return "running", "the execution is " + orDash(status)
	}
	text := strings.Join(lines, "\n")
	switch t.name {
	case "smoke":
		switch {
		case !strings.Contains(text, smokePassed) && !strings.Contains(text, smokeFailed):
			return "waiting-logs", "the run is " + status + "; its smoke: lines have not reached the workspace yet"
		case status == "Succeeded" && strings.Contains(text, smokePassed):
			return "pass", "succeeded and logged '" + smokePassed + "'"
		}
		return "fail", "the run " + status + " without '" + smokePassed + "'"
	case "isolation":
		switch {
		case !strings.Contains(text, isolationRes):
			return "waiting-logs", "the run is " + status + "; its isolation: result line has not reached the workspace yet"
		case status == "Succeeded" && strings.Contains(text, allRefused):
			return "pass", "succeeded and logged '" + allRefused + "'"
		}
		return "fail", "the run " + status + " without '" + allRefused + "'"
	default:
		switch {
		case !strings.Contains(text, controlFail) && !strings.Contains(text, isolationRes):
			return "waiting-logs", "the run is " + status + "; its lines have not reached the workspace yet"
		case status == "Failed" && strings.Contains(text, controlFail):
			return "pass", "failed on purpose with '" + controlFail + "'"
		}
		return "fail", "the control run must fail with '" + controlFail + "'; it " + status
	}
}

func orDash(s string) string {
	if s == "" {
		return "not reported yet"
	}
	return s
}

func (s *Server) testRun(w http.ResponseWriter, r *http.Request, caller Caller) {
	t, ok := s.testFor(w, r)
	if !ok {
		return
	}
	execution := r.PathValue("execution")
	if !executionName.MatchString(execution) || !strings.HasPrefix(execution, t.job+"-") {
		fail(w, http.StatusBadRequest, "execution "+execution+" is not a run of "+t.job)
		return
	}
	var ex struct {
		Name       string `json:"name"`
		Properties struct {
			Status    string   `json:"status"`
			StartTime arm.Time `json:"startTime"`
			EndTime   arm.Time `json:"endTime"`
		} `json:"properties"`
	}
	if err := s.ARM.Get(r.Context(), jobPath(t.job)+"/executions/"+execution, appsAPI, &ex); err != nil {
		if errors.Is(err, arm.ErrNotFound) {
			fail(w, http.StatusNotFound, "no execution "+execution+" of "+t.job)
			return
		}
		s.jobFail(w, "test.run", t, caller, err)
		return
	}
	lines := []string{}
	status := ex.Properties.Status
	if status == "Succeeded" || status == "Failed" {
		after := ex.Properties.StartTime.Time
		if after.IsZero() {
			after = time.Now().Add(-24 * time.Hour)
		}
		workspace, err := apps.Workspace(r.Context(), s.ARM)
		if err != nil {
			s.jobFail(w, "test.run", t, caller, err)
			return
		}
		rows, err := s.Logs.Query(r.Context(), workspace, runQuery(execution, t.prefix, after.Add(-5*time.Minute)))
		if err != nil && !errors.Is(err, loganalytics.ErrNoLogs) {
			s.jobFail(w, "test.run", t, caller, err)
			return
		}
		for _, row := range rows {
			if l, ok := row["Log_s"].(string); ok {
				lines = append(lines, strings.TrimRight(l, "\n"))
			}
		}
	}
	v, reason := verdict(t, status, lines)
	writeJSON(w, http.StatusOK, map[string]any{
		"env": s.Env, "test": t.name, "job": t.job, "execution": execution,
		"status": status, "lines": lines, "verdict": v, "reason": reason,
	})
}
