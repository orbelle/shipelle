package server

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/sandboxes"
	"github.com/orbelle/shipelle/internal/secretname"
)

const (
	defaultSandboxTimeout = 10 * time.Minute
	maxImageError         = 500
)

var (
	heldTries = 10
)

var errNotYet = errors.New("not yet")

type sandboxRequest struct {
	cfg appconfig.Config
	deployRequest
}

func sandboxCoresAndGi(cfg appconfig.Config) (cores, gi float64) {
	cores = cfg.CPU
	if cores == 0 {
		cores = defaultCPU
	}
	gi, _ = strconv.ParseFloat(strings.TrimSuffix(memoryFor(cfg, cores), "Gi"), 64)
	return cores, gi
}

func sandboxSize(cfg appconfig.Config) (cpu, memory string) {
	cores, gi := sandboxCoresAndGi(cfg)
	return strconv.Itoa(int(cores*1000)) + "m", strconv.Itoa(int(math.Round(gi*1024))) + "Mi"
}

func sandboxEnvironment(vars map[string]string, set appSecretSet) map[string]string {
	out := map[string]string{}
	for k, v := range vars {
		out[k] = v
	}
	for _, c := range set.Config {
		if name, ok := secretname.EnvName(c["name"]); ok {
			out[name] = c["value"]
		}
	}
	return out
}

func (s *Server) pullSource(ctx context.Context) (registry, identity, clientID string, err error) {
	var self serverApp
	if err := s.ARM.Get(ctx, appPath(s.Self), appsAPI, &self); err != nil {
		return "", "", "", err
	}
	for _, reg := range self.Properties.Configuration.Registries {
		if reg.Server != "" && reg.Identity != "" {
			_, clientID, ok := self.pullClient(reg.Server)
			if !ok {
				return "", "", "", errors.New("the shipelle server (app " + s.Self + ") does not carry the identity it pulls with: see docs/install.md")
			}
			return reg.Server, reg.Identity, clientID, nil
		}
	}
	return "", "", "", errors.New("the shipelle server (app " + s.Self + ") names no registry pulled with an identity: see docs/install.md")
}

func (s *Server) sandboxesOf(ctx context.Context, app string) ([]sandboxes.Sandbox, error) {
	boxes, err := s.Sandboxes.Of(ctx, app)
	if err != nil {
		return nil, hidden(ctx, err)
	}
	return boxes, nil
}

