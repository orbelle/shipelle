package client

import (
	"context"
	"net/http"

	"github.com/orbelle/shipelle/internal/secretname"
)

func (c Client) AttachRedis(ctx context.Context, app string) (Result, error) {
	return c.redisCall(ctx, http.MethodPost, app)
}

func (c Client) DetachRedis(ctx context.Context, app string) (Result, error) {
	return c.redisCall(ctx, http.MethodDelete, app)
}

func (c Client) redisCall(ctx context.Context, method, app string) (Result, error) {
	if err := secretname.CheckApp(app); err != nil {
		return nil, err
	}
	return c.storageCall(ctx, method, "/v1/apps/"+app+"/redis", nil)
}
