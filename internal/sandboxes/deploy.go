package sandboxes

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
)

const (
	DeployAPIVersion = "2026-09-01-preview"

	EnvLabel      = "shipelle-env"
	AppLabel      = "shipelle-app"
	RevisionLabel = "shipelle-revision"
)

type DiskImage struct {
	ID     string            `json:"id"`
	Labels map[string]string `json:"labels"`
	Image  struct {
		Base string `json:"base"`
	} `json:"image"`
	Status struct {
		State string `json:"state"`
		Error string `json:"errorMessage"`
	} `json:"status"`
}

type New struct {
	DiskImage    string
	PullIdentity string
	CPU          string
	Memory       string
	Environment  map[string]string
	Labels       map[string]string
	SuspendAfter time.Duration
}

func (r *Reader) Home() Group { return r.Groups[0] }

func (r *Reader) client() arm.Client {
	return arm.Client{BaseURL: r.base(r.Home()), Scope: r.Scope, Tokens: r.Tokens, HTTP: r.HTTP}
}

func (r *Reader) path(kind, id string) string {
	p := "/sandboxGroups/" + r.Home().Name + "/" + kind
	if id != "" {
		p += "/" + id
	}
	return p
}

func (r *Reader) Labels(app, revision string) map[string]string {
	return map[string]string{EnvLabel: r.Scope.Name, AppLabel: app, RevisionLabel: revision}
}

func (r *Reader) made(labels map[string]string, app string) bool {
	return labels[EnvLabel] == r.Scope.Name && labels[AppLabel] == app && labels[RevisionLabel] != ""
}

func (r *Reader) AppOf(s Sandbox) string {
	if app := s.Labels[AppLabel]; s.Group == r.Home().Name && r.made(s.Labels, app) {
		return app
	}
	return ""
}

func (r *Reader) Known(app string) (boxes []Sandbox, read bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	list, read := r.last[r.Home().Name]
	for _, s := range list {
		if r.made(s.Labels, app) {
			boxes = append(boxes, s)
		}
	}
	return boxes, read
}

func (r *Reader) InHome(ctx context.Context) ([]Sandbox, error) { return r.group(ctx, r.Home()) }

func (r *Reader) Of(ctx context.Context, app string) ([]Sandbox, error) {
	list, err := r.InHome(ctx)
	var out []Sandbox
	for _, s := range list {
		if r.made(s.Labels, app) {
			out = append(out, s)
		}
	}
	return out, err
}

func (r *Reader) ImagesOf(ctx context.Context, app string) ([]DiskImage, error) {
	return r.images(ctx, func(d DiskImage) bool { return r.made(d.Labels, app) })
}

func (r *Reader) ImageNames(ctx context.Context) (map[string]string, error) {
	images, err := r.images(ctx, func(d DiskImage) bool { return r.made(d.Labels, d.Labels[AppLabel]) })
	out := map[string]string{}
	for _, d := range images {
		out[d.Labels[RevisionLabel]] = d.Image.Base
	}
	return out, err
}

func (r *Reader) images(ctx context.Context, keep func(DiskImage) bool) ([]DiskImage, error) {
	var out []DiskImage
	err := r.client().List(ctx, r.path("diskimages", ""), DeployAPIVersion, func(raw json.RawMessage) error {
		var d DiskImage
		if err := json.Unmarshal(raw, &d); err != nil {
			return err
		}
		if keep(d) {
			out = append(out, d)
		}
		return nil
	})
	return out, err
}

func (r *Reader) BuildImage(ctx context.Context, image, pullIdentity string, labels map[string]string) (DiskImage, error) {
	var out DiskImage
	_, err := r.untimed().Do(ctx, http.MethodPost, r.path("diskimages", ""), DeployAPIVersion, map[string]any{
		"labels": labels,
		"source": map[string]any{
			"kind":           "registry",
			"imageUrl":       image,
			"authentication": map[string]any{"identity": map[string]string{"type": "UserAssigned", "identityResourceId": pullIdentity}},
		},
	}, &out)
	return out, err
}

func (r *Reader) Image(ctx context.Context, id string) (DiskImage, error) {
	var out DiskImage
	return out, r.client().Get(ctx, r.path("diskimages", id), DeployAPIVersion, &out)
}

func (r *Reader) Create(ctx context.Context, n New) (Sandbox, error) {
	suspend := map[string]any{"enabled": false}
	if n.SuspendAfter > 0 {
		suspend = map[string]any{"enabled": true, "interval": int(n.SuspendAfter.Seconds()), "mode": "Memory"}
	}
	var out Sandbox
	_, err := r.untimed().Do(ctx, http.MethodPost, r.path("sandboxes", ""), DeployAPIVersion, map[string]any{
		"labels":           n.Labels,
		"environment":      n.Environment,
		"sourcesRef":       map[string]any{"diskImage": map[string]any{"id": n.DiskImage, "isPublic": false}},
		"resources":        map[string]string{"cpu": n.CPU, "memory": n.Memory},
		"lifecycle":        map[string]any{"autoSuspendPolicy": suspend, "autoDeletePolicy": map[string]any{"enabled": false}},
		"identitySettings": []any{map[string]string{"identity": n.PullIdentity, "lifecycle": "None"}},
	}, &created{&out})
	return out, err
}

type created struct{ s *Sandbox }

func (c *created) UnmarshalJSON(b []byte) error {
	var v struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	err := json.Unmarshal(b, &v)
	c.s.ID, c.s.State = v.ID, v.State
	return err
}

func (r *Reader) State(ctx context.Context, id string) (string, error) {
	var out Sandbox
	err := r.client().Get(ctx, r.path("sandboxes", id), DeployAPIVersion, &created{&out})
	return out.State, err
}

func (r *Reader) Delete(ctx context.Context, id string) error {
	_, err := r.client().Do(ctx, http.MethodDelete, r.path("sandboxes", id), DeployAPIVersion, nil, nil)
	return err
}

func (r *Reader) DeleteImage(ctx context.Context, id string) error {
	_, err := r.client().Do(ctx, http.MethodDelete, r.path("diskimages", id), DeployAPIVersion, nil, nil)
	return err
}
