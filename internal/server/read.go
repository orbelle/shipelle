package server

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/databases"
	"github.com/orbelle/shipelle/internal/loganalytics"
	"github.com/orbelle/shipelle/internal/sandboxes"
)

const (
	defaultLogSince = time.Hour
	maxLogSince     = 24 * time.Hour
	defaultLogLimit = 200
	maxLogLimit     = 1000
)

func withLimit(answer map[string]any, caller Caller) map[string]any {
	if caller.Apps != nil {
		answer["apps"] = caller.Apps
	}
	return answer
}

func (s *Server) me(w http.ResponseWriter, _ *http.Request, caller Caller) {
	writeJSON(w, http.StatusOK, withLimit(map[string]any{"env": s.Env, "name": caller.Name, "developer": caller.Developer}, caller))
}

func (c Caller) outside(app string) bool {
	return c.Apps != nil && !slices.Contains(c.Apps, app)
}

func outsideApp(a apps.App) apps.App {
	return apps.App{Name: a.Name, Replicas: a.Replicas, Status: a.Status, Health: a.Health, Provisioning: a.Provisioning, RevisionState: a.RevisionState, Protected: a.Protected, Tags: a.Tags, URLs: []string{}}
}

func outsideSandbox(b listedSandbox) listedSandbox {
	labels := maps.Clone(b.Labels)
	delete(labels, sandboxes.RevisionLabel)
	out := listedSandbox{Name: b.Name, Sandbox: sandboxes.Sandbox{Labels: labels, CPU: b.CPU, Memory: b.Memory, Disk: b.Disk, State: b.State, Created: b.Created}}
	if b.Name == "" {
		out.ID, out.Group, out.Region = b.ID, b.Group, b.Region
	}
	return out
}

func (s *Server) readFail(w http.ResponseWriter, action, app string, caller Caller, err error) {
	if strings.Contains(err.Error(), "not found in env") {
		fail(w, http.StatusNotFound, err.Error())
		return
	}
	msg := err.Error()
	if errors.Is(err, auth.ErrSignedOut) {
		msg = "the shipelle server's identity was refused by Azure"
	}
	s.Log.Error(action, "caller", caller.Name, "app", app, "error", err.Error())
	fail(w, http.StatusBadGateway, msg)
}

func (s *Server) apps(w http.ResponseWriter, r *http.Request, caller Caller) {
	list, err := apps.List(r.Context(), s.ARM, s.Self)
	if err != nil {
		s.readFail(w, "apps.list", "", caller, err)
		return
	}
	s.Log.Info("apps.list", "caller", caller.Name, "oid", caller.OID, "env", s.Env)
	hidden := func(app string) bool {
		return caller.TokenScope == ScopeStartStop && !slices.Contains(caller.TokenApps, app)
	}
	list = slices.DeleteFunc(list, func(a apps.App) bool { return hidden(a.Name) })
	for i, a := range list {
		if caller.outside(a.Name) {
			list[i] = outsideApp(a)
		}
	}
	out := map[string]any{"env": s.Env, "apps": list}
	if s.Sandboxes != nil {
		boxes, unread := s.listedSandboxes(r.Context())
		boxes = slices.DeleteFunc(boxes, func(b listedSandbox) bool { return b.superseded || hidden(b.Name) })
		for i, b := range boxes {
			if caller.outside(b.Name) {
				boxes[i] = outsideSandbox(b)
			}
		}
		out["sandboxes"] = boxes
		out["unreadSandboxGroups"] = unread
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) status(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	st, err := apps.GetStatus(r.Context(), s.ARM, app, s.Self)
	if err != nil {
		if box, berr := s.sandboxStatus(r.Context(), app, err); berr != nil {
			err = berr
		} else if box != nil {
			s.Log.Info("app.status", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app)
			writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": box})
			return
		}
		s.readFail(w, "app.status", app, caller, err)
		return
	}
	s.Log.Info("app.status", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": st})
}

func logWindow(q map[string][]string, now time.Time) (time.Time, int, string) {
	since, limit := defaultLogSince, defaultLogLimit
	if v := first(q["since"]); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 || d > maxLogSince {
			return time.Time{}, 0, "since must be a duration up to 24h, for example 15m or 2h"
		}
		since = d
	}
	if v := first(q["limit"]); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxLogLimit {
			return time.Time{}, 0, "limit must be 1 to 1000"
		}
		limit = n
	}
	after := now.Add(-since)
	if v := first(q["after"]); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return time.Time{}, 0, "after must be an RFC 3339 time, for example 2026-11-22T07:00:00Z"
		}
		after = t
		if oldest := now.Add(-maxLogSince); after.Before(oldest) {
			after = oldest
		}
	}
	return after, limit, ""
}

func first(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

func (s *Server) logs(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	after, limit, msg := logWindow(r.URL.Query(), time.Now())
	if msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	if err := apps.CheckName(app); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if msg := s.noSandboxLogs(r.Context(), app); msg != "" {
		w.Header().Set(sandboxHeader, "true")
		fail(w, http.StatusConflict, msg)
		return
	}
	workspace, err := apps.Workspace(r.Context(), s.ARM)
	if err != nil {
		s.readFail(w, "app.logs", app, caller, err)
		return
	}
	lines, err := apps.Logs(r.Context(), s.Logs, workspace, app, after, limit)
	if errors.Is(err, loganalytics.ErrNoLogs) {
		lines, err = []apps.Line{}, nil
	}
	if err != nil {
		s.readFail(w, "app.logs", app, caller, err)
		return
	}
	s.Log.Info("app.logs", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "lines", len(lines))
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "lines": lines})
}

func (s *Server) databases(w http.ResponseWriter, r *http.Request, caller Caller) {
	count, dbs, err := databases.List(r.Context(), s.ARM)
	if err != nil {
		s.readFail(w, "databases.list", "", caller, err)
		return
	}
	if dbs, err = s.databasesWithinLimit(r.Context(), caller, dbs); err != nil {
		s.readFail(w, "databases.list", "", caller, err)
		return
	}
	if dbs == nil {
		dbs = []databases.Database{}
	}
	s.Log.Info("databases.list", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "databases", len(dbs))
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "servers": count, "databases": dbs})
}

func (s *Server) envInfo(w http.ResponseWriter, r *http.Request, caller Caller) {
	var rg struct {
		Location string            `json:"location"`
		Tags     map[string]string `json:"tags"`
	}
	if err := s.ARM.Get(r.Context(), "", "2021-04-01", &rg); err != nil {
		s.readFail(w, "env.show", "", caller, err)
		return
	}
	if rg.Tags["Environment"] != s.Env {
		s.readFail(w, "env.show", "", caller, fmt.Errorf("resource group %s is not tagged Environment=%s", s.ARM.Scope.ResourceGroup, s.Env))
		return
	}
	s.Log.Info("env.show", "caller", caller.Name, "oid", caller.OID, "env", s.Env)
	answer := withLimit(map[string]any{"env": s.Env, "account": caller.Name, "subscription": s.ARM.Scope.Subscription, "resourceGroup": s.ARM.Scope.ResourceGroup, "location": rg.Location, "registry": s.Registry.Server}, caller)
	if limits := s.AppLimits.shown(); len(limits) > 0 {
		answer["appLimits"] = limits
	}
	writeJSON(w, http.StatusOK, answer)
}
