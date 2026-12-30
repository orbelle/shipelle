package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
)

const (
	releasePending  = "pending"
	releaseComplete = "complete"
	releaseFailed   = "failed"
	digestLimit     = 15 * time.Second
)

var recording sync.Mutex

type storedRelease struct {
	Version    int       `json:"version"`
	Revision   string    `json:"revision"`
	Image      string    `json:"image"`
	Digest     string    `json:"digest"`
	DeployedAt time.Time `json:"deployedAt"`
	DeployedBy string    `json:"deployedBy"`
	State      string    `json:"state"`
}

type listedRelease struct {
	storedRelease
	Serving bool `json:"serving"`
}

func releasesKey(app string) string {
	return SettingVaultPrefix + "releases-" + app
}

func (s *Server) changeReleases(ctx context.Context, app string, change func([]storedRelease) []storedRelease) {
	if s.Vault.URL == "" {
		return
	}
	ctx = context.WithoutCancel(ctx)
	recording.Lock()
	defer recording.Unlock()
	var list []storedRelease
	_, err := s.readSetting(ctx, releasesKey(app), &list)
	if err == nil {
		if list = change(list); list == nil {
			return
		}
		for raw, _ := json.Marshal(list); len(raw) > maxValue; raw, _ = json.Marshal(list) {
			list = list[1:]
		}
		err = s.writeSetting(ctx, releasesKey(app), list)
	}
	if err != nil {
		s.Log.Error("app.releases", "app", app, "step", "record", "error", err.Error())
	}
}

func (s *Server) addRelease(ctx context.Context, app string, r storedRelease) {
	s.changeReleases(ctx, app, func(list []storedRelease) []storedRelease {
		r.Version = 1
		if len(list) > 0 {
			r.Version = list[len(list)-1].Version + 1
		}
		return append(list, r)
	})
}

func (s *Server) endRelease(ctx context.Context, app, revision, state string) {
	s.changeReleases(ctx, app, func(list []storedRelease) []storedRelease {
		i := slices.IndexFunc(list, func(r storedRelease) bool { return r.Revision == revision })
		if i < 0 {
			return nil
		}
		list[i].State = state
		return list
	})
}

func (s *Server) dropReleases(ctx context.Context, app string) {
	if s.Vault.URL == "" {
		return
	}
	recording.Lock()
	defer recording.Unlock()
	if err := s.Vault.Delete(ctx, releasesKey(app)); err != nil && !errors.Is(err, ErrSecretNotFound) {
		s.Log.Error("app.releases", "app", app, "step", "removal", "error", err.Error())
	}
}

func (s *Server) releaseDigest(ctx context.Context, app, registry, repo, tag string) string {
	ctx, cancel := context.WithTimeout(ctx, digestLimit)
	defer cancel()
	_, _, clientID, err := s.pullSource(ctx)
	digest := ""
	if err == nil {
		digest, err = s.Images.Digest(ctx, registry, clientID, repo, tag)
	}
	if err != nil {
		s.Log.Warn("app.releases", "app", app, "step", "digest", "image", registry+"/"+repo+":"+tag, "error", err.Error())
	}
	return digest
}

func (a deployedApp) routed() string {
	if in := a.Properties.Configuration.Ingress; in != nil {
		for _, t := range in.Traffic {
			if t.RevisionName != "" && t.Weight > 0 {
				return t.RevisionName
			}
		}
	}
	return a.Properties.LatestReadyRevisionName
}

func (r revisionRow) unhealthy() bool {
	p := r.Properties
	return strings.EqualFold(p.HealthState, "Unhealthy") || strings.EqualFold(p.RunningState, "Failed") || strings.EqualFold(p.RunningState, "Degraded")
}

func containerReleases(stored []storedRelease, routed string, revs []revisionRow) []listedRelease {
	rows := map[string]revisionRow{}
	for _, r := range revs {
		rows[r.Name] = r
	}
	serving := slices.IndexFunc(stored, func(r storedRelease) bool { return r.Revision == routed })
	if row, ok := rows[routed]; ok && serving < 0 {
		for i, r := range stored {
			if r.State != releaseFailed && !r.DeployedAt.After(row.Properties.CreatedTime.Time) {
				serving = i
			}
		}
	}
	out := make([]listedRelease, len(stored))
	for i, r := range stored {
		switch {
		case i == serving:
			r.State = releaseComplete
		case r.State == releaseFailed || rows[r.Revision].unhealthy():
			r.State = releaseFailed
		case i < serving:
			r.State = releaseComplete
		}
		out[i] = listedRelease{storedRelease: r, Serving: i == serving}
	}
	return out
}

func sandboxReleases(stored []storedRelease, running string) []listedRelease {
	out := make([]listedRelease, len(stored))
	for i, r := range stored {
		serving := r.Revision == running
		switch {
		case serving:
			r.State = releaseComplete
		case r.State == releasePending && i < len(stored)-1:
			r.State = releaseFailed
		}
		out[i] = listedRelease{storedRelease: r, Serving: serving}
	}
	return out
}

func (s *Server) listReleases(ctx context.Context, app string) ([]listedRelease, error) {
	var live deployedApp
	var revs []revisionRow
	running := ""
	err := s.ARM.Get(ctx, appPath(app), appsAPI, &live)
	sandbox := errors.Is(err, arm.ErrNotFound)
	switch {
	case sandbox:
		missing := fmt.Errorf("app %s not found in env %s", app, s.Env)
		box, err := s.sandboxStatus(ctx, app, missing)
		if err != nil {
			return nil, err
		}
		if box == nil {
			return nil, missing
		}
		if strings.EqualFold(box.Sandbox.State, "Running") {
			running = box.Revision
		}
	case err != nil:
		return nil, err
	default:
		if revs, err = s.revisions(ctx, app); err != nil {
			return nil, err
		}
	}
	var stored []storedRelease
	if s.Vault.URL != "" {
		if _, err := s.readSetting(ctx, releasesKey(app), &stored); err != nil {
			return nil, err
		}
	}
	var out []listedRelease
	if sandbox {
		out = sandboxReleases(stored, running)
	} else {
		out = containerReleases(stored, live.routed(), revs)
	}
	slices.Reverse(out)
	return out, nil
}

func (s *Server) releases(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	list, err := s.listReleases(r.Context(), app)
	if err != nil {
		s.readFail(w, "app.releases", app, caller, err)
		return
	}
	s.Log.Info("app.releases", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "releases": list})
}