func (s *Server) deploySandbox(w http.ResponseWriter, r *http.Request, caller Caller, req sandboxRequest) {
	app := req.cfg.Name
	if req.revision != "" && !strings.HasPrefix(req.revision, app+"--") {
		fail(w, http.StatusBadRequest, "revision must begin with "+app+"--: a deploy of "+app+" goes on only with a revision of "+app)
		return
	}
	if s.Sandboxes == nil {
		fail(w, http.StatusConflict, "app "+app+" has type sandbox, but this shipelle server has no sandbox group: the operator sets "+sandboxes.Setting+" (docs/settings.md)")
		return
	}
	if s.Self == "" {
		fail(w, http.StatusConflict, "this shipelle server does not know its own app (CONTAINER_APP_NAME is unset), so it cannot find the registry and pull identity to deploy with")
		return
	}
	ctx := s.withValues(context.WithoutCancel(r.Context()), app, req.cfg.Vars)
	refused := func(status int, step string, err error) {
		s.Log.Error("app.deploy", "caller", caller.Name, "app", app, "type", appconfig.TypeSandbox, "step", step, "error", err.Error())
		fail(w, status, step+": "+err.Error())
	}
	if req.timeout <= 0 {
		req.timeout = defaultSandboxTimeout
	}
	last := req.timeout <= s.waiting().sandboxStep
	until := time.Now().Add(min(req.timeout, s.waiting().sandboxStep))

	boxes, err := s.sandboxesOf(ctx, app)
	if err != nil {
		refused(http.StatusBadGateway, "reading the sandboxes", err)
		return
	}
	images, err := s.Sandboxes.ImagesOf(ctx, app)
	if err != nil {
		refused(http.StatusBadGateway, "reading the disk images", shown(ctx, err))
		return
	}
	revision, previous := req.revision, ""
	var box sandboxes.Sandbox
	var disk sandboxes.DiskImage
	var building *openPost
	if revision != "" {
		for _, d := range images {
			if d.Labels[sandboxes.RevisionLabel] == revision {
				disk = d
			}
		}
		if building = s.posts.get(imagePost, revision); disk.ID == "" && building == nil {
			s.Log.Error("app.deploy", "caller", caller.Name, "app", app, "type", appconfig.TypeSandbox, "revision", revision, "error", "no such deploy is under way: a disk image that Azure lists for it later is left, until the next deploy or destroy of the app")
			fail(w, http.StatusConflict, "no deploy "+revision+" of "+app+" is under way: run shipelle deploy again")
			return
		}
		if err := s.startedWithinLimit(ctx, caller, app, revision); err != nil {
			s.armFail(w, "app.deploy", app, caller, err)
			return
		}
	}
	for _, b := range boxes {
		switch rev := b.Labels[sandboxes.RevisionLabel]; {
		case rev == revision:
			box = b
		case (revision == "" || rev < revision) && rev > previous:
			previous = rev
		}
	}
	cameUp := box.ID != "" && hasComeUp(box.State, previous != "")
	started := revision == "" || cameUp
	defer func() {
		if !started {
			s.Log.Error("app.deploy", "caller", caller.Name, "app", app, "type", appconfig.TypeSandbox, "revision", revision, "error", s.dropRevision(ctx, app, revision, "", ""))
		}
	}()
	if _, err := asSandbox(s.refuseIfProtected(ctx, "deploy", app)); err != nil {
		s.armFail(w, "app.deploy", app, caller, err)
		return
	}
	switch err := s.ARM.Get(ctx, appPath(app), appsAPI, nil); {
	case err == nil:
		fail(w, http.StatusConflict, "app "+app+" is a container app in env "+s.Env+", and a sandbox would run beside it: deploy it without type sandbox, or run shipelle destroy "+app+" first, which also removes its secrets and volumes")
		return
	case !errors.Is(err, arm.ErrNotFound):
		s.armFail(w, "app.deploy", app, caller, err)
		return
	}
	if box.ID == "" {
		err := s.SandboxLimits.checkSize(req.cfg)
		if err == nil {
			_, err = s.sandboxRoom(ctx, app, revision)
		}
		if err != nil {
			refused(limitStatus(err), "checking the limits of the sandboxes", err)
			return
		}
	}
	names := append([]string{}, req.cfg.Secrets...)
	sort.Strings(names)
	for _, n := range names {
		if _, ok := secretname.EnvName(n); !ok {
			fail(w, http.StatusBadRequest, "secret "+n+" cannot be the name of an environment variable, and a sandbox has no secret files: name it otherwise")
			return
		}
	}
	set, ok := s.deployedSecrets(ctx, w, "app.deploy", caller, app, names, nil)
	if !ok {
		return
	}
	ctx = withKnownValues(ctx, req.cfg.Vars, set)
	registry, identity, clientID, err := s.pullSource(ctx)
	if err != nil {
		refused(http.StatusBadGateway, "finding the registry", err)
		return
	}

	image := ""
	if revision == "" {
		repo, tag, digest := req.cfg.Image, req.tag, ""
		if req.source == "shipelle" {
			registry, repo = s.Registry.Server, AppsRepoPrefix+app
		}
		if req.back != nil {
			registry, repo, tag = req.back.source()
			digest = req.back.Digest
		}
		if err := s.imageWithinLimit(caller, app, registry, repo); err != nil {
			s.armFail(w, "app.deploy", app, caller, err)
			return
		}
		if digest == "" {
			digest, err = s.Images.Digest(ctx, registry, clientID, repo, tag)
		}
		if err != nil {
			status := http.StatusBadGateway
			if errors.Is(err, errImageAbsent) {
				status = http.StatusConflict
			}
			refused(status, "finding the digest of "+registry+"/"+repo+":"+tag, err)
			return
		}
		image = registry + "/" + repo + "@" + digest
		revision = app + "--" + revisionSuffix(time.Now())
		s.audit("app.deploy.build", caller, app, "type", appconfig.TypeSandbox, "image", image, "revision", revision)
		s.addRelease(ctx, app, storedRelease{Revision: revision, Image: registry + "/" + repo + ":" + tag, Digest: digest, DeployedAt: s.now().UTC().Truncate(time.Second), DeployedBy: caller.Name, State: releasePending}, req.config)
		building = s.postOnce(ctx, imagePost, app, revision, nil, req.timeout, func(ctx context.Context) (string, error) {
			d, err := s.Sandboxes.BuildImage(ctx, image, identity, s.Sandboxes.Labels(app, revision))
			return d.ID, shown(ctx, err)
		})
	}

	started = true
	answer := map[string]any{"env": s.Env, "app": app, "type": appconfig.TypeSandbox, "image": image, "revision": revision, "previous": previous, "created": previous == "", "group": s.Sandboxes.Home().Name}
	unfinished := func(err error) {
		if errors.Is(err, errNotYet) && !last {
			answer["state"] = "building"
			writeJSON(w, http.StatusOK, answer)
			return
		}
		if cameUp {
			refused(http.StatusBadGateway, "sandbox "+box.ID+" of "+app+" had come up as "+revision+" before, so it stays", err)
			return
		}
		s.sandboxFailed(ctx, w, caller, app, revision, box.ID, disk.ID, err)
	}

	if disk.ID == "" {
		disk.ID, err = building.wait(until)
	}
	if err == nil {
		err = waitUntil(until, s.waiting().sandboxEvery, func() (bool, string, error) { return s.imageReady(ctx, disk.ID) })
	}
	if errors.Is(err, errNotYet) {
		err = fmt.Errorf("the build of its disk image took longer than --timeout, so give shipelle deploy a longer --timeout: %w", err)
	} else if err != nil {
		err = fmt.Errorf("building its disk image: %w", err)
	}
	if err != nil {
		unfinished(err)
		return
	}
	if box.ID == "" {
		labels := s.Sandboxes.Labels(app, revision)
		for k, v := range req.cfg.Tags {
			labels[k] = v
		}
		cpu, memory := sandboxSize(req.cfg)
		box.ID, err = s.postOnce(ctx, sandboxPost, app, revision, set.given(false), req.timeout, func(ctx context.Context) (string, error) {
			made, err := s.createSandbox(ctx, app, revision, sandboxes.New{
				DiskImage: disk.ID, PullIdentity: identity, CPU: cpu, Memory: memory, Labels: labels,
				Environment: sandboxEnvironment(req.cfg.Vars, set), SuspendAfter: req.cfg.SuspendAfter(),
			})
			return made.ID, hidden(ctx, err)
		}).wait(until)
		if err != nil {
			unfinished(fmt.Errorf("creating it: %w", err))
			return
		}
	}
	if err := waitUntil(until, s.waiting().sandboxEvery, func() (bool, string, error) { return s.sandboxRuns(ctx, box.ID) }); err != nil {
		unfinished(err)
		return
	}
	newer, err := s.removeOlder(ctx, app, revision)
	if newer != "" {
		unfinished(errors.New("a newer deploy, " + newer + ", took its place"))
		return
	}
	if err != nil {
		refused(http.StatusBadGateway, "sandbox "+box.ID+" of "+app+" runs as "+revision+", but what it replaces is not all removed (run shipelle deploy again)", err)
		return
	}
	var given []string
	if made := s.posts.get(sandboxPost, revision); made != nil {
		given = made.secrets
	}
	answer["secrets"] = given
	s.audit("app.deploy", caller, app, "type", appconfig.TypeSandbox, "image", image, "revision", revision, "previous", previous, "created", previous == "", "secrets", given, "sandbox", box.ID, "group", s.Sandboxes.Home().Name)
	s.endRelease(ctx, app, revision, releaseComplete)
	answer["state"], answer["sandbox"] = "done", box.ID
	writeJSON(w, http.StatusOK, answer)
}

