package server

import (
	"context"
	"net/http"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/dashpb"
	"github.com/orbelle/shipelle/internal/sandboxes"
)

const sandboxCheckLimit = 5 * time.Second

func NewSandboxes(cfg Config, tokens auth.TokenSource, hc *http.Client) *sandboxes.Reader {
	if len(cfg.SandboxGroups) == 0 {
		return nil
	}
	return &sandboxes.Reader{Groups: cfg.SandboxGroups, URL: cfg.SandboxURL, Scope: Scope(cfg), Tokens: tokens, HTTP: hc}
}

func (s *Server) listSandboxes(ctx context.Context) ([]sandboxes.Sandbox, []sandboxes.Unread) {
	list, unread := s.Sandboxes.List(ctx)
	for _, u := range unread {
		s.Log.Warn("sandboxes.list", "env", s.Env, "group", u.Group, "error", u.Error)
	}
	return list, unread
}

func (s *Server) dashboardSandboxes(ctx context.Context) *dashpb.Sandboxes {
	list, unread := s.listSandboxes(ctx)
	out := &dashpb.Sandboxes{}
	for _, b := range list {
		out.List = append(out.List, &dashpb.Sandbox{Id: b.ID, Group: b.Group, Labels: b.Labels, Cpu: b.CPU, Memory: b.Memory, Disk: b.Disk, State: b.State, CreatedUnixMs: unixMs(b.Created), App: s.Sandboxes.AppOf(b)})
	}
	for _, u := range unread {
		out.Unread = append(out.Unread, &dashpb.UnreadSandboxGroup{Group: u.Group, Error: u.Error})
	}
	return out
}

func (s *Server) sandboxRefusal(ctx context.Context, app string) string {
	if s.Sandboxes == nil || app == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, sandboxCheckLimit)
	defer cancel()
	s.listSandboxes(ctx)
	group := s.Sandboxes.GroupOf(app)
	if group == "" {
		return ""
	}
	return app + " is a sandbox in group " + group + ", not an app: shipelle changes only a sandbox that it deployed, by the name of its app"
}
