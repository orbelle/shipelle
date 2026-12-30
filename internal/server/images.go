package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/sandboxes"
)

const (
	manifestPage    = 100
	manifestReaders = 8
	maxManifest     = 8 << 20
)

type manifest struct {
	Digest     string   `json:"digest"`
	Created    arm.Time `json:"createdTime"`
	Tags       []string `json:"tags"`
	Attributes struct {
		Delete *bool `json:"deleteEnabled"`
	} `json:"changeableAttributes"`
}

func (m manifest) locked() bool {
	return m.Attributes.Delete != nil && !*m.Attributes.Delete
}

type repositoryImages struct {
	manifests []manifest
	parts     map[string][]string
	attached  map[string]bool
}

type prunedImage struct {
	Digest  string    `json:"digest"`
	Tags    []string  `json:"tags"`
	Created time.Time `json:"created"`
	Reason  string    `json:"reason,omitempty"`
	Parts   []string  `json:"parts,omitempty"`
}

type prunePlan struct {
	kept   []prunedImage
	remove []prunedImage
}

type unknownImagesError struct {
	repo  string
	names []string
}

func (e *unknownImagesError) Error() string {
	return e.repo + " has no image " + strings.Join(e.names, ", ") + ", which the list of kept images names: nothing is removed"
}

var errNoImages = errors.New("holds no images")

