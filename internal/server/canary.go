package server

import (
	"net/http"

	"github.com/orbelle/shipelle/internal/apps"
)

func (s *Server) canary(w http.ResponseWriter, r *http.Request, caller Caller) {
	body, ok := s.readDeploy(w, r)
	if !ok {
		return
	}
	if s.Guard.On() {
		why := s.guardClosed()
		if why == "" {
			why = "env " + s.Env + " is guarded, and it takes no canary: run shipelle deploy without --canary, which makes a request; nothing is changed"
		}
		s.refuseGuarded(w, caller, s.asked(caller, r.PathValue("app"), body.Config), healthProof{}, why)
		return
	}
	if body.Share < 0 || body.Share > 99 || body.Share == 0 && body.Revision == "" {
		fail(w, http.StatusBadRequest, "share must be 1 to 99, the percentage of the traffic that the new release gets first")
		return
	}
	if body.Share > 0 && body.Revision != "" {
		s.shareTraffic(w, r, caller, body.Revision, body.Share)
		return
	}
	dr := body.request()
	dr.canary = true
	s.deployConfig(w, r, caller, dr)
}

func (s *Server) shareTraffic(w http.ResponseWriter, r *http.Request, caller Caller, revision string, share int) {
	app := r.PathValue("app")
	if err := apps.CheckName(app); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	err := s.refuseIfProtected(r.Context(), "deploy", app)
	if err == nil {
		err = s.waitProvisioned(r.Context(), app)
	}
	var live deployedApp
	if err == nil {
		err = s.ARM.Get(r.Context(), appPath(app), appsAPI, &live)
	}
	if err != nil {
		s.armFail(w, "app.canary", app, caller, err)
		return
	}
	if live.Properties.LatestRevisionName != revision {
		fail(w, http.StatusConflict, "revision "+revision+" is not the newest of "+app+", so it does not take a share of the traffic: a newer change took its place")
		return
	}
	if err := s.newestWithinLimit(caller, app, live); err != nil {
		s.armFail(w, "app.canary", app, caller, err)
		return
	}
	earlier := live.pinnedBeside(revision)
	if earlier == "" || earlier == revision {
		fail(w, http.StatusConflict, "no earlier revision of "+app+" has the traffic, so there is none to share with "+revision)
		return
	}
	if err := s.revisionWithinLimits(r.Context(), app, revision, earlier, appSize.noLargerThan); err != nil {
		s.armFail(w, "app.canary", app, caller, err)
		return
	}
	traffic := []any{map[string]any{"revisionName": earlier, "weight": 100 - share}, map[string]any{"revisionName": revision, "weight": share}}
	patch := map[string]any{"properties": map[string]any{"configuration": map[string]any{"ingress": map[string]any{"traffic": traffic}}}}
	o, err := s.ARM.Update(r.Context(), http.MethodPatch, appPath(app), appsAPI, patch, nil, s.waiting().opEvery, s.waiting().opTries)
	if err == nil && o.Failed() {
		err = &opFailure{verb: "share the traffic of", app: app, o: o}
	}
	if err != nil {
		s.armFail(w, "app.canary", app, caller, err)
		return
	}
	s.audit("app.canary", caller, app, "revision", revision, "share", share, "previous", earlier)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "revision": revision, "previous": earlier, "share": share, "state": outcomeState(o)})
}
