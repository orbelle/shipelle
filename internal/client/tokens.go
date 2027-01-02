package client

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

type DeployToken struct {
	Env         string   `json:"env"`
	App         string   `json:"app"`
	Apps        []string `json:"apps,omitempty"`
	AppsOutside int      `json:"appsOutside,omitempty"`
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Scope       string   `json:"scope,omitempty"`
	Logs        bool     `json:"logs"`
	Token       string   `json:"token,omitempty"`
	CreatedBy   string   `json:"created_by"`
	Created     string   `json:"created"`
	Expires     string   `json:"expires"`
	Expired     bool     `json:"expired"`
}

type RevokedToken struct {
	Env         string   `json:"env"`
	App         string   `json:"app"`
	ID          string   `json:"id"`
	Scope       string   `json:"scope,omitempty"`
	Apps        []string `json:"apps,omitempty"`
	AppsOutside int      `json:"appsOutside,omitempty"`
	Revoked     bool     `json:"revoked"`
}

type TokenList struct {
	Env    string        `json:"env"`
	App    string        `json:"app"`
	Tokens []DeployToken `json:"tokens"`
}

func (c Client) CreateToken(ctx context.Context, app, name, expiry, scope string, logs bool, others ...string) (DeployToken, error) {
	var out DeployToken
	p, err := appPath(app, "tokens")
	if err != nil {
		return out, err
	}
	body := map[string]any{"name": name, "expiry": expiry, "scope": scope, "logs": logs}
	if len(others) > 0 {
		body["apps"] = others
	}
	err = c.call(ctx, http.MethodPost, p, body, &out)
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

func (c Client) RevokeToken(ctx context.Context, app, id string) (RevokedToken, error) {
	var out RevokedToken
	p, err := appPath(app, "tokens")
	if err != nil {
		return out, err
	}
	return out, c.call(ctx, http.MethodDelete, p+"/"+url.PathEscape(id), nil, &out)
}
