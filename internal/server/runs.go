package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/loganalytics"
)

const (
	defaultRuns = 10
	maxRuns     = 50
	maxRunLines = 200
)

type scheduleRow struct {
	Name     string `json:"name"`
	Schedule string `json:"schedule"`
}

type scheduleRun struct {
	Schedule string    `json:"schedule"`
	Run      string    `json:"run"`
	Result   string    `json:"result"`
	Started  time.Time `json:"started,omitzero"`
	Ended    time.Time `json:"ended,omitzero"`
	Output   []string  `json:"output"`
}

func outputQuery(runs []scheduleRun) string {
	after := time.Now()
	parts := []string{}
	for _, r := range runs {
		if r.Started.IsZero() {
			continue
		}
		if r.Started.Before(after) {
			after = r.Started
		}
		parts = append(parts, "ContainerGroupName_s startswith '"+r.Run+"-'")
	}
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("ContainerAppConsoleLogs_CL | where TimeGenerated > datetime(%s) | where %s | order by ContainerGroupName_s asc, TimeGenerated desc | extend Row = row_number(1, ContainerGroupName_s != prev(ContainerGroupName_s)) | where Row <= %d | project TimeGenerated, ContainerGroupName_s, Log_s",
		after.Add(-5*time.Minute).UTC().Format(time.RFC3339), strings.Join(parts, " or "), maxRunLines)
}

func (s *Server) runsOf(ctx context.Context, jobs []scheduledJob, limit int) ([]scheduleRun, error) {
	runs := []scheduleRun{}
	for _, j := range jobs {
		err := s.ARM.List(ctx, jobsPath+"/"+j.Name+"/executions", appsAPI, func(raw json.RawMessage) error {
			var ex struct {
				Name       string `json:"name"`
				Properties struct {
					Status    string   `json:"status"`
					StartTime arm.Time `json:"startTime"`
					EndTime   arm.Time `json:"endTime"`
				} `json:"properties"`
			}
			if err := json.Unmarshal(raw, &ex); err != nil {
				return err
			}
			if executionName.MatchString(ex.Name) {
				runs = append(runs, scheduleRun{Schedule: j.Tags[scheduleTag], Run: ex.Name, Result: ex.Properties.Status, Started: ex.Properties.StartTime.Time, Ended: ex.Properties.EndTime.Time, Output: []string{}})
			}
			return nil
		})
		if err != nil && !errors.Is(err, arm.ErrNotFound) {
			return nil, err
		}
	}
	slices.SortStableFunc(runs, func(a, b scheduleRun) int { return b.Started.Compare(a.Started) })
	runs = runs[:min(len(runs), limit)]
	query := outputQuery(runs)
	if query == "" {
		return runs, nil
	}
	workspace, err := apps.Workspace(ctx, s.ARM)
	if err != nil {
		return nil, err
	}
	rows, err := s.Logs.Query(ctx, workspace, query)
	if err != nil && !errors.Is(err, loganalytics.ErrNoLogs) {
		return nil, err
	}
	slices.SortStableFunc(rows, func(a, b loganalytics.Row) int {
		at, _ := a["TimeGenerated"].(string)
		bt, _ := b["TimeGenerated"].(string)
		x, _ := time.Parse(time.RFC3339Nano, at)
		y, _ := time.Parse(time.RFC3339Nano, bt)
		return x.Compare(y)
	})
	for _, row := range rows {
		group, _ := row["ContainerGroupName_s"].(string)
		line, _ := row["Log_s"].(string)
		for i := range runs {
			if strings.HasPrefix(group, runs[i].Run+"-") {
				runs[i].Output = append(runs[i].Output, strings.TrimRight(line, "\n"))
			}
		}
	}
	return runs, nil
}

func (s *Server) runs(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	limit := defaultRuns
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxRuns {
			fail(w, http.StatusBadRequest, fmt.Sprintf("limit must be 1 to %d", maxRuns))
			return
		}
		limit = n
	}
	var existing deployedApp
	if err := s.ARM.Get(r.Context(), appPath(app), appsAPI, &existing); err != nil {
		s.armFail(w, "app.runs", app, caller, s.orSandbox(r.Context(), "show the runs of", app, err))
		return
	}
	jobs, err := s.appJobs(r.Context(), app)
	if err != nil {
		s.readFail(w, "app.runs", app, caller, err)
		return
	}
	runs, err := s.runsOf(r.Context(), jobs, limit)
	if err != nil {
		s.readFail(w, "app.runs", app, caller, err)
		return
	}
	schedules := []scheduleRow{}
	for _, j := range jobs {
		trigger, _ := j.Properties.Configuration["scheduleTriggerConfig"].(map[string]any)
		when, _ := trigger["cronExpression"].(string)
		schedules = append(schedules, scheduleRow{Name: j.Tags[scheduleTag], Schedule: when})
	}
	slices.SortFunc(schedules, func(a, b scheduleRow) int { return strings.Compare(a.Name, b.Name) })
	s.Log.Info("app.runs", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "runs", len(runs))
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "schedules": schedules, "runs": runs})
}
