package client

import (
	"context"
	"fmt"
	"math"
	"time"
)

type Release struct {
	Version    int       `json:"version"`
	Revision   string    `json:"revision"`
	Image      string    `json:"image"`
	Digest     string    `json:"digest"`
	DeployedAt time.Time `json:"deployedAt"`
	DeployedBy string    `json:"deployedBy"`
	State      string    `json:"state"`
	Serving    bool      `json:"serving"`
}

type Releases struct {
	Env      string    `json:"env"`
	App      string    `json:"app"`
	Releases []Release `json:"releases"`
}

func (c Client) Releases(ctx context.Context, app string) (Releases, error) {
	var out Releases
	p, err := appPath(app, "releases")
	if err != nil {
		return out, err
	}
	return out, c.read(ctx, p, &out)
}

func (c Client) RollbackRelease(ctx context.Context, app string, version int, revision string, left time.Duration) (DeployResult, error) {
	return c.deploy(ctx, app, fmt.Sprintf("releases/%d/rollback", version), map[string]any{"revision": revision, "timeoutSeconds": int(math.Ceil(left.Seconds()))})
}
