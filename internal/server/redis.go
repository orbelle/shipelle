package server

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/orbelle/shipelle/internal/secretname"
)

const (
	RedisSetting             = "SHIPELLE_SERVER_REDIS_URL"
	RedisPasswordSetting     = "SHIPELLE_SERVER_REDIS_PASSWORD_NAME"
	DefaultRedisPasswordName = "redis-password"
	redisURLVar              = "REDIS_URL"
	redisPrefixVar           = "REDIS_KEY_PREFIX"
)

var redisVars = []string{redisURLVar, redisPrefixVar}

type Redis struct {
	URL          string
	PasswordName string
	Open         func(address, password string) (RedisAdmin, error)
}

func checkRedisURL(address string) error {
	if address == "" {
		return nil
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "redis" && u.Scheme != "rediss" || u.Hostname() == "" || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return errors.New(RedisSetting + " is not a Redis address such as rediss://<host>:6380")
	}
	if _, ok := u.User.Password(); ok {
		return errors.New(RedisSetting + " carries a password: the shipelle server takes no secret from its environment; store it in the vault as the secret that " + RedisPasswordSetting + " names")
	}
	return nil
}

func redisUser(app string) string { return "shipelle-app-" + app }

func redisPrefix(app string) string { return app + ":" }

func redisAddress(address, app, password string) (string, error) {
	u, err := url.Parse(address)
	if err != nil {
		return "", errors.New(RedisSetting + " is not a Redis address")
	}
	u.User = url.UserPassword(redisUser(app), password)
	return u.String(), nil
}

func (s *Server) redis(ctx context.Context) (RedisAdmin, error) {
	if s.Redis.URL == "" {
		return nil, &storageRefusal{http.StatusConflict, "no Redis is configured in env " + s.Env + ": " + RedisSetting + " is unset on the shipelle server"}
	}
	if err := secretname.CheckSecret(s.Redis.PasswordName); err != nil {
		return nil, &storageRefusal{http.StatusConflict, RedisPasswordSetting + ": " + err.Error()}
	}
	password, err := s.Vault.Get(ctx, secretname.Vault(s.Self, s.Redis.PasswordName))
	password = strings.TrimSpace(password)
	if errors.Is(err, ErrSecretNotFound) || err == nil && password == "" {
		return nil, &storageRefusal{http.StatusConflict, "the vault holds no password for the Redis of env " + s.Env + ": an admin sets it with shipelle secrets set " + s.Self + " " + s.Redis.PasswordName + " --stage"}
	}
	if err != nil {
		return nil, err
	}
	return s.Redis.Open(s.Redis.URL, password)
}

func ownRedisSecret(app, name, value string) bool {
	if name == redisPrefixVar {
		return value == redisPrefix(app)
	}
	u, err := url.Parse(value)
	return err == nil && u.User.Username() == redisUser(app)
}

func (s *Server) redisSecrets(ctx context.Context, app string) (own, others []string, err error) {
	for _, v := range redisVars {
		value, err := s.Vault.Get(ctx, bucketSecret(app, v))
		switch {
		case errors.Is(err, ErrSecretNotFound):
		case err != nil:
			return nil, nil, err
		case ownRedisSecret(app, v, value):
			own = append(own, v)
		default:
			others = append(others, v)
		}
	}
	return own, others, nil
}

func (s *Server) attachRedis(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	if _, ok := s.managedApp(w, r, caller, "redis.attach", "attach Redis to", app); !ok {
		return
	}
	res, err := s.giveRedis(r.Context(), app)
	if err != nil {
		s.storageFail(w, "redis.attach", app, caller, err)
		return
	}
	s.audit("redis.attach", caller, app, "user", redisUser(app), "vars", redisVars, "revision", res.revision)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "keyPrefix": redisPrefix(app), "vars": redisVars, "revision": res.revision, "state": state(res.status)})
}

func (s *Server) giveRedis(ctx context.Context, app string) (rolled, error) {
	admin, err := s.redis(ctx)
	if err != nil {
		return rolled{}, err
	}
	_, others, err := s.redisSecrets(ctx, app)
	if err != nil {
		return rolled{}, err
	}
	if len(others) > 0 {
		return rolled{}, &storageRefusal{http.StatusConflict, "app " + app + " has its own " + strings.Join(others, " and ") + ", which shipelle redis attach sets: shipelle secrets unset " + app + " " + strings.Join(others, " ") + " first"}
	}
	password := rand.Text() + rand.Text()
	address, err := redisAddress(s.Redis.URL, app, password)
	if err != nil {
		return rolled{}, err
	}
	if err := admin.Grant(ctx, redisUser(app), password, redisPrefix(app)); err != nil {
		return rolled{}, fmt.Errorf("making the Redis credential of %s: %w", app, err)
	}
	values := map[string]string{redisURLVar: address, redisPrefixVar: redisPrefix(app)}
	for _, v := range redisVars {
		if err := s.Vault.Set(ctx, bucketSecret(app, v), values[v]); err != nil {
			return rolled{}, err
		}
	}
	return s.rollSecrets(ctx, app, storedNames(redisVars)...)
}

func (s *Server) revokeRedis(ctx context.Context, app string) (bool, error) {
	admin, err := s.redis(ctx)
	if err != nil {
		return false, err
	}
	revoked, err := admin.Revoke(ctx, redisUser(app))
	if err != nil {
		return false, fmt.Errorf("revoking the Redis credential of %s: %w", app, err)
	}
	return revoked, nil
}

func (s *Server) detachRedis(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	if _, ok := s.managedApp(w, r, caller, "redis.detach", "detach Redis from", app); !ok {
		return
	}
	revoked, removed, res, err := s.takeRedis(r.Context(), app)
	if err != nil {
		s.storageFail(w, "redis.detach", app, caller, err)
		return
	}
	s.audit("redis.detach", caller, app, "revoked", revoked, "secretsRemoved", removed, "revision", res.revision)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "revoked": revoked, "secretsRemoved": removed, "revision": res.revision, "state": state(res.status)})
}

func (s *Server) takeRedis(ctx context.Context, app string) (bool, []string, rolled, error) {
	revoked, err := s.revokeRedis(ctx, app)
	if err != nil {
		return false, nil, rolled{}, err
	}
	own, _, err := s.redisSecrets(ctx, app)
	if err != nil {
		return revoked, nil, rolled{}, err
	}
	removed := []string{}
	for _, v := range own {
		if err := s.Vault.Delete(ctx, bucketSecret(app, v)); err != nil && !errors.Is(err, ErrSecretNotFound) {
			return revoked, removed, rolled{}, err
		}
		removed = append(removed, v)
	}
	res, err := s.rollSecrets(ctx, app)
	return revoked, removed, res, err
}
