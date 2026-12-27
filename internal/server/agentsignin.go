package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"

	"github.com/orbelle/shipelle/internal/secretname"
)

const (
	AgentPrefix           = "agent:"
	AgentCredentialPrefix = "shipelleagent_"
	AgentSecretPrefix     = "sign-in-"
	agentRandomMinLength  = 32
)

func isAgentName(name string) bool {
	return secretname.CheckSecret(AgentSecretPrefix+name) == nil
}

func isAgentCredential(header string) bool {
	raw, _ := strings.CutPrefix(header, "Bearer ")
	return strings.HasPrefix(raw, AgentCredentialPrefix)
}

func (s *Server) identifyAgent(ctx context.Context, header string) (Caller, error) {
	raw, _ := strings.CutPrefix(header, "Bearer ")
	name, random, _ := strings.Cut(strings.TrimPrefix(raw, AgentCredentialPrefix), "_")
	if !isAgentName(name) || len(random) < agentRandomMinLength {
		return Caller{}, unauthorized("malformed agent credential: it is " + AgentCredentialPrefix + "<name>_<random>, with 32 or more random characters")
	}
	who := AgentPrefix + name
	caller := Caller{Name: who, OID: who, Agent: name}
	if s.People == nil {
		return caller, &AuthError{Status: http.StatusForbidden, Reason: "no agent may sign in to env " + s.Env + " while " + PeopleSetting + " is unset: an operator names " + who + " there"}
	}
	if secretname.CheckApp(s.Self) != nil {
		return caller, &AuthError{Status: http.StatusServiceUnavailable, Reason: "no agent can sign in: CONTAINER_APP_NAME does not name the server's own app"}
	}
	stored, err := s.Vault.Get(ctx, secretname.Vault(s.Self, AgentSecretPrefix+name))
	switch {
	case errors.Is(err, ErrSecretNotFound):
		return caller, unauthorized("the shipelle server holds no credential for " + who)
	case err != nil:
		return caller, &AuthError{Status: http.StatusBadGateway, Reason: "checking the credential of " + who + ": " + err.Error()}
	}
	if subtle.ConstantTimeCompare([]byte(hashToken(strings.TrimSpace(stored))), []byte(hashToken(raw))) != 1 {
		return caller, unauthorized("the credential does not match the one of " + who)
	}
	caller.Developer = true
	return caller, nil
}
