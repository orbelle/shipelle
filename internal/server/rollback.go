package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/arm"
)

var errNoHealthyRevision = errors.New("no earlier healthy revision")

type revisionRow struct {
	Name       string `json:"name"`
	Properties struct {
		CreatedTime  arm.Time          `json:"createdTime"`
		Active       bool              `json:"active"`
		HealthState  string            `json:"healthState"`
		RunningState string            `json:"runningState"`
		Template     containerTemplate `json:"template"`
	} `json:"properties"`
	full dbApp
}

type rollbackResult struct {
	Serving     string
	Activated   bool
	Deactivated bool
	Newer       string
	NewerShare  int
	Done        bool
}

func lastHealthy(revs []revisionRow, failed string) (revisionRow, bool) {
	var cut *revisionRow
	for i := range revs {
		if revs[i].Name == failed {
			cut = &revs[i]
		}
	}
	var picks []revisionRow
	for _, r := range revs {
		if r.Name == failed || !strings.EqualFold(r.Properties.HealthState, "Healthy") {
			continue
		}
		if cut != nil && !r.Properties.CreatedTime.Time.Before(cut.Properties.CreatedTime.Time) {
			continue
		}
		picks = append(picks, r)
	}
	if len(picks) == 0 {
		return revisionRow{}, false
	}
	sort.Slice(picks, func(i, j int) bool {
		return picks[i].Properties.CreatedTime.Time.After(picks[j].Properties.CreatedTime.Time)
	})
	return picks[0], true
}

func (s *Server) revisions(ctx context.Context, app string) ([]revisionRow, error) {
	var revs []revisionRow
	err := s.ARM.List(ctx, appPath(app)+"/revisions", appsAPI, func(raw json.RawMessage) error {
		var r revisionRow
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &r.full); err != nil {
			return err
		}
		revs = append(revs, r)
		return nil
	})
	return revs, err
}

func createdBefore(revs []revisionRow, name, other string) bool {
	var first, second *revisionRow
	for i := range revs {
		switch revs[i].Name {
		case name:
			first = &revs[i]
		case other:
			second = &revs[i]
		}
	}
	return first != nil && second != nil && first.Properties.CreatedTime.Time.Before(second.Properties.CreatedTime.Time)
}

func (a deployedApp) sharedWithNewer(revs []revisionRow, failed string) (earlier, newer string, share int) {
	earlier = a.pinnedBeside(failed)
	in := a.Properties.Configuration.Ingress
	if in == nil || a.weight(failed) > 0 {
		return earlier, "", 0
	}
	for _, t := range in.Traffic {
		switch {
		case t.RevisionName == "" || t.Weight == 0:
		case createdBefore(revs, failed, t.RevisionName):
			newer, share = t.RevisionName, t.Weight
		default:
			earlier = t.RevisionName
		}
	}
	return earlier, newer, share
}

func (s *Server) rollbackApp(ctx context.Context, app, failed string) (rollbackResult, error) {
	var out rollbackResult
	revs, err := s.revisions(ctx, app)
	if err != nil {
		return out, err
	}
	var live deployedApp
	if err := s.ARM.Get(ctx, appPath(app), appsAPI, &live); err != nil {
		return out, err
	}
	if newest := live.Properties.LatestRevisionName; newest != "" && newest != failed && live.pinned() == "" && !createdBefore(revs, newest, failed) {
		out.Serving, out.Newer = live.serving(), newest
		return out, nil
	}
	good, ok := lastHealthy(revs, failed)
	pinned, newer, share := live.sharedWithNewer(revs, failed)
	if i := slices.IndexFunc(revs, func(r revisionRow) bool { return r.Name == pinned }); i >= 0 && revs[i].Name != failed {
		good, ok = revs[i], true
	}
	if !ok {
		return out, errNoHealthyRevision
	}
	out.Serving = good.Name
	if !good.Properties.Active {
		if err := s.revisionWithinLimits(ctx, app, good.Name, live.routedBeforeLatest(), appSize.smallerThan); err != nil {
			return out, err
		}
		if _, err := s.ARM.Do(ctx, http.MethodPost, appPath(app)+"/revisions/"+good.Name+"/activate", appsAPI, nil, nil); err != nil {
			return out, err
		}
		out.Activated = true
	}
	var current struct {
		Tags       map[string]string `json:"tags"`
		Properties struct {
			Configuration map[string]any `json:"configuration"`
		} `json:"properties"`
	}
	if err := s.ARM.Get(ctx, appPath(app), appsAPI, &current); err != nil {
		return out, err
	}
	configuration := current.Properties.Configuration
	if configuration == nil {
		configuration = map[string]any{}
	}
	delete(configuration, "secrets")
	ingress, _ := configuration["ingress"].(map[string]any)
	if ingress != nil && (pinned == "" || live.weight(failed) > 0) {
		ingress["traffic"] = []any{map[string]any{"revisionName": good.Name, "weight": 100}}
	}
	configuration["activeRevisionsMode"] = "Multiple"
	o, err := s.ARM.Update(ctx, http.MethodPatch, appPath(app), appsAPI, map[string]any{"properties": map[string]any{"configuration": configuration}}, nil, s.waiting().opEvery, s.waiting().opTries)
	if err == nil && o.Failed() {
		err = &opFailure{verb: "roll back", app: app, o: o}
	}
	if err != nil {
		return out, err
	}
	for _, r := range revs {
		if r.Name == failed && r.Properties.Active {
			if _, err := s.ARM.Do(ctx, http.MethodPost, appPath(app)+"/revisions/"+failed+"/deactivate", appsAPI, nil, nil); err != nil && !errors.Is(err, arm.ErrNotFound) {
				return out, err
			}
			out.Deactivated = true
		}
	}
	out.Done, out.Newer, out.NewerShare = true, newer, share
	served := good.full.Properties.Template
	return out, s.followApp(ctx, app, current.Tags, served.Containers, served.Volumes, nil)
}

func (s *Server) rollback(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	var body struct {
		Failed string `json:"failed"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !strings.HasPrefix(body.Failed, app+"--") {
		fail(w, http.StatusBadRequest, "body must be {\"failed\": \""+app+"--<suffix>\"}, the revision that is not healthy")
		return
	}
	if err := apps.CheckName(app); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.refuseIfProtected(r.Context(), "roll back", app); err != nil {
		s.armFail(w, "app.rollback", app, caller, err)
		return
	}
	res, err := s.rollbackApp(r.Context(), app, body.Failed)
	if res.Done || res.Newer != "" || errors.Is(err, errNoHealthyRevision) {
		s.endRelease(r.Context(), app, body.Failed, releaseFailed)
	}
	if errors.Is(err, errNoHealthyRevision) {
		s.audit("app.rollback", caller, app, "failed", body.Failed, "serving", "")
		fail(w, http.StatusConflict, "app "+app+" has no revision older than "+body.Failed+" that is healthy, so there is nothing to roll back to")
		return
	}
	if err != nil {
		s.armFail(w, "app.rollback", app, caller, err)
		return
	}
	s.audit("app.rollback", caller, app, "failed", body.Failed, "serving", res.Serving, "activated", res.Activated, "deactivated", res.Deactivated, "newer", res.Newer)
	writeJSON(w, http.StatusOK, map[string]any{"app": app, "failed": body.Failed, "serving": res.Serving, "activated": res.Activated, "deactivated": res.Deactivated, "newer": res.Newer, "newerShare": res.NewerShare})
}
