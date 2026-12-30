package client

import (
	"context"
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
