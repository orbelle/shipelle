package server

import (
	"context"
	"errors"

	"github.com/orbelle/shipelle/internal/front"
	"github.com/orbelle/shipelle/internal/secretname"
)

const DefaultAgentKeyName = "agent-key"

func LoadAgentKey(ctx context.Context, v Vault, self, name string) (front.AgentKey, string) {
	if name == "" {
		name = DefaultAgentKeyName
	}
	if self == "" || secretname.CheckApp(self) != nil {
		return front.AgentKey{}, "CONTAINER_APP_NAME does not name the server's own app"
	}
	if secretname.CheckSecret(name) != nil {
		return front.AgentKey{}, "SHIPELLE_SERVER_AGENT_KEY_NAME is not a secret name"
	}
	full := secretname.Vault(self, name)
	value, err := v.Get(ctx, full)
	switch {
	case errors.Is(err, ErrSecretNotFound):
		return front.AgentKey{}, "the vault holds no " + full + " secret"
	case err != nil:
		return front.AgentKey{}, "reading " + full + " from the vault failed"
	}
	key := front.NewAgentKey(value)
	if !key.On() {
		return front.AgentKey{}, full + " is shorter than the minimum of 32 characters"
	}
	return key, ""
}
