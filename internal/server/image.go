package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"

	"github.com/orbelle/shipelle/internal/auth"
)

const RegistryScope = "https://containerregistry.azure.net/.default"

var (
	errImageAbsent = errors.New("not in the registry")
	errNoDigest    = errors.New("the registry gave no valid sha256 digest for the tag")
	manifestDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

var manifestTypes = strings.Join([]string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}, ", ")

type ImageCheck struct {
	Tokens func(clientID string) auth.TokenSource
	HTTP   *http.Client
	URL    func(server string) string
}

type tokenError struct{ err error }

func (t tokenError) Token(context.Context) (string, error) { return "", t.err }

func ManagedIdentityTokens(clientID, scope string) auth.TokenSource {
	cred, err := azidentity.NewManagedIdentityCredential(&azidentity.ManagedIdentityCredentialOptions{ID: azidentity.ClientID(clientID)})
	if err != nil {
		return tokenError{err}
	}
	return FromCredential(cred, scope)
}

func (c ImageCheck) base(server string) string {
	if c.URL != nil {
		return strings.TrimRight(c.URL(server), "/")
	}
	return "https://" + server
}

func (c ImageCheck) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c ImageCheck) Digest(ctx context.Context, server, clientID, repo, tag string) (string, error) {
	if c.Tokens == nil {
		return "", errors.New("this shipelle server has no registry check configured")
	}
	aad, err := c.Tokens(clientID).Token(ctx)
	if err != nil {
		return "", fmt.Errorf("pull identity token: %w", err)
	}
	var exchanged struct {
		RefreshToken string `json:"refresh_token"`
	}
	if err := c.form(ctx, server, "/oauth2/exchange", url.Values{"grant_type": {"access_token"}, "service": {server}, "access_token": {aad}}, &exchanged); err != nil {
		return "", err
	}
	if exchanged.RefreshToken == "" {
		return "", errors.New("registry token exchange: no refresh token")
	}
	var scoped struct {
		AccessToken string `json:"access_token"`
	}
	if err := c.form(ctx, server, "/oauth2/token", url.Values{"grant_type": {"refresh_token"}, "service": {server}, "scope": {"repository:" + repo + ":pull"}, "refresh_token": {exchanged.RefreshToken}}, &scoped); err != nil {
		return "", err
	}
	if scoped.AccessToken == "" {
		return "", errors.New("registry token: no access token")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, c.base(server)+"/v2/"+repo+"/manifests/"+url.PathEscape(tag), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+scoped.AccessToken)
	req.Header.Set("Accept", manifestTypes)
	resp, err := c.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("registry manifest: %w", err)
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		digest := resp.Header.Get("Docker-Content-Digest")
		if !manifestDigest.MatchString(digest) {
			return "", errNoDigest
		}
		return digest, nil
	case http.StatusNotFound:
		return "", errImageAbsent
	default:
		return "", fmt.Errorf("registry manifest: %s", resp.Status)
	}
}

func (c ImageCheck) form(ctx context.Context, server, path string, v url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base(server)+path, strings.NewReader(v.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.client().Do(req)
	if err != nil {
		return fmt.Errorf("registry %s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("registry %s: %s", path, resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(out); err != nil {
		return fmt.Errorf("registry %s: %w", path, err)
	}
	return nil
}

func serverImage(image, tag string) (host, repo, ref string, ok bool) {
	base := image
	if i := strings.Index(base, "@"); i >= 0 {
		base = base[:i]
	}
	if i := strings.LastIndex(base, ":"); i > strings.LastIndex(base, "/") {
		base = base[:i]
	}
	slash := strings.Index(base, "/")
	if slash <= 0 {
		return "", "", "", false
	}
	host, repo = base[:slash], base[slash+1:]
	if !strings.ContainsAny(host, ".:") && host != "localhost" || repo == "" || strings.HasSuffix(repo, "/") {
		return "", "", "", false
	}
	return host, repo, base + ":" + tag, true
}

func sameRegistry(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, ":443"), strings.TrimSuffix(b, ":443"))
}
