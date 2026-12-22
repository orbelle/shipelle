package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

const jobsPrefix = "/arm/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/providers/Microsoft.App/jobs/"

type execution struct {
	job     string
	control string
	started time.Time
	polls   int
}

type jobsState struct {
	mu              sync.Mutex
	n               int
	executions      map[string]*execution
	isolationResult string
}

var e2eJobs = &jobsState{executions: map[string]*execution{}, isolationResult: "all refused"}

func (j *jobsState) serve(w http.ResponseWriter, r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, jobsPrefix)
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/")
	job := parts[0]
	if job != "dev-smoke-job" && job != "dev-isolation-job" {
		writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "ResourceNotFound"}})
		return true
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && len(parts) == 1:
		env := []map[string]string{{"name": "TARGET", "value": "platform"}}
		if job == "dev-isolation-job" {
			env = append([]map[string]string{{"name": "ISOLATION_CONTROL", "value": "0"}}, env...)
		}
		writeJSON(w, 200, map[string]any{"name": job, "properties": map[string]any{"template": map[string]any{
			"containers": []map[string]any{{"name": job, "image": "sharedregistry.azurecr.io/" + job + ":1", "env": env}},
		}}})
	case r.Method == http.MethodPost && len(parts) == 2 && parts[1] == "start":
		var body struct {
			Containers []struct {
				Env []struct {
					Name  string `json:"name"`
					Value string `json:"value"`
				} `json:"env"`
			} `json:"containers"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		control := ""
		for _, c := range body.Containers {
			for _, e := range c.Env {
				if e.Name == "ISOLATION_CONTROL" {
					control = e.Value
				}
			}
		}
		if job == "dev-isolation-job" && control == "" {
			writeJSON(w, 400, map[string]any{"error": map[string]string{"code": "e2e: the isolation job must be started with its template"}})
			return true
		}
		j.n++
		name := fmt.Sprintf("%s-e2e%d", job, j.n)
		j.executions[name] = &execution{job: job, control: control, started: time.Now().UTC()}
		writeJSON(w, 202, map[string]string{"name": name, "id": jobsPrefix + job + "/executions/" + name})
	case r.Method == http.MethodGet && len(parts) == 3 && parts[1] == "executions":
		ex := j.executions[parts[2]]
		if ex == nil || ex.job != job {
			writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "ResourceNotFound"}})
			return true
		}
		ex.polls++
		writeJSON(w, 200, map[string]any{"name": parts[2], "properties": map[string]any{
			"status": j.status(ex), "startTime": ex.started.Format(time.RFC3339),
		}})
	default:
		writeJSON(w, 405, map[string]any{"error": map[string]string{"code": "MethodNotAllowed"}})
	}
	return true
}

func (j *jobsState) status(ex *execution) string {
	switch {
	case ex.polls < 2:
		return "Running"
	case ex.control == "1":
		return "Failed"
	default:
		return "Succeeded"
	}
}

func (j *jobsState) lines(ex *execution) []string {
	switch {
	case ex.job == "dev-smoke-job":
		return []string{"smoke: vault reachable", "smoke: all checks passed"}
	case ex.control == "1":
		return []string{"isolation: control run: probing with the control identity", "isolation: FAIL reached: control"}
	default:
		return []string{"isolation: probing the platform from dev", "isolation: result: " + j.isolationResult}
	}
}

func (j *jobsState) rows(query string) ([][]any, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for name, ex := range j.executions {
		if !strings.Contains(query, "startswith '"+name+"'") {
			continue
		}
		var rows [][]any
		for i, l := range j.lines(ex) {
			rows = append(rows, []any{ex.started.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano), l})
		}
		return rows, true
	}
	return nil, false
}

func (j *jobsState) setResult(w http.ResponseWriter, r *http.Request) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.isolationResult = r.URL.Query().Get("result")
	writeJSON(w, 200, map[string]string{"isolationResult": j.isolationResult})
}