func hasComeUp(state string, replacing bool) bool {
	switch strings.ToLower(state) {
	case "creating":
		return false
	case "stopped", "stopping", "stopfailed", "failed", "disabled":
		return !replacing
	}
	return true
}

func waitUntil(until time.Time, every time.Duration, ready func() (bool, string, error)) error {
	for {
		done, state, err := ready()
		if done || err != nil {
			return err
		}
		if !time.Now().Add(every).Before(until) {
			return fmt.Errorf("%w in time: %s", errNotYet, state)
		}
		time.Sleep(every)
	}
}

func (s *Server) imageReady(ctx context.Context, id string) (bool, string, error) {
	d, err := s.Sandboxes.Image(ctx, id)
	if err != nil {
		return false, shown(ctx, err).Error(), nil
	}
	if strings.EqualFold(d.Status.State, "Ready") {
		return true, "", nil
	}
	if d.Status.Error != "" || strings.EqualFold(d.Status.State, "Failed") {
		reason := d.Status.Error
		if len(reason) > maxImageError {
			reason = reason[:maxImageError]
		}
		return false, "", fmt.Errorf("Azure could not build it (state %s): %s", d.Status.State, reason)
	}
	return false, "its state is " + d.Status.State, nil
}

func (s *Server) sandboxRuns(ctx context.Context, id string) (bool, string, error) {
	state, err := s.Sandboxes.State(ctx, id)
	if err != nil {
		return false, hidden(ctx, err).Error(), nil
	}
	switch strings.ToLower(state) {
	case "running":
		return true, "", nil
	case "stopped", "stopping", "stopfailed", "failed", "disabled":
		return false, "", errors.New("its state is " + state)
	}
	return false, "its state is " + state, nil
}

func (s *Server) sandboxFailed(ctx context.Context, w http.ResponseWriter, caller Caller, app, revision, boxID, imageID string, cause error) {
	msg := "the sandbox " + revision + " did not come up: " + cause.Error() + "; " + s.dropRevision(ctx, app, revision, boxID, imageID)
	s.Log.Error("app.deploy", "caller", caller.Name, "app", app, "type", appconfig.TypeSandbox, "revision", revision, "error", msg)
	fail(w, limitStatus(cause), msg)
}

