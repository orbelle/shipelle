package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/arm"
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
		msg := u.Error
		if se := (*arm.StatusError)(nil); ctx.Value(valuesKey{}) != nil && errors.As(u.Cause, &se) {
			msg = shown(ctx, u.Cause).Error()
		}
		s.Log.Warn("sandboxes.list", "env", s.Env, "group", u.Group, "error", msg)
	}
	return list, unread
}

type listedSandbox struct {
	Name     string `json:"name,omitempty"`
	Image    string `json:"image,omitempty"`
	Tag      string `json:"tag,omitempty"`
	Digest   string `json:"digest,omitempty"`
	Revision string `json:"revision,omitempty"`
	sandboxes.Sandbox
	superseded bool
}

func (s *Server) listedSandboxes(ctx context.Context) ([]listedSandbox, []sandboxes.Unread) {
	list, unread := s.listSandboxes(ctx)
	of := map[string][]sandboxes.Sandbox{}
	for _, b := range list {
		if app := s.Sandboxes.AppOf(b); app != "" {
			of[app] = append(of[app], b)
		}
	}
	var images map[string]string
	if len(of) > 0 {
		ctx, cancel := context.WithTimeout(ctx, sandboxCheckLimit)
		defer cancel()
		var err error
		if images, err = s.Sandboxes.ImageNames(ctx); err != nil {
			s.Log.Warn("sandboxes.images", "env", s.Env, "group", s.Sandboxes.Home().Name, "error", err.Error())
		}
	}
	out := make([]listedSandbox, 0, len(list))
	for _, b := range list {
		l := listedSandbox{Sandbox: b, Name: s.Sandboxes.AppOf(b)}
		if l.Name != "" {
			l.Revision = b.Labels[sandboxes.RevisionLabel]
			l.Image = images[l.Revision]
			l.Tag, l.Digest = apps.TagAndDigest(l.Image)
			l.superseded = currentSandbox(of[l.Name]).ID != b.ID
		}
		out = append(out, l)
	}
	return out, unread
}

func (s *Server) dashboardSandboxes(ctx context.Context) *dashpb.Sandboxes {
	list, unread := s.listedSandboxes(ctx)
	out := &dashpb.Sandboxes{}
	for _, b := range list {
		out.List = append(out.List, &dashpb.Sandbox{Id: b.ID, Group: b.Group, Labels: b.Labels, Cpu: b.CPU, Memory: b.Memory, Disk: b.Disk, State: b.State, CreatedUnixMs: unixMs(b.Created), App: b.Name, Image: b.Image, Revision: b.Revision, Superseded: b.superseded})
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
	s.listSandboxes(withUnknownValues(ctx))
	group := s.Sandboxes.GroupOf(app)
	if group == "" {
		return ""
	}
	return app + " is a sandbox in group " + group + ", not an app: shipelle changes only a sandbox that it deployed, by the name of its app"
}
