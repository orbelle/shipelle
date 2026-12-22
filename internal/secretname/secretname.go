package secretname

import (
	"errors"
	"regexp"
	"strings"
)

var (
	appPattern    = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}[a-z0-9]$`)
	secretPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`)
	envPattern    = regexp.MustCompile(`^[A-Z]([A-Z0-9_]{0,62}[A-Z0-9])?$`)
	ErrApp        = errors.New("app name must be lowercase letters, digits and single hyphens, 2-32 long")
	ErrSecret     = errors.New("secret name must be lowercase letters, digits and single hyphens, up to 64 long")
	ErrName       = errors.New("secret name must be an environment variable name (capitals, digits and single underscores, starting with a letter, as DATABASE_URL) or lowercase letters, digits and single hyphens, up to 64 long")
)

const Global = "global"

const TokenScope = "shipelletoken"

const SettingScope = "shipellesetting"

var ErrSettingScope = errors.New("app name shipellesetting is reserved for the server's settings")

var ErrTokenScope = errors.New("app name shipelletoken is reserved for deploy tokens")

var ErrGlobal = errors.New("app name global is reserved for the environment's global secrets")

var reservedForClerk = map[string]bool{"clerk": true, "accounts": true, "clkmail": true, "clk": true, "clk2": true}

var ErrReserved = errors.New("the name is reserved: the Clerk sign-in instance uses it under the apps' domain (clerk, accounts, clkmail, clk and clk2 ._domainkey)")

func CheckApp(app string) error {
	if !appPattern.MatchString(app) || strings.Contains(app, "--") {
		return ErrApp
	}
	if app == Global {
		return ErrGlobal
	}
	if reservedForClerk[app] {
		return ErrReserved
	}
	if app == TokenScope {
		return ErrTokenScope
	}
	if app == SettingScope {
		return ErrSettingScope
	}
	return nil
}

func CheckSecret(name string) error {
	if !secretPattern.MatchString(name) || strings.Contains(name, "--") {
		return ErrSecret
	}
	return nil
}

func Vault(app, name string) string {
	return app + "--" + name
}

func Normalize(name string) (string, error) {
	if envPattern.MatchString(name) && !strings.Contains(name, "__") {
		return strings.ReplaceAll(strings.ToLower(name), "_", "-"), nil
	}
	if CheckSecret(name) != nil {
		return "", ErrName
	}
	return name, nil
}

func EnvName(stored string) (string, bool) {
	env := strings.ReplaceAll(strings.ToUpper(stored), "-", "_")
	if CheckSecret(stored) != nil || !envPattern.MatchString(env) {
		return "", false
	}
	return env, true
}
