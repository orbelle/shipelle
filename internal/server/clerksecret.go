package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/orbelle/shipelle/internal/secretname"
)

var ErrNoClerkSecret = errors.New("no Clerk client secret")

type noClerkSecret string

func (e noClerkSecret) Error() string        { return string(e) }
func (e noClerkSecret) Is(target error) bool { return target == ErrNoClerkSecret }

func ClerkSecret(ctx context.Context, v Vault, self, keyName string) (string, error) {
	if self == "" {
		return "", errors.New("CONTAINER_APP_NAME is not set, so the server cannot name its own secret " + keyName)
	}
	if err := secretname.CheckApp(self); err != nil {
		return "", fmt.Errorf("CONTAINER_APP_NAME %q: %w", self, err)
	}
	if err := secretname.CheckSecret(keyName); err != nil {
		return "", fmt.Errorf("SHIPELLE_SERVER_CLERK_SECRET_NAME %q: %w", keyName, err)
	}
	name := secretname.Vault(self, keyName)
	key, err := v.Get(ctx, name)
	if errors.Is(err, ErrSecretNotFound) {
		return "", noClerkSecret(fmt.Sprintf("the vault holds no %s secret: set it with shipelle secrets set %s %s --stage, then shipelle restart %s", name, self, keyName, self))
	}
	if err != nil {
		return "", fmt.Errorf("reading %s from the vault: %w", name, err)
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", noClerkSecret(fmt.Sprintf("the vault's %s secret is empty", name))
	}
	return key, nil
}
