package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const redisWait = 10 * time.Second

var redisCommands = []string{
	"-@all", "+@string", "+@hash", "+@list", "+@set", "+@sortedset", "+@stream", "+@bitmap", "+@hyperloglog", "+@geo",
	"+@keyspace", "+@pubsub", "+@transaction", "+@scripting", "+@connection", "-@admin", "-@dangerous",
	"-scan", "-randomkey", "-function", "-client|tracking", "+info", "+time",
}

var errNoACLFile = errors.New("the Redis of this environment has no ACL file, so a restart would lose the credentials of the apps: the operator sets its aclfile")

type RedisAdmin interface {
	Ping(ctx context.Context) error
	Grant(ctx context.Context, user, password, prefix string) error
	Revoke(ctx context.Context, user string) (bool, error)
}

type redisServer struct {
	opts *redis.Options
}

func OpenRedis(address, password string) (RedisAdmin, error) {
	opts, err := redis.ParseURL(address)
	if err != nil {
		return nil, err
	}
	opts.Password = password
	opts.DisableIdentity = true
	return redisServer{opts}, nil
}

func (r redisServer) with(ctx context.Context, do func(context.Context, *redis.Client) error) error {
	ctx, cancel := context.WithTimeout(ctx, redisWait)
	defer cancel()
	c := redis.NewClient(r.opts)
	defer c.Close()
	return do(ctx, c)
}

func (r redisServer) Ping(ctx context.Context) error {
	return r.with(ctx, func(ctx context.Context, c *redis.Client) error { return c.Ping(ctx).Err() })
}

func saveUsers(ctx context.Context, c *redis.Client) error {
	err := c.Do(ctx, "ACL", "SAVE").Err()
	if err != nil && strings.Contains(err.Error(), "not configured to use an ACL file") {
		return errNoACLFile
	}
	return err
}

func (r redisServer) Grant(ctx context.Context, user, password, prefix string) error {
	hash := sha256.Sum256([]byte(password))
	args := []any{"ACL", "SETUSER", user, "reset", "resetchannels", "on", "#" + hex.EncodeToString(hash[:]), "~" + prefix + "*", "&" + prefix + "*"}
	for _, c := range redisCommands {
		args = append(args, c)
	}
	return r.with(ctx, func(ctx context.Context, c *redis.Client) error {
		if err := c.Do(ctx, args...).Err(); err != nil {
			return err
		}
		err := saveUsers(ctx, c)
		if errors.Is(err, errNoACLFile) {
			return errors.Join(err, c.Do(ctx, "ACL", "DELUSER", user).Err())
		}
		return err
	})
}

func (r redisServer) Revoke(ctx context.Context, user string) (bool, error) {
	var removed int64
	err := r.with(ctx, func(ctx context.Context, c *redis.Client) error {
		var err error
		if removed, err = c.Do(ctx, "ACL", "DELUSER", user).Int64(); err != nil {
			return err
		}
		if err = saveUsers(ctx, c); errors.Is(err, errNoACLFile) {
			return nil
		}
		return err
	})
	return removed > 0, err
}
