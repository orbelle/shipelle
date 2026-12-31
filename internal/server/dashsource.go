package server

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/dashpb"
	"github.com/orbelle/shipelle/internal/front"
	"github.com/orbelle/shipelle/internal/loganalytics"
)

const loadLimit = 5 * time.Second

var LogWindows = []string{"15m", "1h", "6h", "24h"}

func unixMs(t time.Time) int64 {
	if t.IsZero() || t.Year() < 2000 {
		return 0
	}
	return t.UnixMilli()
}

func appPB(a apps.App) *dashpb.App {
	return &dashpb.App{
		Name: a.Name, Image: a.Image, Revision: a.Revision, Health: a.Health, Replicas: int32(a.Replicas),
		Url: a.URL, Urls: a.URLs, Access: a.Access, Status: a.Status, Protected: a.Protected, ProtectedBy: a.ProtectedBy,
		Tags: a.Tags, Provisioning: a.Provisioning, RevisionState: a.RevisionState,
	}
}

func detailPB(c apps.Collected, secrets []string, secretsErr string) *dashpb.AppDetail {
	st := c.Status
	d := &dashpb.AppDetail{
		App: appPB(c.App), LastDeployUnixMs: unixMs(st.LastDeploy), Identity: st.Identity,
		Provisioning: &dashpb.Provisioning{State: st.Provisioning.State, SinceUnixMs: unixMs(st.Provisioning.Since), Stuck: st.Provisioning.Stuck, Note: st.Provisioning.Note},
		SecretNames:  secrets, SecretsError: secretsErr,
	}
	for _, r := range st.Revisions {
		d.Revisions = append(d.Revisions, &dashpb.Revision{Name: r.Name, Active: r.Active, Traffic: int32(r.Traffic), Health: r.Health, State: r.State, Replicas: int32(r.Replicas), CreatedUnixMs: unixMs(r.Created)})
	}
	for _, p := range st.Ports {
		d.Ports = append(d.Ports, &dashpb.Port{Port: int32(p.Port), Address: p.Address})
	}
	return d
}

func (s *Server) DashboardSource(ctx context.Context) ([]*dashpb.AppDetail, error) {
	list, err := apps.Collect(ctx, s.ARM, s.Self)
	if err != nil {
		return nil, err
	}
	names, verr := s.Vault.List(ctx, "")
	secretsErr := ""
	if verr != nil {
		secretsErr = "Could not list the secrets: " + verr.Error()
	}
	out := make([]*dashpb.AppDetail, 0, len(list))
	for _, c := range list {
		var own []string
		prefix := c.App.Name + "--"
		for _, n := range names {
			if rest, ok := strings.CutPrefix(n, prefix); ok && c.App.Name != s.Self {
				own = append(own, rest)
			}
		}
		sort.Strings(own)
		out = append(out, detailPB(c, own, secretsErr))
	}
	return out, nil
}

type DashActions struct {
	S *Server
}

func callerFrom(c *dashpb.Caller) Caller {
	return Caller{Name: c.GetName(), OID: c.GetOid(), Developer: true}
}

func (d DashActions) Logs(ctx context.Context, c *dashpb.Caller, app, since string) ([]*dashpb.LogLine, error) {
	s := d.S
	if msg := checkNames(app, ""); msg != "" {
		return nil, status.Error(codes.InvalidArgument, msg)
	}
	if err := d.within(c, "app.logs", target{about: aboutPathApp, app: app, open: true}); err != nil {
		return nil, err
	}
	ok := false
	for _, w := range LogWindows {
		ok = ok || w == since
	}
	if !ok {
		since = "1h"
	}
	caller := callerFrom(c)
	if msg := s.noSandboxLogs(ctx, app); msg != "" {
		return nil, status.Error(codes.FailedPrecondition, msg)
	}
	dur, _ := time.ParseDuration(since)
	workspace, err := apps.Workspace(ctx, s.ARM)
	if err != nil {
		s.Log.Error("app.logs", "caller", caller.Name, "app", app, "error", err.Error())
		return nil, status.Error(codes.Unavailable, "Could not read the logs: "+err.Error())
	}
	lines, err := apps.Logs(ctx, s.Logs, workspace, app, time.Now().Add(-dur), 500)
	if errors.Is(err, loganalytics.ErrNoLogs) {
		lines, err = nil, nil
	}
	if err != nil {
		s.Log.Error("app.logs", "caller", caller.Name, "app", app, "error", err.Error())
		return nil, status.Error(codes.Unavailable, "Could not read the logs: "+err.Error())
	}
	s.Log.Info("app.logs", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "lines", len(lines), "via", "dashboard")
	out := make([]*dashpb.LogLine, 0, len(lines))
	for _, l := range lines {
		out = append(out, &dashpb.LogLine{TimeUnixMs: unixMs(l.Time), Revision: l.Revision, Stream: l.Stream, Line: l.Line})
	}
	return out, nil
}

