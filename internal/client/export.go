package client

import (
	"context"
)

type ExportedSecret struct {
	Name  string `json:"name"`
	Env   string `json:"env,omitempty"`
	Value string `json:"value"`
}

type SecretsExport struct {
	Env      string           `json:"env"`
	App      string           `json:"app"`
	Secrets  []ExportedSecret `json:"secrets"`
	Withheld []string         `json:"withheld"`
}

func (c Client) Export(ctx context.Context, app string) (SecretsExport, error) {
	var out SecretsExport
	if err := checkScope(app); err != nil {
		return out, err
	}
	p := "/v1/secrets-export"
	if app != "" {
		var err error
		if p, err = appPath(app, "secrets-export"); err != nil {
			return out, err
		}
	}
	if err := c.read(ctx, p, &out); err != nil {
		return out, err
	}
	if out.Secrets == nil {
		out.Secrets = []ExportedSecret{}
	}
	return out, nil
}
