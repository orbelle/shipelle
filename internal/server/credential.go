package server

import (
	"context"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"

	"github.com/orbelle/shipelle/internal/auth"
)

const (
	ARMScope  = "https://management.azure.com/.default"
	LogsScope = "https://api.loganalytics.io/.default"
)

type credential struct {
	cred  azcore.TokenCredential
	scope string
}

func FromCredential(cred azcore.TokenCredential, scope string) auth.TokenSource {
	return credential{cred: cred, scope: scope}
}

func (c credential) Token(ctx context.Context) (string, error) {
	tok, err := c.cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{c.scope}})
	if err != nil {
		return "", err
	}
	return tok.Token, nil
}
