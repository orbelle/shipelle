package client

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

type DeployToken struct {
	Env       string `json:"env"`
	App       string `json:"app"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Scope     string `json:"scope,omitempty"`
	Logs      bool   `json:"logs"`
	Token     string `json:"token,omitempty"`
	CreatedBy string `json:"created_by"`
	Created   string `json:"created"`
	Expires   string `json:"expires"`
	Expired   bool   `json:"expired"`
}

type TokenList struct {
	Env    string        `json:"env"`
	App    string        `json:"app"`
	Tokens []DeployToken `json:"tokens"`
}

func (c Client) CreateToken(ctx context.Context, app, name, expiry, scope string, logs bool) (DeployToken, error) {
	var out DeployToken
	p, err := appPath(app, "tokens")
	if err != nil {
		return out, err
	}
	err = c.call(ctx, http.MethodPost, p, map[string]any{"name": name, "expiry": expiry, "scope": scope, "logs": logs}, &out)
	if err == nil && out.Token == "" {
		return out, fmt.Errorf("shipelle server: no token in the answer")
	}
	return out, err
}

func (c Client) ListTokens(ctx context.Context, app string) (TokenList, error) {
	var out TokenList
	p, err := appPath(app, "tokens")
	if err != nil {
		return out, err
	}
	return out, c.call(ctx, http.MethodGet, p, nil, &out)
}

func (c Client) RevokeToken(ctx context.Context, app, id string) error {
	p, err := appPath(app, "tokens")
	if err != nil {
		return err
	}
	return c.call(ctx, http.MethodDelete, p+"/"+url.PathEscape(id), nil, nil)
}
