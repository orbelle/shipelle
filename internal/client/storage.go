package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/orbelle/shipelle/internal/secretname"
)

type Bucket struct {
	Name      string   `json:"name"`
	App       string   `json:"app"`
	Created   string   `json:"created,omitempty"`
	CreatedBy string   `json:"createdBy,omitempty"`
	Keys      []string `json:"keysValidUntil,omitempty"`
	Renewal   string   `json:"renewal,omitempty"`
}

type StorageList struct {
	Env     string   `json:"env"`
	Account string   `json:"account"`
	Buckets []Bucket `json:"buckets"`
}

func storagePath(bucket string) (string, error) {
	if err := secretname.CheckApp(bucket); err != nil {
		return "", fmt.Errorf("bucket name: %w", err)
	}
	return "/v1/storage/" + url.PathEscape(bucket), nil
}

func (c Client) Storage(ctx context.Context) (StorageList, error) {
	var out StorageList
	if err := c.read(ctx, "/v1/storage", &out); err != nil {
		return StorageList{}, err
	}
	if out.Buckets == nil {
		out.Buckets = []Bucket{}
	}
	return out, nil
}

func (c Client) CreateStorage(ctx context.Context, bucket, app string) (Result, error) {
	p, err := storagePath(bucket)
	if err != nil {
		return nil, err
	}
	if err := secretname.CheckApp(app); err != nil {
		return nil, err
	}
	return c.storageCall(ctx, http.MethodPost, p, map[string]string{"app": app})
}

func (c Client) DestroyStorage(ctx context.Context, bucket string) (Result, error) {
	p, err := storagePath(bucket)
	if err != nil {
		return nil, err
	}
	return c.storageCall(ctx, http.MethodDelete, p, nil)
}

func (c Client) storageCall(ctx context.Context, method, p string, body any) (Result, error) {
	resp, err := c.do(ctx, method, p, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		var e struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e) == nil && e.Error != "" {
			return nil, fmt.Errorf("shipelle server: %s", e.Error)
		}
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, c.serverError(resp)
	}
	var out Result
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return nil, fmt.Errorf("shipelle server: unreadable response")
	}
	return out, nil
}