func metricPB(m apps.Metric) *dashpb.Metric {
	return &dashpb.Metric{Average: m.Average, Maximum: m.Maximum, Total: m.Total}
}

func (d DashActions) Load(ctx context.Context, c *dashpb.Caller, app string) (*dashpb.Load, error) {
	if err := d.within(c, "app.load", target{about: aboutPathApp, app: app, open: true}); err != nil {
		return nil, err
	}
	s, caller := d.S, callerFrom(c)
	ctx, cancel := context.WithTimeout(ctx, loadLimit)
	defer cancel()
	l, err := apps.GetLoad(ctx, s.ARM, app, time.Now())
	if err != nil {
		s.Log.Error("app.load", "caller", caller.Name, "app", app, "error", err.Error())
		return nil, status.Error(codes.Unavailable, "Azure did not give the metrics")
	}
	s.Log.Info("app.load", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "via", "dashboard")
	return &dashpb.Load{
		Requests: metricPB(l.Requests), Errors: metricPB(l.Errors), ResponseMs: metricPB(l.ResponseTime),
		NanoCores: metricPB(l.NanoCores), MemoryBytes: metricPB(l.MemoryBytes), Replicas: metricPB(l.Replicas),
	}, nil
}

func (d DashActions) Act(ctx context.Context, c *dashpb.Caller, app, action string, min, max int, confirm string) (string, error) {
	s := d.S
	if msg := checkNames(app, ""); msg != "" {
		return "", status.Error(codes.InvalidArgument, msg)
	}
	about := target{about: aboutPathApp, app: app, open: true}
	if err := d.within(c, "app."+action, about); err != nil {
		return "", err
	}
	caller := callerFrom(c)
	caller.Apps = s.limitOf(caller.Name)
	if err := s.allow(caller.Name, Deployer, about); err != nil {
		s.Log.Warn("app."+action+" refused", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "reason", err.Error(), "via", "dashboard")
		return "", grpcError(err)
	}
	if msg := s.sandboxRefusal(ctx, app); msg != "" {
		return "", status.Error(codes.FailedPrecondition, msg)
	}
	var err error
	outcome := action
	switch action {
	case "scale":
		if msg := scaleProblem(min, max); msg != "" {
			return "", status.Error(codes.InvalidArgument, msg)
		}
		_, err = s.scaleApp(ctx, caller, app, min, max)
	case "restart":
		_, _, err = s.restartApp(ctx, caller, app)
	case "stop", "start":
		_, err = s.powerApp(ctx, caller, app, action)
	case "destroy":
		var res destroyResult
		if res, err = s.destroyApp(ctx, caller, app, confirm, nil); res.RepoKept != "" {
			outcome = front.RepositoryKept
			if res.KeptWhy == keptShared {
				outcome = front.RepositoryShared
			}
		}
	default:
		return "", status.Error(codes.NotFound, "No such action.")
	}
	var refused *protectedError
	var over *appLimitError
	var unconfirmed *confirmError
	var partial *partialDestroyError
	switch {
	case errors.As(err, &unconfirmed):
		return "", status.Error(codes.InvalidArgument, "Type "+app+" to confirm its deletion: nothing deleted.")
	case errors.As(err, &partial):
		return "", status.Error(codes.Unavailable, partial.Error())
	case errors.As(err, &refused):
		s.Log.Warn("app."+action+" refused", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "reason", refused.msg, "via", "dashboard")
		return "", status.Error(codes.FailedPrecondition, refused.msg)
	case errors.As(err, &over):
		s.Log.Warn("app."+action+" refused", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "reason", over.msg, "via", "dashboard")
		return "", status.Error(codes.FailedPrecondition, over.msg)
	case errors.Is(err, arm.ErrNotFound):
		return "", status.Error(codes.NotFound, action+" of "+app+" failed: app not found in env "+s.Env)
	case err != nil:
		s.Log.Error("app."+action, "caller", caller.Name, "app", app, "error", err.Error())
		return "", status.Error(codes.Unavailable, action+" of "+app+" failed: "+err.Error())
	}
	return outcome, nil
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) kicks(reason string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w}
		h(sw, r)
		if s.Kick != nil && sw.status >= 200 && sw.status < 300 {
			s.Kick(reason)
		}
	}
}
