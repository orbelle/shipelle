package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/sandboxes"
)

const sandboxHeader = "X-Shipelle-Sandbox"

type protectedError struct {
	msg   string
	boxes []sandboxes.Sandbox
}

func (e *protectedError) Error() string {
	return e.msg
}

func protectedMessage(verb, app, by string) string {
	if by == apps.ByAnotherOwner {
		return "refusing to " + verb + " " + app + ": shipelle did not make it (it has no tag ManagedBy=" + apps.ManagedBy + "), so shipelle does not change it"
	}
	msg := "refusing to " + verb + " " + app + ": it is protected (" + by + ")"
	switch by {
	case apps.BySelf:
		return msg + "; shipelle release is the only way it changes"
	case apps.ByTerraformTag:
		return msg + "; Terraform changes it, not shipelle"
	}
	return msg + "; shipelle does not change a protected app"
}

func protectedRefusal(verb, app, by string) error {
	if by == "" {
		return nil
	}
	return &protectedError{msg: protectedMessage(verb, app, by)}
}

func (s *Server) protection(ctx context.Context, app string) (string, error) {
	return s.ruleFor(ctx, app, apps.Protection)
}

func (s *Server) ruleFor(ctx context.Context, app string, rule func(name string, tags map[string]string, self string) string) (string, error) {
	if by := apps.SelfProtection(app, s.Self); by != "" {
		return by, nil
	}
	var a struct {
		Tags map[string]string `json:"tags"`
	}
	if err := s.ARM.Get(ctx, appPath(app), appsAPI, &a); err != nil {
		return "", err
	}
	return rule(app, a.Tags, s.Self), nil
}

func (s *Server) refuseIfProtected(ctx context.Context, verb, app string) error {
	by, err := s.protection(ctx, app)
	if errors.Is(err, arm.ErrNotFound) {
		return s.sandboxRefused(ctx, verb, app)
	}
	if err != nil {
		return err
	}
	return protectedRefusal(verb, app, by)
}

func (s *Server) refuseUnlessOurs(ctx context.Context, verb, app string) error {
	by, err := s.ruleFor(ctx, app, apps.Ownership)
	if errors.Is(err, arm.ErrNotFound) {
		return s.sandboxRefused(ctx, verb, app)
	}
	if err != nil {
		return err
	}
	return protectedRefusal(verb, app, by)
}

func (s *Server) failProtected(w http.ResponseWriter, action, app string, caller Caller, err error) bool {
	var p *protectedError
	if !errors.As(err, &p) {
		return false
	}
	s.Log.Warn(action+" refused", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "reason", p.msg)
	if len(p.boxes) > 0 {
		w.Header().Set(sandboxHeader, "true")
	}
	fail(w, http.StatusConflict, p.msg)
	return true
}
