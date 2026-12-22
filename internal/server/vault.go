package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/auth"
)

const (
	vaultAPI   = "7.4"
	VaultScope = "https://vault.azure.net/.default"
)

var ErrSecretNotFound = errors.New("secret not found")

func Credential(cfg Config) (*azidentity.ManagedIdentityCredential, error) {
	return azidentity.NewManagedIdentityCredential(&azidentity.ManagedIdentityCredentialOptions{ID: azidentity.ClientID(cfg.ClientID)})
}

func VaultTokens(cfg Config) (auth.TokenSource, error) {
	cred, err := Credential(cfg)
	if err != nil {
		return nil, err
	}
	return FromCredential(cred, VaultScope), nil
}

type Vault struct {
	URL         string
	Tokens      auth.TokenSource
	HTTP        *http.Client
	RecoverWait time.Duration
}

func (v Vault) do(ctx context.Context, method, target string, body any) (*http.Response, error) {
	tok, err := v.Tokens.Token(ctx)
	if err != nil {
		return nil, fmt.Errorf("vault token: %w", err)
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := v.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	return hc.Do(req)
}

func (v Vault) secretURL(name string, extra ...string) string {
	p := append([]string{"secrets", url.PathEscape(name)}, extra...)
	return v.URL + "/" + strings.Join(p, "/") + "?api-version=" + vaultAPI
}

func vaultError(op string, resp *http.Response) error {
	var e struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e)
	return fmt.Errorf("vault %s: %s %s", op, resp.Status, e.Error.Code)
}

func (v Vault) List(ctx context.Context, prefix string) ([]string, error) {
	base, err := url.Parse(v.URL)
	if err != nil {
		return nil, err
	}
	next := v.URL + "/secrets?api-version=" + vaultAPI + "&maxresults=25"
	var names []string
	for next != "" {
		resp, err := v.do(ctx, http.MethodGet, next, nil)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			err := vaultError("list", resp)
			resp.Body.Close()
			return nil, err
		}
		var page struct {
			Value []struct {
				ID string `json:"id"`
			} `json:"value"`
			NextLink string `json:"nextLink"`
		}
		err = json.NewDecoder(resp.Body).Decode(&page)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		for _, s := range page.Value {
			name := path.Base(s.ID)
			if strings.HasPrefix(name, prefix) {
				names = append(names, name)
			}
		}
		next = ""
		if page.NextLink != "" {
			u, err := url.Parse(page.NextLink)
			if err != nil || !arm.SameOrigin(u, base) {
				return nil, fmt.Errorf("vault list: nextLink leaves the vault")
			}
			next = page.NextLink
		}
	}
	return names, nil
}

func (v Vault) Set(ctx context.Context, name, value string) error {
	put := func() (int, error) {
		resp, err := v.do(ctx, http.MethodPut, v.secretURL(name), map[string]string{"value": value})
		if err != nil {
			return 0, err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusConflict {
			return resp.StatusCode, nil
		}
		return resp.StatusCode, vaultError("set", resp)
	}
	status, err := put()
	if err != nil || status == http.StatusOK {
		return err
	}
	resp, err := v.do(ctx, http.MethodPost, v.URL+"/deletedsecrets/"+url.PathEscape(name)+"/recover?api-version="+vaultAPI, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		err := vaultError("recover", resp)
		resp.Body.Close()
		return err
	}
	resp.Body.Close()
	wait := v.RecoverWait
	if wait == 0 {
		wait = 2 * time.Second
	}
	for i := 0; i < 15; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		status, err := put()
		if err != nil || status == http.StatusOK {
			return err
		}
	}
	return fmt.Errorf("vault set: %s is still being recovered", name)
}

func (v Vault) Delete(ctx context.Context, name string) error {
	resp, err := v.do(ctx, http.MethodDelete, v.secretURL(name), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusNotFound:
		return ErrSecretNotFound
	}
	return vaultError("delete", resp)
}

func (v Vault) Get(ctx context.Context, name string) (string, error) {
	resp, err := v.do(ctx, http.MethodGet, v.secretURL(name), nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return "", ErrSecretNotFound
	default:
		return "", vaultError("get", resp)
	}
	var out struct {
		Value string `json:"value"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return "", fmt.Errorf("vault get: unreadable response")
	}
	return out.Value, nil
}