func (s *Server) dropRevision(ctx context.Context, app, revision, boxID, imageID string) string {
	s.endRelease(ctx, app, revision, releaseFailed)
	ids, diskIDs := map[string]bool{}, map[string]bool{}
	if boxID != "" {
		ids[boxID] = true
	}
	if imageID != "" {
		diskIDs[imageID] = true
	}
	madeImage, imageOpen := s.posts.drop(imagePost, revision)
	if madeImage != "" {
		diskIDs[madeImage] = true
	}
	madeBox, boxOpen := s.posts.drop(sandboxPost, revision)
	if madeBox != "" {
		ids[madeBox] = true
	}
	kept, err := s.removeRevision(ctx, app, revision, ids, diskIDs)
	msg := revision + " is removed"
	if err != nil {
		msg = revision + " is not all removed: " + err.Error()
	}
	if kept != "" {
		msg += ", and sandbox " + kept + " stays"
	}
	if imageOpen || boxOpen {
		msg += "; Azure has not answered the last request for it, and the shipelle server removes what still comes of that"
	}
	return msg
}

func (s *Server) removeOlder(ctx context.Context, app, revision string) (newer string, err error) {
	boxes, err := s.sandboxesOf(ctx, app)
	if err != nil {
		return "", err
	}
	images, err := s.Sandboxes.ImagesOf(ctx, app)
	if err != nil {
		return "", shown(ctx, err)
	}
	ids, diskIDs := map[string]bool{}, map[string]bool{}
	for _, b := range boxes {
		rev := b.Labels[sandboxes.RevisionLabel]
		if rev > revision && strings.EqualFold(b.State, "Running") {
			return rev, nil
		}
		if rev < revision {
			ids[b.ID] = true
		}
	}
	for _, d := range images {
		if d.Labels[sandboxes.RevisionLabel] < revision {
			diskIDs[d.ID] = true
		}
	}
	return "", s.removeSandboxes(ctx, ids, diskIDs)
}

func (s *Server) removeSandboxes(ctx context.Context, boxes, images map[string]bool) error {
	var snapshots []string
	if len(boxes) > 0 {
		var err error
		snapshots, err = s.Sandboxes.SnapshotsOf(ctx, boxes)
		if errors.Is(err, arm.ErrNoAccess) {
			s.Log.Warn("sandboxes.snapshots", "env", s.Env, "group", s.Sandboxes.Home().Name, "error", err.Error())
		} else if err != nil {
			return hidden(ctx, err)
		}
	}
	for id := range boxes {
		if err := s.Sandboxes.Delete(ctx, id); err != nil && !errors.Is(err, arm.ErrNotFound) {
			return hidden(ctx, err)
		}
	}
	for _, id := range snapshots {
		if err := removeHeld(ctx, id, s.waiting().sandboxEvery, s.Sandboxes.DeleteSnapshot); err != nil {
			return shown(ctx, err)
		}
	}
	for id := range images {
		if err := removeHeld(ctx, id, s.waiting().sandboxEvery, s.Sandboxes.DeleteImage); err != nil {
			return shown(ctx, err)
		}
	}
	return nil
}

func removeHeld(ctx context.Context, id string, every time.Duration, remove func(context.Context, string) error) error {
	for try := 1; ; try++ {
		err := remove(ctx, id)
		var se *arm.StatusError
		switch {
		case err == nil || errors.Is(err, arm.ErrNotFound):
			return nil
		case !errors.As(err, &se) || se.Status != http.StatusConflict || try == heldTries:
			return err
		}
		time.Sleep(every)
	}
}

func (s *Server) destroySandbox(ctx context.Context, app string) ([]string, error) {
	if s.Sandboxes == nil {
		return []string{}, nil
	}
	ctx = s.withValues(ctx, app, nil)
	boxes, err := s.sandboxesOf(ctx, app)
	if err != nil {
		return nil, fmt.Errorf("the sandboxes of %s could not be read, so nothing is removed: %w", app, err)
	}
	images, err := s.Sandboxes.ImagesOf(ctx, app)
	if errors.Is(err, arm.ErrNoAccess) && len(boxes) == 0 {
		return []string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("the disk images of %s could not be read, so nothing is removed: %w", app, shown(ctx, err))
	}
	ids, diskIDs, removed := map[string]bool{}, map[string]bool{}, []string{}
	for _, b := range boxes {
		ids[b.ID] = true
		removed = append(removed, b.ID)
	}
	for _, d := range images {
		diskIDs[d.ID] = true
		removed = append(removed, d.ID)
	}
	return removed, s.removeSandboxes(ctx, ids, diskIDs)
}
