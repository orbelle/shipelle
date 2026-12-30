package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/arm"
)

const notInCode = "None"

type identitySetting struct {
	Identity  string `json:"identity"`
	Lifecycle string `json:"lifecycle,omitempty"`
}

type pullConfiguration struct {
	Registries []struct {
		Identity string `json:"identity"`
	} `json:"registries"`
	IdentitySettings []identitySetting `json:"identitySettings"`
}

type pullHolder struct {
	Name       string            `json:"name"`
	Tags       map[string]string `json:"tags"`
	Properties struct {
		Configuration pullConfiguration `json:"configuration"`
	} `json:"properties"`
}

func (c pullConfiguration) pullIdentities() []string {
	var out []string
	for _, r := range c.Registries {
		if r.Identity != "" && !strings.EqualFold(r.Identity, "system") {
			out = append(out, r.Identity)
		}
	}
	return out
}

func (c pullConfiguration) keptFromCode() bool {
	pulls := c.pullIdentities()
	for _, id := range pulls {
		if !slices.ContainsFunc(c.IdentitySettings, func(s identitySetting) bool {
			return strings.EqualFold(s.Identity, id) && strings.EqualFold(s.Lifecycle, notInCode)
		}) {
			return false
		}
	}
	return len(pulls) > 0
}

func (c pullConfiguration) keepingFromCode(pulls ...string) []identitySetting {
	out := slices.Clone(c.IdentitySettings)
	for _, id := range pulls {
		out = slices.DeleteFunc(out, func(s identitySetting) bool { return strings.EqualFold(s.Identity, id) })
		out = append(out, identitySetting{Identity: id, Lifecycle: notInCode})
	}
	return out
}

func (s *Server) limitedApps() []string {
	var out []string
	for _, p := range s.People {
		out = append(out, p.Apps...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (s *Server) pullHolders(ctx context.Context, path string) ([]pullHolder, error) {
	var out []pullHolder
	err := s.ARM.List(ctx, path, appsAPI, func(raw json.RawMessage) error {
		var h pullHolder
		if err := json.Unmarshal(raw, &h); err != nil {
			return err
		}
		out = append(out, h)
		return nil
	})
	if errors.Is(err, arm.ErrNotFound) {
		return nil, nil
	}
	return out, err
}

func (h pullHolder) isJobOf(app string) bool {
	return scheduledJob{Tags: h.Tags}.isOf(app)
}

func (s *Server) KeepPullIdentityFromApps(ctx context.Context) {
	limited := s.limitedApps()
	if len(limited) == 0 {
		return
	}
	for _, path := range []string{strings.TrimSuffix(appPath(""), "/"), jobsPath} {
		found, err := s.pullHolders(ctx, path)
		if err != nil {
			s.Log.Error("pull identity", "env", s.Env, "step", "list "+path, "error", err.Error())
			continue
		}
		for _, h := range found {
			app, ours := h.Name, apps.Ownership(h.Name, h.Tags, s.Self) == ""
			if path == jobsPath {
				app = h.Tags[appTag]
				ours = h.isJobOf(app)
			}
			if !ours || !slices.Contains(limited, app) || h.Properties.Configuration.keptFromCode() {
				continue
			}
			if err := s.keepPullIdentityFrom(ctx, path+"/"+h.Name, h); err != nil {
				s.Log.Error("pull identity", "env", s.Env, "app", app, "resource", h.Name, "step", "keep it from the code", "error", err.Error())
				continue
			}
			s.Log.Info("pull identity kept from the code", "env", s.Env, "app", app, "resource", h.Name)
		}
	}
}

func (s *Server) keepPullIdentityFrom(ctx context.Context, path string, h pullHolder) error {
	pulls := h.Properties.Configuration.pullIdentities()
	if len(pulls) == 0 {
		return errors.New("it names no identity that Azure pulls its image with")
	}
	patch := map[string]any{"properties": map[string]any{"configuration": map[string]any{"identitySettings": h.Properties.Configuration.keepingFromCode(pulls...)}}}
	o, err := s.ARM.Update(ctx, http.MethodPatch, path, appsAPI, patch, nil, s.waiting().opEvery, s.waiting().opTries)
	switch {
	case err != nil:
		return err
	case o.Failed():
		return &opFailure{verb: "change", app: h.Name, o: o}
	case !o.Succeeded():
		return errors.New("Azure has not finished the change")
	}
	return nil
}

type leftOutApp struct {
	App    string `json:"app"`
	Reason string `json:"reason"`
}

func (s *Server) openToLimited(ctx context.Context, names ...string) (open []string, leftOut []leftOutApp, err error) {
	running, err := s.pullHolders(ctx, strings.TrimSuffix(appPath(""), "/"))
	if err != nil {
		return nil, nil, err
	}
	jobs, err := s.pullHolders(ctx, jobsPath)
	if err != nil {
		return nil, nil, err
	}
	for _, app := range names {
		if why := s.closedToLimited(app, running, jobs); why != "" {
			leftOut = append(leftOut, leftOutApp{app, "a limited entry may neither push to " + app + " nor open a shell in it: " + why})
			continue
		}
		open = append(open, app)
	}
	return open, leftOut, nil
}

func (s *Server) closedToLimited(app string, running, jobs []pullHolder) string {
	const remedy = "someone without a limit runs shipelle deploy for it first, or the operator restarts the shipelle server, which tries to change that"
	for _, a := range running {
		switch {
		case a.Name != app:
		case apps.Ownership(app, a.Tags, s.Self) != "":
			return "shipelle did not make it, so it stays out of what a limited entry may do"
		case !a.Properties.Configuration.keptFromCode():
			return "its code can still use the identity that pulls every image; " + remedy
		}
	}
	for _, j := range jobs {
		if j.isJobOf(app) && !j.Properties.Configuration.keptFromCode() {
			return "its schedule " + j.Tags[scheduleTag] + " can still use the identity that pulls every image; " + remedy
		}
	}
	return ""
}