func (s *Server) registryGet(ctx context.Context, bearer, path, accept string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.Registry.dataURL()+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Accept", accept)
	resp, err := s.Registry.client().Do(req)
	if err != nil {
		return fmt.Errorf("registry read: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errImageAbsent
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("registry read: %s", resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxManifest)).Decode(out); err != nil {
		return fmt.Errorf("registry read: %w", err)
	}
	return nil
}

func (s *Server) listManifests(ctx context.Context, bearer, repo string) ([]manifest, error) {
	var out []manifest
	seen := map[string]bool{}
	for last := ""; ; last = out[len(out)-1].Digest {
		q := url.Values{"n": {strconv.Itoa(manifestPage)}}
		if last != "" {
			q.Set("last", last)
		}
		var page struct {
			Manifests []manifest `json:"manifests"`
		}
		err := s.registryGet(ctx, bearer, "/acr/v1/"+repo+"/_manifests?"+q.Encode(), "application/json", &page)
		if errors.Is(err, errImageAbsent) && last == "" {
			return nil, errNoImages
		}
		if err != nil {
			return nil, err
		}
		if len(page.Manifests) == 0 {
			return out, nil
		}
		for _, m := range page.Manifests {
			if !manifestDigest.MatchString(m.Digest) || m.Created.IsZero() || seen[m.Digest] {
				return nil, fmt.Errorf("the registry's list of the images of %s cannot be read", repo)
			}
			seen[m.Digest] = true
			out = append(out, m)
		}
	}
}

func (s *Server) readImages(ctx context.Context, bearer, repo string) (repositoryImages, error) {
	manifests, err := s.listManifests(ctx, bearer, repo)
	if err != nil {
		return repositoryImages{}, err
	}
	if len(manifests) == 0 {
		return repositoryImages{}, errNoImages
	}
	type link struct {
		Digest string `json:"digest"`
	}
	type content struct {
		Manifests []link `json:"manifests"`
		Subject   link   `json:"subject"`
	}
	contents, errs := make([]content, len(manifests)), make([]error, manifestReaders)
	var wg sync.WaitGroup
	for reader := range manifestReaders {
		wg.Go(func() {
			for i := reader; i < len(manifests) && errs[reader] == nil; i += manifestReaders {
				digest := manifests[i].Digest
				if err := s.registryGet(ctx, bearer, "/v2/"+repo+"/manifests/"+digest, manifestTypes, &contents[i]); err != nil {
					errs[reader] = fmt.Errorf("image %s: %w", digest, err)
				}
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return repositoryImages{}, err
	}
	known := map[string]bool{}
	for _, m := range manifests {
		known[m.Digest] = true
	}
	parts, attached := map[string][]string{}, map[string]bool{}
	for i, m := range manifests {
		for _, part := range contents[i].Manifests {
			if known[part.Digest] {
				parts[m.Digest] = append(parts[m.Digest], part.Digest)
			}
		}
		subject := contents[i].Subject.Digest
		attached[m.Digest] = subject != ""
		if known[subject] {
			parts[subject] = append(parts[subject], m.Digest)
		}
	}
	return repositoryImages{manifests: manifests, parts: parts, attached: attached}, nil
}

func (r repositoryImages) find(name string) (string, bool) {
	for _, m := range r.manifests {
		if m.Digest == name || slices.Contains(m.Tags, name) {
			return m.Digest, true
		}
	}
	return "", false
}

func (r repositoryImages) reach(from string, seen map[string]bool) []string {
	var out []string
	for next := []string{from}; len(next) > 0; next = next[1:] {
		if !seen[next[0]] {
			seen[next[0]] = true
			out = append(out, next[0])
			next = append(next, r.parts[next[0]]...)
		}
	}
	return out
}

func (r repositoryImages) plan(repo string, keep int, named, used []string) (prunePlan, error) {
	reasons := map[string]string{}
	for _, m := range r.manifests {
		if m.locked() {
			reasons[m.Digest] = "locked"
		}
	}
	var unknown []string
	for _, name := range named {
		digest, ok := r.find(name)
		if !ok {
			unknown = append(unknown, name)
			continue
		}
		reasons[digest] = "named"
	}
	if len(unknown) > 0 {
		return prunePlan{}, &unknownImagesError{repo: repo, names: unknown}
	}
	for _, name := range used {
		if digest, ok := r.find(name); ok {
			reasons[digest] = "in use"
		}
	}
	part := map[string]bool{}
	for _, parts := range r.parts {
		for _, digest := range parts {
			part[digest] = true
		}
	}
	sorted := slices.Clone(r.manifests)
	slices.SortFunc(sorted, func(a, b manifest) int {
		if c := b.Created.Compare(a.Created.Time); c != 0 {
			return c
		}
		return strings.Compare(a.Digest, b.Digest)
	})
	for _, m := range sorted {
		if keep > 0 && !part[m.Digest] && !r.attached[m.Digest] {
			keep--
			if reasons[m.Digest] == "" {
				reasons[m.Digest] = "newest"
			}
		}
	}
	seen := map[string]bool{}
	for digest := range reasons {
		r.reach(digest, seen)
	}
	out := prunePlan{kept: []prunedImage{}, remove: []prunedImage{}}
	for _, m := range sorted {
		image := prunedImage{Digest: m.Digest, Tags: m.Tags, Created: m.Created.Time, Reason: reasons[m.Digest]}
		if image.Tags == nil {
			image.Tags = []string{}
		}
		switch {
		case image.Reason != "":
			out.kept = append(out.kept, image)
		case !part[m.Digest]:
			image.Parts = r.reach(m.Digest, seen)[1:]
			out.remove = append(out.remove, image)
		}
	}
	return out, nil
}

type containerTemplate struct {
	Containers     []struct{ Image string } `json:"containers"`
	InitContainers []struct{ Image string } `json:"initContainers"`
}

func (t containerTemplate) images() []string {
	var out []string
	for _, c := range slices.Concat(t.Containers, t.InitContainers) {
		out = append(out, c.Image)
	}
	return out
}

type imageUse struct {
	app   string
	image string
}

func usesOf(app string, images []string) []imageUse {
	var out []imageUse
	for _, image := range images {
		out = append(out, imageUse{app, image})
	}
	return out
}

func (s *Server) imagesInUseFor(ctx context.Context, caller Caller) ([]imageUse, error) {
	uses, err := s.imagesInUse(ctx)
	if err != nil && caller.Apps != nil {
		s.Log.Error("images.use", "caller", caller.Name, "error", err.Error())
		err = errors.New("Azure did not give them all, and the server's log says which")
	}
	if err != nil {
		return nil, fmt.Errorf("finding the images in use: %w", err)
	}
	return uses, nil
}

func (s *Server) imagesInUse(ctx context.Context) ([]imageUse, error) {
	type resource struct {
		Name       string            `json:"name"`
		Tags       map[string]string `json:"tags"`
		Properties struct {
			LatestRevisionName string            `json:"latestRevisionName"`
			Template           containerTemplate `json:"template"`
		} `json:"properties"`
	}
	var out []imageUse
	var found []resource
	for _, kind := range []string{"containerApps", "jobs"} {
		err := s.ARM.List(ctx, "/providers/Microsoft.App/"+kind, appsAPI, func(raw json.RawMessage) error {
			var a resource
			if err := json.Unmarshal(raw, &a); err != nil {
				return err
			}
			app := a.Name
			if kind == "containerApps" {
				found = append(found, a)
			} else if app = a.Tags[appTag]; !(scheduledJob{Tags: a.Tags}).isOf(app) {
				app = ""
			}
			out = append(out, usesOf(app, a.Properties.Template.images())...)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	for _, a := range found {
		var revs []revisionRow
		err := s.ARM.List(ctx, appPath(a.Name)+"/revisions", appsAPI, func(raw json.RawMessage) error {
			var r revisionRow
			if err := json.Unmarshal(raw, &r); err != nil {
				return err
			}
			revs = append(revs, r)
			return nil
		})
		if err != nil && !errors.Is(err, arm.ErrNotFound) {
			return nil, err
		}
		back, _ := lastHealthy(revs, a.Properties.LatestRevisionName)
		for _, r := range revs {
			if r.Properties.Active || r.Name == back.Name {
				out = append(out, usesOf(a.Name, r.Properties.Template.images())...)
			}
		}
	}
	boxes, err := s.sandboxImages(ctx)
	return append(out, boxes...), err
}

func (s *Server) sandboxImages(ctx context.Context) ([]imageUse, error) {
	if s.Sandboxes == nil {
		return nil, nil
	}
	list, unread := s.listSandboxes(ctx)
	for _, u := range unread {
		if u.Group == s.Sandboxes.Home().Name {
			return nil, fmt.Errorf("sandbox group %s could not be read: %s", u.Group, u.Error)
		}
	}
	names, err := s.Sandboxes.ImageNames(ctx)
	deployed := slices.ContainsFunc(list, func(b sandboxes.Sandbox) bool { return s.Sandboxes.AppOf(b) != "" })
	if errors.Is(err, arm.ErrNoAccess) && !deployed {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("the images of the sandboxes could not be read: %w", hidden(ctx, err))
	}
	var out []imageUse
	for _, b := range list {
		app := s.Sandboxes.AppOf(b)
		if app == "" {
			continue
		}
		image := names[b.Labels[sandboxes.RevisionLabel]]
		if image == "" {
			return nil, fmt.Errorf("Azure does not tell which image the sandbox %s of %s runs", b.ID, app)
		}
		out = append(out, imageUse{app, image})
	}
	for revision, image := range names {
		app, _, _ := strings.Cut(revision, "--")
		out = append(out, imageUse{app, image})
	}
	return out, nil
}

func (s *Server) imageIn(repo, image string) (string, bool) {
	host, rest, _ := strings.Cut(image, "/")
	path, digest, pinned := strings.Cut(rest, "@")
	path, tag, tagged := strings.Cut(path, ":")
	if !sameRegistry(host, s.Registry.Server) || path != repo {
		return "", false
	}
	switch {
	case pinned:
		return digest, true
	case tagged:
		return tag, true
	}
	return "latest", true
}

func (s *Server) deleteManifest(ctx context.Context, bearer, repo, digest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, s.Registry.dataURL()+"/v2/"+repo+"/manifests/"+digest, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := s.Registry.client().Do(req)
	if err != nil {
		return fmt.Errorf("registry delete: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	switch resp.StatusCode {
	case http.StatusOK, http.StatusAccepted, http.StatusNoContent, http.StatusNotFound:
		return nil
	}
	return fmt.Errorf("registry delete of %s: %s", digest, resp.Status)
}

func (s *Server) pruneImages(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	if s.noRegistry(w) {
		return
	}
	if caller.Apps != nil && s.Registry.shares(app) {
		s.armFail(w, "images.prune", app, caller, s.limitRefusal(caller.Name, AppsRepoPrefix+app+" is a shared image of "+SharedImagesSetting+", which only someone without a limit removes images of"))
		return
	}
	var body struct {
		Keep   int      `json:"keep"`
		Images []string `json:"images"`
		DryRun bool     `json:"dryRun"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.Keep < 1 {
		fail(w, http.StatusBadRequest, "body must be {\"keep\": n, \"images\": [\"<tag or digest>\"], \"dryRun\": false}, with n at least 1")
		return
	}
	if _, err := asSandbox(s.refuseIfProtected(r.Context(), "remove images of", app)); err != nil {
		s.armFail(w, "images.prune", app, caller, err)
		return
	}
	repo := AppsRepoPrefix + app
	scope := "repository:" + repo + ":pull,metadata_read"
	if !body.DryRun {
		scope += ",delete"
	}
	var plan prunePlan
	var order, removed []string
	err := s.withDeleteToken(r.Context(), caller, scope, func(bearer string) error {
		images, err := s.readImages(r.Context(), bearer, repo)
		if err != nil {
			return err
		}
		inUse, err := s.imagesInUseFor(r.Context(), caller)
		if err != nil {
			return err
		}
		var used []string
		for _, use := range inUse {
			if name, ok := s.imageIn(repo, use.image); ok {
				used = append(used, name)
			}
		}
		if plan, err = images.plan(repo, body.Keep, body.Images, used); err != nil || body.DryRun {
			return err
		}
		var parts []string
		for _, image := range plan.remove {
			order = append(order, image.Digest)
			parts = append(parts, image.Parts...)
		}
		order = append(order, parts...)
		for _, digest := range order {
			if err := s.deleteManifest(r.Context(), bearer, repo, digest); err != nil {
				return err
			}
			removed = append(removed, digest)
		}
		return nil
	})
	if len(removed) > 0 {
		s.audit("images.prune", caller, app, "repository", s.Registry.Repository(app), "keep", body.Keep, "images", body.Images, "removed", removed)
	}
	var unknown *unknownImagesError
	switch {
	case errors.Is(err, errNoImages):
		fail(w, http.StatusConflict, "the registry repository "+s.Registry.Repository(app)+" "+err.Error())
		return
	case errors.As(err, &unknown):
		fail(w, http.StatusConflict, err.Error())
		return
	case err != nil && len(order) > 0:
		s.registryFail(w, "images.prune", caller, fmt.Errorf("removed %d of %d manifests of %s, then: %w; run it again for the rest", len(removed), len(order), repo, err))
		return
	case err != nil:
		s.registryFail(w, "images.prune", caller, err)
		return
	}
	done, would := plan.remove, []prunedImage{}
	if body.DryRun {
		done, would = would, done
	}
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "repository": s.Registry.Repository(app), "dryRun": body.DryRun, "kept": plan.kept, "removed": done, "wouldRemove": would})
}
