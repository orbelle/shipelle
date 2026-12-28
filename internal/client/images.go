package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type RegistryImage struct {
	Digest  string    `json:"digest"`
	Tags    []string  `json:"tags"`
	Created time.Time `json:"created"`
	Reason  string    `json:"reason,omitempty"`
	Parts   []string  `json:"parts,omitempty"`
}

type PrunedImages struct {
	Env         string          `json:"env"`
	App         string          `json:"app"`
	Repository  string          `json:"repository"`
	DryRun      bool            `json:"dryRun"`
	Kept        []RegistryImage `json:"kept"`
	Removed     []RegistryImage `json:"removed"`
	WouldRemove []RegistryImage `json:"wouldRemove"`
}

func (c Client) PruneImages(ctx context.Context, app string, keep int, images []string, dryRun bool) (PrunedImages, error) {
	var out PrunedImages
	p, err := appPath(app, "images/prune")
	if err != nil {
		return out, err
	}
	resp, err := c.do(ctx, http.MethodPost, p, map[string]any{"keep": keep, "images": images, "dryRun": dryRun})
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if err := c.conflictOr(resp); err != nil {
		return out, err
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&out); err != nil {
		return out, fmt.Errorf("shipelle server: unreadable response")
	}
	return out, nil
}
