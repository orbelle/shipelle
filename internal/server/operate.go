package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/env"
)

const (
	appsAPI             = "2025-01-01"
	operationInProgress = "ContainerAppOperationInProgress"
)

var (
	destroyWriteSlack = 30 * time.Second
	busyRetry         = 30 * time.Second
)

const defaultMaxReplicas = 10

type opFailure struct {
	verb string
	app  string
	o    arm.Outcome
}

func (e *opFailure) Error() string {
	code := e.o.Code
	if code == "" {
		code = e.o.State
	}
	msg := fmt.Sprintf("Azure failed to %s %s: %s", e.verb, e.app, code)
	if e.o.Message != "" {
		msg += ": " + e.o.Message
	}
	return msg
}

func busy(err error) bool {
	var se *arm.StatusError
	return errors.As(err, &se) && se.Status == http.StatusConflict && se.Code == operationInProgress
}

func outcomeState(o arm.Outcome) string {
	if o.Succeeded() {
		return "done"
	}
	return "accepted"
}

func Scope(cfg Config) env.Scope {
	return env.Scope{Name: cfg.Env, Subscription: cfg.Subscription, ResourceGroup: cfg.ResourceGroup}
}

func appPath(app string) string {
	return "/providers/Microsoft.App/containerApps/" + app
}

func (s *Server) armFail(w http.ResponseWriter, action, app string, caller Caller, err error) {
	if s.failProtected(w, action, app, caller, err) || s.failOverLimit(w, action, app, caller, err) {
		return
	}
	if errors.Is(err, arm.ErrNotFound) {
		fail(w, http.StatusNotFound, "app "+app+" not found in env "+s.Env)
		return
	}
	var limited *AuthError
	if errors.As(err, &limited) {
		s.Log.Warn("denied", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "action", action, "status", limited.Status, "reason", limited.Reason)
		fail(w, limited.Status, limited.Reason)
		return
	}
	s.Log.Error(action, "caller", caller.Name, "app", app, "error", err.Error())
	if busy(err) {
		secs := strconv.Itoa(int(busyRetry.Seconds()))
		w.Header().Set("Retry-After", secs)
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Azure is still applying an earlier change to " + app + "; try again in " + secs + "s (shipelle status " + app + " shows its provisioning)", "code": "operation_in_progress"})
		return
	}
	fail(w, http.StatusBadGateway, err.Error())
}

