package client

import (
	"context"
	"net/url"
	"time"
)

type GuardedError struct {
	Message string
	Before  string
	Digest  string
}

func (e *GuardedError) Error() string {
	return "shipelle server: " + e.Message
}

type DeployRequest struct {
	ID     string       `json:"id"`
	App    string       `json:"app"`
	Digest string       `json:"digest"`
	Image  string       `json:"image"`
	By     string       `json:"by"`
	Token  string       `json:"token,omitempty"`
	Made   time.Time    `json:"made"`
	Ends   time.Time    `json:"ends"`
	Config string       `json:"configSHA256"`
	Proof  RequestProof `json:"proof"`
}

type RequestProof struct {
	Env      string    `json:"env"`
	Revision string    `json:"revision"`
	Made     time.Time `json:"made"`
	Ends     time.Time `json:"ends"`
}

type DeployRequests struct {
	Env      string          `json:"env"`
	Guarded  bool            `json:"guarded"`
	Requests []DeployRequest `json:"requests"`
}

type ConfigChanges struct {
	From  string   `json:"from"`
	Lines []string `json:"lines"`
}

type ShownRequest struct {
	Env     string        `json:"env"`
	Request DeployRequest `json:"request"`
	Changes ConfigChanges `json:"changes"`
}

func (c Client) Requests(ctx context.Context) (DeployRequests, error) {
	var out DeployRequests
	return out, c.read(ctx, "/v1/requests", &out)
}

func (c Client) Request(ctx context.Context, id string) (ShownRequest, error) {
	var out ShownRequest
	return out, c.read(ctx, "/v1/requests/"+url.PathEscape(id), &out)
}
