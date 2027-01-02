package client

import (
	"context"
	"net/http"
)

type HealthProof struct {
	Env      string `json:"env"`
	For      string `json:"for"`
	App      string `json:"app"`
	Digest   string `json:"digest"`
	Revision string `json:"revision"`
	Made     string `json:"made"`
	Ends     string `json:"ends"`
	Proof    string `json:"proof"`
}

type ProofKey struct {
	Env       string `json:"env"`
	PublicKey string `json:"publicKey"`
}

func (c Client) Prove(ctx context.Context, app, guarded, digest string) (HealthProof, error) {
	var out HealthProof
	p, err := appPath(app, "proof")
	if err != nil {
		return out, err
	}
	return out, c.call(ctx, http.MethodPost, p, map[string]string{"for": guarded, "digest": digest}, &out)
}

func (c Client) ProofKey(ctx context.Context) (ProofKey, error) {
	var out ProofKey
	return out, c.call(ctx, http.MethodGet, "/v1/proof-key", nil, &out)
}

func (c Client) ReplaceProofKey(ctx context.Context) (ProofKey, error) {
	var out ProofKey
	return out, c.call(ctx, http.MethodPost, "/v1/proof-key/replace", nil, &out)
}