func (s *Server) audit(action string, caller Caller, app string, attrs ...any) {
	s.Log.Info(action, append([]any{"caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app}, attrs...)...)
}

func state(status int) string {
	if status == http.StatusAccepted {
		return "accepted"
	}
	return "done"
}

func scaleProblem(min, max int) string {
	if min < 0 || max < 1 || max > 300 || min > max {
		return "replicas: 0 <= min <= max, 1 <= max <= 300"
	}
	return ""
}

func (s *Server) applyScale(ctx context.Context, verb, app string, min, max int) (arm.Outcome, error) {
	patch := map[string]any{"properties": map[string]any{"template": map[string]any{
		"revisionSuffix": revisionSuffix(time.Now()),
		"scale":          map[string]int{"minReplicas": min, "maxReplicas": max},
	}}}
	o, err := s.ARM.Update(ctx, http.MethodPatch, appPath(app), appsAPI, patch, nil, s.waiting().opEvery, s.waiting().opTries)
	if err == nil && o.Failed() {
		err = &opFailure{verb: verb, app: app, o: o}
	}
	return o, err
}

func (s *Server) scaleApp(ctx context.Context, caller Caller, app string, min, max int) (arm.Outcome, error) {
	verb, refuse := "scale", s.refuseUnlessOurs
	if min == 0 {
		verb, refuse = "scale to zero", s.refuseIfProtected
	}
	if err := refuse(ctx, verb, app); err != nil {
		return arm.Outcome{}, err
	}
	if err := s.scaleWithinLimits(ctx, app, min, max); err != nil {
		return arm.Outcome{}, err
	}
	o, err := s.applyScale(ctx, "scale", app, min, max)
	if err == nil {
		s.audit("app.scale", caller, app, "min", min, "max", max, "outcome", o.State)
	}
	return o, err
}

func (s *Server) recoverFailed(ctx context.Context, app string) (bool, error) {
	var a struct {
		Properties struct {
			ProvisioningState string `json:"provisioningState"`
			Template          struct {
				Scale struct {
					MinReplicas *int `json:"minReplicas"`
					MaxReplicas *int `json:"maxReplicas"`
				} `json:"scale"`
			} `json:"template"`
		} `json:"properties"`
	}
	if err := s.ARM.Get(ctx, appPath(app), appsAPI, &a); err != nil {
		return false, err
	}
	if !(arm.Outcome{State: a.Properties.ProvisioningState}).Failed() {
		return false, nil
	}
	min, max := 0, defaultMaxReplicas
	if sc := a.Properties.Template.Scale; sc.MinReplicas != nil {
		min = *sc.MinReplicas
	}
	if sc := a.Properties.Template.Scale; sc.MaxReplicas != nil {
		max = *sc.MaxReplicas
	}
	if _, err := s.applyScale(ctx, "re-apply the scale of", app, min, max); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Server) restartApp(ctx context.Context, caller Caller, app string) ([]string, bool, error) {
	recovered := false
	if apps.SelfProtection(app, s.Self) == "" {
		if err := s.refuseUnlessOurs(ctx, "restart", app); err != nil {
			return nil, false, err
		}
		var err error
		if recovered, err = s.recoverFailed(ctx, app); err != nil {
			return nil, false, err
		}
	}
	active, err := s.restartActive(ctx, app)
	if err != nil {
		return nil, recovered, err
	}
	if active == nil {
		active = []string{}
	}
	s.audit("app.restart", caller, app, "revisions", active, "recovered", recovered)
	return active, recovered, nil
}

func (s *Server) powerApp(ctx context.Context, caller Caller, app, action string) (int, error) {
	refuse := s.refuseUnlessOurs
	if action == "stop" {
		refuse = s.refuseIfProtected
	}
	boxes, err := asSandbox(refuse(ctx, action, app))
	if err != nil {
		return 0, err
	}
	if len(boxes) > 0 {
		return s.powerSandbox(ctx, caller, app, action, boxes)
	}
	status, err := s.ARM.Do(ctx, http.MethodPost, appPath(app)+"/"+action, appsAPI, nil, nil)
	if err == nil {
		s.audit("app."+action, caller, app)
	}
	return status, s.orUnread(app, err)
}

func (s *Server) scale(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	var body struct {
		Min *int `json:"min"`
		Max *int `json:"max"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Min == nil || body.Max == nil {
		fail(w, http.StatusBadRequest, "body must be {\"min\": n, \"max\": n}")
		return
	}
	min, max := *body.Min, *body.Max
	if msg := scaleProblem(min, max); msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	o, err := s.scaleApp(r.Context(), caller, app, min, max)
	if err != nil {
		s.armFail(w, "app.scale", app, caller, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"app": app, "min": min, "max": max, "state": outcomeState(o)})
}

func (s *Server) restart(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	active, recovered, err := s.restartApp(r.Context(), caller, app)
	if err != nil {
		s.armFail(w, "app.restart", app, caller, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"app": app, "restarted": active, "recovered": recovered})
}

func (s *Server) power(action string) func(http.ResponseWriter, *http.Request, Caller) {
	return func(w http.ResponseWriter, r *http.Request, caller Caller) {
		app := r.PathValue("app")
		status, err := s.powerApp(r.Context(), caller, app, action)
		if err != nil {
			s.armFail(w, "app."+action, app, caller, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"app": app, "action": action, "state": state(status)})
	}
}

type destroyResult struct {
	Status    int
	Gone      bool
	Secrets   []string
	Repo      string
	RepoKept  string
	KeptWhy   string
	Tokens    []string
	Narrowed  []string
	Volumes   []string
	Sandbox   []string
	Schedules []string
	Redis     bool
}

type confirmError struct {
	app string
}

func (e *confirmError) Error() string {
	return "destroy needs {\"confirm\": \"" + e.app + "\"}"
}

type partialDestroyError struct {
	app      string
	problems []string
	certs    []string
	role     string
	kept     string
	keptWhy  string
}

func (e *partialDestroyError) Error() string {
	parts := slices.Clone(e.certs)
	if len(e.problems) > 0 {
		parts = append(parts, strings.Join(e.problems, "; and ")+": run shipelle destroy "+e.app+" --confirm "+e.app+" again")
	}
	if e.role != "" {
		parts = append(parts, e.role)
	}
	if e.kept != "" {
		parts = append(parts, "its registry repository "+e.kept+" is kept, because "+e.keptWhy)
	}
	return "the app " + e.app + " is destroyed, but " + strings.Join(parts, "; and ")
}

const (
	keptInUse  = "something else runs an image of it"
	keptShared = "it is a shared image"
)

func (s *Server) keptRepository(ctx context.Context, caller Caller, app string) (repo, why string, err error) {
	if caller.Apps == nil || s.Registry.Server == "" {
		return "", "", nil
	}
	if s.Registry.shares(app) {
		return s.Registry.Repository(app), keptShared, nil
	}
	uses, err := s.imagesInUseFor(ctx, caller)
	if err != nil {
		return "", "", fmt.Errorf("nothing of %s is removed: %w", app, err)
	}
	for _, use := range uses {
		if _, ok := s.imageIn(AppsRepoPrefix+app, use.image); ok && use.app != app {
			return s.Registry.Repository(app), keptInUse, nil
		}
	}
	return "", "", nil
}

func (s *Server) destroyApp(ctx context.Context, caller Caller, app, confirm string, beforeVolumes func()) (destroyResult, error) {
	if confirm != app {
		return destroyResult{}, &confirmError{app: app}
	}
	if _, err := asSandbox(s.refuseIfProtected(ctx, "destroy", app)); err != nil {
		return destroyResult{}, err
	}
	kept, keptWhy, err := s.keptRepository(ctx, caller, app)
	if err != nil {
		return destroyResult{}, err
	}
	var existing deployedApp
	readErr := s.ARM.Get(ctx, appPath(app), appsAPI, &existing)
	private := s.Entra.configured() && readErr == nil && existing.private()
	status, err := s.ARM.Do(ctx, http.MethodDelete, appPath(app), appsAPI, nil, nil)
	gone := errors.Is(err, arm.ErrNotFound)
	if err != nil && !gone {
		return destroyResult{}, err
	}
	absent := gone || status == http.StatusNoContent && errors.Is(readErr, arm.ErrNotFound)
	boxes := []string{}
	if gone || status == http.StatusNoContent {
		var berr error
		if boxes, berr = s.destroySandbox(ctx, app); berr != nil {
			return destroyResult{}, berr
		}
		gone = gone && len(boxes) == 0
	}
	if private {
		if err := s.dropCallback(ctx, app, existing.environment(), addedHosts(existing.customDomains())); err != nil {
			s.Log.Error("app.destroy", "caller", caller.Name, "app", app, "step", "sign-in callback removal", "error", err.Error())
		}
	}
	schedules := []string{}
	jobs, jerr := s.appJobs(ctx, app)
	if jerr == nil {
		schedules, jerr = s.removeJobs(ctx, jobs)
	}
	roleDropped, dberr := s.dropDatabaseRoles(ctx, app, existing.Identity.PrincipalID, existing.Tags, len(jobs) > 0)
	certProblems := s.dropAppCerts(ctx, app, existing)
	removed, left, serr := s.dropAppSecrets(ctx, app)
	repo := ""
	var rerr error
	if kept == "" {
		repo, rerr = s.removeRepository(ctx, caller, app)
	}
	revoked, narrowed, terr := s.revokeAppTokens(ctx, app)
	redisRevoked := false
	var kerr error
	if s.Redis.URL != "" {
		redisRevoked, kerr = s.revokeRedis(ctx, app)
	}
	s.dropScopeAccess(ctx, app)
	s.dropReleases(ctx, app)
	merr := s.dropAppScopeMap(ctx, app)
	if beforeVolumes != nil {
		beforeVolumes()
	}
	vols, volsLeft, verr := s.dropAppVolumes(ctx, app)
	if absent && len(boxes) == 0 && len(removed) == 0 && len(left) == 0 && serr == nil && repo == "" && kept == "" && rerr == nil && len(revoked) == 0 && len(narrowed) == 0 && terr == nil && merr == nil && len(vols) == 0 && verr == nil && len(schedules) == 0 && jerr == nil && !redisRevoked && kerr == nil {
		return destroyResult{}, arm.ErrNotFound
	}
	s.audit("app.destroy", caller, app, "appWasGone", gone, "secretsRemoved", removed, "repository", repo, "repositoryKept", kept, "tokensRevoked", revoked, "tokensNarrowed", narrowed, "volumesRemoved", vols, "sandboxRemoved", boxes, "schedulesRemoved", schedules, "databaseRoleRemoved", roleDropped, "redisRevoked", redisRevoked)
	res := destroyResult{Sandbox: boxes, Status: status, Gone: gone, Secrets: removed, Repo: repo, RepoKept: kept, KeptWhy: keptWhy, Tokens: revoked, Narrowed: narrowed, Volumes: vols, Schedules: schedules, Redis: redisRevoked}
	var problems []string
	for _, p := range certProblems {
		s.Log.Error("app.destroy", "caller", caller.Name, "app", app, "step", "certificate removal", "error", p)
	}
	if jerr != nil {
		s.Log.Error("app.destroy", "caller", caller.Name, "app", app, "step", "schedule removal", "error", jerr.Error())
		problems = append(problems, "its schedules are not all removed ("+jerr.Error()+")")
	}
	if serr != nil {
		s.Log.Error("app.destroy", "caller", caller.Name, "app", app, "step", "secrets removal", "secretsLeft", left, "error", serr.Error())
		problems = append(problems, "its secrets "+strings.Join(left, ", ")+" are not removed ("+serr.Error()+")")
	}
	if rerr != nil {
		s.Log.Error("app.destroy", "caller", caller.Name, "app", app, "step", "repository removal", "error", rerr.Error())
		problems = append(problems, "its registry repository "+s.Registry.Repository(app)+" is not removed ("+rerr.Error()+")")
	}
	if terr != nil {
		s.Log.Error("app.destroy", "caller", caller.Name, "app", app, "step", "deploy token revocation", "error", terr.Error())
		problems = append(problems, "its deploy tokens are not all revoked ("+terr.Error()+")")
	}
	if kerr != nil {
		s.Log.Error("app.destroy", "caller", caller.Name, "app", app, "step", "Redis credential removal", "error", kerr.Error())
		problems = append(problems, "its Redis credential may still work ("+kerr.Error()+")")
	}
	if merr != nil {
		s.Log.Error("app.destroy", "caller", caller.Name, "app", app, "step", "push scope map removal", "error", merr.Error())
		problems = append(problems, "its push scope map "+AppScopeMap(app)+" is not removed ("+merr.Error()+")")
	}
	if verr != nil {
		s.Log.Error("app.destroy", "caller", caller.Name, "app", app, "step", "volume removal", "volumesRemoved", vols, "volumesLeft", volsLeft, "error", verr.Error())
		if len(volsLeft) > 0 {
			problems = append(problems, "its volumes "+strings.Join(volsLeft, ", ")+" are not removed ("+verr.Error()+")")
		} else {
			problems = append(problems, "its volumes are not all removed ("+verr.Error()+")")
		}
	}
	roleLeft := ""
	if dberr != nil {
		s.Log.Error("app.destroy", "caller", caller.Name, "app", app, "step", "database role removal", "error", dberr.Error())
		roleLeft = "its Postgres role " + app + " and those of its schedules may be left (" + dberr.Error() + "); no table is removed, a new app named " + app + " gets no right from them, and shipelle db attach replaces the role unless objects depend on it"
	}
	if len(problems)+len(certProblems) > 0 || roleLeft != "" {
		return res, &partialDestroyError{app: app, problems: problems, certs: certProblems, role: roleLeft, kept: kept, keptWhy: keptWhy}
	}
	return res, nil
}

func (s *Server) destroy(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	var body struct {
		Confirm string `json:"confirm"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	_ = json.NewDecoder(r.Body).Decode(&body)
	res, err := s.destroyApp(r.Context(), caller, app, body.Confirm, func() {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(s.Storage.inUseFor() + destroyWriteSlack))
	})
	var unconfirmed *confirmError
	var partial *partialDestroyError
	switch {
	case errors.As(err, &unconfirmed):
		fail(w, http.StatusBadRequest, unconfirmed.Error())
		return
	case errors.As(err, &partial):
		fail(w, http.StatusBadGateway, partial.Error())
		return
	case err != nil:
		s.armFail(w, "app.destroy", app, caller, err)
		return
	}
	st := state(res.Status)
	if res.Gone {
		st = "gone"
	}
	answer := map[string]any{"app": app, "destroyed": true, "state": st, "secretsRemoved": res.Secrets, "repositoryRemoved": res.Repo, "tokensRevoked": res.Tokens, "tokensNarrowed": res.Narrowed, "volumesRemoved": res.Volumes, "sandboxRemoved": res.Sandbox, "schedulesRemoved": res.Schedules, "redisRevoked": res.Redis}
	if res.RepoKept != "" {
		answer["repositoryKept"], answer["repositoryKeptReason"] = res.RepoKept, res.KeptWhy
	}
	writeJSON(w, http.StatusOK, answer)
}

func (s *Server) dropAppSecrets(ctx context.Context, app string) (removed, left []string, err error) {
	removed = []string{}
	if s.Vault.URL == "" {
		return removed, nil, nil
	}
	prefix := app + "--"
	full, err := s.Vault.List(ctx, prefix)
	if err != nil {
		return removed, []string{"(all: the list failed)"}, err
	}
	sort.Strings(full)
	var firstErr error
	for _, f := range full {
		name := strings.TrimPrefix(f, prefix)
		if err := s.Vault.Delete(ctx, f); err != nil && !errors.Is(err, ErrSecretNotFound) {
			left = append(left, name)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		removed = append(removed, name)
	}
	return removed, left, firstErr
}
