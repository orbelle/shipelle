package sandboxes

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/orbelle/shipelle/internal/arm"
)

type Ran struct {
	ExitCode int    `json:"exitCode"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

func (r *Reader) untimed() arm.Client {
	c := r.client()
	if c.HTTP != nil {
		hc := *c.HTTP
		hc.Timeout = 0
		c.HTTP = &hc
	}
	return c
}

func (r *Reader) Stop(ctx context.Context, id string) error {
	_, err := r.untimed().Do(ctx, http.MethodPost, r.path("sandboxes", id)+"/stop", DeployAPIVersion, nil, nil)
	return err
}

func (r *Reader) Resume(ctx context.Context, id string) error {
	_, err := r.untimed().Do(ctx, http.MethodPost, r.path("sandboxes", id)+"/resume", DeployAPIVersion, nil, nil)
	return err
}

func (r *Reader) Run(ctx context.Context, id string, command []string) (Ran, error) {
	var out Ran
	_, err := r.untimed().Do(ctx, http.MethodPost, r.path("sandboxes", id)+"/executeCommand", DeployAPIVersion, map[string]any{"command": command[0], "args": command[1:]}, &out)
	return out, err
}

func (r *Reader) SnapshotsOf(ctx context.Context, boxes map[string]bool) ([]string, error) {
	var out []string
	err := r.client().List(ctx, r.path("snapshots", ""), DeployAPIVersion, func(raw json.RawMessage) error {
		var s struct {
			ID      string `json:"id"`
			Sandbox string `json:"sandboxId"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		if boxes[s.Sandbox] {
			out = append(out, s.ID)
		}
		return nil
	})
	return out, err
}

func (r *Reader) DeleteSnapshot(ctx context.Context, id string) error {
	_, err := r.client().Do(ctx, http.MethodDelete, r.path("snapshots", id), DeployAPIVersion, nil, nil)
	return err
}
