package client

import (
	"context"
	"encoding/json"
	"net/http"
)

type SecretAccess struct {
	Env          string   `json:"env"`
	App          string   `json:"app"`
	Default      string   `json:"default"`
	OperatorOnly []string `json:"operator_only"`
	UpdatedBy    string   `json:"updated_by,omitempty"`
	Updated      string   `json:"updated,omitempty"`
}

type AccessChange struct {
	Default      string   `json:"default,omitempty"`
	OperatorOnly []string `json:"operator_only,omitempty"`
	All          []string `json:"all,omitempty"`
}

type Settings struct {
	Env       string `json:"env"`
	Caller    string `json:"caller"`
	Agent     string `json:"agent"`
	Effective struct {
		Agents string `json:"agents"`
		By     string `json:"by"`
	} `json:"effective"`
	User struct {
		Agents    string `json:"agents"`
		UpdatedBy string `json:"updated_by"`
		Updated   string `json:"updated"`
	} `json:"user"`
	Company struct {
		Default   string `json:"default"`
		DenyAll   bool   `json:"deny_all"`
		UpdatedBy string `json:"updated_by"`
		Updated   string `json:"updated"`
	} `json:"company"`
	Admin  bool `json:"admin"`
	Admins int  `json:"admins"`
}

func accessPath(app string) (string, error) {
	if app == "" {
		return "/v1/secrets-access", nil
	}
	return appPath(app, "secrets-access")
}

func (c Client) Access(ctx context.Context, app string) (SecretAccess, error) {
	var out SecretAccess
	p, err := accessPath(app)
	if err != nil {
		return out, err
	}
	if err := c.read(ctx, p, &out); err != nil {
		return out, err
	}
	if out.OperatorOnly == nil {
		out.OperatorOnly = []string{}
	}
	return out, nil
}

func (c Client) SetAccess(ctx context.Context, app string, ch AccessChange) (SecretAccess, error) {
	var out SecretAccess
	p, err := accessPath(app)
	if err != nil {
		return out, err
	}
	resp, err := c.do(ctx, http.MethodPut, p, ch)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, c.serverError(resp)
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return out, err
	}
	if out.OperatorOnly == nil {
		out.OperatorOnly = []string{}
	}
	return out, nil
}

func (c Client) Settings(ctx context.Context) (Settings, error) {
	var out Settings
	err := c.read(ctx, "/v1/settings", &out)
	return out, err
}
