package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
)

const (
	releasePending  = "pending"
	releaseComplete = "complete"
	releaseFailed   = "failed"
	releaseStaged   = "staged"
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

type keptConfig struct {
	Revision string `json:"revision"`
	Config   string `json:"config"`
}

type listedRelease struct {
	storedRelease
	Serving bool `json:"serving"`
}

func releasesKey(app string) string {
	return SettingVaultPrefix + "releases-" + app
}

func configsKey(app string) string {
	return SettingVaultPrefix + "release-configs-" + app
}

func (r storedRelease) source() (registry, repo, tag string) {
	registry, rest, _ := strings.Cut(r.Image, "/")
	repo, tag, _ = strings.Cut(rest, ":")
	return registry, repo, tag
}

func pack(v any) []byte {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	_ = json.NewEncoder(z).Encode(v)
	_ = z.Close()
	return b.Bytes()
}

func unpack(packed []byte, into any) error {
	z, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return err
	}
	return json.NewDecoder(z).Decode(into)
}

func asJSONText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func fitsEntry(packed []byte) bool {
	return base64.StdEncoding.EncodedLen(len(packed))+2 <= maxValue
}

func (s *Server) readConfigs(ctx context.Context, app string) ([]keptConfig, error) {
	var packed []byte
	found, err := s.readSetting(ctx, configsKey(app), &packed)
	if err != nil || !found {
		return nil, err
	}
	var list []keptConfig
	if unpack(packed, &list) != nil {
		return nil, errors.New(configsKey(app) + " is unreadable in the vault")
	}
	return list, nil
}

func (s *Server) keepConfig(ctx context.Context, app string, kept keptConfig) {
	if s.Vault.URL == "" {
		return
	}
	ctx = context.WithoutCancel(ctx)
	recording.Lock()
	defer recording.Unlock()
	list, err := s.readConfigs(ctx, app)
	if err == nil {
		list = append(list, kept)
		packed := pack(list)
		for len(list) > 1 && !fitsEntry(packed) {
			list = list[1:]
			packed = pack(list)
		}
		if fitsEntry(packed) {
			err = s.writeSetting(ctx, configsKey(app), packed)
		} else {
			err = fmt.Errorf("the configuration of %s is too large to keep, so that release cannot be put back; the earlier ones stay", kept.Revision)
		}
	}
	if err != nil {
		s.Log.Error("app.releases", "app", app, "step", "configuration", "error", err.Error())
	}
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

func (s *Server) addRelease(ctx context.Context, app string, r storedRelease, config string) {
	s.keepConfig(ctx, app, keptConfig{Revision: r.Revision, Config: config})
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
	for _, key := range []string{releasesKey(app), configsKey(app), requestKey(app)} {
		if err := s.Vault.Delete(ctx, key); err != nil && !errors.Is(err, ErrSecretNotFound) {
			s.Log.Error("app.releases", "app", app, "step", "removal", "error", err.Error())
		}
	}
}

func (s *Server) imageDigest(ctx context.Context, registry, repo, tag string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, digestLimit)
	defer cancel()
	_, _, clientID, err := s.pullSource(ctx)
	if err != nil {
		return "", err
	}
	return s.Images.Digest(ctx, registry, clientID, repo, tag)
}

func (s *Server) releaseDigest(ctx context.Context, app, registry, repo, tag string) string {
	digest, err := s.imageDigest(ctx, registry, repo, tag)
	if err != nil {
		s.Log.Warn("app.releases", "app", app, "step", "digest", "image", registry+"/"+repo+":"+tag, "error", err.Error())
	}
	return digest
}

func (a deployedApp) pinnedBeside(other string) string {
	name := ""
	if in := a.Properties.Configuration.Ingress; in != nil {
		for _, t := range in.Traffic {
			if t.RevisionName == "" || t.Weight == 0 {
				continue
			}
			if t.RevisionName != other {
				return t.RevisionName
			}
			name = t.RevisionName
		}
	}
	return name
}

func (a deployedApp) pinned() string {
	return a.pinnedBeside(a.Properties.LatestRevisionName)
}

func (a deployedApp) weight(revision string) int {
	n := 0
	if in := a.Properties.Configuration.Ingress; in != nil {
		for _, t := range in.Traffic {
			if t.RevisionName == revision {
				n += t.Weight
			}
		}
	}
	return n
}

func (a deployedApp) routed() string {
	if name := a.pinned(); name != "" {
		return name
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

func (s *Server) keptRelease(ctx context.Context, app string, version int) (storedRelease, string, error) {
	var stored []storedRelease
	var configs []keptConfig
	if s.Vault.URL != "" {
		if _, err := s.readSetting(ctx, releasesKey(app), &stored); err != nil {
			return storedRelease{}, "", err
		}
		var err error
		if configs, err = s.readConfigs(ctx, app); err != nil {
			return storedRelease{}, "", err
		}
	}
	i := slices.IndexFunc(stored, func(r storedRelease) bool { return r.Version == version })
	if i < 0 {
		return storedRelease{}, "", &absentRelease{fmt.Sprintf("app %s has no release v%d in env %s (shipelle releases -a %s lists them); nothing is changed", app, version, s.Env, app)}
	}
	j := slices.IndexFunc(configs, func(c keptConfig) bool { return c.Revision == stored[i].Revision })
	if j < 0 {
		return storedRelease{}, "", &absentRelease{fmt.Sprintf("the server does not keep the configuration of release v%d of %s, so it cannot put it back (shipelle deploy can deploy its image again); nothing is changed", version, app)}
	}
	return stored[i], configs[j].Config, nil
}

type absentRelease struct{ msg string }

func (e *absentRelease) Error() string { return e.msg }

func (s *Server) rollbackRelease(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	var body struct {
		Revision       string `json:"revision"`
		TimeoutSeconds int    `json:"timeoutSeconds"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	version, err := strconv.Atoi(r.PathValue("version"))
	if err != nil || json.NewDecoder(r.Body).Decode(&body) != nil {
		fail(w, http.StatusBadRequest, "the version must be a number, and the body {\"revision\": \"\", \"timeoutSeconds\": n}")
		return
	}
	if _, err := asSandbox(s.refuseIfProtected(r.Context(), "roll back", app)); err != nil {
		s.armFail(w, "app.rollback", app, caller, err)
		return
	}
	release, config, err := s.keptRelease(r.Context(), app, version)
	var absent *absentRelease
	if errors.As(err, &absent) {
		fail(w, http.StatusConflict, absent.Error())
		return
	}
	if err != nil {
		s.armFail(w, "app.rollback", app, caller, err)
		return
	}
	if s.Guard.On() {
		if err := s.wasHealthyHere(r.Context(), app, release, config, body.Revision); err != nil {
			s.armFail(w, "app.rollback", app, caller, err)
			return
		}
	}
	s.audit("app.rollback", caller, app, "version", version, "image", release.Image, "revision", body.Revision)
	s.deployConfig(w, r, caller, deployRequest{config: config, revision: body.Revision, timeout: time.Duration(body.TimeoutSeconds) * time.Second, back: &release})
}
